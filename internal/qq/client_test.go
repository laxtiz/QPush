package qq

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestBuildRequestBodyCard(t *testing.T) {
	m := OutgoingMessage{
		MsgType: MsgTypeCard,
		Card: &Card{
			Type: "tuwen",
			Content: CardContent{
				Title:       "标题",
				Description: "描述",
				URL:         "https://example.com",
				PicURL:      "https://example.com/a.png",
			},
		},
	}

	body, err := buildRequestBody(m, nil)
	if err != nil {
		t.Fatalf("构造失败: %v", err)
	}
	if body.MsgType != 8 || body.Card == nil {
		t.Fatalf("卡片字段缺失: %+v", body)
	}
	if body.Card.Type != "tuwen" {
		t.Fatalf("card.type = %s", body.Card.Type)
	}

	if _, err := buildRequestBody(OutgoingMessage{MsgType: MsgTypeCard}, nil); err == nil {
		t.Fatal("缺少 card 时应报错")
	}
}

func TestBuildRequestBodyPassiveEventID(t *testing.T) {
	body, err := buildRequestBody(
		OutgoingMessage{MsgType: MsgTypeText, Content: "hi"},
		&Passive{EventID: "INTERACTION_CREATE:abc"},
	)
	if err != nil {
		t.Fatal(err)
	}
	if body.EventID != "INTERACTION_CREATE:abc" || body.MsgID != "" {
		t.Fatalf("event_id 处理不正确: %+v", body)
	}
}

func TestBuildRequestBodyKeyboardExtras(t *testing.T) {
	m := OutgoingMessage{
		MsgType:  MsgTypeMarkdown,
		Markdown: "hi",
		Keyboard: &Keyboard{Content: KeyboardContent{Rows: []KeyboardRow{{Buttons: []Button{{
			ID:      "b1",
			GroupID: "g1",
			RenderData: RenderData{
				Label: "撤销", VisitedLabel: "撤销", Style: 3,
			},
			Action: ButtonAction{
				Type: 1, Data: "/addr revoke x --yes", Permission: &Permission{Type: 2},
				Modal: &Modal{Content: "确认撤销？", ConfirmText: "撤销", CancelText: "取消"},
			},
		}}}}}},
	}

	body, err := buildRequestBody(m, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"group_id":"g1"`, `"style":3`, `"modal":{`, `"confirm_text":"撤销"`, `"cancel_text":"取消"`} {
		if !strings.Contains(string(raw), want) {
			t.Fatalf("序列化缺少 %s: %s", want, raw)
		}
	}
}

func TestDeleteMessage(t *testing.T) {
	var gotMethod, gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod, gotPath, gotAuth = r.Method, r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	tm := &TokenManager{token: "test-token", expiresAt: time.Now().Add(time.Hour)}
	c := NewClient(tm, nil, WithBaseURL(srv.URL))

	if err := c.DeleteUserMessage(context.Background(), "U1", "M1"); err != nil {
		t.Fatal(err)
	}
	if gotMethod != http.MethodDelete || gotPath != "/v2/users/U1/messages/M1" || gotAuth != "QQBot test-token" {
		t.Fatalf("请求不符: method=%s path=%s auth=%s", gotMethod, gotPath, gotAuth)
	}

	if err := c.DeleteGroupMessage(context.Background(), "G1", "M2"); err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v2/groups/G1/messages/M2" {
		t.Fatalf("群聊撤回路径不符: %s", gotPath)
	}

	if err := c.DeleteUserMessage(context.Background(), "", "M1"); err == nil {
		t.Fatal("openid 为空时应报错")
	}
	if err := c.DeleteUserMessage(context.Background(), "U1", ""); err == nil {
		t.Fatal("message_id 为空时应报错")
	}
}

func TestDeleteMessageError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":40064004,"message":"已超出消息撤回时限"}`))
	}))
	defer srv.Close()

	tm := &TokenManager{token: "t", expiresAt: time.Now().Add(time.Hour)}
	c := NewClient(tm, nil, WithBaseURL(srv.URL))

	err := c.DeleteGroupMessage(context.Background(), "G1", "M1")
	if code := ErrorCode(err); code != "40064004" {
		t.Fatalf("期望错误码 40064004, 得到 %q (%v)", code, err)
	}
}

func TestGroupInfo(t *testing.T) {
	var gotPath, gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
		w.WriteHeader(http.StatusOK)
		w.Write([]byte(`{"group_openid":"G1","group_name":"读书分享会","group_member_num":256}`))
	}))
	defer srv.Close()

	tm := &TokenManager{token: "test-token", expiresAt: time.Now().Add(time.Hour)}
	c := NewClient(tm, nil, WithBaseURL(srv.URL))

	info, err := c.GroupInfo(context.Background(), "G1")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v2/groups/G1/info" || gotAuth != "QQBot test-token" {
		t.Fatalf("请求不符: path=%s auth=%s", gotPath, gotAuth)
	}
	if info.GroupName != "读书分享会" || info.GroupMemberNum != 256 {
		t.Fatalf("解析不符: %+v", info)
	}

	if _, err := c.GroupInfo(context.Background(), ""); err == nil {
		t.Fatal("group_openid 为空时应报错")
	}
}
