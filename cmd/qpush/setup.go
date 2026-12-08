package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"qpush/internal/qq"
)

// panelRemark 用于识别本程序创建的面板，便于幂等更新。
const panelRemark = "qpush-default"

// defaultMenuItems 是单聊底部自定义菜单（全局生效）。
// name 最多 10 字符（中文按 2 计），send_message 是点击后填入输入框的文本。
func defaultMenuItems() []qq.MenuItem {
	return []qq.MenuItem{
		{Name: "帮助", Type: "send_message", SendMessage: "/help"},
		{Name: "推送地址", Type: "send_message", SendMessage: "/addr list"},
		{Name: "最近投递", Type: "send_message", SendMessage: "/msg list"},
		{Name: "通道自检", Type: "send_message", SendMessage: "/doctor"},
		{Name: "使用说明", Type: "send_message", SendMessage: "/guide"},
	}
}

// defaultPanelItems 是群聊指令面板。
// name 即点击后填入输入框的文本（最多 14 字符），desc 为说明（最多 30 字符）。
func defaultPanelItems() []qq.PanelItem {
	return []qq.PanelItem{
		{Name: "/help", Desc: "按钮式命令菜单", Type: "command"},
		{Name: "/guide", Desc: "使用说明与推送格式", Type: "command"},
		{Name: "/addr list", Desc: "查看当前推送地址", Type: "command"},
		{Name: "/msg list", Desc: "查看最近投递记录", Type: "command"},
		{Name: "/doctor", Desc: "检查推送权限与接收模式", Type: "command"},
	}
}

func runSetup(args []string) error {
	fs := newFlagSet("setup")
	dry := fs.Bool("dry-run", false, "只打印配置，不调用接口")
	skipMenu := fs.Bool("skip-menu", false, "跳过单聊自定义菜单")
	skipPanel := fs.Bool("skip-panel", false, "跳过群聊指令面板")
	if err := fs.Parse(args); err != nil {
		return err
	}

	_, _, client, err := newRuntime()
	if err != nil {
		return err
	}

	menuItems := defaultMenuItems()
	panel := qq.Panel{Items: defaultPanelItems(), Remark: panelRemark}

	if *dry {
		out := map[string]any{"menu": qq.Menu{Items: menuItems}, "panel": panel}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	if !*skipMenu {
		version, err := client.PutMenu(ctx, menuItems)
		if err != nil {
			return fmt.Errorf("设置单聊菜单失败: %w", err)
		}
		fmt.Printf("单聊自定义菜单已更新（版本 %d）\n", version)
	}

	if !*skipPanel {
		records, err := client.ListPanels(ctx, "group")
		if err != nil {
			return fmt.Errorf("查询群聊指令面板失败: %w", err)
		}

		var existing *qq.PanelRecord
		for i := range records {
			if records[i].Panel.Remark == panelRemark {
				existing = &records[i]
				break
			}
		}

		if existing != nil {
			version, err := client.UpdatePanel(ctx, existing.PanelID, panel)
			if err != nil {
				return fmt.Errorf("更新群聊指令面板失败: %w", err)
			}
			fmt.Printf("群聊指令面板已更新（%s，版本 %d）\n", existing.PanelID, version)
		} else {
			id, err := client.CreatePanel(ctx, qq.PanelCreateRequest{
				Scope:      "group",
				TargetType: "all",
				Panel:      panel,
			})
			if err != nil {
				return fmt.Errorf("创建群聊指令面板失败: %w", err)
			}
			fmt.Printf("群聊指令面板已创建（%s）\n", id)
		}
	}

	fmt.Println("\n提示：面板中的指令点击后会填入输入框，用户仍需手动发送；")
	fmt.Println("      完整交互请使用 /help 的按钮菜单。")
	return nil
}
