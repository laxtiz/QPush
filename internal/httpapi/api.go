package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"qpush/internal/logx"
	"qpush/internal/mq"
	"qpush/internal/push"
	"qpush/internal/store"
)

// maxPayload 是单条入站请求体上限。
const maxPayload = 64 << 10 // 64 KiB

// API 提供对外推送与查询接口。
type API struct {
	store  *store.Store
	worker *mq.Worker
	log    *slog.Logger
}

// New 创建 API。
func New(st *store.Store, w *mq.Worker, log *slog.Logger) *API {
	return &API{store: st, worker: w, log: log}
}

// Register 注册路由。
func (a *API) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /h/{token}", a.handlePush)
	mux.HandleFunc("POST /h/{token}/{format}", a.handlePush)
	mux.HandleFunc("GET /h/{token}/recent", a.handleRecent)
	mux.HandleFunc("GET /status/{req_id}", a.handleStatus)
}

func (a *API) handlePush(w http.ResponseWriter, r *http.Request) {
	rawToken := r.PathValue("token")
	format := strings.ToLower(r.PathValue("format"))

	if format != "" && format != "native" {
		writeJSON(w, http.StatusNotImplemented, map[string]any{
			"ok":    false,
			"error": "format_not_implemented",
		})
		return
	}

	tok, target, err := a.store.LookupToken(r.Context(), rawToken)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "invalid_token"})
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPayload+1))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "body_too_large"})
		return
	}
	if len(body) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "empty_body"})
		return
	}

	msg, err := push.ParseNative(body)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"ok":    false,
			"error": err.Error(),
		})
		return
	}

	reqID := logx.ReqID()
	d := &store.Delivery{
		ReqID:        reqID,
		TokenID:      tok.ID,
		TargetID:     target.ID,
		SourceFormat: "native",
		MsgType:      kindToMsgType(msg.Kind),
		Status:       store.StatusQueued,
		Payload:      body,
		PayloadBytes: len(body),
		CreatedAt:    time.Now(),
	}
	if err := a.store.CreateDelivery(r.Context(), d); err != nil {
		a.log.Error("写入投递记录失败", "req_id", reqID, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "internal_error"})
		return
	}

	if !a.worker.Enqueue(reqID) {
		a.log.Warn("队列已满，投递将在下一轮兜底重试", "req_id", reqID)
	}

	a.log.Info("收到入站推送",
		"req_id", reqID,
		"token_hint", tok.TokenHint,
		"target", target.Type+":"+target.OpenID,
		"msg_type", d.MsgType,
		"bytes", len(body))

	writeJSON(w, http.StatusAccepted, map[string]any{
		"ok":     true,
		"req_id": reqID,
		"status": store.StatusQueued,
	})
}

func (a *API) handleStatus(w http.ResponseWriter, r *http.Request) {
	reqID := r.PathValue("req_id")
	rawToken := r.URL.Query().Get("token")

	d, err := a.store.GetDelivery(r.Context(), reqID)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
		return
	}
	// 校验 token 归属
	if rawToken != "" {
		tok, _, err := a.store.LookupToken(r.Context(), rawToken)
		if err != nil {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "invalid_token"})
			return
		}
		if d.TokenID != tok.ID {
			writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "not_found"})
			return
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":          true,
		"req_id":      d.ReqID,
		"status":      d.Status,
		"attempts":    d.Attempts,
		"fallback":    d.Fallback,
		"qq_code":     d.QQCode,
		"reason":      d.Error,
		"created_at":  formatTime(d.CreatedAt),
		"finished_at": formatTime(d.FinishedAt),
	})
}

func (a *API) handleRecent(w http.ResponseWriter, r *http.Request) {
	rawToken := r.PathValue("token")
	tok, _, err := a.store.LookupToken(r.Context(), rawToken)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "invalid_token"})
		return
	}

	n, _ := strconv.Atoi(r.URL.Query().Get("n"))
	items, err := a.store.RecentDeliveries(r.Context(), tok.ID, n)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "internal_error"})
		return
	}

	out := make([]map[string]any, 0, len(items))
	for _, d := range items {
		out = append(out, map[string]any{
			"req_id":     d.ReqID,
			"status":     d.Status,
			"attempts":   d.Attempts,
			"fallback":   d.Fallback,
			"qq_code":    d.QQCode,
			"reason":     d.Error,
			"created_at": formatTime(d.CreatedAt),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "count": len(out), "items": out})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func kindToMsgType(k push.Kind) int {
	switch k {
	case push.KindMarkdown:
		return 2
	case push.KindCard:
		return 8
	default:
		return 0
	}
}

func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339)
}
