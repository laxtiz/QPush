package event

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"
)

// Event 是事件总线的统一表示，与来源（webhook / websocket）无关。
type Event struct {
	Source string          // webhook | websocket，仅用于日志与记录
	ID     string          // 事件 id（QQ 实际为 "TYPE:hash" 形式）
	Op     int             // 0 = Dispatch
	T      string          // 事件名，如 GROUP_AT_MESSAGE_CREATE
	S      int64           // 序列号（仅 WS）
	D      json.RawMessage // 事件体
	Raw    []byte          // 完整原始帧（WS 为整帧，Webhook 为完整 body）
}

// HandlerFunc 处理某类事件。
type HandlerFunc func(ctx context.Context, ev Event)

// Router 是唯一的事件入口：去重 → 记录原始载荷 → 分发。
type Router struct {
	log   *slog.Logger
	raw   *RawRecorder
	dedup *Deduper

	mu       sync.RWMutex
	handlers map[string][]HandlerFunc
}

// NewRouter 创建事件总线。
func NewRouter(log *slog.Logger, raw *RawRecorder) *Router {
	return &Router{
		log:      log,
		raw:      raw,
		dedup:    NewDeduper(10 * time.Minute),
		handlers: make(map[string][]HandlerFunc),
	}
}

// On 注册事件处理器。
func (r *Router) On(eventName string, h HandlerFunc) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.handlers[eventName] = append(r.handlers[eventName], h)
}

// Route 接收一个事件并处理。
func (r *Router) Route(ctx context.Context, ev Event) {
	if ev.Op != 0 {
		r.log.Debug("忽略非 dispatch 消息", "source", ev.Source, "op", ev.Op)
		return
	}
	if ev.T == "" {
		r.log.Warn("dispatch 缺少 t 字段", "source", ev.Source, "id", ev.ID)
		return
	}

	key := dedupKey(ev)
	if r.dedup.Seen(key) {
		r.log.Debug("事件被去重", "source", ev.Source, "type", ev.T, "key", key)
		return
	}

	// 先记录完整原始帧，再解析：即使后续解析出错也留有证据
	rawFrame := ev.Raw
	if len(rawFrame) == 0 {
		rawFrame = ev.D
	}
	r.raw.Record(ev.Source, ev.T, rawFrame)

	r.log.Info("收到事件",
		"source", ev.Source,
		"type", ev.T,
		"event_id", ev.ID,
		"fields", summarize(ev.D))

	r.mu.RLock()
	handlers := append([]HandlerFunc(nil), r.handlers[ev.T]...)
	r.mu.RUnlock()

	for _, h := range handlers {
		h(ctx, ev)
	}
}

func (r *Router) handlersFor(t string) []HandlerFunc {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]HandlerFunc(nil), r.handlers[t]...)
}

// dedupKey 优先用事件 id。
// 实测：QQ 的事件 id 本身就是 "TYPE:hash" 形式，因此不再额外拼事件名。
func dedupKey(ev Event) string {
	if ev.ID != "" {
		return ev.ID
	}
	return ev.T + ":sha:" + shortHash(ev.D)
}

// summarize 提取常用字段用于日志，便于对照真实载荷。
// 这里刻意保持「宽松解析」：字段不存在时不会报错，只留空。
func summarize(d json.RawMessage) map[string]any {
	var probe struct {
		ID             string `json:"id"`
		GroupID        string `json:"group_id"`
		GroupOpenID    string `json:"group_openid"`
		OpenID         string `json:"openid"`
		UnionGroupID   string `json:"union_group_openid"`
		Timestamp      any    `json:"timestamp"`
		Content        string `json:"content"`
		MessageType    any    `json:"message_type"`
		OpMemberOpenID string `json:"op_member_openid"`
		Author         *struct {
			ID           string `json:"id"`
			UserOpenID   string `json:"user_openid"`
			MemberOpenID string `json:"member_openid"`
			Username     string `json:"username"`
			MemberRole   string `json:"member_role"`
			Bot          bool   `json:"bot"`
		} `json:"author"`
		Mentions []struct {
			ID           string `json:"id"`
			MemberOpenID string `json:"member_openid"`
			IsYou        bool   `json:"is_you"`
			Scope        string `json:"scope"`
			Bot          bool   `json:"bot"`
		} `json:"mentions"`
	}
	out := map[string]any{}
	if err := json.Unmarshal(d, &probe); err != nil {
		out["parse_error"] = err.Error()
		return out
	}

	if probe.ID != "" {
		out["id"] = probe.ID
	}
	if probe.GroupID != "" {
		out["group_id"] = probe.GroupID
	}
	if probe.GroupOpenID != "" {
		out["group_openid"] = probe.GroupOpenID
	}
	if probe.OpenID != "" {
		out["openid"] = probe.OpenID
	}
	if probe.UnionGroupID != "" {
		out["union_group_openid"] = probe.UnionGroupID
	}
	if probe.OpMemberOpenID != "" {
		out["op_member_openid"] = probe.OpMemberOpenID
	}
	if probe.Timestamp != nil {
		out["timestamp"] = probe.Timestamp
	}
	if probe.MessageType != nil {
		out["message_type"] = probe.MessageType
	}
	if probe.Content != "" {
		out["content"] = truncateRunes(probe.Content, 80)
	}
	if a := probe.Author; a != nil {
		if a.UserOpenID != "" {
			out["author_user_openid"] = a.UserOpenID
		}
		if a.MemberOpenID != "" {
			out["author_member_openid"] = a.MemberOpenID
		}
		if a.Username != "" {
			out["author_username"] = a.Username
		}
		if a.MemberRole != "" {
			out["author_member_role"] = a.MemberRole
		}
		out["author_bot"] = a.Bot
	}
	if len(probe.Mentions) > 0 {
		atMe := false
		for _, m := range probe.Mentions {
			if m.IsYou {
				atMe = true
				break
			}
		}
		out["mentions"] = len(probe.Mentions)
		out["at_me"] = atMe
	}
	return out
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// Deduper 是进程内的 TTL 去重器。
// 后续接入 SQLite 后替换为持久化实现，接口保持不变。
type Deduper struct {
	ttl  time.Duration
	mu   sync.Mutex
	seen map[string]time.Time
}

// NewDeduper 创建去重器。
func NewDeduper(ttl time.Duration) *Deduper {
	return &Deduper{ttl: ttl, seen: make(map[string]time.Time)}
}

// Seen 若 key 在 TTL 内已出现过则返回 true，否则登记并返回 false。
func (d *Deduper) Seen(key string) bool {
	now := time.Now()

	d.mu.Lock()
	defer d.mu.Unlock()

	if at, ok := d.seen[key]; ok && now.Sub(at) < d.ttl {
		return true
	}
	d.seen[key] = now

	// 轻量清理：条目过多时顺带清掉过期项
	if len(d.seen) > 4096 {
		for k, at := range d.seen {
			if now.Sub(at) >= d.ttl {
				delete(d.seen, k)
			}
		}
	}
	return false
}
