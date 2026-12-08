package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"qpush/internal/qq"
	"qpush/internal/store"
)

// panelRemark 用于识别本程序创建的面板，便于幂等更新。
const panelRemark = "qpush-default"

// setupVersion 在菜单/面板定义变化时递增；serve 会按此标记自动重装一次。
const setupVersion = 1

// setupVersionKey 是 settings 表中的自动初始化标记。
const setupVersionKey = "setup_version"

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

// setupResult 描述一次菜单/面板安装的结果。
type setupResult struct {
	MenuVersion  int
	PanelID      string
	PanelVersion int
	PanelCreated bool
}

// installMenusAndPanel 安装单聊菜单与群指令面板（幂等）。
func installMenusAndPanel(ctx context.Context, client *qq.Client, skipMenu, skipPanel bool) (*setupResult, error) {
	res := &setupResult{}
	panel := qq.Panel{Items: defaultPanelItems(), Remark: panelRemark}

	if !skipMenu {
		version, err := client.PutMenu(ctx, defaultMenuItems())
		if err != nil {
			return nil, fmt.Errorf("设置单聊菜单失败: %w", err)
		}
		res.MenuVersion = version
	}

	if !skipPanel {
		records, err := client.ListPanels(ctx, "group")
		if err != nil {
			return nil, fmt.Errorf("查询群聊指令面板失败: %w", err)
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
				return nil, fmt.Errorf("更新群聊指令面板失败: %w", err)
			}
			res.PanelID, res.PanelVersion = existing.PanelID, version
		} else {
			id, err := client.CreatePanel(ctx, qq.PanelCreateRequest{
				Scope:      "group",
				TargetType: "all",
				Panel:      panel,
			})
			if err != nil {
				return nil, fmt.Errorf("创建群聊指令面板失败: %w", err)
			}
			res.PanelID, res.PanelCreated = id, true
		}
	}
	return res, nil
}

func runSetup(args []string) error {
	fs := newFlagSet("setup")
	dry := fs.Bool("dry-run", false, "只打印配置，不调用接口")
	skipMenu := fs.Bool("skip-menu", false, "跳过单聊自定义菜单")
	skipPanel := fs.Bool("skip-panel", false, "跳过群聊指令面板")
	if err := fs.Parse(args); err != nil {
		return err
	}

	cfg, _, client, err := newRuntime()
	if err != nil {
		return err
	}

	if *dry {
		out := map[string]any{
			"menu":  qq.Menu{Items: defaultMenuItems()},
			"panel": qq.Panel{Items: defaultPanelItems(), Remark: panelRemark},
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		fmt.Println(string(b))
		return nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	res, err := installMenusAndPanel(ctx, client, *skipMenu, *skipPanel)
	if err != nil {
		return err
	}
	if res.MenuVersion > 0 {
		fmt.Printf("单聊自定义菜单已更新（版本 %d）\n", res.MenuVersion)
	}
	if res.PanelID != "" {
		if res.PanelCreated {
			fmt.Printf("群聊指令面板已创建（%s）\n", res.PanelID)
		} else {
			fmt.Printf("群聊指令面板已更新（%s，版本 %d）\n", res.PanelID, res.PanelVersion)
		}
	}

	// 完整安装成功才写入版本标记；跳过某项时留给 serve 或下次手动 setup。
	if !*skipMenu && !*skipPanel {
		st, err := openStore(cfg)
		if err != nil {
			return err
		}
		defer st.Close()
		if err := st.SetSetting(ctx, setupVersionKey, strconv.Itoa(setupVersion)); err != nil {
			return fmt.Errorf("记录自动初始化版本失败: %w", err)
		}
	}

	fmt.Println("\n提示：面板中的指令点击后会填入输入框，用户仍需手动发送；")
	fmt.Println("      完整交互请使用 /help 的按钮菜单。")
	return nil
}

// setupUpToDate 判断 settings 中的标记是否已经对应当前 setupVersion。
func setupUpToDate(stored string, current int) bool {
	return stored == strconv.Itoa(current)
}

// autoSetupIfNeeded 在 serve 启动后按 setupVersion 自动安装菜单/面板。
// 失败只记日志，不阻止服务运行；下次启动会重试。
func autoSetupIfNeeded(ctx context.Context, st *store.Store, client *qq.Client, log *slog.Logger, current int) error {
	stored, err := st.GetSetting(ctx, setupVersionKey)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("读取自动初始化标记失败: %w", err)
	}
	if setupUpToDate(stored, current) {
		log.Debug("自动初始化已是最新", "setup_version", current)
		return nil
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	log.Info("自动初始化：安装单聊菜单与群指令面板", "setup_version", current)
	res, err := installMenusAndPanel(ctx, client, false, false)
	if err != nil {
		return err
	}
	if err := st.SetSetting(ctx, setupVersionKey, strconv.Itoa(current)); err != nil {
		return fmt.Errorf("记录自动初始化版本失败: %w", err)
	}
	log.Info("自动初始化完成", "menu_version", res.MenuVersion, "panel_id", res.PanelID, "created", res.PanelCreated)
	return nil
}
