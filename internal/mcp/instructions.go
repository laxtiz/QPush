package mcp

import "qpush/internal/store"

// instructions 是注入到 initialize / server/discover 的使用说明。
//
// 设计目标：Agent 接入 MCP 后无需任何外部文档；工具 description 里再重复关键约束。
func (s *Server) instructions(sc scope, tok *store.PushToken, target *store.Target) string {
	if sc == scopeToken {
		return s.tokenInstructions(tok, target)
	}
	return adminInstructions
}

func (s *Server) tokenInstructions(tok *store.PushToken, target *store.Target) string {
	name := "未命名"
	if tok != nil && tok.Name != "" {
		name = tok.Name
	}
	kind := "未知"
	if target != nil {
		kind = target.Type
	}
	return "QPush 单地址 MCP（别名：" + name + "；目标类型：" + kind + "）。\n" +
		"本端点只代表一个推送地址：只能向它绑定的目标发送消息，只能查询本地址名下的投递日志，不能管理其它推送地址。\n\n" +
		"发送消息：\n" +
		"1. 调用 send_message，text / markdown / card 三种内容必须且只能提供一个。\n" +
		"2. 默认异步：返回 req_id 与 status=queued；用 get_delivery(req_id) 轮询最终状态，或给 send_message 传 wait_seconds(0-20) 等待。\n" +
		"3. status 取值：queued / sending / ok / failed / skipped_disabled。\n" +
		"4. failed 时读取 qq_code 与 reason。qq_code=40034105 表示目标关闭了主动消息，重试无效，需要目标在 QQ 中开启。\n" +
		"5. fallback=true 表示原格式失败后已降级送达（card → markdown → text）。\n\n" +
		"内容规则：\n" +
		"- text：纯文本（msg_type=0）。\n" +
		"- markdown：QQ Markdown（msg_type=2），支持标题、列表、链接、图片；图片尺寸会自动补全。\n" +
		"- card：图文卡片（msg_type=8）。title 1-50 字，description 1-200 字，url 与 pic_url 必须是 https 且不超过 1024 字符。\n\n" +
		"查询：list_deliveries 返回本地址最近的投递记录；get_delivery 支持完整 req_id 或至少 4 位前缀；get_address 返回本地址的别名、目标与权限状态（不回显 token）。\n" +
		"安全：本端点 URL 中的 token 就是凭证，不要向无关方展示或写入公开日志。"
}

const adminInstructions = "QPush 全局管理 MCP：管理推送目标与地址、查询全局投递日志，并可向任意已采集目标发送消息。\n\n" +
	"目标与地址：\n" +
	"- list_targets：列出已采集的 QQ 目标（user / group）及其主动推送权限、群的接收模式。目标由机器人收到事件时自动采集，不能凭空创建。\n" +
	"- list_tokens：列出推送地址（token 前缀、别名、目标、是否撤销）。数据库中只保存哈希，无法还原完整 URL；需要 URL 只能新建。\n" +
	"- create_token：参数 openid + name(1-16 位字母数字下划线短横线)。第一次调用（不带 confirm）只返回预览，不创建；向用户确认后再传 confirm=true，才会创建并一次性返回 push_url 与 mcp_url。\n" +
	"- revoke_token：用 token_id 或 openid+name 指定；同样要求先预览、再 confirm=true。撤销后旧地址立即失效且不可恢复。\n\n" +
	"日志：\n" +
	"- list_deliveries：可按 token_id、target_openid、status 过滤，limit 1-100，offset 分页。\n" +
	"- get_delivery：按完整 req_id 或至少 4 位前缀查询；前缀命中多条会报歧义。\n" +
	"- status 取值：queued / sending / ok / failed / skipped_disabled；fallback=true 表示已降级送达；qq_code=40034105 表示目标关闭了主动消息，重试无效。\n\n" +
	"发送：\n" +
	"- send_message 的 target 格式为 user:<openid> 或 group:<openid>，且必须已在 list_targets 中。\n" +
	"- text / markdown / card 三选一；卡片 title 1-50 字、description 1-200 字、url 与 pic_url 必须 https。\n" +
	"- 默认异步，返回 req_id；可用 get_delivery 轮询，或传 wait_seconds(0-20) 等待。\n\n" +
	"安全：全局 MCP 能创建/撤销凭证并向任意目标发消息。执行 create_token、revoke_token 前必须先向用户说明影响并取得同意。"
