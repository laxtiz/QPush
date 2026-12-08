# QPush

把任意系统通过 Webhook 推来的消息，转发到 **QQ 单聊 / 群聊**。

- 接收 `native` 格式（字段对齐 QQ 官方发消息接口），支持 **文本 / Markdown / 图文卡片**
- 失败自动降级：卡片 → Markdown → 纯文本，再失败发带日志 ID 的错误报告
- 事件接入支持 **WebSocket**（适合内网）与 **Webhook**（公网部署）
- 所有入站推送**先落库再处理**，失败与跳过均可查询
- 主动推送权限**自动预检 + 熔断**，`/doctor` 可恢复
- **全交互式 UI**：群内按钮回调、单聊菜单、群指令面板、入群欢迎菜单
- **内置 MCP**：全局管理 `/mcp` + 每个推送地址独立 `/h/<token>/mcp`，Agent 接入即用
- **单二进制部署**：无 CGO、无外部依赖；首次启动自动建库并安装菜单/面板

## 生产部署（下载二进制）

```bash
curl -fsSL https://raw.githubusercontent.com/laxtiz/QPush/main/install.sh | sh
# 默认安装到 ~/.local/bin；root 用户安装到 /usr/local/bin
# 也可手动下载 Release 中的 qpush_linux_amd64 等裸二进制

qpush version
```

> `install.sh` 只负责下载、校验并放置二进制；不配置 systemd、环境变量、端口、域名或反向代理。运行方式和网关由你自行选择。

配置**只来自环境变量**。二进制不会自动读取 `.env`：

```bash
export APP_ID=...
export APP_SECRET=...
export EVENT_MODE=websocket        # 或 webhook
export HTTP_ADDR=:8080
export DB_PATH=./data/qpush.db
export PUBLIC_BASE_URL=https://push.example.com
# 可选：关闭首次启动自动安装菜单/面板
# export AUTO_SETUP=false
# 可选：管理型 MCP
export MCP_TOKEN="$(openssl rand -hex 24)"

qpush check      # 校验环境变量、数据库与 QQ 鉴权
qpush serve
```

首次启动会自动完成：

1. 创建数据库目录并执行内嵌迁移（不需要 `qpush migrate`）
2. 安装单聊菜单与群指令面板（`AUTO_SETUP=false` 可关闭）
3. 做一次 QQ 机器人身份自检

长期部署可用 systemd `EnvironmentFile`、容器/PaaS 环境变量，或其他你偏好的进程管理方式；示例见 [`docs/DEPLOY.md`](docs/DEPLOY.md)。

让机器人收到一条消息（私聊或群内 @），即可自动采集 `openid`：

```bash
qpush targets list
```

为目标生成推送 token：

```bash
qpush token add --openid <openid> --type group --name alert
# 输出: https://<host>/h/<token>
```

推送一条消息：

```bash
curl -X POST http://127.0.0.1:8080/h/<token> \
  -H 'Content-Type: application/json' \
  -d '{"msg_type":2,"markdown":{"content":"## 构建成功\n- 分支: main"}}'
# {"ok":true,"req_id":"...","status":"queued"}

curl "http://127.0.0.1:8080/status/<req_id>?token=<token>"
```

## MCP 接入

QPush 内置两个 MCP 端点（Streamable HTTP，无需额外进程）：

| 端点 | 作用 | 鉴权 |
|---|---|---|
| `POST /mcp` | 全局管理：目标 / 推送地址 / 全局日志 / 发送 | `Authorization: Bearer <MCP_TOKEN>` |
| `POST /h/<token>/mcp` | 单地址：发送消息 + 查询本地址日志 | URL 中的推送 token |

- 支持 MCP `2026-07-28`（现代）与 `2025-11-25` / `2025-06-18` / `2025-03-26`（旧版 initialize 握手）。
- 只提供 `tools`：发送、查询投递、地址管理；不提供 SSE 长连接、resources、prompts。
- **用法全部注入在 `initialize` / `server/discover` 的 `instructions` 与每个 tool 的 schema 中**，Agent 接入即可用，不需要额外文档。
- 管理型 MCP 默认关闭：设置环境变量 `MCP_TOKEN`（≥16 字符）并重启后启用。

通用客户端配置（`url` + 请求头；具体字段名按客户端文档调整）：

```json
{
  "mcpServers": {
    "qpush-admin": {
      "type": "http",
      "url": "https://<host>/mcp",
      "headers": {"Authorization": "Bearer <MCP_TOKEN>"}
    },
    "qpush-ci": {
      "type": "http",
      "url": "https://<host>/h/<token>/mcp"
    }
  }
}
```

`/addr create` 与 `qpush token add` 会同时输出 Webhook 地址和对应的 MCP 地址。token 只显示一次，数据库只保存哈希。

## 子命令

| 命令 | 说明 |
|---|---|
| `qpush serve` | 启动服务（自动迁移 + 自动安装菜单/面板） |
| `qpush check [--offline] [--json]` | 部署自检（配置 / 数据库 / QQ 鉴权） |
| `qpush version [--json]` | 版本、commit、构建时间与平台 |
| `qpush auth` | 验证凭证并显示机器人身份 |
| `qpush inspect --user/--group <openid>` | 查询主动推送开关与接收模式 |
| `qpush send --to user:xxx --text ...` | 绕过队列直接发送（调试用） |
| `qpush migrate` | 手动初始化数据库（通常不需要） |
| `qpush token add/list/revoke` | 管理推送 token |
| `qpush targets list` | 查看已采集目标与权限状态 |
| `qpush deliveries list/show` | 查询投递记录（含失败与跳过） |
| `qpush setup [--dry-run]` | 手动重装单聊菜单与群聊指令面板（幂等） |

## 文档

- [`docs/DEPLOY.md`](docs/DEPLOY.md) —— 部署指南（二进制、systemd、Docker/PaaS、两种事件接入）
- [`docs/DESIGN.md`](docs/DESIGN.md) —— 架构、接口、状态机与决策记录
- [`docs/VERIFIED.md`](docs/VERIFIED.md) —— 实机校验清单（文档与实现的差异都在这里）
- [`docs/EVENTS.md`](docs/EVENTS.md) —— 实测事件载荷结构参考（已脱敏）

## 开发环境

使用 [mise](https://mise.jdx.dev/) 管理 Go 版本、开发工具与环境变量：

```bash
mise install                 # 安装 go 1.27 / goreleaser
cp .env.example .env         # 仅开发环境：mise 会加载 .env
mise run build
mise run serve               # 首次启动自动迁移 + 安装菜单/面板
mise run fmt / vet / test
mise run release-snapshot    # 本地跨平台构建快照
```

开发环境中 `.env` 由 `mise.toml` 的 `_.file` 自动加载；生产二进制不读取它。

## 许可证

MIT，见 [`LICENSE`](LICENSE)。
