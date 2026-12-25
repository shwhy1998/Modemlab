# Changelog

## Unreleased

### 新增

- 面向 ZTE ZXHN F7005TV3 的单二进制 Go Web 控制台（内嵌原生前端，6 页签与桌面端 `64px` 可收起图标侧边栏）。
- 总览页提供实时光衰与 BOSA 指标、PPU 硬件卸载槽位、`lan1` 2.5G 硬件吞吐曲线及设备时间/时区显示。
- 光口认证（4 制式切换、空字段防覆盖）与通用二层通道转发（`proto='none'` `interface` 同步、组播防回流、`iptv-mcast-iso` 自启与 `/etc/sysupgrade.conf` 登记）。
- 60 秒防断联自动回滚状态机，覆盖 `network`、`pon`、`system`、`dropbear`、`authorized_keys`、`iptv-mcast-iso` 与 `npu_pon` sysfs；变更管理 IP 时异步延迟重载并引导跳转新地址。
- 轻量会话鉴权（兼容 `/etc/shadow` `$1$`/`$5$`/`$6$`、登录防爆破限流、主动登出）、管理员改密与空密码引导、Dropbear SSH 访问策略与公钥管理（无公钥禁止关闭密码登录）。
- 固件流式上传与 `sysupgrade -T` 校验（并发互斥、64 MB 上限）、JSON 配置导出与一键事务恢复（含 SSH 配置）、恢复出厂设置（`RESET` 二次确认）及 1 MB JSON 请求体上限保护。
- 诊断与日志 4 标签结构化可读视图（光口驱动、PPU 卸载表、网口链路去噪排序、分级 `logread` 筛选）、缩进原始输出切换与一键脱敏复制。
- GitHub Actions `dev`/PR 自动校验流水线（`node --check`、`go vet`、`go test -race`、`linux/arm64` 静态构建）。
