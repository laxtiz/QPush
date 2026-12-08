package mq

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"qpush/internal/qq"
	"qpush/internal/store"
)

type fakeDeleter struct {
	userCalls  int
	groupCalls int
	err        error
}

func (f *fakeDeleter) DeleteUserMessage(ctx context.Context, userOpenID, messageID string) error {
	f.userCalls++
	return f.err
}

func (f *fakeDeleter) DeleteGroupMessage(ctx context.Context, groupOpenID, messageID string) error {
	f.groupCalls++
	return f.err
}

func newRecallTest(t *testing.T) (*RecallWorker, *store.Store, *fakeDeleter) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { st.Close() })

	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &fakeDeleter{}
	w := NewRecallWorker(st, d, log)
	w.now = func() time.Time { return time.Unix(1000, 0) }
	return w, st, d
}

func TestRecallWorkerSweep(t *testing.T) {
	w, st, d := newRecallTest(t)
	ctx := context.Background()

	if err := st.AddPendingRecall(ctx, store.TypeUser, "U1", "M1", w.now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := st.AddPendingRecall(ctx, store.TypeGroup, "G1", "M2", w.now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	w.sweep(ctx)

	if d.userCalls != 1 || d.groupCalls != 1 {
		t.Fatalf("调用次数不符: user=%d group=%d", d.userCalls, d.groupCalls)
	}
	for _, id := range []string{"M1", "M2"} {
		r, err := st.GetRecallByMessageID(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != store.RecallOK {
			t.Fatalf("%s 状态应为 ok, 得到 %s", id, r.Status)
		}
	}
}

func TestRecallWorkerRetryThenExpire(t *testing.T) {
	w, st, d := newRecallTest(t)
	ctx := context.Background()
	d.err = &qq.APIError{Code: "50065001", Message: "稍后重试"}

	if err := st.AddPendingRecall(ctx, store.TypeGroup, "G1", "M1", w.now().Add(-time.Second)); err != nil {
		t.Fatal(err)
	}

	w.sweep(ctx)
	r, err := st.GetRecallByMessageID(ctx, "M1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Status != store.RecallPending || r.Attempts != 1 {
		t.Fatalf("可重试错误应保持 pending: %+v", r)
	}

	// 超过重试窗口后放弃，不再调用接口
	w.now = func() time.Time { return time.Unix(1000, 0).Add(60 * time.Second) }
	w.sweep(ctx)

	r, _ = st.GetRecallByMessageID(ctx, "M1")
	if r.Status != store.RecallExpired {
		t.Fatalf("超时后应标记 expired, 得到 %s", r.Status)
	}
	if d.groupCalls != 1 {
		t.Fatalf("超时后不应再调用接口, 得到 %d 次", d.groupCalls)
	}
}

func TestRecallWorkerTreatsAlreadyRecalledAsDone(t *testing.T) {
	for _, code := range []string{"40064009", "40064010"} {
		w, st, d := newRecallTest(t)
		ctx := context.Background()
		d.err = &qq.APIError{Code: code}

		if err := st.AddPendingRecall(ctx, store.TypeUser, "U1", "M"+code, w.now().Add(-time.Second)); err != nil {
			t.Fatal(err)
		}
		w.sweep(ctx)

		r, err := st.GetRecallByMessageID(ctx, "M"+code)
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != store.RecallOK {
			t.Fatalf("%s 应视为已撤回, 得到 %s", code, r.Status)
		}
	}
}
