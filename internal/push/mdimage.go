package push

import (
	"regexp"
	"strings"
)

var (
	reMDImage  = regexp.MustCompile(`!\[([^\]]*)\]\(([^)\s]+)\)`)
	reImageDim = regexp.MustCompile(`#\d+(?:px)?`)
)

// NormalizeImageSizes 给缺少尺寸的 Markdown 图片补上 #0 #0。
//
// QQ 只有在 alt 中带 #宽px #高px 时才把 ![]() 渲染为图片，
// 否则会原样显示 [alt]；#0 #0 表示按原图比例自动缩放（实机验证）。
func NormalizeImageSizes(md string) string {
	return reMDImage.ReplaceAllStringFunc(md, func(m string) string {
		sub := reMDImage.FindStringSubmatch(m)
		alt, url := sub[1], sub[2]
		if reImageDim.MatchString(alt) {
			return m
		}
		if strings.TrimSpace(alt) == "" {
			alt = "图片"
		}
		return "![" + alt + "#0 #0](" + url + ")"
	})
}
