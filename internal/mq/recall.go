package mq

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"qpush/internal/qq"
	"qpush/internal/store"
)

// MessageDeleter 是撤回消息所需的最小接口，*qq.Client 实现它。
type MessageDeleter interface {
	DeleteUserMessage(ctx context.Context, userOpenID, messageID string) error
	DeleteGroupMessage(ctx context.Context, groupOpenID, messageID string) error
}

// RecallWorker 消费 pending_recalls，在到期后撤回消息。
// 任务落库而非内存定时器：进程重启后仍能在平台 2 分钟时限内补撤。
type RecallWorker struct {
	store       *store.Store
	deleter     MessageDeleter
	log         *slog.Logger
	interval    time.Duration
	retryWindow time.Duration // DueAt 之后还能重试多久（平台硬上限 2 分钟）
	now         func() time.Time
	lastPurge   time.Time
}

// NewRecallWorker 创建撤回 worker。
func NewRecallWorker(st *store.Store, deleter MessageDeleter, log *slog.Logger) *RecallWorker {
	return &RecallWorker{
		store:       st,
		deleter:     deleter,
		log:         log,
		interval:    5 * time.Second,
		retryWindow: 50 * time.Second,
		now:         time.Now,
	}
}

// Run 启动时先扫一次（补撤重启前的任务），之后按 interval 轮询。
func (w *RecallWorker) Run(ctx context.Context) {
	w.sweep(ctx)

	ticker := time.NewTicker(w.interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			w.sweep(ctx)
		}
	}
}

func (w *RecallWorker) sweep(ctx context.Context) {
	items, err := w.store.DueRecalls(ctx, w.now(), 20)
	if err != nil {
		w.log.Error("查询撤回任务失败", "err", err)
		return
	}

	for _, it := range items {
		if w.now().After(it.DueAt.Add(w.retryWindow)) {
			_ = w.store.FinishRecall(ctx, it.ID, store.RecallExpired, "retry window elapsed")
			w.log.Warn("撤回超时，已放弃", "message_id", it.MessageID, "target_type", it.TargetType)
			continue
		}

		var err error
		switch it.TargetType {
		case store.TypeUser:
			err = w.deleter.DeleteUserMessage(ctx, it.OpenID, it.MessageID)
		case store.TypeGroup:
			err = w.deleter.DeleteGroupMessage(ctx, it.OpenID, it.MessageID)
		default:
			err = fmt.Errorf("未知目标类型 %q", it.TargetType)
		}

		code := qq.ErrorCode(err)
		switch {
		case err == nil, code == "40064009", code == "40064010":
			// 已撤回（被成员或本机器人）也视为完成
			_ = w.store.FinishRecall(ctx, it.ID, store.RecallOK, "")
			w.log.Info("消息已撤回", "message_id", it.MessageID, "target_type", it.TargetType)
		case code == "40064004":
			_ = w.store.FinishRecall(ctx, it.ID, store.RecallExpired, code)
			w.log.Warn("撤回失败：已超出平台时限", "message_id", it.MessageID)
		case code == "40062003":
			_ = w.store.FinishRecall(ctx, it.ID, store.RecallFailed, code)
			w.log.Warn("撤回失败：无操作权限", "message_id", it.MessageID)
		default:
			_ = w.store.RetryRecall(ctx, it.ID, err.Error())
			w.log.Warn("撤回失败，稍后重试", "message_id", it.MessageID, "code", code, "err", err)
		}
	}

	// 已结束的记录保留 7 天，便于排查，之后清理
	if w.now().Sub(w.lastPurge) > time.Hour {
		w.lastPurge = w.now()
		if n, err := w.store.PurgeRecalls(ctx, w.now().Add(-7*24*time.Hour)); err == nil && n > 0 {
			w.log.Debug("已清理撤回记录", "count", n)
		}
	}
}
