package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// 事件接收方式
const (
	EventModeWebhook   = "webhook"
	EventModeWebsocket = "websocket"
)

// Config 是进程级的静态配置，全部来自环境变量（由 mise 从 .env 注入）。
type Config struct {
	AppID          string
	AppSecret      string
	BotSecret      string
	EventMode      string
	HTTPAddr       string
	DBPath         string
	PublicBaseURL  string
	LogLevel       string
	LogFormat      string
	PushPrecheck   bool
	PrecheckTTL    time.Duration
	DeliveryTTL    time.Duration
	CommandMention bool
	Intents        uint32

	// MCPToken 是管理型 MCP（POST /mcp）的 Bearer 凭证；为空表示关闭该端点。
	// 单地址 MCP（/h/{token}/mcp）不需要它，凭证就是推送 token 本身。
	MCPToken          string
	MCPAllowedOrigins []string
}

// Load 读取并校验配置。
func Load() (*Config, error) {
	c := &Config{
		AppID:          strings.TrimSpace(os.Getenv("APP_ID")),
		AppSecret:      strings.TrimSpace(os.Getenv("APP_SECRET")),
		BotSecret:      strings.TrimSpace(os.Getenv("BOT_SECRET")),
		EventMode:      lowerDefault(os.Getenv("EVENT_MODE"), EventModeWebhook),
		HTTPAddr:       defaultStr(os.Getenv("HTTP_ADDR"), ":8080"),
		DBPath:         defaultStr(os.Getenv("DB_PATH"), "./qpush.db"),
		PublicBaseURL:  strings.TrimRight(strings.TrimSpace(os.Getenv("PUBLIC_BASE_URL")), "/"),
		LogLevel:       lowerDefault(os.Getenv("LOG_LEVEL"), "info"),
		LogFormat:      lowerDefault(os.Getenv("LOG_FORMAT"), "text"),
		PushPrecheck:   boolDefault(os.Getenv("PUSH_PRECHECK"), true),
		PrecheckTTL:    durationDefault(os.Getenv("PUSH_PRECHECK_TTL"), 60*time.Second),
		DeliveryTTL:    durationDefault(os.Getenv("DELIVERY_TTL"), 30*24*time.Hour),
		CommandMention: boolDefault(os.Getenv("COMMAND_REPLY_MENTION"), true),
		Intents:        intentsDefault(os.Getenv("INTENTS")),

		MCPToken:          strings.TrimSpace(os.Getenv("MCP_TOKEN")),
		MCPAllowedOrigins: splitList(os.Getenv("MCP_ALLOWED_ORIGINS")),
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return c, nil
}

func (c *Config) validate() error {
	if c.AppID == "" {
		return fmt.Errorf("APP_ID 未设置")
	}
	if c.AppSecret == "" {
		return fmt.Errorf("APP_SECRET 未设置")
	}
	switch c.EventMode {
	case EventModeWebhook, EventModeWebsocket:
	default:
		return fmt.Errorf("EVENT_MODE 必须是 %q 或 %q，当前为 %q",
			EventModeWebhook, EventModeWebsocket, c.EventMode)
	}
	if c.MCPToken != "" && len(c.MCPToken) < 16 {
		return fmt.Errorf("MCP_TOKEN 至少需要 16 个字符（或留空关闭管理型 MCP）")
	}
	return nil
}

// IsWebsocket 表示事件由本进程主动出站拉取（适合内网部署）。
func (c *Config) IsWebsocket() bool {
	return c.EventMode == EventModeWebsocket
}

// Redacted 返回可安全写日志的配置摘要，不包含任何密钥。
func (c *Config) Redacted() map[string]any {
	return map[string]any{
		"app_id":          c.AppID,
		"app_secret":      maskSecret(c.AppSecret),
		"bot_secret":      maskSecret(c.BotSecret),
		"event_mode":      c.EventMode,
		"http_addr":       c.HTTPAddr,
		"db_path":         c.DBPath,
		"log_level":       c.LogLevel,
		"log_format":      c.LogFormat,
		"public_base_url": c.PublicBaseURL,
		"push_precheck":   c.PushPrecheck,
		"precheck_ttl":    c.PrecheckTTL.String(),
		"delivery_ttl":    c.DeliveryTTL.String(),
		"cmd_mention":     c.CommandMention,
		"intents":         c.Intents,
		"mcp_token":       maskSecret(c.MCPToken),
		"mcp_origins":     c.MCPAllowedOrigins,
	}
}

func maskSecret(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "****"
	}
	return s[:2] + "****" + s[len(s)-2:]
}

func defaultStr(v, def string) string {
	v = strings.TrimSpace(v)
	if v == "" {
		return def
	}
	return v
}

// splitList 解析逗号分隔的列表，去掉空项。
func splitList(v string) []string {
	parts := strings.Split(v, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func lowerDefault(v, def string) string {
	return strings.ToLower(defaultStr(v, def))
}

// intentsDefault 解析 INTENTS（十进制或 0x 前缀），未设置时用默认集合：
// GROUP_AND_C2C_EVENT(1<<25) | INTERACTION(1<<26)
func intentsDefault(v string) uint32 {
	v = strings.TrimSpace(v)
	if v == "" {
		return 1<<25 | 1<<26
	}
	base := 10
	if strings.HasPrefix(strings.ToLower(v), "0x") {
		v = v[2:]
		base = 16
	}
	n, err := strconv.ParseUint(v, base, 32)
	if err != nil {
		return 1 << 25
	}
	return uint32(n)
}

func boolDefault(v string, def bool) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return def
	}
}

func durationDefault(v string, def time.Duration) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return def
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return def
	}
	return d
}
