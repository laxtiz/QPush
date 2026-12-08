package push

import "testing"

func TestNormalizeImageSizes(t *testing.T) {
	cases := map[string]string{
		"![a](https://e.com/a.png)":             "![a#0 #0](https://e.com/a.png)",
		"![](https://e.com/a.png)":              "![图片#0 #0](https://e.com/a.png)",
		"![a#120px #80px](https://e.com/a.png)": "![a#120px #80px](https://e.com/a.png)",
		"![a#0 #0](https://e.com/a.png)":        "![a#0 #0](https://e.com/a.png)",
		"![a#120px](https://e.com/a.png)":       "![a#120px](https://e.com/a.png)",
		"文字 ![a](https://e.com/a.png) 结尾":       "文字 ![a#0 #0](https://e.com/a.png) 结尾",
		"[链接](https://e.com)":                   "[链接](https://e.com)",
		"没有图片":                                  "没有图片",
	}
	for in, want := range cases {
		if got := NormalizeImageSizes(in); got != want {
			t.Errorf("NormalizeImageSizes(%q) = %q, want %q", in, got, want)
		}
	}

	multi := "![a](https://e.com/a.png)\n![b](https://e.com/b.png)"
	want := "![a#0 #0](https://e.com/a.png)\n![b#0 #0](https://e.com/b.png)"
	if got := NormalizeImageSizes(multi); got != want {
		t.Errorf("多图: got %q, want %q", got, want)
	}
}
