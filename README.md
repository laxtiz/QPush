# QPush

把任意系统通过 Webhook 推来的消息，转发到 **QQ 单聊 / 群聊**。

- 接收 `native` 格式（字段对齐 QQ 官方发消息接口），支持 **文本 / Markdown / 图文卡片**
- 失败自动降级：卡片 → Markdown → 纯文本，再失败发带日志 ID 的错误报告
- 事件接入支持 **WebSocket**（适合内网）与 **Webhook**（公网部署）
- 所有入站推送**先落库再处理**，失败与跳过均可查询
- 主动推送权限**自动预检 + 熔断**，`/doctor` 可恢复
- **全交互式 UI**：群内按钮回调、单聊菜单、群指令面板、入群欢迎菜单

## 快速开始

```bash
cp .env.example .env      # 填入 APP_ID / APP_SECRET
mise run migrate          # 初始化数据库
mise exec -- ./bin/qpush setup   # 安装单聊菜单与群聊指令面板（幂等）
mise run serve            # 启动（默认 WebSocket 事件源）
```

让机器人收到一条消息（私聊或群内 @），即可自动采集 `openid`：

```bash
mise exec -- ./bin/qpush targets list
```

为目标生成推送 token：

```bash
mise exec -- ./bin/qpush token add --openid <openid> --type group --name alert
# 输出: http://<host>/h/<token>
```

推送一条消息：

```bash
curl -X POST http://127.0.0.1:9607/h/<token> \
  -H 'Content-Type: application/json' \
  -d '{"msg_type":2,"markdown":{"content":"## 构建成功\n- 分支: main"}}'
# {"ok":true,"req_id":"...","status":"queued"}

curl "http://127.0.0.1:9607/status/<req_id>?token=<token>"
```

## 子命令

| 命令 | 说明 |
|---|---|
| `qpush auth` | 验证凭证并显示机器人身份 |
| `qpush inspect --user/--group <openid>` | 查询主动推送开关与接收模式 |
| `qpush send --to user:xxx --text ...` | 绕过队列直接发送（调试用） |
| `qpush migrate` | 初始化数据库 |
| `qpush token add/list/revoke` | 管理推送 token |
| `qpush targets list` | 查看已采集目标与权限状态 |
| `qpush deliveries list/show` | 查询投递记录（含失败与跳过） |
| `qpush setup [--dry-run]` | 安装单聊自定义菜单与群聊指令面板（幂等） |
| `qpush serve` | 启动服务 |

## 文档

- [`docs/DEPLOY.md`](docs/DEPLOY.md) —— 部署指南（两种接入方式、公网暴露、进程守护、故障处置）
- [`docs/DESIGN.md`](docs/DESIGN.md) —— 架构、接口、状态机与决策记录
- [`docs/VERIFIED.md`](docs/VERIFIED.md) —— 实机校验清单（文档与实现的差异都在这里）
- [`docs/EVENTS.md`](docs/EVENTS.md) —— 实测事件载荷结构参考（已脱敏）

## 开发环境

使用 [mise](https://mise.jdx.dev/) 管理 Go 版本与环境变量：

```bash
mise install        # 安装 go 1.27
mise run doctor     # 环境自检
mise run build
mise run fmt / vet / test
```

`.env` 由 `mise.toml` 的 `_.file` 自动加载，无需手动 `source`。
