package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"qpush/internal/store"
)

func (s *Server) adminTools() []toolDef {
	return []toolDef{
		s.toolSendMessageGlobal(),
		s.toolListTargets(),
		s.toolListTokens(),
		s.toolCreateToken(),
		s.toolRevokeToken(),
		s.toolListDeliveriesGlobal(),
		s.toolGetDelivery(),
	}
}

func (s *Server) toolSendMessageGlobal() toolDef {
	return toolDef{
		name: "send_message",
		def: tool{
			Name:  "send_message",
			Title: "向指定目标发送 QQ 消息",
			Description: "向一个已采集的目标（user:<openid> 或 group:<openid>）发送消息。目标必须已出现在 list_targets 中；" +
				"不能向未采集的 openid 发送。text、markdown、card 必须且只能提供一个。默认异步返回 req_id，可传 wait_seconds(0-20) 等待。" +
				"失败会自动降级（card → markdown → text）；qq_code=40034105 表示目标关闭了主动消息，重试无效。",
			InputSchema: objectSchema(map[string]any{
				"target":       prop("string", "目标，格式 user:<openid> 或 group:<openid>；必须是已采集目标"),
				"text":         prop("string", "纯文本内容（msg_type=0）；与 markdown、card 互斥"),
				"markdown":     prop("string", "QQ Markdown 内容（msg_type=2）；与 text、card 互斥"),
				"card":         cardSchema(),
				"wait_seconds": intProp("等待最终投递状态的最大秒数；0 表示不等待。最长 20 秒", 0, 0, 20),
			}, "target"),
		},
		run: func(ctx context.Context, _ *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a sendArgs
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			target, err := s.resolveTarget(ctx, a.Target)
			if err != nil {
				return nil, err
			}
			return s.runSend(ctx, nil, target, args)
		},
	}
}

func (s *Server) resolveTarget(ctx context.Context, spec string) (*store.Target, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, toolErrf("缺少 target，格式为 user:<openid> 或 group:<openid>")
	}
	kind, openid, ok := strings.Cut(spec, ":")
	openid = strings.TrimSpace(openid)
	if !ok || openid == "" {
		return nil, toolErrf("target 格式应为 user:<openid> 或 group:<openid>")
	}
	if kind != store.TypeUser && kind != store.TypeGroup {
		return nil, toolErrf("target 类型只能是 user 或 group")
	}
	t, err := s.store.GetTargetByOpenID(ctx, openid)
	if errors.Is(err, store.ErrNotFound) {
		return nil, toolErrf("目标 %s:%s 尚未被采集；先让机器人收到一条该目标的消息（私聊或群内 @）", kind, openid)
	}
	if err != nil {
		return nil, toolErrf("查询目标失败: %v", err)
	}
	if t.Type != kind {
		return nil, toolErrf("目标 %s 的实际类型是 %s，与 target 中的 %s 不一致", openid, t.Type, kind)
	}
	return t, nil
}

func (s *Server) toolListTargets() toolDef {
	return toolDef{
		name: "list_targets",
		def: tool{
			Name:        "list_targets",
			Title:       "列出已采集目标",
			Description: "列出机器人已采集的 QQ 目标（user / group），包含主动推送权限状态 allow_proactive（on/off/unknown）与群的接收模式 recv_msg_setting。目标只能由真实事件采集，不能手工创建。",
			InputSchema: objectSchema(map[string]any{
				"type":   enumProp("只列出指定类型；留空表示全部", store.TypeUser, store.TypeGroup),
				"limit":  intProp("返回条数", 50, 1, 200),
				"offset": intProp("分页偏移", 0, 0, 1000000),
			}),
			Annotations: &toolAnnotations{ReadOnlyHint: true},
		},
		run: func(ctx context.Context, _ *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a struct {
				Type   string `json:"type"`
				Limit  int    `json:"limit"`
				Offset int    `json:"offset"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			if a.Type != "" && a.Type != store.TypeUser && a.Type != store.TypeGroup {
				return nil, toolErrf("type 只能是 user 或 group")
			}
			items, err := s.store.ListTargets(ctx)
			if err != nil {
				return nil, toolErrf("查询目标失败: %v", err)
			}
			filtered := make([]store.Target, 0, len(items))
			for _, t := range items {
				if a.Type == "" || t.Type == a.Type {
					filtered = append(filtered, t)
				}
			}
			page, total := paginateTargets(filtered, a.Limit, a.Offset)
			out := make([]map[string]any, 0, len(page))
			for i := range page {
				out = append(out, targetView(&page[i]))
			}
			return map[string]any{"count": len(out), "total": total, "items": out}, nil
		},
	}
}

func paginateTargets(items []store.Target, limit, offset int) ([]store.Target, int) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if offset < 0 {
		offset = 0
	}
	if offset >= len(items) {
		return nil, len(items)
	}
	end := offset + limit
	if end > len(items) {
		end = len(items)
	}
	return items[offset:end], len(items)
}

func targetView(t *store.Target) map[string]any {
	return map[string]any{
		"id":               t.ID,
		"type":             t.Type,
		"openid":           t.OpenID,
		"display_name":     t.DisplayName,
		"allow_proactive":  allowState(t.AllowProactive),
		"allow_source":     t.AllowSource,
		"allow_checked_at": timeString(t.AllowCheckedAt),
		"last_error_code":  t.LastErrorCode,
		"recv_msg_setting": t.RecvMsgSetting,
		"last_seen":        timeString(t.LastSeen),
		"created_at":       timeString(t.CreatedAt),
	}
}

func (s *Server) toolListTokens() toolDef {
	return toolDef{
		name: "list_tokens",
		def: tool{
			Name:  "list_tokens",
			Title: "列出推送地址",
			Description: "列出推送 token（地址）。数据库只保存 token 哈希，因此只能看到前 6 位 hint，无法还原完整推送 URL；" +
				"要获得完整 URL 请用 create_token 新建。每项返回与 get_address 相同的 address 结构：id / name / token_hint / status / created_at / target。",
			InputSchema: objectSchema(map[string]any{
				"include_revoked": prop("boolean", "是否包含已撤销的地址（默认 false）"),
				"target_openid":   prop("string", "只列出某个目标名下的地址"),
				"limit":           intProp("返回条数", 50, 1, 200),
				"offset":          intProp("分页偏移", 0, 0, 1000000),
			}),
			Annotations: &toolAnnotations{ReadOnlyHint: true},
		},
		run: func(ctx context.Context, _ *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a struct {
				IncludeRevoked bool   `json:"include_revoked"`
				TargetOpenID   string `json:"target_openid"`
				Limit          int    `json:"limit"`
				Offset         int    `json:"offset"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			items, err := s.store.ListTokens(ctx)
			if err != nil {
				return nil, toolErrf("查询地址失败: %v", err)
			}
			filtered := make([]store.TokenWithTarget, 0, len(items))
			for _, it := range items {
				if !a.IncludeRevoked && it.RevokedAt != nil {
					continue
				}
				if a.TargetOpenID != "" && it.Target.OpenID != a.TargetOpenID {
					continue
				}
				filtered = append(filtered, it)
			}
			if a.Limit <= 0 {
				a.Limit = 50
			}
			if a.Limit > 200 {
				a.Limit = 200
			}
			if a.Offset < 0 {
				a.Offset = 0
			}
			total := len(filtered)
			if a.Offset >= total {
				filtered = nil
			} else {
				end := a.Offset + a.Limit
				if end > total {
					end = total
				}
				filtered = filtered[a.Offset:end]
			}
			out := make([]map[string]any, 0, len(filtered))
			for _, it := range filtered {
				out = append(out, tokenView(it))
			}
			return map[string]any{"count": len(out), "total": total, "items": out}, nil
		},
	}
}

func tokenView(t store.TokenWithTarget) map[string]any {
	return addressView(&t.PushToken, &t.Target)
}

func (s *Server) toolCreateToken() toolDef {
	return toolDef{
		name: "create_token",
		def: tool{
			Name:  "create_token",
			Title: "创建推送地址（敏感）",
			Description: "为已采集目标创建新的推送地址。第一次调用不要传 confirm：只返回预览，不产生任何副作用；" +
				"向用户说明将创建什么并取得同意后，再传 confirm=true 才会真正创建，并一次性返回完整 push_url 与 mcp_url。" +
				"token 只显示一次，数据库只保存哈希，丢失后只能撤销重建。",
			InputSchema: objectSchema(map[string]any{
				"openid":  prop("string", "目标 openid，必须在 list_targets 中存在"),
				"name":    map[string]any{"type": "string", "description": "地址别名，1-16 位字母、数字、下划线或短横线", "pattern": "^[A-Za-z0-9_-]{1,16}$"},
				"type":    enumProp("可选：用户或群；省略时使用目标自身的类型", store.TypeUser, store.TypeGroup),
				"confirm": prop("boolean", "必须为 true 才真正创建；省略或 false 只返回预览"),
			}, "openid", "name"),
			Annotations: &toolAnnotations{DestructiveHint: true},
		},
		run: func(ctx context.Context, _ *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a struct {
				OpenID  string `json:"openid"`
				Name    string `json:"name"`
				Type    string `json:"type"`
				Confirm bool   `json:"confirm"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			a.OpenID = strings.TrimSpace(a.OpenID)
			a.Name = strings.TrimSpace(a.Name)
			if a.OpenID == "" {
				return nil, toolErrf("缺少 openid")
			}
			if !validTokenName(a.Name) {
				return nil, toolErrf("name 只能包含字母、数字、下划线或短横线，长度 1-16")
			}

			target, err := s.store.GetTargetByOpenID(ctx, a.OpenID)
			if errors.Is(err, store.ErrNotFound) {
				return nil, toolErrf("目标 %s 尚未被采集；先让机器人收到一条消息", a.OpenID)
			}
			if err != nil {
				return nil, toolErrf("查询目标失败: %v", err)
			}
			if a.Type != "" && a.Type != store.TypeUser && a.Type != store.TypeGroup {
				return nil, toolErrf("type 只能是 user 或 group")
			}
			if a.Type != "" && a.Type != target.Type {
				return nil, toolErrf("目标实际类型是 %s，与 type=%s 不一致", target.Type, a.Type)
			}

			if !a.Confirm {
				preview := map[string]any{
					"target": map[string]any{"type": target.Type, "openid": target.OpenID, "display_name": target.DisplayName},
					"name":   a.Name,
				}
				if existing, err := s.store.FindTokenByName(ctx, target.ID, a.Name); err == nil {
					preview["conflict"] = "已存在同名有效地址（hint=" + existing.TokenHint + "）"
					return map[string]any{
						"status":  "conflict",
						"action":  "create_token",
						"preview": preview,
						"next":    "如需重建，先用 revoke_token 撤销同名地址；否则换一个 name",
					}, nil
				}
				preview["push_url_will_be_shown_once"] = true
				return map[string]any{
					"status":  "confirmation_required",
					"action":  "create_token",
					"preview": preview,
					"next":    "向用户确认影响后，传 confirm=true 再次调用才会创建",
				}, nil
			}

			if existing, err := s.store.FindTokenByName(ctx, target.ID, a.Name); err == nil {
				return nil, toolErrf("已存在名为 %s 的有效地址（hint=%s）；如需重建请先 revoke_token", a.Name, existing.TokenHint)
			}
			raw, err := store.NewRawToken()
			if err != nil {
				return nil, toolErrf("生成 token 失败: %v", err)
			}
			if _, err := s.store.CreateToken(ctx, target.ID, a.Name, raw); err != nil {
				return nil, toolErrf("创建地址失败: %v", err)
			}
			s.log.Info("MCP 创建推送地址",
				"token_hint", store.HintToken(raw), "name", a.Name, "target", target.Type+":"+target.OpenID)

			base := s.base()
			return map[string]any{
				"status":     "created",
				"name":       a.Name,
				"token":      raw,
				"token_hint": store.HintToken(raw),
				"push_url":   pushURL(base, raw),
				"mcp_url":    mcpURL(base, raw),
				"recent_url": recentURL(base, raw),
				"target": map[string]any{
					"type": target.Type, "openid": target.OpenID, "display_name": target.DisplayName,
				},
				"note": "token 只显示这一次；数据库只保存哈希，丢失后只能撤销重建",
			}, nil
		},
	}
}

func (s *Server) toolRevokeToken() toolDef {
	return toolDef{
		name: "revoke_token",
		def: tool{
			Name:  "revoke_token",
			Title: "撤销推送地址（敏感）",
			Description: "撤销一个推送地址，撤销后使用该地址的外部推送与 MCP 连接立即失效，且不可恢复。" +
				"用 token_id 或 openid+name 指定。第一次调用不要传 confirm：只返回将被撤销的对象（预览）；取得用户同意后传 confirm=true 执行。" +
				"按 name 撤销会命中该目标下所有同名有效地址（正常只会有一条，因为 MCP 创建时检查重名）；不支持一次性撤销某个目标的全部地址，必须逐个指定。",
			InputSchema: objectSchema(map[string]any{
				"token_id": map[string]any{"type": "integer", "description": "地址 ID（来自 list_tokens）"},
				"openid":   prop("string", "目标 openid（与 name 一起使用）"),
				"name":     prop("string", "地址别名（与 openid 一起使用）"),
				"confirm":  prop("boolean", "必须为 true 才真正撤销；省略或 false 只返回预览"),
			}),
			Annotations: &toolAnnotations{DestructiveHint: true},
		},
		run: func(ctx context.Context, _ *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a struct {
				TokenID int64  `json:"token_id"`
				OpenID  string `json:"openid"`
				Name    string `json:"name"`
				Confirm bool   `json:"confirm"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			a.OpenID = strings.TrimSpace(a.OpenID)
			a.Name = strings.TrimSpace(a.Name)
			byID := a.TokenID > 0
			byName := a.OpenID != "" || a.Name != ""
			if byID == byName {
				return nil, toolErrf("需要且只能指定 token_id，或 openid+name 两者")
			}
			if byName && (a.OpenID == "" || a.Name == "") {
				return nil, toolErrf("按别名撤销需要同时提供 openid 与 name")
			}

			var preview map[string]any
			var targetID int64
			if byID {
				t, err := s.store.GetTokenByID(ctx, a.TokenID)
				if errors.Is(err, store.ErrNotFound) {
					return nil, toolErrf("token_id=%d 不存在", a.TokenID)
				}
				if err != nil {
					return nil, toolErrf("查询地址失败: %v", err)
				}
				if t.RevokedAt != nil {
					return nil, toolErrf("token_id=%d 已经是撤销状态", a.TokenID)
				}
				preview = map[string]any{
					"id": t.ID, "token_hint": t.TokenHint, "name": t.Name,
					"created_at": timeString(t.CreatedAt),
				}
				targetID = t.TargetID
			} else {
				t, err := s.store.GetTargetByOpenID(ctx, a.OpenID)
				if errors.Is(err, store.ErrNotFound) {
					return nil, toolErrf("目标 %s 不存在", a.OpenID)
				}
				if err != nil {
					return nil, toolErrf("查询目标失败: %v", err)
				}
				tok, err := s.store.FindTokenByName(ctx, t.ID, a.Name)
				if errors.Is(err, store.ErrNotFound) {
					return nil, toolErrf("目标 %s 下没有名为 %s 的有效地址", a.OpenID, a.Name)
				}
				if err != nil {
					return nil, toolErrf("查询地址失败: %v", err)
				}
				preview = map[string]any{
					"id": tok.ID, "token_hint": tok.TokenHint, "name": tok.Name,
					"created_at": timeString(tok.CreatedAt),
				}
				targetID = t.ID
			}
			if t, err := s.store.GetTargetByID(ctx, targetID); err == nil {
				preview["target"] = map[string]any{"type": t.Type, "openid": t.OpenID}
			}

			if !a.Confirm {
				return map[string]any{
					"status":  "confirmation_required",
					"action":  "revoke_token",
					"preview": preview,
					"next":    "向用户确认影响后，传 confirm=true 再次调用才会撤销",
				}, nil
			}

			var n int64
			var err error
			if byID {
				n, err = s.store.RevokeTokenByID(ctx, a.TokenID)
			} else {
				n, err = s.store.RevokeTokensByName(ctx, targetID, a.Name)
			}
			if err != nil {
				return nil, toolErrf("撤销失败: %v", err)
			}
			if n == 0 {
				return nil, toolErrf("没有撤销任何地址（可能已被撤销）")
			}
			hint, _ := preview["token_hint"].(string)
			s.log.Info("MCP 撤销推送地址", "token_hint", hint, "count", n)
			return map[string]any{
				"status":  "revoked",
				"revoked": n,
				"address": preview,
			}, nil
		},
	}
}

func (s *Server) toolListDeliveriesGlobal() toolDef {
	return toolDef{
		name: "list_deliveries",
		def: tool{
			Name:        "list_deliveries",
			Title:       "查询全局投递日志",
			Description: "按时间倒序查询所有推送地址的投递记录。可按 token_id、target_openid、status 过滤；返回 req_id、状态、错误码、fallback、尝试次数与时间。需要 payload 时再用 get_delivery。",
			InputSchema: objectSchema(map[string]any{
				"token_id":      map[string]any{"type": "integer", "description": "只查某个推送地址（ID 来自 list_tokens）"},
				"target_openid": prop("string", "只查某个目标的投递记录"),
				"status":        enumProp("只返回指定状态；留空表示全部", store.StatusQueued, store.StatusSending, store.StatusOK, store.StatusFailed, store.StatusSkippedDisabled),
				"limit":         intProp("返回条数", 20, 1, 100),
				"offset":        intProp("分页偏移", 0, 0, 1000000),
			}),
			Annotations: &toolAnnotations{ReadOnlyHint: true},
		},
		run: func(ctx context.Context, _ *store.PushToken, _ *store.Target, args json.RawMessage) (any, error) {
			var a struct {
				TokenID      int64  `json:"token_id"`
				TargetOpenID string `json:"target_openid"`
				Status       string `json:"status"`
				Limit        int    `json:"limit"`
				Offset       int    `json:"offset"`
			}
			if err := decodeArgs(args, &a); err != nil {
				return nil, toolErrf("参数不合法: %v", err)
			}
			if a.Status != "" && !validDeliveryStatus(a.Status) {
				return nil, toolErrf("status 不合法，可选：queued/sending/ok/failed/skipped_disabled")
			}
			q := store.DeliveryQuery{TokenID: a.TokenID, Status: a.Status, Limit: a.Limit, Offset: a.Offset}
			if a.TargetOpenID != "" {
				t, err := s.store.GetTargetByOpenID(ctx, strings.TrimSpace(a.TargetOpenID))
				if errors.Is(err, store.ErrNotFound) {
					return nil, toolErrf("目标 %s 未采集", a.TargetOpenID)
				}
				if err != nil {
					return nil, toolErrf("查询目标失败: %v", err)
				}
				q.TargetID = t.ID
			}
			if a.TokenID > 0 {
				if _, err := s.store.GetTokenByID(ctx, a.TokenID); errors.Is(err, store.ErrNotFound) {
					return nil, toolErrf("token_id=%d 不存在", a.TokenID)
				}
			}
			items, err := s.store.ListDeliveries(ctx, q)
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
