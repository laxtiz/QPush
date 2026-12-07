package event

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// RawRecorder 负责把「原始载荷」落到磁盘。
//
// 存在的原因：官方文档与实际响应/事件经常不一致（例如 /users/@me 并不返回 bot 字段），
// 因此所有 QQ 侧的响应和事件都保留原始证据，便于对着真实数据校正解析逻辑。
type RawRecorder struct {
	dir    string
	log    *slog.Logger
	maxLog int
}

// NewRawRecorder 创建记录器；dir 为空时只写日志不落盘。
func NewRawRecorder(dir string, log *slog.Logger) *RawRecorder {
	return &RawRecorder{dir: dir, log: log, maxLog: 2000}
}

// Record 记录一次原始载荷。失败只告警，不影响主流程。
func (r *RawRecorder) Record(source, name string, payload []byte) {
	if r == nil {
		return
	}
	if r.log != nil {
		r.log.Debug("raw payload",
			"source", source,
			"name", name,
			"bytes", len(payload),
			"body", truncateBytes(payload, r.maxLog))
	}
	if r.dir == "" {
		return
	}

	if err := os.MkdirAll(r.dir, 0o755); err != nil {
		if r.log != nil {
			r.log.Warn("创建原始载荷目录失败", "dir", r.dir, "err", err)
		}
		return
	}

	filename := fmt.Sprintf("%s-%s-%s.json",
		time.Now().Format("20060102-150405.000"),
		sanitizeName(name),
		shortHash(payload))
	path := filepath.Join(r.dir, filename)

	if err := os.WriteFile(path, payload, 0o644); err != nil {
		if r.log != nil {
			r.log.Warn("写入原始载荷失败", "path", path, "err", err)
		}
	}
}

func sanitizeName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "unknown"
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := b.String()
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

func shortHash(p []byte) string {
	sum := sha256.Sum256(p)
	return hex.EncodeToString(sum[:4])
}

func truncateBytes(p []byte, n int) string {
	if len(p) <= n {
		return string(p)
	}
	return string(p[:n]) + "…"
}
