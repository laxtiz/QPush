// Package ingest 是所有入站推送的唯一落库入口。
//
// HTTP（POST /h/{token}）与 MCP（send_message）都走这里：
// 解析 native payload → 写入 deliveries(queued) → 入队 worker。
// 发送、降级、预检与熔断仍然只发生在 push.Sender。
package ingest

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"qpush/internal/logx"
	"qpush/internal/push"
	"qpush/internal/store"
)

// MaxPayload 是单条入站请求体上限（HTTP 与 MCP 共用）。
const MaxPayload = 64 << 10 // 64 KiB

// PayloadError 表示 native payload 不合法；Error() 保留 push.ParseNative 的原文。
type PayloadError struct {
	Err error
}

func (e *PayloadError) Error() string { return e.Err.Error() }
func (e *PayloadError) Unwrap() error { return e.Err }

// Enqueuer 抽象 worker 的入队行为，测试可注入假实现。
type Enqueuer interface {
	Enqueue(reqID string) bool
}

// Ingest 负责把一条 payload 变成可投递记录。
type Ingest struct {
	store *store.Store
	queue Enqueuer
	log   *slog.Logger
}

// New 创建 Ingest。
func New(st *store.Store, q Enqueuer, log *slog.Logger) *Ingest {
	return &Ingest{store: st, queue: q, log: log}
}

// Submit 解析 payload、写入投递记录并尽量入队。
//
// tok 可以为 nil（全局 MCP 直接向已采集目标发送时没有推送 token）。
// 返回的 Delivery 状态为 queued；业务成败由 worker 后续写入。
func (in *Ingest) Submit(ctx context.Context, tok *store.PushToken, target *store.Target, sourceFormat string, payload []byte) (*store.Delivery, error) {
	if target == nil {
		return nil, fmt.Errorf("缺少目标")
	}

	msg, err := push.ParseNative(payload)
	if err != nil {
		return nil, &PayloadError{Err: err}
	}

	tokenID := int64(0)
	tokenHint := ""
	if tok != nil {
		tokenID = tok.ID
		tokenHint = tok.TokenHint
	}

	reqID := logx.ReqID()
	d := &store.Delivery{
		ReqID:        reqID,
		TokenID:      tokenID,
		TargetID:     target.ID,
		SourceFormat: sourceFormat,
		MsgType:      msgTypeOf(msg.Kind),
		Status:       store.StatusQueued,
		Payload:      payload,
		PayloadBytes: len(payload),
		CreatedAt:    time.Now(),
	}
	if err := in.store.CreateDelivery(ctx, d); err != nil {
		in.log.Error("写入投递记录失败", "req_id", reqID, "err", err)
		return nil, err
	}

	if in.queue != nil && !in.queue.Enqueue(reqID) {
		in.log.Warn("队列已满，投递将在下一轮兜底重试", "req_id", reqID)
	}

	in.log.Info("收到入站推送",
		"req_id", reqID,
		"source", sourceFormat,
		"token_hint", tokenHint,
		"target", target.Type+":"+target.OpenID,
		"msg_type", d.MsgType,
		"bytes", len(payload))

	return d, nil
}

func msgTypeOf(k push.Kind) int {
	switch k {
	case push.KindMarkdown:
		return 2
	case push.KindCard:
		return 8
	default:
		return 0
	}
}
