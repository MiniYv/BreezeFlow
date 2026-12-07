# 契约：捕获事件流（hook 层）

## 1. 概览

hook DLL 在 QQ 主进程内捕获内部消息/事件，通过 Windows named pipe
`\\.\pipe\breezeflow24.<QQ pid>` 以 wire/1 帧协议输出。消费方
（`bridge/qqsrc`）轮询 `napi` op 拉取滚动采样环，分类为标准化帧。

## 2. pipe 帧协议（wire/1）

- 帧头：4 字节大端长度，后接 UTF-8 JSON。
- 连接后服务端先发 `hello`；客户端发 `command`，服务端回 `ack`。
hook 管道名固定为 `breezeflow24.<QQ pid>`，因此 Go 端必须显式配置
`source.hookGuard.allowPredictablePipe` 才会连接，并在连接前校验管道服务端
的 owner 为当前用户或 SYSTEM。默认拒绝 `njs`；只有配置
`source.hookGuard.allowNJS=true` 后，网桥安装与登录探测才能向 QQ 进程内发送
JavaScript。共用的 `sharedSecretPath` 目前仅做文件权限检查，尚未在预编译 DLL
中实现握手，不能当成对端认证。

### hello

```json
{"v":1,"t":"hello","ts":0,"body":{"uin":0,"nickname":"breezeflow","protocol":"wire/1","features":["meta","napi"]}}
```

### napi 命令与应答

请求（每轮询周期一次）：

```json
{"v":1,"t":"command","id":"r1","body":{"op":"napi"}}
```

应答 `body.data`：

| 字段 | 类型 | 说明 |
| --- | --- |
| `classHook`/`fnHook`/`namedHook`/`callHook`/`cbHook`/`strHook` | int | 各 napi IAT 钩子状态：1 已挂载，2 导入不存在，0 未尝试 |
| `classCalls`/`fnCalls`/`namedCalls`/`callCalls`/`cbCalls`/`strCalls` | int | 对应拦截调用累计计数 |
| `classes` / `functions` / `named` / `events` | string[] | 启动期注册的类/函数/属性名（累计，上限 1024） |
| `messages` | string[] | 滚动字符串采样环（最近 256 条，单条上限 1024 字节） |

`messages` 每次应答即被消费（drain），下轮返回新采样。

### ping 命令

```json
{"v":1,"t":"command","id":"p1","body":{"op":"ping"}}
```

应答：`{"ok":true,"data":{"uptimeMs":<ms>,"classHook":<int>,"strHook":<int>}}`

## 3. 标准化帧（frames 分类层）

`internal/protocol/frames.Classify` 将 `messages` 条目分类为标准化帧，
对象形态字段：

| 字段 | 类型 | 说明 |
| --- | --- | --- |
| `t` | string | 固定 `"event"` |
| `name` | string | 事件名：`onRecvMsg`（消息）、`recentContactListChanged`、`msgHistory` 等 |
| `peer` | int64 | 对端（群号或好友 uin；私聊=发送者） |
| `uin` | int64 | 发送者 uin |
| `sender` | string | 发送者昵称 |
| `content` | string | 消息文本（仅 message 帧） |
| `time` | int64 | unix 秒 |
| `kind` | string | `message` / `event` |
| `raw` | object | 原始 JSON 载荷（可解析时） |
| `raw_text` | string | 原始文本载荷（截断 salvaged 时） |

数组形态由 `frames.Render(FormatArray)` 提供（紧凑数组帧，字段序
`[name, peer, uin, sender, content, time, kind, raw]`，缺失数值为 `-1`、
字符串为 `null`）——**当前仅 frames 包测试覆盖，bridge Reader 输出的是
model.Event 而非数组帧**；接入消费方前不视为对外承诺。

## 4. 消息条目来源

| QQ 内部流 | kind | 说明 |
| --- | --- | --- |
| `showMsgNotification` / `createNotification` / `notification show` | message | 消息通知（含 content/peerUin/senderUin/msgSeq 全字段 JSON） |
| `contents->`（ChatStore setMsgCache） | message | 会话历史消息列表 |
| `changedRecentContactTray` / `changedList` | event | 会话列表变更（contactId/sortedContactList） |
| `nodeIKernelMsgListener-onRecvMsg` 等监听器名 | event | 内核监听器触发 |
| `handleC2CAndGroupCntChange` | event | 未读数变更 |

## 5. 采样语义

- 字符串 hook 按 1/4 采样 + 消息特征优先。特征匹配项与 DLL `msg_hit` 一致：
  `content` / `onRecvMsg` / `chatType` / `elements` / `peerUid` / `senderUid` /
  `msgId` / `"text"` / UTF-8 CJK 字节（E4–E9 前缀）。滚动覆盖无停机。
- 消息明文来源为 QQ 读取字符串的调用者缓冲；条目可能被 QQ 内部日志前缀
  包裹，bridge 层负责剥离。
- ring 容量 256 条；静默期（无 QQ 活动）messages 可为空数组。

## 6. 稳定性契约

- DLL 仅做数据页（IAT）挂钩，不修改 QQ 代码页。
- 注入后 QQ 进程存活、不退出登录；hook 线程崩溃不影响 QQ 主进程。
- pipe 4 实例并发；单连接断开后实例线程自动重新等待连接。
