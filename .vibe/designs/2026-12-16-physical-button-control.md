# 物理按键控制与低写入关机加固

用户已于 2026-12-16 确认本方案（方案 1：6 键全落 `Pin 29–40` 安全区 + 系统降写加固）。目标是为 Raspberry Pi 3B+ 3.5 寸屏 Kiosk 增加面包板物理按键直达切屏、永久锁定（HOLD）、安全关机及低频落盘节流，同时保持无按键硬件时的故障开放（fail-open）降级与既有 Web Admin / 远控安全边界不变。

## 硬件与引脚分配（`Pin 29–40` 零冲突区）

使用 40-pin 穿通转接板引出 `Pin 29–40`（3.5 寸 SPI 屏 `tft35a` 仅插 1–26 针，29–40 完全无物理与电气冲突），开机直接由带开关电源线控制：

- `Pin 29 (GPIO 5)` → `KEY_F13` (183)：切到 `HOME` 并永久 `HOLD`
- `Pin 31 (GPIO 6)` → `KEY_F14` (184)：切到 `TOKEN PLAN`（`CODING`）并永久 `HOLD`
- `Pin 33 (GPIO 13)` → `KEY_F15` (185)：切到 `API BALANCE`（`API`）并永久 `HOLD`
- `Pin 35 (GPIO 19)` → `KEY_F16` (186)：切到 `OPENCLASH` 并永久 `HOLD`
- `Pin 37 (GPIO 26)` → `KEY_F17` (187)：`AUTO` ↔ `HOLD` 切换
- `Pin 40 (GPIO 21)` → `KEY_POWER` (116)：安全关机键（独立远离放置，需连续按住 1.5 秒）
- `Pin 39 (GND)`：6 颗按键另一脚共地

以上 6 个引脚均为标准 ~50kΩ 内部上拉，可选统一串接 1kΩ 限流电阻；不占用 `Pin 3/5`（保留未来硬件 I2C）。

## 交互状态机与优先级

- **永久锁定（HOLD）**：按下 1–4 号直达键立即切到对应页并永久锁定，直至用户按 5 号键解锁、收到远程 `set_rotation enabled=true` 或重启服务（不跨重启写盘）。在已锁定目标页再按同一页键保持幂等锁定。
- **解锁恢复（AUTO）**：按下 5 号键在 `HOLD` 与 `AUTO` 之间切换；从 `HOLD` 解锁回 `AUTO` 时重置当前页的完整停留倒计时，避免立刻跳页。
- **多子页行为**：锁定在 `TOKEN PLAN`（> 6 卡）或 `OPENCLASH`（> 10 节点）时，主页面固定不切走，子页仍按停留时间自动翻页。
- **与远程控制协作**：
  - 任意 1–5 物理按键立即清除当前 `RemoteNotice` 和临时远程切页覆盖（`remotePage`），让站在屏幕前的操作立即得到反馈。
  - 本地 `HOLD` 期间收到临时远程 `show_page` 或 `show_message`，到期后自动回到原本地锁定页；收到远程 `set_rotation enabled=true` 解除锁定。
- **视觉反馈**：四屏右下角统一展示 `n/m AUTO xs` / `n/m HOLD`（补齐 `HOME` 页 `PageText` 与 `124px` 宽度），`HOLD` 态以高对比琥珀黄（`#F4C542`）高亮，`AUTO` 态提亮至 `#C7D4CF`。

## 软件架构与安全边界

1. **`internal/localinput`**：Linux 下扫描 `/dev/input/event*`，按设备能力位仅打开暴露 `KEY_F13`–`KEY_F17` 的切屏设备（显式排除 `ADS7846 Touchscreen`、`vc4-hdmi` 与 `shutdown_button`），仅对切屏设备执行 `EVIOCGRAB` 防止按键事件泄漏到 `tty1`。仅处理按下事件（`EV_KEY` `value == 1`），内置 150ms 软件去抖冷却（兜底内核 `gpio-key` 5ms 默认防抖），并定期重扫以支持热插拔与无硬件静默降级。
2. **`cmd/homepi-display/main.go`**：`loop()` 新增独立 `inputCh` 立即唤醒 `draw()`（绕过 1 秒 tick 与 200ms 同步合并延迟）。不新增 `/etc/homepi-display/environment` 键，不改变 Web Admin `displaydeploy` 协议。
3. **`internal/remotecontrol`**：仅新增 `ClearNotice()`，不改变任何远程命令鉴权、校验、幂等或审计逻辑。
4. **权限隔离的安全关机守护（`homepi-display power-button` + `homepi-powerkey.service`）**：`homepi-display.service` 继续以非特权 `homepi-display` 用户和 `NoNewPrivileges=yes` 运行，仅通过 `udev` 规则（或 `input` 组）读取切屏按键设备；安全关机由独立的 `homepi-powerkey.service`（无网络、`ProtectSystem=strict`、`ProtectHome=yes`）仅监听 `shutdown_button` 设备的 `KEY_POWER`，连续按住满 1.5 秒后按固定顺序执行：`systemctl stop homepi-display.service` → 将 `/dev/fb0` 清黑作为视觉确认 → `systemctl poweroff`。
5. **快照低频落盘节流（`internal/syncclient`）**：新增可选 `MinPersistInterval`（默认 `0` 保持既有测试语义，`homepi-display run` 设为 5 分钟）及退出前 `FlushSnapshot()`。进程启动后首份比磁盘更新的快照、任意 `SourceEpoch` 变更与 `SIGTERM` 退出均立即落盘，保证 Web Admin 的 Display/Provider Apply 25 秒健康校验不受影响，同时将稳态 SD 卡写入频次降低 90% 以上。

## DietPi 实机部署与降写加固（阶段 B，需二次授权）

- 修改 `/boot/firmware/config.txt` 加载 5 路 `dtoverlay=gpio-key` 与 1 路 `dtoverlay=gpio-shutdown,gpio_pin=21,active_low=1,gpio_pull=up,debounce=100`；
- 部署最小权限 `udev` 规则、新版 ARM64 GUI 二进制、`homepi-display.service` 与 `homepi-powerkey.service`；
- 关闭 `/var/swap` 并移除对应 `/etc/fstab` 条目，将 `/boot/firmware` 设为默认只读挂载（`ro`）。

## 验证与验收

- 阶段 A：`make check`、`go test -race ./...`、`make build` 与 `scripts/build-display-gui.sh dist/homepi-display-gui-linux-arm64`。
- 阶段 B：实机检查 `/proc/bus/input/devices`、逐键切屏与亮黄 `HOLD`、短按关机键不关机、长按 1.5 秒黑屏并安全停机、关闭 swap 与 `/boot/firmware` 只读、以及 `vcgencmd get_throttled=0x0`。
