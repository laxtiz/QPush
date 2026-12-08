# AGENTS.md

面向在本仓库工作的 OpenCode 会话。只写“不看就会踩坑”的内容。

## 最重要的一条

**QQ 官方文档不可信，实机才是事实。** 本项目已经在文档与真实行为之间发现至少 10 处差异（Gateway 域名、`/users/@me` 缺 `bot` 字段、心跳间隔、Markdown 支持表格、错误码等）。
改任何 QQ 相关逻辑前：先看 `docs/VERIFIED.md`（95 项实测清单）和 `docs/EVENTS.md`（真实事件载荷，已脱敏）。文档与代码冲突时，以 `VERIFIED.md` + 实机日志为准。

## 工具链

- Go 由 mise 管理：shim 已在 PATH，`go` 可直接用，版本锁在 `mise.toml`。
- **开发环境 `.env` 只有经 mise 才注入**。直接运行 `./bin/qpush ...` 会报「APP_ID 未设置」；开发时读配置的命令用 `mise exec -- ./bin/qpush ...` 或 `mise run`。
- **生产二进制不读取 `.env`**：只认环境变量（systemd `EnvironmentFile`、容器/PaaS 环境变量）。生产文档中不要出现 `mise exec`。
- 不要 `source .env`，也不要在开发 shell 里 `export` 这些变量。
- 常用：`mise run migrate | serve | build | fmt | vet | test | doctor`；发布用 `mise run release-snapshot`。

```bash
mise exec -- go test ./internal/handler -run TestBindConfirmFlow -v   # 单个测试
mise exec -- go test ./...                                            # 全量
mise run build                                                        # → bin/qpush
```

测试全部用临时目录/临时 SQLite，无需外部服务，可离线跑。

## 架构（两条链路是解耦的，别混淆）

```
出站（核心功能）：外部系统 → POST /h/{token} → deliveries(queued) → worker → QQ OpenAPI → 用户
入站（用户管理）：QQ 消息/按钮 → WS 或 Webhook → event.Router → handler → 被动回复
```

- 入站通道故障**不影响**第三方通知投递；反之亦然的边界见 `docs/DESIGN.md` §8.1。
- 入口：`cmd/qpush/main.go`（全部子命令 + serve 组装）；`cmd/qpush/setup.go`（菜单/面板）。
- 包职责：`qq`(OpenAPI 封装) / `push`(归一化+降级+预检熔断) / `mq`(投递队列) / `ingest`(入站统一落库入队) / `httpapi`(对外接口) / `mcp`(MCP 服务) / `event`(WS+Webhook+总线) / `handler`(命令、按钮、欢迎) / `store`(SQLite)。
- 路由：`POST /h/{token}`、`POST /h/{token}/{format}`、`GET /h/{token}/recent`、`GET /status/{req_id}`、`/qq/events`、`/healthz`
- MCP 路由：`POST /mcp`（全局管理，需 `MCP_TOKEN`）、`POST /h/{token}/mcp`（单地址，token 即凭证）；`GET`/`DELETE` 一律 405（不做 SSE/session），`OPTIONS` 按 `MCP_ALLOWED_ORIGINS` 做 CORS 预检。

## QQ 平台硬规则（已实测，别再猜）

- **业务错误时 HTTP 可能是 200**，必须读响应体里的 `code`；`qq.ErrorCode(err)` 已封装。
- 事件 `id` 形如 `TYPE:hash`，`d.id` 才是消息 id。去重直接用顶层 `id`，**不要再拼事件名**。
- 互动事件有两种 id：`PUT /interactions/{d.id}` 用**纯 UUID**；发消息的 `event_id` 用**最外层 id**（带 `INTERACTION_CREATE:`）。混用报 `40034025`。
- 被动回复两种窗口：`qq.Passive{MsgID:...}`（回复消息）与 `{EventID:...}`（回复互动/入群/加好友）。
- 主动推送权限：`allow_proactive_msg=false` → `40034105`。**群聊同码**；**管理员身份不豁免**；**开发者本人私聊有豁免，但代码里不要特判**（产品语义：想收就开开关）。
- 预检（`/v2/users/{openid}/info`、`/v2/groups/{openid}/bot_state`）是**缓存优化，不是真相**；接口值可能瞬时不一致。`allow=0` 才跳过，`unknown` 一律照常发送、靠错误码学习。
- 状态接口限流：用户 10 QPS、群 **30 QPM** → 必须依赖 `PUSH_PRECHECK_TTL`（默认 60s），不要逐条查。
- Webhook **无重试/补发**；WS 有 Resume 补发。配置回调后平台**只走 webhook**，WS 仅保活，不会自动回退。
- 卡片：`msg_type=8` + `card.type=tuwen`；图片转存失败返回 **`40034141`**（文档未收录），由 `push.Sender` 自动铺平为文本。
- 群内纯文本被动回复可能被平台自动加 `@发送者` 前缀；我们改用 `<qqbot-at-user id="member_openid" />`（仅 Markdown 支持），由 `COMMAND_REPLY_MENTION` 控制。
- `cmd-enter` 无 `show` 参数（自动发送需展示全文），`cmd-input` 才有（手动发送）——这是 QQ 有意设计，不要试图统一。
- WS 的 Gateway 地址、心跳间隔、`expires_in` **一律运行时读取**，不要硬编码。
- 群接收模式查询字段 `recv_msg_setting`：`all` / `only_mention` / `mention_and_context` / 空串（刚入群）。
- 目标展示名：用户昵称查 `/v2/users/{openid}/info`，群名查 `/v2/groups/{openid}/info`（30 QPM，非白名单可能 `11253`）。首次采集异步拉取一次，`/doctor` 刷新；事件里的昵称不得覆盖已拉取到的名称。

## 代码约定

- **敏感操作二次确认**：`/addr create`、`/addr revoke` 首调用只返回确认页，内部用 `--yes` 标记才执行。
- 权限只覆盖 `/addr create`、`/addr revoke`（群内需 owner/admin）；其余命令对所有人开放。按钮权限**按按钮**设置：敏感按钮 `permission.type=1`，查询类 `2`。
- 所有出站消息走 `push.Sender.Send`（命令回复与外部推送共用），降级链与熔断只在这一处实现。
- 所有入站推送（HTTP 与 MCP）走 `ingest.Submit`；不要在 `mcp` 或 `httpapi` 里另写一遍“解析→落库→入队”。
- MCP 用法必须注入在 `initialize`/`server/discover` 的 `instructions` 与 tool description/schema 中，**不要另写 Agent 文档**；改工具行为时同步改这两处。
- MCP 双时代：`2026-07-28`（现代，逐请求 `_meta`）与 2025 系列（`initialize` 握手）都必须能用；改协议层时两个方向都要测。
- `/mcp` 不做 loopback 绕过（反代下 `RemoteAddr` 也是 127.0.0.1）；`MCP_TOKEN` 为空必须保持 503。
- 日志安全：`Identify`/`Resume` 载荷含 `access_token`，**禁止记录载荷内容**（只记 op 和长度）。`config.Redacted()` 输出脱敏密钥。
- `data/` 含 SQLite 与未脱敏原始事件（openid、昵称、`auth_token`），**已 gitignore，不要提交或粘贴**。

## 文档维护（改动会牵动它们）

| 文件 | 职责 | 何时更新 |
|---|---|---|
| `docs/VERIFIED.md` | 实机校验清单（编号条目） | 发现新平台行为/差异时追加；推翻旧结论要改旧条目 |
| `docs/EVENTS.md` | 真实事件载荷参考 | 采集到新事件类型时补样本，**必须脱敏**（openid→`USER_OPENID_A` 等） |
| `docs/DESIGN.md` | 架构、接口、状态机、35+ 条决策（D1…） | 改设计/接口/状态机时同步，新增决策加编号 |
| `docs/DEPLOY.md` | 部署与故障处置 | 改部署方式、端口、模式选择时更新 |
| `.goreleaser.yaml` / `.github/workflows` / `install.sh` | 构建、发布与安装 | 改平台、产物命名、安装方式时同步 |

## 部署侧注意

- `serve` 启动时自动迁移；`AUTO_SETUP=true`（默认）时按 `settings.setup_version` 自动安装菜单/面板，失败下次启动重试。
- `qpush setup` 幂等（靠 `remark=qpush-default` 识别面板）；**改菜单/面板定义后必须递增 `setupVersion`**（serve 会自动重装一次），或手动重跑 `qpush setup`。
- 默认 `INTENTS = 1<<25 | 1<<26`（群/单聊 + 互动）。若机器人没有互动权限，WS 会因无效 intent 断连 → 用 `INTENTS=33554432` 回退。
- 平台回调端口只接受 **80/443/8080/8443**；`EVENT_MODE=webhook` 需要公网 HTTPS。
