package handler

import (
	"context"
	"strings"
	"testing"
	"time"

	"qpush/internal/qq"
	"qpush/internal/store"
)

func TestCleanContent(t *testing.T) {
	tests := map[string]string{
		"<@7808576A0C6049B07726A84AA17B1315> /addr create alert": "/addr create alert",
		"  /help  ": "/help",
		"普通聊天":      "普通聊天",
		"<@all> hi": "hi",
	}
	for in, want := range tests {
		if got := cleanContent(in); got != want {
			t.Errorf("cleanContent(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAtMe(t *testing.T) {
	var d messageEvent
	d.Mentions = append(d.Mentions, struct {
		IsYou  bool   `json:"is_you"`
		Scope  string `json:"scope"`
		OpenID string `json:"member_openid"`
	}{IsYou: false, Scope: "single"})
	if atMe(d) {
		t.Fatal("未 @ 机器人时不应判定为 at")
	}

	d.Mentions[0].IsYou = true
	if !atMe(d) {
		t.Fatal("@ 机器人时应判定为 at")
	}
}

func TestSplitCommand(t *testing.T) {
	cmd, args := splitCommand("/ADDR create alert")
	if cmd != "/addr" || len(args) != 2 || args[0] != "create" || args[1] != "alert" {
		t.Fatalf("got cmd=%q args=%v", cmd, args)
	}

	cmd, _ = splitCommand("/addr@云笺 alert")
	if cmd != "/addr" {
		t.Fatalf("应剥离 @机器人 后缀，got %q", cmd)
	}

	if cmd, _ := splitCommand("hello"); cmd != "hello" {
		t.Fatalf("普通文本应原样返回，got %q", cmd)
	}
}

func TestSanitizeName(t *testing.T) {
	if got := sanitizeName("al-ert_1"); got != "al-ert_1" {
		t.Fatalf("合法别名被改写: %q", got)
	}
	if got := sanitizeName("alert/../x"); got != "alertx" {
		t.Fatalf("非法字符未被过滤: %q", got)
	}
	if got := sanitizeName("abcdefghijklmnopqrstuvwxyz"); len(got) != 16 {
		t.Fatalf("超长别名未截断: %q (%d)", got, len(got))
	}
}

func TestRecvSettingText(t *testing.T) {
	cases := map[string]string{
		"all":                 "全量接收（all）",
		"only_mention":        "仅 @ 机器人（only_mention）",
		"mention_and_context": "最近 10 条（mention_and_context）",
		"":                    "未设置",
	}
	for in, want := range cases {
		if got := recvSettingText(in); got != want {
			t.Errorf("recvSettingText(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestWithMention(t *testing.T) {
	text := "## 结果"

	if got := withMention(text, "ABC", false); got != text {
		t.Fatalf("关闭时不应加 @: %q", got)
	}
	if got := withMention(text, "", true); got != text {
		t.Fatalf("无 member_openid 时不应加 @: %q", got)
	}

	want := `<qqbot-at-user id="ABC" />` + "\n\n" + text
	if got := withMention(text, "ABC", true); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestClickCommand(t *testing.T) {
	group := clickCommand("/msg show abcd1234", "abcd1234", true)
	wantGroup := `<qqbot-cmd-input text="/msg show abcd1234" show="abcd1234" />`
	if group != wantGroup {
		t.Fatalf("群聊标签不符:\n got %s\nwant %s", group, wantGroup)
	}

	user := clickCommand("/msg show abcd1234", "abcd1234", false)
	wantUser := `<qqbot-cmd-enter text="/msg show abcd1234" />`
	if user != wantUser {
		t.Fatalf("私聊标签不符:\n got %s\nwant %s", user, wantUser)
	}
}

func TestIsHex(t *testing.T) {
	for _, s := range []string{"abcd", "1234", "deadbeef"} {
		if !isHex(s) {
			t.Errorf("isHex(%q) 应为 true", s)
		}
	}
	for _, s := range []string{"", "ABCD", "xyz1", "12 34"} {
		if isHex(s) {
			t.Errorf("isHex(%q) 应为 false", s)
		}
	}
}

func TestAddrCreateRecallIntent(t *testing.T) {
	h, st := newTestHandler(t)
	ctx := context.Background()
	group, _ := st.EnsureTarget(ctx, store.TypeGroup, "G1", "")

	// 确认页不含地址，也不安排撤回
	res := h.exec(ctx, group, "/addr", []string{"create"})
	if res.recallAfter != 0 {
		t.Fatalf("确认页不应撤回, 得到 %v", res.recallAfter)
	}
	if strings.Contains(res.text, "```") {
		t.Fatal("确认页不应包含推送地址")
	}

	// 确认后创建成功：含完整地址，1 分钟后撤回
	res = h.exec(ctx, group, "/addr", []string{"create", "--yes"})
	if res.recallAfter != time.Minute {
		t.Fatalf("创建成功应安排 1 分钟后撤回, 得到 %v", res.recallAfter)
	}
	if strings.Count(res.text, "```") != 4 {
		t.Fatalf("推送地址与 MCP 地址应各自使用独立代码块: %q", res.text)
	}
	if !strings.Contains(res.text, "/h/") || !strings.Contains(res.text, "/mcp") {
		t.Fatalf("响应应同时包含推送地址与 MCP 地址: %q", res.text)
	}
	if !strings.Contains(res.text, "1 分钟后撤回") {
		t.Fatal("响应应提示撤回时间")
	}

	// 登记撤回任务
	h.scheduleRecall(ctx, group, "MSG1", res.recallAfter)
	r, err := st.GetRecallByMessageID(ctx, "MSG1")
	if err != nil {
		t.Fatal(err)
	}
	if r.TargetType != store.TypeGroup || r.OpenID != "G1" {
		t.Fatalf("撤回任务目标不符: %+v", r)
	}
}

func TestPageArg(t *testing.T) {
	cases := []struct {
		args []string
		want int
	}{
		{nil, 1},
		{[]string{"2"}, 2},
		{[]string{"0"}, 1},
		{[]string{"-3"}, 1},
		{[]string{"abc"}, 1},
		{[]string{"10000"}, 999},
	}
	for _, c := range cases {
		if got := pageArg(c.args); got != c.want {
			t.Errorf("pageArg(%v) = %d, want %d", c.args, got, c.want)
		}
	}
}

func TestGuideText(t *testing.T) {
	h, _ := newTestHandler(t)
	res := h.exec(context.Background(), nil, "/guide", nil)
	for _, want := range []string{"推送地址", "markdown", "json"} {
		if !strings.Contains(res.text, want) {
			t.Errorf("使用说明缺少 %q", want)
		}
	}
}

func TestTestCard(t *testing.T) {
	me := &qq.BotInfo{
		Username: "云笺",
		Avatar:   "http://example.com/avatar.png",
		ShareURL: "https://example.com/share",
	}
	card, ok := testCard(me)
	if !ok {
		t.Fatal("头像与分享地址齐全时应生成卡片")
	}
	if card.PicURL != "https://example.com/avatar.png" {
		t.Fatalf("头像应升级为 https: %s", card.PicURL)
	}
	if card.URL != me.ShareURL {
		t.Fatalf("卡片分享链接不符: %s", card.URL)
	}
	if len([]rune(card.Title)) > 50 || len([]rune(card.Description)) > 200 {
		t.Fatal("卡片文案超出平台限制")
	}

	for _, bad := range []*qq.BotInfo{
		nil,
		{Avatar: "https://example.com/avatar.png"},
		{ShareURL: "https://example.com/share"},
		{Avatar: "ftp://example.com/avatar.png", ShareURL: "https://example.com/share"},
		{Avatar: "https://example.com/avatar.png", ShareURL: "http://example.com/share"},
	} {
		if _, ok := testCard(bad); ok {
			t.Fatalf("链接缺失或非 https 时不应生成卡片: %+v", bad)
		}
	}
}
