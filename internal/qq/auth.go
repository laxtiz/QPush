package qq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sync"
	"time"
)

const (
	// DefaultBaseURL 是 QQ 开放平台 OpenAPI 的根地址。
	DefaultBaseURL = "https://api.bot.qq.com"
	// accessTokenPath 用于获取机器人凭证。
	accessTokenPath = "/app/getAppAccessToken"
)

// TokenManager 负责 access_token 的获取、缓存与自动刷新。
//
// 官方规则：
//   - 有效期为 expires_in（通常 7200 秒）；
//   - 在过期前 60 秒内再次获取才会拿到新 token；
//   - 有效期内重复获取返回同一个 token。
//
// 因此这里做「到期前 60 秒刷新」的惰性刷新，并在并发调用下只刷新一次。
type TokenManager struct {
	appID        string
	appSecret    string
	baseURL      string
	httpc        *http.Client
	refreshAhead time.Duration
	log          *slog.Logger

	mu        sync.Mutex
	token     string
	expiresAt time.Time
}

type tokenManagerOption func(*TokenManager)

// WithHTTPClient 注入自定义 HTTP 客户端（测试用）。
func WithHTTPClient(c *http.Client) tokenManagerOption {
	return func(t *TokenManager) { t.httpc = c }
}

// NewTokenManager 创建凭证管理器。
func NewTokenManager(appID, appSecret string, log *slog.Logger, opts ...tokenManagerOption) *TokenManager {
	t := &TokenManager{
		appID:        appID,
		appSecret:    appSecret,
		baseURL:      DefaultBaseURL,
		httpc:        &http.Client{Timeout: 10 * time.Second},
		refreshAhead: 60 * time.Second,
		log:          log,
	}
	for _, o := range opts {
		o(t)
	}
	return t
}

// Token 返回可用的 access_token，必要时自动刷新。
func (t *TokenManager) Token(ctx context.Context) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.token != "" && time.Now().Add(t.refreshAhead).Before(t.expiresAt) {
		return t.token, nil
	}
	return t.refreshLocked(ctx)
}

// Invalidate 丢弃当前缓存的 token（例如接口返回鉴权失败时调用）。
func (t *TokenManager) Invalidate() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.token = ""
	t.expiresAt = time.Time{}
}

// ExpiresAt 返回当前 token 的过期时间，未获取过则为零值。
func (t *TokenManager) ExpiresAt() time.Time {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.expiresAt
}

func (t *TokenManager) refreshLocked(ctx context.Context) (string, error) {
	payload, err := json.Marshal(map[string]string{
		"appId":        t.appID,
		"clientSecret": t.appSecret,
	})
	if err != nil {
		return "", fmt.Errorf("序列化凭证请求失败: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+accessTokenPath, bytes.NewReader(payload))
	if err != nil {
		return "", fmt.Errorf("构造凭证请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := t.httpc.Do(req)
	if err != nil {
		return "", fmt.Errorf("请求 access_token 失败: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("读取 access_token 响应失败: %w", err)
	}

	if apiErr := parseAPIError(resp.StatusCode, body); apiErr != nil {
		return "", apiErr
	}

	var out struct {
		AccessToken string          `json:"access_token"`
		ExpiresIn   json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return "", fmt.Errorf("解析 access_token 响应失败: %w", err)
	}
	if out.AccessToken == "" {
		return "", &APIError{Code: "", Message: "响应中缺少 access_token", HTTP: resp.StatusCode, Raw: truncate(string(body), 512)}
	}

	expiresIn, err := flexibleInt(out.ExpiresIn)
	if err != nil || expiresIn <= 0 {
		// 拿不到有效时长时保守处理，避免长期使用过期凭证
		expiresIn = 7200
	}

	t.token = out.AccessToken
	t.expiresAt = time.Now().Add(time.Duration(expiresIn) * time.Second)

	if t.log != nil {
		t.log.Debug("access_token refreshed",
			"expires_in", expiresIn,
			"expires_at", t.expiresAt.Format(time.RFC3339))
	}
	return t.token, nil
}
