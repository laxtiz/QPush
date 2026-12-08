package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"
	"time"

	"qpush/internal/event"
	"qpush/internal/qq"
	"qpush/internal/store"
)

// interactionEvent 是 INTERACTION_CREATE 的事件体。
type interactionEvent struct {
	ID     string `json:"id"` // interaction_id（不带事件名前缀）
	Type   int    `json:"type"`
	Scene  string `json:"scene"`
	Chat   int    `json:"chat_type"`
	User   string `json:"user_openid"`
	Group  string `json:"group_openid"`
	Member string `json:"group_member_openid"`
	Data   struct {
		Type     int `json:"type"`
		Resolved struct {
			ButtonData string `json:"button_data"`
			ButtonID   string `json:"button_id"`
		} `json:"resolved"`
	} `json:"data"`
	Timestamp string `json:"timestamp"`
}

// RegisterInteractions 注册按钮互动处理器。
func RegisterInteractions(r *event.Router, h *CommandHandler, log *slog.Logger) {
	r.On("INTERACTION_CREATE", func(ctx context.Context, ev event.Event) {
		var d interactionEvent
		if err := json.Unmarshal(ev.D, &d); err != nil {
			log.Warn("解析互动事件失败", "err", err)
			return
		}
		// 只有消息按钮 / 快捷菜单需要回应
		if d.Type != 11 && d.Type != 12 {
			return
		}

		// 必须在 3 秒内回应，否则客户端一直 loading；先回应再处理业务
		go func(id string) {
			ictx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if err := h.client.RespondInteraction(ictx, id, 0); err != nil {
				log.Warn("回应互动失败", "interaction_id", id, "code", qq.ErrorCode(err), "err", err)
			}
		}(d.ID)

		cmd := strings.TrimSpace(d.Data.Resolved.ButtonData)
		if cmd == "" {
			return
		}

		targetType, openid := store.TypeUser, d.User
		if d.Scene == "group" {
			targetType, openid = store.TypeGroup, d.Group
		}
		if openid == "" {
			log.Debug("互动事件缺少目标 openid", "scene", d.Scene)
			return
		}

		target, err := h.store.EnsureTarget(ctx, targetType, openid, "")
		if err != nil {
			log.Error("互动：写入目标失败", "err", err)
			return
		}

		// 复用同一套命令实现
		parsedCmd, args := splitCommand(cleanContent(cmd))
		if parsedCmd == "" {
			return
		}
		res := h.exec(ctx, target, parsedCmd, args)
		if res.text == "" {
			return
		}

		// 注意：PUT 用 d.ID（不带前缀），发消息的 event_id 用最外层事件 id
		msgID := h.replyEvent(ctx, target, res.text, ev.ID, h.buildKeyboard(ctx, target, parsedCmd, args))
		if res.recallAfter > 0 {
			h.scheduleRecall(ctx, target, msgID, res.recallAfter)
		}
		log.Info("互动已处理", "scene", d.Scene, "command", parsedCmd, "interaction_id", d.ID)
	})
}
