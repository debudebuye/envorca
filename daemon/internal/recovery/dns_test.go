package recovery

import (
	"context"
	"errors"
	"strings"
	"testing"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/daemon/internal/health"
)

// dnsRunner emulates wsl.exe: DNS fails until the VM has been shut down,
// unless fixedByRestart is false (a VPN that a restart cannot fix).
type dnsRunner struct {
	fixedByRestart bool
	shutdowns      int
	calls          []string
}

func (d *dnsRunner) run(_ context.Context, args ...string) ([]byte, error) {
	key := strings.Join(args, " ")
	d.calls = append(d.calls, key)
	switch {
	case key == "--list --verbose":
		return []byte("  NAME            STATE     VERSION\n* Ubuntu  Running   2\n"), nil
	case key == "--shutdown":
		d.shutdowns++
		return nil, nil
	case strings.HasSuffix(key, "-- getent hosts github.com"):
		if d.fixedByRestart && d.shutdowns > 0 {
			return []byte("140.82.112.3 github.com\n"), nil
		}
		return nil, errors.New("exit status 2")
	default:
		return []byte("envorca:boot"), nil
	}
}

func dnsBroken() []*envorcav1.ComponentStatus {
	return []*envorcav1.ComponentStatus{
		{Id: "wsl", Status: envorcav1.Status_HEALTHY},
		{Id: "network", Status: envorcav1.Status_CRITICAL, Code: health.CodeWSLDNSFailed},
	}
}

func TestPlanOffersDNSRestartOnlyForWSLDNSFailure(t *testing.T) {
	r := New(nil)
	plan := r.Plan(dnsBroken())
	if len(plan) != 1 || plan[0].ActionId != "network.restart_wsl" || plan[0].ComponentId != "network" {
		t.Fatalf("plan = %+v, want only network.restart_wsl", plan)
	}
	if !plan[0].RequiresConfirmation {
		t.Error("restarting WSL interrupts distributions and must require confirmation")
	}

	offline := []*envorcav1.ComponentStatus{
		{Id: "network", Status: envorcav1.Status_WARNING, Code: health.CodeNetworkOffline},
	}
	if plan := r.Plan(offline); len(plan) != 0 {
		t.Fatalf("offline machine must not offer a WSL restart: %+v", plan)
	}
}

func TestDNSRestartRequiresConfirmation(t *testing.T) {
	d := &dnsRunner{fixedByRestart: true}
	if _, err := New(d.run).Execute(context.Background(), "network.restart_wsl", false, dnsBroken()); err == nil {
		t.Fatal("expected a confirmation error")
	}
	if d.shutdowns != 0 {
		t.Fatal("WSL was shut down without confirmation")
	}
}

func TestDNSRestartFixesAndVerifies(t *testing.T) {
	d := &dnsRunner{fixedByRestart: true}
	outcome, err := New(d.run).Execute(context.Background(), "network.restart_wsl", true, dnsBroken())
	if err != nil {
		t.Fatal(err)
	}
	if !outcome.Success || d.shutdowns != 1 {
		t.Fatalf("outcome = %+v, shutdowns = %d", outcome, d.shutdowns)
	}
	if outcome.ComponentId != "network" {
		t.Errorf("component = %q, want network", outcome.ComponentId)
	}
}

func TestDNSRestartReportsVPNWhenStillBroken(t *testing.T) {
	d := &dnsRunner{fixedByRestart: false}
	outcome, err := New(d.run).Execute(context.Background(), "network.restart_wsl", true, dnsBroken())
	if err != nil {
		t.Fatal(err)
	}
	if outcome.Success {
		t.Fatal("DNS is still broken; the repair must not report success")
	}
	if !strings.Contains(outcome.Result, "dnsTunneling") {
		t.Errorf("result should point at the VPN fix: %q", outcome.Result)
	}
}

// A broken WSL also fails the DNS lookup; only the WSL repairs are offered
// then, so WSL is not restarted twice.
func TestDNSRestartNotOfferedWhenWSLBroken(t *testing.T) {
	comps := []*envorcav1.ComponentStatus{
		{Id: "wsl", Status: envorcav1.Status_CRITICAL, Code: health.CodeWSLBootFailed},
		{Id: "network", Status: envorcav1.Status_CRITICAL, Code: health.CodeWSLDNSFailed},
	}
	for _, a := range New(nil).Plan(comps) {
		if a.ActionId == "network.restart_wsl" {
			t.Fatalf("DNS restart offered while WSL is broken: %+v", a)
		}
	}
}
