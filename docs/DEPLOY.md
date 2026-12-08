# 部署指南

本文档覆盖 QPush 的生产部署：二进制安装、配置、两种事件接入、公网暴露、进程守护与故障处置。

> **边界**：`install.sh` 只下载、校验并放置二进制。systemd、容器/PaaS、Caddy/Nginx、Cloudflare Tunnel 都是**可选的部署方式示例**，项目不假定也不强制其中任何一种。

---

## 1. 前置条件

1. 在 [QQ 开放平台](https://q.qq.com/) 创建机器人，拿到 **AppID** 与 **AppSecret**
2. 机器人拉入目标群 / 用户添加机器人为好友
3. 服务器：Linux，能访问 `api.bot.qq.com`（出站 443）
4. 公网部署（仅 Webhook 模式需要）：一个 HTTPS 域名

> **AppSecret 同时用于**：获取 `access_token`、Webhook 的 Ed25519 验签。无需另外的「Bot Secret」。

---

## 2. 安装

推荐用安装脚本（自动校验 SHA256）：

```bash
curl -fsSL https://raw.githubusercontent.com/laxtiz/QPush/main/install.sh | sh
qpush version
```

也可以从 GitHub Release 手动下载 `qpush_linux_amd64` / `qpush_linux_arm64` 等裸二进制，或包含 `LICENSE`、`README.md`、`.env.example` 的压缩包。

安装脚本默认：

- root → `/usr/local/bin/qpush`
- 普通用户 → `~/.local/bin/qpush`
- 可用 `DEST=/opt/qpush sh install.sh` 或 `--dir` 指定位置；systemd 部署通常保持默认 `/usr/local/bin/qpush`，数据目录单独放 `/opt/qpush`。

---

## 3. 配置

QPush **只读取环境变量**，不会自动加载 `.env`。生产环境用 systemd `EnvironmentFile`、容器环境变量或 PaaS 配置项注入。

```bash
# systemd 示例
sudo cp .env.example /opt/qpush/qpush.env
sudo chmod 600 /opt/qpush/qpush.env
sudo vim /opt/qpush/qpush.env
```

| 变量 | 必填 | 说明 |
|---|---|---|
| `APP_ID` | ✅ | 机器人 AppID |
| `APP_SECRET` | ✅ | 机器人 AppSecret（同时用于验签） |
| `EVENT_MODE` | | `websocket`（默认）或 `webhook` |
| `HTTP_ADDR` | | 监听地址，默认 `:8080` |
| `DB_PATH` | | SQLite 路径，默认 `./qpush.db`；生产建议 `./data/qpush.db` 或绝对路径 |
| `PUBLIC_BASE_URL` | | 对外根地址，用于生成推送 URL，如 `https://push.example.com` |
| `PUSH_PRECHECK` | | 是否在推送前查权限，默认 `true` |
| `PUSH_PRECHECK_TTL` | | 权限缓存时长，默认 `60s` |
| `DELIVERY_TTL` | | 投递记录保留时长，默认 `720h`（30 天） |
| `COMMAND_REPLY_MENTION` | | 群内回复是否 @ 发送者，默认 `true` |
| `INTENTS` | | WS 订阅位，默认 `1<<25 \| 1<<26`（群/单聊 + 互动） |
| `AUTO_SETUP` | | 首次/版本变化时自动安装菜单与面板，默认 `true` |
| `MCP_TOKEN` | | 管理型 MCP（`POST /mcp`）的 Bearer 凭证；留空关闭，至少 16 字符，生成：`openssl rand -hex 24` |
| `MCP_ALLOWED_ORIGINS` | | 额外允许的浏览器 Origin，逗号分隔；命令行 Agent 通常不需要 |

---

## 4. 初始化与启动

```bash
qpush check      # 配置 / 数据库 / QQ 鉴权自检；无网络可加 --offline
qpush serve
```

> 二进制只读环境变量。手工运行 `qpush check` 时，请先注入与 systemd `EnvironmentFile` 相同的变量（或在容器内执行）。

首次启动会自动完成：

1. 创建数据库目录并执行内嵌迁移（不需要 `qpush migrate`）
2. 安装单聊菜单与群指令面板（`AUTO_SETUP=false` 可关闭）
3. QQ 机器人身份自检（`GET /users/@me`）

自动安装失败只记 `WARN`，不阻止服务启动；下次启动会自动重试。菜单/面板定义变化时，开发侧递增 `setupVersion` 即可让所有实例在下次启动时更新一次。

手动补装仍然可用：

```bash
qpush setup
```

---

## 5. 事件接入：二选一

| 方式 | 配置 | 平台操作 | 特点 |
|---|---|---|---|
| **WebSocket** | `EVENT_MODE=websocket` | 什么都不填 | 适合内网；**断线可 Resume 补发** |
| **Webhook** | `EVENT_MODE=webhook` | 填回调地址 | 需要公网 HTTPS；**无重试补发** |

> **重要事实（实测）**
> - 一旦配置回调地址，平台**只通过 webhook 投递**，WS 不再收业务事件（但连接可保持）；
> - webhook 投递失败**不会自动回退到 WS**，也不会补发；
> - 因此：链路不稳定的环境优先用 WS。

### 5.1 WebSocket 模式

无需公网，直接：

```bash
EVENT_MODE=websocket qpush serve
```

日志应出现：

```
gateway 已连接  url=wss://api.sgroup.qq.com/websocket
会话就绪        session_id=...
```

### 5.2 Webhook 模式

1. 公网暴露服务（见第 6 节），确保 `https://<域名>/healthz` 返回 `{"ok":true}`
2. 平台管理台 → 开发设置 → 回调地址，填：

```
https://<域名>/qq/events
```

3. 平台会立刻发 `op=13` 验证；成功后日志出现：

```
收到回调请求     op=13 appid=<APP_ID> ua=QQBot-Callback
webhook 事件源已常驻 path=/qq/events secret_source=APP_SECRET
```

**端口限制**：平台只接受 `80 / 443 / 8080 / 8443`。用反代或隧道时，对外必须是其中之一。

---

## 6. 公网暴露

### 6.1 Cloudflare Tunnel（无公网 IP）

```bash
docker run -d --name cloudflared --restart unless-stopped \
  cloudflare/cloudflared:latest tunnel --no-autoupdate run --token <TOKEN>
```

域名 ingress 指向 `http://127.0.0.1:<HTTP_ADDR 的端口>`。

- **必须加 `--restart unless-stopped`**：隧道进程挂掉等于 webhook 断链（无补发）。
- 实测从国内到该链路 TTFB ≈ 1.3s，事件处理总耗时 200–500ms，仍在平台容忍范围内。

### 6.2 反向代理（有公网 IP，推荐）

Caddy（自动 HTTPS）：

```caddyfile
push.example.com {
    reverse_proxy 127.0.0.1:9607
}
```

Nginx：

```nginx
server {
    listen 443 ssl http2;
    server_name push.example.com;

    location / {
        proxy_pass http://127.0.0.1:9607;
        proxy_set_header Host $host;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
    }
}
```

> 直连反代比隧道少一跳，稳定性与延迟都更好。

### 6.3 MCP 端点

| 路径 | 用途 | 鉴权 |
|---|---|---|
| `POST /mcp` | 全局管理：目标 / 地址 / 全局日志 / 发送 | `Authorization: Bearer <MCP_TOKEN>` |
| `POST /h/<token>/mcp` | 单地址：发送 + 本地址日志 | URL 中的推送 token |

- 管理型 MCP 默认关闭；`MCP_TOKEN` 未设置时 `/mcp` 返回 `503`。轮换 token 需改环境变量并重启。
- 单地址 MCP 的安全边界与 Webhook 地址相同：拿到 URL 即可向该目标发消息、看该地址日志；撤销 token 后立即 `404`。
- **反代会把完整路径写进访问日志**，其中包含推送 token；生产环境应限制日志访问，或关闭该路径的访问日志。
- 只支持 Streamable HTTP POST，不提供 SSE（`GET` 返回 `405`）。旧版 HTTP+SSE（2024-11-05）客户端无法接入。
- 浏览器型 MCP 客户端需要把其 Origin 加进 `MCP_ALLOWED_ORIGINS`；命令行 Agent 通常不带 Origin。
- 自检：

```bash
curl -sS https://push.example.com/mcp \
  -H "Authorization: Bearer $MCP_TOKEN" \
  -H "Content-Type: application/json" \
  -H "MCP-Protocol-Version: 2026-07-28" \
  -H "Mcp-Method: server/discover" \
  -d '{"jsonrpc":"2.0","id":1,"method":"server/discover","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28"}}}'
```

---

## 7. 进程守护

### 7.1 systemd

```ini
# /etc/systemd/system/qpush.service
[Unit]
Description=QPush
After=network-online.target

[Service]
Type=simple
User=qpush
WorkingDirectory=/opt/qpush
ExecStart=/usr/local/bin/qpush serve
Restart=always
RestartSec=5
EnvironmentFile=/opt/qpush/qpush.env

[Install]
WantedBy=multi-user.target
```

```bash
# 可选：创建专用用户并授权数据目录
sudo useradd --system --home-dir /opt/qpush --shell /usr/sbin/nologin qpush 2>/dev/null || true
sudo chown -R qpush:qpush /opt/qpush

sudo systemctl daemon-reload
sudo systemctl enable --now qpush
journalctl -u qpush -f
```

> 二进制不会读取 `/opt/qpush/.env`；必须通过 `EnvironmentFile` 或 `Environment=` 注入环境变量。
> `DB_PATH` 建议使用绝对路径或确保 `WorkingDirectory` 下有写权限。

### 7.2 Docker / PaaS

容器或 PaaS 通常不允许手工执行命令，因此把上表变量直接配成平台环境变量即可：

- 启动命令：`qpush serve`
- 首次启动自动建库、执行迁移、安装菜单/面板
- 数据目录：把 `DB_PATH` 指向持久卷（如 `/data/qpush.db`），否则实例重建会丢失推送 token
- SQLite 单写者模型：**只运行一个实例**，不要水平扩容
- 健康检查：`GET /healthz`

### 7.3 健康检查

```
GET /healthz → {"ok":true}
```

建议用外部探活（如 LastPing / Uptime Kuma / globalping 定时任务）监控公网地址，隧道或反代异常时能得到告警。

---

## 8. 首次使用流程

1. 机器人入群 → 自动收到**欢迎菜单**（按钮）
2. 点「创建推送地址」→ 确认 → 得到 `https://<域名>/h/<token>`
3. 用该地址推送：

```bash
curl -X POST https://<域名>/h/<token> \
  -H 'Content-Type: application/json' \
  -d '{"markdown":{"content":"## 部署完成\n- 服务正常"}}'
```

4. 查投递：

```bash
qpush deliveries list
# 或在 QQ 里点「最近投递」按钮
```

---

## 9. 故障处置

| 现象 | 排查 |
|---|---|
| `qpush check` 报 APP_ID/APP_SECRET | 环境变量没有注入；systemd 检查 `EnvironmentFile` |
| 群里收不到推送 | `/doctor` 看 `allow_proactive_msg`；QQ 群设置 → 机器人 → 开启「机器人主动在群聊内发言」 |
| 返回 `40034105` | 目标关闭了主动消息（开发者本人私聊除外，属豁免） |
| 返回 `11255` | openid 无效或目标已注销 |
| 群内按钮点不动 | 群管理员权限（创建/撤销地址仅管理员可点） |
| `请求第三方失败`（客户端） | 互动事件 3 秒内未响应，通常是 webhook/tunnel 断了 |
| 日志无回调 | 平台没发（地址未保存/未点验证），或隧道 530 |
| 隧道挂了 | **删掉平台回调地址**即可恢复 WS 投递（WS 一直连着，无需重启） |
| 菜单/面板没有自动安装 | 看日志 `自动初始化失败`；确认机器人权限后 `qpush setup` 手动重装 |

---

## 10. 安全

- 使用 `EnvironmentFile` 时权限设为 `600`，不要提交到版本库
- `data/` 下包含 SQLite 与原始事件载荷（openid、昵称、`auth_token`），**不要外传**
- 日志会脱敏密钥（形如 `ag****DZ`），且**不记录** `access_token` 与认证载荷
- 推送 token 只存 sha256，创建时展示一次，丢失需重新创建
- `MCP_TOKEN` 与推送 token 同等敏感；`/mcp` 可创建/撤销地址并向任意目标发消息，不要暴露给非管理员
- 单地址 MCP 的 URL 含完整 token，与 Webhook 地址一样按密钥管理

---

## 11. 升级

```bash
curl -fsSL https://raw.githubusercontent.com/laxtiz/QPush/main/install.sh | sh
sudo systemctl restart qpush
```

或手动替换二进制后重启。数据库迁移是幂等的（`CREATE TABLE IF NOT EXISTS`），重启即生效；如果 `setupVersion` 变化，启动时会自动更新菜单/面板一次。
