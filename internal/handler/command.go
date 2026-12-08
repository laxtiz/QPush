package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"qpush/internal/event"
	"qpush/internal/push"
	"qpush/internal/qq"
	"qpush/internal/store"
)

var reMention = regexp.MustCompile(`<@!?[^>]+>`)

// 群内允许执行管理命令的角色
var groupAdminRoles = map[string]bool{"owner": true, "admin": true}

type messageEvent struct {
	ID          string `json:"id"`
	Content     string `json:"content"`
	GroupOpenID string `json:"group_openid"`
	Author      struct {
		UserOpenID   string `json:"user_openid"`
		MemberOpenID string `json:"member_openid"`
		MemberRole   string `json:"member_role"`
		Username     string `json:"username"`
		Bot          bool   `json:"bot"`
	} `json:"author"`
	Mentions []struct {
		IsYou  bool   `json:"is_you"`
		Scope  string `json:"scope"`
		OpenID string `json:"member_openid"`
	} `json:"mentions"`
}

// CommandHandler 处理 QQ 内的命令消息（被动回复，不占主动额度）。
type CommandHandler struct {
	store     *store.Store
	sender    *push.Sender
	client    *qq.Client
	log       *slog.Logger
	baseURL   string
	mention   bool
	linkStyle string

	alertMu   sync.Mutex
	lastAlert map[int64]time.Time
}

// RegisterCommands 注册命令处理器。
func RegisterCommands(r *event.Router, st *store.Store, sender *push.Sender, client *qq.Client, log *slog.Logger, baseURL string, mention bool) *CommandHandler {
	h := &CommandHandler{
		store:     st,
		sender:    sender,
		client:    client,
		log:       log,
		baseURL:   strings.TrimRight(baseURL, "/"),
		mention:   mention,
		lastAlert: make(map[int64]time.Time),
	}
	for _, name := range []string{"C2C_MESSAGE_CREATE", "GROUP_AT_MESSAGE_CREATE", "GROUP_MESSAGE_CREATE"} {
		r.On(name, h.handle)
	}
	return h
}

func (h *CommandHandler) handle(ctx context.Context, ev event.Event) {
	var d messageEvent
	if err := json.Unmarshal(ev.D, &d); err != nil {
		h.log.Debug("命令解析失败", "type", ev.T, "err", err)
		return
	}
	if d.Author.Bot {
		return // 忽略机器人自己（含其他机器人）
	}

	isGroup := ev.T == "GROUP_AT_MESSAGE_CREATE" || ev.T == "GROUP_MESSAGE_CREATE"
	if isGroup && d.GroupOpenID == "" {
		return
	}
	if !isGroup && d.Author.UserOpenID == "" {
		return
	}

	// 全量模式下只处理「@了机器人」的消息
	if ev.T == "GROUP_MESSAGE_CREATE" && !atMe(d) {
		return
	}

	content := cleanContent(d.Content)
	if !strings.HasPrefix(content, "/") {
		return
	}
	cmd, args := splitCommand(content)
	if cmd == "" {
		return
	}

	// 仅敏感命令需要群管理员权限；查询类命令对所有人开放
	if isGroup && needsAdmin(cmd, args) && !groupAdminRoles[d.Author.MemberRole] {
		h.reply(ctx, ev.T, d, "⚠️ 只有群主或管理员可以执行该命令", nil)
		return
	}

	targetType, openid := store.TypeUser, d.Author.UserOpenID
	hintName := d.Author.Username
	if isGroup {
		// 群事件的 author.username 是发言人昵称，不是群名，不能写进群目标。
		targetType, openid, hintName = store.TypeGroup, d.GroupOpenID, ""
	}
	target, err := h.store.EnsureTarget(ctx, targetType, openid, hintName)
	if err != nil {
		h.log.Error("命令处理：写入目标失败", "err", err)
		return
	}

	res := h.exec(ctx, target, cmd, args)
	if res.text != "" {
		msgID := h.reply(ctx, ev.T, d, res.text, h.buildKeyboard(ctx, target, cmd, args))
		if res.recallAfter > 0 {
			h.scheduleRecall(ctx, target, msgID, res.recallAfter)
		}
	}
	h.log.Info("命令已处理", "cmd", cmd, "event", ev.T, "source", ev.Source)
}

// commandReply 是命令执行结果；recallAfter > 0 表示消息发送成功后应安排撤回。
type commandReply struct {
	text        string
	recallAfter time.Duration
}

// addrRecallAfter 是含完整推送地址的消息在被撤回前的保留时长。
// 平台硬上限为 2 分钟，留 1 分钟重试余量。
const addrRecallAfter = time.Minute

func textReply(s string) commandReply { return commandReply{text: s} }

func (h *CommandHandler) exec(ctx context.Context, t *store.Target, cmd string, args []string) commandReply {
	switch cmd {
	case "/help":
		return textReply(helpText)

	case "/addr":
		return h.execAddr(ctx, t, args)

	case "/msg":
		return textReply(h.execMsg(ctx, t, args))

	case "/guide":
		return textReply(guideText)

	case "/test":
		return textReply(h.cmdTest(ctx, t))

	case "/doctor":
		return textReply(h.cmdDoctor(ctx, t))

	case "/stats":
		return textReply(h.cmdStats(ctx, t))

	default:
		return textReply("未知命令，发送 /help 查看可用命令")
	}
}

// execAddr 分发地址管理子命令：/addr [list] | /addr create [别名] | /addr revoke <别名>
func (h *CommandHandler) execAddr(ctx context.Context, t *store.Target, args []string) commandReply {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return textReply(h.cmdAddrList(ctx, t, pageArg(args)))
	case "create":
		return h.cmdAddrCreate(ctx, t, args)
	case "revoke":
		return textReply(h.cmdAddrRevoke(ctx, t, args))
	default:
		return textReply("用法：/addr [list [页码]] | /addr create [别名] | /addr revoke <别名>")
	}
}

// execMsg 分发消息管理子命令：/msg [list] | /msg show <req_id>
func (h *CommandHandler) execMsg(ctx context.Context, t *store.Target, args []string) string {
	sub := "list"
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "list":
		return h.cmdMsgList(ctx, t, pageArg(args))
	case "show":
		return h.cmdMsgShow(ctx, t, args)
	default:
		return "用法：/msg [list [页码]] | /msg show <req_id>"
	}
}

func (h *CommandHandler) cmdAddrCreate(ctx context.Context, t *store.Target, args []string) commandReply {
	rest, confirmed := splitYes(args)

	name := ""
	if len(rest) == 0 {
		// 按钮入口：自动命名，避免用户输入
		name = h.autoTokenName(ctx, t)
	} else {
		name = sanitizeName(rest[0])
	}
	if name == "" {
		return textReply("别名只能包含字母、数字、下划线或短横线，长度 1-16")
	}

	if !confirmed {
		return textReply(fmt.Sprintf("⚠️ **确认创建推送地址？**\n\n- 别名：%s\n- 创建后可随时在「推送地址列表」中撤销\n\n点下方按钮确认。", name))
	}

	if _, err := h.store.FindTokenByName(ctx, t.ID, name); err == nil {
		return textReply(fmt.Sprintf("⚠️ 已存在名为 %s 的推送地址，如需重建请先 /addr revoke %s", name, name))
	}

	raw, err := store.NewRawToken()
	if err != nil {
		return textReply("生成推送地址失败，请稍后再试")
	}
	if _, err := h.store.CreateToken(ctx, t.ID, name, raw); err != nil {
		h.log.Error("创建推送地址失败", "err", err)
		return textReply("创建推送地址失败，请稍后再试")
	}

	base := h.baseURL
	if base == "" {
		base = "http://<未配置 PUBLIC_BASE_URL>"
	}

	var b strings.Builder
	fmt.Fprintf(&b, "✅ **已创建推送地址**\n\n")
	fmt.Fprintf(&b, "别名：%s\n\n", name)
	b.WriteString("**Webhook 推送地址**\n")
	fmt.Fprintf(&b, "```\n%s/h/%s\n```\n\n", base, raw)
	b.WriteString("**Agent MCP 地址**\n")
	fmt.Fprintf(&b, "```\n%s/h/%s/mcp\n```\n\n", base, raw)
	b.WriteString("⏳ 该消息将在 1 分钟后撤回，请及时复制\n\n")
	if warn := h.permissionWarning(ctx, t); warn != "" {
		b.WriteString(warn)
	} else {
		b.WriteString("推送通道正常")
	}
	return commandReply{text: b.String(), recallAfter: addrRecallAfter}
}

// scheduleRecall 在消息发送成功后登记撤回任务。
func (h *CommandHandler) scheduleRecall(ctx context.Context, t *store.Target, messageID string, after time.Duration) {
	if messageID == "" {
		h.log.Warn("撤回任务未登记：消息 ID 为空", "target_type", t.Type)
		return
	}
	if err := h.store.AddPendingRecall(ctx, t.Type, t.OpenID, messageID, time.Now().Add(after)); err != nil {
		h.log.Error("撤回任务登记失败", "message_id", messageID, "err", err)
	}
}

func (h *CommandHandler) cmdAddrList(ctx context.Context, t *store.Target, page int) string {
	items, err := h.store.ListTokensByTargetPage(ctx, t.ID, pageSize+1, (page-1)*pageSize)
	if err != nil {
		return "查询失败，请稍后再试"
	}
	if len(items) == 0 {
		if page > 1 {
			return fmt.Sprintf("第 %d 页没有推送地址，发送 /addr list 返回第一页", page)
		}
		return "当前通道还没有推送地址，发送 /addr create <别名> 创建"
	}
	hasNext := len(items) > pageSize
	if hasNext {
		items = items[:pageSize]
	}

	var b strings.Builder
	if page > 1 || hasNext {
		fmt.Fprintf(&b, "## 当前通道的推送地址（第 %d 页）\n\n", page)
	} else {
		b.WriteString("## 当前通道的推送地址\n\n")
	}
	b.WriteString("| 别名 | 前缀 | 创建 |\n| --- | --- | --- |\n")
	for _, it := range items {
		fmt.Fprintf(&b, "| %s | %s… | %s |\n",
			orDefault(it.Name, "未命名"), it.TokenHint, it.CreatedAt.Format("01-02 15:04"))
	}
	b.WriteString("\n点下方按钮可撤销对应推送地址")
	return b.String()
}

func (h *CommandHandler) cmdAddrRevoke(ctx context.Context, t *store.Target, args []string) string {
	rest, confirmed := splitYes(args)
	if len(rest) == 0 {
		return "用法：/addr revoke <别名>"
	}
	name := rest[0]

	if !confirmed {
		return fmt.Sprintf("⚠️ **确认撤销推送地址？**\n\n- 别名：%s\n- 撤销后使用该地址的外部推送会立即失效\n\n点下方按钮确认。", name)
	}

	n, err := h.store.RevokeTokensByName(ctx, t.ID, name)
	if err != nil {
		return "撤销失败，请稍后再试"
	}
	if n == 0 {
		return fmt.Sprintf("没有找到名为 %s 的有效推送地址", name)
	}
	return fmt.Sprintf("✅ 已撤销 %d 个推送地址（%s）", n, name)
}

func (h *CommandHandler) cmdTest(ctx context.Context, t *store.Target) string {
	msg := push.Message{Kind: push.KindText, Content: "✅ QPush 测试消息：通道可用"}
	if h.client != nil {
		if me, err := h.client.Me(ctx); err != nil {
			h.log.Warn("测试消息：获取机器人信息失败，改用纯文本", "err", err)
		} else if card, ok := testCard(me); ok {
			msg = push.Message{Kind: push.KindCard, Card: card}
		}
	}

	res := h.sender.Send(ctx, push.Request{
		ReqID:   "cmd-test",
		Target:  t,
		Message: msg,
	})
	switch res.Status {
	case store.StatusOK:
		if res.Fallback {
			return "✅ 测试消息已发送（卡片失败，已降级为纯文本）"
		}
		return "✅ 测试消息已发送"
	case store.StatusSkippedDisabled:
		return "⚠️ 未发送：目标未开启主动推送"
	default:
		return fmt.Sprintf("❌ 发送失败%s", codeSuffix(res.QQCode))
	}
}

// testCard 用机器人自身的头像与分享地址组装测试卡片。
// 头像 CDN 可能返回 http 链接（实机即如此），这里升级为 https 后再使用；
// 任一链接缺失或不是 https 时返回 false，由调用方回退为纯文本。
func testCard(me *qq.BotInfo) (*push.Card, bool) {
	if me == nil {
		return nil, false
	}
	pic := httpsURL(me.Avatar)
	if !strings.HasPrefix(pic, "https://") || !strings.HasPrefix(me.ShareURL, "https://") {
		return nil, false
	}
	return &push.Card{
		Type:        "tuwen",
		Title:       "QPush 测试消息",
		Description: "✅ 主动推送通道可用。点击卡片可以添加机器人。",
		URL:         me.ShareURL,
		PicURL:      pic,
	}, true
}

// httpsURL 把 http 链接升级为 https。
func httpsURL(u string) string {
	if strings.HasPrefix(u, "http://") {
		return "https://" + strings.TrimPrefix(u, "http://")
	}
	return u
}

func (h *CommandHandler) cmdDoctor(ctx context.Context, t *store.Target) string {
	rows := [][2]string{}
	var fallback string

	switch t.Type {
	case store.TypeUser:
		info, err := h.client.UserInfo(ctx, t.OpenID)
		if err != nil {
			fallback = fmt.Sprintf("查询接口失败%s\n\n%s", codeSuffix(qq.ErrorCode(err)), h.probeFallback(ctx, t))
			break
		}
		rows = append(rows, [2]string{"用户", orDefault(info.Username, "-")})
		rows = append(rows, [2]string{"主动推送", allowText(info.AllowProactiveMsg)})
		if info.Username != "" && info.Username != t.DisplayName {
			t.DisplayName = info.Username
			_ = h.store.UpdateDisplayName(ctx, t.ID, info.Username)
		}
		if info.AllowProactiveMsg != nil {
			allow := allowFromBool(*info.AllowProactiveMsg)
			t.AllowProactive = allow
			t.AllowCheckedAt = time.Now()
			_ = h.store.UpdateAllow(ctx, t.ID, allow, "api")
		}

	case store.TypeGroup:
		if info, err := h.client.GroupInfo(ctx, t.OpenID); err != nil {
			rows = append(rows, [2]string{"群名称", "查询失败" + codeSuffix(qq.ErrorCode(err))})
		} else {
			rows = append(rows, [2]string{"群名称", orDefault(info.GroupName, "-")})
			if info.GroupName != "" && info.GroupName != t.DisplayName {
				t.DisplayName = info.GroupName
				_ = h.store.UpdateDisplayName(ctx, t.ID, info.GroupName)
			}
		}

		st, err := h.client.GroupBotState(ctx, t.OpenID)
		if err != nil {
			fallback = fmt.Sprintf("查询接口失败%s\n\n%s", codeSuffix(qq.ErrorCode(err)), h.probeFallback(ctx, t))
			break
		}
		rows = append(rows, [2]string{"机器人角色", orDefault(st.MemberRole, "-")})
		rows = append(rows, [2]string{"主动推送", allowText(st.AllowProactiveMsg)})
		rows = append(rows, [2]string{"消息范围", recvSettingText(st.RecvMsgSetting)})
		if st.AllowProactiveMsg != nil {
			allow := allowFromBool(*st.AllowProactiveMsg)
			t.AllowProactive = allow
			t.AllowCheckedAt = time.Now()
			_ = h.store.UpdateAllow(ctx, t.ID, allow, "api")
			if st.RecvMsgSetting != t.RecvMsgSetting {
				t.RecvMsgSetting = st.RecvMsgSetting
				_ = h.store.UpdateRecvSetting(ctx, t.ID, st.RecvMsgSetting)
			}
		}
	}

	if fallback != "" {
		return "## 🩺 通道自检\n\n" + fallback
	}

	var b strings.Builder
	b.WriteString("## 🩺 通道自检\n\n")
	b.WriteString("| 项目 | 状态 |\n| --- | --- |\n")
	for _, r := range rows {
		fmt.Fprintf(&b, "| %s | %s |\n", r[0], r[1])
	}

	if t.AllowProactive == store.AllowOn {
		b.WriteString("\n可以接收外部推送")
	} else {
		b.WriteString("\n**外部推送不会送达。**\n")
		if t.Type == store.TypeGroup {
			b.WriteString("- 请在「群设置 → 机器人 → 机器人主动在群聊内发言」中开启")
		} else {
			b.WriteString("- 请在机器人资料页开启「允许主动发送」")
		}
	}
	return b.String()
}

// probeFallback 在状态接口不可用时，用真实探针判定。
func (h *CommandHandler) probeFallback(ctx context.Context, t *store.Target) string {
	res := h.sender.Send(ctx, push.Request{
		ReqID:   "cmd-doctor-probe",
		Target:  t,
		Message: push.Message{Kind: push.KindText, Content: "🩺 QPush 自检探针，可忽略"},
	})
	switch res.Status {
	case store.StatusOK:
		return "探针发送成功：通道可用"
	case store.StatusSkippedDisabled:
		return "探针被跳过：目标未开启主动推送"
	default:
		return fmt.Sprintf("探针失败%s：无法确认通道状态", codeSuffix(res.QQCode))
	}
}

func (h *CommandHandler) cmdStats(ctx context.Context, t *store.Target) string {
	since := time.Now().Truncate(24 * time.Hour)
	total, ok, failed, skipped, err := h.store.DeliveryStats(ctx, t.ID, since)
	if err != nil {
		return "统计失败，请稍后再试"
	}
	tokens, _ := h.store.ListTokensByTarget(ctx, t.ID)

	var b strings.Builder
	b.WriteString("## 📊 今日统计\n\n| 指标 | 数值 |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| 投递总数 | %d |\n", total)
	fmt.Fprintf(&b, "| 成功 | %d |\n", ok)
	fmt.Fprintf(&b, "| 失败 | %d |\n", failed)
	fmt.Fprintf(&b, "| 跳过 | %d |\n", skipped)
	fmt.Fprintf(&b, "| 主动推送 | %s |\n", allowTextState(t.AllowProactive))
	if t.Type == store.TypeGroup && t.RecvMsgSetting != "" {
		fmt.Fprintf(&b, "| 消息范围 | %s |\n", recvSettingText(t.RecvMsgSetting))
	}
	fmt.Fprintf(&b, "| 有效推送地址 | %d |\n", len(tokens))
	if t.LastErrorCode != "" {
		fmt.Fprintf(&b, "| 最近错误 | %s |\n", t.LastErrorCode)
	}
	b.WriteString("\n提示：/doctor 可立即复查通道")
	return b.String()
}

func (h *CommandHandler) cmdMsgList(ctx context.Context, t *store.Target, page int) string {
	items, err := h.store.RecentDeliveriesByTargetPage(ctx, t.ID, pageSize+1, (page-1)*pageSize)
	if err != nil {
		return "查询失败，请稍后再试"
	}
	if len(items) == 0 {
		if page > 1 {
			return fmt.Sprintf("第 %d 页没有记录，发送 /msg list 返回第一页", page)
		}
		return "还没有投递记录"
	}
	hasNext := len(items) > pageSize
	if hasNext {
		items = items[:pageSize]
	}

	var b strings.Builder
	if page > 1 || hasNext {
		fmt.Fprintf(&b, "## 最近投递（第 %d 页）\n\n", page)
	} else {
		b.WriteString("## 最近投递\n\n")
	}
	b.WriteString("点下方按钮查看详情，按钮后缀表示状态：\n")
	b.WriteString("✓ 成功 · ✗ 失败 · ⏭ 未开启推送\n\n")
	b.WriteString("最近一次：")
	latest := items[0]
	fmt.Fprintf(&b, "%s %s%s", latest.ReqID, latest.Status, codeSuffix(latest.QQCode))
	return b.String()
}

func (h *CommandHandler) cmdMsgShow(ctx context.Context, t *store.Target, args []string) string {
	if len(args) == 0 {
		return "用法：/msg show <req_id 或前缀>"
	}
	d, err := h.resolveDelivery(ctx, t.ID, args[0])
	switch {
	case errors.Is(err, store.ErrAmbiguous):
		return "该前缀匹配到多条记录，请输入更长的前缀"
	case errors.Is(err, store.ErrNotFound):
		return "没有找到该记录"
	case err != nil:
		return "查询失败，请稍后再试"
	}
	var b strings.Builder
	b.WriteString("## 投递详情\n\n| 项目 | 值 |\n| --- | --- |\n")
	fmt.Fprintf(&b, "| req_id | %s |\n", d.ReqID)
	fmt.Fprintf(&b, "| 状态 | %s |\n", d.Status)
	fmt.Fprintf(&b, "| 尝试 | %d 次 |\n", d.Attempts)
	if d.QQCode != "" {
		fmt.Fprintf(&b, "| 错误码 | %s |\n", d.QQCode)
	}
	if d.Error != "" {
		fmt.Fprintf(&b, "| 原因 | %s |\n", truncateRunes(d.Error, 60))
	}
	fmt.Fprintf(&b, "| 时间 | %s |\n", d.CreatedAt.Format("01-02 15:04:05"))
	return b.String()
}

// permissionWarning 返回权限提醒；通道正常时返回空串。
func (h *CommandHandler) permissionWarning(ctx context.Context, t *store.Target) string {
	if h.client == nil {
		return ""
	}
	allow := t.AllowProactive
	switch t.Type {
	case store.TypeUser:
		if info, err := h.client.UserInfo(ctx, t.OpenID); err == nil && info.AllowProactiveMsg != nil {
			allow = allowFromBool(*info.AllowProactiveMsg)
		}
	case store.TypeGroup:
		if st, err := h.client.GroupBotState(ctx, t.OpenID); err == nil {
			if st.AllowProactiveMsg != nil {
				allow = allowFromBool(*st.AllowProactiveMsg)
			}
			if st.RecvMsgSetting != "" && st.RecvMsgSetting != t.RecvMsgSetting {
				t.RecvMsgSetting = st.RecvMsgSetting
				_ = h.store.UpdateRecvSetting(ctx, t.ID, st.RecvMsgSetting)
			}
		}
	}

	if allow != store.AllowOff {
		return ""
	}

	var b strings.Builder
	b.WriteString("⚠️ **当前通道未开启主动推送**，外部消息不会送达。\n")
	if t.Type == store.TypeGroup {
		b.WriteString("- 请在「群设置 → 机器人 → 机器人主动在群聊内发言」中开启\n")
		if t.RecvMsgSetting != "" {
			fmt.Fprintf(&b, "- 当前消息范围：%s\n", recvSettingText(t.RecvMsgSetting))
		}
	} else {
		b.WriteString("- 请在机器人资料页开启「允许主动发送」\n")
	}
	return strings.TrimRight(b.String(), "\n")
}

func (h *CommandHandler) reply(ctx context.Context, eventType string, d messageEvent, text string, kb *qq.Keyboard) string {
	targetType, openid := store.TypeUser, d.Author.UserOpenID
	if eventType == "GROUP_AT_MESSAGE_CREATE" || eventType == "GROUP_MESSAGE_CREATE" {
		targetType, openid = store.TypeGroup, d.GroupOpenID
	}
	target, err := h.store.EnsureTarget(ctx, targetType, openid, "")
	if err != nil {
		h.log.Error("回复：写入目标失败", "err", err)
		return ""
	}

	// 群聊可选 @ 发送者：仅 Markdown 支持 <qqbot-at-user id="member_openid" />
	if targetType == store.TypeGroup {
		text = withMention(text, d.Author.MemberOpenID, h.mention)
	}

	// 统一使用 Markdown：平台对「@机器人」场景的纯文本被动回复会自动加 @前缀，
	// Markdown 不会，因此统一格式可避免不同群之间表现不一致。
	res := h.sender.Send(ctx, push.Request{
		ReqID:   "cmd-reply",
		Target:  target,
		Message: push.Message{Kind: push.KindMarkdown, Markdown: text, Content: text, Keyboard: kb},
		Passive: &qq.Passive{MsgID: d.ID, MsgSeq: 1},
	})
	if res.Status != store.StatusOK {
		h.log.Warn("命令回复失败", "status", res.Status, "qq_code", res.QQCode)
		return ""
	}
	return res.MessageID
}

// resolveDelivery 先按完整 req_id 精确匹配，再按前缀查找。
func (h *CommandHandler) resolveDelivery(ctx context.Context, targetID int64, key string) (*store.Delivery, error) {
	key = strings.ToLower(strings.TrimSpace(key))
	if key == "" {
		return nil, store.ErrNotFound
	}

	if d, err := h.store.GetDelivery(ctx, key); err == nil {
		if d.TargetID != targetID {
			return nil, store.ErrNotFound
		}
		return d, nil
	} else if !errors.Is(err, store.ErrNotFound) {
		return nil, err
	}

	// 前缀至少 4 位，避免模糊匹配命中过多
	if len(key) < 4 || !isHex(key) {
		return nil, store.ErrNotFound
	}
	return h.store.FindDeliveryByPrefix(ctx, targetID, key)
}

// clickCommand 生成可点击指令标签：
//   - 群聊：cmd-input（点击后插入输入框，需自行发送）
//   - 私聊：cmd-enter（点击后直接发送）
//
// clickCommand 生成可点击指令标签：
//   - 群聊：cmd-input —— 点击后插入输入框、需用户手动发送，平台据此提供 show
//     让标签可以只显示短 ID（发送前用户能看到完整命令）
//   - 私聊：cmd-enter —— 点击即发送，平台刻意只提供 text，让用户先看清要执行什么
//
// 这是 QQ 的产品设计，不是实现缺陷，因此不做统一。
func clickCommand(text, show string, group bool) string {
	if group {
		return fmt.Sprintf(`<qqbot-cmd-input text="%s" show="%s" />`, text, show)
	}
	return fmt.Sprintf(`<qqbot-cmd-enter text="%s" />`, text)
}

// statusMark 用单字符表示投递状态，便于塞进按钮标签。
func statusMark(status string) string {
	switch status {
	case store.StatusOK:
		return " ✓"
	case store.StatusFailed:
		return " ✗"
	case store.StatusSkippedDisabled:
		return " ⏭"
	default:
		return ""
	}
}

// truncateLabel 截断按钮文案（最多 n 个字符）。
func truncateLabel(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

// autoTokenName 为按钮入口自动生成不冲突的别名。
func (h *CommandHandler) autoTokenName(ctx context.Context, t *store.Target) string {
	for i := 1; i <= 99; i++ {
		name := "auto"
		if i > 1 {
			name = fmt.Sprintf("auto%d", i)
		}
		if _, err := h.store.FindTokenByName(ctx, t.ID, name); errors.Is(err, store.ErrNotFound) {
			return name
		}
	}
	return "auto"
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func isHex(s string) bool {
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f':
		default:
			return false
		}
	}
	return s != ""
}

// replyEvent 以互动事件作为被动回复窗口发送消息，返回消息 ID。
func (h *CommandHandler) replyEvent(ctx context.Context, t *store.Target, text, interactionID string, kb *qq.Keyboard) string {
	res := h.sender.Send(ctx, push.Request{
		ReqID:   "cmd-interaction",
		Target:  t,
		Message: push.Message{Kind: push.KindMarkdown, Markdown: text, Content: text, Keyboard: kb},
		Passive: &qq.Passive{EventID: interactionID, MsgSeq: 1},
	})
	if res.Status != store.StatusOK {
		h.log.Warn("互动回复失败", "status", res.Status, "qq_code", res.QQCode)
		return ""
	}
	return res.MessageID
}

// buildKeyboard 为命令生成内联按钮。
// 群聊限制为管理员可点，避免普通成员触发管理操作。
func (h *CommandHandler) buildKeyboard(ctx context.Context, t *store.Target, cmd string, args []string) *qq.Keyboard {
	// 群聊中仅敏感操作（创建/撤销推送地址）限制管理员；查询类按钮对所有成员开放
	perm := func(sensitive bool) *qq.Permission {
		if t.Type == store.TypeGroup && sensitive {
			return &qq.Permission{Type: 1}
		}
		return &qq.Permission{Type: 2}
	}

	// 样式：0 灰线框（导航）/ 1 蓝线框（普通）/ 3 白底红字（破坏性）/ 4 蓝底白字（主操作）
	mk := func(style int, sensitive bool, id, label, data string) qq.Button {
		return qq.Button{
			ID:         id,
			RenderData: qq.RenderData{Label: label, VisitedLabel: label, Style: style},
			Action:     qq.ButtonAction{Type: 1, Data: data, Permission: perm(sensitive)},
		}
	}
	btn := func(sensitive bool, id, label, data string) qq.Button { return mk(1, sensitive, id, label, data) }
	nav := func(id, label, data string) qq.Button { return mk(0, false, id, label, data) }
	primary := func(sensitive bool, id, label, data string) qq.Button { return mk(4, sensitive, id, label, data) }
	danger := func(sensitive bool, id, label, data string) qq.Button { return mk(3, sensitive, id, label, data) }

	// createBtn 预生成别名并放进原生二次确认弹窗；执行时若别名已被占用会返回提示。
	createBtn := func(id, label string) qq.Button {
		name := h.autoTokenName(ctx, t)
		b := primary(true, id, label, "/addr create "+name+" --yes")
		b.Action.Modal = &qq.Modal{
			Content:     "创建推送地址 " + name + "？消息 1 分钟后撤回",
			ConfirmText: "创建",
			CancelText:  "取消",
		}
		return b
	}

	row := func(bs ...qq.Button) qq.KeyboardRow {
		return qq.KeyboardRow{Buttons: bs}
	}

	var rows []qq.KeyboardRow

	switch cmd {
	case "/help":
		rows = append(rows,
			row(createBtn("b_create", "创建推送地址"), btn(true, "b_list", "推送地址列表", "/addr list")),
			row(btn(false, "b_msg", "最近投递", "/msg list"), btn(false, "b_stats", "今日统计", "/stats")),
			row(btn(false, "b_doctor", "通道自检", "/doctor"), btn(false, "b_guide", "使用说明", "/guide")),
		)

	case "/addr":
		sub, subArgs := "list", args
		if len(args) > 0 {
			sub, subArgs = args[0], args[1:]
		}
		switch sub {
		case "create":
			rest, confirmed := splitYes(subArgs)
			if !confirmed {
				data := "/addr create --yes"
				if len(rest) > 0 {
					data = "/addr create " + rest[0] + " --yes"
				}
				rows = append(rows, row(
					primary(true, "b_confirm", "确认创建", data),
					nav("b_cancel", "取消", "/help"),
				))
				break
			}
			rows = append(rows,
				row(btn(true, "b_list", "推送地址列表", "/addr list"), btn(false, "b_msg", "最近投递", "/msg list")),
				row(nav("b_help", "菜单", "/help")),
			)

		case "revoke":
			rest, confirmed := splitYes(subArgs)
			if !confirmed {
				if len(rest) > 0 {
					rows = append(rows, row(
						danger(true, "b_confirm", "确认撤销", "/addr revoke "+rest[0]+" --yes"),
						nav("b_cancel", "取消", "/addr list"),
					))
				}
				break
			}
			rows = append(rows,
				row(btn(false, "b_list", "返回列表", "/addr list"), nav("b_help", "菜单", "/help")),
			)

		default: // list
			page := pageArg(subArgs)
			items, err := h.store.ListTokensByTargetPage(ctx, t.ID, pageSize+1, (page-1)*pageSize)
			hasNext := err == nil && len(items) > pageSize
			if hasNext {
				items = items[:pageSize]
			}
			var buttons []qq.Button
			for i, tk := range items {
				label := truncateLabel(orDefault(tk.Name, "未命名"), 8)
				b := danger(true, fmt.Sprintf("u%d", i), label+" ✕", "/addr revoke "+tk.Name+" --yes")
				b.GroupID = "addr-revoke"
				b.Action.Modal = &qq.Modal{Content: "撤销后该地址立即失效，确认？", ConfirmText: "撤销", CancelText: "取消"}
				buttons = append(buttons, b)
				if len(buttons) == 2 || i == len(items)-1 {
					rows = append(rows, qq.KeyboardRow{Buttons: buttons})
					buttons = nil
				}
			}
			navRow := []qq.Button{createBtn("b_create", "新建地址")}
			if page > 1 {
				navRow = append(navRow, nav("b_prev", "上一页", fmt.Sprintf("/addr list %d", page-1)))
			}
			if hasNext {
				navRow = append(navRow, nav("b_next", "下一页", fmt.Sprintf("/addr list %d", page+1)))
			}
			navRow = append(navRow, nav("b_help", "菜单", "/help"))
			rows = append(rows, qq.KeyboardRow{Buttons: navRow})
		}

	case "/msg":
		sub, subArgs := "list", args
		if len(args) > 0 {
			sub, subArgs = args[0], args[1:]
		}

		if sub == "show" {
			rows = append(rows,
				row(nav("b_list", "返回列表", "/msg list"), nav("b_help", "菜单", "/help")),
			)
			break
		}

		page := pageArg(subArgs)
		items, err := h.store.RecentDeliveriesByTargetPage(ctx, t.ID, pageSize+1, (page-1)*pageSize)
		hasNext := err == nil && len(items) > pageSize
		if hasNext {
			items = items[:pageSize]
		}
		var buttons []qq.Button
		for i, d := range items {
			short := shortID(d.ReqID)
			buttons = append(buttons, btn(false, fmt.Sprintf("m%d", i), short+statusMark(d.Status), "/msg show "+short))
			if len(buttons) == 2 || i == len(items)-1 {
				rows = append(rows, qq.KeyboardRow{Buttons: buttons})
				buttons = nil
			}
		}
		navRow := []qq.Button{}
		if page > 1 {
			navRow = append(navRow, nav("b_prev", "上一页", fmt.Sprintf("/msg list %d", page-1)))
		}
		if hasNext {
			navRow = append(navRow, nav("b_next", "下一页", fmt.Sprintf("/msg list %d", page+1)))
		}
		navRow = append(navRow, nav("b_help", "菜单", "/help"))
		rows = append(rows, qq.KeyboardRow{Buttons: navRow})

	case "/doctor":
		rows = append(rows, row(
			primary(false, "b_test", "测试主动推送", "/test"),
			nav("b_guide", "使用说明", "/guide"),
			nav("b_help", "菜单", "/help"),
		))

	case "/stats":
		rows = append(rows, row(
			btn(false, "b_msg", "最近投递", "/msg list"),
			nav("b_help", "菜单", "/help"),
		))

	case "/test":
		rows = append(rows, row(
			primary(false, "b_retest", "再次测试", "/test"),
			nav("b_doctor", "通道自检", "/doctor"),
			nav("b_help", "菜单", "/help"),
		))

	case "/guide":
		rows = append(rows, row(
			createBtn("b_create", "创建推送地址"),
			nav("b_help", "返回菜单", "/help"),
		))
	}

	if len(rows) == 0 || len(rows) > maxKeyboardRows {
		return nil
	}
	return &qq.Keyboard{Content: qq.KeyboardContent{Rows: rows}}
}

// withMention 在群聊回复中插入 @ 标签（官方仅 markdown 支持）。
func withMention(text, memberOpenID string, enabled bool) string {
	if !enabled || memberOpenID == "" {
		return text
	}
	return `<qqbot-at-user id="` + memberOpenID + `" />` + "\n\n" + text
}

// ---- 解析与格式化 ----

// needsAdmin 标记需要群管理员权限的命令：
// 地址的创建与撤销会改变推送入口，其余子命令只读。
func needsAdmin(cmd string, args []string) bool {
	if cmd != "/addr" {
		return false
	}
	sub := "list"
	if len(args) > 0 {
		sub = args[0]
	}
	return sub == "create" || sub == "revoke"
}

// splitYes 分离确认标记 --yes。
func splitYes(args []string) (rest []string, yes bool) {
	for _, a := range args {
		if a == "--yes" {
			yes = true
			continue
		}
		rest = append(rest, a)
	}
	return rest, yes
}

// pageSize 是地址/投递列表每页条数（2 列 × 4 行）。
const pageSize = 8

// maxKeyboardRows 是 QQ 内联键盘的行数上限（实测 5 行 × 5 列可用）。
const maxKeyboardRows = 5

// pageArg 解析可选页码，缺省或非法时为 1。
func pageArg(args []string) int {
	if len(args) == 0 {
		return 1
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 1 {
		return 1
	}
	if n > 999 {
		return 999
	}
	return n
}

func atMe(d messageEvent) bool {
	for _, m := range d.Mentions {
		if m.IsYou {
			return true
		}
	}
	return false
}

func cleanContent(s string) string {
	return strings.TrimSpace(reMention.ReplaceAllString(s, ""))
}

func splitCommand(s string) (string, []string) {
	fields := strings.Fields(s)
	if len(fields) == 0 {
		return "", nil
	}
	cmd := strings.ToLower(fields[0])
	// 兼容 "/addr@机器人" 形式
	if i := strings.Index(cmd, "@"); i > 0 {
		cmd = cmd[:i]
	}
	return cmd, fields[1:]
}

func sanitizeName(s string) string {
	if len(s) > 16 {
		s = s[:16]
	}
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		}
	}
	return b.String()
}

func allowText(b *bool) string {
	if b == nil {
		return "未知（接口未返回）"
	}
	if *b {
		return "已开启"
	}
	return "已关闭"
}

func allowTextState(v int) string {
	switch v {
	case store.AllowOn:
		return "已开启"
	case store.AllowOff:
		return "已关闭"
	default:
		return "未知"
	}
}

func allowFromBool(v bool) int {
	if v {
		return store.AllowOn
	}
	return store.AllowOff
}

func recvSettingText(s string) string {
	switch s {
	case "all":
		return "全量接收（all）"
	case "only_mention":
		return "仅 @ 机器人（only_mention）"
	case "mention_and_context":
		return "最近 10 条（mention_and_context）"
	case "":
		return "未设置"
	default:
		return s
	}
}

func codeSuffix(code string) string {
	if code == "" {
		return ""
	}
	return "（" + code + "）"
}

func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func truncateRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

const helpText = `## QPush

群里：@机器人 后发送命令；私聊：直接发送。
点下方按钮即可使用，无需输入命令。

自定义推送别名：/addr create <别名>
推送格式示例：/guide`

// guideText 是用户使用说明。用字符串拼接是因为内容含 Markdown 代码围栏（反引号），
// 不能整体放进 Go 的原始字符串。
const guideText = `## QPush 使用说明

**在群里怎么用**
- @机器人 后发送命令，例如 @云笺 /help
- 点按钮不需要 @
- 只有群主 / 管理员能创建或撤销推送地址

**推送地址**
- /addr create 创建，/addr list 查看，/addr revoke <别名> 撤销
- 含地址的消息会在 1 分钟后撤回，请及时复制
- 撤回后无法找回，只能重新创建
- 群聊需要开启「机器人主动在群聊内发言」才能收到推送

**往地址推送消息**
POST <推送地址>，Content-Type: application/json

文本：
` + "```json" + `
{
  "content": "构建成功"
}
` + "```" + `

Markdown：
` + "```json" + `
{
  "markdown": {
    "content": "## 构建成功\n- 分支 main"
  }
}
` + "```" + `

图文卡片：
` + "```json" + `
{
  "card": {
    "content": {
      "title": "标题",
      "description": "描述",
      "url": "https://example.com",
      "pic_url": "https://example.com/a.png"
    }
  }
}
` + "```" + `

**查看结果**
- /msg list 最近投递，/msg show <id> 详情
- /doctor 检查主动推送权限`
