package diagnosis

import (
	"context"
	"strings"
	"testing"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	daemonruntime "envorca.dev/envorca/daemon/internal/runtime"
	"envorca.dev/envorca/daemon/internal/health"
	"envorca.dev/envorca/daemon/internal/wsl"
)

// stoppedRunner reports a stopped default distribution and records every
// call, so tests can assert that nothing booted it.
func stoppedRunner(calls *[]string) wsl.Runner {
	return func(_ context.Context, args ...string) ([]byte, error) {
		key := strings.Join(args, " ")
		*calls = append(*calls, key)
		switch key {
		case "--list --verbose":
			return []byte("  NAME            STATE     VERSION\n* Ubuntu-24.04  Stopped   2\n"), nil
		case "--version":
			return []byte("Kernel version: 6.6.13.1-2\n"), nil
		default:
			return []byte(""), nil
		}
	}
}

// pingCountingDriver fails the test if a passive check reaches docker.
type pingCountingDriver struct{ pings int }

func (d *pingCountingDriver) Ping(context.Context) daemonruntime.Info {
	d.pings++
	return daemonruntime.Info{ClientVersion: "1", ServerVersion: "1"}
}
func (d *pingCountingDriver) ListContainers(context.Context, bool) ([]daemonruntime.Container, error) {
	return nil, nil
}

func TestPassiveCheckDoesNotBootStoppedDistro(t *testing.T) {
	t.Setenv("ENVORCA_WSL_EXE", "/bin/echo")
	var calls []string
	driver := &pingCountingDriver{}
	reg, err := Registry(Options{WSLRunner: stoppedRunner(&calls), RuntimeDriver: driver})
	if err != nil {
		t.Fatal(err)
	}
	byID := map[string]*envorcav1.ComponentStatus{}
	for _, c := range reg.Snapshot(health.WithPassive(context.Background())) {
		byID[c.Id] = c
	}
	for _, call := range calls {
		if strings.HasPrefix(call, "--distribution") {
			t.Fatalf("passive check booted the distro: %q", call)
		}
	}
	if driver.pings != 0 {
		t.Fatalf("passive check pinged docker %d time(s)", driver.pings)
	}
	if w := byID["wsl"]; w.Status != envorcav1.Status_HEALTHY || !strings.Contains(w.Summary, "stopped") {
		t.Errorf("wsl = %s %q, want HEALTHY stopped", w.Status, w.Summary)
	}
	if !health.IsSkipped(byID["container_runtime"]) {
		t.Errorf("container_runtime = %s %q, want skipped", byID["container_runtime"].Status, byID["container_runtime"].Summary)
	}
	if k := byID["linux_kernel"]; k.Status != envorcav1.Status_HEALTHY {
		t.Errorf("linux_kernel = %s %q, want HEALTHY (wsl --version does not boot)", k.Status, k.Summary)
	}
}

func TestActiveCheckStillBootsStoppedDistro(t *testing.T) {
	t.Setenv("ENVORCA_WSL_EXE", "/bin/echo")
	var calls []string
	driver := &pingCountingDriver{}
	reg, err := Registry(Options{WSLRunner: stoppedRunner(&calls), RuntimeDriver: driver})
	if err != nil {
		t.Fatal(err)
	}
	reg.Snapshot(context.Background())
	booted := false
	for _, call := range calls {
		if strings.HasPrefix(call, "--distribution") {
			booted = true
		}
	}
	if !booted || driver.pings == 0 {
		t.Fatalf("on-demand check should boot and ping docker; booted=%v pings=%d", booted, driver.pings)
	}
}
