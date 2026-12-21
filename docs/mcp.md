# MCP 接入

BreezeFlow 在 obrtd 内实现 MCP（Model Context Protocol）服务端，把 OneBot 动作直接暴露为 MCP 工具。任何 MCP 客户端（DSH、Claude Desktop、Cursor）都能发现并调用，不需要第二进程、不引入第三方 SDK。

## 端点

```
POST http://<host>:<webui.port>/mcp
```

- 传输：streamable HTTP（JSON-RPC 2.0，单次 POST）
- MCP 启用时，`GET /mcp` 返回 `405 Method Not Allowed`（`Allow: POST`）；停用时任意 MCP 请求先返回 `503 Service Unavailable`。本服务不提供服务端主动推送流，用 200+空流会让客户端挂起等待
- 鉴权：优先使用设置页配置的 MCP 专用令牌，其次使用环境变量 `OBRT_MCP_TOKEN`，未设置时回退到面板 token
  - 支持 `Authorization: Bearer <token>`、`X-OBRT-Token: <token>` 或查询参数 `?token=<token>`
  - MCP 服务可在设置页启停；停用时 `/mcp` 返回 `503`

## 协议版本

`2025-06-18`。支持方法：

| 方法 | 说明 |
|---|---|
| `initialize` | 返回协议版本、`tools` 能力、serverInfo |
| `notifications/initialized` | 无响应（202） |
| `ping` | 空结果 |
| `tools/list` | 每次调用实时读取动作清单 |
| `tools/call` | 转发为同名 OneBot 动作 |

## 工具来源

工具表不是写死的：`tools/list` 每次调用都会向运行时请求 `bf_list_actions`，把返回的动作清单转成 MCP 工具。

```
新增一个 OneBot 动作 → bf_list_actions 自动包含 → MCP 工具自动出现
```

参数类型映射：`integer`/`number`/`boolean`/`array`/`object`，其余按 `string` 处理；`required` 与 `desc` 原样带出。

## 工具调用语义

- 成功：`result.content[0].text` 是动作返回的 JSON（`status`/`retcode`/`data`）
- 动作失败：仍作为结果返回，`isError: true`，正文含 `wording`，模型可据此重试
- 协议错误（坏 JSON、缺 `name`）：JSON-RPC error（`-32700`/`-32600`/`-32602`/`-32601`）
- 超时：默认 120 秒，超时转成 `isError` 结果

## 在 DSH 中挂载

编辑 `~/.dsh/profiles/<profile>/cordis.patch.yml`：

新条目必须放进 `insert:` 列表；写成 id-targeted patch 会被静默跳过（`patch: entry "..." not found`）。

```yaml
- insert:
    - id: mcp-breezeflow
      name: '@deepseek-ai/dsh-mcp-client'
      config:
        serverName: bf
        transport: streamable-http
        url: http://127.0.0.1:9420/mcp
        headers:
          Authorization: Bearer <token>
        toolCallTimeoutMs: 120000
```

改完用 `dsh --profile <name> --dump-config` 校验：新行应出现在合成树里，且没有 `not found` 警告。

工具在模型侧的名字是 `mcp__bf__<动作名>`，例如 `mcp__bf__send_group_msg`。

## 实测记录

服务端日志（`data/obrtd.log`）：

```
[webui] mcp request {"method":"initialize","params":{"protocolVersion":"2025-06-18",...}}
[webui] mcp request {"method":"notifications/initialized","jsonrpc":"2.0"}
[webui] mcp request {"method":"tools/list","jsonrpc":"2.0","id":1}
[webui] mcp request {"method":"tools/call","params":{"name":"get_login_info","arguments":{}},...}
```

官方 SDK 客户端（与 DSH 同一套 `@modelcontextprotocol/sdk`）输出：

```
TOOLS 32
FIRST5 bf_api_type,bf_list_actions,can_send_image,can_send_record,delete_msg
CALL {"content":[{"type":"text","text":"{\"data\":{\"nickname\":\"Cimiro\",\"user_id\":2693082},\"retcode\":0,\"status\":\"ok\"}"}]}
```

带参数调用、缺参与未知工具的表现：

```
get_group_member_info{group_id,user_id} → retcode 0，返回完整成员对象
send_group_msg{}                        → isError，wording "group_id: is required (and 1 more)"
nope{}                                  → isError，wording "unknown action: nope"
```

## 多账号实例选择

多实例部署时，MCP 请求的 JSON-RPC 顶层可以带 `"instanceId": "<实例ID>"` 指定目标实例；省略时使用面板当前选中的实例；只有一个实例时自动落到它；多实例且未选择会报错（提示传 `instanceId` 或在面板选择实例）。

## 范围说明

本轮只暴露 OneBot 动作。QZone 等扩展动作一旦注册进动作表，MCP 侧自动获得，无需改 MCP 代码。