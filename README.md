# Modemlab

面向 **ZTE ZXHN F7005TV3**（`ZX279133`，1× 2.5G `lan1` + 3× 1G `lan2~lan4`，10G-EPON 非对称 / XG-PON 双模，兼容 EPON / GPON）的纯光猫二层桥接固件与单二进制 Go Web 控制台，基于 `fxfall/ZWRT`（ImmortalWrt 25.12 / Linux 7.3.x，`npu_pon` / `zfp-l2b`）。

## 核心定位

- **专机专用（F7005TV3）**：仅保留实机支持的 4 种光口模式（`10G-EPON 10G/1G`、`XG-PON 10G/2.5G`、`EPON 1G`、`GPON`）与 1× 2.5G（`lan1`）+ 3× 1G（`lan2~lan4`）4 口拓扑（支持单口 VLAN 复用与分口直插）。
- **纯二层直通**：不做 NAT、不做 DHCP，后台管理固定挂载于 `br-lan`（支持单口 VLAN 复用与分口直插访问），避免误改管理桥导致失联；写入前提供变更预览与 60 秒防断联自动回滚。
- **无地域预设**：通过通用可组合二层通道规则与纯 JSON 配置导入/导出适配各地宽带与 IPTV 场景。
- **离线友好**：控制台静态资源内嵌在 Go 二进制中。NTP 可使用主路由的局域网地址，诊断页支持读取脱敏报文摘要和筛选系统日志。

## 控制台结构（6 页签）

控制台支持浅色和深色主题、可折叠侧栏和移动端布局。

1. **总览**：查看收发光功率、模块温度、设备负载及 PPU 槽位，切换带宽时间窗，点选 PON 或 LAN1~LAN4 查看接口详情。
2. **光口认证**：4 模式切换、LOID / Password / SN / MAC / 运营商协议配置（空字段防覆盖）及 4 步 OLT 上线排障流水线。
3. **通道转发**：查看光口到网口的转发路径，配置业务通道、VLAN、组播与硬件直通。管理地址和掩码挂载在 `br-lan` 上，支持单口 VLAN 复用与多口分配。
4. **访问与安全**：轻量会话鉴权（`/etc/shadow` 校验、防爆破限流、登出）、管理员 `root` 改密同步与空密码引导、Dropbear SSH 服务/端口/密码登录策略及全宽 `authorized_keys` 公钥编辑（无公钥禁关密码登录）。
5. **诊断与日志**：5 个子标签（光链路 / ONU 协议 / 转发与网口 / IPTV 组播 / 系统日志），支持默认每 10 秒自动刷新与手动刷新、24h 内存光功率/温度趋势与 FEC 增量、按需脱敏报文快照、IPTV 组播软硬表对照与防回流核对，以及网口筛选与分级 `logread` 系统日志过滤。
6. **系统维护**：控制台单二进制热更新（免重启、业务零中断）、固件 `sysupgrade.bin` 流式上传校验（并发互斥、64 MB 上限）、NTP 时间同步（支持局域网 IP）、JSON 备份与一键事务恢复（含 SSH）、设备重启及恢复出厂设置（`RESET` 二次确认）。

## 本地开发与编译

从仓库根目录执行以下命令。开发环境使用 Go 1.24+ 和 Node.js 22.13+（22.x）。前端位于 `frontend/`，采用 React、TypeScript、Tailwind CSS、shadcn/ui 和 Lucide。Vite 将构建结果写入 `web/dist/`，供 `go:embed` 打包。光猫无需安装 Node.js。

```powershell
# 首次运行或依赖变动后安装依赖；每次修改前端后重新构建，再测试和编译 Go。
npm ci --prefix frontend
npm run build --prefix frontend
go test ./...
```

本地预览可直接打开 `http://127.0.0.1:18169`。开发时在第二个终端启动 Vite，打开它输出的本地地址即可热重载，`/api` 请求会转发至模拟服务。

```powershell
# 终端一：仅本地模拟，无需登录
go run ./cmd/modemlab -mock -no-auth -listen 127.0.0.1:18169

# 终端二：前端热重载
npm run dev --prefix frontend -- --host 127.0.0.1
```

```powershell
# 交叉编译 F7005TV3 (linux/arm64) 单二进制
$env:GOOS="linux"; $env:GOARCH="arm64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags="-s -w" -o dist/modemlab-linux-arm64 ./cmd/modemlab
```

## 免拆机刷机工具（F7005TV3 HW V3.1）

仓库 `tools/flasher/` 提供纯离线免拆机刷机工具源码，详见 [`tools/flasher/README.md`](tools/flasher/README.md)：

- **`flash-console`**：本地 Web 刷机控制台（默认 `127.0.0.1:8787`），内置受限 TFTP（UDP 69），全程动态校验 CRC32 / MD5 / SHA256。
- **`mtd-env-tool`**：光猫端 Linux `arm64` 静态 MTD ioctl 安全擦写工具（坏块检查、页对齐写入、全量回读校验）。
- **`gen-env`**：可选离线 env 生成 CLI（从 `mtd1_u-boot.bin` 或 `env_stock.bin` 生成 `env_final.bin`）。

工具二进制由 GitHub Actions 自动构建发布（仓库内不提交预编译产物）。**请勿将个人 MTD 完整备份或 `env_stock.bin` 提交至任何公开仓库。**

## 固件云编译产物（Releases）

GitHub Actions 基于 `fxfall/ZWRT`（`zte_f7005tv3`）构建并发布：

- `zwrt-zte-zx279133-zte_f7005tv3-initramfs.itb`（内存试跑/首刷版）
- `test.itb`（与 `initramfs.itb` 一致，方便 TFTP 引导）
- `zwrt-zte-zx279133-zte_f7005tv3-squashfs-sysupgrade.bin`（正式刷入闪存版）
- `modemlab-linux-arm64`（单二进制控制台，支持网页「控制台热更新」2 秒无感升级）
- `mtd-env-tool-linux-arm64`、`flash-console-windows-amd64.exe`（免拆机刷机工具）
- `sha256sums.txt`（SHA256 校验表）

## 致谢（Credits）

- **[fxfall/ZWRT](https://github.com/fxfall/ZWRT)**（作者 **fxfall** 及全体 ZWRT 社区贡献者）：提供中兴 `ZX279133` 开源内核补丁、`npu_pon` / `zfp-l2b` 硬件加速驱动、`zte-pon-tools` / `zte-core`、`zte_f7005tv3` 机型设备树与镜像配方；本项目固件直接基于 `fxfall/ZWRT` 二次定制与精简构建。
- **[ImmortalWrt](https://github.com/immortalwrt/immortalwrt)** 与 **[OpenWrt](https://openwrt.org/)**：提供 `openwrt-25.12` 构建系统及 `procd` / `ubus` / `netifd` / `uci` / `sysupgrade` 基础框架。
- **Linux 内核与底层开源组件**：Linux Kernel（`GPL-2.0-only`）、[Netfilter / nftables](https://netfilter.org/)（`GPL-2.0-only`）、[Dropbear SSH](https://matt.ucc.asn.au/dropbear/dropbear.html)（`MIT`）、BusyBox（`GPL-2.0-only`）、`iproute2` / `ethtool` / `mtd-utils`（`GPL-2.0`）、[Go 语言标准库](https://go.dev/)（`BSD-3-Clause`，本项目 Go 控制台与刷机工具零第三方 Go 模块依赖）。
- **社区先行者与测试者**：感谢 ZWRT 及光猫社区中参与 `ZX279133` / `F7005TV3` 硬件分析、原厂分区研究、光模块校准与真机测试的各位开发者与玩家。

## 开源许可证与合规声明（License）

- 本仓库自有源码（Go Web 控制台、叠加层脚本、GitHub Actions 工作流与 `tools/flasher/`）遵循 **[GPL-2.0-only](LICENSE)** 开源许可证，与上游 `fxfall/ZWRT`、`ImmortalWrt`、`OpenWrt` 及 Linux 内核保持一致。
- Releases 分发的固件镜像（`sysupgrade.bin` / `initramfs.itb`）基于 `fxfall/ZWRT` 与 `ImmortalWrt` 构建，整体遵循 **GPL-2.0-only**；镜像内包含的各独立开源组件分别遵循其各自许可证（`GPL-2.0`、`MIT`、`BSD` 等）。
- **对应源码与可复现构建说明**：本项目不 Fork 上游仓库，每次 Release 均在发布说明中明确标注对应的上游 `fxfall/ZWRT` Commit SHA，并完整公开叠加层文件（`firmware/files/`）、裁剪配置与可复现的 GitHub Actions 构建工作流（`.github/workflows/build-f7005tv3.yml`）。

## 免责与商标声明（Disclaimer）

- 本项目为社区个人二次定制与学习研究项目，**与中兴通讯（ZTE）、中国电信/中国移动/中国联通、`fxfall/ZWRT`、`ImmortalWrt` 或 `OpenWrt` 官方均无隶属、合作或背书关系**；文中提及的品牌、商标与产品型号归其各自权利人所有。
- 刷写第三方固件及操作 MTD 环境变量存在设备变砖、业务中断或失去原厂保修的风险，**请务必提前完整离线备份原厂分区**；使用本项目代码、工具及固件产物产生的一切风险由使用者自行承担。
- **隐私提醒**：严禁在 Issue、PR 或任何公开仓库中上传未脱敏的宽带 LOID、账号密码、设备 SN、MAC 或原厂 MTD 完整备份。
