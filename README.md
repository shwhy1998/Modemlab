# Modemlab

面向 **ZTE ZXHN F7005TV3**（`ZX279133`，1× 2.5G `lan1` + 3× 1G `lan2~lan4`，10G-EPON 非对称 / XG-PON 双模，兼容 EPON / GPON）的纯光猫二层桥接固件与单二进制 Go Web 控制台，基于 `fxfall/ZWRT`（ImmortalWrt 25.12 / Linux 7.3.x，`npu_pon` / `zfp-l2b`）。

## 核心定位

- **专机专用（F7005TV3）**：仅保留实机支持的 4 种光口模式（`10G-EPON 10G/1G`、`XG-PON 10G/2.5G`、`EPON 1G`、`GPON`）与 1× 2.5G（`lan1`）+ 3× 1G（`lan2~lan4`）4 口自由分配（兼容单口 VLAN 复用与多口分流直插）。
- **纯二层直通**：不做 NAT、不做 DHCP/RA，后台管理挂载于 `br-lan`，避免污染下游主路由或误改管理桥失联。
- **防断联安全机制**：涉及光口、桥接、管理 IP、SSH、网口 PHY 及管理白名单 ACL 的写入均先提供人类可读脱敏预览（扩展接口默认仅预览），执行后进入 **60 秒前端心跳确认窗口**，超时自动回滚。
- **无地域预设与离线友好**：通过通用二层通道规则与 JSON 配置导入/导出适配各地宽带与 IPTV；前端资源经 `go:embed` 内嵌于单静态 Go 二进制，光猫端零外部运行依赖。

## 控制台结构（6 页签）

控制台采用 React + TypeScript + Tailwind CSS + shadcn/ui 构建，支持浅色 / 深色主题、移动端自适应布局、`Ctrl+K` 全局检索直达子页签与复合 Hash 路由（`#page/subtab`）：

1. **总览**：常驻设备栏（窄屏自动切换光口摘要条）、动态二层转发拓扑（`PON` ↔ 业务通道 ↔ `LAN1~LAN4`）、多时间窗实时流量曲线与点击式端口详情抽屉。
2. **光口认证**（4 子页签：接入与认证 / 身份伪装与校准 / 物理层与硬件 / OLT 业务流）：4 制式切换、LOID / Password / SN / MAC / DDM 功率偏移配置（空字段防覆盖）、BOSA 校准信息与 OLT 业务流查看。
3. **通道转发**（4 子页签：业务通道 / 物理网口与 PHY / 硬件卸载 (PPU) / 管理入口）：4 网口自由绑定与冲突拦截、VLAN / IPTV 组播防回流、PPU 硬件直通、管理 IP/MTU/网关/DNS 配置，以及实时网口 PHY 管理（自动协商/锁速、EEE、非对称流控写后回读与 60 秒回滚）。
4. **访问与安全**（3 子页签：管理员与会话 / SSH 访问 / 管理访问控制）：`/etc/shadow` 登录鉴权与防爆破限流、`root` 改密同步、Dropbear SSH 端口/监听接口/空闲超时/公钥解析校验（无公钥禁关密码登录），以及基于 nftables 原子表的 IPv4 管理白名单 ACL（60 秒回滚、确认后 UCI 持久化与启动前恢复）。
5. **诊断与日志**（7 子页签：光链路趋势 / ONU 协议 / 控制报文抓包 / PPU 硬件转发 / 网口与链路 / IPTV 组播 / 系统日志）：默认每 10 秒自动采样、24h 内存光功率/温度趋势与 FEC 增量、按需脱敏报文快照、在线 PPU 硬件自检（`zwrt-ppu-selftest`）、IPTV 组播软硬表对照与分级 `logread` 日志过滤。
6. **系统维护**（4 子页签：固件与热更新 / 时间与备份 / 硬件与电源 / 重启与重置）：控制台单二进制无感热更新（免重启、业务零中断）、`sysupgrade.bin` 流式校验刷写（64 MB 上限）、NTP 校时（支持局域网地址）、JSON 备份与事务恢复、CPU 调频与面板 LED 熄灯、MTD 分区查看，以及重启 / 恢复出厂设置（`RESET` 二次确认）。

## 本地开发与编译

从仓库根目录执行以下命令。开发环境需要 **Go 1.24+** 与 **Node.js 22.13+**（光猫端无需 Node.js）。前端位于 `frontend/`，Vite 构建产物输出至 `web/dist/` 供 Go 内嵌：

```powershell
# 安装前端依赖、构建静态资源并运行 Go 测试
npm ci --prefix frontend
npm run build --prefix frontend
go test -race ./...
```

本地联调可在两个终端分别启动后端模拟服务与 Vite 热重载（`/api` 请求自动代理至模拟服务）：

```powershell
# 终端一：本地模拟模式（免登录）
go run ./cmd/modemlab -mock -no-auth -listen 127.0.0.1:18169

# 终端二：前端开发服务器
npm run dev --prefix frontend -- --host 127.0.0.1
```

交叉编译 F7005TV3（`linux/arm64`）单静态二进制：

```powershell
$env:GOOS="linux"; $env:GOARCH="arm64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags="-s -w" -o dist/modemlab-linux-arm64 ./cmd/modemlab
```

## 免拆机刷机工具（F7005TV3 HW V3.1）

仓库 `tools/flasher/` 提供纯离线免拆机刷机工具源码，详见 [`tools/flasher/README.md`](tools/flasher/README.md)：

- **`flash-console`**：本地 Web 刷机控制台（默认 `127.0.0.1:8787`），内置受限 TFTP（UDP 69），全程动态校验 CRC32 / MD5 / SHA256。
- **`mtd-env-tool`**：光猫端 Linux `arm64` 静态 MTD ioctl 安全擦写工具（坏块检查、页对齐写入、全量回读校验）。
- **`gen-env`**：可选离线 env 生成 CLI（从 `mtd1_u-boot.bin` 或 `env_stock.bin` 生成 `env_final.bin`）。

工具二进制随固件 Release 自动构建发布（仓库内不提交预编译产物）。**请勿将个人 MTD 完整备份或 `env_stock.bin` 提交至任何公开仓库。**

## Releases 产物说明

- **控制台独立发版（`vX.Y.Z`）**：日常 Web 控制台迭代仅发布 `modemlab-linux-arm64` 与 `SHA256SUMS.txt`，在光猫网页「系统维护 → 固件与热更新」上传即可 2 秒原子热更，光猫不重启、宽带与 IPTV 零中断。
- **整机固件云编译（`f7005tv3-*`）**：由 GitHub Actions（`.github/workflows/build-f7005tv3.yml`）基于 `fxfall/ZWRT`（`zte_f7005tv3`）按需触发构建，包含：
  - `zwrt-zte-zx279133-zte_f7005tv3-initramfs.itb` / `test.itb`（内存试跑 / TFTP 首刷版）
  - `zwrt-zte-zx279133-zte_f7005tv3-squashfs-sysupgrade.bin`（正式刷入闪存版）
  - `modemlab-linux-arm64`、`mtd-env-tool-linux-arm64`、`flash-console-windows-amd64.exe` 与 `sha256sums.txt`

## 致谢（Credits）

- **[fxfall/ZWRT](https://github.com/fxfall/ZWRT)**（作者 **fxfall** 及全体 ZWRT 社区贡献者）：提供中兴 `ZX279133` 开源内核补丁、`npu_pon` / `zfp-l2b` 硬件加速驱动、`zte-pon-tools` / `zte-core`、`zte_f7005tv3` 机型设备树与镜像配方；本项目固件直接基于 `fxfall/ZWRT` 二次定制与精简构建。
- **[ImmortalWrt](https://github.com/immortalwrt/immortalwrt)** 与 **[OpenWrt](https://openwrt.org/)**：提供 `openwrt-25.12` 构建系统及 `procd` / `ubus` / `netifd` / `uci` / `sysupgrade` 基础框架。
- **Linux 内核与底层开源组件**：Linux Kernel（`GPL-2.0-only`）、[Netfilter / nftables](https://netfilter.org/)（`GPL-2.0-only`）、[Dropbear SSH](https://matt.ucc.asn.au/dropbear/dropbear.html)（`MIT`）、BusyBox（`GPL-2.0-only`）、`iproute2` / `ethtool` / `mtd-utils`（`GPL-2.0`）、[Go 语言标准库](https://go.dev/)（`BSD-3-Clause`，本项目 Go 控制台与刷机工具零第三方 Go 模块依赖）。
- **社区先行者与测试者**：感谢 ZWRT 及光猫社区中参与 `ZX279133` / `F7005TV3` 硬件分析、原厂分区研究、光模块校准与真机测试的各位开发者与玩家。

## 开源许可证与合规声明（License）

- 本仓库自有源码（Go Web 控制台、叠加层脚本、GitHub Actions 工作流与 `tools/flasher/`）遵循 **[GPL-2.0-only](LICENSE)** 开源许可证，与上游 `fxfall/ZWRT`、`ImmortalWrt`、`OpenWrt` 及 Linux 内核保持一致。
- Releases 分发的固件镜像（`sysupgrade.bin` / `initramfs.itb`）基于 `fxfall/ZWRT` 与 `ImmortalWrt` 构建，整体遵循 **GPL-2.0-only**；镜像内包含的各独立开源组件分别遵循其各自许可证（`GPL-2.0`、`MIT`、`BSD` 等）。
- **对应源码与可复现构建说明**：本项目不 Fork 上游仓库，每次固件 Release 均在发布说明中明确标注对应的上游 `fxfall/ZWRT` Commit SHA，并完整公开叠加层文件（`firmware/files/`）、裁剪配置与可复现的 GitHub Actions 构建工作流（`.github/workflows/build-f7005tv3.yml`）。

## 免责与商标声明（Disclaimer）

- 本项目为社区个人二次定制与学习研究项目，**与中兴通讯（ZTE）、中国电信/中国移动/中国联通、`fxfall/ZWRT`、`ImmortalWrt` 或 `OpenWrt` 官方均无隶属、合作或背书关系**；文中提及的品牌、商标与产品型号归其各自权利人所有。
- 刷写第三方固件及操作 MTD 环境变量存在设备变砖、业务中断或失去原厂保修的风险，**请务必提前完整离线备份原厂分区**；使用本项目代码、工具及固件产物产生的一切风险由使用者自行承担。
- **隐私提醒**：严禁在 Issue、PR 或任何公开仓库中上传未脱敏的宽带 LOID、账号密码、设备 SN、MAC 或原厂 MTD 完整备份。
