package monitor

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/daemon/internal/events"
	"envorca.dev/envorca/daemon/internal/health"
	"envorca.dev/envorca/daemon/internal/recovery"
)

// world is a controllable environment: the status each probe reports.
type world struct {
	mu        sync.Mutex
	wsl       func() envorcav1.ComponentStatus
	container func() envorcav1.ComponentStatus
	passive   []bool
}

func (w *world) set(f func(w *world)) { w.mu.Lock(); f(w); w.mu.Unlock() }

func (w *world) registry(t *testing.T) *health.Registry {
	t.Helper()
	reg := health.NewRegistry()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(reg.Register("wsl", func(ctx context.Context) envorcav1.ComponentStatus {
		w.mu.Lock()
		defer w.mu.Unlock()
		w.passive = append(w.passive, health.IsPassive(ctx))
		return w.wsl()
	}))
	must(reg.Register("container_runtime", func(context.Context) envorcav1.ComponentStatus {
		w.mu.Lock()
		defer w.mu.Unlock()
		return w.container()
	}))
	return reg
}

var (
	healthy = func() envorcav1.ComponentStatus {
		return envorcav1.ComponentStatus{Status: envorcav1.Status_HEALTHY, Summary: "ok"}
	}
	bootFailed = func() envorcav1.ComponentStatus {
		return envorcav1.ComponentStatus{Status: envorcav1.Status_CRITICAL, Summary: "Linux environment failed to start", Code: health.CodeWSLBootFailed, SafeToFix: true}
	}
)

type fakeRecorder struct {
	diagnostics []string
	repairs     []string
}

func (r *fakeRecorder) RecordDiagnostic(_ context.Context, overall, _ string) error {
	r.diagnostics = append(r.diagnostics, overall)
	return nil
}
func (r *fakeRecorder) RecordRepair(_ context.Context, actionID, _, _, _ string, _ bool) error {
	r.repairs = append(r.repairs, actionID)
	return nil
}

func names(bus *events.Bus) []string {
	var out []string
	for _, ev := range bus.Snapshot() {
		s := ev.Component + "." + ev.Name
		if to, ok := ev.Fields["to"]; ok {
			s += ":" + to.(string)
		}
		out = append(out, s)
	}
	return out
}

func newMonitor(t *testing.T, w *world, opts Options) (*Monitor, *events.Bus, *fakeRecorder) {
	t.Helper()
	bus := events.New(64)
	rec := &fakeRecorder{}
	opts.Registry = w.registry(t)
	opts.Bus = bus
	opts.Recorder = rec
	opts.Log = slog.New(slog.NewTextHandler(io.Discard, nil))
	return New(opts), bus, rec
}

func TestChecksArePassive(t *testing.T) {
	w := &world{wsl: healthy, container: healthy}
	m, _, _ := newMonitor(t, w, Options{})
	m.Check(context.Background())
	if len(w.passive) != 1 || !w.passive[0] {
		t.Fatalf("passive = %v, want one passive check", w.passive)
	}
}

func TestBaselineThenOnlyChanges(t *testing.T) {
	w := &world{wsl: healthy, container: healthy}
	m, bus, rec := newMonitor(t, w, Options{})
	ctx := context.Background()

	m.Check(ctx)
	if got := names(bus); strings.Join(got, ",") != "monitor.baseline" {
		t.Fatalf("after first check: %v", got)
	}
	if len(rec.diagnostics) != 1 {
		t.Fatalf("baseline should be recorded once, got %d", len(rec.diagnostics))
	}

	m.Check(ctx) // nothing changed
	if len(bus.Snapshot()) != 1 || len(rec.diagnostics) != 1 {
		t.Fatalf("unchanged check published %v and recorded %d", names(bus), len(rec.diagnostics))
	}

	w.set(func(w *world) { w.wsl = bootFailed })
	m.Check(ctx)
	got := strings.Join(names(bus), ",")
	want := "monitor.baseline,wsl.status_changed:CRITICAL,monitor.overall_changed:CRITICAL"
	if got != want {
		t.Fatalf("events = %s\nwant      %s", got, want)
	}
	if len(rec.diagnostics) != 2 || rec.diagnostics[1] != "CRITICAL" {
		t.Fatalf("diagnostics = %v", rec.diagnostics)
	}

	w.set(func(w *world) { w.wsl = healthy })
	m.Check(ctx)
	if last := names(bus); last[len(last)-1] != "monitor.overall_changed:HEALTHY" {
		t.Fatalf("recovery not reported: %v", last)
	}
}

func TestBaselineReportsUnhealthyComponents(t *testing.T) {
	w := &world{wsl: bootFailed, container: healthy}
	m, bus, _ := newMonitor(t, w, Options{})
	m.Check(context.Background())
	got := strings.Join(names(bus), ",")
	if got != "wsl.status_changed:CRITICAL,monitor.baseline" {
		t.Fatalf("events = %s", got)
	}
}

func TestSkippedKeepsLastKnownStatus(t *testing.T) {
	w := &world{wsl: healthy, container: func() envorcav1.ComponentStatus {
		return envorcav1.ComponentStatus{Status: envorcav1.Status_CRITICAL, Summary: "docker down"}
	}}
	m, bus, rec := newMonitor(t, w, Options{})
	ctx := context.Background()
	m.Check(ctx)
	before := len(bus.Snapshot())

	// The distro goes idle: the container check is skipped. That must not
	// look like a change to UNKNOWN.
	w.set(func(w *world) { w.container = health.Skipped })
	m.Check(ctx)
	if len(bus.Snapshot()) != before || len(rec.diagnostics) != 1 {
		t.Fatalf("skip was treated as a change: %v", names(bus))
	}
}

func TestSkippedWithoutHistoryIsIgnored(t *testing.T) {
	w := &world{wsl: healthy, container: health.Skipped}
	m, bus, _ := newMonitor(t, w, Options{})
	m.Check(context.Background())
	ev := bus.Snapshot()
	if len(ev) != 1 || ev[0].Fields["overall"] != "HEALTHY" {
		t.Fatalf("a skipped component should not make the baseline UNKNOWN: %v", ev)
	}
}

// recordingRunner pretends to be wsl.exe and records calls.
func recordingRunner(calls *[]string) func(context.Context, ...string) ([]byte, error) {
	return func(_ context.Context, args ...string) ([]byte, error) {
		*calls = append(*calls, strings.Join(args, " "))
		if strings.Join(args, " ") == "--list --verbose" {
			return []byte("  NAME            STATE     VERSION\n* Ubuntu-24.04  Running   2\n"), nil
		}
		return []byte("envorca:boot"), nil
	}
}

func TestAutoRepairOncePerIncident(t *testing.T) {
	var calls []string
	w := &world{wsl: bootFailed, container: healthy}
	m, bus, rec := newMonitor(t, w, Options{Recovery: recovery.New(recordingRunner(&calls)), AutoRepair: true})
	ctx := context.Background()

	m.Check(ctx)
	// wsl.start needs no confirmation and is applied; wsl.restart needs
	// confirmation and must never be applied automatically.
	if strings.Join(rec.repairs, ",") != "wsl.start" {
		t.Fatalf("repairs = %v, want [wsl.start]", rec.repairs)
	}
	for _, c := range calls {
		if c == "--shutdown" {
			t.Fatal("auto-repair ran wsl --shutdown")
		}
	}
	found := false
	for _, ev := range bus.Snapshot() {
		if ev.Name == "repair_executed" && ev.Fields["trigger"] == "monitor" {
			found = true
		}
	}
	if !found {
		t.Fatalf("no repair_executed event: %v", names(bus))
	}

	// Still broken: no second attempt for the same incident.
	m.Check(ctx)
	if len(rec.repairs) != 1 {
		t.Fatalf("repeated attempt: %v", rec.repairs)
	}

	// Recovers, then breaks again: a new incident gets one new attempt.
	w.set(func(w *world) { w.wsl = healthy })
	m.Check(ctx)
	w.set(func(w *world) { w.wsl = bootFailed })
	m.Check(ctx)
	if len(rec.repairs) != 2 {
		t.Fatalf("repairs after new incident = %v", rec.repairs)
	}
}

func TestNoAutoRepairByDefault(t *testing.T) {
	var calls []string
	w := &world{wsl: bootFailed, container: healthy}
	m, _, rec := newMonitor(t, w, Options{Recovery: recovery.New(recordingRunner(&calls))})
	m.Check(context.Background())
	if len(rec.repairs) != 0 || len(calls) != 0 {
		t.Fatalf("repaired without auto_repair: repairs=%v calls=%v", rec.repairs, calls)
	}
}

func TestRunStopsOnCancel(t *testing.T) {
	w := &world{wsl: healthy, container: healthy}
	m, bus, _ := newMonitor(t, w, Options{Interval: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	deadline := time.Now().Add(2 * time.Second)
	for len(bus.Snapshot()) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	if got := names(bus); len(got) < 2 || got[0] != "monitor.monitor_started" || got[1] != "monitor.baseline" {
		t.Fatalf("events = %v", got)
	}
}
