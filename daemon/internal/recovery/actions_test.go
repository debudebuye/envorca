package recovery

import (
	"context"
	"strings"
	"testing"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/daemon/internal/health"
)

func components(st *envorcav1.ComponentStatus) []*envorcav1.ComponentStatus {
	return []*envorcav1.ComponentStatus{st}
}

func wslStatus(s envorcav1.Status, code string) *envorcav1.ComponentStatus {
	return &envorcav1.ComponentStatus{Id: "wsl", Status: s, Code: code, Summary: "free text that repairs must ignore"}
}

// scriptedRunner emulates wsl.exe: --list --verbose reports the default
// distro, --shutdown succeeds, and boots fail for boot numbers >= failBootsFrom
// (0 = never fail).
type scriptedRunner struct {
	defaultDistro string
	failBootsFrom int
	boots         int
	shutdowns     int
}

func (s *scriptedRunner) run(_ context.Context, args ...string) ([]byte, error) {
	switch strings.Join(args, " ") {
	case "--list --verbose":
		return []byte("  NAME            STATE     VERSION\n* " + s.defaultDistro + "  Running   2\n"), nil
	case "--shutdown":
		s.shutdowns++
		return nil, nil
	default:
		if strings.HasPrefix(strings.Join(args, " "), "--distribution ") {
			s.boots++
			if s.failBootsFrom > 0 && s.boots >= s.failBootsFrom {
				return nil, context.DeadlineExceeded
			}
			return []byte("envorca:boot"), nil
		}
		return nil, nil
	}
}

func TestPlanEmptyWhenHealthy(t *testing.T) {
	r := New(nil)
	plan := r.Plan(components(wslStatus(envorcav1.Status_HEALTHY, "")))
	if len(plan) != 0 {
		t.Fatalf("healthy components produced %d actions: %+v", len(plan), plan)
	}
}

func TestPlanOffersStartAndRestartOnBootFailure(t *testing.T) {
	r := New(nil)
	st := wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLBootFailed)
	plan := r.Plan(components(st))
	if len(plan) != 2 {
		t.Fatalf("got %d actions, want 2: %+v", len(plan), plan)
	}
	start, restart := plan[0], plan[1]
	if start.ActionId != "wsl.start" || start.RequiresConfirmation {
		t.Errorf("wsl.start should be first and non-confirming, got %+v", start)
	}
	if restart.ActionId != "wsl.restart" || !restart.RequiresConfirmation {
		t.Errorf("wsl.restart should be second and confirming, got %+v", restart)
	}
	if !start.Safe {
		t.Error("wsl.start must be marked safe")
	}
}

func TestPlanOffersOnlyRestartOnQueryFailure(t *testing.T) {
	r := New(nil)
	st := wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLQueryFailed)
	plan := r.Plan(components(st))
	if len(plan) != 1 || plan[0].ActionId != "wsl.restart" {
		t.Fatalf("want only wsl.restart, got %+v", plan)
	}
}

func TestPlanEmptyForWarnings(t *testing.T) {
	r := New(nil)
	plan := r.Plan(components(wslStatus(envorcav1.Status_WARNING, health.CodeWSLNoDistro)))
	if len(plan) != 0 {
		t.Fatalf("warnings must not auto-offer repairs, got %+v", plan)
	}
}

func TestExecuteStartVerifies(t *testing.T) {
	s := &scriptedRunner{defaultDistro: "Ubuntu"}
	r := New(s.run)
	outcome, err := r.Execute(context.Background(), "wsl.start", false,
		components(wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLBootFailed)))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !outcome.Success {
		t.Fatalf("wsl.start failed: %+v", outcome)
	}
	if s.boots < 2 {
		t.Errorf("expected execute + verify boots, got %d", s.boots)
	}
}

func TestExecuteStartReportsFailure(t *testing.T) {
	s := &scriptedRunner{defaultDistro: "Ubuntu", failBootsFrom: 1}
	r := New(s.run)
	outcome, err := r.Execute(context.Background(), "wsl.start", false,
		components(wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLBootFailed)))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if outcome.Success {
		t.Fatal("wsl.start should report failure when boot keeps failing")
	}
	if outcome.Result == "" {
		t.Error("failed outcome must explain the result")
	}
}

func TestExecuteRequiresConfirmationForRestart(t *testing.T) {
	s := &scriptedRunner{defaultDistro: "Ubuntu"}
	r := New(s.run)
	_, err := r.Execute(context.Background(), "wsl.restart", false,
		components(wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLBootFailed)))
	if err == nil {
		t.Fatal("wsl.restart without confirmation must error")
	}
	if !strings.Contains(err.Error(), "confirmation required") {
		t.Errorf("unexpected error: %v", err)
	}
	if s.shutdowns != 0 {
		t.Error("no shutdown should run without confirmation")
	}
}

func TestExecuteRestartConfirmed(t *testing.T) {
	s := &scriptedRunner{defaultDistro: "Ubuntu"}
	r := New(s.run)
	outcome, err := r.Execute(context.Background(), "wsl.restart", true,
		components(wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLQueryFailed)))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if !outcome.Success {
		t.Fatalf("wsl.restart failed: %+v", outcome)
	}
	if s.shutdowns != 1 {
		t.Errorf("expected one shutdown, got %d", s.shutdowns)
	}
	if s.boots < 2 {
		t.Errorf("expected execute + verify boots, got %d", s.boots)
	}
}

func TestExecuteVerifyFailure(t *testing.T) {
	s := &scriptedRunner{defaultDistro: "Ubuntu", failBootsFrom: 2}
	r := New(s.run)
	outcome, err := r.Execute(context.Background(), "wsl.start", false,
		components(wslStatus(envorcav1.Status_CRITICAL, health.CodeWSLBootFailed)))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if outcome.Success {
		t.Fatal("action must report failure when verification fails")
	}
	if !strings.Contains(outcome.Result, "verification failed") {
		t.Errorf("result %q should mention verification failure", outcome.Result)
	}
}

func TestExecuteUnknownAction(t *testing.T) {
	r := New(nil)
	if _, err := r.Execute(context.Background(), "nope", false, nil); err == nil {
		t.Fatal("unknown action must error")
	}
}

func TestExecuteRejectsNoLongerApplicable(t *testing.T) {
	s := &scriptedRunner{defaultDistro: "Ubuntu"}
	r := New(s.run)
	outcome, err := r.Execute(context.Background(), "wsl.start", false,
		components(wslStatus(envorcav1.Status_HEALTHY, "")))
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	if outcome.Success {
		t.Fatal("action on a healthy component must not succeed")
	}
}

// Repairs are driven by the problem code alone: a summary that mentions
// "failed to start" without the code must not trigger a repair.
func TestPlanIgnoresSummaryText(t *testing.T) {
	r := New(nil)
	st := &envorcav1.ComponentStatus{Id: "wsl", Status: envorcav1.Status_CRITICAL, Summary: "Linux environment failed to start"}
	if plan := r.Plan(components(st)); len(plan) != 0 {
		t.Fatalf("summary text triggered repairs: %+v", plan)
	}
}
