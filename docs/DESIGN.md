# QPush 设计文档

> 版本：v0.1（设计定稿）
> 最后更新：2026-12-07
> 状态：设计阶段，未开始编码

---

## 1. 项目目标

做一个 **Webhook 到 QQ 的桥接推送服务**：外部系统（Discord / Telegram / 自定义脚本 / CI）通过 HTTP webhook 推送消息，QPush 负责把消息转发到指定的 **QQ 单聊** 或 **QQ 群聊**。

QQ 侧的消息能力依赖 [QQ 机器人开放平台 v2](https://bot.q.qq.com/wiki/develop/api-v2/)。

### 1.1 范围

| 做 | 不做（v0） |
|---|---|
| 单聊私信推送 | 频道 / 子频道推送 |
| 群聊推送 | 频道私信 |
| 三种 payload 格式：native / telegram / discord（v0 仅实现 native，另两个占位） | QQ 原生 card 消息（`msg_type=8` 预留） |
| QQ 事件接收：Webhook + WebSocket 双模式 | 多机器人（单实例单机器人） |
| 命令式管理（创建 / 查询 / 测试 / 自检） | Web 管理界面 |
| 消息去重、频控、降级、错误报告 | 消息合并 / 摘要 |

### 1.2 设计原则

1. **最小化**：v0 只做能跑通链路的必要能力，宁可留空模块也不提前抽象。
2. **一条发送链路**：命令响应与外部推送共用同一个 Sender 实现。
3. **来源无关的事件总线**：Webhook 与 WebSocket 只是两个事件来源，进入总线后行为完全一致。
4. **单二进制部署**：Go + 纯 Go SQLite 驱动（无 CGO），设置环境变量即可运行；首次启动自动建库、装菜单。

---

## 2. 名词与约定

| 名词 | 含义 |
|---|---|
| target | 推送目标，`user`（QQ 单聊）或 `group`（QQ 群聊） |
| openid | QQ v2 的用户/群标识。**不是 QQ 号**，只能从事件中获取 |
| token | 用户领取的推送鉴权串，出现在 URL 路径中 |
| 主动消息 | 无 `msg_id`，机器人主动发出，受频控与用户开关限制 |
| 被动消息 | 带 `msg_id`，回复用户消息，60 分钟内有效 |
| native | 本项目自定义的推送格式，字段对齐 QQ 官方 API |
| 事件总线 | `EventRouter`，接收 `(eventName, data)` 并分发 |

---

## 3. 总体架构

```
                          ┌──────────────────────────── QPush (Go) ────────────────────────────┐
                          │                                                                     │
  外部系统 ──────────────▶│  POST /h/{token}            ─┐                                       │
  (Discord/CI/脚本)       │  POST /h/{token}/{format}    ─┤                                       │
                          │                              ▼                                       │
                          │                  ┌─────────────────────┐                              │
                          │                  │  Payload Normalizer │                              │
                          │                  │ native → Message    │ tg/dc 预留（501）             │
                          │                  └──────────┬──────────┘                              │
                          │                             ▼                                         │
                          │                  ┌─────────────────────┐                              │
                          │                  │  Token → Target     │  SQLite                      │
                          │                  └──────────┬──────────┘                              │
                          │                             ▼                                         │
                          │                  ┌─────────────────────┐                              │
                          │                  │  Sender             │                              │
                          │                  │  降级 / 错误报告     │──────▶ QQ OpenAPI            │
                          │                  │  频控 / 日志         │                              │
                          │                  └─────────────────────┘                              │
                          │                                                                     │
  QQ 平台 ───(事件)─────▶ │  POST /qq/events (常驻)      ─┐                                          │
                          │  WS 守护线程 (可选)           ─┤──▶  EventRouter.Handle(t, d)           │
                          │                               │      ├─ 去重                           │
                          │                               │      ├─ 命令处理                       │
                          │                               │      └─ 目标维护                       │
                          │                               ▼                                       │
                          │                  ┌─────────────────────┐                              │
                          │                  │  Sender (被动回复)   │──────▶ QQ OpenAPI            │
                          │                  └─────────────────────┘                              │
                          └─────────────────────────────────────────────────────────────────────┘
```

要点：

- **两个入口，两条链路，一个 Sender。**
  - 入口 A：`/h/{token}` —— 外部推送（主动消息）。
  - 入口 B：`/qq/events` 与 WS 守护 —— QQ 事件（被动回复 / 目标维护）。
- 事件总线不关心事件来自 Webhook 还是 WebSocket。
- 所有出站消息统一走 `push.Sender.Send()`。

---

## 4. 模块划分

```
qpush/
├── cmd/qpush/
│   ├── main.go                 # 子命令：auth/inspect/send/migrate/token/targets/deliveries/setup/serve/check/version
│   ├── check.go                # 部署自检
│   ├── version.go              # 构建信息
│   ├── setup.go                # 菜单/面板安装 + 自动初始化
│   └── flags.go                # flag 辅助
├── internal/
│   ├── buildinfo/buildinfo.go  # 版本/commit/日期（-ldflags 注入）
│   ├── config/config.go        # 环境变量配置
│   ├── logx/logger.go          # slog 初始化、ReqID 生成
│   ├── store/
│   │   ├── store.go            # SQLite 连接、迁移
│   │   ├── targets.go          # targets CRUD
│   │   ├── tokens.go           # push_tokens CRUD
│   │   ├── deliveries.go       # 投递留档（含失败与跳过）
│   │   ├── settings.go         # 运行时设置（setup_version）
│   │   └── errors.go           # ErrNotFound
│   ├── qq/
│   │   ├── auth.go             # access_token 缓存与刷新
│   │   ├── client.go           # SendC2C / SendGroup / UserInfo / GroupBotState
│   │   └── errors.go           # 业务错误码解析
│   ├── event/
│   │   ├── router.go           # 事件总线：去重 + 分发
│   │   ├── raw.go              # 原始载荷落盘
│   │   └── ws.go               # WebSocket 守护线程
│   ├── handler/
│   │   └── targets.go          # 从事件采集 openid 入库
│   ├── push/
│   │   ├── message.go          # Message / Kind
│   │   ├── sender.go           # 唯一发送入口 + 预检 + 降级 + 熔断
│   │   ├── flatten.go          # markdown/card → text
│   │   ├── limiter.go          # 单关系最小间隔限速
│   │   └── normalize.go        # native payload → Message
│   ├── mq/
│   │   └── worker.go           # 投递队列（重启可恢复）
│   ├── ingest/
│   │   └── ingest.go           # 入站统一入口：解析→落库→入队（HTTP 与 MCP 共用）
│   ├── httpapi/
│   │   └── api.go              # /h/{token}{/format} + /status + /recent
│   └── mcp/
│       ├── server.go           # Streamable HTTP、双时代协议、鉴权/Origin
│       ├── protocol.go         # JSON-RPC 信封、版本与错误码
│       ├── tools_token.go      # /h/{token}/mcp 工具
│       ├── tools_global.go     # /mcp 管理工具
│       ├── send.go             # MCP 参数 → native payload（复用 ingest）
│       └── instructions.go     # 注入给 Agent 的使用说明
├── migrations/
│   ├── migrations.go           # go:embed
│   ├── 0001_init.sql
│   ├── 0002_recalls.sql
│   └── 0003_settings.sql
├── docs/
│   ├── DESIGN.md               # 本文档
│   ├── VERIFIED.md             # 实机校验清单
│   └── EVENTS.md               # 实测事件载荷参考
├── go.mod
├── mise.toml
├── .env.example
└── README.md
```

依赖方向（单向，无环）：

```
cmd → httpapi / mcp / ingest / event / handler / store
httpapi → ingest
mcp → ingest
ingest → push → store
mq → push → store
event → handler → push
handler → store
qq → config
```

---

## 5. 配置

全部来自环境变量；开发环境由 mise 从 `.env` 注入，**生产二进制不读取任何配置文件**。启动时校验。

| 变量 | 必填 | 默认 | 说明 |
|---|---|---|---|
| `APP_ID` | ✅ | — | QQ 机器人 AppID |
| `APP_SECRET` | ✅ | — | QQ 机器人 AppSecret（同时用于 webhook Ed25519 验签） |
| `EVENT_MODE` | | `webhook` | `webhook` / `websocket` |
| `HTTP_ADDR` | | `:8080` | 监听地址 |
| `DB_PATH` | | `./qpush.db` | SQLite 文件路径 |
| `PUBLIC_BASE_URL` | | 空 | 生成 token URL 时展示用 |
| `PUSH_PRECHECK` | | `true` | 是否在主动推送前查询权限接口 |
| `PUSH_PRECHECK_TTL` | | `60s` | 权限缓存时长；`0` 表示每次推送都查询 |
| `COMMAND_REPLY_MENTION` | | `true` | 群内命令回复是否 @ 发送者（`<qqbot-at-user>`，仅 Markdown 支持） |
| `AUTO_SETUP` | | `true` | `serve` 首次启动/版本变化时自动安装菜单与群指令面板 |
| `INTENTS` | | `100663296` | WS 事件订阅位；默认 `1<<25 \| 1<<26`（群/单聊 + 互动）。可填十进制或 `0x` |
| `MCP_TOKEN` | | 空 | 管理型 MCP（`POST /mcp`）的 Bearer 凭证；**留空则关闭**，至少 16 字符 |
| `MCP_ALLOWED_ORIGINS` | | 空 | 额外允许的浏览器 `Origin`（逗号分隔）；同源始终允许 |
| `LOG_LEVEL` | | `info` | `debug` / `info` / `warn` / `error` |
| `LOG_FORMAT` | | `text` | `text` / `json` |

**注意**：QQ 平台要求 webhook 回调地址端口只能是 `80 / 443 / 8080 / 8443`，且必须 HTTPS。生产部署建议用 Caddy/Nginx 反代 443 到本服务的 `HTTP_ADDR`。

---

## 6. 数据模型（SQLite）

```sql
-- 推送目标：由事件自动采集，不手工填写
CREATE TABLE IF NOT EXISTS targets (
    id               INTEGER PRIMARY KEY,
    type             TEXT    NOT NULL CHECK (type IN ('user', 'group')),
    openid           TEXT    NOT NULL UNIQUE,
    display_name     TEXT    NOT NULL DEFAULT '',

    -- 主动推送权限（由「接口查询」与「真实发送结果」共同驱动）
    --   -1 = 未知：从未查询、也从未尝试，视为「未确认开启」
    --    0 = 关闭：接口返回 false，或发送收到 40034105
    --    1 = 开启：接口返回 true，或最近一次发送成功
    allow_proactive  INTEGER NOT NULL DEFAULT -1
                     CHECK (allow_proactive IN (-1, 0, 1)),
    allow_source     TEXT    NOT NULL DEFAULT '',  -- api | send_result（最后是谁写入的）
    allow_checked_at INTEGER NOT NULL DEFAULT 0,   -- 最近一次判定时间，用于 TTL
    last_error_code  TEXT    NOT NULL DEFAULT '',  -- 最近一次主动发送的业务码

    -- 仅群：接收模式（all / only_mention / mention_and_context / 空串）
    recv_msg_setting TEXT    NOT NULL DEFAULT '',
    last_seen        INTEGER NOT NULL DEFAULT 0,   -- 最近收到该目标相关事件的时间
    created_at       INTEGER NOT NULL
);

-- 推送 token（对外鉴权）
CREATE TABLE IF NOT EXISTS push_tokens (
    id          INTEGER PRIMARY KEY,
    token_hash  BLOB    NOT NULL UNIQUE,  -- sha256(raw token)
    token_hint  TEXT    NOT NULL,         -- 前 6 位，日志展示用
    target_id   INTEGER NOT NULL REFERENCES targets(id) ON DELETE CASCADE,
    name        TEXT    NOT NULL DEFAULT '',
    created_at  INTEGER NOT NULL,
    revoked_at  INTEGER                   -- NULL 表示有效
);

-- 事件去重
CREATE TABLE IF NOT EXISTS event_dedup (
    key      TEXT    PRIMARY KEY,
    seen_at  INTEGER NOT NULL
);

-- 推送投递记录（所有入站推送都留档，含失败与跳过）
CREATE TABLE IF NOT EXISTS deliveries (
    id            INTEGER PRIMARY KEY,
    req_id        TEXT    NOT NULL UNIQUE,   -- 对外可查询的请求 ID
    token_id      INTEGER,
    target_id     INTEGER,
    source_format TEXT    NOT NULL,          -- native | telegram | discord
    msg_type      INTEGER NOT NULL,
    status        TEXT    NOT NULL           -- queued | sending | ok | failed | skipped_disabled
                  CHECK (status IN ('queued','sending','ok','failed','skipped_disabled')),
    attempts      INTEGER NOT NULL DEFAULT 0,
    fallback      INTEGER NOT NULL DEFAULT 0, -- 是否发生过 markdown/card → text 降级
    qq_code       TEXT    NOT NULL DEFAULT '',-- QQ 业务错误码
    error         TEXT    NOT NULL DEFAULT '',-- 错误摘要（脱敏）
    payload       BLOB,                      -- 原始请求体（可能被截断）
    payload_bytes INTEGER NOT NULL DEFAULT 0, -- 原始大小
    truncated     INTEGER NOT NULL DEFAULT 0, -- 是否截断存储
    created_at    INTEGER NOT NULL,
    finished_at   INTEGER NOT NULL DEFAULT 0
);

CREATE INDEX IF NOT EXISTS idx_deliveries_created ON deliveries(created_at);
CREATE INDEX IF NOT EXISTS idx_deliveries_status  ON deliveries(status);
CREATE INDEX IF NOT EXISTS idx_deliveries_target  ON deliveries(target_id);

-- 运行时设置（如自动初始化版本标记）
CREATE TABLE IF NOT EXISTS settings (
    key        TEXT    PRIMARY KEY,
    value      TEXT    NOT NULL,
    updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_dedup_seen     ON event_dedup(seen_at);
CREATE INDEX IF NOT EXISTS idx_tokens_target  ON push_tokens(target_id);
```

说明：

- `targets` **不存**「群是否开启全量接收」这类**事件推断**状态位——接收模式改为从 `bot_state` 的 `recv_msg_setting` 权威查询（见 §8.3）。
- **不存 `push_enabled` 布尔开关**：它既可能过期，也没有对应事件。
- 改为记录**主动推送权限的三态** `allow_proactive`（`-1` 未知 / `0` 关闭 / `1` 开启），并记录 `allow_source`（`api` 或 `send_result`）与 `allow_checked_at`（用于 TTL 缓存）。
- **`-1 未知` 的语义是「未确认开启」，不是「已关闭」**：
  - 首次推送时先查接口，查不到（接口不可用）则**仍然尝试发送**，用 `40034105` 学习真实状态；
  - 绝不能因为「未知」就直接放弃，否则在接口无权限（如群 `11253`）时会导致永久无法推送。
- **恢复与刷新**：`/doctor` 与 `/addr create` 都强制刷新一次接口状态；普通推送按 TTL 复用缓存。
- 需要准确判断通道可用性时使用 `/doctor`（见 §11.1）。

---

## 7. 对外 HTTP 接口

### 7.1 推送入口

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/h/{token}` | native 格式（默认） |
| POST | `/h/{token}/telegram` | telegram 格式（v0 返回 `501`） |
| POST | `/h/{token}/discord` | discord 格式（v0 返回 `501`） |
| POST | `/qq/events` | QQ 平台事件回调（常驻） |

**路径参数**：

- `{token}`：`[A-Za-z0-9_-]{16,64}`，大小写敏感，**路径参数而非 query**。
- `{format}`：`telegram` / `discord`，大小写不敏感，末尾 `/` 兼容。

**响应**：

| 情况 | HTTP | body |
|---|---|---|
| 已受理（进入队列） | `202` | `{"ok":true,"req_id":"...","status":"queued"}` |
| 同步发送成功 | `200` | `{"ok":true,"req_id":"...","delivered":true}` |
| token 无效 | `404` | `{"ok":false,"error":"invalid_token"}` |
| payload 非法（无法解析） | `400` | `{"ok":false,"error":"...","req_id":"..."}` |
| 格式未实现 | `501` | `{"ok":false,"error":"format_not_implemented"}` |
| 目标未开启主动推送 / 发送失败 | **仍为 `200` 或 `202`** | `{"ok":true,"delivered":false,"reason":"push_disabled","req_id":"..."}` |

> **为什么业务失败不返回 4xx/5xx**：
>
> - **Telegram webhook** 要求快速返回 `2xx`，否则会把同一条 update 反复重投；
> - **Discord webhook** 语义是成功返回 `204`，多数调用方只判断 `2xx`；
> - **Alertmanager / GitHub Actions / Grafana** 等把非 `2xx` 视为失败并按策略重试。
>
> 若我们对「目标关闭主动推送」返回 `409`，上游很可能**无限重试一个永远不会成功的请求**。
> 因此：**HTTP 状态只表达"是否收到并受理"，投递成败由 `delivered` 字段 + 可查询的投递记录表达。**

### 7.2 投递状态查询

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/status/{req_id}` | 查询单条投递的最终状态（需与推送使用同一个 token） |
| GET | `/h/{token}/recent?n=20` | 查询该 token 最近的投递记录 |

响应示例：

```json
{
  "req_id": "7f3a2c91",
  "status": "failed",
  "attempts": 1,
  "qq_code": "40034105",
  "reason": "push_disabled",
  "created_at": "2026-12-08T01:35:40+08:00",
  "finished_at": "2026-12-08T01:35:41+08:00"
}
```

>`status` 取值：`queued` / `sending` / `ok` / `failed` / `skipped_disabled`。

### 7.3 native 请求体

字段与 QQ 官方发消息接口对齐：

```jsonc
{
  "msg_type": 2,                                   // 可选：0 | 2 | 8；省略则自动推断
  "content": "纯文本内容",                          // msg_type=0
  "markdown": { "content": "## 标题\n正文" },       // msg_type=2
  "card": { "type": "tuwen", "content": { ... } }  // msg_type=8；type 可省略（默认 tuwen）
}
```

**校验规则**（与官方一致）：

| 规则 | 行为 |
|---|---|
| 三个内容字段全空 | `400 empty_payload` |
| 同时提供多个内容字段 | `400 conflicting_content` |
| 省略 `msg_type` | 按字段推断：有 `card`→8，有 `markdown`→2，有 `content`→0 |
| `msg_type=8` | v0 返回 `501 card_not_implemented` |

### 7.4 MCP（Streamable HTTP）

| 方法 | 路径 | 作用 | 鉴权 |
|---|---|---|---|
| POST | `/mcp` | 全局管理：目标 / 地址 / 全局日志 / 发送 | `Authorization: Bearer <MCP_TOKEN>`；未配置时 `503` |
| POST | `/h/{token}/mcp` | 单地址：发送 + 本地址日志 | URL 中的推送 token（撤销立即 `404`） |
| OPTIONS | 同上 | CORS 预检 | 同源或 `MCP_ALLOWED_ORIGINS` 白名单 |
| GET / DELETE | 同上 | `405`（不提供 SSE 长连接与 session） | — |

**协议**：同时支持现代 `2026-07-28`（无握手、每请求 `_meta`）与旧版 `2025-11-25/2025-06-18/2025-03-26`（`initialize` 握手）。逐请求判定：版本属于 2025 系列 → 旧版；`2026-07-28` 或 `server/discover` → 现代；无版本 → 旧版兜底。

**工具**：

- 单地址：`send_message`、`list_deliveries`、`get_delivery`、`get_address`
- 全局：`send_message`、`list_targets`、`list_tokens`、`create_token`、`revoke_token`、`list_deliveries`、`get_delivery`

**关键约束**：

- `send_message` 的 `text` / `markdown` / `card` 三选一；服务端转回 native JSON 后仍走 `push.ParseNative`，再经 `ingest.Submit` 落库入队。
- 投递仍是异步队列；工具返回 `req_id`，可用 `get_delivery` 轮询或 `wait_seconds` 等待。
- `create_token` / `revoke_token` 必须先预览、再 `confirm=true`（对齐 D34）。
- 用法注入在 `initialize` / `server/discover` 的 `instructions` 与每个 tool 的 description/schema 中；**不单独写 Agent 文档**。
- 单地址 MCP 只按 `token_id` 过滤日志；跨 token 查询返回 not found。

---

## 8. QQ 事件接入

### 8.1 双来源

| 模式 | `/qq/events` | WS 守护线程 | 平台后台填写回调 URL | 实际投递渠道 |
|---|---|---|---|---|
| `EVENT_MODE=webhook` | ✅ 处理 | ❌ 不启动 | **需要** | webhook |
| `EVENT_MODE=websocket` | ✅ 常驻 | ✅ 启动 | 不需要 | WS |
| **双通道**（`websocket` + 填回调） | ✅ 处理 | ✅ 启动 | 填写 | **webhook（实测平台只走 webhook，WS 保持连接但空闲、无重复事件）** |

> **实测结论**（2026-12-08）：
> 1. 配置回调地址后，平台**只通过 webhook 投递**；WS 保持心跳但不再送业务事件，也无双推。
> 2. **webhook 不可达时，平台不会自动回退到 WS**（关闭隧道后 WS 仍在线，但一条事件都没收到，用户侧无响应）。
>
> 因此「双通道」**不是自动故障切换**，只是保留了「手动快速回退」的可能：隧道故障时需在管理台**删掉回调地址**，平台才会恢复 WS 投递。
>
> **可靠性差异（实测）**：
> - **WebSocket 有 Resume 补发**（断线重连后补发遗漏事件）；
> - **Webhook 无重试/补发**（投递失败即丢失），因此更适合链路稳定的公网部署。
>
> **重要边界**：入站通道（WS/Webhook）只承载**用户管理交互**（命令、按钮、openid 采集）。
> 第三方通知走 `/h/{token}` 出站到 QQ OpenAPI，**与入站通道无关** —— 入站故障不会中断通知投递（除非腾讯 API 本身不可用）。

设计决策：

- **Webhook handler 无条件常驻**，不按 `EVENT_MODE` 过滤业务逻辑。用户若在内网部署且选了 WS 模式，可能仍误在平台后台填了回调地址，此时 handler 照常接收；**是否重复处理由去重层兜底**。
- WS 模式是否启动仅由配置决定，不影响 webhook。
- 不提供 `both` 模式。两路同时有效时会依靠去重避免重复执行。

> **待实测项**：平台后台启用 webhook 模式后，已建立的 WS 连接是否仍能收事件。若双推，去重可保证只处理一次；若断 WS，则自动重连即可。结论写入 README 的兼容性矩阵。

### 8.2 Webhook handler

```
1. 读取 raw body（验签必须基于原始字节）
2. 解析 payload：{"id","op","d","s","t"}
3. op == 13（回调地址验证）：
     seed = APP_SECRET 重复直到 >=32 字节，取前 32 字节
     生成 ed25519 私钥，对 (event_ts + plain_token) 签名
     返回 {"plain_token","signature"}
4. op == 0（事件推送）：
     验证 X-Signature-Ed25519 = sign(X-Signature-Timestamp + rawBody)
     密钥来源：APP_SECRET（与官方 SDK 一致）
     立即回 ACK：{"op":12,"d":0}（d=1 表示处理失败，平台会重推）
     异步 router.Handle(t, d)
5. 其他 op：返回 200，不处理
```

要点：

- **先 ACK 后处理**，避免平台超时重推。
- 验签失败返回 `403`。

### 8.3 事件分发

事件总线只按事件名 `t` 分发，**不维护任何「模式状态位」**。

| 事件 | Intent | 处理 |
|---|---|---|
| `GROUP_ADD_ROBOT` | `1<<25` | ensureTarget(group, d.group_openid) |
| `GROUP_DEL_ROBOT` | `1<<25` | 标记目标失效 |
| `GROUP_MSG_RECEIVE` | `1<<25` | `last_push_ok = 1`（仅提示） |
| `GROUP_MSG_REJECT` | `1<<25` | `last_push_ok = 0`（仅提示，不阻断发送） |
| `GROUP_AT_MESSAGE_CREATE` | `1<<25` | 命令处理 |
| `GROUP_MESSAGE_CREATE` | `1<<25` | 全量模式消息，判定 @ 后命令处理 |
| `FRIEND_ADD` | `1<<25` | ensureTarget(user, d.openid) |
| `FRIEND_DEL` | `1<<25` | 标记目标失效 |
| `C2C_MSG_RECEIVE` | `1<<25` | `last_push_ok = 1`（仅提示） |
| `C2C_MSG_REJECT` | `1<<25` | `last_push_ok = 0`（仅提示，不阻断发送） |
| `C2C_MESSAGE_CREATE` | `1<<25` | 命令处理 |
| 其他 | — | `DEBUG` 记录后忽略 |

**目标展示名**：事件里没有群名称，单聊昵称也可能变化。因此首次采集到目标时，异步调用 `GET /v2/users/{openid}/info`（`username`）或 `GET /v2/groups/{group_openid}/info`（`group_name`）写入 `targets.display_name`；每个目标每进程最多尝试一次，失败不阻塞事件。`/doctor` 会再次拉取并刷新。群信息接口为 30 QPM，非白名单机器人可能返回 `11253`，此时保留已有名称。事件中的昵称只作为新建目标的临时兜底，**不得覆盖已拉取到的名称**。

**关于 `*_MSG_RECEIVE` / `*_MSG_REJECT`**：

这两个事件是「用户/群管理员是否允许机器人主动推送」的开关，**与群是否开启全量消息接收无关**，文档中也没有查询全量模式状态的字段。因此：

- 不维护 `full_mode` 状态；
- 接收模式从「收到哪种事件」自然推断，不影响分发逻辑；
- **实测补充**：群接收模式可通过 `GET /v2/groups/{openid}/bot_state` 的 `recv_msg_setting` 权威查询（`all` / `only_mention` / `mention_and_context`），但仅用于 `/doctor` 展示与排障，**事件分发仍不依赖该状态**。
- 这两个事件只是**被动观测**，记录为 `last_push_ok`，**不阻断任何发送**。

**实测修正（2026-12-08）**：即使分别切换私聊与群的开关，**这四个事件一条都没有下发**。因此：

- `last_push_ok` **只能由实际发送结果更新**，不能依赖事件；
- 通道可用性必须通过 `/doctor` 的真实探针判断；
- 开发者账号关闭开关后主动消息**仍能发送成功**（疑似豁免），验收需用普通账号。

**为什么不记录 `push_enabled`**：

1. QQ 没有查询该开关的接口；
2. 机器人离线期间，用户/群主可能切换开关，事件根本收不到；
3. 开关状态也会因用户重新加好友、群主重新设置而变化。

因此任何持久化开关状态都会**过期**。正确做法是**发一条真实探针来验证**，即 `/doctor` 命令（§11.1）。

### 8.4 群消息归一化

两条群消息事件的 `content` 语义不同：

| 事件 | content 形态 | 处理 |
|---|---|---|
| `GROUP_AT_MESSAGE_CREATE` | 已剥离 `@机器人` 前缀 | 直接 `TrimSpace` |
| `GROUP_MESSAGE_CREATE` | 含 `<@member_openid>` 与 `<@all>` | 正则剥离后 `TrimSpace` |

```go
var reMention = regexp.MustCompile(`<@!?[^>]+>`)
func cleanContent(s string) string {
    return strings.TrimSpace(reMention.ReplaceAllString(s, ""))
}
```

**是否 @ 机器人**：

```go
func isAtMe(eventName string, d GroupMsg) bool {
    if eventName == "GROUP_AT_MESSAGE_CREATE" {
        return true
    }
    for _, m := range d.Mentions {
        if m.IsYou {
            return true
        }
    }
    return false
}
```

**实机补充（2026-12-08 实测，详见 `docs/VERIFIED.md`）**：

1. `GROUP_AT_MESSAGE_CREATE` 的 `content` 去掉 @ 前缀后**残留一个前导空格**（如 `" 仅at模式群聊消息"`），必须 `TrimSpace`。
2. 全量模式下，**@机器人 的消息走 `GROUP_MESSAGE_CREATE`**，不会走 `GROUP_AT_MESSAGE_CREATE`，所以两条事件都必须监听。
3. 机器人的 `id`（如 `17965295349143926264`）与 `member_openid`（如 `7808576A...`）**不同**，`<@...>` 中出现的是 `member_openid`。因此**判断「@的是我」只能看 `mentions[].is_you`**，不能用 id 比对。
4. 非 @ 的全量消息**完全没有 `mentions` 字段**，解析必须容忍缺失（`nil`）。
5. 群事件同时带 `group_id` 与 `group_openid`，值相同，统一用 `group_openid`。

### 8.5 WebSocket 守护线程

| 阶段 | 行为 |
|---|---|
| 建连 | `GET /gateway` 获取 wss 地址 |
| 鉴权 | `op=2 Identify`，`token="QQBot {access_token}"`，`intents=1<<25`，`shard=[0,1]` |
| 心跳 | 收到 `op=10 Hello` 后按 `heartbeat_interval` 发送 `op=1`，带最新 `s` |
| 恢复 | 断线后用 `session_id + seq` 发 `op=6 Resume` |
| 重连 | 指数退避，上限 60s；`op=7` 重连、`op=9` 重新 Identify |
| 事件 | 收到 `op=0` 后 `router.Handle(t, d)` |

WS 断线期间可能漏事件，恢复靠 Resume 补发；Webhook 侧则由平台重推，去重层同时覆盖两种情况。

### 8.6 去重

```go
func dedupKey(t string, d json.RawMessage) string {
    // 优先事件 id；无 id 的事件用类型 + 关键字段 + 时间戳
}
```

- 全局唯一（不分来源），保证 WS 与 Webhook 双推时只处理一次；
- TTL 10 分钟，后台定时清理；
- 命中去重记 `DEBUG`，不计为错误。

**实测修正**：QQ 的事件 `id` 本身已是 `TYPE:hash` 形式（如 `GROUP_AT_MESSAGE_CREATE:jftmp...`），
与 `d.id`（消息 id，`ROBOT1.0_...`）是两个不同的值。因此：

- 去重键**直接使用顶层 `id`**，不要再用事件名拼接；
- 消息 id（`d.id`）只用于被动回复（`msg_id`）与撤回，不用于事件去重；
- 无 `id` 的事件（如 `READY`）退化为「事件名 + 原始帧哈希」。

---

## 9. 发送链路

### 9.1 唯一入口

```go
type Kind int
const (
    KindText Kind = iota
    KindMarkdown
    KindCard
)

type Message struct {
    Kind     Kind
    Content  string   // KindText
    Markdown string   // KindMarkdown
    Card     *Card    // KindCard
}

type Passive struct {
    MsgID  string
    MsgSeq int
}

type SendRequest struct {
    ReqID   string
    Channel Channel   // {Type: user|group, OpenID}
    Message Message
    Passive *Passive  // nil = 主动消息
}

func (s *Sender) Send(ctx context.Context, req SendRequest) (*SendResult, error)
```

**两条链路唯一差别是 `Passive` 字段。**

| 链路 | Channel 来源 | Passive |
|---|---|---|
| 命令响应 | 事件中的发送者/群 | 非空（`d.id`） |
| 外部推送 | 推送地址所属的 target | `nil` |

### 9.2 接收、排队与发送

**入站请求不阻塞投递**：

```
POST /h/{token}[/format]
  1) 校验 token、解析 payload（失败 → 400）
  2) 生成 req_id，写入 deliveries(status=queued, payload=原始请求体)
  3) 立即返回 202 {"req_id": "...", "status": "queued"}
  4) 交给发送 worker 异步处理
```

**worker 处理单条投递**：

```
取出一条 queued
  → status=sending
  → 【主动消息预检】
      1) 缓存有效（now - allow_checked_at < PUSH_PRECHECK_TTL）→ 直接用
      2) 否则查接口
           user : /v2/users/{openid}/info     → allow_proactive_msg
           group: /v2/groups/{openid}/bot_state → allow_proactive_msg / recv_msg_setting
         成功写入缓存；失败保持 -1 并继续（不跳过）

      allow_proactive == 0
        → status=skipped_disabled，QQ 侧零消息、不发错误报告
        → 记录 qq 侧原因为 push_disabled

      allow_proactive == 1 或 -1
        → 调发送接口
           成功 → allow=1，status=ok
           40034105 → allow=0，status=failed(reason=push_disabled)，不发错误报告
           其他失败 → 按下方降级链处理，最终 status=ok / failed
```

**降级链**（发送阶段）：

```
发送 Message（msg_type 按 Kind 映射 0 / 2 / 8）
  ├─ 成功 → 记录 fallback=0，status=ok
  └─ 失败
       ├─ Kind == Card → 转为 Markdown 重发
       │     ├─ 成功 → fallback=1，status=ok
       │     └─ 失败 → flatten 为 Text，重发
       │           ├─ 成功 → fallback=1，status=ok
       │           └─ 失败 → 进入错误报告
       ├─ Kind == Markdown → flatten 为 Text，重发
       │     ├─ 成功 → fallback=1，status=ok
       │     └─ 失败 → 进入错误报告
       └─ 错误报告：发送固定文案（含 ReqID）
             ├─ 成功 → status=failed（保留原始错误）
             └─ 失败 → 仅记日志，status=failed
```

**关键区分**：只有 `40034105` 会把 `allow_proactive` 置为 `0`。其他失败（网络、限流、内容违规、长度超限）**不改变**权限状态。

**预检不可靠，必须保留兜底**：`allow_proactive_msg` 的查询结果与真实投递之间**可能存在同步延迟**（实测出现过接口 `true` 与实际拒绝不一致，见 `VERIFIED.md` 第 56/57 项）。因此：

- 预检 `1` 只表示「可以尝试」，不能保证成功；
- 预检 `0` 才跳过；
- 预检失败或 `-1` 一律照常发送；
- 任何情况下都要处理 `40034105` 并据此熔断。

**为什么必须缓存**：状态接口有限流——`/v2/users/{openid}/info` 为 **10 QPS**，`/v2/groups/{openid}/bot_state` 仅 **30 QPM**。若每次推送都查，群推送会在 30 条/分钟处撞上状态接口限额。默认 TTL 60 秒。

**开发者豁免（仅记录，不做代码特判）**：开发者本人的私聊存在豁免——`allow_proactive_msg` 为 `false` 时实际仍可发送（见 `VERIFIED.md` 第 51 项）。代码**不为该情况做任何特殊分支**，统一按「开关为 `false` 即跳过」处理；受影响时可用 `PUSH_PRECHECK=false` 关闭预检。产品的语义是：**想收通知就打开开关，不区分身份**。

**为什么异步**：QQ 发送耗时 500～900ms，且受 `20 条/分钟/关系` 的频控约束。同步返回会让上游超时重试，反而加剧重复投递。异步还能保证**每一条入站消息都先落库留档**。

**错误报告文案**：

```
⚠️ 消息推送失败
日志ID: {req_id}
请将日志ID提供给管理员排查
```

> **注意**：若首次失败为 `40034105`（目标关闭了主动消息），错误报告本身也是主动消息，**必然同样失败**。此时按流程仅记 `ERROR` 日志，不再尝试其他通知——用户只能通过 `/doctor`（被动回复）获得诊断。

**错误报告冷却**（防止目标长期失效时刷屏）：

- 同一 target 在 `60s` 内最多发送一条错误报告；
- 冷却状态用内存 `map[int64]time.Time`，单实例无需持久化。

**状态回写**：发送结束后更新 `allow_proactive` / `allow_source` / `allow_checked_at` / `last_error_code`。这些字段既用于展示，也作为后续预检的缓存依据；但**缓存永远不是最终判据**，真实发送结果可以随时覆盖它。

### 9.3 频控

| 场景 | 限制 | 实现 |
|---|---|---|
| 主动单聊 | 每用户 20 条/分钟；Bot 维度 5 QPS（未认证） | 令牌桶 `20/min per user` + `5/s per bot` |
| 主动群聊 | 每群 20 条/分钟；Bot 维度 30 条/分钟（未认证） | 令牌桶 `20/min per group` + `30/min per bot` |
| 被动回复 | 不占主动额度，仅受接口 100 QPS | 不额外限制 |
| 接口层 | 100 QPS/接口 | 全局桶 |

超限时主动发送 `Wait` 阻塞排队，而非立刻失败；等待超时则返回 `429`。

### 9.4 access_token 管理

| 项 | 处理 |
|---|---|
| 获取 | `POST https://api.bot.qq.com/app/getAppAccessToken`，body `{appId, clientSecret}` |
| 有效期 | 响应 `expires_in`（通常 7200 秒） |
| 刷新 | 到期前 60 秒后台刷新 |
| 请求头 | `Authorization: QQBot {access_token}` |
| 业务错误 | HTTP 200 + 响应体 `code` 非 0 即失败，必须看 `code` |
| **启动自检** | `GET /users/@me` 获取机器人身份（`id` / `username`），成功即凭证有效；失败则启动直接退出 |

**启动自检说明**：

- 只拿到 `access_token` 不能证明凭证可用（错误凭证也可能返回 token）。
- 用 `/users/@me` 验证能拿到机器人身份，才说明 **AppID + AppSecret 有效且可调用 OpenAPI**。
- `qpush serve` 启动时执行该检查，失败则退出并给出明确原因，避免带病运行到第一次推送才暴露问题。
- `qpush auth` 手动执行同一检查，并打印机器人名称与 ID。
- 该接口**不返回 `bot` 字段**，因此不对其做判据；仅当字段存在且为 `false` 时给出提示。

---

## 10. 消息格式

### 10.1 v0 支持

| 格式 | msg_type | 状态 |
|---|---|---|
| 纯文本 | 0 | ✅ |
| Markdown | 2 | ✅ |
| 图文卡片（`tuwen`） | 8 | ✅ 支持；失败自动降级为纯文本 |

**Markdown 语法限制**：官方文档列出的支持范围是标题、粗体、斜体、删除线、链接、图片、有序/无序列表、引用、分割线。
**实测客户端支持表格**（文档未更新），因此命令回复中的统计类内容使用「标题 + 表格」呈现。

**回复格式策略**：

- 单行确认（如 `/addr revoke` 结果、`/test` 结果）用 **纯文本**；
- 多行结构化回复（`/help`、`/doctor`、`/stats`、`/addr list`、`/msg`）用 **Markdown**（含表格）；
- 判定方式：文本中实际出现 `##` / `**` / 行首 `- ` / 表格分隔行时才使用 `msg_type=2`；
- Markdown 发送失败时，`Sender` 会自动铺平为纯文本重发（表格会退化为行文本）。

### 10.2 flatten 规则（降级用）

**Markdown → 纯文本**

| 元素 | 转换 |
|---|---|
| `#` / `##` 标题 | 保留文字，去掉标记 |
| `**bold**` / `__bold__` / `_italic_` / `*italic*` / `~~del~~` | 去掉标记 |
| `[text](url)` | `text (url)` |
| `![alt](url)` | `[图片] alt (url)` |
| 行内代码 / 代码块 | 去掉反引号与围栏 |
| 列表、引用、分割线 | 保留 |

**Card → 纯文本**：`title` + `description` + `url` 逐行拼接。

**卡片字段校验**（发送前本地校验，避免无谓调用）：

| 字段 | 限制 |
|---|---|
| `title` | 1–50 字符 |
| `description` | 1–200 字符 |
| `url` | 必须 `https://`，≤1024 字符 |
| `pic_url` | 必须 `https://`，≤1024 字符 |

**卡片失败降级**：实测当图片地址无效时，QQ 返回 `40034141`（图片转存失败），我们先把卡片转为 Markdown 重发（保留标题、描述、链接与 `#0 #0` 图片），仍失败才铺平为纯文本。

### 10.3 长度处理

- flatten 后仍超长（QQ 返回长度超限）→ 截断并追加 `…`；
- 不做自动分条（主动消息分条会成倍消耗额度）。

---

## 11. 命令菜单

通过 QQ 消息事件中的 `d.id` **被动回复**，不占用主动消息额度。

| 命令 | 场景 | 行为 |
|---|---|---|
| `/addr create <别名>` | 单聊 / 群 @ | 为当前通道创建推送地址，返回推送 URL；含地址的消息 **1 分钟后自动撤回**（平台上限 2 分钟） |
| `/addr list [页码]` | 单聊 / 群 @ | 分页列出该通道下的推送地址（每页 8 条） |
| `/addr revoke <别名>` | 单聊 / 群 @ | 撤销推送地址 |
| `/test` | 单聊 / 群 @ | 主动推送一条图文卡片测试消息（失败自动降级为纯文本） |
| `/doctor` | 单聊 / 群 @ | 通道自检：查接口 → 必要时探针 → 回报状态与建议 |
| `/stats` | 单聊 / 群 @ | 今日发送量、最近推送结果、最近错误 |
| `/msg list [页码]` | 单聊 / 群 @ | 分页查看投递记录（含失败与跳过） |
| `/msg show <req_id 或前缀>` | 单聊 / 群 @ | 查看单条投递详情；支持 ≥4 位十六进制前缀 |
| `/help` | 单聊 / 群 @ | 命令入口 |
| `/guide` | 单聊 / 群 @ | 使用说明：群内操作方式与外部推送 payload 示例 |

要点：

- 群内必须 @机器人才会收到事件（非全量模式）；全量模式下用 `mentions.is_you` 判定；
- **仅 `/addr create` 与 `/addr revoke` 需要群管理员权限**（`author.member_role` 为 `owner` / `admin`）；其余查询类命令对全体成员开放；
- **危险操作需二次确认**：`/addr create` 与 `/addr revoke` 首次调用只返回确认提示，必须再点「确认创建 / 确认撤销」（内部以 `--yes` 标记）才真正执行；按钮触发的撤销额外使用客户端原生 Modal；
- 单聊命令天然只作用于本人通道；
- **可点击指令**：`/msg list` 的每条记录渲染为可点击标签。两种标签的差异是 **QQ 的产品设计，不是实现缺陷**：
  - 群聊用 `<qqbot-cmd-input>`：点击后**插入输入框**、需用户手动发送，因此平台提供 `show`，标签可只显示短 ID（发送前用户仍能看到完整命令）；
  - 私聊用 `<qqbot-cmd-enter>`：点击**直接发送**，因此平台只提供 `text`，让用户先看清要执行什么；
  - 结论：**不统一两端标签**。
- **`req_id` 支持前缀匹配**：`/msg show abcd1234`，可短至 4 位；命中多条时提示输入更长前缀；
- **平台可能自动添加 `@发送者` 前缀**（实测，但成因未完全隔离）：观察到回复 `GROUP_AT_MESSAGE_CREATE`（仅@群、机器人为普通成员）时纯文本回复带 `@发送者`；回复 `GROUP_MESSAGE_CREATE`（全量群、机器人为管理员）时不带；**Markdown 回复观察不到前缀**。由于「事件类型」与「机器人角色」同时变化，无法确定是哪一个因素导致，见 `VERIFIED.md` 第 64 项与待测项。这是平台行为，不是本程序拼接的。
- **本程序可自行控制 @**：群聊回复会在内容前插入 `<qqbot-at-user id="member_openid" />`（官方要求**仅 Markdown 消息**支持，旧的 `<@id>` 已弃用）。由 `COMMAND_REPLY_MENTION` 控制，默认开启；关闭后回复完全安静。
- 被动回复有效期：单聊 60 分钟 / 4 次，群聊 60 分钟 / 5 次，同一条消息的多次回复要递增 `msg_seq`；
- 同一 `msg_id + msg_seq` 重复发送会失败。

### 11.0 按钮互动

**流程**：

```
消息携带 keyboard（内联按钮）
  → 用户点击（回调按钮 action.type=1）
  → 平台推送 INTERACTION_CREATE（intent 1<<26）
  → 3 秒内 PUT /interactions/{interaction_id} {"code":0}（否则客户端一直 loading）
  → 用该 interaction_id 作为 event_id 发被动消息，展示查询结果
```

**实现要点**：

| 项 | 说明 |
|---|---|
| 事件体 | `d.id` 即 `interaction_id`（**不带事件名前缀**）；`d.type=11` 为消息按钮 |
| 响应时限 | 3 秒；实现上**先回应、再处理业务** |
| 被动回复 | 发消息接口的 `event_id` 支持 `INTERACTION_CREATE`，用它与 `msg_id` 二选一 |
| **易错点** | `PUT /interactions/{id}` 用 `d.id`（纯 UUID）；发消息的 `event_id` 必须用**最外层事件 `id`**（带 `INTERACTION_CREATE:` 前缀）。混用会返回 `40034025 请求参数event_id无效` |
| 权限 | **按按钮区分**：创建/撤销推送地址类按钮在群聊用 `permission.type=1`（管理员）；查询类按钮用 `2`（所有人）；私聊统一 `2` |
| 限制 | 按钮文案 ≤10 字符；键盘上限 **5 行 × 5 列**（实测）；样式 0/1/3/4；`group_id` 使同组按钮点后变灰；`action.modal` 提供原生二次确认 |

**当前挂载按钮的命令**：

| 命令 | 按钮 |
|---|---|
| `/help` | 创建地址 / 地址列表 / 最近投递 / 今日统计 / 通道自检 / 使用说明 |
| `/addr list` | 每页 8 个地址（撤销按钮：红字 + 同组 + Modal）+ 新建 / 翻页 / 菜单 |
| `/msg list` | 每页 8 条记录 + 翻页 / 菜单 |
| `/msg show` | 刷新 / 返回列表 / 菜单 |
| `/doctor` | 测试主动推送 / 刷新 / 使用说明 / 菜单 |
| `/stats` | 最近投递 / 刷新 / 菜单 |
| `/test` | 再次测试 / 通道自检 / 菜单 |
| `/guide` | 创建推送地址 / 返回菜单 |

**按钮规范**：

- 样式：主操作 `4`（蓝底白字）、普通 `1`（蓝线框）、导航 `0`（灰线框）、破坏性 `3`（白底红字）；
- 列表每页 8 条（2 列 × 4 行），最后一行固定为导航（含翻页）；
- 破坏性按钮同时使用 `group_id` 防连点、`action.modal` 做原生二次确认；
- 首页 / 地址列表 / 使用说明里的创建按钮同样带 Modal：别名在构建键盘时预生成并展示在弹窗中，确认后直接创建；
- 不设单独的「刷新」按钮：未分组的按钮可重复点击，再次触发即等同刷新；
- 手打命令无法携带 Modal，仍走服务端确认页。

### 11.0.1 自定义菜单与指令面板

由 `qpush setup` 一次性安装，**幂等**（通过 `remark=qpush-default` 识别并更新同一条面板，不会重复创建）。

| 场景 | 接口 | 配置 |
|---|---|---|
| 单聊底部菜单 | `PUT /v2/menu`（全局） | 5 项，`type=send_message`：帮助 / 推送地址 / 最近投递 / 通道自检 / 使用说明 |
| 群聊指令面板 | `POST /v2/panels` + `PUT /v2/panels/{id}` | 全局生效（`target_type=all`），5 条 `command`：/help /guide /addr list /msg list /doctor |

**限制与取舍**：

- 面板元素的 `name` 就是点击后**填入输入框的文本**（≤14 字符），所以只能放简短命令（如 `/msg list`）；
- `send_message` / `command` 都只是**填入输入框**，用户仍需手动发送（平台行为）；
- 真正的「免输入」路径是 `/help` 的**按钮菜单**（§11.0）：点击即执行并回到对话；
- 因此面板只放基础入口，复杂操作靠按钮。面板与菜单都是全局配置，对所有群/用户生效。

### 11.0.2 入群 / 加好友欢迎菜单

利用事件被动窗口，让用户**第一次接触就能看到按钮**：

| 事件 | 动作 | 回复方式 |
|---|---|---|
| `FRIEND_ADD` | 私聊发送欢迎语 + 按钮菜单 | `event_id` 被动回复（不占主动额度） |
| `GROUP_ADD_ROBOT` | 群内发送欢迎语 + 按钮菜单 | 同上 |

- 欢迎语说明「点按钮即可使用」与「/addr create 获取推送地址」；
- 群聊回复的按钮权限仍为管理员（`permission.type=1`）；
- 若被动回复失败（如平台限制），只记日志，不影响其他流程；
- **实测**（`VERIFIED.md` 第 78 项）：机器人重新入群后立即收到欢迎语与按钮，且该群**未开启主动推送**也能送达——印证 `event_id` 通道不受权限墙限制。

### 11.1 `/doctor` 通道自检

**目的**：判定目标当前的主动推送可用性与（群聊的）消息接收模式。

**实测发现存在权威查询接口**（详见 `docs/VERIFIED.md` §1.6）：

| 目标 | 接口 | 关键字段 |
|---|---|---|
| 用户 | `GET /v2/users/{openid}/info` | `allow_proactive_msg`、`username` |
| 群 | `GET /v2/groups/{openid}/bot_state` | `allow_proactive_msg`、`recv_msg_setting`、`member_role` |
| 群名称 | `GET /v2/groups/{openid}/info` | `group_name`（失败不影响自检，仅展示错误码） |

因此 `/doctor` **优先查接口**，不发消息、不消耗主动额度：

```
用户 @bot /doctor
  → 1) 查询状态接口
       user : allow_proactive_msg
       group: allow_proactive_msg + recv_msg_setting
  → 2) 接口不可用（11253 白名单限制 / 40184001 无好友关系 / 其他错误）
       → 退化为发送真实探针（主动消息）
  → 3) 用被动回复（Passive=d.id）报告结果
```

**优先级规则**：

1. 查询成功且 `allow_proactive_msg=true` → `allow_proactive=1`，直接更新缓存；
2. 查询成功且为 `false` → 状态 `blocked`，**不需要再发探针**；
3. 查询失败 → 发探针，按返回码判定（见下表）；
4. 探针本身受开关限制，失败时状态未知，保持原值并提示无法判定。

**探针文案**（仅在退化路径使用）：

```
【QPush 自检】这是一条连通性测试消息，可忽略。
时间：2026-12-08 14:32:10
通道：group:B2C3…
```

**状态映射表**：

| 判定来源 | 结果 | 状态 | 用户提示 |
|---|---|---|---|
| 查询接口 | `allow_proactive_msg=true` | `ok` | ✅ 自检通过 |
| 查询接口 | `allow_proactive_msg=false` | `blocked` | 主动推送已被关闭，请在资料卡开启 |
| 探针 | 发送成功 | `ok` | ✅ 自检通过 |
| 探针 | `40034105` | `blocked` | 主动推送被关闭（**单聊与群聊同码**，已实测） || 探针 | `40054013` 用户拒收 | `blocked` | 用户拒收消息 |
| 探针 | `304064` 订阅未授权 | `subscription_off` | 需先授权订阅消息 |
| 探针 | `40054004` 无好友关系 | `not_friend` | 需先添加好友 |
| 探针 | `40054003` / `40034101` 非群成员 | `not_in_group` | 机器人已被移出群 |
| 探针 | `40054002` 被禁言 | `muted` | 机器人在群内被禁言 |
| 探针 | `40034100` 频控 | `rate_limited` | 稍后重试（不改变状态） |
| 探针 | 其他 | `error` | 未知错误（不改变状态） |

### 11.2 状态机与恢复

`allow_proactive` 的三态与迁移条件：

| 当前状态 | 事件 | 新状态 |
|---|---|---|
| `-1` 未知 | 接口查询返回 `true` | `1`（`allow_source=api`） |
| `-1` 未知 | 接口查询返回 `false` | `0`（`allow_source=api`） |
| `-1` / `1` | 发送成功 | `1`（`allow_source=send_result`） |
| `-1` / `1` | 发送返回 `40034105` | `0`（`allow_source=send_result`） |
| `0` | `/doctor` 或 `/addr create` 查询返回 `true` | `1` |
| `0` | `/doctor` 查询返回 `false` | `0`（仅更新 `allow_checked_at`） |
| 任意 | 其他错误（限流、网络、内容） | **不改变** |

**`/addr create` 时刷新状态**：创建地址时调用一次状态查询接口，把 `allow_proactive_msg` 与（群聊的）`recv_msg_setting` 写入 `targets`，并在返回给用户的 URL 里附上当前权限状态提醒。

**`allow_proactive = 0` 期间的行为**：

- 外部推送不调用 QQ 发送接口，**QQ 侧不产生任何消息**；
- 不发送错误报告（必然同样失败）；
- 投递记录 `status=skipped_disabled`，可通过 `/msg list`、`/msg show`、`/status/{req_id}` 查询；
- 入站请求仍返回 `202`（业务失败不通过 HTTP 状态表达，见 §7.1）。

**恢复路径**：两条并行。

1. **自动**：`allow_proactive=0` 的目标在缓存过期（`PUSH_PRECHECK_TTL`，默认 60 秒）后，下一次推送会重新查询接口；若已恢复为 `true` 则直接发送成功（实测见 `VERIFIED.md` 第 61 项）。
2. **手动**：`/doctor` 或 `/addr create` 强制立即刷新，用于即时确认。

探针仅在接口不可用时才使用。

**可选：定时复检**（`PUSH_RECHECK_INTERVAL`，默认关闭）

- 设为 `24h` 等值时，对 `allow_proactive=0` 的目标每周期查一次接口，成功则自动恢复；
- 只查接口、不发消息，因此不消耗主动额度（若接口不可用则跳过，不发探针）；
- v0 默认关闭，保持「用户主动恢复」的确定性。

### 11.3 被动回复窗口的自检提醒

任何命令（`/addr create`、`/addr list`、`/stats` 等）的被动回复中，若该目标 `allow_proactive = 0`，**追加一行提醒**：

```
⚠️ 当前通道未开启主动推送，外部推送将不会送达。
   请在机器人资料页开启「允许主动发送」，或发送 /doctor 复查。
```

**节流**：同一目标 **10 分钟内最多提醒一次**（内存记录），避免每条回复都刷屏。

**为什么放在这里**：主动消息不可达时，被动回复是唯一能触达用户的通道。用户在跟机器人交互时顺手看到提醒，才会去执行 `/doctor`。

**`/stats` 展示调整**：

```
今日发送: 12/1000
主动推送状态: 已关闭（40034105，01:05 起）
最近成功: 14:20
如需恢复，请运行 /doctor
```


---

## 12. 日志设计

结构化日志（`log/slog`），每条日志尽量携带 `req_id`。

| 事件 | 级别 | 关键字段 |
|---|---|---|
| 收到事件 | INFO | `source`, `event`, `id` |
| 去重命中 | DEBUG | `key` |
| 命令处理 | INFO | `cmd`, `target` |
| token 查找失败 | WARN | `token_hint` |
| 发起发送 | INFO | `req_id`, `target`, `msg_type` |
| 收到入站推送 | INFO | `req_id`, `token_hint`, `format`, `bytes` |
| 投递状态流转 | INFO | `req_id`, `from`, `to`（queued→sending→ok/failed/skipped_disabled） |
| 发送成功 | INFO | `req_id`, `qq_msg_id`, `latency_ms` |
| 首次发送失败 | WARN | `req_id`, `qq_code` |
| **降级发生** | INFO | `req_id`, `from_kind`, `to_kind`, `qq_code` |
| 错误报告已发 | WARN | `req_id` |
| 错误报告也失败 | ERROR | `req_id`, `qq_code` |
| access_token 刷新 | DEBUG | `expires_in` |
| WS 断开 / 重连 / 恢复 | WARN / INFO | `code`, `session_id`, `seq` |

**脱敏**：不记录 `APP_SECRET`、`access_token`、完整 token；token 只记前 6 位。

---

## 13. 部署

### 13.1 前置条件

1. 在 [QQ 开放平台](https://q.qq.com/#/) 注册机器人，获得 `AppID` / `AppSecret`；
2. 机器人加为好友（单聊）或拉入群（群聊）；
3. webhook 模式需要公网 HTTPS 地址（端口 80/443/8080/8443）。

### 13.2 方式

```bash
# 1. 准备环境变量（生产不读 .env；systemd 用 EnvironmentFile）
export APP_ID=...
export APP_SECRET=...
export EVENT_MODE=websocket
export DB_PATH=./data/qpush.db
export PUBLIC_BASE_URL=https://push.example.com

# 2. 部署自检（可选）
./qpush check

# 3. 运行（自动建库、迁移、安装菜单/面板）
./qpush serve

# 可选：生成推送 token
./qpush token add --openid <group_openid> --type group --name alert
```

### 13.3 模式切换

| 场景 | 配置 | 平台操作 |
|---|---|---|
| 内网 / 无公网 | `EVENT_MODE=websocket` | 后台不填回调地址 |
| 公网部署 | `EVENT_MODE=webhook` | 后台填写 `https://域名/qq/events` |

---

## 14. 实施计划

| 阶段 | 内容 | 验收 |
|---|---|---|
| P0 | `access_token` + 启动自检 + `SendGroup(text)` | `qpush auth` 显示机器人身份；群里收到一条纯文本 |
| P1 | WS 守护 + 事件总线 + 去重 | @机器人 收到事件并入库 |
| P2 | `/h/{token}` + native `content` | 通过 URL 推送一条文本 |
| P3 | native `markdown` + 内部降级 | 正常 MD 成功；非法 MD 自动降级为纯文本 |
| P4 | 命令菜单（含 `/doctor`）、按钮互动、`qpush setup` 安装菜单/面板 | `/help` 按钮可用；面板与单聊菜单已安装 |
| P5 | Webhook handler（验签 + ACK） | 切到 webhook 模式事件正常 |
| P6 | 频控 + 错误报告 + 投递留档 + `40034105` 熔断 | 连发不超限；目标关闭推送后 `status=skipped_disabled` 且不再重试；`/doctor` 可恢复 |

---

## 15. 风险与待确认

| 项 | 说明 | 处理 |
|---|---|---|
| 主动消息开关 | 用户/群可关闭主动推送，且状态无法可靠持久化 | 不阻断发送；失败时错误报告 + `/doctor` 主动自检 |
| 群内 URL 拦截 | 群聊可能出现「不允许发送 URL」 | 降级为纯文本 |
| Markdown 权限 | 单聊/群聊免模板申请，频道需内邀 | v0 不做频道 |
| WS 与 Webhook 并存行为 | 平台是否双推未实测 | 去重兜底，README 记录结论 |
| 平台审核与封禁风险 | 纯转发机器人可能被判定滥用接口 | 定位为自用低频服务 |
| openid 获取 | 无法手工查询，必须从事件采集 | 命令创建流程 + 事件记录 |

---

## 16. 关键设计决策记录

| # | 决策 | 理由 |
|---|---|---|
| D1 | 不做频道推送 | 频道主动消息限制过严，且要求 WS 常在线 |
| D2 | 格式用路径参数 | 多数 webhook 提供方对 query string 支持不佳 |
| D3 | v0 只实现 native 格式 | 先打通链路，tg/dc 转换层留空 |
| D4 | 不暴露 `fallback_text` | 降级是内部能力，不增加对外的认知负担 |
| D5 | 降级只做一次（Markdown / 纯文本） | 避免链路复杂化；再失败发错误报告。卡片的额外一级见 D39 |
| D6 | 两条链路共用 Sender | 行为一致，减少实现与测试面积 |
| D7 | Webhook 常驻不过滤 | 防止模式切换误操作导致漏消息，去重层兜底 |
| D8 | 不维护群「全量模式」状态 | 平台无对应字段，且分发无需该状态 |
| D9 | `*_MSG_RECEIVE/REJECT` 只更新观测状态 | 语义是主动推送开关，与全量模式无关 |
| D10 | 单二进制 + 纯 Go SQLite | 无 CGO、部署简单 |
| D11 | 不持久化 `push_enabled`，改用 `/doctor` | 离线期间开关可能切换，持久状态必然过期；真实探针才可靠 |
| D12 | 观测状态只展示不阻断 | 避免过期状态误拦正常推送 |
| D13 | 启动时用 `GET /users/@me` 做凭证自检 | 仅拿到 token 不能证明凭证可用；拿到机器人身份才算真正连通 |
| D14 | 文档只作假设，实机响应为准 | 已实测发现多处不一致（Gateway 域名、`bot` 字段、心跳间隔）；所有接入点保留原始载荷 |
| D15 | 只信实际发送结果，不信开关状态 | 实测 `*_MSG_RECEIVE/REJECT` 不下发；开关状态只能靠真实发送或 `/doctor` 探针判断；开发者账号对开关豁免，不能用作验收样本 |
| D16 | `40034105` 触发权限熔断 | 目标关闭主动消息时反复重试毫无意义，且错误报告同样会失败；跳过发送并记录 `skipped_disabled`，用户可通过 `/msg list` 与 `/doctor` 自查 |
| D17 | `blocked` 只能由 `/doctor` 解除 | 进入 `blocked` 只凭 `40034105`，解除只凭 `/doctor` 的接口查询或探针；不做任何自动推断，避免误判 |
| D18 | `/doctor` 优先查状态接口，探针仅作兜底 | `users/info` 与 `groups/bot_state` 可直接返回 `allow_proactive_msg`，零额度零打扰；仅当接口不可用（如 `11253`）时才发真实探针 |
| D19 | 熔断按 `allow_proactive_msg` 判定，群聊同码 | 实测群与单聊均返回 `40034105`；开发者豁免仅限其本人私聊，不适用于群；`recv_msg_setting` 可为空串，解析需容忍 |
| D20 | 以 API 状态为准但需容错，UI 开关不可信 | UI 可能滞后；接口值也曾出现短暂不一致（01:33 返回 `true` 且发送成功，两分钟后 `false`）；管理员身份**不豁免**。因此接口值仅作预检缓存，最终判据永远是发送结果 |
| D21 | 推送前预检 + 状态缓存 TTL | 状态接口有限流（用户 10 QPS、群 **30 QPM**），必须缓存；`allow=0` 时 QQ 侧静默跳过 |
| D22 | 权限未知（`-1`）时照常发送 | 接口可能无权限（群 `11253`）或目标非好友（`40184001`）；把「未知」当关闭会导致永久不可推送 |
| D23 | HTTP 只表达「是否受理」，投递成败另行记录 | Telegram 要求快速 `2xx` 否则重投，Discord 以 `2xx`/`204` 为成功，Alertmanager 等以非 `2xx` 重试；因此统一返回 `202` + `req_id`，避免上游对永久性失败无限重试 |
| D24 | 所有入站推送先落库再处理 | 失败与跳过也必须可追溯；`deliveries` 保存原始载荷、状态、错误码、尝试次数，支持 `/msg list`、`/msg show`、`/status/{req_id}` |
| D25 | 开发者豁免只在文档标注 | 代码不为开发者身份做任何特殊分支，统一按开关判定；产品的语义是「想收通知就打开开关，不区分身份」 |
| D26 | 群内管理命令仅限群主 / 管理员 | 普通成员可 `@机器人 /addr create` 会造成通道被他人接管；单聊则天然只作用于本人 |
| D27 | 结构化回复用 Markdown 表格，短句用纯文本 | 客户端实测支持表格（官方文档未更新）；只在文本实际含标记时用 `msg_type=2`，失败由 Sender 自动降级 |
| D28 | @ 发送者由本程序显式实现，并可开关 | 平台自动加 @ 的行为不可控且不一致；改用 `<qqbot-at-user id="member_openid" />`（仅 Markdown），由 `COMMAND_REPLY_MENTION` 控制 |
| D29 | 列表项用可点击指令，且支持短 ID | 群聊不支持 cmd-enter，故群用 cmd-input、私聊用 cmd-enter；`req_id` 16 位不便输入，加入 ≥4 位前缀匹配（歧义时报错） |
| D30 | 群/私聊标签差异保持原样 | `cmd-input` 需手动发送故有 `show`（短 ID），`cmd-enter` 直接发送故只给 `text`（完整命令）；这是 QQ 有意的设计，不做统一 |
| D31 | 用键盘按钮 + 互动事件做主要交互 | 按钮回调可复用命令实现，群/私聊一致，且平台侧校验权限；`cmd-input` 仅作为列表项的轻量入口保留 |
| D32 | 面板只放基础入口，复杂交互走按钮 | 面板元素点击后只能填入输入框（需手动发送），且 name 限 14 字符；真正免输入的是按钮菜单 |
| D33 | 入群/加好友直接送按钮菜单 | 用 `event_id` 被动回复欢迎语 + 键盘，零主动额度消耗，且不受 `allow_proactive` 限制 |
| D34 | 地址操作二次确认，权限只覆盖 `/addr create` / `/addr revoke` | 创建/撤销推送地址是敏感操作，误点代价高；其余命令只读或低风险，不应被权限墙拦住 |
| D35 | 支持双通道并存，但**不宣称自动故障切换** | 实测：webhook 不可达时平台不会回退 WS；WS 仅保活，需手动删除回调地址才恢复投递。生产环境应优先保障 webhook 链路 |
| D36 | 含 token 的地址消息 1 分钟后撤回，任务落库 | 隐私：完整地址不应长期留在聊天记录；平台硬上限 2 分钟，留 1 分钟重试余量；用 `pending_recalls` + worker 而非内存定时器，进程重启后仍能在时限内补撤 |
| D37 | 按钮 UI 使用 5×5 + 分组 + 样式 + Modal | 实机验证四项均有效；Modal 让创建/撤销少一次消息往返，分组防连点，样式表达层级；手打命令仍走确认页 |
| D38 | Markdown 图片缺尺寸时自动补 `#0 #0` | QQ 只在 alt 带 `#宽px #高px` 时渲染图片，`#0` 表示按原图比例缩放；纯字符串处理，无需预下载图片，避免网络与 SSRF 风险 |
| D39 | 卡片失败先降 Markdown 再纯文本 | 图片转存失败时保留标题/描述/链接/图片的可读版本，Markdown 图片带 `#0 #0` 可自动缩放；仍失败才铺平为纯文本 |
| D40 | MCP 与 HTTP 共用 `ingest.Submit` | 两条入口只在协议层不同；解析、落库、入队、发送、降级、预检、熔断全部复用，避免行为漂移 |
| D41 | 单地址 MCP 以推送 token 为凭证 | 与 Webhook 地址同权；只能发往该目标、只能查该 token 的日志；撤销立即失效 |
| D42 | 管理型 MCP 默认关闭，用 `MCP_TOKEN` 开启 | 全局端点可创建/撤销凭证并向任意目标发送；不做 loopback 绕过（反向代理下 `RemoteAddr` 同样是 127.0.0.1） |
| D43 | MCP 同时支持现代与旧版协议 | 2026-07-28 已移除 initialize，但主流 Agent 客户端仍在旧版；逐请求判定，两套结果形态 |
| D44 | 仅用 `instructions` + tool schema 注入用法 | Agent 接入即用，不维护第二份文档；文档只面向运维 |
| D45 | 创建/撤销类 MCP 工具强制 `confirm` 两阶段 | 与 `/addr` 的二次确认一致；MCP 客户端通常不会替模型点确认，必须由工具自身保证无副作用预览 |
| D46 | 目标名称以 OpenAPI 为准，首次采集异步拉取、`/doctor` 刷新 | 群事件本身没有群名；`groups/.../info` 有 30 QPM 与 `11253` 限制，不能每条消息都查；事件昵称只作新目标兜底 |
| D47 | `get_address` 与 `list_tokens` 共用同一个 address 结构 | 两个工具面向同一实体，字段必须一致：`id/name/token_hint/status/created_at/revoked_at/target` |
| D48 | 生产配置只读环境变量，不自动加载 `.env` | 避免隐式搜索路径与权限问题；systemd `EnvironmentFile`、容器/PaaS 环境变量是标准做法 |
| D49 | `serve` 自动迁移 + 按 `setupVersion` 自动安装菜单/面板 | PaaS/容器环境无法手工执行 `migrate`/`setup`；用 `settings.setup_version` 保证只装一次、失败重试 |
| D50 | 发布走 GoReleaser + GitHub Actions，产物含裸二进制 | 单二进制分发是核心卖点；裸二进制支持 `latest/download` 与 install.sh，归档供手工部署 |

---

## 17. 格式验证策略（实机优先）

### 17.1 原则

**官方文档只作为假设，真实响应与事件才是事实。**

已实测到的差异（详见 `docs/VERIFIED.md`）：

| 项 | 文档 | 实机 |
|---|---|---|
| Gateway 地址 | `wss://api.bot.qq.com/websocket/` | `wss://api.sgroup.qq.com/websocket` |
| `/users/@me` | 含 `bot` 字段 | **无**该字段 |
| 心跳间隔 | 示例 `45000` | 动态值（实测 `41250`） |
| `access_token` 有效期 | 约 7200 秒 | 实测 5832～6162 秒 |

### 17.2 落地机制

1. **原始载荷落盘**：所有 QQ 事件在进入业务逻辑前，先由 `event.RawRecorder` 写入 `data/raw-events/*.json`，再解析。
2. **宽松解析**：解析器不假设字段一定存在，缺失时留空而不是报错（例如 `bot` 字段）。
3. **动态取值优先**：凡是接口能返回的值（Gateway 地址、心跳间隔、`expires_in`），一律不硬编码。
4. **错误以响应体为准**：业务错误码取自响应体 `code`，不依赖 HTTP 状态码。
5. **实测清单**：`docs/VERIFIED.md` 维护「已确认 / 与文档不符 / 待实测」三态，代码改动以清单为准。

### 17.3 密钥安全

- `Identify` / `Resume` 载荷包含 `access_token`，**日志只记录 opcode 与长度**。
- 原始载荷目录与数据库不入版本库（`.gitignore` 中的 `data/`）。
---

## 18. 实施状态

| 阶段 | 内容 | 状态 |
|---|---|---|
| P0 | `access_token`、启动自检、`send` 子命令 | ✅ 完成 |
| P1 | WebSocket 事件源、事件总线、去重、openid 自动入库 | ✅ 完成 |
| P2 | `store`（SQLite）、`token`/`targets`/`deliveries` 命令、`/h/{token}`、投递队列、`Sender`（预检+降级+熔断）、`/status`/`recent` | ✅ 完成 |
| P3 | 图文卡片 `msg_type=8`（含失败降级） | ✅ 完成（实测发送成功 + 降级成功） |
| P4 | 命令菜单（`/addr create`、`/addr list`、`/msg list`、`/doctor`） | ✅ 完成（菜单/面板已安装，按钮与权限已实测） |
| P5 | Webhook 事件源（Ed25519 验签 + `op=12/13`） | ✅ 完成（真实回调经 Cloudflare Tunnel 验证通过） |
| P6 | 频控精确化、错误报告冷却、观测面板 | ⏳ 部分完成（最小间隔限速已实现） |
| P7 | MCP 服务：全局 `/mcp` + 每地址 `/h/<token>/mcp`，双时代协议 | ✅ 完成 |
| P8 | 发布工程：env-only 配置、`serve` 自动初始化、`version`/`check`、GoReleaser + install.sh | ✅ 完成 |

### 18.1 P2 验收记录（2026-12-08）

```
$ curl -X POST /h/<dev-token> -d '{"msg_type":2,"markdown":{...}}'
{"ok":true,"req_id":"a2b64f1a09756c52","status":"queued"}
→ deliveries: ok（开发者私聊豁免，实际送达）

$ curl -X POST /h/<group-token> -d '{"content":"..."}'
{"ok":true,"req_id":"728f255a882faec6","status":"queued"}
→ deliveries: failed 40034105（群未开启主动推送）

# 重启后开启预检（默认）
$ curl -X POST /h/<group-token> -d '{"content":"..."}'
{"ok":true,"req_id":"e649048bc022cbd4","status":"queued"}
→ deliveries: skipped_disabled，attempts=0，latency 3ms（未调用发送接口）
```

已验证：入站落库、202 受理、异步投递、预检跳过、`40034105` 熔断、状态查询、最近记录查询。
