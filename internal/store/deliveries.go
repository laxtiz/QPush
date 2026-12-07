package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// 投递状态
const (
	StatusQueued          = "queued"
	StatusSending         = "sending"
	StatusOK              = "ok"
	StatusFailed          = "failed"
	StatusSkippedDisabled = "skipped_disabled"
)

// Delivery 是一条入站推送的留档记录。
// TokenID / TargetID 为 0 表示没有关联（数据库中存 NULL）。
type Delivery struct {
	ID           int64
	ReqID        string
	TokenID      int64
	TargetID     int64
	SourceFormat string
	MsgType      int
	Status       string
	Attempts     int
	Fallback     bool
	QQCode       string
	Error        string
	Payload      []byte
	PayloadBytes int
	Truncated    bool
	CreatedAt    time.Time
	FinishedAt   time.Time
}

// CreateDelivery 写入一条 queued 记录。
func (s *Store) CreateDelivery(ctx context.Context, d *Delivery) error {
	_, err := s.db.ExecContext(ctx, `
		INSERT INTO deliveries (req_id, token_id, target_id, source_format, msg_type, status,
		                        attempts, fallback, qq_code, error, payload, payload_bytes, truncated,
		                        created_at, finished_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, d.ReqID, nullableID(d.TokenID), nullableID(d.TargetID), d.SourceFormat, d.MsgType, d.Status,
		d.Attempts, boolToInt(d.Fallback), d.QQCode, d.Error, d.Payload, d.PayloadBytes, boolToInt(d.Truncated),
		d.CreatedAt.Unix(), timeToUnix(d.FinishedAt))
	if err != nil {
		return fmt.Errorf("写入投递记录失败: %w", err)
	}
	return nil
}

// SetDeliveryStatus 更新状态；终态时写入 finished_at。
func (s *Store) SetDeliveryStatus(ctx context.Context, reqID, status, qqCode, errMsg string, fallback bool, attempts int) error {
	finished := int64(0)
	switch status {
	case StatusOK, StatusFailed, StatusSkippedDisabled:
		finished = time.Now().Unix()
	}
	_, err := s.db.ExecContext(ctx, `
		UPDATE deliveries
		SET status = ?, qq_code = ?, error = ?, fallback = ?, attempts = ?, finished_at = ?
		WHERE req_id = ?
	`, status, qqCode, errMsg, boolToInt(fallback), attempts, finished, reqID)
	return err
}

// GetDelivery 按 req_id 查询。
func (s *Store) GetDelivery(ctx context.Context, reqID string) (*Delivery, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload, payload_bytes, truncated,
		       created_at, finished_at
		FROM deliveries WHERE req_id = ?
	`, reqID)

	var d Delivery
	var fallback, truncated int
	var createdAt, finishedAt int64
	err := row.Scan(&d.ID, &d.ReqID, &d.TokenID, &d.TargetID, &d.SourceFormat, &d.MsgType, &d.Status,
		&d.Attempts, &fallback, &d.QQCode, &d.Error, &d.Payload, &d.PayloadBytes, &truncated,
		&createdAt, &finishedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	d.Fallback = fallback != 0
	d.Truncated = truncated != 0
	d.CreatedAt = time.Unix(createdAt, 0)
	d.FinishedAt = unixToTime(finishedAt)
	return &d, nil
}

// RecentDeliveries 返回某 token（tokenID=0 表示不过滤）最近的记录。
func (s *Store) RecentDeliveries(ctx context.Context, tokenID int64, limit int) ([]Delivery, error) {
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	query := `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload_bytes, created_at, finished_at
		FROM deliveries
		%s
		ORDER BY id DESC LIMIT ?`
	where := ""
	args := []any{}
	if tokenID > 0 {
		where = "WHERE token_id = ?"
		args = append(args, tokenID)
	}
	args = append(args, limit)

	rows, err := s.db.QueryContext(ctx, fmt.Sprintf(query, where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Delivery
	for rows.Next() {
		var d Delivery
		var fallback int
		var createdAt, finishedAt int64
		if err := rows.Scan(&d.ID, &d.ReqID, &d.TokenID, &d.TargetID, &d.SourceFormat, &d.MsgType, &d.Status,
			&d.Attempts, &fallback, &d.QQCode, &d.Error, &d.PayloadBytes, &createdAt, &finishedAt); err != nil {
			return nil, err
		}
		d.Fallback = fallback != 0
		d.CreatedAt = time.Unix(createdAt, 0)
		d.FinishedAt = unixToTime(finishedAt)
		out = append(out, d)
	}
	return out, rows.Err()
}

// PendingDeliveries 返回未完成的投递（启动恢复与兜底重试用）。
func (s *Store) PendingDeliveries(ctx context.Context, limit int) ([]Delivery, error) {
	if limit <= 0 {
		limit = 200
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload_bytes, created_at, finished_at
		FROM deliveries
		WHERE status IN ('queued', 'sending')
		ORDER BY id LIMIT ?
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Delivery
	for rows.Next() {
		var d Delivery
		var fallback int
		var createdAt, finishedAt int64
		if err := rows.Scan(&d.ID, &d.ReqID, &d.TokenID, &d.TargetID, &d.SourceFormat, &d.MsgType, &d.Status,
			&d.Attempts, &fallback, &d.QQCode, &d.Error, &d.PayloadBytes, &createdAt, &finishedAt); err != nil {
			return nil, err
		}
		d.Fallback = fallback != 0
		d.CreatedAt = time.Unix(createdAt, 0)
		d.FinishedAt = unixToTime(finishedAt)
		out = append(out, d)
	}
	return out, rows.Err()
}

// PurgeDeliveries 删除早于 before 的记录，返回删除条数。
func (s *Store) PurgeDeliveries(ctx context.Context, before time.Time) (int64, error) {
	res, err := s.db.ExecContext(ctx, `DELETE FROM deliveries WHERE created_at < ?`, before.Unix())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func nullableID(v int64) any {
	if v <= 0 {
		return nil
	}
	return v
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func timeToUnix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}
