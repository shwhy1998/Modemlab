package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"modemlab/internal/model"
)

func TestPlanAndApplyHardwareCPUFreqKey(t *testing.T) {
	st := NewStore(false)
	tmp := t.TempDir()
	st.configPath = filepath.Join(tmp, "modemlab")
	st.cpufreqDir = filepath.Join(tmp, "cpufreq")
	if err := os.MkdirAll(st.cpufreqDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(st.cpufreqDir, "scaling_available_governors"), []byte("schedutil ondemand performance powersave\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var cmds []string
	st.SetRunner(func(name string, args ...string) (string, error) {
		cmds = append(cmds, name+" "+strings.Join(args, " "))
		return "", nil
	})

	cfg := model.HardwareConfig{
		Governor:     "performance",
		LEDNightMode: false,
	}
	steps, err := st.PlanHardware(cfg)
	if err != nil {
		t.Fatalf("PlanHardware failed: %v", err)
	}
	planText := strings.Join(steps, "\n")
	if !strings.Contains(planText, "cpufreq.cpufreq.governor0='performance'") {
		t.Fatalf("PlanHardware should target cpufreq.cpufreq.governor0, got:\n%s", planText)
	}
	if strings.Contains(planText, "cpufreq.global") {
		t.Fatalf("PlanHardware must not reference legacy cpufreq.global:\n%s", planText)
	}

	if err := st.ApplyHardware(cfg); err != nil {
		t.Fatalf("ApplyHardware failed: %v", err)
	}
	if got, err := os.ReadFile(filepath.Join(st.cpufreqDir, "scaling_governor")); err != nil || strings.TrimSpace(string(got)) != "performance" {
		t.Fatalf("scaling_governor = %q (err=%v), want performance", got, err)
	}
	joined := strings.Join(cmds, "\n")
	for _, want := range []string{
		"uci set cpufreq.cpufreq=settings",
		"uci set cpufreq.cpufreq.governor0=performance",
		"uci commit cpufreq",
		"uci set modemlab.hardware=hardware",
		"uci set modemlab.hardware.led_night_mode=0",
		"uci commit modemlab",
		"/etc/init.d/led restart",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing expected cmd %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "cpufreq.global") {
		t.Fatalf("ApplyHardware must not write cpufreq.global:\n%s", joined)
	}
}

func TestRestoreUnmanagedLEDs(t *testing.T) {
	dir := t.TempDir()
	mkLED := func(name, trig, bright string) {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "trigger"), []byte(trig), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(p, "brightness"), []byte(bright), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// Use hyphenated LED names so the test runs on Windows NTFS (which forbids ':') as well as Linux sysfs.
	mkLED("blue-power", "[none] default-on netdev", "0")
	mkLED("blue-pon", "[none] default-on netdev", "0")
	mkLED("blue-lan1", "none [netdev]", "0")
	mkLED("red-los", "[none] default-on", "0")

	restoreUnmanagedLEDs(dir)

	readBright := func(name string) string {
		b, err := os.ReadFile(filepath.Join(dir, name, "brightness"))
		if err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(string(b))
	}

	if got := readBright("blue-power"); got != "1" {
		t.Fatalf("blue-power brightness = %q, want 1", got)
	}
	if got := readBright("blue-pon"); got != "1" {
		t.Fatalf("blue-pon brightness = %q, want 1", got)
	}
	if got := readBright("blue-lan1"); got != "0" {
		t.Fatalf("managed blue-lan1 brightness = %q, want 0 (unchanged)", got)
	}
	if got := readBright("red-los"); got != "0" {
		t.Fatalf("red-los brightness = %q, want 0 (skipped)", got)
	}
}

func TestApplyHardwareCPUFreqValidationAndWriteError(t *testing.T) {
	t.Run("unsupported_by_kernel", func(t *testing.T) {
		st := NewStore(false)
		tmp := t.TempDir()
		st.configPath = filepath.Join(tmp, "modemlab")
		st.cpufreqDir = filepath.Join(tmp, "cpufreq")
		if err := os.MkdirAll(st.cpufreqDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(st.cpufreqDir, "scaling_available_governors"), []byte("schedutil performance\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		var cmds []string
		st.SetRunner(func(name string, args ...string) (string, error) {
			cmds = append(cmds, name+" "+strings.Join(args, " "))
			return "", nil
		})
		if _, err := st.PlanHardware(model.HardwareConfig{Governor: "conservative"}); err == nil || !strings.Contains(err.Error(), "当前内核不支持") {
			t.Fatalf("expected PlanHardware to reject unsupported kernel governor, got %v", err)
		}
		err := st.ApplyHardware(model.HardwareConfig{Governor: "conservative"})
		if err == nil || !strings.Contains(err.Error(), "当前内核不支持") {
			t.Fatalf("expected unsupported kernel governor error, got %v", err)
		}
		if len(cmds) != 0 {
			t.Fatalf("expected no UCI writes on unsupported governor, got %v", cmds)
		}
	})

	t.Run("sysfs_write_failure", func(t *testing.T) {
		st := NewStore(false)
		tmp := t.TempDir()
		st.configPath = filepath.Join(tmp, "modemlab")
		st.cpufreqDir = filepath.Join(tmp, "missing-cpufreq-dir")
		var cmds []string
		st.SetRunner(func(name string, args ...string) (string, error) {
			cmds = append(cmds, name+" "+strings.Join(args, " "))
			return "", nil
		})
		err := st.ApplyHardware(model.HardwareConfig{Governor: "performance"})
		if err == nil || !strings.Contains(err.Error(), "写入 CPU 调频策略失败") {
			t.Fatalf("expected sysfs write error, got %v", err)
		}
		if len(cmds) != 0 {
			t.Fatalf("expected no UCI writes on sysfs write failure, got %v", cmds)
		}
	})

	t.Run("rollback_governor_on_uci_failure", func(t *testing.T) {
		st := NewStore(false)
		tmp := t.TempDir()
		st.configPath = filepath.Join(tmp, "modemlab")
		st.cpufreqDir = filepath.Join(tmp, "cpufreq")
		if err := os.MkdirAll(st.cpufreqDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(st.cpufreqDir, "scaling_available_governors"), []byte("schedutil performance\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		govPath := filepath.Join(st.cpufreqDir, "scaling_governor")
		if err := os.WriteFile(govPath, []byte("schedutil\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		st.SetRunner(func(name string, args ...string) (string, error) {
			if name == "uci" && len(args) >= 2 && args[0] == "commit" && args[1] == "cpufreq" {
				return "", os.ErrPermission
			}
			return "", nil
		})
		if err := st.ApplyHardware(model.HardwareConfig{Governor: "performance"}); err == nil {
			t.Fatal("expected ApplyHardware to fail when uci commit cpufreq fails")
		}
		if got, err := os.ReadFile(govPath); err != nil || strings.TrimSpace(string(got)) != "schedutil" {
			t.Fatalf("expected scaling_governor rolled back to schedutil, got %q (err=%v)", got, err)
		}
	})
}
