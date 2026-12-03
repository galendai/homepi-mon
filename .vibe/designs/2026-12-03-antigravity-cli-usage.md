# 通过 `agy usage` 主动采集 Antigravity 配额

> 状态：用户已于 2026-12-03 批准实施。

## 目标与非目标

- **目标**：使用官方 CLI `1.5.22+` 新增的 `agy usage --json` 子命令替换现有的 `statusLine` 被动上报实现，使 `homepi-node` 默认按 `5m` 周期直接获取 `AGY Gemini` 与 `AGY Claude` 双池配额，解决仅使用桌面 App/IDE 或未开启 CLI 会话时读数变 `STALE`、以及需要用户手工配置 `settings.json` 状态行钩子的问题。
- **非目标**：不修改配额指标协议（协议版本仍为 `1.3`）与 Display 端卡片/分页渲染；不直接读取、修改或刷新 `~/.gemini` 下的官方凭据文件；不在首版扩展 Windows 子进程支持（维持 macOS 与 Linux）。

## 方案与核心取舍

1. **受控官方 CLI 子进程（替代 `statusLine` 与本地缓存文件）**：`homepi-node` 在采集周期内以非交互方式（`stdin=/dev/null`、`NO_COLOR=1`、`TERM=dumb`）直接执行固定参数 `agy usage --json`，采集完成后立即以当前节点时间作为 `observed_at` 更新内存快照。放弃继续保留 `statusLine` 双路径或 `quota.json` 落盘缓存，避免维护两套解析契约与目录文件锁。
2. **后台服务可执行文件发现与安全校验**：macOS LaunchAgent 与 Linux `systemd --user` 默认 `PATH` 通常不含用户目录，连接器按 `exec.LookPath("agy")`、`~/.local/bin/agy`、`/opt/homebrew/bin/agy`、`/usr/local/bin/agy` 顺序定位二进制；解析符号链接后须为当前用户或 `root` 持有、非组/全局可写（`perm & 0o022 == 0`）的普通可执行文件，不接受配置任意命令字符串。
3. **进程组回收与低频退避保护**：`agy` 启动时会拉起内部 `language_server` 子进程，执行时须建立独立进程组（`Setpgid: true`），超时或取消时向整个进程组发送 `SIGKILL` 并设 `WaitDelay`，防止子进程泄漏或管道阻塞。针对 `antigravity_usage` 覆盖默认调度退避：设 `FastRetries=0`、`MinBackoff=interval`（`>=5m`）、`MaxBackoff=max(30m, 2*interval)`，确保网络波动或 `429` 时绝不产生高频重试风暴；认证失效维持 `>=15m`（`blocked_auth`）。

## 接口 / 数据变更

- **CLI 与缓存移除（破坏性清理）**：移除 `homepi-node antigravity-statusline` 子命令、`antigravityusage.RecordStatusLine` 及用户缓存目录下的 `homepi-node/antigravity/quota.json` 读写逻辑。已配置过旧版的用户升级后从 `~/.gemini/antigravity-cli/settings.json` 删除 `statusLine` 配置即可。
- **`agy usage --json` 解析契约**：
  - 标准输出与标准错误各自限制最大读取 `1 MiB`；原始响应、错误正文、会话与账户信息不落盘、不写入日志或快照。
  - 要求顶层 `status == "SUCCESS"` 且 `command.name == "usage"`，遍历 `command.data.groups[].buckets[]`，仅识别 `gemini-5h`、`gemini-weekly`、`3p-5h`、`3p-weekly` 四个订阅桶（未知桶与积分桶忽略；同一受识别桶 ID 重复视为 `schema_changed`）。
  - 跳过 `disabled: true` 的桶；活动桶沿用精确有理数比较 `remaining_fraction`（`0..1`）与 `RFC3339Nano` `reset_time`，每池取最低剩余比例（并列取最早重置时间），零个可用订阅桶返回 `schema_changed`。
- **错误分类**：找不到合法 `agy` 二进制返回 `invalid_config`；CLI 报未知子命令（`<1.5.22`）返回 `unsupported`；未登录/`401`/`403`/账号受限返回 `auth`；`429`/`RESOURCE_EXHAUSTED` 返回 `rate_limited`；上下文超时返回 `timeout`；其余连接失败返回 `network`。
- **Provider 配置与输出指标**：配置契约不变（`type=antigravity_usage`、`region=global`、无 `secret_ref`/`auth_file`/`base_url`/`options`、`interval>=5m` 默认 `5m`、`stale_after>=15m` 默认 `20m`）；输出指标保持 `<id>.gemini` 与 `<id>.claude`（`source_kind=official_cli`、`precision=verified`）。

## 任务拆分

- **单 Issue 交付（Node 连接器替换 + 调度退避 + 文档更新）**：重写 `internal/connector/antigravityusage` 为 `agy usage --json` 采集器并移除 `statusline` 与文件锁代码；在 `cmd/homepi-node` 移除 `antigravity-statusline` 子命令并为 `antigravity_usage` 配置 `>=interval` 退避策略；更新 `.vibe/HL-Spec.md`、`.vibe/Module-Spec-001-NodeDataCollection.md`、`README.md` 与 `README.zh-CN.md`，补齐单测并通过 `make check`。
