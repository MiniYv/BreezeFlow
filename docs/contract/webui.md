# 契约：管理 UI（WebUI）

## 1. 形态

单页 Web 应用，静态资源内嵌。后端提供 JSON API 与静态文件；客户端路由由 SPA 处理，未知 API 路由返回 404。默认配置监听 `127.0.0.1:9420`，部署者可通过配置或环境变量改为其他地址。

## 2. 认证

- 启动时若 `webui.token` 为空，每次生成新的 32 字节随机临时令牌，明文覆盖 `<dataDir>/webui-token`，并在控制台打印；旧临时令牌随重启失效。
- 设置永久 `webui.token` 时，运行时使用加密形式保存，启动时不打印令牌内容。
- `POST /api/login` body `{"token":"..."}`：成功返回 `200 {"ok":true,"token":"<session>"}` 并设置 `obrt_session` cookie；失败返回 401。
- 受保护的请求可用有效 `obrt_session` cookie 或 `Authorization` 头携带会话令牌。会话有效期为 12 小时。
- 写请求需额外提供 `X-OBRT-Token: <session>` 头；前端使用登录会话作为该值。
- `/api/health`、静态资源和头像端点不经过会话校验；`/mcp` 使用 MCP 密钥鉴权。

## 3. 路由

| 方法 | 路径 | 说明 |
| --- | --- | --- |
| GET | `/api/health` | `{ok, version, uptimeSec}`，免认证 |
| GET | `/api/system` | 系统状态快照 |
| POST | `/api/login` | 换取会话 |
| POST | `/api/logout` | 清除当前会话 |
| GET | `/api/state` | 运行状态、实例与日志级别 |
| GET | `/api/instances` | 实例列表及适配器状态 |
| POST | `/api/instances` | 新增实例 |
| PATCH | `/api/instances/{id}` | 更新实例配置 |
| DELETE | `/api/instances/{id}` | 停止并移除实例 |
| POST | `/api/instances/{id}/restart` | 重启实例 |
| GET | `/api/instances/{id}/logs?level=&limit=&after=` | 历史日志 |
| GET | `/api/instances/{id}/logs/stream` | SSE 日志流，先发送最多 50 条历史日志，再发送订阅日志 |
| GET | `/api/instances/{id}/actions` | 动作名称和文档清单 |
| GET | `/api/instances/{id}/screen/qr` | 获取 QQ 登录二维码 |
| POST | `/api/instances/{id}/screen/click` | 点击 QQ 登录界面坐标 |
| GET | `/api/instances/{id}/screen/state` | 查询 QQ 登录界面状态 |
| POST | `/api/instances/{id}/action` | 执行动作请求并回显结果 |
| GET/POST/PATCH/DELETE | `/api/instances/{id}/servers[/{sid}]` | 查询、创建、更新或删除适配器服务；适配器可绑定 QQ 实例（`instanceId`） |
| GET/POST | `/api/registry/accounts` | 查询账号索引（registry），或按 uin 手动登记账号 |
| PATCH | `/api/registry/accounts/{uin}` | 切换该账号的 `autoInject`（写入 registry、实例配置并同步运行中的实例） |
| GET/POST | `/api/settings/token` | 查询或设置面板密钥模式 |
| GET/POST | `/api/settings/mcp` | 查询或切换 MCP 服务 |
| GET/POST | `/api/settings/mcp-token` | 查询或设置 MCP 专用密钥 |
| GET/POST | `/api/logs/level` | 查询或设置日志级别 |
| GET | `/api/qq/scan` | 扫描 QQ 进程 |
| POST | `/api/qq/inject` | 注入指定或自动选择的进程 |
| GET | `/api/qq/avatar/{uin}` | 获取缓存的 QQ 头像（免管理会话） |
| POST | `/api/qq/detach` | 解除运行时连接 |

受保护路由缺少有效会话时返回 401，写请求 CSRF 令牌无效时返回 403。错误响应形如 `{"error":"...","detail":"..."}`。

## 4. 面板行为

- **实例页**：每个 QQ 账号显示一张小卡片（头像、昵称、UIN、在线/注入状态、HTTP/WS 端口、profileDir、该账号的并发上限开关与数值），可单独重启（仅重新注入该账号）、切换启用/停用（持久化 `autoInject`，停用后下次启动或注入自动跳过）。适配器可新增、编辑和删除，并可选绑定某个 QQ 实例；保存适配器配置不要求重启 WebUI；新增条目默认停用，须启用后才启动。WS 客户端已实现；HTTP 客户端当前只保存为 pending。账号发现后自动登记并写入 `config/instances/`，不需要手写配置。令牌输入框右侧提供生成强令牌按钮。
- **仪表盘**：状态每 2 秒轮询、进程扫描每 4 秒轮询、系统状态每 5 秒轮询；页面隐藏时轮询暂停。显示实例计数、适配器、近期错误和系统状态。可查看多账号并切换当前实例；全局注入按进程 PID 匹配对应账号实例，全局断开停止所有 QQ 实例的捕获。
- **日志页**：SSE 推送日志并每 4 秒补查一次；支持级别筛选、按实例筛选、自动滚动开关，最多保留 400 条。SSE 断开时状态提示为重连中。
- **设置页**：可切换界面语言与日志级别，配置面板密钥和 MCP 服务/密钥。

## 5. Headless 验证边界

UI 后端通过 `internal/ui.Host` 接口与运行时交互。测试使用 stub host 驱动路由，覆盖健康检查、认证、实例管理、动作调试器、日志 SSE 和静态资源存在性。已验证的边界包括：未登录访问受保护 API 返回 401；写请求缺少 CSRF 令牌返回 403；重复实例 ID 返回 409；不存在的实例返回 404；stub 动作请求可回显结果。具体动作注册和可用性以当前实现及运行时返回为准；动作已注册不代表 QQ 侧调用必然成功。
