package config

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestMonitorInterval(t *testing.T) {
	cases := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"", DefaultMonitorInterval, false},
		{"5m", 5 * time.Minute, false},
		{"90s", 90 * time.Second, false},
		{"0", 0, false},
		{"off", 0, false},
		{"OFF", 0, false},
		{"0s", 0, false},
		{"10s", 0, true},
		{"soon", 0, true},
	}
	for _, c := range cases {
		got, err := Config{MonitorInterval: c.in}.Monitor()
		if (err != nil) != c.wantErr {
			t.Errorf("%q: err = %v, wantErr %v", c.in, err, c.wantErr)
			continue
		}
		if !c.wantErr && got != c.want {
			t.Errorf("%q: got %s, want %s", c.in, got, c.want)
		}
	}
}

func TestDefaultsEnableMonitor(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	cfg := Defaults()
	if d, err := cfg.Monitor(); err != nil || d != DefaultMonitorInterval {
		t.Fatalf("default monitor = %s, %v", d, err)
	}
	if cfg.AutoRepair {
		t.Fatal("auto_repair must default to false")
	}
}

func TestLoadMonitorSettings(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	content := "state_dir: " + filepath.Join(dir, "state") + "\nmonitor_interval: 2m\nauto_repair: true\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if d, _ := cfg.Monitor(); d != 2*time.Minute || !cfg.AutoRepair {
		t.Fatalf("monitor = %s auto_repair = %v", d, cfg.AutoRepair)
	}
}

func TestLoadRejectsBadMonitorInterval(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "config.yaml")
	content := "state_dir: " + filepath.Join(dir, "state") + "\nmonitor_interval: 5s\n"
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(file); err == nil {
		t.Fatal("expected an error for an interval below the minimum")
	}
}
