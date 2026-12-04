# 契约：管理 UI（WebUI）

## 1. 形态

单页 Web 应用，静态资源内嵌。后端只暴露 JSON API + 静态文件。所有页面数据来自
`GET /api/state` 或各资源端点，不依赖服务端模板。默认只绑定回环地址。

## 2. 认证

- 启动时若 `webui.token` 为空，每次生成新的 32 字节随机临时令牌，明文覆盖
  `<dataDir>/webui-token`，并在控制台完整打印一次；旧临时令牌随重启失效。
- `webui.token` 填写为永久令牌时，运行时使用加密形式保存，启动时不打印令牌内容。
- `POST /api/login` body `{"token":"..."}`：成功 `200 {"ok":true}` 并 `Set-Cookie`
  `obrt_session=<随机>; HttpOnly; SameSite=Strict; Path=/`；失败 `401 {"ok":false,"error":"invalid token"}`。
- 除 `/api/login`、`/api/health`、静态资源外，所有请求要求有效会话 cookie，
  否则 `401 {"error":"unauthorized"}`。
- 写操作（POST/PUT/DELETE）额外要求 `X-OBRT-Token: <session>` 头（CSRF 防护）。

## 3. 路由

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/health` | `{ok, version, uptimeSec}`，免认证 |
| POST | `/api/login` | 换取会话 |
| POST | `/api/logout` | 清除会话 |
| GET | `/api/state` | 汇总：实例列表 + 每实例适配器状态 + 会话健康 + 计数 |
| GET | `/api/instances` | `{instances:[{id, enabled, uin, nickname, online, good, uptimeSec, adapters:[{name,kind,status,detail}]}]}` |
| POST | `/api/instances` | 新增实例 `{id, source, identity, onebot:{http:{port},ws:{port}}}` |
| PATCH | `/api/instances/{id}` | 启用/停用、改端口或 token |
| DELETE | `/api/instances/{id}` | 停止并移除（不删除存储文件） |
| POST | `/api/instances/{id}/restart` | 重建会话与适配器 |
| GET | `/api/instances/{id}/logs?level=&limit=&after=` | 历史日志（环形缓冲） |
| GET | `/api/instances/{id}/logs/stream` | SSE：`data: {"time","level","msg","fields"}` |
| POST | `/api/instances/{id}/action` | 动作调试器：body 为 OneBot action 请求，原样执行并回显 `{status,retcode,data,wording}` |
| GET | `/api/instances/{id}/actions` | 可用 action 名称清单（调试器补全用） |

错误统一为 `{"error":"...","detail":"..."}`，HTTP 状态码表达类别
（400 参数、401 未授权、404 不存在、409 冲突如端口占用、500 内部）。

## 4. 面板行为

- **实例管理**：列表展示 `id/uin/nickname/online/端口/状态`；增删改需二次确认弹窗；
  删除只停止实例，不删数据文件。
- **状态仪表盘**：每实例卡片显示 `online`、`good`、运行秒数、HTTP/WS 适配器状态、
  事件/命令计数、最近错误（最多 3 条）。前端 2s 轮询 `/api/state`；页面隐藏时暂停。
- **分级日志面板**：级别过滤、关键字搜索、自动滚动开关；SSE 断线自动重连
  （1s 起指数退避，上限 10s），断线期间显示"已断开"标记而不是清空内容。
- **JSON 动作调试器**：左侧模板下拉（来自 `/actions`），中间请求编辑区，
  右侧响应区（格式化 JSON + `retcode` 高亮）；发送前做 JSON 语法校验，
  失败就在输入框下方提示，不发请求。

## 5. headless 契约

- UI 后端只依赖 `internal/ui.Host` 接口。CI 用 `stub` 实现驱动全部路由，
  断言：所有 GET 路由返回合法 JSON 对象；PATCH/DELETE 的幂等性；
  action 调试器把原样 JSON 透传并回显；日志 SSE 至少推送一条。
- 图形环境不可用时的验证方式：上述 headless 测试 + 内嵌静态资源存在性检查。
  见 `docs/adr/0005-ui-embedded-web.md`。

## 6. 边界

1. 未登录访问 `/api/state` → 401。
2. 缺失 `X-OBRT-Token` 的写请求 → 403。
3. 不存在的实例 id → 404。
4. 新增实例 id 重复 → 409。
5. 停止实例后 `/api/instances` 中 `online=false`、适配器 `disabled`。
6. action 调试器请求含未知 action → 200 + `retcode=1404`（透传，不 500）。
