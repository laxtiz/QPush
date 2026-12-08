package main

import (
	"strings"
	"testing"
	"unicode"
)

// weight 按平台规则估算字符数：中文/全角算 2，ASCII 算 1。
func weight(s string) int {
	n := 0
	for _, r := range s {
		if r > unicode.MaxASCII {
			n += 2
			continue
		}
		n++
	}
	return n
}

func TestMenuItemsConstraints(t *testing.T) {
	items := defaultMenuItems()
	if len(items) > 10 {
		t.Fatalf("菜单项超过 10 个: %d", len(items))
	}
	for _, it := range items {
		if weight(it.Name) > 10 {
			t.Errorf("菜单名超长(%d): %s", weight(it.Name), it.Name)
		}
		if it.Type != "send_message" {
			t.Errorf("菜单项类型应为 send_message: %s", it.Type)
		}
		if !strings.HasPrefix(it.SendMessage, "/") {
			t.Errorf("send_message 应为命令: %s", it.SendMessage)
		}
	}
}

func TestSetupUpToDate(t *testing.T) {
	if !setupUpToDate("1", 1) {
		t.Fatal("相同版本应视为已初始化")
	}
	for _, stored := range []string{"", "0", "2", "bad"} {
		if setupUpToDate(stored, 1) {
			t.Fatalf("标记 %q 不应视为最新", stored)
		}
	}
}

func TestPanelItemsConstraints(t *testing.T) {
	items := defaultPanelItems()
	if len(items) > 20 {
		t.Fatalf("面板元素超过 20 个: %d", len(items))
	}
	for _, it := range items {
		// name 即点击后填入输入框的文本
		if weight(it.Name) > 14 {
			t.Errorf("面板元素名超长(%d): %s", weight(it.Name), it.Name)
		}
		if !strings.HasPrefix(it.Name, "/") {
			t.Errorf("面板元素应为命令: %s", it.Name)
		}
		if weight(it.Desc) > 30 {
			t.Errorf("面板描述超长(%d): %s", weight(it.Desc), it.Desc)
		}
		if it.Type != "command" {
			t.Errorf("面板元素类型应为 command: %s", it.Type)
		}
	}
}
