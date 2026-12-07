package mq

import (
	"context"
	"log/slog"
	"time"

	"qpush/internal/push"
	"qpush/internal/store"
)

// Worker 串行消费投递队列。
// 队列只是调度手段，数据库才是事实来源：进程重启后从 deliveries 恢复未完成项。
type Worker struct {
	store  *store.Store
	sender *push.Sender
	log    *slog.Logger
	ch     chan string
}

// New 创建 worker。
func New(st *store.Store, sender *push.Sender, log *slog.Logger, size int) *Worker {
	if size <= 0 {
		size = 256
	}
	return &Worker{
		store:  st,
		sender: sender,
		log:    log,
		ch:     make(chan string, size),
	}
}

// Enqueue 入队；队列满时返回 false（调用方应返回 503，记录仍保留为 queued）。
func (w *Worker) Enqueue(reqID string) bool {
	select {
	case w.ch <- reqID:
		return true
	default:
		return false
	}
}

// Run 先恢复未完成投递，再持续消费。
func (w *Worker) Run(ctx context.Context) {
	w.recover(ctx)

	sweep := time.NewTicker(30 * time.Second)
	defer sweep.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case reqID := <-w.ch:
			w.process(ctx, reqID)
		case <-sweep.C:
			// 兜底：把仍处于 queued 的记录重新入队（单 goroutine，重复处理安全）
			w.recover(ctx)
		}
	}
}

func (w *Worker) recover(ctx context.Context) {
	pending, err := w.store.PendingDeliveries(ctx, 200)
	if err != nil {
		w.log.Error("恢复未完成投递失败", "err", err)
		return
	}
	if len(pending) > 0 {
		w.log.Info("恢复未完成投递", "count", len(pending))
	}
	for _, d := range pending {
		select {
		case w.ch <- d.ReqID:
		default:
			w.log.Warn("队列已满，剩余未完成投递稍后重试", "req_id", d.ReqID)
			return
		}
	}
}

func (w *Worker) process(ctx context.Context, reqID string) {
	d, err := w.store.GetDelivery(ctx, reqID)
	if err != nil {
		w.log.Error("读取投递记录失败", "req_id", reqID, "err", err)
		return
	}
	if d.Status == store.StatusOK || d.Status == store.StatusFailed || d.Status == store.StatusSkippedDisabled {
		return // 已完成
	}

	if d.TargetID <= 0 {
		_ = w.store.SetDeliveryStatus(ctx, reqID, store.StatusFailed, "", "缺少目标", false, 0)
		return
	}
	target, err := w.store.GetTargetByID(ctx, d.TargetID)
	if err != nil {
		_ = w.store.SetDeliveryStatus(ctx, reqID, store.StatusFailed, "", "目标不存在: "+err.Error(), false, 0)
		return
	}

	msg, err := push.ParseNative(d.Payload)
	if err != nil {
		_ = w.store.SetDeliveryStatus(ctx, reqID, store.StatusFailed, "", "payload 解析失败: "+err.Error(), false, 0)
		return
	}

	_ = w.store.SetDeliveryStatus(ctx, reqID, store.StatusSending, d.QQCode, d.Error, d.Fallback, d.Attempts)

	start := time.Now()
	res := w.sender.Send(ctx, push.Request{
		ReqID:   reqID,
		Target:  target,
		Message: msg,
	})

	if err := w.store.SetDeliveryStatus(ctx, reqID, res.Status, res.QQCode, res.Error, res.Fallback, res.Attempts); err != nil {
		w.log.Error("更新投递状态失败", "req_id", reqID, "err", err)
	}

	w.log.Info("投递完成",
		"req_id", reqID,
		"status", res.Status,
		"target", target.Type+":"+target.OpenID,
		"fallback", res.Fallback,
		"attempts", res.Attempts,
		"latency_ms", time.Since(start).Milliseconds())
}
