package main

import (
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	envorcav1 "envorca.dev/envorca/api/gen/go/envorca/v1"
	"envorca.dev/envorca/cli/internal/client"
)

func init() {
	repairCmd.PersistentFlags().BoolP("yes", "y", false, "authorize all listed repairs without prompting")
	rootCmd.AddCommand(repairCmd)
}

var repairCmd = &cobra.Command{
	Use:   "repair",
	Short: "Propose and apply safe repairs",
	Long: "Asks the daemon to evaluate the environment and present safe, deterministic " +
		"repair actions. Actions that require confirmation are only run when the user " +
		"authorizes them (or --yes is passed).",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := cmd.Context()
		endpoint := commandEndpoint()
		if !client.Probe(ctx, endpoint) {
			return errors.New("Envorca daemon is not running.\nRun 'envorca start' to launch it.")
		}
		conn, err := client.Dial(ctx, endpoint)
		if err != nil {
			return fmt.Errorf("connect: %w", err)
		}
		defer conn.Close()

		plan, err := client.GetRepairPlan(ctx, conn, 8*time.Second)
		if err != nil {
			return fmt.Errorf("get repair plan: %w", err)
		}
		if len(plan.Actions) == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "Nothing to repair.")
			return nil
		}

		fmt.Fprintf(cmd.OutOrStdout(), "Envorca can fix %d issue(s):\n\n", len(plan.Actions))
		for _, a := range plan.Actions {
			flag := ""
			if a.RequiresConfirmation {
				flag = " requires confirmation"
			}
			if !a.Safe {
				flag += " UNSAFE"
			}
			fmt.Fprintf(cmd.OutOrStdout(), "  %s: %s%s\n", a.ActionId, a.Summary, flag)
			if a.Description != "" {
				fmt.Fprintf(cmd.OutOrStdout(), "        %s\n", a.Description)
			}
		}

		yes, _ := cmd.Flags().GetBool("yes")
		if !yes {
			ok, err := promptYesNo(cmd.InOrStdin(), cmd.OutOrStdout())
			if err != nil {
				return err
			}
			if !ok {
				fmt.Fprintln(cmd.OutOrStdout(), "Aborted. No changes were made.")
				return nil
			}
		}

		failures := applyRepairs(cmd.OutOrStdout(), plan.Actions, func(actionID string, confirmed bool) (*envorcav1.RepairOutcome, error) {
			return client.ExecuteRepair(ctx, conn, actionID, confirmed, 30*time.Second)
		})
		if failures == 0 {
			fmt.Fprintln(cmd.OutOrStdout(), "\nAll repairs applied. Run 'envorca doctor' to confirm.")
		} else {
			fmt.Fprintf(cmd.OutOrStdout(), "\n%d repair(s) failed. Run 'envorca doctor' for details.\n", failures)
		}
		return nil
	},
}

// executeFunc runs one repair action on the daemon.
type executeFunc func(actionID string, confirmed bool) (*envorcav1.RepairOutcome, error)

// applyRepairs runs the authorized actions in order, prints each result, and
// returns the number of failures. It is only called once the user has
// authorized every listed action (--yes or the prompt), so confirmation-gated
// actions are sent as confirmed. Several actions can target one component
// (e.g. wsl.start then wsl.restart); once one has repaired it, the rest are
// skipped rather than reported as failures.
func applyRepairs(w io.Writer, actions []*envorcav1.RepairAction, execute executeFunc) int {
	failures := 0
	fixed := map[string]bool{}
	for _, a := range actions {
		if fixed[a.ComponentId] {
			fmt.Fprintf(w, "  %s: skipped (%s already repaired)\n", a.ActionId, a.ComponentId)
			continue
		}
		outcome, err := execute(a.ActionId, true)
		if err != nil {
			fmt.Fprintf(w, "  %s: failed — %v\n", a.ActionId, err)
			failures++
			continue
		}
		if outcome.Success {
			fixed[a.ComponentId] = true
			fmt.Fprintf(w, "  %s: ok%s\n", a.ActionId, outcomeLabel(outcome.Verification))
		} else {
			fmt.Fprintf(w, "  %s: failed — %s\n", a.ActionId, outcome.Result)
			failures++
		}
	}
	return failures
}

func outcomeLabel(verification string) string {
	if verification == "" {
		return ""
	}
	return " (verified)"
}

func promptYesNo(r io.Reader, w io.Writer) (bool, error) {
	fmt.Fprint(w, "\nApply these repairs now? [y/N]: ")
	var answer string
	if _, err := fmt.Fscanln(r, &answer); err != nil {
		// No input (EOF) or blank line means no, unless it's a real read error.
		if err.Error() == "unexpected newline" || err.Error() == "EOF" {
			return false, nil
		}
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return true, nil
	default:
		return false, nil
	}
}
