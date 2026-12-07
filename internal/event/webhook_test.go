package event

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"testing"
	"time"
)

func newTestWebhook(t *testing.T, secret string) (*WebhookHandler, *Router) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	router := NewRouter(log, nil)
	h, err := NewWebhookHandler(router, secret, log)
	if err != nil {
		t.Fatalf("创建 handler 失败: %v", err)
	}
	return h, router
}

func TestWebhookValidation(t *testing.T) {
	h, _ := newTestWebhook(t, "test_secret")

	body := []byte(`{"op":13,"d":{"plain_token":"hello-token","event_ts":"1725442341"}}`)
	req := httptest.NewRequest("POST", "/qq/events", bytes.NewReader(body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("状态码 = %d, want 200", w.Code)
	}
	var resp struct {
		PlainToken string `json:"plain_token"`
		Signature  string `json:"signature"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解析响应失败: %v", err)
	}
	if resp.PlainToken != "hello-token" {
		t.Fatalf("plain_token 不匹配: %s", resp.PlainToken)
	}

	sig, err := hex.DecodeString(resp.Signature)
	if err != nil {
		t.Fatalf("签名不是 hex: %v", err)
	}
	msg := []byte("1725442341" + "hello-token")
	if !ed25519.Verify(h.PublicKey(), msg, sig) {
		t.Fatal("验证签名不通过")
	}
}

func TestWebhookEventDispatch(t *testing.T) {
	h, router := newTestWebhook(t, "test_secret")

	got := make(chan string, 1)
	router.On("C2C_MESSAGE_CREATE", func(_ context.Context, ev Event) {
		got <- ev.Source + "|" + ev.T + "|" + string(ev.D)
	})

	body := []byte(`{"op":0,"id":"C2C_MESSAGE_CREATE:abc","t":"C2C_MESSAGE_CREATE","d":{"id":"m1","content":"hi"}}`)
	ts := "1725442341"

	req := httptest.NewRequest("POST", "/qq/events", bytes.NewReader(body))
	req.Header.Set("X-Signature-Timestamp", ts)
	req.Header.Set("X-Signature-Ed25519", h.Sign(ts, body))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != 200 {
		t.Fatalf("状态码 = %d, want 200", w.Code)
	}
	var ack struct {
		Op int `json:"op"`
		D  int `json:"d"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil {
		t.Fatalf("解析 ACK 失败: %v", err)
	}
	if ack.Op != 12 || ack.D != 0 {
		t.Fatalf("ACK 不符: %+v", ack)
	}

	select {
	case v := <-got:
		if v == "" || v[:9] != "webhook|C" {
			t.Fatalf("分发内容异常: %s", v)
		}
	case <-time.After(time.Second):
		t.Fatal("事件未被分发")
	}
}

func TestWebhookRejectsBadSignature(t *testing.T) {
	h, _ := newTestWebhook(t, "test_secret")

	body := []byte(`{"op":0,"id":"X:1","t":"X","d":{}}`)
	req := httptest.NewRequest("POST", "/qq/events", bytes.NewReader(body))
	req.Header.Set("X-Signature-Timestamp", "1725442341")
	req.Header.Set("X-Signature-Ed25519", hex.EncodeToString(make([]byte, ed25519.SignatureSize)))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)

	if w.Code != 401 {
		t.Fatalf("伪造签名应返回 401, 得到 %d", w.Code)
	}
}
