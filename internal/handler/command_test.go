package handler

import "testing"

func TestCleanContent(t *testing.T) {
	tests := map[string]string{
		"<@7808576A0C6049B07726A84AA17B1315> /bind alert": "/bind alert",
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
	cmd, args := splitCommand("/BIND alert")
	if cmd != "/bind" || len(args) != 1 || args[0] != "alert" {
		t.Fatalf("got cmd=%q args=%v", cmd, args)
	}

	cmd, _ = splitCommand("/bind@云笺 alert")
	if cmd != "/bind" {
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
	group := clickCommand("/push show abcd1234", "abcd1234", true)
	wantGroup := `<qqbot-cmd-input text="/push show abcd1234" show="abcd1234" />`
	if group != wantGroup {
		t.Fatalf("群聊标签不符:\n got %s\nwant %s", group, wantGroup)
	}

	user := clickCommand("/push show abcd1234", "abcd1234", false)
	wantUser := `<qqbot-cmd-enter text="/push show abcd1234" />`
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
