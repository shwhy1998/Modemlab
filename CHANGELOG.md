# Changelog

## v0.2.1 (2026-12-26)

### 修改

- 配置变更期间暂停重启、恢复出厂设置、固件刷写和控制台热更新。维护任务开始后也会阻止新配置写入。
- 桥接配置和整包导入在网络重载成功后开始 60 秒确认倒计时。控制台显示生效、待确认、回滚和失败重试状态。

### 修复

- 备份读取异常或存在未提交的 UCI 变更时中止写入。恢复失败保留快照，允许重试回滚。
- 网络重载失败时自动回滚，拒绝提前确认和空令牌确认。
- 拦截同一通道及跨通道的光口单播、组播 VLAN 冲突。
- 修复 LAN 与光口 VLAN 不同时回读错误，以及裸光口与组播并用时的配置丢失。
- 校验 SSH 公钥编码、类型与字段结构，拦截损坏或截断的公钥。

## v0.2.0 (2026-12-25)

### 新增

- 通道转发支持 F7005TV3 全部 4 个物理网口（`LAN1 2.5G` + `LAN2~LAN4 1G`）自由勾选分配（兼容单线复用与拆口直插），并在前后端自动拦截同物理口重复占用或同 VLAN / 双裸口冲突及光口入站冲突。
- 总览页物理网口栏扩展为 `PON` + `LAN1~LAN4` 四网口展示，并汇总所有活跃 LAN 物理口吞吐速率。
- 新增单二进制热更新接口 `POST /api/v1/system/self-update`、`--version` 参数与「系统维护」控制台热更新卡片（鉴权 + 只读/并发锁 + ELF64 AArch64 校验 + `--version` 试跑 + 原子替换 + 自动重启，光猫不重启零断网），并在 CI 与 Release 产物中附带 `modemlab-linux-arm64`。

### 修复

- 总览页「物理接口状态」改为紧凑单行 5 口布局（PON + LAN1~LAN4，窄屏自动换行），修复 4 网口卡片底部裁切问题并补充完整状态悬停提示。
- 通道转发「二层转发拓扑预览」与 README 改为动态适配单口 VLAN 复用与多口分流直插，移除硬编码单口复用描述。
- 修复 TestTimeoutAutoRollback 在 race 检测下未等待 zte-pond 重启完成的时序抖动。

## v0.1.0 (2026-12-25)

### 新增

- 面向 ZTE ZXHN F7005TV3 的单二进制 Go Web 控制台（内嵌原生前端，6 页签与桌面端 `64px` 可收起图标侧边栏）。
- 总览页提供实时光衰与 BOSA 指标、PPU 硬件卸载槽位、`lan1` 2.5G 硬件吞吐曲线及设备时间/时区显示。
- 光口认证（4 制式切换、空字段防覆盖）与通用二层通道转发（`proto='none'` `interface` 同步、组播防回流、`iptv-mcast-iso` 自启与 `/etc/sysupgrade.conf` 登记）。
- 60 秒防断联自动回滚状态机，覆盖 `network`、`pon`、`system`、`dropbear`、`authorized_keys`、`iptv-mcast-iso` 与 `npu_pon` sysfs；变更管理 IP 时异步延迟重载并引导跳转新地址。
- 轻量会话鉴权（兼容 `/etc/shadow` `$1$`/`$5$`/`$6$`、登录防爆破限流、主动登出）、管理员改密与空密码引导、Dropbear SSH 访问策略与公钥管理（无公钥禁止关闭密码登录）。
- 固件流式上传与 `sysupgrade -T` 校验（并发互斥、64 MB 上限）、JSON 配置导出与一键事务恢复（含 SSH 配置）、恢复出厂设置（`RESET` 二次确认）及 1 MB JSON 请求体上限保护。
- 诊断与日志 4 标签结构化可读视图（光口驱动、PPU 卸载表、网口链路去噪排序、分级 `logread` 筛选）、缩进原始输出切换与一键脱敏复制。
- Phase 2 纯桥接精简固件叠加层（`init.d/modemlab` 接管 `:80` 并启用 `procd` 守护、`99-modemlab-pure-bridge` 首启防失联初始化、`keep.d/modemlab` 升级保留配置）。
- 脱敏免拆机刷机工具集 `tools/flasher/`（`flash-console`、`mtd-env-tool`、`gen-env`）与 GitHub Actions `dev`/PR 校验及 `ccache` 加速构建工作流。

### 移除

- Phase 2 精简纯桥接固件移除路由与冗余 Web 组件（`LuCI`、`uhttpd`、`rpcd`、`firewall4`、`dnsmasq`、`odhcpd`、`odhcp6c`、`ppp`、`default-settings`）。

### 修改

- 统一重绘 Modemlab 品牌 Logo（浏览器标签页 favicon 与侧边栏统一为蓝渐变圆角 + 几何 M 桥接 + 冰蓝光节点），并补充无 VLAN 硬件直通文案说明。

### 修复

- 修复 `zx279133-l2br` 的 `mode=local`（`pon=-`）本地桥槽位被误判为「PPU 直通」的问题，确保仅真实 PON 硬件卸载槽位点亮直通标记。
- `keep.d/modemlab` 补齐 `/etc/rc.d/S99iptv-mcast-iso` 与 `/etc/rc.d/S95iptv-mcast-iso`，避免 `sysupgrade` 升级后的首次启动漏跑 `iptv-mcast-iso` 与 `l2br_epon_untagged=Y`。
- 修复刷机前审计发现的多项稳定性与安全问题（`iptv-mcast-iso` `brport` 有界等待与原子 `nft -f -`、`dropbear` 重载隔离、`fwBusy` 全链路互斥与回滚清理）。
