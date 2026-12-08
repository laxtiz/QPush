package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"qpush/internal/store"
)

func (s *Server) tokenTools() []toolDef {
	return []toolDef{
		s.toolSendMessage(),
		s.toolListDeliveriesToken(),
		s.toolGetDelivery(),
		s.toolGetAddress(),
	}
}

func (s *Server) toolSendMessage() toolDef {
	return toolDef{
		name: "send_message",
		def: tool{
			Name:  "send_message",
			Title: "向本推送地址发送 QQ 消息",
			Description: "向本推送地址绑定的目标发送一条消息。text（纯文本）、markdown（QQ Markdown）、card（图文卡片）必须且只能提供一个。" +
				"发送是异步的：默认立即返回 req_id 与 queued，用 get_delivery 轮询最终状态；也可传 wait_seconds(0-20) 等待。" +
				"失败会自动降级：card → markdown → text。投递结果 status 为 ok/failed/skipped_disabled；" +
				"qq_code=40034105 表示目标关闭了主动消息，重试无效。卡片 title 1-50 字、description 1-200 字、url 与 pic_url 必须 https。",
			InputSchema: objectSchema(map[string]any{
				"text":         prop("string", "纯文本内容（msg_type=0）；与 markdown、card 互斥"),
				"markdown":     prop("string", "QQ Markdown 内容（msg_type=2），支持标题、列表、链接、图片；与 text、card 互斥"),
				"card":         cardSchema(),
				"wait_seconds": intProp("等待最终投递状态的最大秒数；0 表示不等待，立即返回 queued。最长 20 秒", 0, 0, 20),
			}),
		},
		run: s.runSend,
	}
}

func cardSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "图文卡片（tuwen）。与 text、markdown 互斥",
		"properties": map[string]any{
			"title":       map[string]any{"type": "string", "description": "卡片标题，1-50 字", "minLength": 1, "maxLength": 50},
			"description": map[string]any{"type": "string", "description": "卡片描述，1-200 字", "minLength": 1, "maxLength": 200},
			"url":         map[string]any{"type": "string", "description": "点击卡片跳转的 https 链接，不超过 1024 字符", "pattern": "^https://", "maxLength": 1024},
			"pic_url":     map[string]any{"type": "string", "description": "卡片封面图 https 链接，不超过 1024 字符", "pattern": "^https://", "maxLength": 1024},
		},
		"required":             []string{"title", "description", "url", "pic_url"},
		"additionalProperties": false,
	}
}

func (s *Server) toolListDeliveriesToken() toolDef {
	return toolDef{
		name: "list_deliveries",
		def: tool{
			Name:        "list_deliveries",
			Title:       "查询本地址的投递日志",
			Description: "返回本推送地址名下最近的投递记录（按时间倒序）。可看到 status、qq_code、reason、fallback、attempts 与时间。只包含本地址的记录，无法查看其它地址。",
			InputSchema: objectSchema(map[string]any{
				"limit":  intProp("返回条数", 20, 1, 100),
				"offset": intProp("分页偏移，0 表示第一页", 0, 0, 1000000),
				"status": enumProp("只返回指定状态；留空表示全部", store.StatusQueued, store.StatusSending, store.StatusOK, store.StatusFailed, store.StatusSkippedDisabled),
			}),
			Annotations: &toolAnnotations{ReadOnlyHint: true},
		},
		run: func(ctx context.Context, tok *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			if tok == nil {
				return nil, toolErrf("缺少推送地址上下文")
			}
			var a struct {
				Limit  int    `json:"limit"`
				Offset int    `json:"offset"`
				Status string `json:"status"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			if a.Status != "" && !validDeliveryStatus(a.Status) {
				return nil, toolErrf("status 不合法，可选：queued/sending/ok/failed/skipped_disabled")
			}
			items, err := s.store.ListDeliveries(ctx, store.DeliveryQuery{
				TokenID: tok.ID,
				Status:  a.Status,
				Limit:   a.Limit,
				Offset:  a.Offset,
			})
			if err != nil {
				return nil, toolErrf("查询失败: %v", err)
			}
			out := make([]map[string]any, 0, len(items))
			for i := range items {
				out = append(out, deliveryView(&items[i]))
			}
			return map[string]any{"count": len(out), "items": out}, nil
		},
	}
}

func (s *Server) toolGetDelivery() toolDef {
	return toolDef{
		name: "get_delivery",
		def: tool{
			Name:  "get_delivery",
			Title: "查询单条投递",
			Description: "按 req_id 查询一条投递的最终状态、错误码与 payload 预览。支持完整 req_id 或至少 4 位前缀；" +
				"前缀命中多条会报歧义。每个作用域只能查询自己可见的投递（单地址 MCP 仅限本地址）。",
			InputSchema: objectSchema(map[string]any{
				"req_id": map[string]any{"type": "string", "description": "完整 req_id 或至少 4 位前缀", "minLength": 4},
			}, "req_id"),
			Annotations: &toolAnnotations{ReadOnlyHint: true},
		},
		run: func(ctx context.Context, tok *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a struct {
				ReqID string `json:"req_id"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			d, err := s.findDelivery(ctx, tok, a.ReqID)
			if err != nil {
				return nil, err
			}
			return deliveryDetail(d), nil
		},
	}
}

func (s *Server) toolGetAddress() toolDef {
	return toolDef{
		name: "get_address",
		def: tool{
			Name:        "get_address",
			Title:       "查询本推送地址信息",
			Description: "返回与 list_tokens 相同的 address 结构：id / name / token_hint / status / created_at / target（目标类型、openid、display_name、主动推送权限、群的接收模式）。出于安全考虑不回显完整推送 token；本端点的 URL 就是凭证。",
			InputSchema: objectSchema(map[string]any{}),
			Annotations: &toolAnnotations{ReadOnlyHint: true},
		},
		run: func(_ context.Context, tok *store.PushToken, target *store.Target, _ json.RawMessage) (any, error) {
			if tok == nil {
				return nil, toolErrf("缺少推送地址上下文")
			}
			return addressView(tok, target), nil
		},
	}
}

// findDelivery 按当前作用域查找投递，再读取完整记录（含 payload）。
func (s *Server) findDelivery(ctx context.Context, tok *store.PushToken, reqID string) (*store.Delivery, error) {
	reqID = strings.TrimSpace(strings.ToLower(reqID))
	if len(reqID) < 4 {
		return nil, toolErrf("req_id 至少需要 4 位；也可以传完整的 16 位 req_id")
	}

	var (
		d   *store.Delivery
		err error
	)
	if tok != nil {
		d, err = s.store.FindDeliveryByTokenPrefix(ctx, tok.ID, reqID)
	} else {
		d, err = s.store.FindDeliveryByPrefix(ctx, 0, reqID)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return nil, toolErrf("没有找到 req_id 以 %s 开头的投递记录", reqID)
	case errors.Is(err, store.ErrAmbiguous):
		return nil, toolErrf("前缀 %s 匹配到多条投递记录，请提供更长的 req_id", reqID)
	case err != nil:
		return nil, toolErrf("查询失败: %v", err)
	}

	full, err := s.store.GetDelivery(ctx, d.ReqID)
	if err != nil {
		return nil, toolErrf("读取投递详情失败: %v", err)
	}
	return full, nil
}
