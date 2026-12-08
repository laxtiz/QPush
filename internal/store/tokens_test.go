package store

import (
	"context"
	"testing"
)

func TestEnsureTargetDisplayName(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	target, err := st.EnsureTarget(ctx, TypeGroup, "GROUP1", "")
	if err != nil {
		t.Fatal(err)
	}
	if target.DisplayName != "" {
		t.Fatalf("新目标名称应为空: %q", target.DisplayName)
	}

	if _, err := st.EnsureTarget(ctx, TypeGroup, "GROUP1", "发言人昵称"); err != nil {
		t.Fatal(err)
	}
	got, _ := st.GetTargetByOpenID(ctx, "GROUP1")
	if got.DisplayName != "发言人昵称" {
		t.Fatalf("空名称应被首次写入: %q", got.DisplayName)
	}

	// 已有名称（可能来自 OpenAPI）不能被事件昵称覆盖
	if _, err := st.EnsureTarget(ctx, TypeGroup, "GROUP1", "另一个昵称"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetTargetByOpenID(ctx, "GROUP1")
	if got.DisplayName != "发言人昵称" {
		t.Fatalf("已有名称不应被覆盖: %q", got.DisplayName)
	}

	// UpdateDisplayName 可以强制刷新（/doctor 与 OpenAPI 拉取走这里）
	if err := st.UpdateDisplayName(ctx, got.ID, "真实群名"); err != nil {
		t.Fatal(err)
	}
	got, _ = st.GetTargetByOpenID(ctx, "GROUP1")
	if got.DisplayName != "真实群名" {
		t.Fatalf("UpdateDisplayName 未生效: %q", got.DisplayName)
	}
}

func TestUpdateDisplayNameAndListTokens(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	target, err := st.EnsureTarget(ctx, TypeGroup, "GROUP1", "")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.UpdateDisplayName(ctx, target.ID, "读书分享会"); err != nil {
		t.Fatal(err)
	}
	// 空名称不覆盖
	if err := st.UpdateDisplayName(ctx, target.ID, "  "); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTargetByOpenID(ctx, "GROUP1")
	if err != nil {
		t.Fatal(err)
	}
	if got.DisplayName != "读书分享会" {
		t.Fatalf("display_name=%q", got.DisplayName)
	}

	raw, _ := NewRawToken()
	if _, err := st.CreateToken(ctx, target.ID, "ci", raw); err != nil {
		t.Fatal(err)
	}
	tokens, err := st.ListTokens(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(tokens) != 1 {
		t.Fatalf("token 数=%d", len(tokens))
	}
	if tokens[0].Target.DisplayName != "读书分享会" || tokens[0].Target.Type != TypeGroup {
		t.Fatalf("ListTokens 目标信息不完整: %+v", tokens[0].Target)
	}
}

func TestRevokeTokenByID(t *testing.T) {
	ctx := context.Background()
	st := newTestStore(t)

	target, err := st.EnsureTarget(ctx, TypeUser, "USER1", "")
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := NewRawToken()
	tok, err := st.CreateToken(ctx, target.ID, "ci", raw)
	if err != nil {
		t.Fatal(err)
	}

	n, err := st.RevokeTokenByID(ctx, tok.ID)
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("撤销条数=%d", n)
	}

	if _, _, err := st.LookupToken(ctx, raw); err != ErrNotFound {
		t.Fatalf("撤销后不应再能查询: %v", err)
	}
	if n, err := st.RevokeTokenByID(ctx, tok.ID); err != nil || n != 0 {
		t.Fatalf("重复撤销应返回 0，得到 n=%d err=%v", n, err)
	}
}
