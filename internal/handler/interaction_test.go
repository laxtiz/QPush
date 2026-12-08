package handler

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"qpush/internal/store"
)

func newTestHandler(t *testing.T) (*CommandHandler, *store.Store) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { st.Close() })
	return &CommandHandler{store: st}, st
}

func TestBuildKeyboardHelp(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	kb := h.buildKeyboard(ctx, group, "/help", nil)
	if kb == nil {
		t.Fatal("help 键盘不应为空")
	}
	if len(kb.Content.Rows) < 2 || len(kb.Content.Rows) > 3 {
		t.Fatalf("help 键盘行数应在 2-3 之间, 得到 %d", len(kb.Content.Rows))
	}

	var bindPerm, doctorPerm int
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if len([]rune(b.RenderData.Label)) > 10 {
				t.Fatalf("按钮文案超过 10 字符: %s", b.RenderData.Label)
			}
			switch {
			case strings.HasPrefix(b.Action.Data, "/addr create "):
				bindPerm = b.Action.Permission.Type
				if !strings.HasSuffix(b.Action.Data, "--yes") || b.Action.Modal == nil {
					t.Fatalf("创建按钮应带 Modal 与 --yes: %+v", b.Action)
				}
			case b.Action.Data == "/doctor":
				doctorPerm = b.Action.Permission.Type
			}
		}
	}
	if bindPerm != 1 {
		t.Fatalf("创建令牌按钮应仅管理员可点, 得到 %d", bindPerm)
	}
	if doctorPerm != 2 {
		t.Fatalf("查询类按钮应对所有人开放, 得到 %d", doctorPerm)
	}

	user, _ := st.EnsureTarget(ctx, store.TypeUser, "U1", "")
	kb = h.buildKeyboard(ctx, user, "/help", nil)
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Permission.Type != 2 {
				t.Fatal("私聊按钮应对所有人可见")
			}
		}
	}
}

func TestBuildKeyboardPushList(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	for _, id := range []string{"aaaa11112222", "bbbb33334444", "cccc55556666"} {
		if err := st.CreateDelivery(ctx, &store.Delivery{
			ReqID: id, TargetID: group.ID, SourceFormat: "native",
			Status: store.StatusOK, CreatedAt: time.Now(),
		}); err != nil {
			t.Fatal(err)
		}
	}

	kb := h.buildKeyboard(ctx, group, "/msg", []string{"list"})
	if kb == nil {
		t.Fatal("push 键盘不应为空")
	}

	var detail int
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/msg show aaaa1111" {
				detail++
			}
		}
	}
	if detail != 1 {
		t.Fatalf("应生成详情按钮, 得到 %d", detail)
	}
	if len(kb.Content.Rows) > 3 {
		t.Fatalf("键盘行数过多: %d", len(kb.Content.Rows))
	}
}

func TestBuildKeyboardDetail(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	kb := h.buildKeyboard(ctx, group, "/msg", []string{"show", "abcd1234"})
	if kb == nil {
		t.Fatal("详情页键盘不应为空")
	}

	var hasBack, hasMenu bool
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/msg list" {
				hasBack = true
			}
			if b.Action.Data == "/help" {
				hasMenu = true
			}
		}
	}
	if !hasBack || !hasMenu {
		t.Fatalf("详情页应含返回列表与菜单: back=%v menu=%v", hasBack, hasMenu)
	}
	if len(kb.Content.Rows) > 3 {
		t.Fatalf("行数过多: %d", len(kb.Content.Rows))
	}
}

func TestBuildKeyboardListUnbind(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	raw, _ := store.NewRawToken()
	if _, err := st.CreateToken(ctx, group.ID, "alert", raw); err != nil {
		t.Fatal(err)
	}

	kb := h.buildKeyboard(ctx, group, "/addr", []string{"list"})
	if kb == nil {
		t.Fatal("list 键盘不应为空")
	}

	var found bool
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/addr revoke alert --yes" {
				found = true
				if len([]rune(b.RenderData.Label)) > 10 {
					t.Fatalf("撤销按钮文案超长: %s", b.RenderData.Label)
				}
			}
		}
	}
	if !found {
		t.Fatal("应生成 /addr revoke alert --yes 按钮")
	}
}

func TestStatusMark(t *testing.T) {
	cases := map[string]string{
		store.StatusOK:              " ✓",
		store.StatusFailed:          " ✗",
		store.StatusSkippedDisabled: " ⏭",
	}
	for in, want := range cases {
		if got := statusMark(in); got != want {
			t.Errorf("statusMark(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestBuildKeyboardDoctor(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	kb := h.buildKeyboard(ctx, group, "/doctor", nil)
	if kb == nil {
		t.Fatal("doctor 键盘不应为空")
	}

	var testPerm int
	var hasTest bool
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/test" {
				hasTest = true
				testPerm = b.Action.Permission.Type
			}
		}
	}
	if !hasTest {
		t.Fatal("doctor 键盘应包含 /test 按钮")
	}
	if testPerm != 2 {
		t.Fatalf("测试推送按钮应对所有人开放, 得到 %d", testPerm)
	}
	if len(kb.Content.Rows) > 3 {
		t.Fatalf("键盘行数过多: %d", len(kb.Content.Rows))
	}
}

func TestBuildKeyboardAddrListPagination(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	for i := 0; i < 9; i++ {
		raw, _ := store.NewRawToken()
		if _, err := st.CreateToken(ctx, group.ID, fmt.Sprintf("t%d", i), raw); err != nil {
			t.Fatal(err)
		}
	}

	kb := h.buildKeyboard(ctx, group, "/addr", []string{"list"})
	if kb == nil {
		t.Fatal("键盘不应为空")
	}
	if len(kb.Content.Rows) > 5 {
		t.Fatalf("超过 5 行: %d", len(kb.Content.Rows))
	}

	var revoke, next int
	var hasModal, hasGroup, hasDanger bool
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			switch {
			case strings.HasPrefix(b.Action.Data, "/addr revoke "):
				revoke++
				if !strings.HasSuffix(b.Action.Data, "--yes") {
					t.Fatalf("撤销按钮应携带 --yes（Modal 已确认）: %s", b.Action.Data)
				}
				hasGroup = hasGroup || b.GroupID == "addr-revoke"
				hasModal = hasModal || b.Action.Modal != nil
				hasDanger = hasDanger || b.RenderData.Style == 3
			case b.Action.Data == "/addr list 2":
				next++
			}
		}
	}
	if revoke != 8 {
		t.Fatalf("第一页应为 8 个地址, 得到 %d", revoke)
	}
	if next != 1 {
		t.Fatal("第一页应有下一页按钮")
	}
	if !hasModal || !hasGroup || !hasDanger {
		t.Fatalf("撤销按钮应带 Modal/分组/红色样式: modal=%v group=%v danger=%v", hasModal, hasGroup, hasDanger)
	}

	kb = h.buildKeyboard(ctx, group, "/addr", []string{"list", "2"})
	revoke = 0
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if strings.HasPrefix(b.Action.Data, "/addr revoke ") {
				revoke++
			}
		}
	}
	if revoke != 1 {
		t.Fatalf("第二页应为 1 个地址, 得到 %d", revoke)
	}
}

func TestBindConfirmFlow(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")

	// 未确认：只给「确认创建 / 取消」
	kb := h.buildKeyboard(ctx, group, "/addr", []string{"create"})
	var confirmData string
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/addr create --yes" {
				confirmData = b.Action.Data
				if b.Action.Permission.Type != 1 {
					t.Fatal("确认按钮应仅管理员可点")
				}
			}
		}
	}
	if confirmData == "" {
		t.Fatal("未确认时缺少 /addr create --yes 按钮")
	}

	// 已确认：不再出现确认按钮
	kb = h.buildKeyboard(ctx, group, "/addr", []string{"create", "--yes"})
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/addr create --yes" {
				t.Fatal("已确认后不应再出现确认按钮")
			}
		}
	}
}

func TestUnbindConfirmFlow(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()

	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")
	raw, _ := store.NewRawToken()
	if _, err := st.CreateToken(ctx, group.ID, "alert", raw); err != nil {
		t.Fatal(err)
	}

	kb := h.buildKeyboard(ctx, group, "/addr", []string{"revoke", "alert"})
	var found bool
	for _, row := range kb.Content.Rows {
		for _, b := range row.Buttons {
			if b.Action.Data == "/addr revoke alert --yes" {
				found = true
			}
		}
	}
	if !found {
		t.Fatal("撤销应要求二次确认")
	}
}

func TestNeedsAdmin(t *testing.T) {
	for _, args := range [][]string{{"create"}, {"create", "--yes"}, {"revoke", "alert"}, {"revoke", "alert", "--yes"}} {
		if !needsAdmin("/addr", args) {
			t.Errorf("/addr %v 应需要管理员权限", args)
		}
	}
	for _, c := range []struct {
		cmd  string
		args []string
	}{
		{"/addr", nil},
		{"/addr", []string{"list"}},
		{"/help", nil},
		{"/doctor", nil},
		{"/stats", nil},
		{"/msg", []string{"list"}},
		{"/msg", []string{"show", "abcd"}},
		{"/test", nil},
	} {
		if needsAdmin(c.cmd, c.args) {
			t.Errorf("%s %v 不应需要管理员权限", c.cmd, c.args)
		}
	}
}
