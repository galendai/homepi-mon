# HomePi Monitor

[English](README.md) | [简体中文](README.zh-CN.md)

HomePi Monitor 是一个双节点、自托管的 Raspberry Pi 信息屏项目，用于展示当前 AI Coding Plan 配额和 API 余额。用户级 daemon `homepi-node` 运行在主力电脑上，只读本地受支持的凭据或 Provider API，把当前指标标准化后通过设备级鉴权接口发送出去；独立的只输出程序 `homepi-display` 运行在 Raspberry Pi / DietPi 上，以 LVGL 像素首页、原生 Token Plan 第二屏和紧凑的 60×20 数据页渲染快照。

项目还提供只监听本机 loopback 的 Web Admin，可管理 Provider 和部署经验证的 Display 配置；GUI 启动时显示 HOME，随后轮播五页 Provider/HomeLab 数据，并支持通过本机管理员 CLI 发布允许列表内的远程显示命令。

> [!IMPORTANT]
> HomePi Monitor 仍在持续开发。Phase 1 至 Phase 4 的代码与自动化门禁已经实现；Windows/Linux node 原生生命周期、真实账号/Provider 对账、真实 HomeLab 服务故障矩阵和最终物理屏肉眼检查仍是明确保留的手动验收项。权威状态见[路线图](.vibe/roadmap.md)。

## 目录

- [为什么使用 HomePi Monitor](#为什么使用-homepi-monitor)
- [功能](#功能)
- [架构](#架构)
- [支持的 Provider](#支持的-provider)
- [环境要求](#环境要求)
- [使用 Mock 数据快速启动](#使用-mock-数据快速启动)
- [安装](#安装)
- [首次配置](#首次配置)
- [Web Admin](#web-admin)
- [通过 CLI 管理 Provider](#通过-cli-管理-provider)
- [以用户服务运行 `homepi-node`](#以用户服务运行-homepi-node)
- [配对并安装 Raspberry Pi Display](#配对并安装-raspberry-pi-display)
- [远程控制 Display](#远程控制-display)
- [配置与数据位置](#配置与数据位置)
- [开发](#开发)
- [构建与发布](#构建与发布)
- [安全模型](#安全模型)
- [故障排查](#故障排查)
- [项目规格](#项目规格)

## 为什么使用 HomePi Monitor

- Provider Key 和本地 CLI 登录态保留在主力电脑上，不下发到物理暴露的 Pi。
- 只展示当前运行状态，不维护历史指标数据库。
- node 或网络临时中断时，继续显示一份最近成功快照。
- 使用适合 480×320 RGB565 framebuffer 的 LVGL 首页和 Token Plan 第二屏，并保留确定性的 60×20 数据页。
- 通过本机浏览器配置 Provider，同时不把管理面暴露到 LAN。
- 使用两个自包含 Go binary，不依赖浏览器运行时、CDN、外部字体或 Node.js。

## 功能

- 支持 macOS、Linux 和 Windows 用户会话的跨平台 `homepi-node` daemon。
- Raspberry Pi ARMv7 kiosk，使用亮青色边框和青/黄色配额进度条。
- 默认使用丰富的 Unicode 线框字符，并提供逐字节安全的纯 ASCII 降级。
- GUI 第二屏仅显示 Token Plan，第三屏以 `API BALANCE` 独立显示 API 主余额，可选第四屏为原生 `OPENCLASH` 页；运行时可选择 `HOME,CODING,API,OPENCLASH` 四屏轮播。
- 标准化当前配额、余额、新鲜度、精度、Provider 健康状态和重置时间。
- 通过鉴权快照和 WebSocket 流服务一个或多个明确配对的 Display 设备。
- 自动生成自签名 TLS 证书，并由 Display 固定证书指纹。
- 操作系统凭据存储：macOS Keychain、Windows Credential Manager、Linux Secret Service；不可用时显式告警并降级为 `0600` 文件。
- loopback-only Web Admin：Provider 草稿、只读测试、差异审查、显式 Apply、失败回滚、CSRF/Origin/Host 防护和服务版本漂移提示。
- 固定操作的 SSH Display 部署：候选校验、原子替换、重启健康确认和失败回滚。
- 五个可配置轮播页面，以及有界的 Prometheus、Grafana、Portainer 当前状态摘要。
- 通过既有 Display 出站流执行允许列表内的远程切页、轮播、刷新、消息和可选亮度命令。
- 用户级服务集成：LaunchAgent、`systemd --user` 或 Windows Scheduled Task。
- 可复现本机构建和 12 个产物的发布矩阵。

### 当前交付状态

| 范围 | 状态 | 说明 |
|---|---|---|
| Node 采集、协议、TLS、设备 ACL | 已实现 | Windows/Linux 原生生命周期验证仍是明确保留的验收项。 |
| Provider 连接器 | 已实现 | 投入实际使用前，仍应把真实账号数值与 Provider 控制台对账。 |
| Raspberry Pi 控制台 kiosk | 已实现 | 支持 `rich`/`ascii` 主题和一份最近成功快照。 |
| Provider Web Admin | 已实现，等待手动验收 | 只监听 loopback；编辑 Provider，并把验证后的事务应用到已安装 node 服务。 |
| 经 SSH 配置 Display | 已实现，等待手动验收 | Web Admin 使用固定 SSH 操作，校验候选、重启固定 unit、确认健康，并在失败时回滚。 |
| HomeLab 页面与轮播 | 已实现，等待手动验收 | 真实 Prometheus/Grafana/Portainer 服务故障验证仍需要用户提供端点和只读凭据。 |
| 远程显示控制 | 已实现，等待手动验收 | 本机管理员 CLI、有界队列/审计、WebSocket ACK、持久幂等和 60×20 消息渲染已有自动化覆盖。 |

## 架构

```mermaid
flowchart LR
    subgraph Host["主力电脑"]
        Browser["本机浏览器"] -->|"仅 loopback"| Admin["Web Admin"]
        Admin --> Config["配置事务服务"]
        Config --> Secrets["操作系统凭据库"]
        Config --> Service["用户服务管理器"]
        Config --> Deploy["固定 SSH Display 部署器"]
        Service --> Node["homepi-node"]
        Secrets --> Node
        Providers["Provider API / 本地 CLI 登录态"] --> Node
        HomeLab["Prometheus / Grafana / Portainer"] --> Node
        Remote["homepi-node remote"] -->|"本机控制凭据"| Node
    end

    subgraph Pi["Raspberry Pi / DietPi"]
        Display["homepi-display"] --> Cache["一份最近成功快照"]
        Display --> GUI["LVGL HOME / TOKEN PLAN + 60×20 数据页"]
    end

    Node -->|"HTTPS + 设备 Token"| Display
    Deploy -->|"经验证的固定操作"| Display
```

Pi 永远不会收到 Provider Key、`auth.json`、Cookie、Authorization Header 或 Provider 原始响应；它只接收标准化且限定到本设备的展示数据。

## 支持的 Provider

| Provider 类型 | 界面名称 | 凭据来源 | 数据路径 |
|---|---|---|---|
| `codex_usage` | Codex (wham/usage) | 只读既有 Codex CLI `auth.json` | 兼容性用量端点 |
| `grok_usage` | Grok Usage | 只读官方 Grok CLI `auth.json` | CLI billing credits 端点返回的消费订阅每周共享用量池 |
| `antigravity_usage` | Antigravity Usage | macOS 或 Linux 上的官方 CLI 状态行 | Gemini 和 Claude/GPT 两个池分别显示剩余百分比和重置时间 |
| `minimax_coding` | MiniMax Coding Plan | MiniMax API / Subscription Key | Token Plan，带一次有界旧路径回退 |
| `kimi_coding` | Kimi Coding Plan | Coding Plan 专用 API Key | 中国大陆版 5 小时/每周余量及月使用量（`region=cn`） |
| `opencode_go` | OpenCode Go | OpenCode 控制台的 Go API Key | 5 小时、每周、每月订阅剩余额度 |
| `deepseek_api` | DeepSeek API | DeepSeek API Key | 官方余额端点 |
| `kimi_api` | Kimi (Moonshot) API | Moonshot API Key | 官方余额端点 |
| `mock` | Mock Fixture | 不需要凭据 | 本地 JSON fixture |
| `prometheus` | Prometheus | 可选只读 bearer token | 有界 instant query 模板 |
| `grafana` | Grafana | 只读 service-account token | 健康与告警规则摘要 |
| `portainer` | Portainer | 只读 API Key | 状态、环境、stack 与容器摘要 |
| `openmeteo` | Open-Meteo Weather | 不需要凭据 | 默认北京实时天气，可用 Provider options 覆盖经纬度、位置和时区 |
| `openclash` | OpenClash / Mihomo | Node 主机上的秘密引用 | 只读代理状态、连接数和轮换主动延迟探测 |

HomePi 不会为任何 Provider 执行登录、登出、Token 刷新或账号切换。登录生命周期完全由对应 Provider 的官方 CLI 或控制台负责。既有登录失效时，HomePi 只报告认证问题，并等待操作者通过官方工具修复。

`openmeteo` 默认使用 `39.9042,116.4074`、`BEIJING` 和 `Asia/Shanghai`，采集当前温度、湿度、WMO 天气码、风速和当日最高/最低温度。采集失败保留上一份天气及其错误分类，不伪造替代值。

添加 OpenClash Provider 时使用版本化秘密引用，不写入明文 Key：

```json
{
  "id": "openclash-lan-router",
  "type": "openclash",
  "account_label": "lan-router",
  "enabled": true,
  "region": "custom",
  "base_url": "http://192.168.10.2:9090",
  "secret_ref": "keyring:openclash-lan-router",
  "interval": "5s",
  "stale_after": "20s",
  "options": {
    "selector": "🚀 PROXY"
  }
}
```

OpenClash 仅当 `base_url` 使用字面私网或 loopback IP 时允许明文 HTTP；使用 hostname 时必须采用 HTTPS。秘密只保存在 Node 主机的凭据库中，从不下发 Display。配置只接受一个启用的 `openclash` Provider，额外条目必须保持禁用。连接器每 5 秒向 Mihomo 的 `/proxies` 和 `/connections` 发起 HTTP GET；每轮按 `checked_at` 从旧到新主动探测 2 个节点，最多 2 个探测并发、单个超时 5 秒，因此 19 个节点约 50 秒完成一轮。旧延迟历史不得冒充当前测量值；`/proxies` 对象缺失属于 schema 错误，非正数 delay 结果按单节点失败处理。普通节点探测失败只把该节点标为 `FAIL`；认证和 rate-limit 失败使整轮采集失败，OpenClash 认证指引指向 Node keyring 而不是官方 Provider 工具。状态超过配置的 20 秒 `stale_after` 后标记为陈旧。

OpenClash 控制严格只读：HomePi 不执行 lan-router UCI 写入、PUT/POST、代理选择切换或服务重启。主动 delay GET 可以返回 HTTP 204，并会更新 Mihomo 的内存延迟历史。这些描述是已实现的代码行为，不代表 Provider 或 Display 已部署；安装、服务重启和 Pi 部署仍需操作者单独明确授权。

## 环境要求

### 主力电脑

- [`go.mod`](go.mod) 声明的 Go `1.26.5` 或更高版本。
- Git，用于源码获取和构建元数据。
- macOS、Linux 或 Windows，用于运行 `homepi-node`。
- macOS/Linux 的仓库脚本需要 GNU Make 和 Bash。
- Web Admin 需要桌面浏览器。
- 建议提供可访问的操作系统 Keyring；无桌面的 Linux 可以使用带告警的 `0600` 文件降级。

### Raspberry Pi Display

- Raspberry Pi 3 Model B+，或发布矩阵支持的其他 Linux 目标。
- 使用 `systemd` 的 DietPi/Debian，用于文档中的 kiosk unit。
- 至少 60 列 × 20 行的控制台。
- Pi 能访问 node 的 HTTPS 监听地址。
- 安装和维护需要 SSH；正常运行时不依赖 SSH。

### 平台说明

- Make/shell 自动化面向 macOS 和 Linux。
- Windows binary 和 Scheduled Task 集成已经实现，但仓库暂时没有 Windows 原生安装脚本。
- 发布矩阵为 `darwin/amd64`、`darwin/arm64`、`windows/amd64`、`linux/amd64`、`linux/arm64` 和 `linux/arm/v7`。

## 使用 Mock 数据快速启动

该路径在本机运行两个程序，使用仓库内 fixture，只在 loopback 上禁用 TLS，不修改正常配置或凭据库。

```bash
git clone <repository-url>
cd homepi-mon

go mod download
make build
```

在第一个终端启动 mock node：

```bash
make run-node
```

在第二个终端启动 Display：

```bash
make run-display
```

Display 会进入终端备用屏幕；按 `Ctrl-C` 停止并恢复原终端。如需覆盖开发 Token，两个命令必须使用相同值：

```bash
export HOMEPI_DEVICE_TOKEN='replace-with-a-local-development-token'
make run-node
# 在第二个终端执行 make run-display 前导出同一个值。
```

`-no-tls` 被刻意限制在 loopback；真实 LAN 部署必须使用 HTTPS 和证书指纹固定。

## 安装

### 1. 在 macOS 或 Linux 从源码构建

```bash
go mod download
make check
make build VERSION=0.1.0

./bin/homepi-node --version
./bin/homepi-display --version
```

binary 会写入 `bin/`。它们是开发产物，执行 `make clean` 会删除。

### 2. 在 macOS 或 Linux 安装持久的本地 binary

先预览操作：

```bash
VERSION=0.1.0 ./scripts/install-local.sh --dry-run
```

把两个 binary 安装到 `$HOME/.local/bin`：

```bash
make install-local VERSION=0.1.0
export PATH="$HOME/.local/bin:$PATH"

homepi-node --version
homepi-display --version
```

安装器会验证两个 binary、原子替换目标，并保留一份 `.previous`。如果已有 `homepi-node` 用户服务在安装前处于 installed/running 状态，安装器会重启并检查服务；否则只更换 binary。

安装器支持以下参数：

```text
scripts/install-local.sh [--install-dir PATH] [--skip-build] [--no-restart] [--dry-run]
```

`make install-local` 是 binary 安装器，**不会**首次注册用户服务。创建有效配置后，需要另行执行 `homepi-node install`。

### 3. 在 Windows 构建

在已安装 Go 的普通 PowerShell 会话中执行：

```powershell
go mod download
New-Item -ItemType Directory -Force bin | Out-Null
go build -trimpath -o bin/homepi-node.exe ./cmd/homepi-node
go build -trimpath -o bin/homepi-display.exe ./cmd/homepi-display
.\bin\homepi-node.exe --version
```

注册 Scheduled Task 前，应把 `homepi-node.exe` 复制到不会随源码目录被清理的、当前用户拥有的持久目录。

## 首次配置

### 1. 创建配置文件

```bash
homepi-node config init
homepi-node config show
homepi-node config validate
homepi-node doctor
```

生成的配置包含一个 source node、一个 loopback HTTPS listener，不包含设备和 Provider。`config init` 会拒绝覆盖已有文件。

默认配置位置遵循操作系统约定：

| 平台 | 默认路径 |
|---|---|
| macOS | `~/Library/Application Support/homepi-node/config.json` |
| Linux | `$XDG_CONFIG_HOME/homepi-node/config.json`；未设置时为 `~/.config/homepi-node/config.json` |
| Windows | `%AppData%\homepi-node\config.json` |

可通过 `HOMEPI_NODE_CONFIG` 使用其他配置文件。支持配置路径的子命令也可以显式传入 `-config`。

### 2. 选择 node 监听地址

初始配置绑定 `127.0.0.1:8443`，适合本地配置，但 Pi 无法访问。真实 LAN 部署时，把 `listen.addr` 改为主机稳定的私网地址或 LAN 接口，并保留自动 TLS：

```json
{
  "schema_version": 1,
  "source_node": {
    "id": "dev-mac",
    "label": "DEV-MAC"
  },
  "listen": {
    "addr": "192.168.1.20:8443",
    "tls": {
      "cert": "auto",
      "key": "auto"
    }
  },
  "devices": [],
  "providers": []
}
```

编辑完整文件时应保留已有的 `schema_version`、`devices` 和 `providers`。每次手工修改后都要验证：

```bash
homepi-node config validate
```

绑定公网接口需要显式设置 `allow_public_bind`。建议使用私有 LAN、Tailscale 或 WireGuard，不要把 node 匿名暴露在 Internet 上。

### 3. 安装用户服务

从持久安装的 binary 执行：

```bash
homepi-node install
homepi-node status
```

服务以当前用户身份注册，不需要 root/SYSTEM 权限。macOS 和 Linux 会在安装时启动；任一平台上的 `status` 如果显示服务未运行，再执行 `homepi-node start`。

## Web Admin

Web Admin 是推荐的 Provider 管理入口。它只监听 `127.0.0.1` 或 `::1`，默认选择随机端口，并在连续一小时没有 HTTP 请求后关闭。

```bash
homepi-node configure
```

如需固定端口或不自动打开浏览器：

```bash
homepi-node configure \
  -addr 127.0.0.1:8765 \
  -idle-timeout 30m \
  -no-browser
```

典型流程：

1. 打开 **Providers**，创建或编辑 Provider 草稿。
2. 需要 Key 时，只在密码输入框中输入。
3. 对新增或凭据变化且启用的 Provider 执行只读 **Test**。
4. 在 **Pending changes** 核对变更。删除 Provider 后，可从 Provider 列表上方的 **Review pending changes** 跳到这里。
5. 点击清单下方的 **Apply** 按钮，保存配置和涉及的版本化秘密引用、重启已安装服务并执行健康检查。如果仅删除两个 Provider，可直接点击 **Apply 2 removals**。

Apply 失败时，事务会恢复之前的配置和秘密集合。页面不会把秘密值返回浏览器，也不会把秘密保存到浏览器持久存储。

顶部 **Runtime alignment** 显示 **Service update required** 时，可对照 **Admin** 与 **Service** 的版本。点击 **Update service** 会安装所示 Admin 构建并短暂重启本机 Node。按钮显示 **Syncing…**，新进程的构建和健康检查通过后，原位置显示 **✓ Synced**。连接中断时页面会自动复查，也可以点击 **Check status** 只读查询结果。草稿可继续编辑或单独执行 **Apply**。

> [!WARNING]
> Apply 会真实重启当前用户的 `homepi-node` 服务。隔离查看界面时可使用 [`scripts/smoke-webadmin.sh`](scripts/smoke-webadmin.sh)，除非确实要更新已配置服务，否则不要点击 Apply。

要更换时钟旁的图片，在 **Display → Home screen image** 选择 PNG 或 JPEG，检查正方形裁切预览后点击 **Apply image to Pi**。浏览器生成的 64×64 像素通过 SSH 写入已保存的 Display 目标。HOME 在下次刷新时显示新图，重启后仍可使用。点击 **Restore default image** 可恢复内置场景。设备需要已应用的 Display 配置，并运行支持自定义图片的 GUI 版本。

## 通过 CLI 管理 Provider

CLI 与 Web Admin 共用同一个配置事务核心，适合自动化和故障恢复。

列出并测试 Provider：

```bash
homepi-node provider list
homepi-node provider test -id codex-main
```

使用官方 CLI 既有的默认 `auth.json` 添加 Codex Usage：

```bash
homepi-node provider add \
  -id codex-main \
  -type codex_usage \
  -account-label main \
  -region global \
  -interval 5m \
  -stale-after 15m
```

使用官方 Grok CLI 默认认证态添加消费订阅每周用量：

```bash
homepi-node provider add \
  -id grok-main \
  -type grok_usage \
  -account-label main \
  -region global \
  -interval 5m \
  -stale-after 15m
```

连接器只读 `~/.grok/auth.json`，主动请求官方 CLI 使用的 billing credits 端点。响应包含 `creditUsagePercent` 时显示每周剩余百分比；Unified Billing 省略该字段且 weekly 周期覆盖采集时刻时，HomePi 按官方 CLI 的零用量语义显示 100% 剩余与真实重置时间。显式 `null` 仍显示 `N/A`；省略百分比且周期已过期或尚未开始时返回 schema 错误。连接器不会启动 Grok、刷新 Token 或修改认证文件。只有官方 CLI 使用其他本地路径时才需要通过 `-auth-file` 指定路径；也可以使用经过校验的 `custom` 区域兼容代理。

在节点主机以运行 `homepi-node` 的系统用户启动 `agy`。在 `~/.gemini/antigravity-cli/settings.json` 中加入以下配置，确认 CLI 的 PATH 能找到 `homepi-node` 后，新开一个 CLI 会话。如果已有自定义状态行，可由原脚本将同一份标准输入另送一份给 HomePi 命令。[Google 状态行配置文档](https://antigravity.google/docs/cli/statusline/)

```json
{
  "statusLine": {
    "type": "command",
    "command": "homepi-node antigravity-statusline",
    "stack_with_default": true
  }
}
```

添加 Provider 并测试首次上报。节点默认每 5 分钟检查一次，有效期为 20 分钟。状态行命令在系统用户缓存目录的 `homepi-node/antigravity` 下保存一份配额文件。如使用 `HOMEPI_NODE_DATA_DIR`，请为 CLI 和节点设置相同的绝对目录。

```bash
homepi-node provider add \
  -id agy-main \
  -type antigravity_usage \
  -account-label main
homepi-node provider test -id agy-main
```

添加需要 API Key 的 Provider，同时避免把 Key 放入 argv 或 Shell 历史：

```bash
read -r -s PROVIDER_KEY
printf '\n'
printf '%s' "$PROVIDER_KEY" | homepi-node provider add \
  -id minimax-main \
  -type minimax_coding \
  -account-label main \
  -region global \
  -interval 5m \
  -stale-after 15m \
  -secret-stdin
unset PROVIDER_KEY
```

添加中国大陆版 Kimi Coding Plan 账号：

```bash
read -r -s KIMI_CODING_KEY
printf '\n'
printf '%s' "$KIMI_CODING_KEY" | homepi-node provider add \
  -id kimi-coding-cn \
  -type kimi_coding \
  -account-label main \
  -region cn \
  -interval 5m \
  -stale-after 15m \
  -secret-stdin
unset KIMI_CODING_KEY
homepi-node provider test -id kimi-coding-cn
```

在 Web Admin 选择 **Kimi Coding Plan**（区域默认 **cn**），填入 Coding Plan 专用 Key，再执行 **Save draft → Test → Apply**。Key 在 [Kimi Code 控制台](https://www.kimi.com/code/console) 创建，不能使用 Moonshot 开放平台的 API Key。HomePi 只读查询 `https://api.kimi.com/coding/v1/usages`，在总览同一行显示上游提供的 5 小时、每周与每月剩余百分比和重置倒计时。MONTH 列代表月总额度剩余；缺少总量时不使用编程额度替代，缺失窗口显示 `--`。月总额度和月编程额度的已用明细仍保留在原详情布局，例如 `MONTH USED: TOTAL 90.5% | CODE 90.3%`。月剩余额度也参与卡片的告警阈值判断。既有 `global` 设置保留历史 `api.kimi.com` 映射；国际账号可选择 `custom`，地址填 `https://api.kimi.ai`。连接器使用 HomePi 客户端身份，仅 HTTP 404 时回退 `/coding/v1/usage`。用量端点属于兼容性 API，响应变化时显示错误。

添加 OpenCode Go 订阅余量：

```bash
read -r -s OPENCODE_GO_KEY
printf '\n'
printf '%s' "$OPENCODE_GO_KEY" | homepi-node provider add \
  -id opencode-go -type opencode_go -account-label main \
  -region global -interval 5m -stale-after 15m -secret-stdin
unset OPENCODE_GO_KEY
homepi-node provider test -id opencode-go
```

在 Web Admin 选择 **OpenCode Go**，填入 [OpenCode 控制台](https://opencode.ai/auth) 的 API Key，再执行 **Save draft → Test → Apply**。连接器每次采集只读查询一次 `https://opencode.ai/zen/go/v1/usage`。紧凑总览一行分列显示 5 小时、每周、每月剩余比例和重置倒计时，三个百分比均为订阅剩余额度，全部参与告警与过期判断。此处不显示另行充值的 Zen 现金余额。支持当前 `usage.rolling/weekly/monthly` 和旧版 `rollingUsage/weeklyUsage/monthlyUsage` 响应；窗口缺失或非法时显示兼容性错误。可使用经过校验的 `custom` 区域兼容代理，无独立 `cn` 端点。

Linux+cgo GUI 的逻辑 `CODING` 页仅显示 Token Plan，每个子页最多容纳 6 个订阅。1–4 个使用 2×2 大卡、40 px 主余量和细进度条，5–6 个切换 2×3 紧凑卡、24 px 主余量。超过 6 个订阅时按 Coding 页配置的停留时间轮换，标题显示 `TOKEN PLAN 1/2`、`TOKEN PLAN 2/2` 等子页编号。主值按 5 小时、每周、每月顺序选择实际可用窗口且不在底部重复，其余窗口、重置倒计时和状态仍完整显示。逻辑 `API` 页改为独立原生 `API BALANCE` 卡片页，最多 8 张卡片按 2×4 排列，每张卡片一行，左侧为服务商名称，右侧为余额，例如 `¥ 49.58` 或 `$ 12.00`。币种为灰色，数字为青绿色。人民币余额低于 `¥ 20.00` 时，数字显示为报警红色。需要 ACTION 指引、缺少快照或数值过宽时，当前页回退到 ASCII 布局。API 卡片超过 8 张时，API 页也会触发回退。远程通知继续覆盖原生页。终端及回退路径的 `CODING` 页默认显示紧凑 `OVERVIEW`，同页包含订阅额度、API 主余额、Pi health、快照年龄和轮播状态。标题栏下方保留横向分割线，数据区为 13 行。完整总览超容量或主值过长时，显示 `COMPACT FULL` 并回退为 `CODING PLANS 1/2` 等完整 Coding 卡片详情子页，按配置的 CODING dwell 间隔切换（默认 15 秒）；API 余额仍可在独立 API 页查看。配额告警期间仍轮换子页，确保每个订阅都可见。远程通知结束后恢复当前页面。页面 ID 和环境配置沿用现有值。离线 `homepi-display preview --snapshot PATH --layout compact` 仍明确拒绝超容量输入，`--layout current` 可重放原三行 Coding 卡片。

四个原生页面的标题栏固定显示 `HOME`、`TOKEN PLAN`、`API BALANCE`、`OPENCLASH`，不显示 hostname，也不绘制重复的第二行标题。OpenClash 页为“每节点一卡”的纯卡片页：2×5、218×42 px 卡片，顶栏、Pi 状态栏和页脚与其他数据页一致。取消原 `PROXY > 当前出口`、连接数和测速年龄副标题栏；当前 active 出口仅通过更亮的 `#315464` 卡片背景和 `#7FB3D5` 边框区分，不再显示副标题或 selected 标记。每张卡只保留一行“名称 + ping”，名称使用 Source Han Sans SC 14 CJK，ping 使用 Montserrat 12，并按字体实际行高垂直居中；没有数值延迟时在 ping 位置显示 `FAIL`、`STALE`、`AUTH` 或 `--`。顶栏右侧使用独立 `OPENCLASH n/m` 子页标签；每个子页显示10张节点卡，19个节点按15秒 dwell 轮换 `OPENCLASH 1/2` 与 `OPENCLASH 2/2`。C 桥接按实际 glyph 度量测量文本；缺字或像素超宽时仅该页回退 ASCII，不做静默裁剪。

添加仓库自带的 Mock fixture：

```bash
homepi-node provider add \
  -id phase1-mock \
  -type mock \
  -account-label demo \
  -interval 5s \
  -stale-after 5m \
  -mock-fixture "$PWD/examples/mock-fixture.json"
```

编辑、停用或删除 Provider：

```bash
homepi-node provider edit -id minimax-main -interval 10m
homepi-node provider edit -id minimax-main -enabled=false
homepi-node provider remove -id minimax-main
```

CLI Provider 写操作会保存配置，但不会自动重启服务。CLI 改动后应显式重载：

```bash
homepi-node stop
homepi-node start
homepi-node status
```

## 以用户服务运行 `homepi-node`

所有支持的 node 平台使用相同生命周期命令：

```bash
homepi-node install
homepi-node start
homepi-node stop
homepi-node status
homepi-node uninstall
```

各平台实现：

| 平台 | 用户级服务 |
|---|---|
| macOS | `~/Library/LaunchAgents/com.galendai.homepi-node.plist` |
| Linux | `~/.config/systemd/user/homepi-node.service` |
| Windows | 名为 `HomePi Monitor` 的 Scheduled Task |

前台运行 daemon 进行诊断：

```bash
homepi-node serve -verbose
```

常用健康和诊断命令：

```bash
homepi-node config validate
homepi-node doctor
homepi-node status
```

`doctor` 输出脱敏的构建、配置、秘密后端、证书指纹、撤销状态和 Provider 摘要，不会输出 Provider Key 或设备 Token。

## 配对并安装 Raspberry Pi Display

初次安装 binary/unit 后，Web Admin 可通过固定 SSH 事务部署已配对 Display。以下步骤仍是受支持的手工安装与恢复路径。

### 1. 在 node 主机配对设备

```bash
homepi-node device add -id pi-kiosk
homepi-node device list
homepi-node doctor
```

`device add` 只显示一次明文设备 Token，应把它安全地保存到 Pi 环境文件。node 使用自动 TLS 启动后，再复制 `doctor` 输出的 SHA-256 证书指纹。

以后撤销 Display：

```bash
homepi-node device revoke -id pi-kiosk
```

### 2. 构建 Display 产物

纯 Go 发布矩阵仍提供原终端 Display：

```bash
make dist VERSION=0.1.0
make verify-release VERSION=0.1.0
```

Raspberry Pi 3 ARMv7 产物为 `dist/homepi-display-0.1.0-linux-armv7`。480×320 LVGL 首页使用独立 ARM64 构建，需要 Docker：

```bash
scripts/build-display-gui.sh dist/homepi-display-gui-linux-arm64
```

该脚本固定 Go/LVGL 版本，静态链接 LVGL，不引入 X11、Wayland、SDL 或外部字体运行时。

### 3. 复制 binary 到 Pi

如果环境使用其他主机名，请替换 SSH alias：

```bash
# ARM64 LVGL GUI：
scp dist/homepi-display-gui-linux-arm64 dietpi:/tmp/homepi-display
# 或按目标架构选择纯 Go ARMv7 终端产物：
# scp dist/homepi-display-0.1.0-linux-armv7 dietpi:/tmp/homepi-display
ssh dietpi
```

在 Pi 上执行：

```bash
sudo install -m 0755 /tmp/homepi-display /usr/local/bin/homepi-display
sudo useradd --system --user-group --home-dir /var/lib/homepi-display \
  --create-home --shell /usr/sbin/nologin homepi-display
sudo install -d -o homepi-display -g homepi-display -m 0750 /var/lib/homepi-display
sudo install -d -m 0755 /etc/homepi-display

/usr/local/bin/homepi-display service-unit | \
  sudo tee /etc/systemd/system/homepi-display.service >/dev/null
/usr/local/bin/homepi-display environment-example | \
  sudo tee /etc/homepi-display/environment >/dev/null
sudo chmod 0600 /etc/homepi-display/environment
sudoedit /etc/homepi-display/environment
```

如果 `homepi-display` 用户已经存在，应跳过 `useradd`，并在继续前确认它的 home、group 和目录所有权。填写以下字段：

- `HOMEPI_NODE_URL`：Pi 可访问的 node HTTPS URL。
- `HOMEPI_DEVICE_ID`：`pi-kiosk` 或上面创建的 ID。
- `HOMEPI_SOURCE_NODE_ID`：node 配置中完全一致的 `source_node.id`。
- `HOMEPI_NODE_CERT_PIN`：`homepi-node doctor` 输出的指纹。
- `HOMEPI_DEVICE_TOKEN`：`device add` 一次性输出的 Token。
- `HOMEPI_DISPLAY_STYLE`：`rich` 或 `ascii`。

- `HOMEPI_HOME_ONLY=true` 锁定 HOME。默认轮播含五个数据页，GUI 构建在前面加入 HOME。
- `HOMEPI_ROTATION_PAGES` 配置有序子集，例如 `API,HOME,OPENCLASH`。`HOMEPI_PAGE_LOCK` 锁定单页。三种模式一次选一种，未使用的新键省略，以兼容旧 Display。

打开 **Display**，在 **Pi startup sequence** 查看进程启动时使用的顺序和时长。点 **Use in draft** 可将这组设置复制到草稿。在 **Screen rotation** 选择自定义轮播，可直接添加、移除和上下移动 Home、Token Plan、API Balance、OpenClash 等屏幕。数据页的时长可调为 5–300 秒，Home 固定为 30 秒，OpenClash 固定为 15 秒。**Lock one screen** 用于固定单屏。

依次点击 **Save draft → Test SSH → Apply to Pi**。Apply 会重启显示服务，编辑草稿后需要重新保存与测试。现有 unit 的页面参数优先于环境模式，页面会标明参数来源和旧 Display 的升级要求。自动恢复会核实旧文件、服务状态和新快照。若提示需要人工核实恢复结果，再次 Apply 前先检查服务与 `/etc/homepi-display/environment.previous`。

已有安装升级到 GUI 时，必须用 `service-unit` 重新生成 unit，并在重启前执行 `sudo systemctl daemon-reload`。新版 unit 通过 `video` 组授予 `/dev/fb0` 访问权限；继续使用旧 unit 会导致 GUI 启动失败。

启用 kiosk：

```bash
sudo systemctl daemon-reload
sudo systemctl enable --now homepi-display.service
sudo systemctl status homepi-display.service
journalctl -u homepi-display.service -n 100 --no-pager
```

仓库提供的 unit 把程序绑定到 `tty1`、关闭 stdin、失败后自动重启，并把可写范围限制在 `/var/lib/homepi-display`。

### 4. 手工运行 Display

前台诊断示例：

```bash
export HOMEPI_NODE_URL='https://192.168.1.20:8443'
export HOMEPI_DEVICE_ID='pi-kiosk'
export HOMEPI_SOURCE_NODE_ID='dev-mac'
export HOMEPI_NODE_CERT_PIN='sha256:replace-with-doctor-fingerprint'
export HOMEPI_DEVICE_TOKEN='replace-with-device-token'
export HOMEPI_DISPLAY_STYLE='rich'

homepi-display run -verbose
```

可用 `homepi-display doctor -node-id dev-mac` 检查本地快照，命令不会输出 Token。

## 远程控制 Display

Phase 4 命令只能在 node 主机本机通过 `homepi-node remote` 发布。CLI 使用 node secret store 中的独立控制凭据鉴权，不复用、也不显示 Display 设备 Token。命令沿 Display 已有的出站鉴权 WebSocket 传输，因此 Pi 不会新增控制端口。

示例：

```bash
# 临时显示 API 30 秒，然后恢复此前轮播位置。
homepi-node remote --device pi-kiosk show-page --duration 30s API

# 相对当前页前后切页，不修改持久页面顺序。
homepi-node remote --device pi-kiosk next-page --duration 20s
homepi-node remote --device pi-kiosk previous-page --duration 20s

# 临时停止轮播，或以 10 秒间隔轮播全部页面。
homepi-node remote --device pi-kiosk set-rotation --duration 2m off
homepi-node remote --device pi-kiosk set-rotation --interval 10s --duration 2m on

# 对全部启用连接器或指定 ID 触发一次有界采集。
homepi-node remote --device pi-kiosk refresh
homepi-node remote --device pi-kiosk refresh prometheus-main grafana-main

# 显示安全的三行消息；文本必须是可打印 ASCII。
homepi-node remote --device pi-kiosk show-message \
  --severity warning --duration 30s 'MAINTENANCE STARTS SOON'
```

仅配置一个 Display 时可省略 `--device`。CLI 默认等待最终 `executed`、`rejected`、`expired` 或 `failed` 结果，并输出结构化 JSON；只有在“命令已入队”已经足够时才使用全局 `--wait=false`。传输 TTL 默认为 30 秒，可通过动作级 `--ttl 5s..5m` 修改。

`set-brightness 0..100` 在允许列表中，但只有 Display 构建配置了受支持的背光驱动时才会成功。标准 DietPi 构建返回 `failed/unsupported_capability`，不会把未发生的亮度变化伪报为成功。

严重告警保留状态、颜色和告警计数，五页仍按配置停留时间继续轮播；告警不抢占远程消息或切页。远程消息覆盖当前页的数据区，远程页面/轮播覆盖优先于自动轮播。覆盖到期后恢复此前页面和剩余停留时间。远程命令永远不会改写 `/etc/homepi-display/environment`。

需要持续固定单页时，可使用 `homepi-display run -page-only CODING`；GUI 下第二页保持显示并停止自动轮播。可选 `HOME/CODING/API/OPENCLASH/HOMELAB/SERVICES/SYSTEM`，不能与 `-home-only` 同时使用。远程 `show-page` 仍可临时覆盖，到期返回固定页；显式 `set-rotation` 可解除固定。该参数只影响本次进程，不改持久页面顺序。

只需要部分页面轮播时，可使用 `homepi-display run -pages HOME,CODING,API,OPENCLASH`。该子集按给定顺序轮播，HOME 固定停留 30 秒，数据页保留各自 dwell（OPENCLASH 为 15 秒），页码依次显示 `1/4`、`2/4`、`3/4`、`4/4`。远程 `show-page`、前后切页和 Web Admin 页面控件同样支持 `OPENCLASH`。该运行时页面不会加入持久五页 `allPages` 配置。`-pages` 不能与 `-home-only` 或 `-page-only` 同时使用，也不修改持久五页配置。

### 恢复与回退

- Display 离线时，daemon 只保留有界且未过期的命令；重连后不会下发已过期命令。
- 重复 command ID 不会重复执行 UI 动作；Display 重启后仍由 Pi 上有界的 `0600` 结果记录识别重放。
- Node 队列与 Display 账本通过原子替换保证正常进程/service 重启恢复。为保持低速存储上的亚秒 UI 时延，不会对每条命令强制 file/directory `fsync`；突然断电时不保证最后一条缓冲命令 exactly-once。
- 临时覆盖可等待 duration 到期，或发送一个更短的新覆盖；持久页面顺序和 dwell 仍由 Web Admin Display 事务管理。
- 回退功能构建时，恢复此前保留的 `homepi-node`/`homepi-display` binary，并重启固定服务。旧 Display 会忽略较新的可选 stream 消息，不需要回退 Pi 配置或监听端口。
- 只通过 node/Display 服务日志检查脱敏元数据；消息审计只包含长度和 SHA-256，不包含全文。

## 配置与数据位置

| 数据 | 默认位置 | 覆盖方式 |
|---|---|---|
| Node 配置 | 操作系统用户配置目录 + `homepi-node/config.json` | `HOMEPI_NODE_CONFIG` 或 `-config` |
| Node 运行数据 | 操作系统用户配置目录 + `homepi-node/` | `HOMEPI_NODE_DATA_DIR` |
| 秘密文件降级目录 | Node 数据目录 + `secrets/` | `HOMEPI_SECRET_DIR` |
| 配置事务数据 | Node 数据目录 | `HOMEPI_DATA_DIR` |
| Display 快照 | 操作系统用户配置目录 + `homepi-display/` | `HOMEPI_DISPLAY_DATA_DIR` 或 `-data-dir` |
| Node 命令队列/结果审计 | Node 运行数据目录 + `commands.json` | `HOMEPI_NODE_DATA_DIR` |
| Display 命令幂等记录 | Display 数据目录 + `command-results.json` | `HOMEPI_DISPLAY_DATA_DIR` 或 `-data-dir` |

Node 数据目录包含生成的 TLS 材料、撤销列表、以服务安装时的日志，以及无法使用 OS Keyring 时的秘密降级文件。不要提交或分享该目录。

## 开发

### 仓库结构

```text
cmd/homepi-node/           daemon、CLI、服务和 Web Admin 入口
cmd/homepi-display/        kiosk 运行时与终端生命周期
internal/configtx/         共享 Provider/配置事务服务
internal/commandbus/       daemon 有界命令队列与结果审计
internal/connector/        Provider 适配器与公共 HTTP 策略
internal/nodeapi/          鉴权快照与事件流 API
internal/protocol/         Wire 与指标契约
internal/remotecontrol/    Display 校验、幂等与 UI 动作
internal/ui/               确定性 60×20 renderer 和 golden 文件
internal/guirender/        LVGL fbdev 首页与旧数据页像素后端
internal/webadmin/         内嵌 loopback Web Admin 与静态资源
internal/install/          各平台用户服务集成
internal/kioskunit/        经审计的 DietPi systemd 模板
examples/                  Mock fixture
scripts/                   构建、检查、发布和安装自动化
.vibe/                     产品、架构、模块和测试规格
```

### 规格优先工作流

修改行为前：

1. 阅读 [PRD](.vibe/PRD.md)、[高层规格](.vibe/HL-Spec.md)以及对应的模块/测试规格。
2. 在实现前更新规格和测试用例。
3. 只进行解决当前问题所需的最小范围代码修改。
4. 先执行针对性测试，再执行完整质量门禁。
5. 把实际结果写回对应的 `.vibe/Test-Module-*.md`。
6. Git commit 前请求用户检查。

代码注释和 Commit Message 使用英文；`.vibe/` 下的项目设计、开发和测试规格使用简体中文。

### 常用开发命令

| 命令 | 用途 |
|---|---|
| `make check` | 检查格式，执行 `go vet ./...` 和 `go test ./...`。 |
| `make test` | 执行全部 Go 测试。 |
| `make vet` | 执行 Go 静态分析。 |
| `make fmt` | 使用 `gofmt` 重写 Go 文件，执行后应审查 diff。 |
| `make build` | 为当前平台构建两个 binary 到 `bin/`。 |
| `make golden` | 重新生成 60×20 UI golden 文件，必须人工检查视觉 diff。 |
| `make dist` | 交叉构建六平台发布矩阵。 |
| `make verify-release` | 构建、生成校验和并验证恰好 12 个发布产物。 |
| `scripts/build-display-gui.sh` | 使用 Docker 构建 ARM64 LVGL Display。 |
| `make install-local` | 原子安装当前平台 binary 到用户目录。 |
| `make clean` | 删除仓库中的 `bin/` 和 `dist/` 产物。 |

需要时直接执行针对性或 race 测试：

```bash
go test ./internal/webadmin ./internal/configtx -count=1
go test -race ./cmd/homepi-node ./internal/webadmin ./internal/configtx -count=1
go test ./internal/ui -count=1
```

使用非默认端口检查内嵌 Web Admin：

```bash
HOMEPI_WEBADMIN_ADDR=127.0.0.1:18765 \
  ./scripts/smoke-webadmin.sh -idle-timeout 10m
```

Smoke 进程本身是临时的，但 Apply 仍会操作当前用户的真实服务管理器，应把 Apply 视为状态变更操作。

### 依赖与格式检查

```bash
go mod verify
gofmt -l cmd internal
go vet ./...
go test ./...
git diff --check
```

测试结束后必须清理临时 fixture、证书、脚本和运行数据。

## 构建与发布

向本地 binary 注入发布版本：

```bash
make build VERSION=1.2.3
./bin/homepi-node --version
```

构建并验证完整发布矩阵：

```bash
make dist VERSION=1.2.3
make verify-release VERSION=1.2.3
```

发布验证器要求六个目标各有两个 binary，总计恰好 12 个产物，并生成 `dist/SHA256SUMS`。同版本出现额外产物时会直接失败，不会静默把它加入发布。

发布自动化可显式设置构建元数据以获得确定性结果：

```bash
VERSION=1.2.3 \
COMMIT=abc1234 \
BUILD_DATE=2026-08-12T00:00:00Z \
./scripts/build.sh
```

## 安全模型

- `homepi-node` 必须以登录用户运行，不能使用 root 或 SYSTEM。
- Provider 凭据只保留在 node 主机；Pi 只接收标准化展示指标。
- 不要通过 argv 传递 Provider Key；使用 Web Admin 密码框、`-secret-stdin` 或受控环境变量。
- 不要提交 Node 数据目录、生成证书、带本地信息的配置变体、环境文件或设备 Token。
- `/etc/homepi-display/environment` 必须使用正确所有者并保持 `0600`。
- 真实 LAN Display 使用 HTTPS 和 `homepi-node doctor` 提供的证书指纹。
- loopback Web Admin 不是 LAN 或公网管理 API，不要把它放在公网反向代理后面。
- 自定义 Provider URL 会阻止私网/link-local metadata 目标，操作者仍应只使用可信 HTTPS 端点。OpenClash 是明确的 LAN 例外：只有字面私网/loopback IP 可以使用 HTTP，hostname 必须使用 HTTPS。
- Codex `auth.json` 只读打开，不跟随符号链接，也不会被 HomePi 刷新或修改。
- Grok 本地 `auth.json` 只读打开，不跟随符号链接，也不会发送到 Pi；HomePi 不登录、不刷新、不写回认证文件，只向官方 CLI 使用的兼容性 billing 端点发起只读请求。
- 撤销设备会删除配置和已存凭据，并持久化 Token 哈希，使泄漏的旧 Token 继续被拒绝。
- 远程命令发布使用独立的本机控制凭据；Display Token 不能发令，浏览器 Origin 被拒绝，Pi 不新增入站监听。
- 远程命令状态有界且 mode 为 `0600`；完成后的消息只保留长度与 SHA-256 元数据。

规范性契约见 [HL-Spec 安全规格](.vibe/HL-Spec.md#10-安全规格)。

## 故障排查

### `no -config file and no -device-id; nothing to serve`

先创建正常配置：

```bash
homepi-node config init
homepi-node config validate
```

`-device-id`/`-mock-fixture` 是兼容旧 Mock 开发流程的参数，不是推荐的生产配置方式。

### Web Admin 提示服务版本不同

点击提示条中的 **Update service** 可以安装所示 Admin 构建。新进程健康检查失败时，Web Admin 会尝试恢复并启动上一版，并显示恢复结果。如果服务已停止或尚未安装，先用 `homepi-node status` 检查。源码目录也支持通过 `make install-local` 手动安装。

### Web Admin Apply 提示服务未安装

使用持久 binary，验证配置，再注册用户服务：

```bash
homepi-node config validate
homepi-node install
homepi-node status
```

### Provider needs attention

```bash
homepi-node provider list
homepi-node provider test -id <provider-id>
homepi-node doctor
```

- `codex_usage` 必须通过官方 Codex CLI 修复登录；HomePi 不刷新登录态。
- `grok_usage` 如需修复登录，应运行官方 Grok CLI；HomePi 不执行登录、刷新或修改 `auth.json`。
- Antigravity 卡片可与节点主机上 `agy` 的 `/usage` 面板核对。新读数来自 CLI 的状态行上报。只运行桌面 App 或 IDE 时，显示端保留最近一次读数和观测时间。上报中断超过有效期后，卡片显示 `STALE`。手动刷新会重读最近一份本地数据。[Antigravity CLI 配额面板](https://antigravity.google/docs/cli/commands/usage)
- Grok Unified Billing 在当前有效 weekly 周期内省略百分比字段时，按官方 CLI 的零用量语义显示 100% 剩余。显式 `null` 仍显示 `N/A`；已过期或尚未开始的周期不适用零用量兼容。
- API Provider 应在 Web Admin 重新输入 Key，并在 Apply 前执行只读 Test。
- Schema 错误可能表示上游响应发生变化；提交问题时只能保留脱敏样本。
- 遵守 Provider rate limit，不要把采集周期设为低于表单规定的最小值。

### Pi 显示旧数据或无法连接

按顺序检查：

1. Node 主机上的 `homepi-node status` 和 `homepi-node doctor`。
2. Pi 的 `HOMEPI_NODE_URL`、source node ID、device ID、Token 和证书指纹。
3. LAN 防火墙是否允许访问 node 配置的 HTTPS 端口。
4. Pi 上的 `journalctl -u homepi-display.service -n 100 --no-pager`。
5. 使用 `homepi-display doctor -node-id <source-node-id>` 检查缓存快照。

不要用 `-no-tls` 绕过 LAN TLS 问题；该参数会按设计拒绝非 loopback HTTP。

### 秘密存储显示 `file-fallback`

HomePi 无法打开原生 Keyring，改为在秘密目录写入独立的 `0600` 文件。桌面 Linux 应确保 Secret Service 会话可用；无桌面 node 应严格保护目录、备份和用户账号。`homepi-node doctor` 会报告后端类型，但不会输出秘密值。

### 终端尺寸不足

kiosk 需要 60×20 控制台。调整 Linux console 字体、屏幕旋转或 framebuffer 配置。当前字体缺少丰富线框/块字符时，使用 `HOMEPI_DISPLAY_STYLE=ascii`。

## 项目规格

`.vibe` 目录是范围和验收的事实来源：

- [产品需求](.vibe/PRD.md)
- [高层规格](.vibe/HL-Spec.md)
- [路线图](.vibe/roadmap.md)
- [Node 数据采集规格](.vibe/Module-Spec-001-NodeDataCollection.md)
- [TUI Dashboard 规格](.vibe/Module-Spec-002-TUIDashboard.md)
- [Web Admin 规格](.vibe/Module-Spec-005-WebAdmin.md)
- [构建自动化规格](.vibe/Module-Spec-006-BuildAutomation.md)
- [项目文档规格](.vibe/Module-Spec-007-ProjectDocumentation.md)
- [ASCII / Console UI 规格](.vibe/UI-Spec-001-ASCII-Design.md)

当 README 与已认证规格不一致时，以规格和实际可执行行为为准，并提交文档修复。
