<div align="center">
<img src="assets/duo_cut.png" alt="BreezeFlow character artwork" width="360" />
<h1>BreezeFlow</h1>

[![版本](https://img.shields.io/badge/版本-0.3.19-2563eb.svg)](VERSION) [![Go](https://img.shields.io/badge/Go-1.26-00ADD8.svg)](https://go.dev/) [![平台](https://img.shields.io/badge/平台-Windows%20x64%20%7C%20Linux%20amd64%20%7C%20Linux%20arm64-16a34a.svg)](#平台状态) [![OneBot](https://img.shields.io/badge/OneBot-v11-0ea5e9.svg)](docs/contract/onebot-api.md) [![许可证](https://img.shields.io/badge/许可证-PolyForm%20Noncommercial%201.0.0-f59e0b.svg)](LICENSE)

QQ NT 协议端运行时

</div>

## 项目简介

BreezeFlow 使用 QQ NT 客户端提供的本地能力收发消息和调用功能，再通过 OneBot v11 对外提供 HTTP、WebSocket 和管理面板接口。它还可以把当前注册的 OneBot 动作动态暴露为 MCP 工具，接入 DSH、Claude Desktop、Cursor 等 MCP 客户端。BreezeFlow 不实现 QQ 网络协议；Go daemon 负责 BreezeFlow 的业务处理，包括事件归一化、OneBot 动作分发以及运行数据和索引的持久化，native bridge 与进程内 JS bridge 负责连接 QQ 客户端和 Go daemon。

```text
QQ NT 客户端
  └─ 平台 native bridge（C）→ JS bridge → 本地事件/RPC 通道
                                      │
obrtd（Go）→ 事件归一化、动作、OneBot v11、HTTP、WebSocket、WebUI
```

## 技术栈

- Go 1.26：daemon、业务层、事件归一化和 OneBot 适配
- C native bridge：Windows/Linux 的预编译运行组件随发布包提供
- Node/V8/N-API：QQ 进程内 JS bridge
- OneBot v11：HTTP 与 WebSocket API、事件和动作
- React/Vite：内嵌管理 WebUI
- bbolt：运行数据、身份和消息索引
- Xvfb、x11vnc、noVNC：无头 Linux 图形环境

## 平台状态

| 平台 | daemon | Release 内容 | QQ 注入状态 |
| --- | --- | --- | --- |
| Windows x64 | 支持 | 随 Windows x64 Release 提供预编译组件 | 受 QQ 版本和运行环境影响，部分版本/环境已验证 |
| Linux amd64 | 支持 | 随 Linux amd64 Release 提供预编译组件 | 受 QQ 版本和运行环境影响，部分版本/环境已验证 |
| Linux arm64 | daemon/WebUI 可运行 | 随 Linux arm64 Release 提供预编译组件 | Android PRoot 下 QQ 注入和二维码登录暂不支持 |

daemon 源码版本为 0.3.19。各平台 Release 包包含对应的预编译运行组件；组件存在只表示对应架构产物存在，不表示所有 QQ 客户端版本和系统环境都能注入。ARM64 PRoot 当前已知 QQ Chromium 地址空间初始化失败，因此不提供 QQ 注入和扫码登录能力。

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

QQ 空间动作已经注册，不代表全部可用。当前已确认可用的能力包括资料读取、文字说说发布（含可见范围）、点赞/取消点赞和删除说说。图片上传与带图发布当前不可用；`get_qzone_msg_list`（说说列表）与 `get_qzone_msg_detail`（说说详情）目前仍有 CGI 参数问题，属于已知不可用项；评论、回复评论和权限修改等动作虽已注册，尚未全部完成实测，使用时应检查实际返回的 `retcode` 和 `wording`，不能按“接口存在”推断功能可用。

对外契约见：

- [OneBot 动作](docs/contract/onebot-api.md)
- [OneBot 事件](docs/contract/onebot-events.md)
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
