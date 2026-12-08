package handler

import (
	"context"
	"encoding/json"
	"log/slog"

	"qpush/internal/event"
	"qpush/internal/store"
)

// RegisterWelcome 在「添加好友」「机器人入群」时用被动回复送出按钮菜单。
// 使用 event_id 被动窗口，不消耗主动消息额度，也不受 allow_proactive 限制。
func RegisterWelcome(r *event.Router, h *CommandHandler, log *slog.Logger) {
	r.On("FRIEND_ADD", func(ctx context.Context, ev event.Event) {
		var d struct {
			OpenID string `json:"openid"`
		}
		if err := json.Unmarshal(ev.D, &d); err != nil || d.OpenID == "" {
			return
		}
		target, err := h.store.EnsureTarget(ctx, store.TypeUser, d.OpenID, "")
		if err != nil {
			log.Error("欢迎语：写入用户失败", "err", err)
			return
		}
		text := "👋 **欢迎使用 QPush**\n\n" +
			"- 点下方按钮即可使用，无需输入命令\n" +
			"- 也可以直接发送 `/help`\n" +
			"- 外部推送需要先发送 `/addr create <别名>` 获取推送地址"
		h.replyEvent(ctx, target, text, ev.ID, h.buildKeyboard(ctx, target, "/help", nil))
		log.Info("已向新好友发送欢迎菜单")
	})

	r.On("GROUP_ADD_ROBOT", func(ctx context.Context, ev event.Event) {
		var d struct {
			GroupOpenID string `json:"group_openid"`
		}
		if err := json.Unmarshal(ev.D, &d); err != nil || d.GroupOpenID == "" {
			return
		}
		target, err := h.store.EnsureTarget(ctx, store.TypeGroup, d.GroupOpenID, "")
		if err != nil {
			log.Error("欢迎语：写入群失败", "err", err)
			return
		}
		text := "👋 **QPush 已加入本群**\n\n" +
			"- 点下方按钮即可使用，无需输入命令\n" +
			"- 文本命令需 @机器人，例如 `@云笺 /help`\n" +
			"- 群主/管理员可发送 `/addr create <别名>` 获取推送地址\n" +
			"- 外部推送需要群内开启「机器人主动在群聊内发言」"
		h.replyEvent(ctx, target, text, ev.ID, h.buildKeyboard(ctx, target, "/help", nil))
		log.Info("已向新群发送欢迎菜单")
	})
}
