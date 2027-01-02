"""Offline checks against a local ZWRT checkout. Never run make or edit the checkout."""

import argparse
import hashlib
import re
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path


HERE = Path(__file__).resolve().parent
ZTE = Path("target/linux/zte")
BOARD = ZTE / "image/boards/community/zte_f7005tv3.mk"
SUBTARGET = ZTE / "zx279133/target.mk"
INPUTS = (Path("include/target.mk"), ZTE / "Makefile", SUBTARGET, ZTE / "image/pon-onus.mk", BOARD)


class PrepareTests(unittest.TestCase):
    source: Path

    def test_board(self):
        profile = (self.source / BOARD).read_text(encoding="utf-8")
        lines = {" ".join(line.split()) for line in profile.splitlines()}
        for expected in (
            "define Device/zte_f7005tv3",
            "$(Device/zte-xgpon-onu-nand-ubi)",
            "DEVICE_DTS := zx279133-zte-f7005tv3",
            "KERNEL_SIZE := 16384k",
            "SUPPORTED_DEVICES := zte,f7005tv3 zte,zxhn-f7005tv3",
            "TARGET_DEVICES += zte_f7005tv3",
        ):
            self.assertIn(expected, lines)
        dts = self.source / ZTE / "files/arch/arm64/boot/dts/zte/zx279133-zte-f7005tv3.dts"
        tree = re.sub(r"/\*.*?\*/|//[^\n]*", "", dts.read_text(encoding="utf-8"), flags=re.S)
        tree = " ".join(tree.split())
        self.assertIn('compatible = "zte,f7005tv3", "zte,zxhn-f7005tv3", "zte,zx279133";', tree)
        self.assertIn('partition@1700000 { label = "kernel"; reg = <0x01700000 0x01000000>;', tree)

    def test_nnp_checksums(self):
        nnp = self.source / "package/firmware/zte/files/nnp"
        chip = nnp / "zx279133"
        for name in ("nnp.bin", "nnp-eth.bin"):
            digest = hashlib.sha256((chip / name).read_bytes()).hexdigest()
            for directory in (chip, nnp):
                rel = (chip / name).relative_to(directory).as_posix()
                sums = (directory / "SHA256SUMS").read_text(encoding="utf-8").splitlines()
                self.assertEqual([s.split() for s in sums if s.endswith(" " + rel)],
                                 [[digest, rel]], str(directory / "SHA256SUMS"))

    def test_upgrade_keep(self):
        keep = HERE / "files/lib/upgrade/keep.d/modemlab"
        required = {
            "/etc/config/modemlab", "/etc/config/cpufreq", "/etc/init.d/iptv-mcast-iso",
            "/etc/rc.d/S95iptv-mcast-iso", "/etc/rc.d/S99iptv-mcast-iso",
        }
        self.assertFalse(required - set(keep.read_text(encoding="utf-8").splitlines()))

    def prepare(self, root, *args, error=None):
        result = subprocess.run(
            [sys.executable, "-B", HERE / "prepare.py", root, *args],
            cwd=root, capture_output=True, text=True, encoding="utf-8", errors="replace",
        )
        self.assertEqual(result.returncode, 1 if error else 0, f"{args}: {result.stdout}{result.stderr}")
        if error:
            self.assertIn(error, result.stderr)
            self.assertNotIn("Traceback", result.stderr)

    def test_prepare_in_scratch_tree(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp).resolve()
            for path in INPUTS:
                (root / path).parent.mkdir(parents=True, exist_ok=True)
                shutil.copyfile(self.source / path, root / path)

            def snapshot():
                return {p.relative_to(root): p.read_bytes() for p in root.rglob("*") if p.is_file()}

            before = snapshot()
            self.prepare(root)
            self.assertEqual(snapshot(), before)
            self.prepare(root, "--apply")
            self.assertEqual((root / BOARD).read_bytes(), before[BOARD])
            applied = snapshot()
            self.prepare(root, "--apply")
            self.assertEqual(snapshot(), applied)
            for path, keep, drop in (
                ("include/target.mk", "dropbear", "default-settings-chn"),
                (ZTE / "Makefile", "kmod-nnp", "luci-app-cpufreq"),
                (ZTE / "image/pon-onus.mk", "zte-pon-tools", "luci-app-zte-pon"),
            ):
                tokens = (root / path).read_text(encoding="utf-8").split()
                self.assertIn(keep, tokens)
                self.assertNotIn(drop, tokens)
            self.check_samples(root)

            # A removed middle or final item must not break or extend the assignment.
            mk = root / SUBTARGET
            with mk.open("a", encoding="utf-8", newline="\n") as out:
                out.write("\nDEFAULT_PACKAGES += first \\\n\tluci \\\n\tlast \\\n\tfirewall4\n"
                          "OTHER_PACKAGES := luci firewall4\n# luci firewall4\n")
            self.prepare(root, "--apply")
            logical = mk.read_text(encoding="utf-8").replace("\\\n", " ")
            lines = [" ".join(s.split()) for s in logical.splitlines() if s.strip()]
            self.assertEqual(lines[-3:], ["DEFAULT_PACKAGES += first last",
                                          "OTHER_PACKAGES := luci firewall4", "# luci firewall4"])
            with mk.open("a", encoding="utf-8", newline="\n") as out:
                out.write("DEFAULT_PACKAGES += luci \\\nOTHER_PACKAGES := keep\n")
            before = snapshot()
            self.prepare(root, "--apply", error="continuation")
            self.assertEqual(snapshot(), before)

            # CRLF continuations trim cleanly; inline comments before continuation are refused.
            crlf_mk = root / SUBTARGET
            crlf_mk.write_bytes(b"DEFAULT_PACKAGES += alpha \\\r\n\tluci \\\r\n\tomega\r\n")
            self.prepare(root, "--apply")
            self.assertEqual(crlf_mk.read_text(encoding="utf-8").split(),
                             ["DEFAULT_PACKAGES", "+=", "alpha", "omega"])
            crlf_mk.write_text("DEFAULT_PACKAGES += luci # comment \\\n\tkeep\n",
                               encoding="utf-8", newline="\n")
            before = snapshot()
            self.prepare(root, "--apply", error="comment in continuation")
            self.assertEqual(snapshot(), before)

    def test_boot_and_nnp_compat(self):
        onu_net = (self.source / "package/zte/zte-pon-tools/files/99-zte-onu-network").read_text(encoding="utf-8")
        self.assertIn("system.@system[0].zte_onu_net_init", onu_net)
        boot_script = (HERE / "files/etc/uci-defaults/99-modemlab-pure-bridge").read_text(encoding="utf-8")
        self.assertIn("zte_onu_net_init", boot_script)
        self.assertIn("iptv-mcast-iso", boot_script)

        selftest = (self.source / "package/zte/zte-core/files/usr/sbin/zwrt-ppu-selftest").read_text(encoding="utf-8")
        for binary in ("sqm-npu-ctl", "sqm-npu-autorate", "npu-qos",
                       "zte-client-limits", "zte-wan-ports", "zte-core"):
            self.assertIn(f"/usr/sbin/{binary}", selftest)
        prepare_src = (HERE / "prepare.py").read_text(encoding="utf-8")
        for pkg in ("sqm-npu-policy", "npu-qos", "zte-client-limits", "zte-wan-ports", "zte-core"):
            self.assertIn(pkg, prepare_src)

        for rel in (
            "files/etc/init.d/modemlab",
            "files/etc/uci-defaults/99-modemlab-pure-bridge",
            "files/lib/upgrade/keep.d/modemlab",
            "prepare.py",
            "test_prepare.py",
        ):
            self.assertNotIn(b"\r\n", (HERE / rel).read_bytes(), f"CRLF found in {rel}")

    def check_samples(self, root):
        # Fixtures exercise the validators only. Real defconfig and image checks run in the build.
        config = root / ".config"
        seed = config.read_text(encoding="utf-8")
        self.prepare(root, "--check-config")
        target = "CONFIG_TARGET_zte_zx279133_DEVICE_zte_f7005tv3"
        other = "CONFIG_TARGET_zte_zx279133_DEVICE_zte_f7005mv3"
        for sample, error in (
            (seed.replace(f"{target}=y", ""), target),
            (seed + f"\n{other}=y\n", other),
            (seed.replace("kmod-nnp=y", "kmod-nnp=m"), "kmod-nnp"),
            (seed + "\nCONFIG_PACKAGE_luci-app-zte-pon=y\n", "luci-app-zte-pon"),
            (seed + "\nCONFIG_PACKAGE_luci-lib-nixio=y\n", "luci-lib-nixio"),
            (seed + "\nCONFIG_PACKAGE_rpcd=m\n", "rpcd"),
            (seed + "\nCONFIG_PACKAGE_nftables-nojson=y\n", "nftables-nojson"),
            (seed + "\nCONFIG_TARGET_PER_DEVICE_ROOTFS=y\n", "CONFIG_TARGET_PER_DEVICE_ROOTFS"),
            (seed + "\nCONFIG_TARGET_MULTI_PROFILE=y\n", "CONFIG_TARGET_MULTI_PROFILE"),
            (seed + '\nCONFIG_TARGET_PROFILE="DEVICE_zte_f7005mv3"\n', "DEVICE_zte_f7005mv3"),
        ):
            config.write_text(sample, encoding="utf-8")
            self.prepare(root, "--check-config", error=error)
        config.write_text(
            seed
            + '\nCONFIG_TARGET_PROFILE="DEVICE_zte_f7005tv3"\n'
            + "CONFIG_PACKAGE_luci-app-passwall_INCLUDE_Xray=y\n"
            + "CONFIG_PACKAGE_luci-lib-nixio_openssl=y\n",
            encoding="utf-8",
        )
        self.prepare(root, "--check-config")
        config.write_text(seed, encoding="utf-8")

        packages = set(re.findall(r"^CONFIG_PACKAGE_(.+)=y$", seed, re.M))
        manifest = root / "sample.manifest"
        sample = "".join(f"{pkg} - 1.0-r1\n" for pkg in sorted(packages))
        manifest.write_text(sample, encoding="utf-8")
        self.prepare(root, "--check-manifest", manifest)
        for missing in (
            "kmod-nnp", "nnp-firmware", "kmod-nft-bridge", "ip-bridge",
            "sqm-npu-policy", "npu-qos", "zte-client-limits",
        ):
            self.assertIn(missing, packages)
            manifest.write_text(sample.replace(f"{missing} - 1.0-r1\n", ""), encoding="utf-8")
            self.prepare(root, "--check-manifest", manifest, error=missing)
        for extra, error in (
            ("luci - 1.0-r1", "luci"),
            ("nftables-nojson - 1.1.6-r2", "nftables-nojson"),
            ("bad-row", "package - version"),
        ):
            manifest.write_text(sample + extra + "\n", encoding="utf-8")
            self.prepare(root, "--check-manifest", manifest, error=error)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("zwrt", type=Path)
    PrepareTests.source = parser.parse_args().zwrt.resolve()
    print("Offline: real ZWRT sources, simulated config and manifest. No make defconfig or build.", flush=True)
    unittest.main(argv=[sys.argv[0]], verbosity=2)
