package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"time"
)

// PushToken 是对外的推送鉴权 token（库中只存哈希）。
type PushToken struct {
	ID        int64
	TokenHint string
	TargetID  int64
	Name      string
	CreatedAt time.Time
	RevokedAt *time.Time
}

// TokenWithTarget 便于命令行与 MCP 展示（含完整目标信息）。
type TokenWithTarget struct {
	PushToken
	Target Target
}

// TokenLen 生成的 token 长度（hex 字符数）。
const TokenLen = 32

// NewRawToken 生成新的随机 token（32 个 hex 字符）。
func NewRawToken() (string, error) {
	var b [TokenLen / 2]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成随机 token 失败: %w", err)
	}
	return hex.EncodeToString(b[:]), nil
}

// HashToken 计算 token 的 sha256。
func HashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

// HintToken 返回前 6 位，用于日志。
func HintToken(raw string) string {
	if len(raw) <= 6 {
		return raw
	}
	return raw[:6]
}

// CreateToken 为指定目标创建 token。
func (s *Store) CreateToken(ctx context.Context, targetID int64, name, raw string) (*PushToken, error) {
	now := time.Now().Unix()
	res, err := s.db.ExecContext(ctx, `
		INSERT INTO push_tokens (token_hash, token_hint, target_id, name, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, HashToken(raw), HintToken(raw), targetID, name, now)
	if err != nil {
		return nil, fmt.Errorf("创建 token 失败: %w", err)
	}
	id, _ := res.LastInsertId()
	return &PushToken{
		ID:        id,
		TokenHint: HintToken(raw),
		TargetID:  targetID,
		Name:      name,
		CreatedAt: time.Unix(now, 0),
	}, nil
}

// LookupToken 按原始 token 查询（要求未撤销）。
func (s *Store) LookupToken(ctx context.Context, raw string) (*PushToken, *Target, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, token_hint, target_id, name, created_at, COALESCE(revoked_at, 0)
		FROM push_tokens
		WHERE token_hash = ? AND revoked_at IS NULL
	`, HashToken(raw))

	var t PushToken
	var createdAt, revokedAt int64
	if err := row.Scan(&t.ID, &t.TokenHint, &t.TargetID, &t.Name, &createdAt, &revokedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil, ErrNotFound
		}
		return nil, nil, fmt.Errorf("查询 token 失败: %w", err)
	}
	t.CreatedAt = time.Unix(createdAt, 0)
	if revokedAt > 0 {
		v := time.Unix(revokedAt, 0)
		t.RevokedAt = &v
	}

	target, err := s.GetTargetByID(ctx, t.TargetID)
	if err != nil {
		return nil, nil, err
	}
	return &t, target, nil
}

// GetTokenByID 按主键查询 token。
func (s *Store) GetTokenByID(ctx context.Context, id int64) (*PushToken, error) {
	row := s.db.QueryRowContext(ctx, `
		SELECT id, token_hint, target_id, name, created_at, COALESCE(revoked_at, 0)
		FROM push_tokens WHERE id = ?
	`, id)
	var t PushToken
	var createdAt, revokedAt int64
	if err := row.Scan(&t.ID, &t.TokenHint, &t.TargetID, &t.Name, &createdAt, &revokedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	t.CreatedAt = time.Unix(createdAt, 0)
	if revokedAt > 0 {
		v := time.Unix(revokedAt, 0)
		t.RevokedAt = &v
	}
	return &t, nil
}

// ListTokens 列出全部 token（含目标信息）。
func (s *Store) ListTokens(ctx context.Context) ([]TokenWithTarget, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT t.id, t.token_hint, t.target_id, t.name, t.created_at, COALESCE(t.revoked_at, 0),
		       g.id, g.type, g.openid, g.display_name, g.allow_proactive, g.allow_source,
		       g.allow_checked_at, g.last_error_code, g.recv_msg_setting, g.last_seen, g.created_at
		FROM push_tokens t JOIN targets g ON g.id = t.target_id
		ORDER BY t.id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []TokenWithTarget
	for rows.Next() {
		var it TokenWithTarget
		var createdAt, revokedAt int64
		var allowCheckedAt, lastSeen, targetCreatedAt int64
		if err := rows.Scan(&it.ID, &it.TokenHint, &it.TargetID, &it.Name, &createdAt, &revokedAt,
			&it.Target.ID, &it.Target.Type, &it.Target.OpenID, &it.Target.DisplayName,
			&it.Target.AllowProactive, &it.Target.AllowSource, &allowCheckedAt,
			&it.Target.LastErrorCode, &it.Target.RecvMsgSetting, &lastSeen, &targetCreatedAt); err != nil {
			return nil, err
		}
		it.CreatedAt = time.Unix(createdAt, 0)
		if revokedAt > 0 {
			v := time.Unix(revokedAt, 0)
			it.RevokedAt = &v
		}
		it.Target.AllowCheckedAt = unixToTime(allowCheckedAt)
		it.Target.LastSeen = unixToTime(lastSeen)
		it.Target.CreatedAt = unixToTime(targetCreatedAt)
		out = append(out, it)
	}
	return out, rows.Err()
}

// RevokeTokenByID 按主键撤销指定 token。
func (s *Store) RevokeTokenByID(ctx context.Context, id int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, `
		UPDATE push_tokens SET revoked_at = ?
		WHERE id = ? AND revoked_at IS NULL
	`, time.Now().Unix(), id)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// RevokeTokensByName 撤销某个目标下指定名字的 token；name 为空则撤销该目标全部。
func (s *Store) RevokeTokensByName(ctx context.Context, targetID int64, name string) (int64, error) {
	var res sql.Result
	var err error
	now := time.Now().Unix()

	if name == "" {
		res, err = s.db.ExecContext(ctx, `
			UPDATE push_tokens SET revoked_at = ?
			WHERE target_id = ? AND revoked_at IS NULL
		`, now, targetID)
	} else {
		res, err = s.db.ExecContext(ctx, `
			UPDATE push_tokens SET revoked_at = ?
			WHERE target_id = ? AND name = ? AND revoked_at IS NULL
		`, now, targetID, name)
	}
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
