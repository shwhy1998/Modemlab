"""Prepare a disposable ZWRT master checkout for the F7005TV3 bridge image."""

import argparse
import re
import sys
from pathlib import Path


REQUIRED_PACKAGES = set("""
    dropbear nftables-json kmod-nft-core kmod-nft-bridge ip-full ip-bridge
    zte-pon-tools zte-core zte-client-limits zte-wan-ports npu-qos sqm-npu-policy
    kmod-nnp nnp-firmware mtd ubi-utils nand-utils ethtool-full cpufreq
""".split())
REQUIRED_CONFIG = set("""
    CONFIG_TARGET_zte CONFIG_TARGET_zte_zx279133
    CONFIG_TARGET_zte_zx279133_DEVICE_zte_f7005tv3
    CONFIG_TARGET_ROOTFS_INITRAMFS CONFIG_TARGET_ROOTFS_SQUASHFS CONFIG_DEVEL CONFIG_CCACHE
""".split())
DISABLED = set("""
    luci luci-base luci-light luci-app-firewall luci-app-zte-pon luci-app-zte-sqm
    luci-app-cpufreq luci-i18n-cpufreq-zh-cn luci-i18n-zte-pon-zh-cn
    luci-i18n-zte-sqm-zh-cn luci-theme-design luci-proto-gre luci-proto-xfrm
    uhttpd rpcd firewall4 dnsmasq dnsmasq-full odhcp6c nftables-nojson
    odhcpd-ipv6only ppp ppp-mod-pppoe default-settings default-settings-chn
    ethtool kmod-zte-npu-pon kmod-zte-direct-ge
""".split())
FORBIDDEN_FAMILIES = ("luci", "uhttpd", "rpcd", "dnsmasq", "odhcpd", "ppp-", "default-settings")
ZTE = Path("target/linux/zte")
PACKAGE_LISTS = {
    Path("include/target.mk"): {"DEFAULT_PACKAGES", "DEFAULT_PACKAGES.router", "DEFAULT_PACKAGES.tweak"},
    ZTE / "Makefile": {"DEFAULT_PACKAGES"},
    ZTE / "zx279133/target.mk": set(),
    ZTE / "image/pon-onus.mk": {"ZTE_ONU_COMMON_PACKAGES"},
}
ASSIGNMENT = re.compile(
    r"^( *)(DEFAULT_PACKAGES(?:\.[\w-]+)?|ZTE_ONU_COMMON_PACKAGES)(\s*[:+?]?=)(.*)$"
)


def forbidden(name):
    return name in DISABLED or name.startswith(FORBIDDEN_FAMILIES)


def trim_lists(path, required_lists):
    """Rewrite only literal package lists, preserving every unrelated make line."""
    original = path.read_text(encoding="utf-8")
    lines = iter(original.splitlines(keepends=True))
    output = []
    seen = set()
    removed = set()
    for line in lines:
        match = ASSIGNMENT.fullmatch(line.rstrip("\r\n"))
        if not match:
            output.append(line)
            continue
        indent, name, operator, body = match.groups()
        seen.add(name)
        group = [line]
        while body.rstrip(" \t").endswith("\\"):
            if "#" in body:
                raise ValueError(f"{path}: unsupported comment in continuation of {name}")
            continuation = next(lines, "")
            if not continuation.strip() or not continuation.startswith((" ", "\t")):
                raise ValueError(f"{path}: invalid continuation in {name}")
            group.append(continuation)
            body = body.rstrip(" \t")[:-1] + " " + continuation.rstrip("\r\n").strip()
        value, comment_mark, comment = body.partition("#")
        tokens = value.split()
        discard = {token for token in tokens if forbidden(token)}
        if not discard:
            output.extend(group)
            continue
        # Do not alter a Make function's arguments as if they were package names.
        if any(not re.fullmatch(r"[\w.+-]+|\$\(\w+\)", token) for token in tokens):
            raise ValueError(f"{path}: unsupported expression in {name}")
        kept = [token for token in tokens if token not in discard]
        suffix = f" #{comment}" if comment_mark else ""
        output.append(f"{indent}{name}{operator} {' '.join(kept)}{suffix}".rstrip() + "\n")
        removed.update(discard)
    if missing := required_lists - seen:
        raise ValueError(f"{path}: missing package lists: {', '.join(sorted(missing))}")
    return original, "".join(output), removed


def prepare(root, apply):
    board = root / ZTE / "image/boards/community/zte_f7005tv3.mk"
    recipe = {line.strip() for line in board.read_text(encoding="utf-8").splitlines()}
    for entry in ("define Device/zte_f7005tv3", "$(Device/zte-xgpon-onu-nand-ubi)",
                  "DEVICE_DTS := zx279133-zte-f7005tv3", "TARGET_DEVICES += zte_f7005tv3"):
        if entry not in recipe:
            raise ValueError(f"{board}: missing {entry}")
    edits = {}
    for relative, required_lists in PACKAGE_LISTS.items():
        path = root / relative
        original, updated, removed = trim_lists(path, required_lists)
        if updated != original:
            edits[path] = updated
            print(f"{relative}: strip {', '.join(sorted(removed))}")
    if apply:
        enabled = REQUIRED_CONFIG | {"CONFIG_PACKAGE_" + package for package in REQUIRED_PACKAGES}
        lines = [f"{symbol}=y" for symbol in sorted(enabled)]
        lines.extend(f"# CONFIG_PACKAGE_{package} is not set" for package in sorted(DISABLED))
        edits[root / ".config"] = "\n".join(lines) + "\n"
        for path, content in edits.items():
            path.write_text(content, encoding="utf-8", newline="\n")


def check_packages(installed, selected):
    missing = REQUIRED_PACKAGES - installed
    disallowed = {name for name in selected if forbidden(name)}
    if missing or disallowed:
        raise ValueError(f"missing required packages {sorted(missing)}, forbidden packages {sorted(disallowed)}")


def check_config(path):
    lines = path.read_text(encoding="utf-8").splitlines()
    enabled = {line[:-2] for line in lines if line.endswith("=y")}
    if missing := REQUIRED_CONFIG - enabled:
        raise ValueError(f"{path}: missing required config: {', '.join(sorted(missing))}")
    other_profiles = {
        symbol for symbol in enabled if symbol.startswith("CONFIG_TARGET_zte_") and "_DEVICE_" in symbol
    } - REQUIRED_CONFIG
    if other_profiles:
        raise ValueError(f"{path}: unexpected device profiles: {', '.join(sorted(other_profiles))}")
    forbidden_build_modes = {"CONFIG_TARGET_PER_DEVICE_ROOTFS", "CONFIG_TARGET_MULTI_PROFILE"} & enabled
    if forbidden_build_modes:
        raise ValueError(f"{path}: forbidden target modes enabled: {', '.join(sorted(forbidden_build_modes))}")
    for line in lines:
        if line.startswith("CONFIG_TARGET_PROFILE=") and line != 'CONFIG_TARGET_PROFILE="DEVICE_zte_f7005tv3"':
            raise ValueError(f"{path}: unexpected target profile: {line}")
    packages = {"y": set(), "m": set()}
    for line in lines:
        # Kconfig sub-options under uninstalled packages use underscores
        # (e.g. CONFIG_PACKAGE_luci-app-passwall_INCLUDE_Xray, CONFIG_PACKAGE_luci-lib-nixio_openssl).
        if match := re.fullmatch(r"CONFIG_PACKAGE_([A-Za-z0-9.+-]+)=([ym])", line):
            packages[match[2]].add(match[1])
    check_packages(packages["y"], packages["y"] | packages["m"])


def check_manifest(path):
    installed = set()
    for number, line in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        match = re.fullmatch(r"([\w.+-]+)\s+-\s+(\S+)", line)
        if not match:
            raise ValueError(f"{path}:{number}: expected 'package - version'")
        installed.add(match[1])
    check_packages(installed, installed)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path, help="ZWRT source directory")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--apply", action="store_true", help="edit package defaults and seed .config")
    mode.add_argument("--check-config", action="store_true", help="check expanded .config after defconfig")
    mode.add_argument("--check-manifest", type=Path, metavar="PATH", help="check installed packages")
    args = parser.parse_args()
    if not args.root.is_dir():
        parser.error(f"missing ZWRT source directory: {args.root}")
    try:
        if args.check_config:
            check_config(args.root / ".config")
        elif args.check_manifest:
            check_manifest(args.check_manifest)
        else:
            prepare(args.root, args.apply)
    except (OSError, ValueError) as error:
        sys.exit(f"ERROR: {error}")
    print("F7005TV3 firmware preparation checks passed.")


if __name__ == "__main__":
    main()
