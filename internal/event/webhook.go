package event

import (
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// WebhookHandler 处理 QQ 平台的事件回调（HTTP 模式）。
//
// 两件事必须做对：
//  1. op=13 回调地址验证：用 Bot Secret 派生 Ed25519 私钥，对 event_ts+plain_token 签名；
//  2. op=0 事件推送：校验 X-Signature-Ed25519（timestamp+rawBody），回 op=12 ACK，再异步分发。
type WebhookHandler struct {
	router *Router
	log    *slog.Logger
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
}

// webhookPayload 是回调的通用结构。
type webhookPayload struct {
	ID string          `json:"id"`
	Op int             `json:"op"`
	T  string          `json:"t,omitempty"`
	D  json.RawMessage `json:"d"`
}

// NewWebhookHandler 创建回调处理器；botSecret 为空时返回错误。
func NewWebhookHandler(router *Router, botSecret string, log *slog.Logger) (*WebhookHandler, error) {
	if strings.TrimSpace(botSecret) == "" {
		return nil, errors.New("BOT_SECRET 为空，无法进行 Ed25519 验签")
	}
	pub, priv := deriveKey(botSecret)
	return &WebhookHandler{router: router, log: log, pub: pub, priv: priv}, nil
}

// deriveKey 按官方算法由 Bot Secret 派生密钥：
// 把 secret 反复 repeat 到 >= 32 字节，取前 32 字节作为 ed25519 seed。
func deriveKey(secret string) (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := secret
	for len(seed) < ed25519.SeedSize {
		seed = strings.Repeat(seed, 2)
	}
	seed = seed[:ed25519.SeedSize]
	pub, priv, err := ed25519.GenerateKey(strings.NewReader(seed))
	if err != nil {
		// GenerateKey 仅在读取 seed 失败时报错，这里不会发生
		panic(fmt.Sprintf("派生 Ed25519 密钥失败: %v", err))
	}
	return pub, priv
}

func (h *WebhookHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		http.Error(w, "body read error", http.StatusBadRequest)
		return
	}

	var p webhookPayload
	if err := json.Unmarshal(body, &p); err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}

	// 记录每条回调，便于确认平台是否真的打到了这里。
	// Cloudflare Tunnel 下 RemoteAddr 是本地地址，真实来源看 CF-Connecting-IP。
	h.log.Info("收到回调请求",
		"op", p.Op,
		"event", p.T,
		"remote", r.RemoteAddr,
		"cf_ip", r.Header.Get("CF-Connecting-IP"),
		"appid", r.Header.Get("X-Bot-Appid"),
		"ua", r.UserAgent(),
		"bytes", len(body))

	// 回调地址验证：平台不带签名头，必须先处理
	if p.Op == 13 {
		h.handleValidation(w, p.D)
		return
	}

	// 事件推送必须验签
	if err := h.verify(r, body); err != nil {
		h.log.Warn("webhook 验签失败", "err", err, "remote", r.RemoteAddr)
		http.Error(w, "invalid signature", http.StatusUnauthorized)
		return
	}

	if p.Op != 0 {
		// 其他 opcode 无需处理
		w.WriteHeader(http.StatusOK)
		return
	}

	// 先回 ACK（d=0 表示成功），平台据此不再重推
	writeWebhookJSON(w, http.StatusOK, map[string]int{"op": 12, "d": 0})

	// 异步处理业务
	go func(ev Event) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		h.router.Route(ctx, ev)
	}(Event{
		Source: "webhook",
		ID:     p.ID,
		Op:     p.Op,
		T:      p.T,
		D:      p.D,
		Raw:    body,
	})
}

// handleValidation 处理 op=13：对 event_ts + plain_token 签名。
func (h *WebhookHandler) handleValidation(w http.ResponseWriter, d json.RawMessage) {
	var v struct {
		PlainToken string `json:"plain_token"`
		EventTs    string `json:"event_ts"`
	}
	if err := json.Unmarshal(d, &v); err != nil {
		http.Error(w, "invalid validation payload", http.StatusBadRequest)
		return
	}

	msg := []byte(v.EventTs + v.PlainToken)
	signature := hex.EncodeToString(ed25519.Sign(h.priv, msg))

	writeWebhookJSON(w, http.StatusOK, map[string]string{
		"plain_token": v.PlainToken,
		"signature":   signature,
	})
}

// verify 校验 X-Signature-Ed25519 = sign(timestamp + rawBody)。
func (h *WebhookHandler) verify(r *http.Request, body []byte) error {
	sigHex := r.Header.Get("X-Signature-Ed25519")
	ts := r.Header.Get("X-Signature-Timestamp")
	if sigHex == "" || ts == "" {
		return errors.New("缺少签名头")
	}

	sig, err := hex.DecodeString(sigHex)
	if err != nil {
		return fmt.Errorf("签名不是合法 hex: %w", err)
	}
	if len(sig) != ed25519.SignatureSize {
		return fmt.Errorf("签名长度异常: %d", len(sig))
	}

	msg := make([]byte, 0, len(ts)+len(body))
	msg = append(msg, ts...)
	msg = append(msg, body...)

	if !ed25519.Verify(h.pub, msg, sig) {
		return errors.New("签名校验不通过")
	}
	return nil
}

// Sign 供测试与自检使用：对 timestamp+body 签名。
func (h *WebhookHandler) Sign(timestamp string, body []byte) string {
	msg := make([]byte, 0, len(timestamp)+len(body))
	msg = append(msg, timestamp...)
	msg = append(msg, body...)
	return hex.EncodeToString(ed25519.Sign(h.priv, msg))
}

// PublicKey 供测试使用。
func (h *WebhookHandler) PublicKey() ed25519.PublicKey { return h.pub }

func writeWebhookJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
