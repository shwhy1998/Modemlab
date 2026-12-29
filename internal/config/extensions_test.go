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
	st.configPath = filepath.Join(t.TempDir(), "modemlab")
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
