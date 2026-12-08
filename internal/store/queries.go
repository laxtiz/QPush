package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// ListTokensByTarget 列出某目标下未撤销的 token。
func (s *Store) ListTokensByTarget(ctx context.Context, targetID int64) ([]PushToken, error) {
	return s.listTokensByTarget(ctx, targetID, 0, 0)
}

// ListTokensByTargetPage 分页列出某目标下未撤销的 token。
func (s *Store) ListTokensByTargetPage(ctx context.Context, targetID int64, limit, offset int) ([]PushToken, error) {
	if limit <= 0 || limit > 50 {
		limit = 8
	}
	if offset < 0 {
		offset = 0
	}
	return s.listTokensByTarget(ctx, targetID, limit, offset)
}

func (s *Store) listTokensByTarget(ctx context.Context, targetID int64, limit, offset int) ([]PushToken, error) {
	query := `
		SELECT id, token_hint, target_id, name, created_at
		FROM push_tokens
		WHERE target_id = ? AND revoked_at IS NULL
		ORDER BY id`
	args := []any{targetID}
	if limit > 0 {
		query += ` LIMIT ? OFFSET ?`
		args = append(args, limit, offset)
	}

	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []PushToken
	for rows.Next() {
		var t PushToken
		var createdAt int64
		if err := rows.Scan(&t.ID, &t.TokenHint, &t.TargetID, &t.Name, &createdAt); err != nil {
			return nil, err
		}
		t.CreatedAt = time.Unix(createdAt, 0)
		out = append(out, t)
	}
	return out, rows.Err()
}

// FindTokenByName 在某目标下按名字查找未撤销 token。
func (s *Store) FindTokenByName(ctx context.Context, targetID int64, name string) (*PushToken, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, token_hint, target_id, name, created_at
		FROM push_tokens
		WHERE target_id = ? AND name = ? AND revoked_at IS NULL
		ORDER BY id DESC LIMIT 1
	`, targetID, name)

	var t PushToken
	var createdAt int64
	if err := row.Scan(&t.ID, &t.TokenHint, &t.TargetID, &t.Name, &createdAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	t.CreatedAt = time.Unix(createdAt, 0)
	return &t, nil
}

// DeliveryStats 统计某目标自 since 起的投递情况。
func (s *Store) DeliveryStats(ctx context.Context, targetID int64, since time.Time) (total, ok, failed, skipped int64, err error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT
			COUNT(*),
			COALESCE(SUM(CASE WHEN status = 'ok' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'failed' THEN 1 ELSE 0 END), 0),
			COALESCE(SUM(CASE WHEN status = 'skipped_disabled' THEN 1 ELSE 0 END), 0)
		FROM deliveries
		WHERE target_id = ? AND created_at >= ?
	`, targetID, since.Unix())

	if err := row.Scan(&total, &ok, &failed, &skipped); err != nil {
		return 0, 0, 0, 0, err
	}
	return total, ok, failed, skipped, nil
}

// RecentDeliveriesByTarget 返回某目标最近的投递记录。
func (s *Store) RecentDeliveriesByTarget(ctx context.Context, targetID int64, limit int) ([]Delivery, error) {
	if limit <= 0 || limit > 50 {
		limit = 10
	}
	return s.recentDeliveriesByTarget(ctx, targetID, limit, 0)
}

// RecentDeliveriesByTargetPage 分页返回某目标的投递记录。
func (s *Store) RecentDeliveriesByTargetPage(ctx context.Context, targetID int64, limit, offset int) ([]Delivery, error) {
	if limit <= 0 || limit > 50 {
		limit = 8
	}
	if offset < 0 {
		offset = 0
	}
	return s.recentDeliveriesByTarget(ctx, targetID, limit, offset)
}

func (s *Store) recentDeliveriesByTarget(ctx context.Context, targetID int64, limit, offset int) ([]Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload_bytes, created_at, finished_at
		FROM deliveries
		WHERE target_id = ?
		ORDER BY id DESC LIMIT ? OFFSET ?
	`, targetID, limit, offset)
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

// DeliveryQuery 是投递日志查询条件；零值表示不过滤。
type DeliveryQuery struct {
	TokenID  int64
	TargetID int64
	Status   string
	Limit    int
	Offset   int
}

// ListDeliveries 按条件分页查询投递记录（不含 payload）。
func (s *Store) ListDeliveries(ctx context.Context, q DeliveryQuery) ([]Delivery, error) {
	limit := q.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	offset := q.Offset
	if offset < 0 {
		offset = 0
	}

	where := ""
	args := []any{}
	add := func(cond string, v any) {
		if where == "" {
			where = "WHERE "
		} else {
			where += " AND "
		}
		where += cond
		args = append(args, v)
	}
	if q.TokenID > 0 {
		add("token_id = ?", q.TokenID)
	}
	if q.TargetID > 0 {
		add("target_id = ?", q.TargetID)
	}
	if q.Status != "" {
		add("status = ?", q.Status)
	}
	args = append(args, limit, offset)

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload_bytes, created_at, finished_at
		FROM deliveries
		`+where+`
		ORDER BY id DESC LIMIT ? OFFSET ?
	`, args...)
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

// FindDeliveryByTokenPrefix 按 req_id 前缀查找，且只限某个推送 token 名下。
// 要求前缀至少 4 位；命中多条时返回 ErrAmbiguous。
func (s *Store) FindDeliveryByTokenPrefix(ctx context.Context, tokenID int64, prefix string) (*Delivery, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload_bytes, created_at, finished_at
		FROM deliveries
		WHERE token_id = ? AND req_id LIKE ?
		ORDER BY id DESC LIMIT 2
	`, tokenID, prefix+"%")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var found []Delivery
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
		found = append(found, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	switch len(found) {
	case 0:
		return nil, ErrNotFound
	case 1:
		return &found[0], nil
	default:
		return nil, ErrAmbiguous
	}
}

// FindDeliveryByPrefix 按 req_id 前缀查找（类似 git 短 ID）。
// 要求前缀至少 4 位，避免全表匹配；命中多条时返回 ErrAmbiguous。
func (s *Store) FindDeliveryByPrefix(ctx context.Context, targetID int64, prefix string) (*Delivery, error) {
	where := "req_id LIKE ?"
	args := []any{prefix + "%"}
	if targetID > 0 {
		where = "target_id = ? AND req_id LIKE ?"
		args = []any{targetID, prefix + "%"}
	}

	rows, err := s.db.QueryContext(ctx, `
		SELECT id, req_id, COALESCE(token_id, 0), COALESCE(target_id, 0), source_format, msg_type, status,
		       attempts, fallback, qq_code, error, payload_bytes, created_at, finished_at
		FROM deliveries
		WHERE `+where+`
		ORDER BY id DESC LIMIT 2
	`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var found []Delivery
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
		found = append(found, d)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	switch len(found) {
	case 0:
		return nil, ErrNotFound
	case 1:
		return &found[0], nil
	default:
		return nil, ErrAmbiguous
	}
}
