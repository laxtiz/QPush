package qq

import "testing"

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
