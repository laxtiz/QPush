package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"qpush/internal/ingest"
	"qpush/internal/store"
)

type cardArgs struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	PicURL      string `json:"pic_url"`
}

type sendArgs struct {
	Text        string    `json:"text"`
	Markdown    string    `json:"markdown"`
	Card        *cardArgs `json:"card"`
	WaitSeconds int       `json:"wait_seconds"`
	// Target 仅全局 MCP 使用：user:<openid> / group:<openid>。
	Target string `json:"target"`
}

func decodeArgs(args json.RawMessage, v any) error {
	if len(args) == 0 || string(args) == "null" {
		args = json.RawMessage("{}")
	}
	return json.Unmarshal(args, v)
}

// buildSendPayload 把 MCP 参数转成与 HTTP 推送完全一致的 native payload。
func buildSendPayload(a sendArgs) ([]byte, error) {
	hasText := strings.TrimSpace(a.Text) != ""
	hasMarkdown := strings.TrimSpace(a.Markdown) != ""
	hasCard := a.Card != nil

	count := 0
	for _, v := range []bool{hasText, hasMarkdown, hasCard} {
		if v {
			count++
		}
	}
	switch {
	case count == 0:
		return nil, toolErrf("需要且只能提供 text、markdown、card 之一")
	case count > 1:
		return nil, toolErrf("text、markdown、card 只能提供一个")
	}

	switch {
	case hasText:
		return json.Marshal(map[string]any{
			"msg_type": 0,
			"content":  a.Text,
		})
	case hasMarkdown:
		return json.Marshal(map[string]any{
			"msg_type": 2,
			"markdown": map[string]any{"content": a.Markdown},
		})
	default:
		return json.Marshal(map[string]any{
			"msg_type": 8,
			"card": map[string]any{
				"type": "tuwen",
				"content": map[string]any{
					"title":       a.Card.Title,
					"description": a.Card.Description,
					"url":         a.Card.URL,
					"pic_url":     a.Card.PicURL,
				},
			},
		})
	}
}

func (s *Server) runSend(ctx context.Context, tok *store.PushToken, target *store.Target, args json.RawMessage) (any, error) {
	var a sendArgs
	if err := decodeArgs(args, &a); err != nil {
		return nil, toolErrf("参数不合法: %v", err)
	}
	if target == nil {
		return nil, toolErrf("缺少推送目标")
	}

	payload, err := buildSendPayload(a)
	if err != nil {
		return nil, err
	}
	if len(payload) > ingest.MaxPayload {
		return nil, toolErrf("消息体超过 %d 字节上限", ingest.MaxPayload)
	}

	d, err := s.ingest.Submit(ctx, tok, target, "mcp", payload)
	if err != nil {
		var pe *ingest.PayloadError
		if errors.As(err, &pe) {
			return nil, toolErrf("内容不合法: %v", pe.Err)
		}
		return nil, toolErrf("写入投递记录失败: %v", err)
	}

	if a.WaitSeconds > 0 {
		d = s.waitDelivery(ctx, d.ReqID, a.WaitSeconds)
	}

	out := map[string]any{
		"ok":       true,
		"delivery": deliveryView(d),
		"target": map[string]any{
			"type":   target.Type,
			"openid": target.OpenID,
		},
	}
	switch d.Status {
	case store.StatusOK:
		out["delivered"] = true
	case store.StatusFailed, store.StatusSkippedDisabled:
		out["delivered"] = false
	default:
		out["pending"] = true
	}
	return out, nil
}

// waitDelivery 轮询到终态或超时（最多 20 秒）。
func (s *Server) waitDelivery(ctx context.Context, reqID string, seconds int) *store.Delivery {
	if seconds < 0 {
		seconds = 0
	}
	if seconds > 20 {
		seconds = 20
	}
	deadline := time.Now().Add(time.Duration(seconds) * time.Second)

	var last *store.Delivery
	for {
		if d, err := s.store.GetDelivery(ctx, reqID); err == nil {
			last = d
			if statusOK(d.Status) {
				return d
			}
		}
		if time.Now().After(deadline) {
			if last == nil {
				last = &store.Delivery{ReqID: reqID, Status: store.StatusQueued}
			}
			return last
		}
		select {
		case <-ctx.Done():
			if last == nil {
				last = &store.Delivery{ReqID: reqID, Status: store.StatusQueued}
			}
			return last
		case <-time.After(250 * time.Millisecond):
		}
	}
}
