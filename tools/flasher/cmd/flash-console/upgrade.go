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
stop() {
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
	attached=no
	for node in /sys/class/ubi/ubi[0-9]*; do
		case "$node" in *_*) continue ;; esac
		[ -d "$node" ] || continue
		num=$(cat "$node/mtd_num") || stop "missing mtd_num"
		case "$num" in
			7) attached=yes ;;
			0|[1-9]|[1-9][0-9]*) ;;
			*) stop "invalid mtd_num" ;;
		esac
	done
	for fd in /proc/[0-9]*/fd/*; do
		[ -c "$fd" ] || [ -b "$fd" ] || continue
		target=$(readlink "$fd") || { [ -L "$fd" ] && stop "cannot check open devices"; continue; }
		case "$target" in /dev/mtd7|/dev/mtd7ro|/dev/mtdblock7|/dev/ubi*) stop "$target busy" ;; esac
	done
}
`

const upgradeProbe = upgradeGuard + `
boot=$(cat /proc/sys/kernel/random/boot_id) || stop boot_id
echo "MODEMLAB_BOOT $boot"
[ ! -d "/tmp/.modemlab-upgrade-$boot" ] || { echo MODEMLAB_BLOCKED; exit 1; }
check_idle
cat /proc/mtd
`

// Only locally calculated digests and a validated UUID enter shell code.
// One SSH session owns the upload, checks and flash. The probe is advisory:
// mkdir must win before touching the shared image. Only an explicit preflight
// rejection releases the directory. Never clean it up on signals or EXIT.
const upgradeApply = `
check_hash() {
	sum=$(sha256sum "$1") || stop "sha256sum $1"
	[ "${sum%% *}" = "$2" ] || stop "SHA256 mismatch: $1"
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
check_boot "$expected_boot"
check_hash /tmp/sysupgrade.bin "$image_sha"
check_hash /proc/mtd "$mtd_sha"
check_idle
if [ "$attached" = yes ]; then
	ubidetach -m 7 || stop "ubidetach -m 7"
	check_idle
	[ "$attached" = no ] || stop "mtd7 still attached"
fi
check_boot "$expected_boot"
mkdir "$owned_guard/formatting" || stop "cannot mark formatting"
owned_guard=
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
	if strings.Contains(out, "MODEMLAB_STOP ") && !strings.Contains(out, "MODEMLAB_FORMAT") && !strings.Contains(out, "MODEMLAB_BLOCKED") {
		return fmt.Errorf("升级前检查失败（未格式化）：%s", strings.TrimSpace(out))
	}
	a.markUpgradePending(boot)
	_, result, formatted := strings.Cut(out, "MODEMLAB_FORMATTED\n")
	switch {
	case formatted:
		if checkErr := isExpectedSysupgradeResult(result, err); checkErr != nil {
			return fmt.Errorf("mtd7 已格式化，%w。%s", checkErr, warning)
		}
		a.logf("OK", "已观察到 sysupgrade 启动，尚未确认完成。切勿断电或重复刷写，等待设备自动重启后访问 http://%s 核实。", a.modemIP)
		return nil
	case strings.Contains(out, "MODEMLAB_FORMAT_FAILED"):
		return fmt.Errorf("mtd7 格式化失败，闪存可能已更改。%s（%s）", warning, strings.TrimSpace(out))
	case strings.Contains(out, "MODEMLAB_BLOCKED"):
		return fmt.Errorf("%s%s", blocked, warning)
	default:
		return fmt.Errorf("mtd7 格式化结果未知，闪存可能已更改。%s（%v，%s）", warning, err, strings.TrimSpace(out))
	}
}
