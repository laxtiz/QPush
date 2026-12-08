package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// 主动推送权限三态
const (
	AllowUnknown = -1
	AllowOff     = 0
	AllowOn      = 1
)

// 目标类型
const (
	TypeUser  = "user"
	TypeGroup = "group"
)

// Target 是推送目标。
type Target struct {
	ID             int64
	Type           string
	OpenID         string
	DisplayName    string
	AllowProactive int
	AllowSource    string
	AllowCheckedAt time.Time
	LastErrorCode  string
	RecvMsgSetting string
	LastSeen       time.Time
	CreatedAt      time.Time
}

// EnsureTarget 创建或更新目标（记录 last_seen）。
func (s *Store) EnsureTarget(ctx context.Context, typ, openid, displayName string) (*Target, error) {
	if openid == "" {
		return nil, fmt.Errorf("openid 为空")
	}
	now := time.Now().Unix()

	_, err := s.db.ExecContext(ctx, `
		INSERT INTO targets (type, openid, display_name, created_at, last_seen)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(openid) DO UPDATE SET
			last_seen = excluded.last_seen,
			display_name = CASE
				WHEN excluded.display_name <> ''
				     AND (targets.display_name = '' OR targets.display_name = excluded.display_name)
				THEN excluded.display_name
				ELSE targets.display_name END
	`, typ, openid, displayName, now, now)
	if err != nil {
		return nil, fmt.Errorf("写入目标失败: %w", err)
	}
	return s.GetTargetByOpenID(ctx, openid)
}

// GetTargetByOpenID 按 openid 查询目标。
func (s *Store) GetTargetByOpenID(ctx context.Context, openid string) (*Target, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, type, openid, display_name, allow_proactive, allow_source,
		       allow_checked_at, last_error_code, recv_msg_setting, last_seen, created_at
		FROM targets WHERE openid = ?
	`, openid)

	var t Target
	var checkedAt, lastSeen, createdAt int64
	err := row.Scan(&t.ID, &t.Type, &t.OpenID, &t.DisplayName, &t.AllowProactive, &t.AllowSource,
		&checkedAt, &t.LastErrorCode, &t.RecvMsgSetting, &lastSeen, &createdAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("查询目标失败: %w", err)
	}
	t.AllowCheckedAt = unixToTime(checkedAt)
	t.LastSeen = unixToTime(lastSeen)
	t.CreatedAt = unixToTime(createdAt)
	return &t, nil
}

// GetTargetByID 按主键查询目标。
func (s *Store) GetTargetByID(ctx context.Context, id int64) (*Target, error) {
	var openid string
	if err := s.db.QueryRowContext(ctx, `SELECT openid FROM targets WHERE id = ?`, id).Scan(&openid); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	return s.GetTargetByOpenID(ctx, openid)
}

// UpdateDisplayName 更新目标的展示名（用户昵称 / 群名称）。
// 空字符串不覆盖，避免接口暂时缺字段时把已有名字清掉。
func (s *Store) UpdateDisplayName(ctx context.Context, id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, `UPDATE targets SET display_name = ? WHERE id = ?`, name, id)
	if err != nil {
		return fmt.Errorf("更新展示名失败: %w", err)
	}
	return nil
}

// UpdateAllow 更新主动推送权限与来源。
func (s *Store) UpdateAllow(ctx context.Context, targetID int64, allow int, source string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE targets
		SET allow_proactive = ?, allow_source = ?, allow_checked_at = ?
		WHERE id = ?
	`, allow, source, time.Now().Unix(), targetID)
	if err != nil {
		return fmt.Errorf("更新权限状态失败: %w", err)
	}
	return nil
}

// UpdateRecvSetting 更新群的接收模式。
func (s *Store) UpdateRecvSetting(ctx context.Context, targetID int64, setting string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE targets SET recv_msg_setting = ? WHERE id = ?
	`, setting, targetID)
	return err
}

// UpdateLastError 记录最近一次发送错误码。
func (s *Store) UpdateLastError(ctx context.Context, targetID int64, code string) error {
	_, err := s.db.ExecContext(ctx, `
		UPDATE targets SET last_error_code = ? WHERE id = ?
	`, code, targetID)
	return err
}

// ListTargets 列出全部目标。
func (s *Store) ListTargets(ctx context.Context) ([]Target, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT id, type, openid, display_name, allow_proactive, allow_source,
		       allow_checked_at, last_error_code, recv_msg_setting, last_seen, created_at
		FROM targets ORDER BY id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []Target
	for rows.Next() {
		var t Target
		var checkedAt, lastSeen, createdAt int64
		if err := rows.Scan(&t.ID, &t.Type, &t.OpenID, &t.DisplayName, &t.AllowProactive, &t.AllowSource,
			&checkedAt, &t.LastErrorCode, &t.RecvMsgSetting, &lastSeen, &createdAt); err != nil {
			return nil, err
		}
		t.AllowCheckedAt = unixToTime(checkedAt)
		t.LastSeen = unixToTime(lastSeen)
		t.CreatedAt = unixToTime(createdAt)
		out = append(out, t)
	}
	return out, rows.Err()
}

// TouchSeen 仅更新 last_seen。
func (s *Store) TouchSeen(ctx context.Context, targetID int64) error {
	_, err := s.db.ExecContext(ctx, `UPDATE targets SET last_seen = ? WHERE id = ?`, time.Now().Unix(), targetID)
	return err
}

func unixToTime(v int64) time.Time {
	if v == 0 {
		return time.Time{}
	}
	return time.Unix(v, 0)
}
