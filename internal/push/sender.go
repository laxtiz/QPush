package push

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"qpush/internal/qq"
	"qpush/internal/store"
)

// Result 是一次投递的结果。
type Result struct {
	Status    string // store.StatusOK / StatusFailed / StatusSkippedDisabled
	QQCode    string
	Error     string
	Fallback  bool
	Attempts  int
	Delivered bool
	MessageID string // 平台返回的消息 ID，可用于撤回
}

// Request 是一次发送请求。Passive 为 nil 表示主动消息。
type Request struct {
	ReqID   string
	Target  *store.Target
	Message Message
	Passive *qq.Passive
}

// Sender 是所有出站消息的唯一入口（命令回复与外部推送共用）。
type Sender struct {
	client   *qq.Client
	store    *store.Store
	log      *slog.Logger
	limiter  *Limiter
	precheck bool
	ttl      time.Duration

	reportMu   sync.Mutex
	lastReport map[int64]time.Time
}

// NewSender 创建发送器。
func NewSender(client *qq.Client, st *store.Store, log *slog.Logger, precheck bool, ttl time.Duration) *Sender {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	return &Sender{
		client:     client,
		store:      st,
		log:        log,
		limiter:    NewLimiter(3 * time.Second),
		precheck:   precheck,
		ttl:        ttl,
		lastReport: make(map[int64]time.Time),
	}
}

// Send 执行一次发送，内部处理预检、限速、降级与错误报告。
func (s *Sender) Send(ctx context.Context, req Request) Result {
	active := req.Passive == nil
	res := Result{}

	if active {
		s.refreshAllow(ctx, req.Target)
		if req.Target.AllowProactive == store.AllowOff {
			s.log.Info("跳过投递：目标未开启主动推送",
				"req_id", req.ReqID, "target", targetLabel(req.Target))
			return Result{Status: store.StatusSkippedDisabled, Error: "push_disabled"}
		}
		if err := s.limiter.Wait(ctx, req.Target.ID); err != nil {
			return Result{Status: store.StatusFailed, Error: err.Error()}
		}
	}

	msg := req.Message

	res.Attempts = 1
	if sent, err := s.sendOnce(ctx, req.Target, msg, req.Passive); err != nil {
		// 目标关闭主动推送：不降级、不发错误报告
		if active && qq.ErrorCode(err) == "40034105" {
			res.Status = store.StatusFailed
			res.QQCode = "40034105"
			res.Error = "push_disabled"
			s.markAllowOff(ctx, req.Target)
			s.log.Warn("主动推送被拒绝，标记为关闭",
				"req_id", req.ReqID, "target", targetLabel(req.Target), "code", res.QQCode)
			return res
		}

		// 非文本 → 按降级链重试：卡片 → Markdown → 纯文本
		if msg.Kind != KindText {
			firstCode := qq.ErrorCode(err)
			for _, fb := range fallbacks(msg) {
				res.Attempts++
				if sent, err2 := s.sendOnce(ctx, req.Target, fb, req.Passive); err2 == nil {
					res.Status = store.StatusOK
					res.Fallback = true
					res.Delivered = true
					res.MessageID = sent.ID
					s.markAllowOn(ctx, req.Target)
					s.log.Info("降级后发送成功",
						"req_id", req.ReqID, "from", msg.Kind.String(), "to", fb.Kind.String(), "qq_code", firstCode)
					return res
				} else {
					err = err2
				}
			}
		}

		// 最终失败
		res.Status = store.StatusFailed
		res.QQCode = qq.ErrorCode(err)
		res.Error = err.Error()
		s.store.UpdateLastError(ctx, req.Target.ID, res.QQCode)
		s.log.Error("发送失败", "req_id", req.ReqID, "target", targetLabel(req.Target),
			"qq_code", res.QQCode, "err", err)

		if active {
			s.sendErrorReport(ctx, req.Target, req.ReqID)
		}
		return res
	} else {
		res.MessageID = sent.ID
	}

	// 成功
	res.Status = store.StatusOK
	res.Delivered = true
	s.markAllowOn(ctx, req.Target)
	return res
}

func (s *Sender) sendOnce(ctx context.Context, t *store.Target, m Message, p *qq.Passive) (*qq.SendResult, error) {
	out := qq.OutgoingMessage{}
	out.Keyboard = m.Keyboard

	switch m.Kind {
	case KindText:
		out.MsgType = qq.MsgTypeText
		out.Content = m.Content
	case KindMarkdown:
		out.MsgType = qq.MsgTypeMarkdown
		out.Markdown = NormalizeImageSizes(m.Markdown)
	case KindCard:
		out.MsgType = qq.MsgTypeCard
		out.Card = &qq.Card{
			Type: "tuwen",
			Content: qq.CardContent{
				Title:       m.Card.Title,
				Description: m.Card.Description,
				URL:         m.Card.URL,
				PicURL:      m.Card.PicURL,
			},
		}
	default:
		return nil, fmt.Errorf("不支持的消息类型: %v", m.Kind)
	}

	switch t.Type {
	case store.TypeGroup:
		return s.client.SendGroup(ctx, t.OpenID, out, p)
	case store.TypeUser:
		return s.client.SendC2C(ctx, t.OpenID, out, p)
	default:
		return nil, fmt.Errorf("未知目标类型: %s", t.Type)
	}
}

// refreshAllow 按 TTL 刷新主动推送权限（只查接口，不发消息）。
func (s *Sender) refreshAllow(ctx context.Context, t *store.Target) {
	if !s.precheck || t == nil {
		return
	}
	if t.AllowProactive != store.AllowUnknown && time.Since(t.AllowCheckedAt) < s.ttl {
		return
	}

	allow := store.AllowUnknown
	switch t.Type {
	case store.TypeUser:
		info, err := s.client.UserInfo(ctx, t.OpenID)
		if err != nil {
			s.log.Debug("查询用户权限失败", "openid", t.OpenID, "err", err)
			return
		}
		if info.AllowProactiveMsg != nil {
			allow = boolToAllow(*info.AllowProactiveMsg)
		}
	case store.TypeGroup:
		state, err := s.client.GroupBotState(ctx, t.OpenID)
		if err != nil {
			s.log.Debug("查询群权限失败", "openid", t.OpenID, "err", err)
			return
		}
		if state.AllowProactiveMsg != nil {
			allow = boolToAllow(*state.AllowProactiveMsg)
		}
		if state.RecvMsgSetting != t.RecvMsgSetting {
			t.RecvMsgSetting = state.RecvMsgSetting
			_ = s.store.UpdateRecvSetting(ctx, t.ID, state.RecvMsgSetting)
		}
	}

	if allow == store.AllowUnknown {
		return
	}
	t.AllowProactive = allow
	t.AllowCheckedAt = time.Now()
	_ = s.store.UpdateAllow(ctx, t.ID, allow, "api")
}

func (s *Sender) markAllowOn(ctx context.Context, t *store.Target) {
	t.AllowProactive = store.AllowOn
	t.AllowCheckedAt = time.Now()
	_ = s.store.UpdateAllow(ctx, t.ID, store.AllowOn, "send_result")
}

func (s *Sender) markAllowOff(ctx context.Context, t *store.Target) {
	t.AllowProactive = store.AllowOff
	t.AllowCheckedAt = time.Now()
	_ = s.store.UpdateAllow(ctx, t.ID, store.AllowOff, "send_result")
	_ = s.store.UpdateLastError(ctx, t.ID, "40034105")
}

// sendErrorReport 发送一条带 ReqID 的错误报告（60 秒冷却）。
func (s *Sender) sendErrorReport(ctx context.Context, t *store.Target, reqID string) {
	s.reportMu.Lock()
	if last, ok := s.lastReport[t.ID]; ok && time.Since(last) < time.Minute {
		s.reportMu.Unlock()
		s.log.Debug("错误报告处于冷却期，跳过", "req_id", reqID, "target", targetLabel(t))
		return
	}
	s.lastReport[t.ID] = time.Now()
	s.reportMu.Unlock()

	text := fmt.Sprintf("⚠️ 消息推送失败\n日志ID: %s\n请将日志ID提供给管理员排查", reqID)
	_, err := s.sendOnce(ctx, t, Message{Kind: KindText, Content: text}, nil)
	if err != nil {
		s.log.Error("错误报告发送失败", "req_id", reqID, "target", targetLabel(t), "qq_code", qq.ErrorCode(err))
	}
}

func boolToAllow(v bool) int {
	if v {
		return store.AllowOn
	}
	return store.AllowOff
}

func targetLabel(t *store.Target) string {
	if t == nil {
		return ""
	}
	return t.Type + ":" + t.OpenID
}
