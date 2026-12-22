# OneBot 12 支持

BreezeFlow 可以在同一个运行时上同时提供 OneBot 11 与 OneBot 12 两种接口。协议版本按适配器单独设置，互不影响。

## 启用

在实例的 `onebot.http`、`onebot.ws` 或 `servers[]` 条目上加 `protocol` 字段：

```json
{
  "onebot": {
    "http": { "enabled": true, "host": "127.0.0.1", "port": 3000, "protocol": "12" },
    "ws":   { "enabled": true, "host": "127.0.0.1", "port": 3001, "protocol": "11" }
  }
}
```

- `protocol` 省略或为 `"11"`：原有 OneBot 11 行为，`messageFormat` 决定 `array` 还是 CQ 字符串。
- `protocol` 为 `"12"`：事件、动作、返回码都换成 V12 形状；`messageFormat` 被忽略，消息段固定为数组。
- 面板的适配器编辑框里有「协议版本」下拉框，对应同一个字段。
- 这段内容位于 `config/instances/<实例ID>/instance.json`，面板保存时写的是同一个文件。

## 事件

V12 事件以 `type` + `detail_type` + `sub_type` 描述，所有 ID 是字符串，`time` 是浮点秒，非元事件带 `self`：

```json
{
  "id": "m8x2k1-7",
  "time": 1700000000,
  "type": "message",
  "detail_type": "group",
  "sub_type": "",
  "self": { "platform": "qq", "user_id": "10001" },
  "message_id": "1234567890",
  "message": [{ "type": "text", "data": { "text": "hi" } }],
  "alt_message": "hi",
  "group_id": "30001",
  "user_id": "10002",
  "qq.nickname": "bob"
}
```

标准事件映射：

| 内部事件 | V12 `type` / `detail_type` |
| --- | --- |
| 好友消息 | `message` / `private` |
| 群消息 | `message` / `group` |
| 临时会话 | `message` / `private`，`sub_type` 为 `qq.temp`，来源群在 `qq.group_id` |
| 群成员增加 | `notice` / `group_member_increase`（`join` / `invite`） |
| 群成员减少 | `notice` / `group_member_decrease`（`leave` / `kick` / `qq.kick_me` / `qq.disband`） |
| 群消息撤回 | `notice` / `group_message_delete`（`recall` / `delete`） |
| 私聊消息撤回 | `notice` / `private_message_delete` |
| 好友增加 | `notice` / `friend_increase` |

其余 QQ 侧事件走扩展：`qq.group_ban`、`qq.group_admin`、`qq.group_essence`、`qq.group_file_upload`、`qq.group_reaction`、`qq.group_card_change`、`qq.group_title_change`、`qq.group_name_change`、`qq.input_status`、`qq.profile_like`、`qq.poke`、`qq.bot_offline`。

OneBot 12 标准没有定义 request 事件的 detail_type，因此好友请求与加群请求分别是 `request` / `qq.friend_request`、`request` / `qq.group_invite`、`request` / `qq.group_add_request`。等待标准 request 事件的框架需要按这个前缀识别。

消息段映射：`text`、`mention`、`mention_all`、`image`、`voice`、`video`、`file`、`reply` 为标准段；`face`、`forward`、`json`、`xml`、`markdown`、`mface`、`poke` 为 `qq.*` 扩展段。图片、语音等段的 `file_id` 是 QQ 侧文件标识，原始地址放在扩展字段 `qq.url`。

## 动作

标准动作：

| 动作 | 说明 |
| --- | --- |
| `send_message` | `detail_type` 为 `private` / `group`；`message` 支持段数组、单个段或纯字符串 |
| `delete_message` | 按字符串 `message_id` 撤回 |
| `get_self_info` | 当前账号 |
| `get_user_info` | 用户信息 |
| `get_friend_list` | 好友列表 |
| `get_group_info` | 单个群 |
| `get_group_list` | 群列表 |
| `get_group_member_info` | 群成员信息 |
| `get_group_member_list` | 群成员列表 |
| `set_group_name` | 修改群名 |
| `leave_group` | 退群 |
| `get_status` | `{ good, bots: [{ self, online }] }` |
| `get_version` | `{ impl, version, onebot_version }` |
| `get_supported_actions` | 已实现动作名列表 |
| `get_latest_events` | 事件轮询，`limit` 与 `timeout` 秒 |

QQ 侧操作以扩展动作提供：`qq.set_group_ban`、`qq.set_group_kick`、`qq.set_group_admin`、`qq.set_group_card`、`qq.set_group_whole_ban`、`qq.set_group_add_request`、`qq.send_poke`、`qq.send_like`、`qq.get_msg`、`qq.get_group_msg_history`、`qq.get_private_msg_history`、`qq.get_group_file_url`、`qq.get_private_file_url`、`qq.can_send_image`、`qq.can_send_record`、`qq.inject_message`、`qq.set_qq_avatar`。参数与 OneBot 11 同名动作一致，只是 ID 用字符串传入。

`channel` / `guild` 相关动作返回 `10004 Unsupported Param`；`location` 等标准里存在但 QQ 侧无法发送的段返回 `10005 Unsupported Segment`。

## 返回码

响应信封为 `{ status, retcode, data, message, echo }`，`status` 只有 `ok` / `failed`。使用到的返回码：

| 返回码 | 含义 |
| --- | --- |
| `0` | 成功 |
| `10001` | 请求格式错误 |
| `10002` | 不支持的动作 |
| `10003` | 参数缺失或类型错误 |
| `10004` | 不支持的参数语义（如 `channel`） |
| `10005` | 不支持的消息段 |
| `10006` | 消息段参数错误 |
| `20002` | 内部执行异常 |
| `34000` | 平台侧错误 |
| `35000` | 逻辑错误（如目标不存在） |

## 连接

- HTTP：只接受 `POST /`，`Content-Type` 为 `application/json`；动作失败仍在 `200` 响应里用 `retcode` 表示。鉴权失败 `401`，路径不符 `404`，方法不符 `405`，不支持的 `Content-Type`（如 MessagePack）`415`。
- 正向 WebSocket：路径固定为配置的根路径，不接受 V11 的 `/api`、`/event` 后缀；连接后的第一帧是 `meta.connect`，带 `version.onebot_version = "12"`。
- 反向 WebSocket：握手头为 `User-Agent: OneBot/12 (qq) BreezeFlow` 与 `Sec-WebSocket-Protocol: 12.breezeflow`；不再发送 V11 的 `X-Self-ID` 与 `X-Client-Role`。
- 心跳为 `meta.heartbeat`，`interval` 单位为毫秒；`get_latest_events` 依赖进程内的最近 256 条事件缓冲，重启后清空。

## 已知边界

- 不支持 MessagePack，只支持 JSON。
- 不支持 `channel` / `guild`。
- `get_latest_events` 返回的是缓冲区里最新的若干条事件，不做游标去重；同一批事件可能被重复取到。
- 事件 `id` 只在单次进程运行内唯一。
