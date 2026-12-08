package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"qpush/internal/buildinfo"
	"qpush/internal/config"
)

type checkItem struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | failed | skipped
	Detail string `json:"detail,omitempty"`
}

type checkResult struct {
	OK       bool           `json:"ok"`
	Version  buildinfo.Info `json:"version"`
	Checks   []checkItem    `json:"checks"`
	Warnings []string       `json:"warnings,omitempty"`
}

func runCheck(args []string) error {
	fs := newFlagSet("check")
	offline := fs.Bool("offline", false, "跳过 QQ 鉴权，仅检查配置与数据库")
	asJSON := fs.Bool("json", false, "以 JSON 输出")
	if err := fs.Parse(args); err != nil {
		return err
	}

	result := checkResult{OK: true, Version: buildinfo.Current()}
	add := func(name, status, detail string) {
		result.Checks = append(result.Checks, checkItem{Name: name, Status: status, Detail: detail})
		if status == "failed" {
			result.OK = false
		}
	}

	cfg, _, client, err := newRuntime()
	if err != nil {
		add("config", "failed", err.Error())
		return finishCheck(result, *asJSON)
	}
	add("config", "ok", fmt.Sprintf("event_mode=%s, db=%s", cfg.EventMode, cfg.DBPath))

	st, err := openStore(cfg)
	if err != nil {
		add("database", "failed", err.Error())
	} else {
		defer st.Close()
		add("database", "ok", cfg.DBPath)
	}

	if *offline {
		add("qq", "skipped", "--offline")
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		info, err := client.Me(ctx)
		if err != nil {
			add("qq", "failed", err.Error())
		} else {
			add("qq", "ok", info.Username)
		}
	}

	if cfg.EventMode == config.EventModeWebhook && cfg.PublicBaseURL == "" {
		result.Warnings = append(result.Warnings, "EVENT_MODE=webhook 但 PUBLIC_BASE_URL 为空：生成的推送地址会是 localhost")
	}
	if cfg.MCPToken == "" {
		result.Warnings = append(result.Warnings, "管理型 MCP 已关闭（MCP_TOKEN 未设置）")
	}
	if !cfg.AutoSetup {
		result.Warnings = append(result.Warnings, "自动初始化已关闭（AUTO_SETUP=false）")
	}

	return finishCheck(result, *asJSON)
}

func finishCheck(result checkResult, asJSON bool) error {
	if asJSON {
		b, _ := json.MarshalIndent(result, "", "  ")
		fmt.Println(string(b))
	} else {
		fmt.Printf("QPush 部署自检  %s\n", result.Version.String())
		for _, c := range result.Checks {
			mark := "OK"
			switch c.Status {
			case "failed":
				mark = "FAIL"
			case "skipped":
				mark = "SKIP"
			}
			if c.Detail != "" {
				fmt.Printf("  [%s] %-9s %s\n", mark, c.Name, c.Detail)
			} else {
				fmt.Printf("  [%s] %s\n", mark, c.Name)
			}
		}
		for _, w := range result.Warnings {
			fmt.Printf("  [WARN] %s\n", w)
		}
	}
	if !result.OK {
		return fmt.Errorf("自检未通过")
	}
	return nil
}
