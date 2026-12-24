package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
)

var wslPlan = []*envorcav1.RepairAction{
	{ComponentId: "wsl", ActionId: "wsl.start"},
	{ComponentId: "wsl", ActionId: "wsl.restart", RequiresConfirmation: true},
}

// An authorized plan must send every action as confirmed, so actions that
// require confirmation (wsl.restart) are not rejected by the daemon.
func TestApplyRepairsSendsConfirmed(t *testing.T) {
	var out bytes.Buffer
	var calls []string
	failures := applyRepairs(&out, wslPlan, func(id string, confirmed bool) (*envorcav1.RepairOutcome, error) {
		calls = append(calls, id)
		if !confirmed {
			t.Errorf("%s sent without confirmation", id)
		}
		return &envorcav1.RepairOutcome{ActionId: id, Success: false, Result: "execute failed: boom"}, nil
	})
	if len(calls) != 2 {
		t.Fatalf("calls = %v, want both actions attempted after a failure", calls)
	}
	if failures != 2 {
		t.Fatalf("failures = %d, want 2", failures)
	}
}

// Once an action repairs a component, later actions for the same component
// are skipped and not counted as failures.
func TestApplyRepairsSkipsRepairedComponent(t *testing.T) {
	var out bytes.Buffer
	var calls []string
	failures := applyRepairs(&out, wslPlan, func(id string, confirmed bool) (*envorcav1.RepairOutcome, error) {
		calls = append(calls, id)
		return &envorcav1.RepairOutcome{ActionId: id, Success: true, Verification: "ok"}, nil
	})
	if failures != 0 {
		t.Fatalf("failures = %d, want 0", failures)
	}
	if len(calls) != 1 || calls[0] != "wsl.start" {
		t.Fatalf("calls = %v, want only wsl.start", calls)
	}
	got := out.String()
	if !strings.Contains(got, "wsl.start: ok (verified)") || !strings.Contains(got, "wsl.restart: skipped (wsl already repaired)") {
		t.Fatalf("unexpected output:\n%s", got)
	}
}

// Actions for different components still run after one succeeds, and RPC
// errors count as failures.
func TestApplyRepairsOtherComponentsAndErrors(t *testing.T) {
	plan := []*envorcav1.RepairAction{
		{ComponentId: "wsl", ActionId: "wsl.start"},
		{ComponentId: "container_runtime", ActionId: "docker.start"},
	}
	var out bytes.Buffer
	failures := applyRepairs(&out, plan, func(id string, confirmed bool) (*envorcav1.RepairOutcome, error) {
		if id == "docker.start" {
			return nil, errors.New("rpc error")
		}
		return &envorcav1.RepairOutcome{ActionId: id, Success: true}, nil
	})
	if failures != 1 {
		t.Fatalf("failures = %d, want 1", failures)
	}
	if !strings.Contains(out.String(), "docker.start: failed — rpc error") {
		t.Fatalf("unexpected output:\n%s", out.String())
	}
}
