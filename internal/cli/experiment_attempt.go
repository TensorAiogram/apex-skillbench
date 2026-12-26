package cli

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment/execution"
)

const experimentAttemptUsage = "apex experiment attempt list <experiment-id> [--json]\napex experiment attempt show <experiment-id> <attempt-id> [--json]\napex experiment attempt verify <experiment-id> <attempt-id> [--json]\napex experiment attempt recover <experiment-id> <attempt-id> [--json]"

// runExperimentAttempt dispatches the Phase 5C.2A read/recover-only attempt
// surface. There is deliberately no start, retry, force, force-unlock, or
// mark-stopped subcommand.
func runExperimentAttempt(env Env, args []string) error {
	if len(args) == 0 {
		return usagef("attempt requires a subcommand: list, show, verify or recover\nUsage: %s", experimentAttemptUsage)
	}
	subcommand := args[0]
	if subcommand == "help" || subcommand == "-h" || subcommand == "--help" {
		fmt.Fprintf(env.Stdout, "Usage: %s\n", experimentAttemptUsage)
		return nil
	}
	switch subcommand {
	case "list", "show", "verify", "recover":
	default:
		return usagef("unknown attempt subcommand %q\nUsage: %s", subcommand, experimentAttemptUsage)
	}

	jsonOutput := false
	positionals := make([]string, 0, 2)
	for _, arg := range args[1:] {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			fmt.Fprintf(env.Stdout, "Usage: %s\n", experimentAttemptUsage)
			return nil
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown attempt flag: %s", arg)
			}
			positionals = append(positionals, arg)
		}
	}
	if len(positionals) == 0 {
		return usagef("missing experiment ID\nUsage: %s", experimentAttemptUsage)
	}
	if len(positionals) > 2 {
		return usagef("expected <experiment-id> and optional <attempt-id>\nUsage: %s", experimentAttemptUsage)
	}
	experimentID := positionals[0]
	if err := experiment.ValidateIdentifier(experimentID); err != nil {
		return usagef("invalid experiment ID %q", experimentID)
	}
	attemptID := ""
	if len(positionals) == 2 {
		attemptID = positionals[1]
	}
	switch subcommand {
	case "show", "verify", "recover":
		if attemptID == "" {
			return usagef("attempt %s requires an attempt ID\nUsage: %s", subcommand, experimentAttemptUsage)
		}
	case "list":
		if attemptID != "" {
			return usagef("attempt list does not accept an attempt ID")
		}
	}

	apexDir := filepath.Join(env.WorkDir, ".apex")
	store, err := execution.Open(apexDir, experimentID)
	if err != nil {
		return err
	}

	switch subcommand {
	case "list":
		views, err := store.ListAttempts()
		if err != nil {
			return err
		}
		if jsonOutput {
			data, err := experiment.MarshalJSON(views)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		if len(views) == 0 {
			fmt.Fprintf(env.Stdout, "No attempts admitted for experiment %s\n", experimentID)
			return nil
		}
		for _, view := range views {
			fmt.Fprintf(env.Stdout, "Attempt: %s\nTrial: %s\nAttempt number: %d\nState: %s\nTrial state: %s\nCurrent: %t\n\n",
				view.AttemptID, view.TrialID, view.AttemptNumber, view.State, view.TrialState, view.Current)
		}
		return nil
	case "show":
		detail, err := store.ShowAttempt(attemptID)
		if err != nil {
			return err
		}
		if jsonOutput {
			data, err := experiment.MarshalJSON(detail)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		fmt.Fprintf(env.Stdout, "Attempt: %s\nTrial: %s\nAttempt number: %d\nState: %s\nTrial state: %s\nCurrent: %t\nPair: %s\nAdmission hash: %s\nTrial plan hash: %s\nAdmitted at: %s\nUpdated at: %s\nEvents: %d\n",
			detail.Attempt.AttemptID, detail.Attempt.TrialID, detail.Attempt.AttemptNumber,
			detail.Attempt.State, detail.Attempt.TrialState, detail.Attempt.Current,
			detail.Attempt.PairID, detail.Attempt.AdmissionHash, detail.Attempt.TrialPlanHash,
			detail.Attempt.AdmittedAt.Format("2006-01-02T15:04:05Z07:00"), detail.Attempt.UpdatedAt.Format("2006-01-02T15:04:05Z07:00"),
			len(detail.Events))
		return nil
	case "verify":
		attempt, verification, err := store.VerifyAttempt(attemptID)
		if err != nil {
			return err
		}
		view := map[string]any{"attempt": attempt, "verification": verification}
		if jsonOutput {
			data, err := experiment.MarshalJSON(view)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		fmt.Fprintf(env.Stdout, "Execution store valid: %t\nExperiment: %s\nAttempt: %s\nStore: %s\nGate: %s\nFencing generation: %d\nAttempts: %d\nTrials: %d\nEvents: %d\nInventory entries: %d\n",
			verification.Valid, verification.ExperimentID, attemptID, verification.StoreID, verification.GateStatus,
			verification.FencingGeneration, verification.AttemptCount, verification.TrialCount,
			verification.EventCount, verification.InventoryEntries)
		return nil
	case "recover":
		if attemptID != "" {
			// Validate attempt presence strictly and read-only before any
			// recovery mutation; an unknown or malformed ID never mutates.
			if _, err := store.ShowAttempt(attemptID); err != nil {
				return err
			}
		}
		result, recoverErr := store.Recover()
		if result == nil {
			if recoverErr == nil {
				return errors.New("execution recovery returned no result")
			}
			return recoverErr
		}
		if jsonOutput {
			data, err := experiment.MarshalJSON(result)
			if err != nil {
				return err
			}
			if _, err := env.Stdout.Write(data); err != nil {
				return err
			}
		} else {
			fmt.Fprintf(env.Stdout, "Recovery outcome: %s\nExperiment: %s\nMutated: %t\nGate: %s\nFencing generation: %d\n",
				result.Outcome, result.ExperimentID, result.Mutated, result.GateStatus, result.FencingGeneration)
			if result.Detail != "" {
				fmt.Fprintf(env.Stdout, "Detail: %s\n", result.Detail)
			}
		}
		if recoverErr != nil {
			return recoverErr
		}
		return nil
	}
	return usagef("unknown attempt subcommand %q", subcommand)
}
