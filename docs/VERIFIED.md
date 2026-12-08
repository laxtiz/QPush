# 实机校验清单

> 官方文档与真实接口/事件经常不一致。本文档只记录**实测确认过**的事实。
> 任何依赖 QQ 接口的代码，都必须先在此表留下记录，再据实实现。

- 实测环境：2026-12-08，AppID `1905415188`，机器人「云笺」
- 机器人 `id`：`17965295349143926264`
- 机器人 `member_openid`：`BOT_MEMBER_OPENID`
- 测试群 `group_openid`：`GROUP_OPENID_A`
- 观测方式：`LOG_LEVEL=debug` 运行 `qpush serve`，日志 + `data/raw-events/*.json`
- 状态说明：`✅ 已确认` / `⚠️ 与文档不符` / `⏳ 待实测`

---

## 1. 已确认项

### 1.1 连接与凭证

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 1 | Gateway 地址 | 示例 `wss://api.bot.qq.com/websocket/` | `wss://api.sgroup.qq.com/websocket`（无尾斜杠） | ⚠️ **不得硬编码**，必须使用 `GET /gateway` 返回的 `url` |
| 2 | `GET /users/@me` 的 `bot` 字段 | 响应表与示例都含 `bot`（示例 `true`） | **响应中不存在该字段** | ⚠️ 不能用它做判据；字段缺失 ≠ `false` |
| 3 | `READY` 事件 | 示例 `d` 含 `version`/`session_id`/`user`/`shard` | 一致，`user` 内额外有 `status:1`、`bot:true` | ✅ 可按此解析 |
| 4 | 心跳间隔 | 示例 `heartbeat_interval: 45000` | 实测 `41250` | ⚠️ 是动态值，必须读 `Hello` 的字段 |
| 5 | `intents = 1<<25` | 文档标注部分事件需申请权限 | 测试机器人直接连接成功并收到事件 | ✅ 群/单聊事件位可用 |
| 6 | Identify 的 token 格式 | `QQBot {AccessToken}` | 连接成功 | ✅ |
| 7 | `access_token` 有效期 | `expires_in` 约 7200 秒 | 实测 `5832`～`6162`（按剩余寿命递减） | ⚠️ 必须按返回值计算 |
| 8 | 事件信封 `id` | 示例 `"id":"event_id"` | 实际为 **`TYPE:hash`**，如 `GROUP_AT_MESSAGE_CREATE:jftmp...` | ⚠️ 与 `d.id`（`ROBOT1.0_...`）语义不同；去重只能用顶层 `id`，**不要再拼事件名** |

### 1.2 单聊事件

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 9 | 用户标识 | 文档字段为 `openid` | **无顶层 `openid`**；真实位置是 `author.user_openid`（与 `author.id` 同值） | ⚠️ 解析取 `author.user_openid` |
| 10 | `author` 结构 | — | 含 `id`、`user_openid`、`username`、`avatar`、`bot:false`、`union_openid:""` | ✅ |
| 11 | 时间格式 | RFC3339 | `2026-12-08T00:38:47+08:00` | ✅ |
| 12 | `message_type` | `0` = 文本 | 实测均为 `0` | ✅ |

**补充观察**：`author.id` 在**单聊与群聊中取值相同**（实测同一用户均为 `USER_OPENID_A`），群聊里 `author.member_openid` 也是同一个值。因此 `author.id` 可作为跨场景的统一用户标识，但**跨群是否一致仍需更多样本确认**。

### 1.3 群聊事件

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 13 | `GROUP_AT_MESSAGE_CREATE` 的 `content` | 已自动去除 @机器人 前缀 | 去除后**残留一个前导空格**：`" 仅at模式群聊消息"` | ⚠️ 必须 `TrimSpace` |
| 14 | 群标识 | `group_openid` | 同时存在 `group_id` 与 `group_openid`，**值相同** | ✅ 统一用 `group_openid` |
| 15 | 群 `author` | `member_openid` / `member_role` | 一致；另有 `member_nickname`、`union_openid:""` | ✅ |
| 16 | 全量模式**非 @** 消息 | `GROUP_MESSAGE_CREATE` | 一致；**完全没有 `mentions` 字段** | ✅ 解析需容忍 `mentions` 缺失 |
| 17 | 全量模式 **@** 消息 | `content` 中 @ 替换为 `<@member_openid>`，`mentions` 含 `is_you` | 完全一致：`content` 以 `<@BOT_MEMBER_OPENID>` 开头，`mentions[0].is_you=true`、`scope:"single"`、`bot:true` | ✅ |
| 18 | 全量模式下 @ 消息的事件类型 | — | @ 消息走 **`GROUP_MESSAGE_CREATE`**，不是 `GROUP_AT_MESSAGE_CREATE` | ⚠️ **两种事件都必须监听** |
| 19 | 机器人标识差异 | — | 机器人 `id` 与 `member_openid` **不同**；`<@...>` 中是 `member_openid` | ⚠️ 判定「@的是我」只能看 `mentions[].is_you`，不能比对 id |
| 20 | 切换全量 / 最近10条模式 | `GROUP_MSG_RECEIVE` | **未收到任何事件**（含 `*_MSG_RECEIVE`/`REJECT`/`FRIEND_ADD`） | ⚠️ 印证：该事件与全量模式无关，且本次未触发 |
| 21 | `message_scene.ext` | `msg_idx`、`auth_token` | 群事件含 `msg_idx` 与 `auth_token` | ⚠️ `auth_token` 属敏感值，原始载荷不得外传 |
| 22 | 「最近10条消息」模式的 @ 消息 | — | 仍为 `GROUP_AT_MESSAGE_CREATE` | ✅ |

### 1.4 发送链路

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 23 | 群消息发送响应 | `{id, timestamp}` | `id` 形如 `ROBOT1.0_...!!`，`timestamp` 为 RFC3339 `+08:00` | ✅ 字段与文档一致 |
| 24 | 单聊发送响应 | 同上 | 同上，发送成功 | ✅ |
| 25 | 业务错误响应体 | 错误表以 `40034101` 等为主 | 无效 openid 返回：HTTP `400`，`code=11255`，`message=请求的资源不存在(用户/群已注销)` | ⚠️ `code` 为**数字**；`11255` 未出现在发消息接口的错误表中 |
| 26 | `msg_type=2` Markdown | 单聊/群聊免模板申请 | 群聊发送**成功**；QQ 客户端渲染：标题放大加粗、无序列表圆点、`**加粗**` 生效、链接显示为蓝色可点文字 | ✅ **渲染正常，可作为默认格式** |
| 27 | Markdown 内链接 | 群聊可能拦截 URL | 含 `[示例](https://example.com)` 的 Markdown **发送成功**，未触发 `40054010` | ✅ 至少 Markdown 内链接不被拦 |

---

### 1.5 开关与权限（实测反直觉）

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 37 | `C2C_MSG_RECEIVE` / `C2C_MSG_REJECT` | 用户切换「主动消息」开关时触发 | 开发者账号与普通账号各切换一次，**均未收到任何事件** | ⚠️ 该事件在本环境**确认不下发**，不能作为状态来源 |
| 38 | `GROUP_MSG_RECEIVE` / `GROUP_MSG_REJECT` | 群管理员切换通知开关时触发 | 开发者群切换一次，**未收到任何事件** | ⚠️ 同上 |
| 39 | 开发者账号**关闭**开关后发主动消息 | 应发送失败 | 单聊、群聊**均发送成功** | ⚠️ 开发者账号**豁免**开关限制 |
| 40 | 普通账号**关闭**开关后发主动消息 | 应发送失败 | **失败**：`http=400`、`code=40034105`、`msg=主动消息失败, 无权限` | ✅ 开关生效，错误语义确认 |
| 41 | 普通账号**打开**开关后发主动消息 | 应发送成功 | **成功**（`msg_id` 正常，850ms） | ✅ 与第 40 项形成对照，开关语义确凿 |
| 42 | 用户 openid 因人而异 | 每个用户独立 `user_openid` | 开发者 `USER_OPENID_A`、普通用户 `USER_OPENID_B` | ✅ 数据模型必须以 openid 为主键 |

**主动消息权限完整矩阵（实测）**：

| 账号类型 | 主动消息开关 | 结果 |
|---|---|---|
| 开发者 / 管理员 | 关闭 | ✅ 成功（豁免） |
| 普通用户 | 关闭 | ❌ `40034105` 主动消息失败, 无权限 |
| 普通用户 | 打开 | ✅ 成功 |

由此确定：

1. **`40034105` = 目标用户关闭了主动消息**（对普通用户），不是机器人权限问题。
2. **开发者账号不能作为验收样本**：自己测永远成功，会掩盖普通用户的真实限制。
3. **开关状态无法观测**（事件不下发），只能通过实际发送结果或 `/doctor` 探针判断。
4. 普通用户**默认开关为开**（本次实验中用户先手动关闭才导致失败），但**不能假定所有用户都是默认开**。

**影响**：

1. `targets.last_push_ok` **无法从事件获得**，只能由「实际发送结果」更新。
2. 判断通道可用性只能依赖 `/doctor` 的真实探针。
3. 开发者的豁免意味着**自测通过 ≠ 普通用户可用**，验收时必须用非开发者账号。
4. **单聊与群聊关闭开关后主动消息均未被拦**（开发者账号），而普通账号返回 `40034105`，证实是**账号权限差异**而非开关失效。

**对发送失败处理的要求**：

- `40034105` 说明目标未授权主动消息，**此时错误报告本身也是主动消息，必然同样失败**，因此只记日志，不尝试二次通知。
- 该错误码必须映射到 `/doctor` 的 `push_disabled` 状态并给出可操作提示。
- 主动消息不可达时，用户仍可通过**被动回复**（`/doctor`）获得结果——这是唯一可靠的反馈路径。

---

### 1.6 状态查询接口（关键发现）

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 43 | `GET /v2/users/{openid}/info` | 返回 `union_openid`/`username`/`avatar`/`allow_proactive_msg` | 一致，**可直接调用**（10 QPS） | ✅ 可权威读取用户主动推送开关 |
| 44 | `GET /v2/groups/{openid}/bot_state` | 标注「仅白名单机器人可用」（`11253`） | **实测可用**，未返回 `11253` | ⚠️ 文档的白名单限制不适用于本机器人，但仍需兼容 `11253` |
| 45 | `bot_state` 响应字段 | `member_openid`/`joined_at`/`allow_proactive_msg`/`recv_msg_setting`/`member_role` | 完全一致 | ✅ |
| 46 | `recv_msg_setting` | `all` / `only_mention` / `mention_and_context` | 三个值全部实测：`only_mention`（仅@）、`all`（全量）、`mention_and_context`（最近10条） | ✅ **接收模式的权威来源，映射全部确认** |
| 47 | 开发者 `allow_proactive_msg` | — | 查询结果为 **`false`**，但主动消息**仍然发送成功** | ⚠️ 「开发者豁免」在数据层面被证实 |
| 48 | 普通用户 `allow_proactive_msg` | — | 用户手动打开后为 `true`，发送成功；关闭时发送返回 `40034105` | ✅ 查询结果与实际行为一致 |
| 49 | 用户「关闭群主动推送」后群 `allow_proactive_msg` | 期望变为 `false` | 仍为 **`true`**，且群主动消息**发送成功** | ⚠️ 未反映到该字段，需确认用户操作的具体开关项 |
| 50 | 机器人群内 `member_role` | `member` / `admin` / `owner` | 先后观测到 `member` 与 `admin` | ⚠️ 角色变化的原因待确认（是否手动设为管理员） |

**这组接口解决了之前"开关不可测量"的问题**：

- 用户开关：`/v2/users/{openid}/info` → `allow_proactive_msg`
- 群开关 + 接收模式：`/v2/groups/{openid}/bot_state` → `allow_proactive_msg` / `recv_msg_setting`

因此 `/doctor` **优先查接口**（不发消息、不耗额度），只有在接口不可用（如 `11253`）时才退化为真实探针。

**仍未确认**：`recv_msg_setting` 的 `all` 与 `mention_and_context` 分别对应哪个客户端模式（当前只观测到 `only_mention`）。

---

### 1.7 群生命周期事件与权限矩阵

**`GROUP_ADD_ROBOT` 原始载荷（实测）**：

```json
{
  "op": 0,
  "s": 3,
  "t": "GROUP_ADD_ROBOT",
  "id": "GROUP_ADD_ROBOT:d15cce18-b526-47d5-ba22-ce08a5347ac6",
  "d": {
    "group_openid": "GROUP_OPENID_B",
    "op_member_openid": "USER_OPENID_A",
    "timestamp": 1796664190
  }
}
```

与文档完全一致，`op_member_openid` 为拉机器人进群的成员。

**主动消息权限矩阵（全部实测）**：

| # | 主体 | 类型 | `allow_proactive_msg` | 机器人角色 | 结果 |
|---|---|---|---|---|---|
| 51 | 开发者「用户A」 | user | `false` | – | ✅ **成功**（开发者豁免） |
| 52 | 普通用户「用户B」 | user | `false` | – | ❌ `40034105` |
| 53 | 测试群（开发者是群主） | group | `false` | `member` | ❌ `40034105` |
| 54 | 新群（开发者非群主） | group | `false` | `member` | ❌ `40034105` |
| 55 | 测试群（01:22 那次） | group | `true` | `admin` | ✅ 成功 |
| 56 | 测试群（**管理员 + UI 主动发言关闭**，01:33） | group | `true` | `admin` | ✅ 成功（862ms） |
| 57 | 测试群（**管理员 + `allow=false`**，01:35） | group | `false` | `admin` | ❌ **`40034105`** |

**第 57 项是决定性证据**：同一个群、同一个管理员身份，只要 `allow_proactive_msg=false` 就拒绝。
因此**管理员身份并不豁免**，`allow` 才是唯一权威。第 56 项当时成功，是因为那一刻接口值确实为 `true`
（疑似「设为管理员时自动开启主动推送，而 UI 未重新渲染」，或状态同步延迟）。

| 58 | 关闭管理员后（其他设置不动） | group | `false` | `member` | 状态未变化 | ✅ 管理员身份与 `allow` 无耦合 |
| 59 | **重新给予管理权限**（其他设置不动） | group | `false` | `admin` | 状态未变化 | ✅ 证伪「设为管理员会自动开启主动推送」 |
| 60 | **2×2 权限墙端到端验证**（2026-12-08 02:47） | 两个用户 + 两个群，allow 分别为 true/false | user(true)→`ok`；user(false)→`skipped_disabled`；group(true)→`ok`；group(false)→`skipped_disabled` | ✅ 预检与投递行为完全一致 |
| 61 | 预检缓存自动恢复 | 群 5B6E 早前为 `off`，外部状态改回 `true` 后 | 下一次推送时按 TTL 刷新，自动变为 `on` 并成功发送 | ✅ 无需 `/doctor` 也能恢复（TTL 内） |
| 62 | Markdown 表格渲染 | 官方文档未列出表格语法 | 客户端**完整支持**：表格带「复制/保存/全屏」工具条（实机截图确认） | ✅ 文档未更新；已用于 `/stats`、`/addr list`、`/msg` |
| 63 | 被动回复使用 Markdown（`msg_id` + `msg_type=2`） | 文档未明确是否允许 | **允许且渲染正常**：标题、表格、列表、粗体全部生效（实机截图确认） | ✅ 被动 Markdown 可用 |
| 64 | 群内被动回复的 `@` 前缀 | 文档未说明 | 仅@群 + 普通成员 + 纯文本 → 带「@发送者」；全量群 + 管理员 + 纯文本 → 不带。**两个变量同时变化，成因未隔离** | ⚠️ 平台行为，非本程序添加 |
| 65 | Markdown 被动回复是否带 `@` 前缀 | — | **不带**（同样条件切到 Markdown 后 `@` 消失） | ✅ 可作为「安静回复」的手段，已统一采用 |
| 66 | `<qqbot-at-user id="member_openid" />` 在群聊 Markdown 中渲染 | 官方：群聊 @用户仅 markdown 支持 | **已确认**：群内显示为 `@昵称` 标签 | ✅ |
| 67 | `<qqbot-cmd-input>` / `<qqbot-cmd-enter>` 点击效果 | 官方：群聊不支持 cmd-enter | **已确认**：群聊点击后填入输入框（含空格正常），私聊点击直接发送；两者都能取到数据 | ✅ |
| 68 | `cmd-enter` 是否支持 `show` 参数 | 文档只列 `text` | 实测：不支持，标签只能显示 `text` | ✅ 属 QQ 有意设计（自动发送需先展示命令全文），非缺陷 |
| 69 | `INTERACTION` 事件位（`1<<26`）可订阅 | 文档称特殊事件需申请 | 实测 `intents=100663296` 连接成功、会话就绪 | ✅ 当前机器人有权限 |
| 70 | 内联键盘 + 按钮点击 + `PUT /interactions/{id}` | 3 秒内响应 | **已确认**：按钮渲染正常、点击后收到 `INTERACTION_CREATE`、`PUT` 返回成功（客户端提示「操作成功」） | ✅ |
| 71 | 互动事件的被动回复 `event_id` | 文档：`event_id` 取事件**最外层** `id` | 用 `d.id`（纯 UUID）→ `40034025`；改用最外层 `INTERACTION_CREATE:xxx` → **发送成功** | ✅ 已确认，且是易错点 |
| 72 | `/push list` 的按钮行数限制 | 文档未给出具体上限 | 6 条记录（3 行）+ 刷新行 = 4 行时键盘被丢弃；收紧到 4 条 + 1 行刷新 | ⚠️ 保守限制为 ≤3 行 |
| 73 | 无特殊权限的群内按钮可用性 | — | 在机器人仅为普通成员、且未开启主动推送的新群中，按钮渲染、点击、`event_id` 回复**全部正常** | ✅ 按钮路径不依赖主动推送额度 |
| 74 | 单聊自定义菜单 `PUT /v2/menu` | 全局、最多 10 项 | 调用成功，返回 `version=1`，重复调用版本递增 | ✅ |
| 75 | 群聊指令面板 `POST /v2/panels` | 最多 20 个面板 / 20 个元素 | 创建成功（`p_YcPxETZehuesDxBMmMqUiA`）；再次执行按 `remark` 识别并 `PUT` 更新，未重复创建 | ✅ 幂等 |
| 76 | 面板元素 `name` 的语义 | 文档：`type=command` 时点击后填入输入框 | **已确认**：群聊面板点开后显示指令与描述，点击后填入输入框 | ✅ |
| 77 | 单聊底部自定义菜单 | 全局菜单，≤10 项 | **已确认**：私聊窗口底部出现 5 个按钮 | ✅ |
| 78 | 入群 / 加好友欢迎菜单 | — | **已确认**：机器人被移出后重新拉入群，立即收到「QPush 已加入本群」+ 4 个按钮；该群未开启主动推送仍成功送达 | ✅ 走 `event_id` 被动窗口，不受权限墙影响 |
| 79 | 令牌创建/撤销的二次确认 | — | 待实测：点「创建推送地址」应先出确认；点「确认创建」才返回 URL；撤销同理 | ⏳ |
| 80 | 按钮级的权限区分 | 文档：`permission.type` 0/1/2 | **已确认**：普通群友（用户B）点击 bind/unbind 被拦截，查询类按钮正常可用 | ✅ |
| 81 | Webhook `op=13` 回调验证签名 | 以 Bot Secret repeat 至 32 字节作 ed25519 seed | **平台真实验证通过**：05:16:23 收到 `op=13`（`CF-Connecting-IP=106.55.200.246`，UA=`QQBot-Callback`），管理台验证成功 | ✅ |
| 84 | `BOT_SECRET` 与 `APP_SECRET` 的关系 | 文档只写「Bot Secret」 | 官方 SDK 的 webhook 验签与 `op=13` 均使用 `AppSecret`，无独立 BotSecret 字段 | ✅ **已移除 `BOT_SECRET` 配置**，统一使用 `APP_SECRET` |
| 82 | Webhook `op=0` 的 ACK 格式 | 官方 SDK 返回 `{"op":12,"d":0}` | **平台真实事件已通过**：05:17:22 收到 `C2C_MESSAGE_CREATE`（`source=webhook`），ACK 返回后平台未重推 | ✅ |
| 85 | 配置 webhook 后 WS 是否仍收事件 | — | WS 持续心跳、**未断线**（中断次数 0），但业务事件（消息、互动）**只从 webhook 到达**，WS 无副本 | ✅ 双通道可并存；投递由 webhook **独占** |
| 88 | **webhook 不可达时平台是否回退 WS** | — | 关闭 cloudflared 后发送 QQ 消息：webhook 无请求（预期），WS **仍在线但未收到任何事件**，用户侧无回复 | ❌ **不会自动回退**：回调地址配置后，WS 不再是备用投递通道 |
| 89 | 恢复隧道后是否补发掉线期间的事件 | 重启 cloudflared（health 恢复 200）后观察 60 秒 | 掉线期间的事件**均未补发** | ✅ **结论：Webhook 无重试/补发；WebSocket 有 Resume 补发** |
| 90 | 入站通道对第三方推送的影响 | — | 第三方通知走 `/h/{token}` → 我们主动调 QQ OpenAPI，**与入站通道无关**；入站（WS/Webhook）只承载命令、按钮、openid 采集 | ✅ 入站故障只影响管理交互，不影响通知投递 |
| 91 | 图文卡片 `msg_type=8` 发送 | 官方 `tuwen` 卡片 | **发送成功**：`status=ok`、`fallback=false`、`attempts=1`、耗时 2065ms（QQ 需下载图片） | ✅ |
| 92 | 卡片发送失败自动降级 | — | 图片地址无效 → QQ 返回 **`40034141`**（文档未收录）→ 铺平为纯文本重发成功：`fallback=true`、`attempts=2` | ✅ 降级链有效 |
| 93 | 卡片字段本地校验 | title 1–50、desc 1–200、url/pic_url 必须 https ≤1024 | 单元测试覆盖空标题/空描述/http 链接等非法输入 | ✅ |
| 94 | 消息撤回（单聊 / 群聊） | `DELETE /v2/users/{openid}/messages/{message_id}`、`DELETE /v2/groups/{openid}/messages/{message_id}`；发送超过 2 分钟不可撤回 | 私聊与群聊均实测成功：发送响应返回消息 ID，1 分钟后自动撤回，客户端显示「云笺撤回了一条消息」 | ✅ 含 token 的消息 1 分钟后撤回；任务落库，重启后可在时限内补撤 |
| 95 | 内联键盘容量 | 文档：最多 5 行，每行最多 5 个按钮 | 10 行按钮 → `40034029 内联键盘行/列超限`；5×5（25 个按钮）发送成功且客户端完整渲染 | ✅ 上限为 5×5；代码 `maxKeyboardRows=5` |
| 96 | 按钮分组 / 样式 / Modal / 指令按钮 | `group_id`、`render_data.style`、`action.modal`、`action.enter` | 私聊实机：同组按钮点击后其余变灰；style 0/1/3/4 渲染正常；Modal 二次确认正常；单聊指令按钮 `enter=true` 直接发送 | ✅ 四项全部有效 |
| 97 | `card.content` 子字段是否必填 | 文档：`type=tuwen` 时必须包括 title/description/url/pic_url | 缺任一字段均返回 `40011021 请求参数card.content.<字段>无效`；空 content 返回 `40011021 请求参数card.content无效`；发送时不带 `card.type` 返回 `305011 card msg is nil` | ✅ 四个子字段全部必填；`card.type` 入站可省略，**出站平台仍要求** |
| 98 | Markdown 图片语法 | 文档示例为带尺寸的 `[image: text #208px #320px]` / 模板 `![img#618px #249px](url)` | `![头像#120px #120px](url)` 正常渲染；`![头像](url)` **完全不解析**，原样显示 `[头像]`；`![头像#0 #0](url)` 按原图比例自动缩放 | ✅ 尺寸不可省略；缺失时程序自动补 `#0 #0` |
| 99 | Markdown 图片格式 | 文档未列出支持格式 | SVG 图片实测无法显示（JPEG / PNG 正常） | ⚠️ 不支持 SVG；上游应使用位图格式（png / jpeg / gif） |
| 100 | 图文卡片 `40034141`（图片转存失败）的原因 | `pic_url` 需公网可访问的图片 | 对照实验（同一卡片只换 pic_url）：机器人头像 / `q1.qlogo.cn` / dummyimage PNG → 成功；`picsum.photos` → `40034141`；SVG → `40034141`；http 头像 → 成功 | ⚠️ 失败原因是 QQ 下载或解码图片失败（不可达 / 404 / SVG），与卡片结构无关；http 实测也被接受 |
| 86 | Webhook 投递互动事件 | — | 05:21 连续 3 条 `INTERACTION_CREATE`（/help、/bind、/bind 确认）全部经 webhook 到达并处理成功 | ✅ 互动事件也走 webhook |
| 87 | 端到端延迟（平台回调 → 处理完成） | — | 三条互动分别约 510ms / 229ms / 353ms | ✅ 含调用 QQ 发消息接口的耗时 |
| 83 | WS 与 Webhook 并存 | — | **已测**：两者可同时存在，但事件只经 webhook 投递，未出现双推 | ✅ 无重复 |

### 1.8 目标信息接口（昵称 / 群名）

| # | 项目 | 文档描述 | 实测结果 | 结论 |
|---|---|---|---|---|
| 101 | `GET /v2/users/{openid}/info` 的 `username` | 返回用户名，10 QPS | 两个用户样本均返回非空 `username`（已脱敏）与 `allow_proactive_msg` | ✅ 可作为用户目标 `display_name` |
| 102 | `GET /v2/groups/{group_openid}/info` 的 `group_name` | 返回群名称等，**30 QPM**，文档标注仅白名单机器人可用（`11253`） | 本机器人实测可调用：返回非空 `group_name`、`group_member_num`、`group_class_text`，未出现 `11253` | ✅ 可作为群目标 `display_name`；代码仍需容忍 `11253` |

**关于 01:33 的异常值**：同一群在未改动「主动发言」开关的情况下，接口曾返回 `true` 并允许发送，随后又变回 `false`。
第 58、59 项证明**角色切换不会影响 `allow`**，因此该异常最可能是**接口状态同步延迟/缓存不一致**，**无法复现，也不应作为逻辑依据**。


**结论**：

1. **群聊与单聊使用同一错误码** `40034105`，行为一致：`allow_proactive_msg=false` → 拒绝。
2. **开发者豁免只适用于「开发者本人作为私聊接收者」**，对群聊**不生效**。
3. **管理员身份不豁免**：`member_role=admin` 且 `allow_proactive_msg=false` 时仍返回 `40034105`（第 57 项）。`allow` 是唯一权威。
   - 01:33 那次成功，是因为当时接口值确实为 `true`；**疑似「设为管理员时自动开启了主动推送，但 UI 未重新渲染」**，这是 UI 状态不可信的又一例证。
4. **新群刚入群时 `recv_msg_setting` 为空串**，解析必须容忍空值（不等于 `only_mention`）。
5. 之前"关闭群主动推送后仍发送成功"的异常，实为**开关当时并未真正关闭**（接口返回 `true`），并非豁免。

**接收模式映射（全部实测）**：

| `recv_msg_setting` | 客户端模式 |
|---|---|
| `only_mention` | 仅 @ 机器人 |
| `all` | 全量接收 |
| `mention_and_context` | 获取@机器人的最近 10 条消息 |
| `""`（空串） | 刚入群、尚未设置 |

---

## 2. 待实测项

| # | 项目 | 需要触发什么 | 关注点 |
|---|---|---|---|
| 28 | 纯文本含裸 URL 是否被拦 | 群里发送含裸 URL 的 `msg_type=0` | 是否触发 `40054010`（与 Markdown 内链接区分） |
| 29 | 消息长度上限 | 发送超长文本 | 错误码与实际阈值 |
| 30 | 普通用户默认开关状态 | 用第三个全新账号（未做过任何设置）直接发主动消息 | 默认是开还是关 |
| 31 | `mention_and_context` 映射 | 群切到「最近10条」后执行 `qpush inspect --group` | 是否为 `mention_and_context` |
| 32 | 「设为管理员」是否会自动开启主动推送 | 关闭管理员 → 确认 `allow=false` → 再开启管理员 → 立即 `inspect` | **已测（第 59 项）：不会** ✅ |
| 33 | `FRIEND_ADD` / `FRIEND_DEL` | 添加 / 删除机器人好友 | 是否触发、字段结构 |
| 34 | **隔离「@ 前缀」的成因** | 在 825F（仅@ + 普通成员）：① 只把群切到全量模式再 @ 机器人；② 只把机器人设为管理员再 @ 机器人 | 哪种变化能让前缀消失：事件类型 or 机器人角色 |
| 34 | 「最近10条」模式的**非 @** 消息 | 该模式下发闲聊 | 是否也推送 `GROUP_MESSAGE_CREATE` |
| 35 | Webhook `op=13` 验证 | 管理台填回调地址 | Ed25519 签名流程是否如文档 |
| 36 | Webhook `op=12` ACK | 接收真实推送 | 不回 ACK 的重推间隔 |
| 37 | WS 与 Webhook 并存 | 管理台启用 webhook 后保留 WS | WS 是否断、事件是否双推 |

---

## 3. 如何新增一条实测记录

1. 运行 `mise exec -- env LOG_LEVEL=debug ./bin/qpush serve`
2. 在 QQ 侧触发对应操作
3. 查看日志 `收到事件` 与 `data/raw-events/*.json`
4. 把真实字段补进上表，并据此修改解析代码
5. 若与文档不符，标注 ⚠️ 并在 `docs/DESIGN.md` 对应章节修正

---

## 4. 安全约束（实测中已发现）

- **Identify / Resume 载荷包含 `access_token`，禁止写入日志**。`ws 发送` 日志只记录 `op` 与字节数。
- 群事件的 `message_scene.ext` 含 `auth_token`，**原始载荷不得对外分享**。
- 原始载荷目录 `data/raw-events/` 含 openid、昵称、头像鉴权参数，**已加入 `.gitignore`**。
- `config.Redacted()` 只输出脱敏后的密钥（形如 `ag****DZ`）。
