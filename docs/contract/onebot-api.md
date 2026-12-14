# OneBot v11 动作

BreezeFlow 使用 OneBot v11 的动作请求/响应信封。实际动作不在文档里维护一份固定全集，而是由运行时注册表返回。

## 请求

HTTP POST 或 WebSocket 请求体：

```json
{
  "action": "send_msg",
  "params": {
    "message_type": "private",
    "user_id": 123456,
    "message": "你好"
  },
  "echo": "request-1"
}
```

## 响应

```json
{
  "status": "ok",
  "retcode": 0,
  "data": {
    "message_id": 1
  },
  "echo": "request-1"
}
```

失败响应保留 `status`、`retcode`、`data`、`wording` 和 `echo` 字段；`data` 为 `null`，`wording` 说明失败原因。

常见返回码：

| retcode | 含义 |
| --- | --- |
| `0` | 成功 |
| `100` | 动作执行失败，例如消息不存在或 QQ 拒绝操作 |
| `1200` | 宿主超时或内部执行失败 |
| `1400` | 参数缺失、类型错误或 JSON 无效 |
| `1401` | HTTP/WebSocket 鉴权失败 |
| `1404` | 未知动作 |

## 查询当前动作

不要把文档中的动作表当作固定接口全集。完整动作清单（按分类分组、含参数与返回值）由 `cmd/genapidocs` 自动生成到 [API 动作清单](../api.md)，接口增删改后重跑生成器即同步更新。运行时调用：

```json
{
  "action": "bf_list_actions",
  "params": {}
}
```

返回当前构建实际注册的动作、分类、参数类型、是否必填、说明和返回值。MCP 的 `tools/list` 也从这个注册表动态生成工具。

动作还可以用以下调试接口判断属于标准 OneBot 动作还是 BreezeFlow 扩展：

```json
{
  "action": "bf_api_type",
  "params": {
    "action": "send_msg"
  }
}
```

## 当前实现的动作类别

当前源码注册表包含以下类别，具体名称和参数以 `bf_list_actions` 返回为准：

- 信息：登录信息、运行状态、版本、媒体能力
- 消息：私聊/群聊发送、消息查询、历史、撤回、文件地址
- 用户：陌生人资料、点赞、戳一戳
- 联系人：好友、群、群成员
- 群管理：踢人、禁言、改名片、管理员、退出群、加群请求
- QQ 头像：`set_qq_avatar`
- QQ 空间：资料、说说、图片、点赞、评论等扩展动作
- 调试：动作发现、动作类型、测试事件注入

### QQ 空间动作可用性

动作出现在 `bf_list_actions` 中只表示它已注册，不表示该功能已经完整可用。

已确认可用：资料读取、文字说说发布（含可见范围）、点赞/取消点赞、删除说说。

当前不可用：图片上传和带图说说发布。

已知不可用：`get_qzone_msg_list`（说说列表）和 `get_qzone_msg_detail`（说说详情）仍有 QQ 空间 CGI 参数问题。

尚未全部实测：评论、回复评论、修改说说可见范围等扩展动作。调用这些动作时应以实际响应中的 `retcode` 和 `wording` 判断结果；不能依据动作已注册就推断操作成功。QQ 客户端版本、登录态和服务端 CGI 变化也可能影响已确认功能。

## 消息参数

`message` 支持字符串或消息段数组；具体消息段和事件结构见 [OneBot 事件](onebot-events.md)。`send_msg` 根据 `message_type`、`group_id`、`user_id` 判断目标；缺少有效目标时返回 `1400`。
