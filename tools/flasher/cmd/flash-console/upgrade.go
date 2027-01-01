package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Run under BusyBox ash. A missing or unreadable source of evidence must
// never be interpreted as an empty mount table or an unattached UBI.
const upgradeGuard = `
owned_guard=
restore_node=
stop() {
	[ -z "$restore_node" ] || restore_health
	if [ -n "$owned_guard" ]; then
		rmdir "$owned_guard" || { echo MODEMLAB_BLOCKED >&2; exit 1; }
	fi
	echo "MODEMLAB_STOP $*" >&2
	exit 1
}
check_boot() {
	boot=$(cat /proc/sys/kernel/random/boot_id) || stop boot_id
	[ "$boot" = "$1" ] || stop "boot_id changed"
}
health_absent() {
	# The init script controls all instances, including ones without an open FD.
	for exe in /proc/[0-9]*/exe; do
		[ "$exe" != "$1/exe" ] || continue
		other=$(readlink "$exe" 2>/dev/null) || { [ ! -e "$exe" ] && continue; return 2; }
		[ "$other" != /usr/sbin/ubihealthd ] || return 1
	done
	return 0
}
check_health_owner() {
	target="/dev/${ubi_node##*/}"
	[ -z "$other_ubi" ] || stop "multiple UBI devices"
	[ -x /etc/init.d/ubihealthd ] || stop "ubihealthd service unavailable"
	[ "$(readlink "$1/exe")" = /usr/sbin/ubihealthd ] || stop "$target busy"
	# Compare the full NUL-delimited argv, including the device argument.
	want=$(printf '%s\000' /usr/sbin/ubihealthd -f -d "$target" | sha256sum) || stop "ubihealthd argv"
	got=$(sha256sum < "$1/cmdline") || stop "ubihealthd cmdline"
	[ "$got" = "$want" ] || stop "$target busy: unexpected ubihealthd arguments"
	health_absent "$1" || stop "multiple ubihealthd instances or unknown process"
}
check_idle() {
	board=$(cat /tmp/sysinfo/board_name) || stop board_name
	case "$board" in zte,f7005tv3|zte,zxhn-f7005tv3) ;; *) stop "not F7005TV3" ;; esac
	[ -c /dev/mtd7 ] || stop /dev/mtd7
	mounts=$(cat /proc/mounts) || stop /proc/mounts
	printf '%s\n' "$mounts" | awk '
		NF != 6 { bad=1 }
		$2 == "/" { roots++; if ($3 !~ /^(rootfs|tmpfs|ramfs)$/ || $1 !~ /^(rootfs|tmpfs|ramfs|none)$/) bad=1 }
		$2 == "/rom" || $2 == "/overlay" || $3 ~ /^(ubifs|squashfs|overlay|overlayfs|jffs2)$/ { bad=1 }
		$1 ~ /^(\/dev\/)?(mtd|ubi)/ { bad=1 }
		END { exit (bad || roots != 1) }
	' || stop "not initramfs or flash mounted"
	if [ -e /proc/swaps ]; then
		awk 'NR > 1 { exit 1 }' /proc/swaps || stop "swap active"
	fi
	[ -r /sys/class/ubi ] && [ -x /sys/class/ubi ] || stop "UBI state unavailable"
	ubi_node=
	other_ubi=
	health_owner=
	for node in /sys/class/ubi/ubi[0-9]*; do
		case "$node" in *_*) continue ;; esac
		[ -d "$node" ] || continue
		case "${node##*/ubi}" in ''|*[!0-9]*|0?*) stop "invalid UBI device" ;; esac
		num=$(cat "$node/mtd_num") || stop "missing mtd_num"
		case "$num" in
			''|*[!0-9]*|0?*) stop "invalid mtd_num" ;;
			7) [ -z "$ubi_node" ] || stop "ambiguous mtd7"; ubi_node=$node ;;
			*) other_ubi=$node ;;
		esac
	done
	for fd in /proc/[0-9]*/fd/*; do
		[ -c "$fd" ] || [ -b "$fd" ] || continue
		target=$(readlink "$fd") || { [ -L "$fd" ] && stop "cannot check open devices"; continue; }
		case "$target" in
			/dev/mtd7|/dev/mtd7ro|/dev/mtdblock7) stop "$target busy" ;;
			/dev/ubi*)
				[ "$1" = defer ] && [ -n "$ubi_node" ] && [ "$target" = "/dev/${ubi_node##*/}" ] || stop "$target busy"
				owner=${fd%/fd/*}
				[ -z "$health_owner" ] || [ "$health_owner" = "$owner" ] || stop "$target busy"
				health_owner=$owner ;;
		esac
	done
	[ -z "$health_owner" ] || check_health_owner "$health_owner"
}
`

const upgradeProbe = upgradeGuard + `
boot=$(cat /proc/sys/kernel/random/boot_id) || stop boot_id
echo "MODEMLAB_BOOT $boot"
[ ! -d "/tmp/.modemlab-upgrade-$boot" ] || { echo MODEMLAB_BLOCKED; exit 1; }
check_idle defer
cat /proc/mtd
`

// Only locally calculated digests and a validated UUID enter shell code.
// One SSH session owns the upload, checks and flash. The probe is advisory:
// mkdir must win before touching the shared image. Only an explicit preflight
// rejection releases the directory. Never clean it up on signals or EXIT.
const upgradeApply = `
restore_health() {
	[ -n "$restore_node" ] || return 0
	# Never reattach UBI, or start a service against a different mapping.
	if ! current_boot=$(cat /proc/sys/kernel/random/boot_id) || [ "$current_boot" != "$expected_boot" ] ||
	   ! current_mtd=$(cat "$restore_node/mtd_num" 2>/dev/null) || [ "$current_mtd" != 7 ]; then
		echo "ubihealthd 未恢复：原启动或 mtd7 附着状态已改变或无法核实" >&2
	elif ! health_absent ""; then
		echo "ubihealthd 进程仍在或状态不明，未重复启动，请核实服务状态" >&2
	elif ! /etc/init.d/ubihealthd start >&2; then
		echo "ubihealthd 恢复失败，请检查服务状态" >&2
	else
		echo "已请求恢复 ubihealthd，请核实服务状态" >&2
	fi
	restore_node=
}
check_hash() {
	sum=$(sha256sum "$1") || stop "sha256sum $1"
	[ "${sum%% *}" = "$2" ] || stop "SHA256 mismatch: $1"
}
recheck() {
	check_boot "$expected_boot"
	check_hash /tmp/sysupgrade.bin "$image_sha"
	check_hash /proc/mtd "$mtd_sha"
	check_idle "$1"
}
check_boot "$expected_boot"
guard="/tmp/.modemlab-upgrade-$expected_boot"
(umask 077; mkdir "$guard") || {
	[ -d "$guard" ] || stop "cannot create upgrade guard"
	echo MODEMLAB_BLOCKED >&2
	exit 1
}
owned_guard=$guard
rm -f /tmp/sysupgrade.bin && (umask 077; set -C; cat > /tmp/sysupgrade.bin) || stop "upload"
check_hash /tmp/sysupgrade.bin "$image_sha"
sysupgrade -T /tmp/sysupgrade.bin || stop "sysupgrade -T"
recheck defer
if [ -n "$health_owner" ]; then
	# On interruption restore only the service, retaining the boot guard.
	trap 'restore_health' EXIT
	trap 'exit 1' HUP INT TERM
	restore_node=$ubi_node
	/etc/init.d/ubihealthd stop >&2 || stop "ubihealthd stop"
	for attempt in 1 2 3 4 5; do
		check_idle defer
		[ "$ubi_node" = "$restore_node" ] || stop "mtd7 mapping changed"
		[ -n "$health_owner" ] || break
		sleep 1 || stop "ubihealthd wait"
	done
	recheck strict
	[ "$ubi_node" = "$restore_node" ] || stop "mtd7 mapping changed"
	echo MODEMLAB_HEALTH_RELEASED
	sysupgrade -T /tmp/sysupgrade.bin || stop "sysupgrade -T"
	recheck strict
	[ "$ubi_node" = "$restore_node" ] || stop "mtd7 mapping changed"
fi
if [ -n "$ubi_node" ]; then
	ubidetach -m 7 || stop "ubidetach -m 7"
	recheck strict
	[ -z "$ubi_node" ] || stop "mtd7 still attached"
fi
check_boot "$expected_boot"
mkdir "$owned_guard/formatting" || stop "cannot mark formatting"
owned_guard=
restore_node=
echo MODEMLAB_FORMATTING
ubiformat /dev/mtd7 -y || { echo MODEMLAB_FORMAT_FAILED; exit 1; }
echo MODEMLAB_FORMATTED
sysupgrade -n /tmp/sysupgrade.bin
`

func (a *App) runUpgrade(run func(string, io.Reader) (string, error), image io.Reader, localSHA string) error {
	const warning = "切勿断电、重启或重复刷写，请保持连接并检查设备状态"
	const blocked = "本次启动已有升级记录或无法确认独占，已阻止重复上传和格式化。"
	a.logf("INFO", "核对 F7005TV3、内存根文件系统、分区表和 mtd7 使用状态...")
	out, err := run(upgradeProbe, nil)
	_, snapshot, _ := strings.Cut(out, "MODEMLAB_BOOT ")
	boot, mtd, ok := strings.Cut(snapshot, "\n")
	validBoot := ok && regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`).MatchString(boot) && boot != "00000000-0000-0000-0000-000000000000"
	if validBoot && strings.Contains(out, "MODEMLAB_BLOCKED") {
		a.markUpgradePending(boot)
		return fmt.Errorf("%s%s", blocked, warning)
	}
	if err != nil {
		return fmt.Errorf("设备安全检查失败（未格式化）：%w (%s)", err, strings.TrimSpace(out))
	}
	if !validBoot {
		return fmt.Errorf("无法确认本次启动标识（未格式化）")
	}
	if err := validateZWRTProcMTD(mtd); err != nil {
		return fmt.Errorf("设备安全检查失败（未格式化）：%w", err)
	}
	if !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(localSHA) {
		return fmt.Errorf("本地固件 SHA256 无效（未格式化）")
	}
	a.logf("INFO", "独占上传 /tmp/sysupgrade.bin，校验 SHA256 和 sysupgrade -T，复查安全条件后格式化 mtd7 并升级。切勿断电！")
	bind := fmt.Sprintf("expected_boot=%s\nimage_sha=%s\nmtd_sha=%x\n", boot, localSHA, sha256.Sum256([]byte(mtd)))
	out, err = run(upgradeGuard+bind+upgradeApply, image)
	if strings.Contains(out, "MODEMLAB_HEALTH_RELEASED") {
		a.logf("INFO", "已临时停止 ubihealthd 并核实 UBI 占用已释放。")
	}
	if strings.Contains(out, "MODEMLAB_STOP ") && !strings.Contains(out, "MODEMLAB_FORMAT") && !strings.Contains(out, "MODEMLAB_BLOCKED") {
		return fmt.Errorf("升级前检查失败（未格式化）：%s", strings.TrimSpace(out))
	}
	a.markUpgradePending(boot)
	_, result, formatted := strings.Cut(strings.ReplaceAll(out, "\r\n", "\n"), "MODEMLAB_FORMATTED\n")
	switch {
	case formatted:
		if checkErr := isExpectedSysupgradeResult(result, err); checkErr != nil {
			return fmt.Errorf("mtd7 已格式化，%w。%s", checkErr, warning)
		}
		a.logf("WARN", "已收到 sysupgrade 启动提示，升级可能已交接，刷写结果待核实。切勿断电、手动重启或重复刷写。等待设备自动重启后访问 http://%s，核对运行时间和正式固件挂载状态。", a.modemIP)
		return nil
	case strings.Contains(out, "MODEMLAB_FORMAT_FAILED"):
		return fmt.Errorf("mtd7 格式化失败，闪存可能已更改。%s（%s）", warning, strings.TrimSpace(out))
	case strings.Contains(out, "MODEMLAB_BLOCKED"):
		return fmt.Errorf("%s%s", blocked, warning)
	default:
		return fmt.Errorf("mtd7 格式化结果未知，闪存可能已更改。%s（%v，%s）", warning, err, strings.TrimSpace(out))
	}
}
