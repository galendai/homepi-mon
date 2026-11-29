# Google Antigravity CLI 配额

用户已于 2026-11-29 确认改用官方 CLI 状态行。节点接收当前操作系统用户主动启用的上报。桌面 App 或 IDE 单独运行时无法提供这份输入。[官方状态行契约](https://antigravity.google/docs/cli/statusline/)

## 数据流

1. 用户将 `homepi-node antigravity-statusline` 配为 `agy` 的 `statusLine.command`。CLI 主动将 JSON 写入命令的标准输入。命令只解析 `quota`，将最新可用的两池读数原子写入当前用户的 HomePi 缓存目录。每次最多接收 1 MiB。账户、会话、工作区和原始输入不进入缓存、日志或快照。
2. 只接受订阅的 `gemini-5h`、`gemini-weekly`、`3p-5h`、`3p-weekly`。每池选取最小 `remaining_fraction`，并列取最早 `reset_time`。窗口由桶 ID 决定。显式零有效，活动桶缺少比例、比例越界或缺少有效重置时间视为格式错误。忽略禁用的桶与积分。无可用桶的事件不更新观测。
3. 缓存只保存观测时间、各池的百分比、窗口和重置时间。数值、窗口或重置时间有变化时立即更新。相同数据最多每 5 分钟落盘一次。节点读取同一用户的缓存，保留上报时间。文件消失时报告网络类错误。停止上报后，已有读数按配置有效期显示 `STALE`。
4. 普通采集可复用同一文件版本的内存读数最多 15 分钟，并为下一次调度预留时间。手动 `refresh_data` 和 Provider Test 直接重读文件，读数已过期时返回网络类错误。下一份上报由 Antigravity CLI 产生。

## 配置与展示

- 节点端支持 macOS 和 Linux，使用 `region=global`。默认 `interval=5m`、`stale_after=20m`，下限分别为 5 分钟和 15 分钟，且有效期须覆盖采集间隔。CLI、Web Admin 和文件配置共用校验。用户无需配置凭据或端点。
- 使用现有协议版本 1.3。两条指标分别为 `<id>.gemini` 与 `<id>.claude`，来源为 `official_cli`，精度为 `verified`，单位为剩余百分比。Display 将其分别呈现为 `AGY Gemini` 与 `AGY Claude`。原生 `TOKEN PLAN` 每 6 卡分一页，标题在多页时显示当前子页。
- Issue #1 交付状态行输入、节点连接器和管理配置。Issue #2 交付显示端卡片、分页和双语使用说明。
