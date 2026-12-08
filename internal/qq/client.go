package qq

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

// 消息类型（与官方 msg_type 对齐）
const (
	MsgTypeText     = 0
	MsgTypeMarkdown = 2
	MsgTypeCard     = 8 // 预留：v0 不实现
)

// ChannelType 表示推送目标类型。
type ChannelType string

const (
	ChannelUser  ChannelType = "user"  // QQ 单聊
	ChannelGroup ChannelType = "group" // QQ 群聊
)

// Passive 表示被动回复所需的上下文；为 nil 时是主动消息。
// MsgID 回复用户消息，EventID 回复互动事件（两者二选一）。
type Passive struct {
	MsgID   string
	EventID string
	MsgSeq  int
}

// OutgoingMessage 是 QQ 层可发送的消息表示。
// 校验只做「结构完整性」，不做业务降级（降级在 push 层）。
type OutgoingMessage struct {
	MsgType  int
	Content  string    // MsgTypeText
	Markdown string    // MsgTypeMarkdown
	Card     *Card     // MsgTypeCard
	Keyboard *Keyboard // 可选：内联按钮
}

// Card 是图文卡片（msg_type=8，type=tuwen）。
type Card struct {
	Type    string      `json:"type"`
	Content CardContent `json:"content"`
}

// CardContent 是图文卡片内容。
type CardContent struct {
	Title       string `json:"title"`
	Description string `json:"description"`
	URL         string `json:"url"`
	PicURL      string `json:"pic_url"`
}

// Keyboard 是消息内联键盘。
type Keyboard struct {
	Content KeyboardContent `json:"content"`
}

// KeyboardContent 包含按钮行。
type KeyboardContent struct {
	Rows []KeyboardRow `json:"rows"`
}

// KeyboardRow 是一行按钮。
type KeyboardRow struct {
	Buttons []Button `json:"buttons"`
}

// Button 是内联按钮。
type Button struct {
	ID         string       `json:"id"`
	GroupID    string       `json:"group_id,omitempty"` // 同组按钮点击一个后其余变灰（仅 action.type=1）
	RenderData RenderData   `json:"render_data"`
	Action     ButtonAction `json:"action"`
}

// RenderData 控制按钮外观。
type RenderData struct {
	Label        string `json:"label"`
	VisitedLabel string `json:"visited_label,omitempty"`
	Style        int    `json:"style"` // 0 灰框 / 1 蓝框 / 3 白底红字 / 4 蓝底白字
}

// ButtonAction 描述点击行为。
type ButtonAction struct {
	Type          int         `json:"type"` // 0 跳转 / 1 回调 / 2 指令
	Data          string      `json:"data"`
	Permission    *Permission `json:"permission,omitempty"`
	Enter         bool        `json:"enter,omitempty"`
	Reply         bool        `json:"reply,omitempty"`
	Modal         *Modal      `json:"modal,omitempty"`
	UnsupportTips string      `json:"unsupport_tips,omitempty"`
}

// Modal 是点击按钮后由客户端弹出的二次确认框。
// content 最多 40 字符且不能含 URL；confirm/cancel 文案最多 4 字符。
type Modal struct {
	Content     string `json:"content"`
	ConfirmText string `json:"confirm_text,omitempty"`
	CancelText  string `json:"cancel_text,omitempty"`
}

// Permission 控制按钮可点击范围。
type Permission struct {
	Type           int      `json:"type"` // 0 指定用户 / 1 管理员 / 2 所有人
	SpecifyUserIDs []string `json:"specify_user_ids,omitempty"`
	SpecifyRoleIDs []string `json:"specify_role_ids,omitempty"`
}

// SendResult 是发送成功后的响应。
type SendResult struct {
	ID        string `json:"id"`
	Timestamp string `json:"timestamp"`
}

// Client 封装 QQ OpenAPI 的消息发送。
type Client struct {
	tokens  *TokenManager
	baseURL string
	httpc   *http.Client
	log     *slog.Logger
}

type clientOption func(*Client)

// WithBaseURL 覆盖 OpenAPI 根地址（测试用）。
func WithBaseURL(u string) clientOption {
	return func(c *Client) { c.baseURL = strings.TrimRight(u, "/") }
}

// WithClientHTTPClient 注入 HTTP 客户端。
func WithClientHTTPClient(h *http.Client) clientOption {
	return func(c *Client) { c.httpc = h }
}

// NewClient 创建 QQ 客户端。
func NewClient(tokens *TokenManager, log *slog.Logger, opts ...clientOption) *Client {
	c := &Client{
		tokens:  tokens,
		baseURL: DefaultBaseURL,
		httpc:   &http.Client{Timeout: 15 * time.Second},
		log:     log,
	}
	for _, o := range opts {
		o(c)
	}
	return c
}

// SendC2C 向指定用户发送单聊消息。
func (c *Client) SendC2C(ctx context.Context, userOpenID string, m OutgoingMessage, p *Passive) (*SendResult, error) {
	if userOpenID == "" {
		return nil, fmt.Errorf("user_openid 为空")
	}
	return c.send(ctx, "/v2/users/"+userOpenID+"/messages", ChannelUser, m, p)
}

// SendGroup 向指定群发送群聊消息。
func (c *Client) SendGroup(ctx context.Context, groupOpenID string, m OutgoingMessage, p *Passive) (*SendResult, error) {
	if groupOpenID == "" {
		return nil, fmt.Errorf("group_openid 为空")
	}
	return c.send(ctx, "/v2/groups/"+groupOpenID+"/messages", ChannelGroup, m, p)
}

// DeleteUserMessage 撤回机器人发给该用户的消息。
// 平台限制：消息发送超过 2 分钟后不可撤回。
func (c *Client) DeleteUserMessage(ctx context.Context, userOpenID, messageID string) error {
	if userOpenID == "" {
		return fmt.Errorf("user_openid 为空")
	}
	if messageID == "" {
		return fmt.Errorf("message_id 为空")
	}
	return c.deleteMessage(ctx, "/v2/users/"+userOpenID+"/messages/"+messageID)
}

// DeleteGroupMessage 撤回机器人在群内发送的消息。
// 平台限制：消息发送超过 2 分钟后不可撤回。
func (c *Client) DeleteGroupMessage(ctx context.Context, groupOpenID, messageID string) error {
	if groupOpenID == "" {
		return fmt.Errorf("group_openid 为空")
	}
	if messageID == "" {
		return fmt.Errorf("message_id 为空")
	}
	return c.deleteMessage(ctx, "/v2/groups/"+groupOpenID+"/messages/"+messageID)
}

// deleteMessage 执行一次带鉴权的 DELETE；鉴权失败时刷新凭证并重试一次。
func (c *Client) deleteMessage(ctx context.Context, path string) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.tokens.Token(ctx)
		if err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.baseURL+path, nil)
		if err != nil {
			return fmt.Errorf("构造请求失败: %w", err)
		}
		req.Header.Set("Authorization", "QQBot "+token)

		resp, err := c.httpc.Do(req)
		if err != nil {
			return fmt.Errorf("请求 QQ 接口失败: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("读取 QQ 响应失败: %w", readErr)
		}

		if apiErr := parseAPIError(resp.StatusCode, raw); apiErr != nil {
			if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && attempt == 0 {
				lastErr = apiErr
				c.tokens.Invalidate()
				if c.log != nil {
					c.log.Warn("qq 鉴权失败，刷新凭证后重试", "path", path, "code", apiErr.Code, "http", apiErr.HTTP)
				}
				continue
			}
			return apiErr
		}
		return nil
	}
	return lastErr
}

// BotInfo 是 GET /users/@me 的响应。
// Bot 用指针接收，便于区分「字段缺失」与「明确为 false」。
type BotInfo struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	Avatar   string `json:"avatar"`
	Bot      *bool  `json:"bot"`
	ShareURL string `json:"share_url"`
}

// UserInfo 是 GET /v2/users/{openid}/info 的响应。
// AllowProactiveMsg 用指针接收，用于区分「字段缺失」与「明确为 false」。
type UserInfo struct {
	UnionOpenID       string `json:"union_openid"`
	Username          string `json:"username"`
	Avatar            string `json:"avatar"`
	AllowProactiveMsg *bool  `json:"allow_proactive_msg"`
}

// UserInfo 查询指定用户的信息，其中 allow_proactive_msg 直接反映主动推送开关。
func (c *Client) UserInfo(ctx context.Context, userOpenID string) (*UserInfo, error) {
	if userOpenID == "" {
		return nil, fmt.Errorf("user_openid 为空")
	}
	var out UserInfo
	if err := c.get(ctx, "/v2/users/"+userOpenID+"/info", &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// GroupBotState 是 GET /v2/groups/{openid}/bot_state 的响应。
// RecvMsgSetting 实测可能为 all / only_mention / mention_and_context。
type GroupBotState struct {
	MemberOpenID      string `json:"member_openid"`
	JoinedAt          string `json:"joined_at"`
	AllowProactiveMsg *bool  `json:"allow_proactive_msg"`
	RecvMsgSetting    string `json:"recv_msg_setting"`
	MemberRole        string `json:"member_role"`
}

// GroupBotState 查询机器人在群内的状态（含主动推送开关与消息接收模式）。
// 注意：文档标注该接口仅白名单机器人可用，可能返回 11253。
func (c *Client) GroupBotState(ctx context.Context, groupOpenID string) (*GroupBotState, error) {
	if groupOpenID == "" {
		return nil, fmt.Errorf("group_openid 为空")
	}
	var out GroupBotState
	if err := c.get(ctx, "/v2/groups/"+groupOpenID+"/bot_state", &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// GroupInfo 是 GET /v2/groups/{openid}/info 的响应。
type GroupInfo struct {
	GroupOpenID      string   `json:"group_openid"`
	GroupName        string   `json:"group_name"`
	GroupFingerMemo  string   `json:"group_finger_memo"`
	GroupClassText   string   `json:"group_class_text"`
	GroupTags        []string `json:"group_tags"`
	GroupMemberNum   int      `json:"group_member_num"`
	UnionGroupOpenID string   `json:"union_group_openid"`
}

// GroupInfo 查询群基本信息（群名称等）。
// 文档标注该接口仅白名单机器人可用，可能返回 11253。
func (c *Client) GroupInfo(ctx context.Context, groupOpenID string) (*GroupInfo, error) {
	if groupOpenID == "" {
		return nil, fmt.Errorf("group_openid 为空")
	}
	var out GroupInfo
	if err := c.get(ctx, "/v2/groups/"+groupOpenID+"/info", &out, nil); err != nil {
		return nil, err
	}
	return &out, nil
}

// Gateway 获取 WebSocket 接入点。
// 返回的 url 形如 wss://api.bot.qq.com/websocket/，需再走 Hello/Identify 握手。
func (c *Client) Gateway(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.get(ctx, "/gateway", &out, nil); err != nil {
		return "", err
	}
	if out.URL == "" {
		return "", &APIError{Code: "", Message: "gateway 响应缺少 url 字段"}
	}
	return out.URL, nil
}

// Me 获取机器人自身信息，同时用于校验凭证是否有效。
// 这是启动自检和 `qpush auth` 的判定依据：能拿到身份即凭证可用。
func (c *Client) Me(ctx context.Context) (*BotInfo, error) {
	return c.MeRaw(ctx, nil)
}

// MeRaw 与 Me 相同，额外把原始响应写入 raw（可用于排查字段差异）。
func (c *Client) MeRaw(ctx context.Context, raw *[]byte) (*BotInfo, error) {
	var info BotInfo
	var buf []byte
	if err := c.get(ctx, "/users/@me", &info, &buf); err != nil {
		return nil, err
	}
	if info.ID == "" {
		return nil, &APIError{Code: "", Message: "响应中缺少机器人 id"}
	}
	if raw != nil {
		*raw = buf
	}
	return &info, nil
}

// get 执行一次带鉴权的 GET 请求；鉴权失败时刷新凭证并重试一次。
// rawOut 非 nil 时回传原始响应体。
func (c *Client) get(ctx context.Context, path string, out any, rawOut *[]byte) error {
	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.tokens.Token(ctx)
		if err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+path, nil)
		if err != nil {
			return fmt.Errorf("构造请求失败: %w", err)
		}
		req.Header.Set("Authorization", "QQBot "+token)

		resp, err := c.httpc.Do(req)
		if err != nil {
			return fmt.Errorf("请求 QQ 接口失败: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("读取 QQ 响应失败: %w", readErr)
		}

		if apiErr := parseAPIError(resp.StatusCode, raw); apiErr != nil {
			if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && attempt == 0 {
				lastErr = apiErr
				c.tokens.Invalidate()
				if c.log != nil {
					c.log.Warn("qq 鉴权失败，刷新凭证后重试", "path", path, "code", apiErr.Code, "http", apiErr.HTTP)
				}
				continue
			}
			return apiErr
		}

		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析 QQ 响应失败: %w", err)
		}
		if rawOut != nil {
			*rawOut = raw
		}
		return nil
	}
	return lastErr
}

// sendRequest 是官方发消息接口的请求体。
type sendRequest struct {
	MsgType  int           `json:"msg_type"`
	Content  string        `json:"content,omitempty"`
	Markdown *sendMarkdown `json:"markdown,omitempty"`
	MsgID    string        `json:"msg_id,omitempty"`
	EventID  string        `json:"event_id,omitempty"`
	MsgSeq   int           `json:"msg_seq,omitempty"`
	Card     *Card         `json:"card,omitempty"`
	Keyboard *Keyboard     `json:"keyboard,omitempty"`
}

type sendMarkdown struct {
	Content string `json:"content"`
}

func buildRequestBody(m OutgoingMessage, p *Passive) (*sendRequest, error) {
	body := &sendRequest{MsgType: m.MsgType}

	switch m.MsgType {
	case MsgTypeText:
		if strings.TrimSpace(m.Content) == "" {
			return nil, fmt.Errorf("msg_type=0 需要非空 content")
		}
		body.Content = m.Content
	case MsgTypeMarkdown:
		if strings.TrimSpace(m.Markdown) == "" {
			return nil, fmt.Errorf("msg_type=2 需要非空 markdown.content")
		}
		// 官方要求：传了 markdown 后 content 必须为空
		body.Markdown = &sendMarkdown{Content: m.Markdown}
	case MsgTypeCard:
		if m.Card == nil {
			return nil, fmt.Errorf("msg_type=8 需要 card")
		}
		card := *m.Card
		if card.Type == "" {
			card.Type = "tuwen"
		}
		body.Card = &card
	default:
		return nil, fmt.Errorf("不支持的 msg_type=%d", m.MsgType)
	}

	if p != nil {
		switch {
		case p.EventID != "":
			body.EventID = p.EventID
		case p.MsgID != "":
			body.MsgID = p.MsgID
		default:
			return nil, fmt.Errorf("Passive 已设置但 msg_id 与 event_id 都为空")
		}
		seq := p.MsgSeq
		if seq <= 0 {
			seq = 1
		}
		body.MsgSeq = seq
	}
	if m.Keyboard != nil {
		body.Keyboard = m.Keyboard
	}
	return body, nil
}

func (c *Client) send(ctx context.Context, path string, ch ChannelType, m OutgoingMessage, p *Passive) (*SendResult, error) {
	body, err := buildRequestBody(m, p)
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(body)
	if err != nil {
		return nil, fmt.Errorf("序列化请求体失败: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.tokens.Token(ctx)
		if err != nil {
			return nil, err
		}

		result, apiErr, retryable, err := c.post(ctx, path, token, payload)
		if err != nil {
			return nil, err
		}
		if apiErr == nil {
			return result, nil
		}

		lastErr = apiErr
		if retryable && attempt == 0 {
			// 凭证可能已失效：丢弃缓存后重试一次
			c.tokens.Invalidate()
			if c.log != nil {
				c.log.Warn("qq 鉴权失败，刷新凭证后重试", "channel", string(ch), "code", apiErr.Code, "http", apiErr.HTTP)
			}
			continue
		}
		return nil, apiErr
	}
	return nil, lastErr
}

// post 执行一次发送请求。
// 返回 (结果, 业务错误, 是否可重试, 传输错误)。
func (c *Client) post(ctx context.Context, path, token string, payload []byte) (*SendResult, *APIError, bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL+path, bytes.NewReader(payload))
	if err != nil {
		return nil, nil, false, fmt.Errorf("构造请求失败: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "QQBot "+token)

	resp, err := c.httpc.Do(req)
	if err != nil {
		return nil, nil, false, fmt.Errorf("请求 QQ 接口失败: %w", err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, false, fmt.Errorf("读取 QQ 响应失败: %w", err)
	}

	if apiErr := parseAPIError(resp.StatusCode, raw); apiErr != nil {
		retryable := resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden
		return nil, apiErr, retryable, nil
	}

	var result SendResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return nil, nil, false, fmt.Errorf("解析 QQ 响应失败: %w", err)
	}
	return &result, nil, false, nil
}

// RespondInteraction 回应互动事件（必须在 3 秒内调用，否则用户侧一直 loading）。
// code: 0=成功 1=失败 2=频繁 3=重复 4=无权限 5=仅管理员
func (c *Client) RespondInteraction(ctx context.Context, interactionID string, code int) error {
	if interactionID == "" {
		return fmt.Errorf("interaction_id 为空")
	}
	payload, err := json.Marshal(map[string]int{"code": code})
	if err != nil {
		return fmt.Errorf("序列化互动响应失败: %w", err)
	}

	var lastErr error
	for attempt := 0; attempt < 2; attempt++ {
		token, err := c.tokens.Token(ctx)
		if err != nil {
			return err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPut,
			c.baseURL+"/interactions/"+interactionID, bytes.NewReader(payload))
		if err != nil {
			return fmt.Errorf("构造互动响应请求失败: %w", err)
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "QQBot "+token)

		resp, err := c.httpc.Do(req)
		if err != nil {
			return fmt.Errorf("回应互动失败: %w", err)
		}
		raw, readErr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if readErr != nil {
			return fmt.Errorf("读取互动响应失败: %w", readErr)
		}

		if apiErr := parseAPIError(resp.StatusCode, raw); apiErr != nil {
			if (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden) && attempt == 0 {
				lastErr = apiErr
				c.tokens.Invalidate()
				continue
			}
			return apiErr
		}
		return nil
	}
	return lastErr
}
