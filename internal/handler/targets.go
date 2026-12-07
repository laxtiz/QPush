package handler

import (
	"context"
	"encoding/json"
	"log/slog"

	"qpush/internal/event"
	"qpush/internal/store"
)

// eventData 是各事件体里我们关心的字段（共同子集）。
type eventData struct {
	GroupOpenID string `json:"group_openid"`
	OpenID      string `json:"openid"`
	Author      *struct {
		ID           string `json:"id"`
		UserOpenID   string `json:"user_openid"`
		MemberOpenID string `json:"member_openid"`
		Username     string `json:"username"`
		MemberNick   string `json:"member_nickname"`
	} `json:"author"`
}

// RegisterTargets 注册「把事件里的 openid 自动落库」的处理器。
//
// 这是 openid 的唯一获取途径：QQ 不提供按 QQ 号查询 openid 的接口，
// 只能从用户/群主动产生的事件里采集。
func RegisterTargets(r *event.Router, st *store.Store, log *slog.Logger) {
	handle := func(ctx context.Context, ev event.Event) {
		var d eventData
		if err := json.Unmarshal(ev.D, &d); err != nil {
			log.Warn("解析事件体失败", "type", ev.T, "err", err)
			return
		}

		switch ev.T {
		case "C2C_MESSAGE_CREATE", "FRIEND_ADD":
			if d.Author == nil || d.Author.UserOpenID == "" {
				return
			}
			if _, err := st.EnsureTarget(ctx, store.TypeUser, d.Author.UserOpenID, d.Author.Username); err != nil {
				log.Error("写入用户目标失败", "err", err)
			}

		case "GROUP_AT_MESSAGE_CREATE", "GROUP_MESSAGE_CREATE", "GROUP_ADD_ROBOT":
			if d.GroupOpenID == "" {
				return
			}
			if _, err := st.EnsureTarget(ctx, store.TypeGroup, d.GroupOpenID, ""); err != nil {
				log.Error("写入群目标失败", "err", err)
			}
		}
	}

	for _, name := range []string{
		"C2C_MESSAGE_CREATE",
		"FRIEND_ADD",
		"GROUP_AT_MESSAGE_CREATE",
		"GROUP_MESSAGE_CREATE",
		"GROUP_ADD_ROBOT",
	} {
		r.On(name, handle)
	}
}
