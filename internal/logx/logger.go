package logx

import (
	"crypto/rand"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"strings"
)

// New 构造结构化 logger。
// format: text | json
func New(level, format string) *slog.Logger {
	return slog.New(handler(level, format, os.Stderr))
}

func handler(level, format string, w io.Writer) slog.Handler {
	opts := &slog.HandlerOptions{Level: parseLevel(level)}
	if strings.EqualFold(format, "json") {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// ReqID 生成 8 字节随机 ID，用于把一次请求/事件的所有日志串起来。
func ReqID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 极端情况下退化为空串，调用方日志仍可正常输出
		return ""
	}
	return hex.EncodeToString(b[:])
}
