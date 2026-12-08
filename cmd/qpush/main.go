package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"qpush/internal/buildinfo"
	"qpush/internal/config"
	"qpush/internal/event"
	"qpush/internal/handler"
	"qpush/internal/httpapi"
	"qpush/internal/ingest"
	"qpush/internal/logx"
	"qpush/internal/mcp"
	"qpush/internal/mq"
	"qpush/internal/push"
	"qpush/internal/qq"
	"qpush/internal/store"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	cmd := os.Args[1]
	args := os.Args[2:]

	var err error
	switch cmd {
	case "auth":
		err = runAuth(args)
	case "inspect":
		err = runInspect(args)
	case "send":
		err = runSend(args)
	case "migrate":
		err = runMigrate()
	case "token":
		err = runToken(args)
	case "targets":
		err = runTargets(args)
	case "deliveries":
		err = runDeliveries(args)
	case "setup":
		err = runSetup(args)
	case "serve":
		err = runServe()
	case "check":
		err = runCheck(args)
	case "help", "-h", "--help":
		usage()
	case "version", "-v", "--version":
		err = runVersion(args)
	default:
		fmt.Fprintf(os.Stderr, "未知子命令: %s\n\n", cmd)
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "错误: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `QPush —— Webhook 到 QQ 的推送桥接

用法:
  qpush auth                               验证凭证并获取机器人信息
  qpush inspect --user <openid>            查询用户信息与主动推送开关
  qpush inspect --group <openid>           查询机器人群内状态与接收模式
  qpush send --to <user|group>:<openid> --text "内容"
  qpush send --to <user|group>:<openid> --markdown "## 标题"
  qpush migrate                            初始化 / 迁移数据库
  qpush token add --openid <openid> [--type user|group] [--name 别名]
  qpush token list                         列出全部 token
  qpush token revoke --openid <openid> [--name 别名]
  qpush targets list                       列出已采集的目标
  qpush deliveries list [--n 20]           查看最近投递
  qpush deliveries show <req_id>           查看单条投递
  qpush setup [--dry-run]                  安装单聊菜单与群聊指令面板
  qpush check [--offline] [--json]         部署自检（配置 / 数据库 / QQ 鉴权）
  qpush version [--json]                   显示版本、commit、构建时间与平台
  qpush serve                              启动 HTTP 服务

MCP（供 Agent 调用）:
  POST /mcp                    全局管理：目标 / 推送地址 / 全局日志 / 发送（需 MCP_TOKEN）
  POST /h/<token>/mcp          单地址：发送消息 + 查询本地址日志（token 即凭证）
  GET  /mcp 等                 返回 405（不提供 SSE 长连接）

说明:
  - openid 不是 QQ 号，需要从 QQ 事件中采集（机器人收到消息后自动入库）
  - 推送 URL 形如 https://<host>/h/<token>，可追加 /native|/telegram|/discord
  - MCP 用法通过 initialize/discover 的 instructions 与 tool schema 注入，Agent 无需额外文档
`)
}

func newRuntime() (*config.Config, *qq.TokenManager, *qq.Client, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, nil, err
	}
	log := logx.New(cfg.LogLevel, cfg.LogFormat)
	tokens := qq.NewTokenManager(cfg.AppID, cfg.AppSecret, log)
	client := qq.NewClient(tokens, log)
	return cfg, tokens, client, nil
}

func openStore(cfg *config.Config) (*store.Store, error) {
	return store.Open(cfg.DBPath)
}

func runAuth(args []string) error {
	fs := newFlagSet("auth")
	rawFlag := fs.Bool("raw", false, "额外输出 /users/@me 的原始响应，便于排查")
	if err := fs.Parse(args); err != nil {
		return err
	}

	_, tokens, client, err := newRuntime()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var raw []byte
	info, err := client.MeRaw(ctx, &raw)
	if err != nil {
		return fmt.Errorf("凭证校验失败（获取机器人信息）: %w", err)
	}

	exp := tokens.ExpiresAt()
	fmt.Printf("凭证有效\n")
	fmt.Printf("  机器人:   %s（id=%s）\n", info.Username, info.ID)
	switch {
	case info.Bot == nil:
		fmt.Printf("  bot 标记: 响应未返回该字段\n")
	case !*info.Bot:
		fmt.Printf("  bot 标记: false（若无法收发消息，请确认使用的是机器人凭证）\n")
	default:
		fmt.Printf("  bot 标记: true\n")
	}
	fmt.Printf("  过期时间: %s（剩余约 %d 秒）\n",
		exp.Format("2006-01-02 15:04:05"),
		int(time.Until(exp).Seconds()))
	if *rawFlag {
		fmt.Printf("  原始响应: %s\n", string(raw))
	}
	return nil
}

func runInspect(args []string) error {
	fs := newFlagSet("inspect")
	user := fs.String("user", "", "查询指定用户的 openid")
	group := fs.String("group", "", "查询指定群的 group_openid")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if (*user == "") == (*group == "") {
		return fmt.Errorf("需要且只能指定 --user 或 --group 之一")
	}

	_, _, client, err := newRuntime()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if *user != "" {
		info, err := client.UserInfo(ctx, *user)
		if err != nil {
			return fmt.Errorf("查询用户信息失败: %w", err)
		}
		fmt.Printf("用户信息\n")
		fmt.Printf("  openid:              %s\n", *user)
		fmt.Printf("  username:            %s\n", info.Username)
		fmt.Printf("  allow_proactive_msg: %s\n", formatBoolPtr(info.AllowProactiveMsg))
		return nil
	}

	state, err := client.GroupBotState(ctx, *group)
	if err != nil {
		return fmt.Errorf("查询机器人群内状态失败: %w", err)
	}
	fmt.Printf("机器人群内状态\n")
	fmt.Printf("  group_openid:        %s\n", *group)
	fmt.Printf("  member_openid:       %s\n", state.MemberOpenID)
	fmt.Printf("  member_role:         %s\n", state.MemberRole)
	fmt.Printf("  allow_proactive_msg: %s\n", formatBoolPtr(state.AllowProactiveMsg))
	fmt.Printf("  recv_msg_setting:    %s\n", state.RecvMsgSetting)
	fmt.Printf("  joined_at:           %s\n", state.JoinedAt)
	return nil
}

func formatBoolPtr(b *bool) string {
	if b == nil {
		return "（响应未返回该字段）"
	}
	return fmt.Sprintf("%v", *b)
}

func runSend(args []string) error {
	fs := newFlagSet("send")
	to := fs.String("to", "", "目标，格式 user:<openid> 或 group:<openid>")
	text := fs.String("text", "", "纯文本内容（msg_type=0）")
	markdown := fs.String("markdown", "", "Markdown 内容（msg_type=2）")
	passive := fs.String("passive", "", "可选：被动回复的 msg_id")
	if err := fs.Parse(args); err != nil {
		return err
	}

	ch, openid, err := parseTarget(*to)
	if err != nil {
		return err
	}

	msg, err := pickMessage(*text, *markdown)
	if err != nil {
		return err
	}

	var p *qq.Passive
	if *passive != "" {
		p = &qq.Passive{MsgID: *passive, MsgSeq: 1}
	}

	_, _, client, err := newRuntime()
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	start := time.Now()
	var res *qq.SendResult
	switch ch {
	case qq.ChannelGroup:
		res, err = client.SendGroup(ctx, openid, msg, p)
	case qq.ChannelUser:
		res, err = client.SendC2C(ctx, openid, msg, p)
	}
	if err != nil {
		return err
	}

	fmt.Printf("发送成功\n")
	fmt.Printf("  msg_id:    %s\n", res.ID)
	fmt.Printf("  timestamp: %s\n", res.Timestamp)
	fmt.Printf("  耗时:      %d ms\n", time.Since(start).Milliseconds())
	return nil
}

func runMigrate() error {
	cfg, _, _, err := newRuntime()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()
	fmt.Printf("数据库已就绪: %s\n", cfg.DBPath)
	return nil
}

func runToken(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: qpush token add|list|revoke ...")
	}
	sub := args[0]
	rest := args[1:]

	cfg, _, _, err := newRuntime()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()

	switch sub {
	case "add":
		fs := newFlagSet("token add")
		openid := fs.String("openid", "", "目标 openid")
		typ := fs.String("type", store.TypeGroup, "目标类型 user|group")
		name := fs.String("name", "", "token 别名，如 alert / ci")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *openid == "" {
			return fmt.Errorf("缺少 --openid")
		}
		if *typ != store.TypeUser && *typ != store.TypeGroup {
			return fmt.Errorf("--type 只能是 user 或 group")
		}

		target, err := st.EnsureTarget(ctx, *typ, *openid, "")
		if err != nil {
			return err
		}
		raw, err := store.NewRawToken()
		if err != nil {
			return err
		}
		if _, err := st.CreateToken(ctx, target.ID, *name, raw); err != nil {
			return err
		}

		base := cfg.PublicBaseURL
		if base == "" {
			base = "http://localhost" + cfg.HTTPAddr
		}
		fmt.Printf("token 已创建\n")
		fmt.Printf("  target: %s:%s\n", target.Type, target.OpenID)
		fmt.Printf("  name:   %s\n", *name)
		fmt.Printf("  url:    %s/h/%s\n", base, raw)
		fmt.Printf("  mcp:    %s/h/%s/mcp\n", base, raw)
		fmt.Printf("  tip:    该 URL 只显示一次，请立即保存\n")

	case "list":
		items, err := st.ListTokens(ctx)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("(没有 token)")
			return nil
		}
		fmt.Printf("%-4s %-8s %-10s %-6s %-8s %s\n", "ID", "HINT", "TARGET", "NAME", "STATUS", "CREATED")
		for _, it := range items {
			status := "active"
			if it.RevokedAt != nil {
				status = "revoked"
			}
			fmt.Printf("%-4d %-8s %-10s %-6s %-8s %s\n",
				it.ID, it.TokenHint, it.Target.Type,
				truncate(it.Name, 6), status, it.CreatedAt.Format("01-02 15:04"))
		}

	case "revoke":
		fs := newFlagSet("token revoke")
		openid := fs.String("openid", "", "目标 openid")
		name := fs.String("name", "", "token 别名；留空撤销该目标全部")
		if err := fs.Parse(rest); err != nil {
			return err
		}
		if *openid == "" {
			return fmt.Errorf("缺少 --openid")
		}
		target, err := st.GetTargetByOpenID(ctx, *openid)
		if err != nil {
			return err
		}
		n, err := st.RevokeTokensByName(ctx, target.ID, *name)
		if err != nil {
			return err
		}
		fmt.Printf("已撤销 %d 个 token\n", n)

	default:
		return fmt.Errorf("未知 token 子命令: %s", sub)
	}
	return nil
}

func runTargets(args []string) error {
	if len(args) == 0 || args[0] != "list" {
		return fmt.Errorf("用法: qpush targets list")
	}

	cfg, _, _, err := newRuntime()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	items, err := st.ListTargets(context.Background())
	if err != nil {
		return err
	}
	if len(items) == 0 {
		fmt.Println("(没有目标；让机器人收到一条消息或入群即可自动采集)")
		return nil
	}

	fmt.Printf("%-4s %-6s %-34s %-8s %-10s %s\n", "ID", "TYPE", "OPENID", "ALLOW", "RECV", "SEEN")
	for _, t := range items {
		fmt.Printf("%-4d %-6s %-34s %-8s %-10s %s\n",
			t.ID, t.Type, t.OpenID, allowLabel(t.AllowProactive),
			orDash(t.RecvMsgSetting), timeLabel(t.LastSeen))
	}
	return nil
}

func runDeliveries(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("用法: qpush deliveries list|show ...")
	}

	cfg, _, _, err := newRuntime()
	if err != nil {
		return err
	}
	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx := context.Background()

	switch args[0] {
	case "list":
		fs := newFlagSet("deliveries list")
		n := fs.Int("n", 20, "条数")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		items, err := st.RecentDeliveries(ctx, 0, *n)
		if err != nil {
			return err
		}
		if len(items) == 0 {
			fmt.Println("(没有投递记录)")
			return nil
		}
		fmt.Printf("%-18s %-18s %-6s %-8s %s\n", "REQ_ID", "STATUS", "TRY", "CODE", "TIME")
		for _, d := range items {
			fmt.Printf("%-18s %-18s %-6d %-8s %s\n",
				d.ReqID, d.Status, d.Attempts, orDash(d.QQCode), d.CreatedAt.Format("01-02 15:04:05"))
		}

	case "show":
		if len(args) < 2 {
			return fmt.Errorf("用法: qpush deliveries show <req_id 或前缀>")
		}
		d, err := st.GetDelivery(ctx, args[1])
		if errors.Is(err, store.ErrNotFound) {
			d, err = st.FindDeliveryByPrefix(ctx, 0, strings.ToLower(args[1]))
			if errors.Is(err, store.ErrAmbiguous) {
				return fmt.Errorf("前缀匹配到多条记录，请输入更长的前缀")
			}
		}
		if err != nil {
			return err
		}
		fmt.Printf("req_id:      %s\n", d.ReqID)
		fmt.Printf("status:      %s\n", d.Status)
		fmt.Printf("attempts:    %d\n", d.Attempts)
		fmt.Printf("fallback:    %v\n", d.Fallback)
		fmt.Printf("qq_code:     %s\n", orDash(d.QQCode))
		fmt.Printf("reason:      %s\n", orDash(d.Error))
		fmt.Printf("format:      %s\n", d.SourceFormat)
		fmt.Printf("bytes:       %d\n", d.PayloadBytes)
		fmt.Printf("created_at:  %s\n", d.CreatedAt.Format(time.RFC3339))
		if !d.FinishedAt.IsZero() {
			fmt.Printf("finished_at: %s\n", d.FinishedAt.Format(time.RFC3339))
		}
		if len(d.Payload) > 0 {
			fmt.Printf("payload:     %s\n", truncate(string(d.Payload), 500))
		}

	default:
		return fmt.Errorf("未知 deliveries 子命令: %s", args[0])
	}
	return nil
}

func runServe() error {
	cfg, tokens, client, err := newRuntime()
	if err != nil {
		return err
	}
	log := logx.New(cfg.LogLevel, cfg.LogFormat)
	log.Info("qpush 启动", "version", buildinfo.Version, "config", cfg.Redacted())

	st, err := openStore(cfg)
	if err != nil {
		return err
	}
	defer st.Close()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 启动自检
	startCtx, cancelStart := context.WithTimeout(ctx, 15*time.Second)
	info, err := client.Me(startCtx)
	cancelStart()
	if err != nil {
		return fmt.Errorf("启动自检失败（凭证无效或网络不可达）: %w", err)
	}
	log.Info("机器人已就绪", "username", info.Username, "bot_id", info.ID)

	// 事件总线：先落盘原始载荷，再分发
	rawDir := filepath.Join(filepath.Dir(cfg.DBPath), "raw-events")
	recorder := event.NewRawRecorder(rawDir, log)
	router := event.NewRouter(log, recorder)
	handler.RegisterTargets(router, st, client, log)

	// 投递流水线
	sender := push.NewSender(client, st, log, cfg.PushPrecheck, cfg.PrecheckTTL)
	cmdHandler := handler.RegisterCommands(router, st, sender, client, log, cfg.PublicBaseURL, cfg.CommandMention)
	handler.RegisterInteractions(router, cmdHandler, log)
	handler.RegisterWelcome(router, cmdHandler, log)
	worker := mq.New(st, sender, log, 256)
	go worker.Run(ctx)

	// 所有入站推送（HTTP / MCP）统一经 ingest 落库并入队
	ing := ingest.New(st, worker, log)

	// 待撤回消息（含 token 的推送地址消息），落库后由 worker 在到期时撤回
	recallWorker := mq.NewRecallWorker(st, client, log)
	go recallWorker.Run(ctx)

	// 投递记录定期清理
	go func() {
		ticker := time.NewTicker(24 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				cutoff := time.Now().Add(-cfg.DeliveryTTL)
				if n, err := st.PurgeDeliveries(ctx, cutoff); err != nil {
					log.Warn("清理投递记录失败", "err", err)
				} else if n > 0 {
					log.Info("清理投递记录", "deleted", n, "before", cutoff.Format(time.RFC3339))
				}
			}
		}
	}()

	// 事件源
	if cfg.IsWebsocket() {
		ws := event.NewWSClient(tokens, client, router, log, cfg.Intents)
		go func() {
			if err := ws.Run(ctx); err != nil {
				log.Error("websocket 守护退出", "err", err)
			}
		}()
		log.Info("事件源已启用", "mode", "websocket", "intents", cfg.Intents, "raw_dir", rawDir)
	} else {
		log.Info("事件源已启用", "mode", "webhook", "note", "webhook handler 尚未实现", "raw_dir", rawDir)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Write([]byte(`{"ok":true}` + "\n"))
	})
	httpapi.New(st, ing).Register(mux)

	// MCP：全局管理（/mcp，需 MCP_TOKEN）+ 每个推送地址独立（/h/{token}/mcp）
	mcpSrv := mcp.New(st, ing, log, mcp.Options{
		AdminToken:     cfg.MCPToken,
		AllowedOrigins: cfg.MCPAllowedOrigins,
		BaseURL:        cfg.PublicBaseURL,
		Version:        buildinfo.Version,
	})
	mcpSrv.Register(mux)
	if mcpSrv.AdminEnabled() {
		log.Info("管理型 MCP 已启用", "path", "/mcp", "token", maskToken(cfg.MCPToken), "origins", cfg.MCPAllowedOrigins)
	} else {
		log.Warn("管理型 MCP 未启用（MCP_TOKEN 未设置）", "path", "/mcp")
	}
	log.Info("单地址 MCP 已启用", "path", "/h/{token}/mcp")

	// Webhook 事件源常驻（与 EVENT_MODE 无关）。
	// 官方 SDK 用 AppSecret 做 Ed25519 验签，不再支持独立的 Bot Secret。
	if wh, err := event.NewWebhookHandler(router, cfg.AppSecret, log); err != nil {
		log.Warn("webhook handler 未启用", "err", err)
	} else {
		mux.Handle("/qq/events", wh)
		log.Info("webhook 事件源已常驻", "path", "/qq/events", "secret_source", "APP_SECRET")
	}

	srv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		log.Info("HTTP 服务监听中", "addr", cfg.HTTPAddr)
		if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	// 首次启动/版本变化时自动安装菜单与面板；不阻塞监听，失败下次重试。
	if cfg.AutoSetup {
		go func() {
			if err := autoSetupIfNeeded(ctx, st, client, log, setupVersion); err != nil {
				log.Warn("自动初始化失败，将在下次启动重试", "err", err)
			}
		}()
	} else {
		log.Info("自动初始化已关闭", "env", "AUTO_SETUP=false")
	}

	select {
	case err := <-errCh:
		return err
	case <-ctx.Done():
		log.Info("收到退出信号，正在关闭")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func parseTarget(s string) (qq.ChannelType, string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", "", fmt.Errorf("缺少 --to 参数")
	}
	kind, openid, ok := strings.Cut(s, ":")
	if !ok || openid == "" {
		return "", "", fmt.Errorf("--to 格式应为 user:<openid> 或 group:<openid>")
	}
	switch qq.ChannelType(kind) {
	case qq.ChannelGroup:
		return qq.ChannelGroup, openid, nil
	case qq.ChannelUser:
		return qq.ChannelUser, openid, nil
	default:
		return "", "", fmt.Errorf("未知目标类型 %q，只支持 user 或 group", kind)
	}
}

func pickMessage(text, markdown string) (qq.OutgoingMessage, error) {
	text = strings.TrimSpace(text)
	markdown = strings.TrimSpace(markdown)

	switch {
	case text != "" && markdown != "":
		return qq.OutgoingMessage{}, fmt.Errorf("--text 与 --markdown 不能同时使用")
	case markdown != "":
		return qq.OutgoingMessage{MsgType: qq.MsgTypeMarkdown, Markdown: markdown}, nil
	case text != "":
		return qq.OutgoingMessage{MsgType: qq.MsgTypeText, Content: text}, nil
	default:
		return qq.OutgoingMessage{}, fmt.Errorf("需要提供 --text 或 --markdown")
	}
}

func allowLabel(v int) string {
	switch v {
	case store.AllowOn:
		return "on"
	case store.AllowOff:
		return "off"
	default:
		return "unknown"
	}
}

func orDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func timeLabel(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("01-02 15:04")
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// maskToken 只用于日志展示，避免泄漏 MCP_TOKEN。
func maskToken(s string) string {
	if s == "" {
		return ""
	}
	if len(s) <= 4 {
		return "****"
	}
	return s[:2] + "****" + s[len(s)-2:]
}
