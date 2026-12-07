package push

import (
	"regexp"
	"strings"
)

var (
	reHeading    = regexp.MustCompile(`(?m)^#{1,6}\s*`)
	reBoldItalic = regexp.MustCompile(`(\*{1,3}|_{1,3}|~~)([^*_~]+)(\*{1,3}|_{1,3}|~~)`)
	reImage      = regexp.MustCompile(`!\[([^\]]*)\]\(([^)]+)\)`)
	reLink       = regexp.MustCompile(`\[([^\]]+)\]\(([^)]+)\)`)
	reInlineCode = regexp.MustCompile("`([^`]*)`")
	reCodeFence  = regexp.MustCompile("(?m)^```.*$")
	reHR         = regexp.MustCompile(`(?m)^-{3,}\s*$`)
	reTableSep   = regexp.MustCompile(`(?m)^\s*\|[\s:|-]+\|\s*$`)
)

// Flatten 把 Markdown / Card 变为纯文本，用于发送失败后的降级。
func Flatten(m Message) Message {
	switch m.Kind {
	case KindMarkdown:
		return Message{Kind: KindText, Content: markdownToText(m.Markdown)}
	case KindCard:
		return Message{Kind: KindText, Content: cardToText(m.Card)}
	default:
		return m
	}
}

func markdownToText(md string) string {
	s := md

	s = reCodeFence.ReplaceAllString(s, "")
	s = reImage.ReplaceAllString(s, "[图片] $1 ($2)")
	s = reLink.ReplaceAllString(s, "$1 ($2)")
	s = reInlineCode.ReplaceAllString(s, "$1")
	s = reBoldItalic.ReplaceAllString(s, "$2")
	s = reHeading.ReplaceAllString(s, "")
	s = reHR.ReplaceAllString(s, "────────")
	s = reTableSep.ReplaceAllString(s, "")
	s = flattenTables(s)

	return strings.TrimSpace(s)
}

func cardToText(c *Card) string {
	if c == nil {
		return ""
	}
	var b strings.Builder
	if c.Title != "" {
		b.WriteString(c.Title)
		b.WriteString("\n")
	}
	if c.Description != "" {
		b.WriteString(c.Description)
		b.WriteString("\n")
	}
	if c.URL != "" {
		b.WriteString(c.URL)
	}
	return strings.TrimSpace(b.String())
}

// flattenTables 把 Markdown 表格行转为「单元格以空格分隔」的纯文本。
func flattenTables(s string) string {
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))

	for _, ln := range lines {
		t := strings.TrimSpace(ln)
		if strings.HasPrefix(t, "|") && strings.HasSuffix(t, "|") && strings.Count(t, "|") >= 2 {
			cells := strings.Split(strings.Trim(t, "|"), "|")
			parts := make([]string, 0, len(cells))
			for _, c := range cells {
				parts = append(parts, strings.TrimSpace(c))
			}
			out = append(out, strings.Join(parts, "  "))
			continue
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}
