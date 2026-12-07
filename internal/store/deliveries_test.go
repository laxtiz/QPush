package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func TestFindDeliveryByPrefix(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	target, err := st.EnsureTarget(ctx, TypeGroup, "GROUP1", "")
	if err != nil {
		t.Fatal(err)
	}

	ids := []string{"abcd1234ef", "abcd9999ff", "ffff000011"}
	for _, id := range ids {
		if err := st.CreateDelivery(ctx, &Delivery{
			ReqID: id, TargetID: target.ID, SourceFormat: "native",
			Status: StatusOK, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// 唯一前缀
	d, err := st.FindDeliveryByPrefix(ctx, target.ID, "ffff")
	if err != nil {
		t.Fatalf("唯一前缀应命中: %v", err)
	}
	if d.ReqID != "ffff000011" {
		t.Fatalf("命中了错误记录: %s", d.ReqID)
	}

	// 歧义前缀
	if _, err := st.FindDeliveryByPrefix(ctx, target.ID, "abcd"); err != ErrAmbiguous {
		t.Fatalf("期望 ErrAmbiguous, 得到 %v", err)
	}

	// 未命中
	if _, err := st.FindDeliveryByPrefix(ctx, target.ID, "beef"); err != ErrNotFound {
		t.Fatalf("期望 ErrNotFound, 得到 %v", err)
	}

	// 不能跨目标匹配
	other, _ := st.EnsureTarget(ctx, TypeGroup, "GROUP2", "")
	if _, err := st.FindDeliveryByPrefix(ctx, other.ID, "ffff"); err != ErrNotFound {
		t.Fatalf("不应跨目标命中, 得到 %v", err)
	}
}
