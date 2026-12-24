// Package recovery proposes and executes safe, deterministic repairs. Every
// action explains itself, and actions that disrupt or touch anything beyond
// a simple restart require explicit confirmation. V1 ships a small action
// set; the framework is what matters (recovery flow: diagnose -> propose ->
// confirm -> execute -> verify).
package recovery

import (
	"context"
	"errors"
	"fmt"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/daemon/internal/health"
	"envorca.dev/envorca/daemon/internal/wsl"
)

// Action is one repair operation tied to a health component.
type Action interface {
	ID() string
	ComponentID() string
	Summary() string
	Description() string
	RequiresConfirmation() bool
	// CanExecute reports whether the action is applicable to the given
	// component states. The daemon only proposes actions that CanExecute.
	CanExecute(components []*envorcav1.ComponentStatus) bool
	Execute(ctx context.Context, runner wsl.Runner) error
	Verify(ctx context.Context, runner wsl.Runner) error
}

// Recovery owns the known action set and executes actions.
type Recovery struct {
	runner  wsl.Runner
	actions []Action
}

// New creates a Recovery that runs actions through the given wsl runner.
func New(runner wsl.Runner) *Recovery {
	return &Recovery{
		runner: runner,
		actions: []Action{
			WSLStartAction{},
			WSLRestartAction{},
			DNSRestartAction{},
		},
	}
}

// Plan returns the repair actions applicable to the given component states,
// in a stable order.
func (r *Recovery) Plan(components []*envorcav1.ComponentStatus) []*envorcav1.RepairAction {
	var out []*envorcav1.RepairAction
	for _, a := range r.actions {
		if !a.CanExecute(components) {
			continue
		}
		out = append(out, &envorcav1.RepairAction{
			ComponentId:          a.ComponentID(),
			ActionId:             a.ID(),
			Summary:              a.Summary(),
			Description:          a.Description(),
			Safe:                 true,
			RequiresConfirmation: a.RequiresConfirmation(),
		})
	}
	return out
}

// Execute runs one action by ID and verifies the result. It returns a
// non-error only for transport/validation-level failures; action results are
// reported inside the outcome.
func (r *Recovery) Execute(ctx context.Context, actionID string, confirmed bool, components []*envorcav1.ComponentStatus) (*envorcav1.RepairOutcome, error) {
	for _, a := range r.actions {
		if a.ID() != actionID {
			continue
		}
		if !a.CanExecute(components) {
			return &envorcav1.RepairOutcome{
				ActionId:    actionID,
				ComponentId: a.ComponentID(),
				Success:     false,
				Result:      "action no longer applicable; re-run doctor",
			}, nil
		}
		if a.RequiresConfirmation() && !confirmed {
			return nil, errors.New("confirmation required for " + actionID)
		}
		result := "ok"
		outcome := &envorcav1.RepairOutcome{ActionId: actionID, ComponentId: a.ComponentID()}
		if err := a.Execute(ctx, r.runner); err != nil {
			result = "execute failed: " + err.Error()
			outcome.Success = false
			outcome.Result = result
			return outcome, nil
		}
		if err := a.Verify(ctx, r.runner); err != nil {
			result = "executed but verification failed: " + err.Error()
			outcome.Success = false
			outcome.Result = result
			return outcome, nil
		}
		outcome.Success = true
		outcome.Result = result
		outcome.Verification = "component now passes verification"
		return outcome, nil
	}
	return nil, fmt.Errorf("unknown repair action %q", actionID)
}

func wslCritical(components []*envorcav1.ComponentStatus, predicate func(*envorcav1.ComponentStatus) bool) bool {
	for _, c := range components {
		if c.Id == "wsl" && c.Status == envorcav1.Status_CRITICAL && predicate(c) {
			return true
		}
	}
	return false
}

// critical reports whether component id is CRITICAL with one of the codes.
func critical(components []*envorcav1.ComponentStatus, id string, codes ...string) bool {
	for _, c := range components {
		if c.Id == id && c.Status == envorcav1.Status_CRITICAL && hasCode(c, codes...) {
			return true
		}
	}
	return false
}

func hasCode(c *envorcav1.ComponentStatus, codes ...string) bool {
	for _, k := range codes {
		if c.Code == k {
			return true
		}
	}
	return false
}

// WSLStartAction boots the default distribution. Safe and non-destructive;
// no confirmation required.
type WSLStartAction struct{}

func (WSLStartAction) ID() string          { return "wsl.start" }
func (WSLStartAction) ComponentID() string { return "wsl" }
func (WSLStartAction) Summary() string     { return "Start the WSL environment" }
func (WSLStartAction) Description() string {
	return "Boots the default Linux distribution. Does not affect user data."
}
func (WSLStartAction) RequiresConfirmation() bool { return false }
func (WSLStartAction) CanExecute(c []*envorcav1.ComponentStatus) bool {
	return wslCritical(c, func(s *envorcav1.ComponentStatus) bool {
		return hasCode(s, health.CodeWSLBootFailed)
	})
}
func (WSLStartAction) Execute(ctx context.Context, runner wsl.Runner) error {
	distro, err := wsl.DefaultDistro(ctx, runner)
	if err != nil {
		return err
	}
	return wsl.Boot(ctx, runner, distro)
}
func (WSLStartAction) Verify(ctx context.Context, runner wsl.Runner) error {
	distro, err := wsl.DefaultDistro(ctx, runner)
	if err != nil {
		return err
	}
	return wsl.Boot(ctx, runner, distro)
}

// WSLRestartAction stops the WSL virtual machine and boots the default
// distribution again. Interrupts all running distributions, so it always
// requires explicit confirmation.
type WSLRestartAction struct{}

func (WSLRestartAction) ID() string          { return "wsl.restart" }
func (WSLRestartAction) ComponentID() string { return "wsl" }
func (WSLRestartAction) Summary() string     { return "Restart the WSL environment" }
func (WSLRestartAction) Description() string {
	return "Stops and restarts the WSL virtual machine. Running distributions are interrupted; no user data is removed."
}
func (WSLRestartAction) RequiresConfirmation() bool { return true }
func (WSLRestartAction) CanExecute(c []*envorcav1.ComponentStatus) bool {
	return wslCritical(c, func(s *envorcav1.ComponentStatus) bool {
		return hasCode(s, health.CodeWSLBootFailed, health.CodeWSLQueryFailed)
	})
}
func (WSLRestartAction) Execute(ctx context.Context, runner wsl.Runner) error {
	if err := wsl.Shutdown(ctx, runner); err != nil {
		return err
	}
	distro, err := wsl.DefaultDistro(ctx, runner)
	if err != nil {
		return err
	}
	return wsl.Boot(ctx, runner, distro)
}
func (WSLRestartAction) Verify(ctx context.Context, runner wsl.Runner) error {
	distro, err := wsl.DefaultDistro(ctx, runner)
	if err != nil {
		return err
	}
	return wsl.Boot(ctx, runner, distro)
}

// DNSRestartAction restarts the WSL virtual machine to fix DNS inside the
// default distribution. A restart regenerates /etc/resolv.conf and resets
// WSL's virtual network, which clears the common "DNS broke after sleep or a
// network change" case. It cannot fix a VPN that blocks WSL traffic; the
// verification step says so. Interrupts all running distributions, so it
// always requires confirmation.
type DNSRestartAction struct{}

func (DNSRestartAction) ID() string          { return "network.restart_wsl" }
func (DNSRestartAction) ComponentID() string { return "network" }
func (DNSRestartAction) Summary() string     { return "Restart WSL to repair DNS" }
func (DNSRestartAction) Description() string {
	return "Stops and restarts the WSL virtual machine so it regenerates its DNS settings. " +
		"Running distributions are interrupted; no user data is removed."
}
func (DNSRestartAction) RequiresConfirmation() bool { return true }
func (DNSRestartAction) CanExecute(c []*envorcav1.ComponentStatus) bool {
	// When WSL itself is broken the DNS lookup fails too; the WSL repairs
	// handle that case, so do not offer a second restart.
	wslBroken := wslCritical(c, func(*envorcav1.ComponentStatus) bool { return true })
	return !wslBroken && critical(c, "network", health.CodeWSLDNSFailed)
}
func (DNSRestartAction) Execute(ctx context.Context, runner wsl.Runner) error {
	if err := wsl.Shutdown(ctx, runner); err != nil {
		return err
	}
	distro, err := wsl.DefaultDistro(ctx, runner)
	if err != nil {
		return err
	}
	return wsl.Boot(ctx, runner, distro)
}
func (DNSRestartAction) Verify(ctx context.Context, runner wsl.Runner) error {
	distro, err := wsl.DefaultDistro(ctx, runner)
	if err != nil {
		return err
	}
	if err := wsl.Resolve(ctx, runner, distro, wsl.DNSCheckHost); err != nil {
		return errors.New("DNS still fails after the restart; if you use a VPN, set dnsTunneling=true " +
			"(or networkingMode=mirrored) under [wsl2] in %UserProfile%\\.wslconfig and restart WSL")
	}
	return nil
}
