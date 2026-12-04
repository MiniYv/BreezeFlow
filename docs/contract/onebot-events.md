# 契约：OneBot v11 事件投影

描述"对外表现什么行为"。字段名遵循 OneBot v11 公开规范；字段值与触发时机来源于
参考实现的对外表现，但由本工程独立设计类型与实现。

## 1. 信封

所有事件都带：`time`（秒）、`self_id`（本实例账号）、`post_type`。

`post_type` 取值：`message`、`message_sent`、`notice`、`request`、`meta_event`。

## 2. message

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `message_type` | `private` \| `group` | |
| `sub_type` | `friend` \| `group` \| `normal` | 私聊好友/临时会话，群聊固定 `normal` |
| `message_id` | int32（可负） | 见 ADR 0003 |
| `message_seq` | int | 宿主序列，可能为 0 |
| `user_id` | int | 发送者 |
| `message` | array \| string | 由适配器 `messageFormat` 决定；string 形式为 CQ 码 |
| `raw_message` | string | CQ 码 |
| `font` | int | 固定 0 |
| `sender` | object | 见下 |
| `group_id` | int | 仅群聊与临时会话 |
| `group_name` | string | 仅群聊，可能为 `""` |
| `anonymous` | null | 固定 null |
| `target_id` | int | 仅 `message_sent` 且会话对端 ≠ self 时出现 |

`sender`：

- 私聊：`{user_id, nickname, sex:"unknown", age:0}`；临时会话额外 `group_id`。
- 群聊：`{user_id, nickname, card, role, sex:"unknown", age:0}`，`role` ∈
  `owner`/`admin`/`member`，缺失时为 `member`。

`message_sent`：当发送者 == self 时使用。默认不下发（`reportSelfMessage=false`），
开启后事件其余字段与 `message` 相同。

## 3. notice

通用字段：`notice_type`，其余按类型。

| `notice_type` | `sub_type` | 关键字段 |
| --- | --- | --- |
| `group_increase` | `approve` \| `invite` | `group_id`,`operator_id`,`user_id`,`invitor_id`,`invitor_status`(`known`/`unknown`) |
| `group_decrease` | `leave` \| `kick` \| `kick_me` \| `disband` | `group_id`,`operator_id`,`user_id` |
| `group_ban` | `ban` \| `lift_ban` | `group_id`,`operator_id`,`user_id`,`duration`（0 表示解禁） |
| `group_admin` | `set` \| `unset` | `group_id`,`user_id` |
| `friend_recall` | — | `user_id`,`message_id` |
| `group_recall` | — | `group_id`,`operator_id`,`user_id`(作者),`message_id` |
| `notify` | `poke` | `group_id`(群戳时),`user_id`,`sender_id`(私聊),`target_id`,`action`,`suffix`,`action_img_url` |
| `notify` | `title` | `group_id`,`user_id`,`title` |
| `notify` | `group_name` | `group_id`,`user_id`(操作者),`name_new` |
| `notify` | `input_status` | `user_id`,`event_type`(1/3),`status_text` |
| `notify` | `profile_like` | `operator_id`,`operator_nick`,`times` |
| `essence` | `add` \| `delete` | `group_id`,`sender_id`,`operator_id`,`message_id`,`message_seq`,`random` |
| `group_upload` | — | `group_id`,`user_id`,`file{id,name,size,busid}` |
| `group_card` | — | `group_id`,`user_id`,`card_new`,`card_old` |
| `group_msg_emoji_like` | `add` \| `remove` | `group_id`,`user_id`,`operator_id`,`message_id`,`message_seq`,`likes[{emoji_id,count}]` |
| `friend_add` | — | `user_id` |
| `bot_offline` | — | `user_id`(self),`tag`,`message` |

`group_decrease` 的 `kick_me`：被移出者为本实例账号。

## 4. request

| `request_type` | 字段 |
| --- | --- |
| `friend` | `user_id`,`comment`,`flag` |
| `group` | `sub_type`(`add`/`invite`),`group_id`,`user_id`,`invited_id`(invite 且已知),`comment`,`flag` |

`flag` 为不透明字符串，必须原样回传给 `set_friend_add_request` /
`set_group_add_request`。当前动作注册表实现了 `set_group_add_request`；好友加好友请求处理动作未注册。

## 5. meta_event

- `meta_event_type=lifecycle`，`sub_type` ∈ `connect` / `enable` / `disable`。
  - `connect`：WS 客户端连上后立即发送（仅该连接）。
  - `enable`：实例开始接受 action 后广播。
  - `disable`：实例停止接受 action 前广播（尽力送达）。
- `meta_event_type=heartbeat`，字段 `status{online,good}`, `interval`（毫秒，30000），
  `time`。每 30s 广播一次；连接空闲不发送则视为死亡（服务端主动断开）。

## 6. 段（message 数组元素）

| `type` | `data` |
| --- | --- |
| `text` | `{"text"}` |
| `at` | `{"qq"}`，`qq="all"` 表示全体 |
| `face` | `{"id"}` |
| `reply` | `{"id"}`（无法解析时省略该段） |
| `image` | `{"file","url","sub_type","summary"}`，`file` 可为 URL 或 file_id |
| `record` | `{"file","url"}` |
| `video` | `{"file","url"}` |
| `file` | `{"file","name","file_size"}` |
| `forward` | `{"id"}` |
| `json` | `{"data"}` |
| `xml` | `{"data"}` |
| `markdown` | `{"data":{"content"}}`；同时追加一个 `text` 段承载纯文本 |
| `mface` | `{"emoji_id","summary"}` |
| `poke` | `{"type":"poke","data":{"id":""}}` |

未知段：`{"type":"text","data":{"text":""}}` 不生成；而是跳过并记录
`segment_unknown`，保证 `message` 数组只含已声明类型。
`message` 为空时仍下发事件（`message=[]`）。

## 7. CQ 码（`raw_message` / `messageFormat=string`）

- 转义：`&`→`&amp;`、`[`→`&#91;`、`]`→`&#93;`、`,`→`&#44;`。
- 格式：`[type,key=value,...]`；`text` 段输出裸文本。
- 解析：`[CQ:type,key=value]` 与上述转义同时支持；未知 CQ 类型转为 `text` 保留原文。

## 8. 触发时机

- 事件按到达顺序投递，单实例内同一连接保序；跨连接不保序。
- 实例 `disable` 后不再投递业务事件，只允许 `meta_event=lifecycle/disable`。
- 事件投递失败（客户端写失败）不影响其他客户端；断开连接不重放。
