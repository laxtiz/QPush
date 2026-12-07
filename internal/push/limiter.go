package push

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// Limiter 按「单关系 20 条/分钟」做最小间隔限速（约 3 秒/条）。
//
// 说明：官方额度是 20 条/分钟/关系，这里用固定间隔近似实现，
// 简单且足以避免触发频控；精确的令牌桶留给后续迭代。
type Limiter struct {
	interval time.Duration

	mu   sync.Mutex
	last map[int64]time.Time
}

// NewLimiter 创建限速器；interval<=0 时使用默认 3 秒。
func NewLimiter(interval time.Duration) *Limiter {
	if interval <= 0 {
		interval = 3 * time.Second
	}
	return &Limiter{interval: interval, last: make(map[int64]time.Time)}
}

// Wait 阻塞到允许发送为止。
func (l *Limiter) Wait(ctx context.Context, key int64) error {
	l.mu.Lock()
	next := l.last[key].Add(l.interval)
	l.mu.Unlock()

	now := time.Now()
	delay := next.Sub(now)
	if delay <= 0 {
		l.mark(key)
		return nil
	}

	select {
	case <-ctx.Done():
		return fmt.Errorf("等待发送间隔时被取消: %w", ctx.Err())
	case <-time.After(delay):
		l.mark(key)
		return nil
	}
}

func (l *Limiter) mark(key int64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.last[key] = time.Now()
}
