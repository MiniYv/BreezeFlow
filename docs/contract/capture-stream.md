# 契约：QQ 捕获与调用通道（native bridge + goq）

## 1. 概览

QQ 进程内的采集与调用由两部分协作：

- **native bridge（C）**：注入 QQ 进程（Windows：`bin/winmm.dll`；Linux：`bin/breeze-linux-<arch>.so`），负责注册 QQ 监听器、调用 QQ 内部服务，并加载 goq 核心（Linux：`bin/breeze_goq.so`）；
- **goq 核心（进程内 Go）**：封装 QQ 内部 napi 原子调用，负责事件推送与命令执行。

`obrtd` 不再轮询旧的 napi 字符串采样环；所有事件和动作通过 goq IPC 通道传输。

## 2. 传输

| 平台 | 通道 | 说明 |
| --- | --- | --- |
| Windows | 命名管道 `\\.\pipe\breezeflow-goq` | 固定名，无 pid 后缀；`obrtd` 监听，goq 连接 |
| Linux | unix socket `BF_GOQ_SOCK`，默认 `/tmp/breezeflow-goq.sock` | 权限 `0600`；`obrtd` 监听，goq 连接 |

- 一个 `obrtd` 可同时接受多个 goq 连接（多 QQ 账号），每个连接对应一个登录账号；
- 帧格式为 wire/1：4 字节大端长度 + UTF-8 JSON，单帧上限 1 MiB；
- 信封字段：`v`（固定 1）、`t`（帧类型）、`id`（命令/应答配对）、`body`。

## 3. hello

连接建立后 goq 立即发送：

```json
{
  "v": 1,
  "t": "hello",
  "body": {
    "protocol": "wire/1",
    "features": ["..."],
    "uin": "123456789",
    "pid": 12345
  }
}
```

- `uin` 为空或 `0` 时连接保持 pending；`obrtd` 通过读取 QQ 主进程的 `--user-data-dir`（`Partitions` / `login.enc`）解析账号后用 pid 完成绑定；
- `uin` 非空时按 `obrtd` 已登记的实例解析（uin → instance）；
- 同一 uin 的新连接会接管旧连接（旧连接关闭、未完成命令失败）；
- 登录切换时 goq 会重新发送 hello 重新绑定。

## 4. command / ack

`obrtd` 向 QQ 发起动作调用：

```json
{"v":1,"t":"command","id":"c1","body":{"op":"..."}}
```

goq 应答：

```json
{"v":1,"t":"ack","id":"c1","body":{"ok":true,"data":{}}}
```

失败时 `ok` 为 `false`、`err` 为错误信息；单次命令超时为 90 秒。

## 5. event

goq 主动推送 QQ 事件：

```json
{"v":1,"t":"event","body":{"name":"...","payload":{}}}
```

`obrtd` 按连接的 uin 路由到对应实例的事件处理器（未登记的 uin 回退到注册在 uin=0 的处理函数），再由 Go 层归一化为 `model.Event` 并投影为 OneBot v11 事件。

## 6. 稳定性契约

- 事件按到达顺序处理；同一连接内的命令按 id 配对；
- 连接断开后 goq 自动重连；`obrtd` 重启后 QQ 进程内的 hook 继续存在，重连即可恢复；
- 多账号彼此独立：不同 uin 的连接、实例、事件处理器互不覆盖（同 uin 重连才接管）；
- 旧版外部注入 TCP 会话（`127.0.0.1:6700`）仅在非 Linux 平台的兼容路径保留；Linux 使用上述 unix socket。
