package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"qpush/internal/ingest"
	"qpush/internal/store"
)

type fakeQueue struct {
	mu   sync.Mutex
	reqs []string
}

func (q *fakeQueue) Enqueue(reqID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reqs = append(q.reqs, reqID)
	return true
}

func setupAPI(t *testing.T) (*http.ServeMux, *store.Store, *fakeQueue, string) {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/qpush.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	target, err := st.EnsureTarget(ctx, store.TypeGroup, "GROUP1", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := store.NewRawToken()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateToken(ctx, target.ID, "ci", raw); err != nil {
		t.Fatal(err)
	}

	q := &fakeQueue{}
	mux := http.NewServeMux()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	New(st, ingest.New(st, q, log)).Register(mux)
	return mux, st, q, raw
}

func postJSON(mux http.Handler, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader([]byte(body)))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func TestPushEndpointStillWorks(t *testing.T) {
	mux, st, q, raw := setupAPI(t)

	rec := postJSON(mux, "/h/"+raw, `{"msg_type":2,"markdown":{"content":"## hi"}}`)
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	reqID, _ := resp["req_id"].(string)
	if reqID == "" {
		t.Fatalf("缺少 req_id: %s", rec.Body.String())
	}
	if len(q.reqs) != 1 {
		t.Fatalf("入队次数=%d", len(q.reqs))
	}
	d, err := st.GetDelivery(context.Background(), reqID)
	if err != nil {
		t.Fatal(err)
	}
	if d.SourceFormat != "native" || d.MsgType != 2 || d.Status != store.StatusQueued {
		t.Fatalf("delivery=%+v", d)
	}

	rec = postJSON(mux, "/h/"+raw, `{"content":""}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("空 payload status=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = postJSON(mux, "/h/bad-token", `{"content":"x"}`)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("无效 token status=%d", rec.Code)
	}

	rec = postJSON(mux, "/h/"+raw+"/telegram", `{}`)
	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("未实现格式 status=%d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/h/"+raw+"/recent", nil)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("recent status=%d", rec.Code)
	}
}
