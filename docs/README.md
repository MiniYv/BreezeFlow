# 文档索引

这里仅保留 BreezeFlow 对外可用的说明和契约。开发过程记录、临时计划、实验报告和内部交接材料不进入 GitHub 仓库。

## 快速入口

- [上手指南](上手指南.md)
- [配置](配置指南.md)
- [API 动作清单](api.md)
- [OneBot v11 动作](contract/onebot-api.md)
- [OneBot v11 事件](contract/onebot-events.md)
- [OneBot 12 支持](contract/onebot12.md)
- [WebUI API](contract/webui.md)
- [MCP](mcp.md)
- [Docker 部署指南](docker部署指南.md)
- [Linux 捕获通道](contract/capture-stream.md)

## 版本原则

文档只描述当前源码已经实现并测试过的行为。动作完整清单以运行时 `bf_list_actions` 返回值为准，避免文档列表与实际注册表漂移。`docs/api.md` 由 `cmd/genapidocs` 从动作注册表自动生成，API 说明以它为准。

平台注入能力受 QQ 客户端版本、native bridge 版本、系统发行版和运行环境影响；ARM64（含 Android PRoot）使用对应架构的 native 产物并已验证 QQ 注入与二维码登录。
