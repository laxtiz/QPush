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

func TestListDeliveriesFilterAndTokenPrefix(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	target, _ := st.EnsureTarget(ctx, TypeGroup, "GROUP1", "")
	rawA, _ := NewRawToken()
	rawB, _ := NewRawToken()
	tokA, err := st.CreateToken(ctx, target.ID, "a", rawA)
	if err != nil {
		t.Fatal(err)
	}
	tokB, err := st.CreateToken(ctx, target.ID, "b", rawB)
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	items := []*Delivery{
		{ReqID: "aaaa1111", TokenID: tokA.ID, TargetID: target.ID, Status: StatusOK, CreatedAt: now},
		{ReqID: "aaaa2222", TokenID: tokA.ID, TargetID: target.ID, Status: StatusFailed, CreatedAt: now.Add(time.Second)},
		{ReqID: "bbbb1111", TokenID: tokB.ID, TargetID: target.ID, Status: StatusOK, CreatedAt: now.Add(2 * time.Second)},
		{ReqID: "cccc1111", TargetID: target.ID, Status: StatusOK, CreatedAt: now.Add(3 * time.Second)},
	}
	for _, d := range items {
		if err := st.CreateDelivery(ctx, d); err != nil {
			t.Fatal(err)
		}
	}

	got, err := st.ListDeliveries(ctx, DeliveryQuery{TokenID: tokA.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("tokenA 条数=%d", len(got))
	}
	if got[0].ReqID != "aaaa2222" {
		t.Fatalf("应按 id 倒序: %v", got[0].ReqID)
	}

	got, err = st.ListDeliveries(ctx, DeliveryQuery{TokenID: tokA.ID, Status: StatusOK})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ReqID != "aaaa1111" {
		t.Fatalf("状态过滤失败: %+v", got)
	}

	got, err = st.ListDeliveries(ctx, DeliveryQuery{TokenID: tokA.ID, Limit: 1, Offset: 1})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ReqID != "aaaa1111" {
		t.Fatalf("分页失败: %+v", got)
	}

	got, err = st.ListDeliveries(ctx, DeliveryQuery{TargetID: target.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 {
		t.Fatalf("按目标查询条数=%d", len(got))
	}

	if _, err := st.FindDeliveryByTokenPrefix(ctx, tokA.ID, "aaaa"); err != ErrAmbiguous {
		t.Fatalf("期望 ErrAmbiguous, 得到 %v", err)
	}
	if _, err := st.FindDeliveryByTokenPrefix(ctx, tokB.ID, "aaaa"); err != ErrNotFound {
		t.Fatalf("不应跨 token 命中, 得到 %v", err)
	}
}
