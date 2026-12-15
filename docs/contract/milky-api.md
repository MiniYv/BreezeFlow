# Milky 1.0 协议适配说明

BreezeFlow 内置 [Milky 1.0](https://milky.ntqqrev.org/) 协议适配层，与 OneBot v11 共享同一个底层会话引擎（`internal/onebot.Engine`），可同时对外提供 OneBot v11 与 Milky 1.0 接口。

## 默认端点

当实例配置中的 `milky.enabled` 为 `true` 时（默认监听 `127.0.0.1:3002`，前缀 `prefix` 默认为空）：

| 传输方式 | 地址 | 说明 |
| --- | --- | --- |
| HTTP API | `POST http://127.0.0.1:3002/api/{endpoint}` | JSON 请求体，返回 `{ status, retcode, data, message }` |
| WebSocket 事件 | `ws://127.0.0.1:3002/event` | 实时推送 Milky 事件信封，同时支持带 `echo` 的动作调用 |
| SSE 事件流 | `GET http://127.0.0.1:3002/event` | `text/event-stream`，按 `event: milky_event` 推送事件 |
| Webhook 推送 | `milky.webhookUrls` | 异步将事件 JSON POST 到指定回调地址 |

若配置了 `milky.accessToken`，所有请求需携带：

- Header：`Authorization: Bearer <accessToken>`
- 或 Query：`?access_token=<accessToken>`

也可以在 WebUI 的「实例管理 → 适配器服务」中动态添加类型为 `milky` 的多端口实例。

## 配置示例

```json
"milky": {
  "enabled": true,
  "host": "127.0.0.1",
  "port": 3002,
  "prefix": "",
  "accessToken": "",
  "webhookUrls": []
}
```

## 已实现的 API 端点

- **系统与身份**：`get_login_info`、`get_impl_info`、`get_user_profile`、`get_friend_list`、`get_friend_info`、`get_group_list`、`get_group_info`、`get_group_member_list`、`get_group_member_info`、`get_cookies`、`get_csrf_token`
- **消息**：`send_private_message`、`send_group_message`、`recall_private_message`、`recall_group_message`、`get_message`、`get_history_messages`、`get_resource_temp_url`、`mark_message_as_read`
- **好友**：`send_friend_nudge`、`send_profile_like`
- **群组管理**：`set_group_name`、`set_group_member_card`、`set_group_member_admin`、`set_group_member_mute`、`set_group_whole_mute`（别名 `set_group_mute`）、`kick_group_member`、`quit_group`（别名 `leave_group`）、`send_group_nudge`、`accept_group_request`、`reject_group_request`、`accept_group_invitation`、`reject_group_invitation`
- **文件**：`get_private_file_download_url`、`get_group_file_download_url`

## 事件映射

事件采用统一信封 `{ time, self_id, event_type, data }`：

- `message_receive`（`message_scene`: `friend` / `group` / `temp`，双向段映射：`text`、`mention`、`mention_all`、`face`、`reply`、`image`、`record`、`video`、`file`、`market_face`、`forward`、`light_app`、`xml`）
- `message_recall`
- `friend_nudge` / `group_nudge`
- `group_member_increase` / `group_member_decrease`
- `group_mute` / `group_whole_mute`
- `group_admin_change` / `group_name_change` / `group_essence_message_change` / `group_message_reaction`
- `friend_request` / `group_join_request` / `group_invitation` / `bot_offline`
