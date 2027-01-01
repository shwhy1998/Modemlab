# Modemlab

**[加入 Telegram 交流群](https://t.me/+YIZ3-voH3ug4NDBl)**，讨论刷机、桥接配置和故障排查。分享截图或日志前，请遮盖密码、LOID、SN 和 MAC 地址。

面向 **ZTE ZXHN F7005TV3**（`ZX279133`，1× 2.5G `lan1` + 3× 1G `lan2~lan4`，10G-EPON 非对称 / XG-PON 双模，兼容 EPON / GPON）的纯光猫二层桥接固件与单二进制 Go Web 控制台，基于 `fxfall/ZWRT`（ImmortalWrt 25.12 / Linux 7.3.x，`npu_pon` / `zfp-l2b`）。

> [!NOTE]
> **上游 `fxfall/ZWRT` NNP 架构适配说明**：上游 `fxfall/ZWRT` 已下线原 `next` 分支（`npu_pon` / `zfp-l2b` 驱动栈），并将单体驱动 `kmod-nnp` + 预编译微码 `nnp-firmware` 的 `nnp` 分支转正为默认分支 `master`。经源码与上游核实，当前 `master` **尚未提供面向纯桥接光猫的 PON↔LAN 二层透明桥接硬件直通**（PON 口已关闭二层桥接硬件回退，PPPoE 等非 IP 帧回退 CPU 软转发），且 `10G-EPON`、外置 `RTL8221B` 2.5G 口及冷启动业务流下发仍待收敛。因此**现网固件维持已发布的稳定底座，暂不推进 `master` 适配或云编译重编**（`.github/workflows/build-f7005tv3.yml` 暂不可直接触发），后续进展以 [fxfall/ZWRT#839](https://github.com/fxfall/ZWRT/issues/839) 为前置条件，待上游明确补齐 PON 纯桥接硬件卸载后再评估迁移；Go Web 控制台仍可独立热更。

## 核心定位

- **专机专用（F7005TV3）**：仅保留实机支持的 4 种光口模式（`10G-EPON 10G/1G`、`XG-PON 10G/2.5G`、`EPON 1G`、`GPON`）与 1× 2.5G（`lan1`）+ 3× 1G（`lan2~lan4`）4 口自由分配（兼容单口 VLAN 复用与多口分流直插）。
- **纯二层直通**：不做 NAT、不做 DHCP/RA，后台管理挂载于 `br-lan`，避免污染下游主路由或误改管理桥失联。
- **配置保存与失败恢复**：光口、桥接、管理网络、SSH、校时与 PHY 变更点击「保存并应用」后直接提交。写入或重载失败时自动恢复。断联不会撤销成功的修改，变更管理 IP 后请使用新地址登录。
- **无地域预设与离线友好**：通过通用二层通道规则与 JSON 配置导入/导出适配各地宽带与 IPTV；前端资源经 `go:embed` 内嵌于单静态 Go 二进制，光猫端零外部运行依赖。

## 控制台概览

控制台采用 React + TypeScript + Tailwind CSS + shadcn/ui 构建，支持浅色 / 深色主题、移动端自适应与 `Ctrl+K` 全局检索，包含 6 个主视图：

1. **总览**：光口与系统指标摘要、动态二层转发拓扑、15 分钟服务端持续采样的流量趋势图与网口详情。
2. **光口认证**：4 制式切换、LOID / SN / PLOAM / MAC 与 DDM 偏移配置，以及重新注册、校准 BOSA、重初始化等光口运维。
3. **通道转发**：4 网口自由绑定与冲突拦截、VLAN / IPTV 组播防回流、无标签硬件直通，以及按实机驱动能力自适应的网口 PHY 调整（自动协商/锁速、EEE、流控）。
4. **访问与安全**：`/etc/shadow` 登录鉴权与改密，Dropbear SSH 端口、监听接口、空闲超时与公钥管理。
5. **诊断与日志**：光链路趋势、ONU 协议与脱敏报文、PPU 硬件转发与在线自检（`zwrt-ppu-selftest`）、网口/组播状态对照及分级日志筛选。
6. **系统维护**：独立管理网络、控制台单二进制热更新、`sysupgrade.bin` 刷写、NTP 校时、JSON 备份恢复、CPU 调频与面板熄灯，以及重启 / 恢复出厂。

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

刷机工具二进制通过独立 Release（`flasher-*`）单独发布，包含 `flash-console-windows-amd64.exe` 与 `mtd-env-tool-linux-arm64`（仓库内不提交预编译产物）。**请勿将个人 MTD 完整备份或 `env_stock.bin` 提交至任何公开仓库。**

## Releases 产物说明

三类产物独立发版、各仅保留最新 1 个 Release（历史版本记录见 `CHANGELOG.md`）：

- **控制台独立发版（`vX.Y.Z`，Latest）**：日常 Web 控制台迭代仅发布 `modemlab-linux-arm64` 与 `SHA256SUMS.txt`，在光猫网页「系统维护 → 固件与热更新」上传即可 2 秒原子热更，光猫不重启、宽带与 IPTV 零中断。
- **刷机工具独立发版（`flasher-*`）**：发布 `flash-console-windows-amd64.exe`、`mtd-env-tool-linux-arm64` 与 `SHA256SUMS.txt`（免拆机首刷与环境备份工具套件，独立维护发版，不再随固件包重复携带）。
- **整机固件云编译（`f7005tv3-*`）**：由 GitHub Actions（`.github/workflows/build-f7005tv3.yml`）基于 `fxfall/ZWRT`（`zte_f7005tv3`）按需触发构建并在 `main` 默认自动发布纯固件 Release（已内置 `Modemlab`，不再单独附带 `modemlab-linux-arm64` 或刷机工具）：
  - `zwrt-zte-zx279133-zte_f7005tv3-initramfs.itb` / `test.itb`（内存试跑 / TFTP 首刷版）
  - `zwrt-zte-zx279133-zte_f7005tv3-squashfs-sysupgrade.bin`（正式刷入闪存版）
  - `sha256sums.txt`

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
