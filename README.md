<div align="center">
<img src="assets/duo_cut.png" alt="BreezeFlow character artwork" width="360" />
<h1>BreezeFlow</h1>

[![版本](https://img.shields.io/badge/版本-0.4.0-2563eb.svg)](VERSION) [![Go](https://img.shields.io/badge/Go-1.26-00ADD8.svg)](https://go.dev/) [![平台](https://img.shields.io/badge/平台-Windows%20x64%20%7C%20Linux%20amd64%20%7C%20Linux%20arm64-16a34a.svg)](#平台状态) [![OneBot](https://img.shields.io/badge/OneBot-v11-0ea5e9.svg)](docs/api.md) [![许可证](https://img.shields.io/badge/许可证-PolyForm%20Noncommercial%201.0.0-f59e0b.svg)](LICENSE)

QQ NT 协议端运行时

</div>

> **测试状态说明：0.4.0 还没完成全部测试，现在作者本猫只是验证了单账号注入的功能；多Q同时注入/共存的能力还没做完测试，可能还要改，不要直接视为稳定版。已经有几个热心的小伙子帮忙做了部分实测，在此感谢，同时猫承诺在后面的一段time里，会放出release的喵！pull request有空也看看喵。至于以前的版本有很多问题，作者不够自信，就懒得放release啦**

## 项目简介

交流群：766643594（QQ） 作者本猫的邮邮：easternasia8888@gmail.com bc333333@163.com

还有很多缺点喵，小生不才，主人莫怪。各种文档里面一些说法是自己理解得出的，一些是ai总结的，然后docs下的api文档是编译时自动补全的，各种都有点吧，哈哈，是不是很像缝合怪？玩笑话就放开头啦。如果有错的地方，大家揪出来就好。但项目做的很认真，没有必要隐瞒大家什么。和气生财喵，大家不要喷项目，快过年了，也祝大家的日子滋润起来，人人不用为token而饿着，不用为代码不会写而耸拉着脑袋，不用为工作忙碌而忧愁，不会因为有难处而沮丧。另外就是，使用本项目的时候，所有级别低的号都可能更容易封号，大家用的时候小心点，如果你的机器之前登的Q有被风控过，最好是把你机子的mac地址改一下，不用固定mac地址，这不能避免他们完全针对你，但是你乖点肯定更好喵。

BreezeFlow 用 QQ NT 自己本地的能力，收发消息、调功能全靠这个的，能往外面给的就 OneBot v11 的 HTTP/WebSocket 接口，然后还有一个web管理面板。注册过的 OneBot 动作可以直接当 MCP 工具使，DSH、Claude Desktop、Cursor 这类客户端都能调。在面板上你自己可以禁用掉那些危险的和自己不想用的接口，在面板弄好直接就生效了，不用重启daemon。另外，事件归一化、OneBot 动作分发、运行数据和索引这些怎么落盘，全在 Go daemon（`obrtd`）里做就ok喵。


架构被猫拆成了三层：

- **native bridge（C）**：本猫最先搞出来的玩具嗷，屁颠屁颠地注入到 QQ 进程里，注册监听器，叫 QQ 内部的服务员把形形色色的事件写到小通道里；
- **goq 核心（进程内 Go）**嘿嘿，是本猫的另一个玩具，跟到 QQ 进程一起加载，封装 QQ 内部的 napi 原子调用，跟 `obrtd` 之间走命名管道（Windows）或 unix socket（Linux，`BF_GOQ_SOCK`）；之前有些小乐乐们说bridgejs导致了调用要穿5层，改自研goq了，代价也明显，js写的话更加适配napi，cgo的话还是太坑猫了。
- **obrtd（Go）**：就是作者本猫的赛博躯壳。多账号、事件归一化、OneBot v11、MCP、WebUI、持久化，都被她管理的妥妥贴贴喵。

```text
QQ NT 客户端
  └─ native bridge（C）+ goq 核心（Go）→ 命名管道 / unix socket（BF_GOQ_SOCK）
                                              │
obrtd（Go）→ 多账号实例、事件归一化、动作、OneBot v11、HTTP/WebSocket/WebUI、MCP
```

## 技术栈

- Go 1.26：daemon、业务层、事件归一化、OneBot 适配
- C native bridge：Windows 和 Linux 的预编译运行组件，跟着发布包一起发
- Node/V8/N-API：跑在 QQ 进程里的 JS bridge
- OneBot v11：HTTP 与 WebSocket 的 API，以及事件和动作；完整说明看 [docs/api.md](docs/api.md)，该文件由动作注册表在编译时生成
- React/Vite：内嵌管理 WebUI
- bbolt：存运行数据、身份和消息索引
- Xvfb、x11vnc、noVNC：无头 Linux 图形环境

## 平台的状态

| 平台 | daemon | Release 内容 | QQ 注入状态 |
| --- | --- | --- | --- |
| Windows x64 | 支持 | 随 Windows x64 Release 提供预编译组件 | 支持，部分 QQ 版本/环境已验证 |
| Linux amd64 | 支持 | 随 Linux amd64 Release 提供预编译组件 | 支持，部分 QQ 版本/环境已验证 |
| Linux arm64 | 支持 | 随 Linux arm64 Release 提供预编译组件 | 大概支持（含 Android PRoot，使用 preload 注入，登录没测还，让我缓缓） |

daemon 源码的版本来到 0.4.0。各个平台的 Release 都带对应架构的预编译组件了喵，注入当然跟 QQ 客户端版本、运行环境都有关系啦，能不能hold住看你自己发挥啦


## 多个账号与配置

> 0.4.0 的多账号功能，包括多 QQ 同时注入、按账号单独注入/重启、多账号自动发现，还在验证。目前就测过单账号（非多 QQ）模式。

- 配置都在程序目录的 `config/` 下了哦：`config/obrt.json` 里面放全局配置，`config/instances/registry.json` 当然是账号索引，`config/instances/<实例ID>/instance.json` 呢是一个 QQ 账号的配置喵。
- 第一次启动会把配置和账号目录建好啦。QQ 账号被发现后会自动登记成实例哦。每个账号用自己的 `--user-data-dir`（`profileDir`），注入、重启、OneBot 端口各管各的，互不影响的喵。
- OneBot 的 HTTP/WS 默认是关的，端口空着（`0`）。要用的时候，在面板或实例配置里填一个就行，比如 3000/3001。实例配置里有 `qzone` 字段喵。
- 旧版单文件 `obrt.json` 会在第一次启动时自动迁进 `config/`。仓库里的 `obrt.example.json` 是一份完整的示例模板喵。
- 面板可以给每个账号单独开关，状态存在 `autoInject` 里。重启、重新注入也能只针对某个账号，并发和端口按账号分开配。细节看 [配置指南](docs/配置指南.md)。

## 运行入口

想跑起来就乖嗷，看这个：

- Linux：`./start.sh`
- Windows：`start.bat`
- WebUI：`http://127.0.0.1:9420`（默认开）
- OneBot HTTP / WebSocket：默认是关闭、端口留空的；开起来后用你在实例配置里填的端口的嗷，即时生效


## Linux 一键部署

你肯定用过别的第三方 QQ 协议框架吧，要是还在工作，先停掉吧。在Linux上，作者本猫写的`start.sh` 会统一来管 QQ 的启动参数，别给猫运行他的时候还运行别的协议端和QQ。外面要是还有程序去拉 QQ，注入肯定会失败，所以建议检查喵。

Linux 去部署的话，猫很推荐用一键部署脚本，把规矩立住了，用着不烧心：你从 `bf.loyan.me` 的静态资源入口就下发布包，根据机器架构挑对应版本：

```bash
curl -fsSL https://bf.loyan.me/deploy-bf.sh -o deploy-bf.sh
bash deploy-bf.sh
```

`amd64/x86_64` 和 `arm64/aarch64` 保证给你一定程度的支持。Debian/Ubuntu 用 apt，RHEL/Fedora/CentOS 走 dnf/yum，Arch Linux 走 pacman，Alpine 走 apk，这些分支脚本里都有。要 root 权限的话呢：

```bash
sudo bash deploy-bf.sh
```

装依赖、下发布包、配运行环境全部让脚本在给你做的。BreezeFlow 的配置 JSON 它不会碰，`obrtd` 头回启动就会给自己的身份生成到 `config/`。QQ 跨版本注入、二维码登录、部分发行版依赖、systemd 环境和媒体工具能不能用呢，还需要具体的机器验证。

Linux arm64（含 Android PRoot）要用 arm64 发行包，有手机的现在也全部来试试，默认用preload模式。QQ 注入和二维码登录都能跑。

## Docker 部署

仓库贴心的准备了 daemon-only 的 Docker 部署：镜像里只会装 `obrtd`跟部分的依赖，不会帮你装 QQ（你放 /opt/QQ 啊），我们也不会给你重新编译源码，我们直接把预编译产物给你打进去了喵。进到 `docker/` 的任务主要就是跑一下 `./deploy.sh <release-dir>`，构建、默认配置、启动和自检就全做完了喵。已经有镜像的话，release 目录就丢了吧。要是加好 `--with-onebot`，会顺手把 OneBot 端口启用并映射出去。至于 QQ socket 怎么共享、amd64/arm64 怎么构建、出了问题怎么查，都写在 [Docker 部署指南](docs/docker部署指南.md) 了喵，没有的部分可以进Q群的，而且如果你还有嘴的话，可以去问问ai。

## OneBot v11 跟bf的 API 文档

OneBot v11 接口有两种：HTTP 和 WebSocket。完整 API（动作、参数、返回值）看 [docs/api.md](docs/api.md)。这文件由 `cmd/genapidocs` 从动作注册表生成，编译时自动更新。也可以直接调用的啦：

```text
bf_list_actions
```

返回当前构建实际注册的动作、参数和说明哦。内置 MCP 服务也会读同一份注册表，生成 MCP tools后把 OneBot 能力交给 MCP 客户端，不用另外维护一份工具清单。MCP 服务能在设置页开或关，密钥也能单独设。

MCP 地址：

```text
POST http://<主机>:9420/mcp
```

默认用面板密钥鉴权。想给 MCP 单独配密钥，在设置页里设。DSH、Claude Desktop、Cursor 这类兼容 Streamable HTTP 的客户端都能接。

### QQ 空间

QQ 空间的扩展动作都能用，也都用 OneBot API 验过：资料读取、说说列表和详情、私密/公开文字发布、可见范围修改、点赞/取消点赞、评论/回复、删除说说、图片上传、带图说说、访客、动态等等。调完看返回的 `retcode` 和 `wording` 判断结果。

对外契约见：

- [API 动作清单](docs/api.md)
- [OneBot 动作契约](docs/contract/onebot-api.md)
- [OneBot 事件契约](docs/contract/onebot-events.md)
- [配置指南](docs/配置指南.md)
- [WebUI 契约](docs/contract/webui.md)
- [MCP](docs/mcp.md)
- [Docker 部署指南](docs/docker部署指南.md)

## 源码目录

```text
cmd/                    可执行入口
internal/               Go runtime、manager、protocol、OneBot、WebUI
native/prebuilt/        各平台预编译 native 组件
docker/                 Docker 构建与部署脚本
scripts/package.*       发布包组装脚本
start.sh                Linux 运行入口
start.bat               Windows 运行入口
```

## 参考与致谢

接口形状、部分字段命名和公开行为上，项目参考过 NapCat、SnowLuma 和 OneBot 生态的公开资料。参考只用来理解接口和外部行为；BreezeFlow 的 native bridge、事件通路、序列化、业务层和 WebUI 都是自己写的，没有复制或抄袭这些项目的实现代码。

## 免责声明

本项目会碰 QQ 客户端的本地分析、注入和自动化。用之前，请自行评估所在地法律、QQ 平台规则、账号风险、隐私和数据处理风险。别做未经授权的数据获取、干扰他人或违反平台规则的事。QQ 客户端升级后不保证兼容，也不保证任何平台、架构或运行环境都能注入成功。

## 许可证

BreezeFlow 采用 [PolyForm Noncommercial License 1.0.0](LICENSE)。

个人、教育、研究和兴趣项目这类非商业用途，可以免费使用、修改、分发。分发副本或修改版时，请保留许可证、版权声明并注明来源。商业用途不在授权范围内。

版权归 MiniYv 所有。
