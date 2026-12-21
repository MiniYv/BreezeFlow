# Docker 部署指南

BreezeFlow 的 Docker 镜像是 **daemon-only**：包含 `obrtd`（面板、OneBot、MCP、事件服务），不包含 QQ、不重新编译源码，直接打包预编译产物。QQ 运行在宿主机上，通过 goq unix socket 与容器内的 `obrtd` 通信。

Docker 相关文件都在仓库 `docker/` 目录：`Dockerfile`、`docker-compose.yml`、`entrypoint.sh`、`build.sh`、`deploy.sh`、`check.sh`、`obrt.json.template`、`.env.example`、`.dockerignore`、`config/`（挂载进容器的配置目录）。

## 前置条件

- Linux 宿主机，Docker + Docker Compose v2；
- 宿主机已运行 QQ 并注入 native bridge（`deploy-bf.sh` / `start.sh`）；
- 宿主机与容器使用同一个 `BF_GOQ_SOCK`。

## 一键部署

```bash
cd docker
./deploy.sh                    # 有镜像直接起；没镜像时自动从 ../dist 找对应架构 release 构建
./deploy.sh /path/to/release   # 指定 release 目录，先构建再启动
./deploy.sh --with-onebot      # 同时启用 OneBot HTTP/WS 并映射到宿主机
./check.sh                     # 分层自检（deploy.sh 会自动跑一次）
```

`deploy.sh` 自动完成：生成 `.env`（WebUI 端口优先 9420，被占用则选下一个空闲端口；从运行中的 QQ 进程探测 `--user-data-dir` 作为 `QQ_PROFILE_DIR`）→ 构建（如需要）→ 创建 `/run/breezeflow` → `docker compose up -d` → 等待 healthy → 自检并打印 WebUI 地址与令牌提示。

`--with-onebot` 会启用 `docker/config/instances/*/instance.json` 的 HTTP(3000)/WS(3001)（监听 `0.0.0.0`），并生成 `docker-compose.override.yml` 把宿主 `${HTTP_PORT}/${WS_PORT}` 映射到容器；默认不启用 OneBot。

宿主机 QQ 的 goq 需要连到容器监听的 socket：

```bash
sudo mkdir -p /run/breezeflow
export BF_GOQ_SOCK=/run/breezeflow/goq.sock
./start.sh
```

容器使用 `pid: host` 扫描 `/proc` 发现 QQ 主进程，并只读挂载 `${QQ_PROFILE_DIR}` 读取 `Partitions`/`login.enc` 自动登记账号。

## 配置

- 配置持久化在 `docker/config/`：`obrt.json`（全局）、`instances/registry.json`、`instances/<实例ID>/instance.json`（每账号）、权限、缓存。
- 首次启动时若 `config/obrt.json` 不存在，`entrypoint.sh` 用 `obrt.json.template` 生成兜底配置，之后不再覆盖。
- 模板与程序默认一致：OneBot HTTP/WS 默认 `enabled:false`、`port:0`（用户自己设置），`qzone` 字段存在并默认启用。
- `.env` 主要项见 `.env.example`：`TAG`、`WEBUI_PORT`、`WEBUI_TOKEN`、`LOG_LEVEL`、`TZ`、`QQ_PROFILE_DIR`、`HTTP_PORT`/`WS_PORT`（`--with-onebot` 用）。
- `OBRT_WEBUI_HOST/PORT/TOKEN`、`OBRT_DATA_DIR`、`OBRT_LOG_LEVEL` 这些环境变量每次启动覆盖配置。

## 日志

`obrtd` 日志直接写 stdout/stderr，无需进容器：

```bash
docker compose logs -f
docker compose logs --tail 100 breezeflow
docker logs -f <容器ID>
```

同时写入 data 卷：`/opt/breezeflow/data/obrtd.log`（按日期轮转）、`audit.log`、`data/instances/<id>/instance.log`。compose 限制 json-file 为 20MB × 5 份。

## 卷

| 挂载 | 用途 |
| --- | --- |
| `bf-data:/opt/breezeflow/data` | 日志、审计日志、数据库、媒体缓存、令牌文件 |
| `./config:/opt/breezeflow/config` | 全局配置、账号实例、registry、权限、缓存 |
| `/run/breezeflow:/run/breezeflow` | 与宿主机 QQ 共享的 goq socket 目录 |
| `${QQ_PROFILE_DIR}:同路径:ro` | 宿主机 QQ profile，用于账号自动发现 |

## 构建注意

- `build.sh` 只打包预编译产物（release 目录里的 `bin/obrtd`），不编译源码；按 `bin/obrtd` 的 ELF 头自动识别 amd64/arm64，可用 `ARCH=` 覆盖；标签 `breezeflow:<TAG>` + `breezeflow:latest`。
- 参数：`APT_MIRROR=mirrors.aliyun.com` 换 APT 源、`BASE_IMAGE=` 换基础镜像、`TAG=` 指定标签。
- 服务器 Docker 默认桥接无外网时用 `DOCKER_NETWORK=host ./build.sh <release-dir>`。
- 跨架构构建需要 buildx + binfmt/QEMU（`docker run --privileged --rm tonistiigi/binfmt --install all`），或直接在目标架构主机上构建。
- 镜像只运行 `obrtd`，release 里的 `start.sh` 等不会被使用。

## 升级与回滚

1. 用新 release 目录重新 `./build.sh <release-dir>`（或 `./deploy.sh <release-dir>`）；
2. `docker compose up -d`；
3. `docker/config/` 与 `bf-data` 卷不动即可保留数据。

回滚：用旧 release 目录重打镜像或切回旧镜像标签。`docker compose down -v` 会删除数据卷，谨慎使用。

## 安全建议

- WebUI 默认只映射到宿主机 `127.0.0.1`；公网访问请设置固定强令牌（≥8 位，含大小写和符号）并配合防火墙/反代；
- OneBot 默认关闭且没有鉴权，启用后不要直接暴露公网；
- 容器以 root 运行，镜像不含 QQ；宿主机 QQ 的注入由宿主机部署流程负责；
- 不要把 `docker/.env`、`docker/config/` 里的令牌和账号信息提交到 Git。

## 常见问题

**容器里看不到 QQ 账号**

- 确认宿主机 QQ 是通过 `BF_GOQ_SOCK=/run/breezeflow/goq.sock` 启动的，且 socket 文件存在；
- 确认 `docker-compose.yml` 里的 `pid: host` 还在；
- 确认 `QQ_PROFILE_DIR` 指向宿主 QQ 的 `--user-data-dir`，且容器以相同绝对路径挂载；
- 确认宿主机 QQ 已注入 native bridge（宿主机 `.runtime/qq.log` / `data/obrtd.log` 正常）。

**面板返回 401 或要输入令牌**

- 查看 `docker compose logs` 启动时打印的临时令牌，或设置 `WEBUI_TOKEN`。

**改了 `.env` 的端口不生效**

- 端口/主机/令牌/dataDir/日志级别这几项环境变量每次启动都会覆盖配置；其他字段改 `docker/config/` 或通过面板修改。

**OneBot 连不上**

- 默认 HTTP/WS 关闭且端口为 0，需要先启用并填写端口（`deploy.sh --with-onebot` 可一次完成）；
- 容器内监听地址要设为 `0.0.0.0`，并在 compose 里映射对应端口。

**arm64 镜像**

- `obrtd` 支持 amd64/arm64，构建时选择与 release 目录匹配的架构即可；arm64 宿主机上的 QQ 注入依赖宿主机能运行 QQ（例如 Android PRoot 场景）。
