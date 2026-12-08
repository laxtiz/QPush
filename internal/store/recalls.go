package store

import (
	"context"
	"time"
)

// 撤回任务状态
const (
	RecallPending = "pending"
	RecallOK      = "ok"
	RecallExpired = "expired"
	RecallFailed  = "failed"
)

// PendingRecall 是一条待撤回消息。
// 平台限制：消息发送后 2 分钟内可撤回，因此 DueAt 之后的重试窗口有限。
type PendingRecall struct {
	ID         int64
	TargetType string
	OpenID     string
	MessageID  string
	DueAt      time.Time
	Status     string
	Attempts   int
	LastError  string
	CreatedAt  time.Time
}

// AddPendingRecall 登记一条撤回任务；同一 message_id 只登记一次。
func (s *Store) AddPendingRecall(ctx context.Context, targetType, openid, messageID string, dueAt time.Time) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT OR IGNORE INTO pending_recalls (target_type, openid, message_id, due_at, status, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
	`, targetType, openid, messageID, dueAt.Unix(), RecallPending, time.Now().Unix())
	return err
}

// DueRecalls 返回已到期且仍待处理的撤回任务。
func (s *Store) DueRecalls(ctx context.Context, now time.Time, limit int) ([]PendingRecall, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, target_type, openid, message_id, due_at, status, attempts, last_error, created_at
		FROM pending_recalls
		WHERE status = ? AND due_at <= ?
		ORDER BY due_at LIMIT ?
	`, RecallPending, now.Unix(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PendingRecall
	for rows.Next() {
		var r PendingRecall
		var dueAt, createdAt int64
		if err := rows.Scan(&r.ID, &r.TargetType, &r.OpenID, &r.MessageID,
			&dueAt, &r.Status, &r.Attempts, &r.LastError, &createdAt); err != nil {
			return nil, err
		}
		r.DueAt = time.Unix(dueAt, 0)
		r.CreatedAt = time.Unix(createdAt, 0)
		out = append(out, r)
	}
	return out, rows.Err()
}

// RetryRecall 记录一次失败，任务保持 pending。
func (s *Store) RetryRecall(ctx context.Context, id int64, lastError string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE pending_recalls SET attempts = attempts + 1, last_error = ? WHERE id = ?
	`, lastError, id)
	return err
}

// FinishRecall 把任务置为终态。
func (s *Store) FinishRecall(ctx context.Context, id int64, status, lastError string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE pending_recalls
		SET status = ?, last_error = ?, attempts = attempts + 1, finished_at = ?
		WHERE id = ?
	`, status, lastError, time.Now().Unix(), id)
	return err
}

// GetRecallByMessageID 查询某条消息的撤回任务（测试与排查用）。
func (s *Store) GetRecallByMessageID(ctx context.Context, messageID string) (*PendingRecall, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, target_type, openid, message_id, due_at, status, attempts, last_error, created_at
		FROM pending_recalls WHERE message_id = ?
	`, messageID)

	var r PendingRecall
	var dueAt, createdAt int64
	if err := row.Scan(&r.ID, &r.TargetType, &r.OpenID, &r.MessageID,
		&dueAt, &r.Status, &r.Attempts, &r.LastError, &createdAt); err != nil {
		return nil, err
	}
	r.DueAt = time.Unix(dueAt, 0)
	r.CreatedAt = time.Unix(createdAt, 0)
	return &r, nil
}

// PurgeRecalls 删除已结束且早于 before 的撤回记录。
func (s *Store) PurgeRecalls(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		DELETE FROM pending_recalls WHERE status != ? AND finished_at < ?
	`, RecallPending, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
