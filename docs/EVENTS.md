# 实测事件载荷参考

> 本文档记录 **QQ 开放平台真实推送**的事件结构，全部来自实机采集。
> 用途：写解析代码、排查线上问题时对照，**不要以官方文档为唯一依据**（差异见 `docs/VERIFIED.md`）。
>
> 采集环境：2026-12-08，AppID `1905415188`，机器人「云笺」
> 原始样本：`data/raw-events/*.json`（本地，已 gitignore，含未脱敏数据）
>
> **本文档中的样本已脱敏**：openid、群 openid、昵称、头像、`auth_token` 等均替换为占位符或删除。

---

## 1. 统一信封

所有 WebSocket / Webhook 事件都是这个外层结构：

```json
{
  "op": 0,
  "s": 3,
  "t": "GROUP_ADD_ROBOT",
  "id": "GROUP_ADD_ROBOT:d15cce18-b526-47d5-ba22-ce08a5347ac6",
  "d": { }
}
```

| 字段 | 类型 | 说明 |
|---|---|---|
| `op` | int | `0` = Dispatch（事件）；`13` = 回调地址验证（仅 Webhook）；`10/11` 等为连接控制 |
| `s` | int | 序列号，心跳需回传最新值 |
| `t` | string | 事件名 |
| `id` | string | 事件 ID，形如 **`TYPE:hash`** 或 `TYPE:uuid`；**用于去重** |
| `d` | object | 事件体，结构随 `t` 变化 |

**注意**：

- `id` **不是**消息 ID。消息 ID 在 `d.id` 里，形如 `ROBOT1.0_...!!`，用于被动回复与撤回。
- `READY` 事件**没有顶层 `id`**，去重需退化为载荷哈希。

---

## 2. `READY`

```json
{
  "op": 0,
  "s": 1,
  "t": "READY",
  "d": {
    "version": 1,
    "session_id": "73db01b9-8ba2-4982-9442-1e0f86665451",
    "user": {
      "id": "17965295349143926264",
      "username": "云笺",
      "bot": true,
      "status": 1
    },
    "shard": [0, 1]
  }
}
```

| 字段 | 说明 |
|---|---|
| `d.session_id` | 断线重连时用于 `Resume` |
| `d.user.bot` | 此处**有** `bot: true`（与 `/users/@me` 不同） |
| `d.user.status` | 文档未提及，实测存在 |

---

## 3. `C2C_MESSAGE_CREATE`（单聊）

```json
{
  "op": 0,
  "s": 2,
  "t": "C2C_MESSAGE_CREATE",
  "id": "C2C_MESSAGE_CREATE:wjrzgu1ver150lrjr0eiakstl6alkfdzvv1pucywhptfuohchhcigml0xmisoz2",
  "d": {
    "author": {
      "avatar": "https://thirdqq.qlogo.cn/<redacted>",
      "bot": false,
      "id": "USER_OPENID_B",
      "union_openid": "",
      "user_openid": "USER_OPENID_B",
      "username": "用户B"
    },
    "content": "给这个账号，测试一下主动消息推送",
    "id": "ROBOT1.0_f7CniReDIaO2uyu1g61s6uOSZ89vCwlpwqmMQwMTSfX...",
    "message_scene": {
      "ext": [
        "msg_idx=<redacted>..."
      ],
      "source": "default"
    },
    "message_type": 0,
    "timestamp": "2026-12-08T01:02:56+08:00"
  }
}
```

**关键点**：

- **没有顶层 `openid` 字段**。用户标识取 `d.author.user_openid`（与 `author.id` 同值）。
- 没有 `member_openid`、`mentions`、`group_openid`。
- `id` 为消息 ID，可用于被动回复（`msg_id`），有效期 60 分钟 / 最多 4 次。

---

## 4. `GROUP_AT_MESSAGE_CREATE`（群里 @ 机器人）

```json
{
  "op": 0,
  "s": 3,
  "t": "GROUP_AT_MESSAGE_CREATE",
  "id": "GROUP_AT_MESSAGE_CREATE:jftmpxydhu7zgueywb3uicdclbx9sbazincy5bs8sfcb3ifop7ft9skolij8yha",
  "d": {
    "author": {
      "avatar": "https://thirdqq.qlogo.cn/<redacted>",
      "bot": false,
      "id": "USER_OPENID_A",
      "member_nickname": "用户A",
      "member_openid": "USER_OPENID_A",
      "member_role": "owner",
      "union_openid": "",
      "username": "用户A"
    },
    "content": " 仅at模式群聊消息",
    "group_id": "GROUP_OPENID_A",
    "group_openid": "GROUP_OPENID_A",
    "id": "ROBOT1.0_JfTmp.xydHu7ZgueYwb3UnQn3PuggAb1c06udLyYbN35DFH...",
    "message_scene": {
      "ext": [
        "msg_idx=<redacted>...",
        "auth_token=<redacted>"
      ],
      "source": "default"
    },
    "message_type": 0,
    "timestamp": "2026-12-08T00:39:45+08:00"
  }
}
```

**关键点**：

- `content` 已剥离 `@机器人` 前缀，但**残留一个前导空格**（注意 `" 仅at模式..."`）。**必须 `TrimSpace`**。
- **没有 `mentions` 字段**（事件本身即代表 @）。
- `group_id` 与 `group_openid` **同值**，统一用 `group_openid`。
- `message_scene.ext` 里含 `auth_token`，**属敏感值**。

---

## 5. `GROUP_MESSAGE_CREATE`（全量模式）

### 5.1 非 @ 消息

```json
{
  "op": 0,
  "s": 4,
  "t": "GROUP_MESSAGE_CREATE",
  "id": "GROUP_MESSAGE_CREATE:jftmpxydhu7zgueywb3uhenvfoaphclaa4xep1vjybcb3ifop7ft9skolij8yha",
  "d": {
    "author": {
      "id": "USER_OPENID_A",
      "member_nickname": "用户A",
      "member_openid": "USER_OPENID_A",
      "member_role": "owner",
      "union_openid": "",
      "username": "用户A",
      "bot": false,
      "avatar": "https://..."
    },
    "content": "全量模式非at消息",
    "group_id": "GROUP_OPENID_A",
    "group_openid": "GROUP_OPENID_A",
    "id": "ROBOT1.0_JfTmp.xydHu7ZgueYwb3UoAfnaC.9pIJ91h5hzL3ziweGy...",
    "message_scene": {
      "ext": ["msg_idx=<redacted>...", "auth_token=<redacted>"],
      "source": "default"
    },
    "message_type": 0,
    "timestamp": "2026-12-08T00:40:14+08:00"
  }
}
```

- **完全没有 `mentions` 字段**（不是空数组）。解析必须容忍缺失。

### 5.2 @ 机器人消息

```json
{
  "op": 0,
  "s": 5,
  "t": "GROUP_MESSAGE_CREATE",
  "id": "GROUP_MESSAGE_CREATE:jftmpxydhu7zgueywb3ukkkavsw9no3cu647vfbxbcb3ifop7ft9skolij8yha",
  "d": {
    "author": {
      "id": "USER_OPENID_A",
      "member_nickname": "用户A",
      "member_openid": "USER_OPENID_A",
      "member_role": "owner",
      "username": "用户A",
      "bot": false
    },
    "content": "<@BOT_MEMBER_OPENID> 全量模式at消息",
    "group_id": "GROUP_OPENID_A",
    "group_openid": "GROUP_OPENID_A",
    "id": "ROBOT1.0_JfTmp.xydHu7ZgueYwb3Un7Vg1DoswGuAUN-46cm6nvKD...",
    "mentions": [
      {
        "bot": true,
        "id": "BOT_MEMBER_OPENID",
        "is_you": true,
        "member_nickname": "云笺",
        "member_openid": "BOT_MEMBER_OPENID",
        "member_role": "member",
        "scope": "single",
        "username": "云笺"
      }
    ],
    "message_scene": { "ext": ["msg_idx=...", "auth_token=<redacted>"], "source": "default" },
    "message_type": 0,
    "timestamp": "2026-12-08T00:40:27+08:00"
  }
}
```

**关键点**：

- `content` 中 @ 被替换为 **`<@member_openid>`**；`@全体` 为 `<@all>`。
- **`<@...>` 里是 `member_openid`，不是机器人 `id`**（`BOT_MEMBER_OPENID` vs `17965295349143926264`）。
- 判断「@的是我」**只能看 `mentions[].is_you`**。
- `scope`：`single` = 指定 @；`all` = @全体。
- 全量模式下，@ 消息走 `GROUP_MESSAGE_CREATE`，**不会**同时产生 `GROUP_AT_MESSAGE_CREATE`。

---

## 6. `GROUP_ADD_ROBOT`（机器人被拉进群）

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

- `op_member_openid`：拉机器人进群的成员。
- **只有 `group_openid`，没有群名**。群名需要通过其他接口获取。
- `timestamp` 为 **Unix 秒整数**，与其他事件的 RFC3339 字符串不同。

---

## 7. 事件与接收模式对照（实测）

| 客户端模式 | `recv_msg_setting` | @消息事件 | 普通消息事件 |
|---|---|---|---|
| 仅 @ 机器人 | `only_mention` | `GROUP_AT_MESSAGE_CREATE` | ❌ 不推送 |
| 全量接收 | `all` | `GROUP_MESSAGE_CREATE` | `GROUP_MESSAGE_CREATE` |
| 最近 10 条 | `mention_and_context` | `GROUP_AT_MESSAGE_CREATE` | ⏳ 待补测 |
| 刚入群未设置 | `""` | 同「仅 @」 | ❌ 不推送 |

---

## 8. 字段速查

### `d.author`（单聊）

| 字段 | 示例 | 说明 |
|---|---|---|
| `id` | `USER_OPENID_B` | 用户标识 |
| `user_openid` | `USER_OPENID_B` | 与 `id` 同值，**单聊用它** |
| `union_openid` | `""` | 需特殊申请 |
| `username` | `用户B` | 昵称 |
| `bot` | `false` | 是否机器人 |
| `avatar` | `https://...` | 头像，含临时鉴权参数 |

### `d.author`（群聊）

| 字段 | 示例 | 说明 |
|---|---|---|
| `id` | `USER_OPENID_A` | 用户标识 |
| `member_openid` | `USER_OPENID_A` | 群成员标识，**群聊用它** |
| `member_nickname` | `用户A` | 群内昵称 |
| `member_role` | `owner` / `admin` / `member` | 群内角色 |
| `union_openid` | `""` | 需特殊申请 |
| `username` / `bot` / `avatar` | — | 同上 |

### `d.mentions[]`（仅全量模式下 @ 时存在）

| 字段 | 说明 |
|---|---|
| `id` / `member_openid` | 被 @ 者的标识 |
| `is_you` | **是否 @ 的是当前机器人**（唯一可靠判据） |
| `scope` | `single` / `all` |
| `bot` | 被 @ 者是否机器人 |
| `member_role` / `member_nickname` / `username` | 展示用 |

### `d.message_scene`

| 字段 | 说明 |
|---|---|
| `source` | 实测为 `"default"` |
| `ext[]` | `msg_idx=...`（引用用）、`auth_token=...`（**敏感**） |

### 其他

| 字段 | 说明 |
|---|---|
| `d.id` | 消息 ID，`ROBOT1.0_...!!`，用于被动回复 |
| `d.message_type` | `0` = 文本；实测均为 0 |
| `d.timestamp` | RFC3339，如 `2026-12-08T00:39:45+08:00` |

---

## 9. `INTERACTION_CREATE`（按钮互动）

> 实测于 2026-12-08，经 **webhook** 投递（`source=webhook`）。WS 模式下结构相同。

### 9.1 单聊按钮点击

```json
{
  "op": 0,
  "s": 3,
  "t": "INTERACTION_CREATE",
  "id": "INTERACTION_CREATE:1b13d569-4610-4ab9-bc51-feecc5def6d4",
  "d": {
    "application_id": "1900000000",
    "chat_type": 2,
    "data": {
      "resolved": {
        "button_data": "/doctor",
        "button_id": "b_doctor"
      },
      "type": 11
    },
    "id": "1b13d569-4610-4ab9-bc51-feecc5def6d4",
    "scene": "c2c",
    "timestamp": "2026-12-08T04:04:09+08:00",
    "type": 11,
    "union_openid": "",
    "user_openid": "USER_OPENID_A",
    "version": 1
  }
}
```

### 9.2 群聊按钮点击

```json
{
  "op": 0,
  "s": 7,
  "t": "INTERACTION_CREATE",
  "id": "INTERACTION_CREATE:2c24e670-3b8c-4f21-9d64-3d83a1c8e9f0",
  "d": {
    "application_id": "1900000000",
    "chat_type": 1,
    "data": {
      "resolved": {
        "button_data": "/push show a305fbe9",
        "button_id": "b_a305fbe9"
      },
      "type": 11
    },
    "group_member_openid": "USER_OPENID_A",
    "group_openid": "GROUP_OPENID_A",
    "id": "2c24e670-3b8c-4f21-9d64-3d83a1c8e9f0",
    "scene": "group",
    "timestamp": "2026-12-08T04:05:00+08:00",
    "type": 11,
    "version": 1
  }
}
```

**关键点**：

| 字段 | 说明 |
|---|---|
| `d.id` | **interaction_id**，用于 `PUT /interactions/{id}`；**不带**事件名前缀 |
| 外层 `id` | 带 `INTERACTION_CREATE:` 前缀；用于发消息的 `event_id` |
| `d.type` | `11` = 消息按钮；`12` = 快捷菜单；其余类型无需回应 |
| `d.data.resolved.button_data` | 发送按钮时 `action.data` 的值（我们放的是命令文本） |
| `d.data.resolved.button_id` | 按钮 id |
| `d.scene` | `c2c` / `group` / `guild` |
| `d.user_openid` | 仅单聊有值 |
| `d.group_openid` / `d.group_member_openid` | 仅群聊有值 |

**易错点（实测返回 `40034025`）**：

```
PUT /interactions/{d.id}          ✅ 纯 UUID
发消息 body.event_id = 外层 id     ✅ INTERACTION_CREATE:xxx
发消息 body.event_id = d.id        ❌ 请求参数event_id无效
```

---

## 10. Webhook 传输层

### 10.1 平台请求头（`op=0` 事件推送）

```
POST /qq/events
User-Agent: QQBot-Callback
X-Bot-Appid: 1900000000
X-Signature-Ed25519: <128 hex>
X-Signature-Timestamp: 1725442341
Content-Type: application/json
```

> 经 Cloudflare Tunnel 时，`CF-Connecting-IP` 才是真实来源（实测为腾讯机房 IP）。

### 10.2 `op=13` 回调地址验证

请求（**没有签名头**）：

```json
{"op":13,"d":{"plain_token":"<随机串>","event_ts":"1725442341"}}
```

响应：

```json
{
  "plain_token": "<与请求相同>",
  "signature": "<ed25519 hex，对 event_ts+plain_token 签名>"
}
```

### 10.3 `op=0` 事件 ACK

平台期望我们在同一响应里确认收到：

```json
{"op":12,"d":0}
```

| `d` | 含义 |
|---|---|
| `0` | 处理成功，平台不再重推 |
| `1` | 处理失败，**平台会重试** |

> 实测：webhook **没有**投递失败后的补发机制（隧道断开期间的事件恢复后也不会补发）；WS 则有 Resume 补发。

---

## 11. 采集新样本的方法

```bash
# 1. 启动（debug 级别会打印载荷，并把完整帧写入 data/raw-events/）
mise exec -- env LOG_LEVEL=debug ./bin/qpush serve

# 2. 在 QQ 侧触发操作
#    私聊机器人 / 群里 @机器人 / 切换群模式 / 拉机器人进新群 ...

# 3. 查看
ls -lt data/raw-events/
python3 -m json.tool data/raw-events/<文件名>
```

**注意**：样本中含 openid、昵称、头像鉴权参数、`auth_token`，**不要提交到版本库或对外分享**。
