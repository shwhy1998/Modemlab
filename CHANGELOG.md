# Changelog

## flasher-20270101-r2 (2027-01-01)

> 本次为免拆机刷机工具套件独立发版（含 `flash-console-windows-amd64.exe` 与 `mtd-env-tool-linux-arm64`，**两者需配套替换**），无需更新光猫控制台或重刷固件。本次改动已通过全量离线单测（含故障注入）、Linux `-race` 并发检测与双端交叉编译校验，未在未刷机原厂硬件上进行实机回归。

### 修复

- 加固写入结果未知时的设备端防重入保护：`mtd-env-tool` 新增 `/tmp/.modemlab-mtd1.lock` 非阻塞排他锁与 `--idle` / `--confirm` 校验，配合 `/tmp/.modemlab-env-pending` 待核查标记及步骤 3 `/tmp/.modemlab-upgrade-<boot_id>` 独占锁，阻止断联后跨进程重复擦写或格式化；当前闪存已与目标一致时跳过擦写，重启前再次复核闪存与锁状态。
- 加固本地固件选择与校验：同类镜像按 SHA256 去重并拦截内容冲突，补齐 FIT 头合法性校验、固件 `SHA256SUMS.txt` 清单核对及内存镜像快照固化。
- 修复更换电脑 IP 后普通写入与未绑定紧急恢复被误拒的问题：统一原厂备份与旧 IP 派生环境核验，保留 MD5 快径并在必要时回读完整 128 KiB 快照校验。
- 修复内置 TFTP 协商阶段 `ACK 0` 连续 5 次超时后的处理逻辑，改为直接中止传输，禁止原地错误降级。

## flasher-20270101 (2027-01-01)

> 本次为免拆机刷机工具套件独立发版（含 `flash-console-windows-amd64.exe` 与 `mtd-env-tool-linux-arm64`），无需更新光猫控制台或重刷固件。本次改动已通过全量离线单测、Linux `-race` 并发检测与双端交叉编译校验，未在未刷机原厂硬件上进行实机回归。

### 修改

- 统一 `flash-console` 步骤 0/1 与 `gen-env` 的原厂 env 备份与最终 env 生成校验；同一台设备更换电脑 IP 重跑时自动按新 IP 重新生成目标 env，并在步骤 1 未通过前自动禁用网页端「步骤 2」重启按钮。

### 修复

- 加固步骤 0/1 原厂备份隔离与恢复原厂保护：本地 `backup/env_stock.bin` 损坏或与当前设备关键参数不一致时直接中止，阻止跨设备混用；恢复原厂支持同进程 `boot_id` 绑定与重开后的分区 MD5 核验，防止跨设备误刷或误锁死。
- 加固内置 TFTP 与原厂 Telnet 链路：补齐 TFTP 传输边界保护、校验与临时文件原子落盘，并将 Telnet 命令结束标记改为纯 POSIX `echo`，兼容无 `printf` 的极简原厂 BusyBox；同步补齐重启前后 `boot_id` 防串机守卫。
- 加固 `mtd-env-tool` 写入前擦除守卫，在执行擦除前完成分区大小与镜像校验，降低异常输入导致 `u-boot-env` 受损的风险。
- 补齐步骤 3 格式化 `mtd7` 前的挂载与占用进程预检（兼容 `none` 根文件系统挂载并跳过已退出的短生命周期进程 FD），严格区分 SSH 断联重启（退出码 `255`）与 `sysupgrade` 真实失败。

## v0.3.4 (2026-12-31)

> 本次仅更新控制台。F7005TV3 用户可在「系统维护 → 固件与热更新」上传 `modemlab-linux-arm64`，无需重刷固件。

### 新增

- 支持将物理网口 PHY 配置（自动协商、速率、EEE、流控）持久化至 `/etc/config/modemlab`，并在光猫开机启动时自动恢复已保存的面板熄灯模式与网口 PHY 参数。
- 配置备份导出与导入新增硬件设置（CPU 调频与面板熄灯）及网口 PHY 参数，向下兼容旧版备份。

### 修改

- 在「通道转发 → 物理网口与 PHY」补充修改参数可能触发网口短时重连及自动/手动刷新说明；在「系统维护 → 硬件与电源」明确熄灯模式仅跳过含 `LOS` 的指示灯且重启后保持；更新「时间与备份」的备份范围说明。

### 修复

- 为固件镜像校验（`sysupgrade -T`）增加 30 秒超时与子进程终止保护，避免校验卡死长期占用固件操作锁。
- 将 `/etc/config/modemlab` 与 `/etc/config/cpufreq` 纳入升级保留清单及整包配置导入的自动回滚快照，补齐新建配置回滚时的未提交 UCI 清理、`/etc/init.d/cpufreq` 重载与运行时硬件/PHY 状态重放。
- 将 CPU 调频策略的内核可用性校验（`scaling_available_governors`）前移至预览阶段，硬件页与配置导入在落盘前即拦截内核不支持的策略；写入 `scaling_governor` 后若后续 UCI 提交失败自动回退原值。

## flasher-20261230 (2026-12-30)

> 本次为免拆机刷机工具套件独立发版（含 `flash-console-windows-amd64.exe` 与 `mtd-env-tool-linux-arm64`），无需更新光猫控制台或重刷固件。

### 修改

- 刷机工具套件与整机固件解耦：后续 `f7005tv3-*` 固件构建不再打包携带 `flash-console` 与 `mtd-env-tool`（并补加 `--latest=false` 避免覆盖控制台 `Latest` 标签），统一通过 `flasher-*` 独立 Release 分发完整刷机套件。

### 修复

- 修复 Windows 管理员平铺目录运行 `flash-console` 时工作目录误落 `C:\Windows\System32` 的问题，扩展可执行文件同目录工具/固件探测并忽略 `go run` 临时目录。
- 调整步骤 3 执行顺序为「核对 `/proc/mtd` → 上传 `/tmp/sysupgrade.bin` → 校验 SHA256 → `sysupgrade -T` 预检 → 格式化 `mtd7` → `sysupgrade -n`」，避免上传或校验失败前提前清空 `ubi` 分区，并停止忽略 `sysupgrade -n` 失败错误。
- 修复 `flash-console` 内置 TFTP 的 `tftpActive` 并发读写竞态、补齐 RRQ/WRQ 对端 TID 校验与重复 ACK 防重传，并修复 0 字节文件进度除零。
- 为本地 POST 接口增加同源 `Origin` 校验（跨站返回 `403`）；刷机页面新增 `mtd_env_tool` 状态卡、固件分项缺失提示、任务执行中按钮禁用锁、无打断日志滚动及步骤 4 纯桥接无 DHCP / 空密码 / 网页热更新说明。

## flasher-20261229-r2 (2026-12-29)

> 本次仅更新免拆机刷机工具 `flash-console`（无需更新光猫控制台或重刷固件）。

### 修复

- 修复步骤 1 校验 `mtd_env_tool` 时误将 `fileDigests` 的 SHA256 返回值当成 MD5 比对，导致必然报「mtd_env_tool MD5 不匹配」的问题，并在失败日志中打印本地期望 MD5 便于核对。
- 加固步骤 0 原厂备份保护：本地已存在合法 `backup/env_stock.bin` 时保留原文件不覆盖，并拒绝将已修改为 ZWRT 的 env 作为首次原厂备份写入。
- 为步骤 3 `sysupgrade.bin` SSH 上传补齐 `BatchMode=yes` 与 `ConnectTimeout=8`，与命令执行保持一致。

## flasher-20261229 (2026-12-29)

> 本次仅更新免拆机刷机工具 `flash-console`（无需更新光猫控制台或重刷固件）。

### 修复

- 修复 `flash-console` 原厂 Telnet 登录握手：账号、密码与命令统一改发标准 `\r\n`，用状态机完整过滤跨包 IAC 与子协商序列。
- 修复登录后遇到 `Last login:` 欢迎语被宽泛 `"login:"` 规则误判为密码错误的问题；兼容无尾随空格与带 ANSI 颜色码的 Shell 提示符，对非常规提示符自动使用 `echo` 回显探针确认登录。
- 细分 Telnet 登录失败原因（账号密码被拒绝、连接被光猫断开、等待提示符超时），并在页面日志与提示中输出脱敏后的光猫末尾回显。
- 将页面状态接口对 `:23` / `:22` 的探活周期降至 5 秒，并在执行刷机步骤期间跳过探活，减少对原厂 `telnetd` 并发连接的干扰。

## v0.3.3 (2026-12-29)

> 本次仅更新控制台。F7005TV3 用户可在「系统维护 → 固件与热更新」上传 `modemlab-linux-arm64`，无需重刷固件。

### 修复

- 统一页面与备份导入的桥接校验，管理网桥固定为 `br-lan`，网口限 LAN1 至 LAN4，光口仅在 VLAN 模式下允许附加组播 VLAN。拦截映射到同一 UCI 配置段的桥名，防止覆盖已有配置。
- 清除旧网桥成员、MTU、MAC 或 NTP 服务器列表失败时停止提交，避免新旧配置混用。光口认证和 MAC 写入报错时隐藏敏感值。
- 桥接或配置导入失败时，一并恢复 IPTV 开机链接和 `/etc/sysupgrade.conf`，兼容旧版 S95 与现行 S99 链接。
- 修复导入备份时 NTP 已禁用且服务器列表为空却仍保持启用的问题。旧备份缺少 NTP 配置时保留设备原设置。

## v0.3.2 (2026-12-29)

> 本版本为纯控制台更新，固件底座无需重编；现网 F7005TV3 可直接在「系统维护 → 固件与热更新」上传 `modemlab-linux-arm64` 无重启热更新。

### 新增

- 后端新增 2 秒周期、15 分钟容量的服务端流量环形缓冲与 `GET /api/v1/traffic` 接口，总览页挂载、切换后台标签页或断线重连后自动补齐历史曲线，彻底消除趋势图断点。

### 修改

- 简化全站配置写入交互：普通设置统一改为「保存并应用」，取消预览弹窗、还原按钮与 60 秒二次确认，写入或重载失败时自动恢复原配置；保留备份导入、刷机与恢复出厂的显式确认。
- 将「管理网络」独立移至「系统维护」首项（仅保留管理 IP、掩码与可选网关），将无标签直通两开关并入「通道转发 → 业务通道」（旧 `#bridge/offload` 自动跳转），PPU 硬件槽位与自检集中保留在「诊断与日志」。
- 优化界面排版与交互细节：全站表格列头与内容统一居中，简化物理网口列表与紧凑 PHY 设置弹窗，重绘 SC/APC 光口与侧视卡扣 RJ45 图标，平滑流量趋势曲线并持久化时间窗，收紧侧边栏与抽屉滚动条。
- 面板指示灯表格的 LAN1–4 改为直接取总览真实链路状态（避免采样闪烁亮度导致状态跳变）。

### 移除

- 移除顶部「网络」冗余页签与管理白名单 ACL 功能（保留 IPTV 组播防回流所需的 nftables 规则）。

### 修复

- 修复光口运维操作（重新注册 / 校准 BOSA / 重初始化）调用不存在的 `/usr/sbin/zte-pon-mgr` 报错，改为调用真机 `/usr/sbin/zte-ponctl`（`reregister` / `recalibrate` / `reinit`）。
- 修复 CPU 调频策略写入错误 UCI 键名 `cpufreq.global.governor` 导致重启后策略失效的问题，对齐实机 `/etc/init.d/cpufreq` 使用的 `cpufreq.cpufreq.governor0`。
- 修复 GPON / XG-PON 的 PLOAM 密码 UCI 键名与上游 `zte-pon-tools` 不一致的问题，改为写入 `pon.main.registration_id`（读取兼容 `regid` 与旧键）。
- 修复 `lan1`（2.5G 口）在 ZWRT 精简 `ethtool --show-eee` 输出下无法识别 EEE 状态的问题，并识别 `Supported pause frame use: No` 能力标志，对 `npu` 驱动不支持的流控开关在前端自动置灰、后端明确拦截。
- 修复面板熄灯模式关闭后未受 `/etc/config/system` 托管的电源灯与 PON 灯无法恢复亮起的问题。
- 修复明文 HTTP（如 `192.168.1.1`）下浏览器的剪贴板复制失败问题，补充降级复制兜底。

## v0.3.1 (2026-12-27)

### 修改

- **PHY 与管理白名单接入 60 秒防断联回滚**：`POST /api/v1/ports/phy` 与 `POST /api/v1/system/acl` 共用确认窗口与运行态快照；管理白名单改用 nftables 原子替换专用表，确认后写入 UCI 并在控制台启动监听前自动恢复，SSH 端口变更或回滚时同步受保护端口。
- **扩展接口默认预览与精细化写入**：`/api/v1/{ports/phy,system/acl,system/hardware}` 仅在显式传入 `dry_run: false` 时执行写入；PHY 仅下发实际变更参数，保留非对称流控（如仅 RX 开启）并在写后回读，失败自动恢复。
- **前端交互与移动端体验优化**：全局搜索（`Ctrl+K`）支持按关键词（如「白名单」「NTP」）直达具体子页签并支持键盘导航；配置变更预览改为人类可读摘要与脱敏展示（原始执行计划可展开复制）；移动端网口/通道表改为自适应卡片布局并固定「调整」入口，二级多页签（含诊断 7 页签）改为紧凑换行布局；窄屏总览页新增光口摘要条，详情抽屉补充快捷跳转并重绘拓扑图 RJ45 水晶头图标。

### 修复

- 修复自动协商关闭（强制锁速）时的状态误判，以及 EEE/流控 `ethtool` 执行错误被静默忽略的问题。
- 修复真机 `zte-ponctl status-json` 返回字符串 `"1"`/`"0"` 导致「发送使能」「光信号丢失」「业务就绪」显示为 `—`（及误染告警色）的问题。
- 修复子页签切换丢失草稿、取消跳转后地址栏丢失子页签、网口读取失败误显示零错包、面板熄灯说明与真机 6 颗 LED 节点不符，以及「访问与安全」「系统维护」切子页签时加载框闪烁抽搐的问题。

## v0.3.0 (2026-12-27)

### 新增

- 基于 React + TypeScript + Tailwind CSS + shadcn/ui 全面重构 Web 控制台，采用 UniFi Console 风格布局（图标窄轨、常驻设备栏、动态二层转发拓扑、实时流量趋势与端口详情抽屉，支持浅色/深色主题与 `Ctrl+K` 全局检索）。
- **诊断与日志**页拆分为 7 个全宽分页（光链路趋势 / ONU 协议 / 控制报文抓包 / PPU 硬件转发 / 网口与链路 / IPTV 组播 / 系统日志），统一收口 PPU 硬件自检入口并重构自检结果卡片排版。
- 新增光口详情（`zte-ponctl status-json`）、端口 PHY 协商/EEE/流控管理、硬件指示灯与 CPU 调频策略、管理口 IPv4 白名单 ACL 及在线 PPU 硬件自检（`zwrt-ppu-selftest`）接口与页面。
- 支持复合 Hash 子页签路由（`#page/subtab`），刷新浏览器不再跳回默认首页或首个子页签。

### 安全与加固

- 校验并收敛管理口端口与 ACL IPv4 CIDR 输入，拦截 nftables 规则注入并在首次写入前自动初始化 `/etc/config/modemlab`。
- 全站 HTTP 响应补充 `X-Content-Type-Options: nosniff`、`X-Frame-Options: DENY` 与 `Referrer-Policy: same-origin` 安全头；会话 Cookie 依据请求协议自动设置 `Secure` 标志。
- 补齐桥接 MTU（`576..9000`）、6 字节 MAC 地址与管理口 DNS 的前后端联动校验；区分固件/热更新上传超限（413）与格式错误（400）并确保 multipart 流正确关闭。

### 修复

- 修复 `zwrt-ppu-selftest --all --json` 在 ZWRT 25.12 真机下的解析适配，以及将 PPU 微码地址 `ovf_pc` 误判为硬件槽位满或溢出的前端误报。
- 修复网络活动曲线因短采样间隔或后台切页造成的断点与归零尖刺，修复抽屉打开时双滚动条问题，同步更新浏览器页签图标为新版五柱波形 Mark。
- 修复 Dropbear SSH `Interface` 读写对齐与 `idle_timeout` / `gateway_ports` 持久化；将 `modemlab` 正常启动日志改写至 `stdout`，避免 `procd` 误标为 `daemon.err`。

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
