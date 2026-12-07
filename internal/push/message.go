package push

import "qpush/internal/qq"

// Kind 是内部消息格式。
type Kind int

const (
	KindText Kind = iota
	KindMarkdown
	KindCard
)

func (k Kind) String() string {
	switch k {
	case KindText:
		return "text"
	case KindMarkdown:
		return "markdown"
	case KindCard:
		return "card"
	default:
		return "unknown"
	}
}

// Card 是图文卡片（v0 不发送，仅解析与降级用）。
type Card struct {
	Type        string
	Title       string
	Description string
	URL         string
	PicURL      string
}

// Message 是归一化后的内部消息。
type Message struct {
	Kind     Kind
	Content  string       // KindText
	Markdown string       // KindMarkdown
	Card     *Card        // KindCard
	Keyboard *qq.Keyboard // 可选：内联按钮（降级为纯文本时会丢弃）
}
