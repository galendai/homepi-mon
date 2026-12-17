# 产品路线图 (Roadmap)

## Now（当前迭代）

- [ ] DietPi 实机升级 GUI Display 并迁移四屏启动参数，完成物理屏轮播顺序、停留时间与回滚验收
- [ ] Web Admin 补齐 Provider 类型目录、OpenClash `selector` 表单字段与单实例启用校验提示

## Next（下一阶段）

- [ ] Display 实时上报当前展示页（`Now showing`），Node 按设备维护状态与过期并在 Web Admin 呈现
- [ ] 完成真实 HomeLab（Prometheus / Grafana / Portainer）故障矩阵与 Provider 控制台人工对账验收

## Later（远期备选）

- [ ] Windows（Scheduled Task）与 Linux（`systemd --user`）`homepi-node` 实机服务生命周期验证及原生安装脚本
- [ ] 扩展候选 Provider 连接器（OpenAI API、GLM、Gemini 等）与竖屏显示适配

## Done（已完成）

- 双节点安全采集与同步基线（`homepi-node` / `homepi-display`、自签 TLS 指纹固定、设备 Token ACL、系统凭据库、单份离线快照）
- 多源只读连接器（Codex、Grok、MiniMax、Kimi Coding/API、OpenCode Go、DeepSeek、Open-Meteo、OpenClash、Prometheus/Grafana/Portainer）
- 480×320 LVGL 原生四屏（HOME 天气像素页、TOKEN PLAN、API BALANCE、OPENCLASH 单行节点延迟卡）及 `60×20` ASCII/Rich TUI 回退
- Loopback Web Admin（Provider 草稿/只读测试/原子事务、后台服务版本漂移检测与一键更新、固定 SSH 操作的 Display 部署与回滚）
- 允许列表内的本机 CLI 与 Web Admin 远程显示控制（切页、轮播、刷新、通知及持久幂等队列）
- 迁移至 Vibe Lean v3 工作流并完成公开仓库全量 Git 历史环境隐私清洗
- Google Antigravity 双池配额接入（`AGY Gemini` / `AGY Claude`，改用官方 `agy usage --json` 主动采集）与原生 `TOKEN PLAN` 超 6 卡自动分页
- 树莓派物理按键控制与低写入关机加固（`Pin 29–40` 五键直达永久 `HOLD` + `AUTO/HOLD` 切换、四屏亮黄 `HOLD` 提示、独立 `homepi-powerkey` 1.5 秒长按黑屏安全关机、5 分钟快照落盘节流、停用 swap 与 `/boot/firmware` 只读挂载）
