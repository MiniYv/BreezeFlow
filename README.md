<div align="center">
<img src="assets/duo_cut.png" alt="BreezeFlow character artwork" width="360" />
<h1>BreezeFlow</h1>

[![版本](https://img.shields.io/badge/版本-0.3.25-2563eb.svg)](VERSION) [![Go](https://img.shields.io/badge/Go-1.26-00ADD8.svg)](https://go.dev/) [![平台](https://img.shields.io/badge/平台-Windows%20x64%20%7C%20Linux%20amd64%20%7C%20Linux%20arm64-16a34a.svg)](#平台状态) [![OneBot](https://img.shields.io/badge/OneBot-v11-0ea5e9.svg)](docs/contract/onebot-api.md) [![Milky](https://img.shields.io/badge/Milky-1.0-8b5cf6.svg)](docs/contract/milky-api.md) [![许可证](https://img.shields.io/badge/许可证-PolyForm%20Noncommercial%201.0.0-f59e0b.svg)](LICENSE)

QQ NT 协议端运行时

</div>

## 项目简介

BreezeFlow 接入 QQ NT 客户端的本地能力，对外同时提供 **OneBot v11** 与 **Milky 1.0**（HTTP、WebSocket、SSE、Webhook）以及 WebUI 管理面板和 MCP 工具接口。Go daemon 负责原生协议编解码、事件归一化、动作分发与数据持久化。

当前版本新增了**底层原生 MSF 封包桥接通路（`injectMode: "native"`）**：不再依赖上层 N-API / `bridge.js` 脚本注入、Windows `winmm.dll` 代理侧载或 Linux `gdb` 延迟注入，直接通过 QHP1 双通道二进制管道（Windows 命名管道带属主 SID 校验 / Linux `LD_PRELOAD` + Unix Domain Socket）在 Go 层完成原生 SSO/OIDB 封包收发；原有的上层 N-API 通路仍作为兼容回退保留。

```text
QQ NT 客户端
  └─ 底层原生 MSF 桥接（QHP1 双通道命名管道 / Unix Socket，无需上层 N-API JS 注入）
                                      │
obrtd（Go）→ 原生 Protobuf/OIDB 编解码、事件归一化、OneBot v11、Milky 1.0、WebUI、MCP
```

## 技术栈

- Go 1.26：daemon、原生 QQ NT Protobuf/OIDB 编解码、事件归一化、OneBot v11 与 Milky 1.0 适配
- 预编译原生桥接组件：Windows/Linux 的预编译运行组件随发布包提供（不公开原生组件内部构建细节）
- OneBot v11：HTTP 与 WebSocket API、事件和动作
- Milky 1.0：HTTP `/api/{endpoint}`、WebSocket `/event`、SSE `GET /event` 与 Webhook 推送
- React/Vite：内嵌管理 WebUI
- bbolt：运行数据、身份和消息索引
- Xvfb、x11vnc、noVNC：无头 Linux 图形环境

## 平台状态

| 平台 | daemon | Release 内容 | QQ 注入状态 |
| --- | --- | --- | --- |
| Windows x64 | 支持 | 随 Windows x64 Release 提供预编译组件 | 受 QQ 版本和运行环境影响，部分版本/环境已验证 |
| Linux amd64 | 支持 | 随 Linux amd64 Release 提供预编译组件 | 受 QQ 版本和运行环境影响，部分版本/环境已验证 |
| Linux arm64 | daemon/WebUI 可运行 | 随 Linux arm64 Release 提供预编译组件 | Android PRoot 下 QQ 注入和二维码登录暂不支持 |

daemon 源码版本为 0.3.25。各平台 Release 包包含对应的预编译运行组件；组件存在只表示对应架构产物存在，不表示所有 QQ 客户端版本和系统环境都能注入。ARM64 PRoot 当前已知 QQ Chromium 地址空间初始化失败，因此不提供 QQ 注入和扫码登录能力。

## Linux 一键部署

如果部署本项目之前使用过其他第三方 QQ 协议框架，请确保这些框架处于非启用状态。`start.sh` 会管理自己的 QQ 启动参数；如果外部还有其他程序拉起 QQ，容易导致注入失败。

Linux 用户优先建议使用一键部署脚本。脚本通过 `bf.loyan.me` 的静态资源入口下载发布包，并按机器架构选择对应版本：

```bash
curl -fsSL https://bf.loyan.me/deploy-bf.sh -o deploy-bf.sh
bash deploy-bf.sh
```

脚本支持 `amd64/x86_64` 和 `arm64/aarch64`，并针对 Debian/Ubuntu（apt）、RHEL/Fedora/CentOS（dnf/yum）、Arch Linux（pacman）和 Alpine（apk）提供依赖安装分支。需要 root 权限时使用：

```bash
sudo bash deploy-bf.sh
```

脚本的基础部署、版本下载、依赖处理、断点下载、架构选择和状态检查经过多次修复；但 QQ 跨版本注入、二维码登录、部分发行版依赖、systemd 环境和媒体工具仍应按实际机器验证，脚本菜单中个别扩展功能不代表所有环境都已完整验收。

ARM64 的部署包和 daemon 支持不等于 Android PRoot 下 QQ 注入支持；手机 PRoot 当前仍不能使用 QQ 注入和二维码登录。

## 运行入口

- Linux：`./start.sh`
- Windows：`start.bat`
- WebUI：`http://127.0.0.1:9420`（示例配置启用时）
- OneBot HTTP：`http://127.0.0.1:3000`（示例配置启用时）
- OneBot WebSocket：`ws://127.0.0.1:3001`（示例配置启用时）
- Milky 1.0：`http://127.0.0.1:3002/api/{endpoint}` · `ws://127.0.0.1:3002/event` · SSE `GET /event`（示例配置启用时）

普通用户使用对应平台的 release 包和上述运行入口。构建/发布脚本不代表所有 native 组合已经完成运行验证。

## OneBot v11

BreezeFlow 通过 HTTP 和 WebSocket 提供 OneBot v11。实际动作以运行时注册表为准，可调用：

```text
bf_list_actions
```

该动作返回当前构建真实注册的动作、参数和说明。内置 MCP 服务会从同一注册表动态生成 MCP tools，将 OneBot 能力提供给 MCP 客户端；无需维护第二份工具清单。可在设置页启动或停止 MCP 服务，也可设置独立 MCP 密钥。

MCP 接入地址：

```text
POST http://<主机>:9420/mcp
```

默认使用面板密钥鉴权；可在设置页为 MCP 配置独立密钥。支持的 MCP 客户端包括 DSH、Claude Desktop、Cursor 等兼容 Streamable HTTP 的客户端。

### QQ 空间扩展动作状态

QQ 空间能力已在 Linux amd64 上通过 OneBot API 实测：资料读取、说说列表与详情、私密/公开文字发布、可见范围修改、点赞/取消点赞、评论/回复、图片上传和仅自己可见的带图说说均成功；测试内容已清理。Windows QQ 空间功能尚未完成实测，不能据 Linux 结果视为 Windows 已验证。

对外契约见：

- [OneBot 动作](docs/contract/onebot-api.md)
- [OneBot 事件](docs/contract/onebot-events.md)
- [Milky 1.0 协议](docs/contract/milky-api.md)
- [配置](docs/配置指南.md)
- [WebUI](docs/contract/webui.md)
- [MCP](docs/mcp.md)

## 源码目录

```text
cmd/                    可执行入口
internal/               Go runtime、manager、protocol、OneBot、WebUI
scripts/package.*        发布包组装脚本
start.sh                Linux 运行入口
start.bat               Windows 运行入口
```

## 参考与致谢

项目在接口形状、部分字段命名和公开行为研究上参考过 NapCat、SnowLuma 以及 OneBot 生态中的公开资料。参考仅用于理解接口和外部行为；BreezeFlow 的 native bridge、事件通路、序列化、业务层和 WebUI 均为独立实现，未复制或抄袭这些项目的实现代码。

## 免责声明

本项目涉及 QQ 客户端本地分析、注入和自动化。使用者应自行评估所在地法律、QQ 平台规则、账号风险、隐私和数据处理风险。请勿用于未经授权的数据获取、干扰他人或违反平台规则的用途。项目不保证 QQ 客户端升级后仍兼容，也不保证任何平台、架构或运行环境下的注入成功率。

## 许可证

BreezeFlow 使用 [PolyForm Noncommercial License 1.0.0](LICENSE)。

允许个人、教育、研究和兴趣项目等非商业用途的使用、修改和分发。分发副本或修改版本时必须保留许可证、版权声明并注明来源。商业用途不在本许可证授权范围内。

版权归 MiniYv 所有。
