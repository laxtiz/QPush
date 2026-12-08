package store

import (
	"context"
	"testing"
	"time"
)

func TestPendingRecallLifecycle(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	due := time.Now().Add(-time.Second)
	if err := st.AddPendingRecall(ctx, TypeUser, "U1", "MSG1", due); err != nil {
		t.Fatal(err)
	}
	// 同一 message_id 重复登记应被忽略
	if err := st.AddPendingRecall(ctx, TypeUser, "U1", "MSG1", due); err != nil {
		t.Fatal(err)
	}

	items, err := st.DueRecalls(ctx, time.Now(), 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("期望 1 条到期任务, 得到 %d", len(items))
	}

	// 未到期不返回
	if err := st.AddPendingRecall(ctx, TypeGroup, "G1", "MSG2", time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if items, _ = st.DueRecalls(ctx, time.Now(), 10); len(items) != 1 {
		t.Fatalf("未到期任务不应返回, 得到 %d", len(items))
	}

	if err := st.RetryRecall(ctx, items[0].ID, "boom"); err != nil {
		t.Fatal(err)
	}
	r, err := st.GetRecallByMessageID(ctx, "MSG1")
	if err != nil {
		t.Fatal(err)
	}
	if r.Attempts != 1 || r.LastError != "boom" || r.Status != RecallPending {
		t.Fatalf("重试状态不符: %+v", r)
	}

	if err := st.FinishRecall(ctx, items[0].ID, RecallOK, ""); err != nil {
		t.Fatal(err)
	}
	if items, _ = st.DueRecalls(ctx, time.Now(), 10); len(items) != 0 {
		t.Fatalf("已完成任务不应再返回, 得到 %d", len(items))
	}

	// 清理已结束记录，pending 保留
	n, err := st.PurgeRecalls(ctx, time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("期望清理 1 条, 得到 %d", n)
	}
	if _, err := st.GetRecallByMessageID(ctx, "MSG2"); err != nil {
		t.Fatalf("pending 任务不应被清理: %v", err)
	}
}
