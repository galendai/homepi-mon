# ADR 001 通过官方 CLI 状态行接收 Antigravity 配额

- **决策日期** 2026-11-29。用户批准使用官方 `statusLine`，取代早期的本机 RPC 方案。
- **依据** CLI 能在状态变化时向用户配置的命令提供结构化 `quota`，包括剩余比例和重置时间。[Google Antigravity 文档](https://antigravity.google/docs/cli/statusline/)
- **存储** HomePi 只持有最近一份标准化配额。上报入口采用大小限制和字段白名单，同一用户的多个回调串行替换文件。
- **运行条件** 需要同一操作系统用户启用 CLI 回调。手动刷新重读本地观测。只有新的 CLI 上报能够推进观测时间，桌面 App 单独运行时已有读数会过期。
