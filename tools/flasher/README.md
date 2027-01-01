# F7005TV3 免拆机刷机工具套件

面向 **ZTE ZXHN F7005TV3（HW V3.1，256 MiB SPI-NAND，`ZX279133`）** 的纯离线免拆机刷机工具集，配合 `Modemlab` 精简纯桥接固件使用。

> **风险提示（必读）**
>
> - 本工具**仅适用于 F7005TV3 HW V3.1**（原厂 `mtd1=3M` `u-boot`、`mtd3=4M` `parameter tags`；ZWRT 目标布局 `kernel=16M@0x01700000`、`ubi=216M@0x02700000`）。
> - **严禁用于 F7005MV3 或其他型号/闪存布局设备**。
> - **严禁擦写 Bootloader 代码区（`0x000000–0x27ffff`）**；本工具仅操作环境变量块（`/dev/mtd1 @ 0x280000`，128 KiB）。
> - 刷机前强烈建议先完整备份 `mtd1`、`mtd2`、`mtd3`、`mtd4`、`mtd5`、`mtd8`、`mtd9` 并妥善离线保存。

## 组件说明

| 组件 | 路径 / 产物 | 说明 |
| --- | --- | --- |
| `flash-console` | `flash-console-windows-amd64.exe` | 本地 Web 刷机控制台（默认 `http://127.0.0.1:8787`），内置受限 TFTP 服务端（UDP 69），全程动态校验 CRC32 / MD5 / SHA256 |
| `mtd-env-tool` | `mtd-env-tool-linux-arm64` | 运行在光猫端的 Linux arm64 静态 MTD ioctl 安全擦写工具（坏块检测、页对齐写入、全量逐字节回读校验） |
| `gen-env` | `gen-env` | 可选离线 CLI：当已有原厂 `mtd1_u-boot.bin`（3 MiB）或 `env_stock.bin`（128 KiB）时，直接生成 `backup/env_stock.bin` 与 `env_final.bin` |

## 刷机前准备

1. **物理连接**：拔掉光猫光纤；用网线直连光猫 **千兆 LAN 口（LAN2 / LAN3 / LAN4）**——注意：**切勿插 2.5G 口（LAN1）**，原厂 U-Boot TFTP 仅在千兆口工作。
2. **电脑网络**：将有线网卡设为静态 IP `192.168.1.100 / 255.255.255.0`（或启动 `flash-console` 时用 `-pc-ip` 指定），并确保系统防火墙放行 **UDP 69** 入站流量。
3. **开启原厂 Telnet**：按对应固件方法提前开启光猫原厂 Telnet（`192.168.1.1:23`），记录登录账号与密码（`flash-console` 不内置任何默认密码）。
4. **目录放置**：分别从最新 `flasher-*` 独立 Release 下载刷机工具、从 `f7005tv3-*` 固件 Release 下载固件镜像，置于同一工作目录（固件也可放在 `firmware/` 子目录）：
   - `flash-console-windows-amd64.exe`（或本机编译的 `flash-console`，来自 `flasher-*`）
   - `mtd-env-tool-linux-arm64`（来自 `flasher-*`）
   - `firmware/test.itb`（即 `*f7005tv3*initramfs*.itb`，来自 `f7005tv3-*`）
   - `firmware/*f7005tv3*sysupgrade*.bin`（或重命名为 `sysupgrade.bin`，来自 `f7005tv3-*`）
   - 建议将同一固件发行版的 `sha256sums.txt` 放入 `firmware/`。Windows 下把工具的 `SHA256SUMS.txt` 留在工作目录或 `tools/`，避免两个同名清单互相覆盖。控制台与写入工具须使用同一套新版，旧写入工具无法通过空闲状态检查。

控制台检查工作目录及其 `tools/`、`firmware/`、`backup/` 子目录。同类镜像内容相同可保留多个文件名，内容不同时需移走多余版本。引导镜像须通过 FIT 头检查。存在固件清单时，缺项、冲突或摘要不符都会阻止对应步骤。缺少固件清单时页面会提示，请在确认框中对照发行版公布的 SHA256。仅含工具条目的清单不验证固件。

## 从源码编译

### Windows PowerShell

```powershell
# 编译光猫端静态安全写工具 (linux/arm64)
$env:GOOS="linux"; $env:GOARCH="arm64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags="-s -w" -o dist/mtd-env-tool-linux-arm64 ./tools/flasher/cmd/mtd-env-tool

# 编译本地控制台 (windows/amd64)
$env:GOOS="windows"; $env:GOARCH="amd64"; $env:CGO_ENABLED="0"
go build -trimpath -ldflags="-s -w" -o dist/flash-console-windows-amd64.exe ./tools/flasher/cmd/flash-console

# 可选：编译离线 env 生成器
Remove-Item Env:GOOS,Env:GOARCH,Env:CGO_ENABLED -ErrorAction SilentlyContinue
go build -trimpath -o dist/gen-env.exe ./tools/flasher/cmd/gen-env
```

### Linux / macOS

```bash
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 \
  go build -trimpath -ldflags="-s -w" -o dist/mtd-env-tool-linux-arm64 ./tools/flasher/cmd/mtd-env-tool
go build -trimpath -ldflags="-s -w" -o dist/flash-console ./tools/flasher/cmd/flash-console
go build -trimpath -o dist/gen-env ./tools/flasher/cmd/gen-env
```

### 离线生成 env（可选）

```bash
./dist/gen-env -in /path/to/mtd1_u-boot.bin -out-dir ./work -server-ip 192.168.1.100
```

## 分步刷机流程

启动 `flash-console`（监听 UDP 69 可能需要管理员 / root 权限），在浏览器填入原厂 Telnet 账号密码后依次执行：

1. **步骤 0：备份原厂 env 并合成 `env_final.bin`**
   - 自动校验原厂 `/proc/mtd`（`mtd1=3M u-boot`、`mtd3=4M parameter tags`）。
   - 环境变量由工具自动备份和合成，无需手填。步骤 0 不写闪存。若本次备份失败，请查看日志并重试，勿把目录中的旧文件当成本次备份。
   - 执行 `mtd_debug read /dev/mtd1 0x280000 0x20000 /tmp/env_stock.bin`，仅在回传期间接受指定光猫上传的 `env_stock.bin`，上限 128 KiB。若光猫命令已结束但上传失败或未收到完整文件，工具会尝试通过当前 Telnet 会话只读取回该文件，要求原厂系统提供 `base64` 或 `busybox base64`。
   - 两种方式都须通过 128 KiB 长度、CRC32 和光猫端 MD5 校验，之后才保存到 `backup/env_stock.bin`。已有合法原厂备份不会被覆盖。
   - 保留原厂全部其他变量顺序，仅更新 `serverip`、`mtdparts`、`bootcmd` 生成 `env_final.bin`。
2. **步骤 1：写入并双重校验 `env_final.bin`**
   - 校验本地 `env_final.bin`（CRC32、`mtdparts`、`bootcmd`）及 `mtd_env_tool` 后精准擦写 `/dev/mtd1 @ 0x280000`（128 KiB）。
   - `mtd_env_tool` 内部逐字节回读后，再由原厂 `mtd_debug read` + `md5sum` 二次独立复核。
   - 普通写入前校验当前环境与备份/生成文件的关系，并读取 boot_id；这些检查不是硬件身份认证。恢复路径尚未绑定可靠设备身份，不能混用不同设备的备份。
   - 恢复支持两种安全校验路径：① 同进程刚通过普通写入前检且光猫未重启（`boot_id` 与备份哈希一致，用于写入异常时原地救砖）；② 控制台重启后，若读取光猫当前闪存能核对出与该原厂备份（或其派生出的 ZWRT env）一致，也允许回退。若均不匹配则拒绝，防止不同设备混用备份。
   - 更换电脑 IP 后，请使用新 `-pc-ip` 重跑步骤 0 生成新目标。若当前闪存是旧 IP 派生的环境，步骤 1 和未绑定恢复会经 Telnet 读取完整快照，用快照中的旧 IP 从原始备份重新生成并逐字节核对。缺少可用的 `base64` 命令时无法完成这项核对。
   - **写入超时、断联或回读异常时请保持通电，勿重启、重复写入或关闭控制台。** 进入待核查状态后仅允许紧急回退。回退先核对启动实例、备份、写入工具空闲状态和当前闪存。设备仍忙或无法核实时请停止操作。若闪存已经等于目标则跳过擦写。写入工具持有排他锁，独立回读通过后还须在锁内复读一致才清除待核查标记。不要手工删除标记。
3. **步骤 2：重启并通过 TFTP 引导 `test.itb`**
   - 核对确认框中的镜像文件名、大小和 SHA256。步骤 2 和步骤 3 都会在执行前重新选取镜像并核对页面确认的摘要，随后使用该次读取的数据。直接调用这两个 POST 接口时须在查询参数 `sha256` 中提供相应镜像的完整小写摘要。
   - 仅在本进程步骤 1 写入并回读成功后允许重启。重连后复查 boot_id、写入工具空闲状态、当前环境摘要及待核查标记。发送 `reboot` 前固定引导镜像，直到停止 TFTP。请保持 TFTP 运行至引导完成。重启命令尝试后（包括短写或错误）需重新完成步骤 1。
   - 约 30–60 秒后状态栏出现 **ZWRT SSH 在线** 即可继续下一步。
4. **步骤 3：格式化 `mtd7` 并刷入正式固件**
   - 先检查机型、内存根、分区表及 `mtd7` 使用状态并记录 boot ID；上传 `sysupgrade.bin`，校验 SHA256 并执行 `sysupgrade -T`。再次核对 boot ID、镜像和分区表并复查 `mtd7`；若 UBI 已附着则执行 `ubidetach -m 7` 并确认分离，随后执行 `ubiformat /dev/mtd7 -y` 和 `sysupgrade -n`。
   - 初次探测只读。若目标 UBI 仅被系统默认的 `/usr/sbin/ubihealthd -f -d /dev/ubiN` 占用，工具会核对设备映射、进程可执行文件和完整参数，待镜像预检通过后临时停止该服务。工具不会禁用开机启动或强杀进程。仍有占用、身份不明或映射不一致时中止，请保留日志。
   - 停止服务后会再次检查镜像、分区、挂载和占用情况。格式化前异常退出时，若仍为原启动实例且目标 UBI 仍附着于 `mtd7`，工具会尽力恢复本次暂停的服务。若设备已分离，不会为恢复服务而强行重新附着。断联时无法保证恢复成功。
   - 上传前在设备上按 boot ID 取得独占权限。明确在格式化前被拒绝并释放权限时可排查后重试。进入格式化、升级已启动或执行结果不明时，控制台会锁定刷写。同次启动的设备标记可阻止另一个控制台重复上传和格式化。
   - 观察到升级启动后等待设备自动重启并实际核实。**切勿断电、手动重启或重复刷写**。若结果未知，请保持连接并检查设备状态。SSH 断开不能证明刷写已完成。
5. **步骤 4：进入 Modemlab 配置业务**
   - 纯桥接固件已禁用 DHCP，请保持电脑静态 IP（如 `192.168.1.100/24`）访问 `http://192.168.1.1`（默认 `root` 空密码直接登录）。
   - 在「光口认证」填写宽带 LOID/SN 与制式，在「通道转发」配置宽带与 IPTV 二层桥接通道；插回光纤，并将主路由 WAN 口接至光猫 **2.5G 口（`lan1`）**。后续控制台升级可直接在网页「系统维护 → 固件与热更新」完成。

## 步骤 0、1 的传输提示

- 传输中可查看百分比、平均速度和块号。每个文件的 Telnet 命令最长等待 5 分钟，有效数据或确认推进后重新计时，连续 30 秒无进展即停止等待。单块重试耗尽可能更早终止传输。
- TFTP 下载协商连续 5 次未收到 ACK 0 时，本次传输终止，等待客户端重新请求。不会在同一会话中途改用 512 字节块。
- 提示“未收到光猫的 TFTP 请求”时，检查直连网卡的静态地址、UDP 69 入站权限及是否有其他 TFTP 服务占用端口。已收到请求却停在首块或中途时，检查网线和防火墙是否允许本程序在直连网络上的 UDP 传输。无需关闭整个防火墙。
- 步骤 1 若明确提示“未动闪存”，可排查传输后重试。如已进入擦写或回读阶段，切勿断电或重启。

## 安全与隐私说明

- `backup/env_stock.bin`、`env_final.bin` 及各 MTD 分区完整备份均可能包含设备 MAC、SN 或运营商参数，**请仅在本地离线保存，严禁上传或提交至任何公开仓库**。
