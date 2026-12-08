package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"qpush/internal/event"
	"qpush/internal/qq"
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
//
// 首次采集到目标时会异步调用 OpenAPI 拉取用户昵称 / 群名称；
// 每个目标在每个进程生命周期内最多尝试一次，失败不阻塞事件处理，
// 之后可在 /doctor 中手动刷新。
func RegisterTargets(r *event.Router, st *store.Store, client *qq.Client, log *slog.Logger) {
	var attempted sync.Map // key: "user:<openid>" / "group:<openid>"

	handle := func(ctx context.Context, ev event.Event) {
		var d eventData
		if err := json.Unmarshal(ev.D, &d); err != nil {
			log.Warn("解析事件体失败", "type", ev.T, "err", err)
			return
		}

		save := func(typ, openid, hintedName string) {
			if openid == "" {
				return
			}
			_, lookupErr := st.GetTargetByOpenID(ctx, openid)
			isNew := errors.Is(lookupErr, store.ErrNotFound)

			// 已有目标不用事件里的昵称覆盖（以 OpenAPI 拉取的名称为准），
			// 只有新建目标才把事件昵称作为临时值。
			hint := hintedName
			if !isNew {
				hint = ""
			}
			target, err := st.EnsureTarget(ctx, typ, openid, hint)
			if err != nil {
				log.Error("写入目标失败", "type", typ, "err", err)
				return
			}
			if client == nil {
				return
			}
			// 用户：新目标或还没有名称时才拉；群：事件里没有群名，
			// 且历史上可能误存了发言人昵称，因此每进程首次事件都刷新一次。
			if !isNew && target.DisplayName != "" && typ != store.TypeGroup {
				return
			}
			key := typ + ":" + openid
			if _, loaded := attempted.LoadOrStore(key, struct{}{}); loaded && !isNew {
				return
			}
			go fetchDisplayName(st, client, log, target.ID, typ, openid)
		}

		switch ev.T {
		case "C2C_MESSAGE_CREATE", "FRIEND_ADD":
			if d.Author == nil || d.Author.UserOpenID == "" {
				return
			}
			save(store.TypeUser, d.Author.UserOpenID, d.Author.Username)

		case "GROUP_AT_MESSAGE_CREATE", "GROUP_MESSAGE_CREATE", "GROUP_ADD_ROBOT":
			save(store.TypeGroup, d.GroupOpenID, "")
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

// fetchDisplayName 调用 OpenAPI 获取用户昵称 / 群名称并落库。
func fetchDisplayName(st *store.Store, client *qq.Client, log *slog.Logger, targetID int64, typ, openid string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var name string
	switch typ {
	case store.TypeUser:
		info, err := client.UserInfo(ctx, openid)
		if err != nil {
			log.Warn("获取用户昵称失败", "code", qq.ErrorCode(err))
			return
		}
		name = info.Username
	case store.TypeGroup:
		info, err := client.GroupInfo(ctx, openid)
		if err != nil {
			log.Warn("获取群名称失败", "code", qq.ErrorCode(err))
			return
		}
		name = info.GroupName
	default:
		return
	}
	if name == "" {
		return
	}
	if err := st.UpdateDisplayName(ctx, targetID, name); err != nil {
		log.Error("更新目标名称失败", "type", typ, "err", err)
		return
	}
	log.Info("目标名称已刷新", "type", typ)
}
