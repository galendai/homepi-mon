# ADR 002 改用官方 `agy usage` 子命令主动采集 Antigravity 配额

- **决策日期** 2026-12-03（取代 [ADR 001](001-antigravity-local-rpc.md) 的 `statusLine` 被动上报方案）。
- **背景与依据** 官方 CLI `1.5.22` 新增 `agy usage --json`，支持在不启动会话的情况下由官方二进制输出结构化配额桶（`command.data.groups[].buckets[]`）。相比 `statusLine`，无需用户修改 `settings.json` 钩子，且仅使用桌面 App/IDE 时配额不会因 CLI 闲置而变 `STALE`。
- **安全与风控边界** 这是 `homepi-node` 受控调用本机官方 CLI 的显式例外：仅允许固定参数 `agy usage --json`（`stdin=/dev/null`、独立进程组超时回收、校验可执行文件归属与权限），节点自身仍不读写或刷新 `~/.gemini` 凭据文件，也不保留原始输出。
- **调度约束** 默认 `interval=5m`，禁用快速重试并将最小失败退避提升至 `>=interval`，防止异常时高频拉起官方 CLI 触发限流。
- **迁移影响** 移除 `homepi-node antigravity-statusline` 子命令与本地 `quota.json` 缓存；旧版用户移除 `settings.json` 中的 `statusLine` 钩子即可。
