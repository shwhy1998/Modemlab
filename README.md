# ZWRT Cloud Build for ZTE ZXHN F7005TV3

基于 [`fxfall/ZWRT`](https://github.com/fxfall/ZWRT)（`next` 分支，ImmortalWrt 25.12）的 **ZTE ZXHN F7005TV3**（`zte_f7005tv3`，电信版 `HW V3.1` / `vid=4`）原生精简固件云编译仓库。

## 编译配置

仅启用官方最小板型配置与中文界面，保持纯净开源光猫定位（全套 NPU 硬件转发与 PON 管理组件由 `zte_f7005tv3` 板级配置自动装配）：

```ini
CONFIG_TARGET_zte=y
CONFIG_TARGET_zte_zx279133=y
CONFIG_TARGET_zte_zx279133_DEVICE_zte_f7005tv3=y
CONFIG_PACKAGE_luci-i18n-base-zh-cn=y
```

## 产出文件（Releases）

每次构建完成后自动发布到 GitHub Releases，包含：

- `immortalwrt-zte-zx279133-zte_f7005tv3-initramfs.itb`（内存试跑/首刷版）
- `test.itb`（与上述 `initramfs.itb` 完全一致，方便直接用于免拆机 TFTP 引导）
- `immortalwrt-zte-zx279133-zte_f7005tv3-squashfs-sysupgrade.bin`（正式刷入闪存版）
- `sha256sums.txt`（全部产物的 SHA256 校验表）
