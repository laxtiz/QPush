package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"

	"qpush/internal/store"
)

type toolAnnotations struct {
	Title           string `json:"title,omitempty"`
	ReadOnlyHint    bool   `json:"readOnlyHint,omitempty"`
	DestructiveHint bool   `json:"destructiveHint,omitempty"`
	IdempotentHint  bool   `json:"idempotentHint,omitempty"`
	OpenWorldHint   bool   `json:"openWorldHint,omitempty"`
}

type tool struct {
	Name        string           `json:"name"`
	Title       string           `json:"title,omitempty"`
	Description string           `json:"description"`
	InputSchema json.RawMessage  `json:"inputSchema"`
	Annotations *toolAnnotations `json:"annotations,omitempty"`
}

// toolDef 是工具定义 + 执行函数。
type toolDef struct {
	name string
	def  tool
	run  func(ctx context.Context, tok *store.PushToken, target *store.Target, args json.RawMessage) (any, error)
}

// toolError 是工具执行错误（返回 isError=true，让模型自行纠正）。
type toolError struct{ msg string }

func (e *toolError) Error() string { return e.msg }

func toolErrf(format string, args ...any) error {
	return &toolError{msg: fmt.Sprintf(format, args...)}
}

type contentBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type toolResult struct {
	ResultType        string         `json:"resultType,omitempty"`
	Content           []contentBlock `json:"content"`
	StructuredContent any            `json:"structuredContent,omitempty"`
	IsError           bool           `json:"isError"`
}

func toolResultOf(out any, isError bool, er era) toolResult {
	text := ""
	res := toolResult{Content: []contentBlock{{Type: "text"}}, IsError: isError}
	if isError {
		if err, ok := out.(error); ok {
			text = err.Error()
		} else {
			text = fmt.Sprint(out)
		}
	} else {
		b, err := json.Marshal(out)
		if err != nil {
			text = fmt.Sprintf("结果序列化失败: %v", err)
			res.IsError = true
		} else {
			text = string(b)
			res.StructuredContent = out
		}
	}
	res.Content[0].Text = text
	if er == eraModern {
		res.ResultType = "complete"
	}
	return res
}

// objectSchema 生成 JSON Schema（2020-12，省略 $schema）。
func objectSchema(props map[string]any, required ...string) json.RawMessage {
	m := map[string]any{
		"type":                 "object",
		"properties":           props,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		m["required"] = required
	}
	b, _ := json.Marshal(m)
	return b
}

func prop(typ, desc string) map[string]any {
	return map[string]any{"type": typ, "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{
		"type":        "string",
		"description": desc,
		"enum":        values,
	}
}

func intProp(desc string, def, min, max int) map[string]any {
	return map[string]any{
		"type":        "integer",
		"description": desc,
		"default":     def,
		"minimum":     min,
		"maximum":     max,
	}
}

var reTokenName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,16}$`)

func validTokenName(s string) bool { return reTokenName.MatchString(s) }

// sanitizeName 仅用于 serverInfo 展示，不用于校验。
func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		}
		if b.Len() >= 16 {
			break
		}
	}
	if b.Len() == 0 {
		return "address"
	}
	return b.String()
}

func (s *Server) base() string {
	if s.baseURL == "" {
		return "http://<未配置 PUBLIC_BASE_URL>"
	}
	return s.baseURL
}

func pushURL(base, raw string) string   { return base + "/h/" + raw }
func mcpURL(base, raw string) string    { return base + "/h/" + raw + "/mcp" }
func recentURL(base, raw string) string { return base + "/h/" + raw + "/recent" }

func allowState(v int) string {
	switch v {
	case store.AllowOn:
		return "on"
	case store.AllowOff:
		return "off"
	default:
		return "unknown"
	}
}

func statusOK(status string) bool {
	switch status {
	case store.StatusOK, store.StatusFailed, store.StatusSkippedDisabled:
		return true
	default:
		return false
	}
}

func validDeliveryStatus(status string) bool {
	switch status {
	case store.StatusQueued, store.StatusSending, store.StatusOK, store.StatusFailed, store.StatusSkippedDisabled:
		return true
	default:
		return false
	}
}

func deliveryView(d *store.Delivery) map[string]any {
	return map[string]any{
		"req_id":      d.ReqID,
		"status":      d.Status,
		"attempts":    d.Attempts,
		"fallback":    d.Fallback,
		"qq_code":     d.QQCode,
		"reason":      d.Error,
		"msg_type":    d.MsgType,
		"source":      d.SourceFormat,
		"token_id":    d.TokenID,
		"target_id":   d.TargetID,
		"created_at":  timeString(d.CreatedAt),
		"finished_at": timeString(d.FinishedAt),
	}
}

func deliveryDetail(d *store.Delivery) map[string]any {
	out := deliveryView(d)
	out["payload_bytes"] = d.PayloadBytes
	out["payload_truncated"] = d.Truncated
	if len(d.Payload) > 0 {
		out["payload_preview"] = preview(string(d.Payload), 2000)
	}
	return out
}

// addressView 是 get_address 与 list_tokens 共用的地址结构，避免两个工具字段不一致。
func addressView(tok *store.PushToken, target *store.Target) map[string]any {
	status := "active"
	if tok.RevokedAt != nil {
		status = "revoked"
	}
	out := map[string]any{
		"id":         tok.ID,
		"name":       tok.Name,
		"token_hint": tok.TokenHint,
		"status":     status,
		"created_at": timeString(tok.CreatedAt),
	}
	if tok.RevokedAt != nil {
		out["revoked_at"] = timeString(*tok.RevokedAt)
	}
	if target != nil {
		out["target"] = targetView(target)
	}
	return out
}

func timeString(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}

func preview(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func (s *Server) tools(sc scope) []toolDef {
	if sc == scopeToken {
		return s.tokenTools()
	}
	return s.adminTools()
}
