// Package monitor runs the daemon's background health checks. It evaluates
// the health registry on startup and then on a fixed interval, publishes an
// event whenever a component (or the overall status) changes, records a
// diagnostic snapshot only when something changed, and can optionally apply
// repairs that need no confirmation.
//
// Checks are passive (health.WithPassive): they never boot a stopped WSL
// distribution, so monitoring does not keep an idle WSL VM running.
// Components a passive check skips keep their last known status.
package monitor

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/daemon/internal/events"
	"envorca.dev/envorca/daemon/internal/health"
	"envorca.dev/envorca/daemon/internal/recovery"
	"envorca.dev/envorca/daemon/internal/version"
)

// Recorder persists diagnostics and repair outcomes (state.DB).
type Recorder interface {
	RecordDiagnostic(ctx context.Context, overallStatus, payload string) error
	RecordRepair(ctx context.Context, actionID, componentID, result, verification string, success bool) error
}

// Options configure a Monitor.
type Options struct {
	Registry *health.Registry
	Bus      *events.Bus
	Log      *slog.Logger
	// Interval between checks. Must be > 0 for Run.
	Interval time.Duration
	// Recorder may be nil; snapshots and repairs are then not persisted.
	Recorder Recorder
	// Recovery and AutoRepair enable automatic repairs. Only actions that
	// need no confirmation are applied, at most once per component until it
	// is healthy again.
	Recovery   *recovery.Recovery
	AutoRepair bool
}

// Monitor tracks the last known status of every component.
type Monitor struct {
	opts Options

	mu        sync.Mutex
	last      map[string]*envorcav1.ComponentStatus
	overall   envorcav1.Status
	checked   bool
	attempted map[string]bool
}

// New creates a Monitor.
func New(opts Options) *Monitor {
	if opts.Log == nil {
		opts.Log = slog.Default()
	}
	return &Monitor{
		opts:      opts,
		last:      map[string]*envorcav1.ComponentStatus{},
		attempted: map[string]bool{},
	}
}

// Run checks immediately and then every Interval until ctx is cancelled.
func (m *Monitor) Run(ctx context.Context) {
	m.opts.Bus.Publish(events.Event{Level: "info", Component: "monitor", Name: "monitor_started",
		Fields: map[string]any{"interval": m.opts.Interval.String(), "auto_repair": m.opts.AutoRepair}})
	ticker := time.NewTicker(m.opts.Interval)
	defer ticker.Stop()
	for {
		m.Check(ctx)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// Check runs one monitoring cycle. It is safe to call concurrently with
// itself, though Run calls it from a single goroutine.
func (m *Monitor) Check(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	raw := m.opts.Registry.Snapshot(health.WithPassive(ctx))
	if ctx.Err() != nil {
		return // shutting down; results may be cancellation noise
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Merge: a skipped component keeps its last known status; one with no
	// known status yet is left out of this cycle entirely.
	components := make([]*envorcav1.ComponentStatus, 0, len(raw))
	for _, c := range raw {
		if health.IsSkipped(c) {
			if prev, ok := m.last[c.Id]; ok {
				components = append(components, prev)
			}
			continue
		}
		components = append(components, c)
	}

	changed := !m.checked
	for _, c := range components {
		prev, seen := m.last[c.Id]
		switch {
		case !seen:
			if m.checked || c.Status != envorcav1.Status_HEALTHY {
				m.publishChange(c, "NONE")
				changed = true
			}
		case prev.Status != c.Status:
			m.publishChange(c, prev.Status.String())
			changed = true
		}
		m.last[c.Id] = c
		if c.Status == envorcav1.Status_HEALTHY {
			delete(m.attempted, c.Id)
		}
	}

	overall := health.OverallStatus(components)
	if !m.checked {
		m.opts.Bus.Publish(events.Event{Level: levelFor(overall), Component: "monitor", Name: "baseline",
			Fields: map[string]any{"overall": overall.String()}})
	} else if overall != m.overall {
		m.opts.Bus.Publish(events.Event{Level: levelFor(overall), Component: "monitor", Name: "overall_changed",
			Fields: map[string]any{"from": m.overall.String(), "to": overall.String()}})
	}
	m.overall = overall
	m.checked = true

	if changed {
		m.record(ctx, overall, components)
	}
	if m.opts.AutoRepair && m.opts.Recovery != nil {
		m.autoRepair(ctx, components)
	}
}

func (m *Monitor) publishChange(c *envorcav1.ComponentStatus, from string) {
	m.opts.Bus.Publish(events.Event{Level: levelFor(c.Status), Component: c.Id, Name: "status_changed",
		Fields: map[string]any{"from": from, "to": c.Status.String(), "summary": c.Summary}})
	m.opts.Log.Info("component status changed", "component", c.Id, "from", from, "to", c.Status.String(), "summary", c.Summary)
}

func (m *Monitor) record(ctx context.Context, overall envorcav1.Status, components []*envorcav1.ComponentStatus) {
	if m.opts.Recorder == nil {
		return
	}
	payload, err := protojson.Marshal(&envorcav1.EnvironmentStatus{
		Version:       version.Full(),
		DaemonState:   "running",
		OverallStatus: overall,
		Components:    components,
	})
	if err != nil {
		m.opts.Log.Warn("marshal monitor snapshot", "error", err)
		return
	}
	if err := m.opts.Recorder.RecordDiagnostic(ctx, overall.String(), string(payload)); err != nil {
		m.opts.Log.Warn("record monitor snapshot", "error", err)
	}
}

// autoRepair applies each planned action that needs no confirmation, once
// per unhealthy component until that component is healthy again.
func (m *Monitor) autoRepair(ctx context.Context, components []*envorcav1.ComponentStatus) {
	for _, a := range m.opts.Recovery.Plan(components) {
		if a.RequiresConfirmation || m.attempted[a.ComponentId] {
			continue
		}
		m.attempted[a.ComponentId] = true
		outcome, err := m.opts.Recovery.Execute(ctx, a.ActionId, false, components)
		if err != nil {
			m.opts.Log.Warn("auto-repair", "action", a.ActionId, "error", err)
			continue
		}
		level := "info"
		if !outcome.Success {
			level = "warn"
		}
		m.opts.Bus.Publish(events.Event{Level: level, Component: "recovery", Name: "repair_executed",
			Fields: map[string]any{"action": a.ActionId, "result": outcome.Result, "trigger": "monitor"}})
		m.opts.Log.Info("auto-repair executed", "action", a.ActionId, "success", outcome.Success, "result", outcome.Result)
		if m.opts.Recorder != nil {
			if err := m.opts.Recorder.RecordRepair(ctx, a.ActionId, outcome.ComponentId, outcome.Result, outcome.Verification, outcome.Success); err != nil {
				m.opts.Log.Warn("record auto-repair", "error", err)
			}
		}
	}
}

func levelFor(s envorcav1.Status) string {
	switch s {
	case envorcav1.Status_CRITICAL:
		return "error"
	case envorcav1.Status_WARNING:
		return "warn"
	default:
		return "info"
	}
}
