package push

import (
	"encoding/json"
	"fmt"
	"strings"
)

// NativePayload 是与 QQ 官方发消息接口对齐的对外请求体。
type NativePayload struct {
	MsgType  *int   `json:"msg_type"`
	Content  string `json:"content"`
	Markdown *struct {
		Content string `json:"content"`
	} `json:"markdown"`
	Card json.RawMessage `json:"card"`
}

// ParseNative 把 native 格式的请求体解析为内部消息。
//
// 校验规则与官方一致：
//   - 内容字段全空 → 报错
//   - 多个内容字段同时提供 → 报错
//   - 省略 msg_type 时按字段推断
func ParseNative(body []byte) (Message, error) {
	var p NativePayload
	if err := json.Unmarshal(body, &p); err != nil {
		return Message{}, fmt.Errorf("payload 不是合法 JSON: %w", err)
	}

	hasContent := strings.TrimSpace(p.Content) != ""
	hasMarkdown := p.Markdown != nil && strings.TrimSpace(p.Markdown.Content) != ""
	hasCard := len(p.Card) > 0 && string(p.Card) != "null"

	count := 0
	for _, v := range []bool{hasContent, hasMarkdown, hasCard} {
		if v {
			count++
		}
	}

	switch {
	case count == 0:
		return Message{}, fmt.Errorf("payload 为空：需要 content、markdown 或 card 之一")
	case count > 1:
		return Message{}, fmt.Errorf("payload 冲突：content / markdown / card 只能提供一个")
	}

	// 显式 msg_type 与字段一致性校验
	if p.MsgType != nil {
		switch *p.MsgType {
		case 0:
			if !hasContent {
				return Message{}, fmt.Errorf("msg_type=0 需要非空 content")
			}
		case 2:
			if !hasMarkdown {
				return Message{}, fmt.Errorf("msg_type=2 需要 markdown.content")
			}
		case 8:
			if !hasCard {
				return Message{}, fmt.Errorf("msg_type=8 需要 card")
			}
		default:
			return Message{}, fmt.Errorf("不支持的 msg_type=%d（仅支持 0 / 2 / 8）", *p.MsgType)
		}
	}

	switch {
	case hasMarkdown:
		return Message{Kind: KindMarkdown, Markdown: p.Markdown.Content}, nil
	case hasCard:
		card, err := parseCard(p.Card)
		if err != nil {
			return Message{}, err
		}
		return Message{Kind: KindCard, Card: card}, nil
	default:
		return Message{Kind: KindText, Content: p.Content}, nil
	}
}

// parseCard 解析图文卡片（tuwen）。
func parseCard(raw json.RawMessage) (*Card, error) {
	var c struct {
		Type    string `json:"type"`
		Content struct {
			Title       string `json:"title"`
			Description string `json:"description"`
			URL         string `json:"url"`
			PicURL      string `json:"pic_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("card 结构非法: %w", err)
	}
	if c.Type != "" && c.Type != "tuwen" {
		return nil, fmt.Errorf("仅支持 card.type=tuwen，收到 %q", c.Type)
	}
	if err := validateCard(c.Content.Title, c.Content.Description, c.Content.URL, c.Content.PicURL); err != nil {
		return nil, err
	}
	return &Card{
		Type:        "tuwen",
		Title:       c.Content.Title,
		Description: c.Content.Description,
		URL:         c.Content.URL,
		PicURL:      c.Content.PicURL,
	}, nil
}

// validateCard 按官方限制校验图文卡片字段。
// title 1-50 字符、description 1-200 字符、url/pic_url 必须 https 且 <=1024。
func validateCard(title, description, url, picURL string) error {
	title = strings.TrimSpace(title)
	description = strings.TrimSpace(description)

	switch {
	case title == "":
		return fmt.Errorf("card.content.title 不能为空")
	case len([]rune(title)) > 50:
		return fmt.Errorf("card.content.title 超过 50 字符")
	case description == "":
		return fmt.Errorf("card.content.description 不能为空")
	case len([]rune(description)) > 200:
		return fmt.Errorf("card.content.description 超过 200 字符")
	case !strings.HasPrefix(url, "https://"):
		return fmt.Errorf("card.content.url 必须是 https 链接")
	case len(url) > 1024:
		return fmt.Errorf("card.content.url 超过 1024 字符")
	case !strings.HasPrefix(picURL, "https://"):
		return fmt.Errorf("card.content.pic_url 必须是 https 链接")
	case len(picURL) > 1024:
		return fmt.Errorf("card.content.pic_url 超过 1024 字符")
	}
	return nil
}
