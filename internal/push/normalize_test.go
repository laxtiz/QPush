package push

import (
	"strings"
	"testing"
)

func TestParseNative(t *testing.T) {
	tests := []struct {
		name    string
		body    string
		want    Kind
		wantErr bool
	}{
		{"text", `{"content":"hello"}`, KindText, false},
		{"markdown", `{"markdown":{"content":"## hi"}}`, KindMarkdown, false},
		{"card", `{"card":{"type":"tuwen","content":{"title":"t","description":"d","url":"https://e.com","pic_url":"https://e.com/a.png"}}}`, KindCard, false},
		{"card without type", `{"card":{"content":{"title":"t","description":"d","url":"https://e.com","pic_url":"https://e.com/a.png"}}}`, KindCard, false},
		{"infer md over content", `{"msg_type":2,"markdown":{"content":"x"}}`, KindMarkdown, false},
		{"empty", `{}`, 0, true},
		{"conflict", `{"content":"a","markdown":{"content":"b"}}`, 0, true},
		{"type mismatch", `{"msg_type":2,"content":"a"}`, 0, true},
		{"bad type", `{"msg_type":5,"content":"a"}`, 0, true},
		{"not json", `not json`, 0, true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			m, err := ParseNative([]byte(tc.body))
			if tc.wantErr {
				if err == nil {
					t.Fatalf("期望报错，实际得到 %+v", m)
				}
				return
			}
			if err != nil {
				t.Fatalf("解析失败: %v", err)
			}
			if m.Kind != tc.want {
				t.Fatalf("Kind = %v, want %v", m.Kind, tc.want)
			}
		})
	}
}

func TestFlattenMarkdown(t *testing.T) {
	md := "## 标题\n\n- 列表 **加粗**\n\n[链接](https://e.com)\n\n![图](https://e.com/a.png)"
	got := Flatten(Message{Kind: KindMarkdown, Markdown: md})
	if got.Kind != KindText {
		t.Fatalf("Kind = %v, want text", got.Kind)
	}
	for _, unwanted := range []string{"##", "**", "](http"} {
		if strings.Contains(got.Content, unwanted) {
			t.Fatalf("仍残留 markdown 标记 %q: %s", unwanted, got.Content)
		}
	}
	for _, want := range []string{"标题", "列表", "加粗", "链接 (https://e.com)", "[图片]", "[图]"} {
		if !strings.Contains(got.Content, want) && want != "[图]" {
			t.Fatalf("缺少内容 %q: %s", want, got.Content)
		}
	}
}

func TestFlattenCard(t *testing.T) {
	got := Flatten(Message{Kind: KindCard, Card: &Card{
		Title: "标题", Description: "描述", URL: "https://e.com",
	}})
	if got.Content != "标题\n描述\nhttps://e.com" {
		t.Fatalf("内容不符: %q", got.Content)
	}
}

func TestFallbacksCard(t *testing.T) {
	m := Message{Kind: KindCard, Card: &Card{
		Title: "标题", Description: "描述", URL: "https://e.com", PicURL: "https://e.com/a.png",
	}}
	chain := fallbacks(m)
	if len(chain) != 2 {
		t.Fatalf("卡片应降级两级（Markdown → 纯文本），得到 %d", len(chain))
	}
	if chain[0].Kind != KindMarkdown {
		t.Fatalf("第一级应为 Markdown，得到 %v", chain[0].Kind)
	}
	for _, want := range []string{
		"## 标题",
		"描述",
		"![图片#0 #0](https://e.com/a.png)",
		"[查看详情](https://e.com)",
	} {
		if !strings.Contains(chain[0].Markdown, want) {
			t.Errorf("Markdown 降级缺少 %q: %s", want, chain[0].Markdown)
		}
	}
	if chain[1].Kind != KindText {
		t.Fatalf("第二级应为纯文本，得到 %v", chain[1].Kind)
	}
}

func TestFallbacksMarkdown(t *testing.T) {
	chain := fallbacks(Message{Kind: KindMarkdown, Markdown: "## hi"})
	if len(chain) != 1 || chain[0].Kind != KindText {
		t.Fatalf("Markdown 应只降级为纯文本: %+v", chain)
	}
	if got := fallbacks(Message{Kind: KindText}); got != nil {
		t.Fatalf("纯文本不应有降级链: %+v", got)
	}
}

func TestFlattenTable(t *testing.T) {
	md := "## 统计\n\n| 指标 | 数值 |\n| --- | --- |\n| 成功 | 8 |\n| 失败 | 3 |"
	got := Flatten(Message{Kind: KindMarkdown, Markdown: md})
	for _, unwanted := range []string{"| ---", "##"} {
		if strings.Contains(got.Content, unwanted) {
			t.Fatalf("未清理 %q: %s", unwanted, got.Content)
		}
	}
	for _, want := range []string{"统计", "指标  数值", "成功  8"} {
		if !strings.Contains(got.Content, want) {
			t.Fatalf("缺少 %q: %s", want, got.Content)
		}
	}
}

func TestParseNativeCardValidation(t *testing.T) {
	ok := []string{
		`{"card":{"type":"tuwen","content":{"title":"标题","description":"描述","url":"https://e.com","pic_url":"https://e.com/a.png"}}}`,
		// type 可省略，默认 tuwen
		`{"card":{"content":{"title":"标题","description":"描述","url":"https://e.com","pic_url":"https://e.com/a.png"}}}`,
	}
	for i, b := range ok {
		if _, err := ParseNative([]byte(b)); err != nil {
			t.Fatalf("第 %d 个合法卡片应通过: %v", i+1, err)
		}
	}

	bad := []string{
		`{"card":{"type":"tuwen","content":{"title":"","description":"d","url":"https://e.com","pic_url":"https://e.com/a.png"}}}`,
		`{"card":{"type":"tuwen","content":{"title":"t","description":"","url":"https://e.com","pic_url":"https://e.com/a.png"}}}`,
		`{"card":{"type":"tuwen","content":{"title":"t","description":"d","url":"http://e.com","pic_url":"https://e.com/a.png"}}}`,
		`{"card":{"type":"tuwen","content":{"title":"t","description":"d","url":"https://e.com","pic_url":"http://e.com/a.png"}}}`,
	}
	for i, b := range bad {
		if _, err := ParseNative([]byte(b)); err == nil {
			t.Errorf("第 %d 个非法卡片未被拒绝", i+1)
		}
	}
}
