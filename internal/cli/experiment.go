package cli

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/apex-skillbench/apex-skillbench/internal/core"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment"
	"github.com/apex-skillbench/apex-skillbench/internal/experiment/orchestrator"
)

const (
	experimentUsage         = "apex experiment <init|validate|inspect|orchestration|attempt> ..."
	experimentInitUsage     = "apex experiment init [experiment-yaml-path]"
	experimentValidateUsage = "apex experiment validate <experiment-yaml-path> [--json]"
	experimentInspectUsage  = "apex experiment inspect <experiment-id|experiment-json-path|experiment-yaml-path> [--json]"
)

func experimentCommand() Command {
	return Command{
		Name:    "experiment",
		Summary: "Create, validate, and inspect reproducible experiment plans",
		Usage:   experimentUsage,
		Run: func(ctx context.Context, env Env, args []string) error {
			if len(args) == 0 {
				return usagef("experiment requires a subcommand: init, validate, inspect, orchestration or attempt\nUsage: %s", experimentUsage)
			}
			switch args[0] {
			case "orchestration":
				return runExperimentOrchestration(env, args[1:])
			case "attempt":
				return runExperimentAttempt(env, args[1:])
			case "init":
				return runExperimentInit(env, args[1:])
			case "validate":
				return runExperimentValidate(env, args[1:])
			case "inspect":
				return runExperimentInspect(env, args[1:])
			case "help", "-h", "--help":
				fmt.Fprintf(env.Stdout, "Usage: %s\n", experimentUsage)
				return nil
			default:
				return usagef("unknown experiment subcommand %q\nUsage: %s", args[0], experimentUsage)
			}
		},
	}
}

func runExperimentOrchestration(env Env, args []string) error {
	if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
		fmt.Fprintln(env.Stdout, "Usage: apex experiment orchestration <init|validate|inspect|status|recover|cancel> <experiment-id> [--json]")
		return nil
	}
	if len(args) == 0 {
		return usagef("orchestration requires a subcommand: init, validate, inspect, status, recover or cancel")
	}
	jsonOutput := false
	positionals := make([]string, 0, 2)
	for _, arg := range args[1:] {
		switch arg {
		case "--json":
			jsonOutput = true
		case "--help", "-h":
			fmt.Fprintln(env.Stdout, "Usage: apex experiment orchestration <init|validate|inspect|status|recover|cancel> <experiment-id> [--json]")
			return nil
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown orchestration flag: %s", arg)
			}
			positionals = append(positionals, arg)
		}
	}
	if len(positionals) == 0 {
		return usagef("missing experiment ID")
	}
	if len(positionals) != 1 {
		return usagef("expected exactly one experiment ID")
	}
	apexDir := filepath.Join(env.WorkDir, ".apex")
	experimentID := positionals[0]
	switch args[0] {
	case "init":
		manifest, err := orchestrator.Initialize(orchestrator.InitializeOptions{ApexDir: apexDir, ExperimentID: experimentID})
		if err != nil {
			return err
		}
		if jsonOutput {
			data, err := experiment.MarshalJSON(manifest)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		fmt.Fprintf(env.Stdout, "Orchestration initialized: %s\nExperiment: %s\nStatus: %s\n", manifest.OrchestrationID, experimentID, orchestrator.StatusInitialized)
		return nil
	case "validate", "inspect", "status":
		manifest, state, events, err := orchestrator.Inspect(apexDir, experimentID)
		if err != nil {
			return err
		}
		if jsonOutput {
			view := map[string]any{"manifest": manifest, "state": state, "events": events}
			data, err := experiment.MarshalJSON(view)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		fmt.Fprintf(env.Stdout, "Orchestration: %s\nExperiment: %s\nStatus: %s\nEvents: %d\n", manifest.OrchestrationID, experimentID, state.Status, len(events))
		return nil
	case "recover":
		if err := orchestrator.Recover(apexDir, experimentID); err != nil {
			return err
		}
		manifest, state, events, err := orchestrator.Inspect(apexDir, experimentID)
		if err != nil {
			return err
		}
		if jsonOutput {
			view := map[string]any{"manifest": manifest, "state": state, "events": events}
			data, err := experiment.MarshalJSON(view)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		fmt.Fprintf(env.Stdout, "Orchestration recovery complete: %s\n", experimentID)
		return nil
	case "cancel":
		intent, err := orchestrator.Cancellation(apexDir, experimentID)
		if err != nil {
			return err
		}
		if jsonOutput {
			data, err := experiment.MarshalJSON(intent)
			if err != nil {
				return err
			}
			_, err = env.Stdout.Write(data)
			return err
		}
		fmt.Fprintf(env.Stdout, "Cancellation intent recorded: %s\n", intent.RequestID)
		return nil
	default:
		return usagef("unknown orchestration subcommand: %s", args[0])
	}
}

func runExperimentInit(env Env, args []string) error {
	if len(args) > 1 {
		return usagef("experiment init takes at most one path")
	}
	path := "experiments/experiment.yaml"
	positionals := make([]string, 0, 1)
	for _, arg := range args {
		if arg == "--help" || arg == "-h" {
			fmt.Fprintf(env.Stdout, "Usage: %s\n", experimentInitUsage)
			return nil
		}
		if strings.HasPrefix(arg, "-") {
			return usagef("unknown flag %q", arg)
		}
		positionals = append(positionals, arg)
	}
	if len(positionals) == 1 {
		path = positionals[0]
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(env.WorkDir, path)
	}
	dir := filepath.Dir(path)
	if err := experiment.EnsureNoSymlinkComponents(dir); err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot create experiment template directory", Err: err}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot create experiment template directory", Err: err}
	}
	if err := experiment.EnsureNoSymlinkComponents(dir); err != nil {
		return &core.Error{Code: core.CodeIO, Message: "cannot create experiment template directory", Err: err}
	}
	if err := experiment.WriteNewFileStrict(path, []byte(experimentTemplate()), 0o644); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return &core.Error{Code: core.CodeExists, Message: "refusing to overwrite existing experiment template", Err: fmt.Errorf("%s already exists", path)}
		}
		return &core.Error{Code: core.CodeIO, Message: "cannot write experiment template", Err: err}
	}
	fmt.Fprintf(env.Stdout, "Created experiment template: %s\n", path)
	return nil
}

func runExperimentValidate(env Env, args []string) error {
	path := ""
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			if jsonOutput {
				return usagef("duplicate flag %q", arg)
			}
			jsonOutput = true
		case "--help", "-h":
			fmt.Fprintf(env.Stdout, "Usage: %s\n", experimentValidateUsage)
			return nil
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown flag %q", arg)
			}
			if path != "" {
				return usagef("expected exactly one experiment YAML path")
			}
			path = arg
		}
	}
	if path == "" {
		return usagef("missing experiment YAML path\nUsage: %s", experimentValidateUsage)
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(env.WorkDir, path)
	}
	data, err := readStrictCLIFile(path, experiment.MaxExperimentYAMLBytes)
	if err != nil {
		return err
	}
	e, err := experiment.ParseYAML(data)
	if err != nil {
		return &core.Error{Code: core.CodeConfig, Message: "experiment YAML is invalid", Err: err}
	}
	if err := experiment.Validate(e); err != nil {
		return &core.Error{Code: core.CodeConfig, Message: "experiment definition is invalid", Err: err}
	}
	if err := e.FillFingerprints(); err != nil {
		return &core.Error{Code: core.CodeInternal, Message: "cannot fingerprint experiment", Err: err}
	}
	set, pairs, err := experiment.Expand(e)
	if err != nil {
		return &core.Error{Code: core.CodeConfig, Message: "cannot plan experiment", Err: err}
	}
	for _, pair := range pairs {
		if !pair.Valid || pair.State != experiment.PairValidated {
			return &core.Error{Code: core.CodeConfig, Message: "experiment contains invalid pairs", Err: fmt.Errorf("pair %s: %s", pair.PairID, pair.Reason)}
		}
	}
	report := map[string]any{"status": "valid", "experiment_id": e.ID, "trial_count": len(set.Trials), "pair_count": len(pairs), "manifest_hash": e.ManifestHash, "plan_hash": set.PlanHash}
	if jsonOutput {
		data, err := experiment.MarshalJSON(report)
		if err != nil {
			return err
		}
		if _, err := env.Stdout.Write(data); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot write output", Err: err}
		}
		return nil
	}
	fmt.Fprintf(env.Stdout, "Experiment: %s\nStatus: valid\nTrials: %d\nPairs: %d\nManifest hash: %s\nPlan hash: %s\n", e.ID, len(set.Trials), len(pairs), e.ManifestHash, set.PlanHash)
	return nil
}

func runExperimentInspect(env Env, args []string) error {
	ref := ""
	jsonOutput := false
	for _, arg := range args {
		switch arg {
		case "--json":
			if jsonOutput {
				return usagef("duplicate flag %q", arg)
			}
			jsonOutput = true
		case "--help", "-h":
			fmt.Fprintf(env.Stdout, "Usage: %s\n", experimentInspectUsage)
			return nil
		default:
			if strings.HasPrefix(arg, "-") {
				return usagef("unknown flag %q", arg)
			}
			if ref != "" {
				return usagef("expected exactly one experiment ID or manifest path")
			}
			ref = arg
		}
	}
	if ref == "" {
		return usagef("missing experiment ID or manifest path\nUsage: %s", experimentInspectUsage)
	}
	apexDir := filepath.Join(env.WorkDir, ".apex")
	var e *experiment.Experiment
	var state *experiment.ExperimentState
	var plans *experiment.TrialPlanSet
	var err error
	ext := strings.ToLower(filepath.Ext(ref))
	if ext == ".json" || ext == ".yaml" || ext == ".yml" {
		path := ref
		if !filepath.IsAbs(path) {
			path = filepath.Join(env.WorkDir, path)
		}
		limit := int64(experiment.MaxExperimentJSONBytes)
		if ext == ".yaml" || ext == ".yml" {
			limit = experiment.MaxExperimentYAMLBytes
		}
		data, readErr := readStrictCLIFile(path, limit)
		if readErr != nil {
			return readErr
		}
		if ext == ".json" {
			e = &experiment.Experiment{}
			if err := experiment.DecodeStrictJSON(data, e); err != nil {
				return &core.Error{Code: core.CodeConfig, Message: "cannot decode experiment manifest", Err: err}
			}
			if err := experiment.ValidatePersistedManifest(e); err != nil {
				return &core.Error{Code: core.CodeConfig, Message: "persisted experiment manifest is invalid", Err: err}
			}
		} else {
			e, err = experiment.ParseYAML(data)
			if err != nil {
				return &core.Error{Code: core.CodeConfig, Message: "cannot decode experiment YAML", Err: err}
			}
			if err := experiment.Validate(e); err != nil {
				return &core.Error{Code: core.CodeConfig, Message: "experiment manifest is invalid", Err: err}
			}
			if err := e.FillFingerprints(); err != nil {
				return err
			}
		}
		plans, _, err = experiment.Expand(e)
		if err != nil {
			return err
		}
	} else {
		if err := experiment.ValidateIdentifier(ref); err != nil {
			return usagef("invalid experiment ID: %v", err)
		}
		e, state, plans, err = experiment.Inspect(apexDir, ref)
		if err != nil {
			if errors.Is(err, experiment.ErrNotFound) {
				return &core.Error{Code: core.CodeConfig, Message: "experiment not found", Err: err}
			}
			return err
		}
	}
	if jsonOutput {
		view := map[string]any{"experiment": e}
		if state != nil {
			view["state"] = state
		}
		if plans != nil {
			view["trial_plan"] = plans
		}
		data, err := experiment.MarshalJSON(view)
		if err != nil {
			return err
		}
		if _, err := env.Stdout.Write(data); err != nil {
			return &core.Error{Code: core.CodeIO, Message: "cannot write output", Err: err}
		}
		return nil
	}
	fmt.Fprintf(env.Stdout, "Experiment: %s\nName: %s\nSchema: %d\nStatus: %s\nManifest hash: %s\n", e.ID, e.Name, e.SchemaVersion, statusOrDraft(state), e.ManifestHash)
	if plans != nil {
		fmt.Fprintf(env.Stdout, "Trials: %d\nPlan hash: %s\n", len(plans.Trials), plans.PlanHash)
	}
	return nil
}

func readStrictCLIFile(path string, limit int64) ([]byte, error) {
	data, err := experiment.ReadBoundedRegularFile(path, limit)
	if err == nil {
		return data, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, &core.Error{Code: core.CodeIO, Message: "cannot read experiment file", Err: err}
	}
	if errors.Is(err, experiment.ErrCorrupt) || errors.Is(err, fs.ErrInvalid) {
		return nil, &core.Error{Code: core.CodeConfig, Message: "experiment file is invalid or exceeds size limit", Err: err}
	}
	return nil, &core.Error{Code: core.CodeIO, Message: "cannot read experiment file", Err: err}
}

func statusOrDraft(state *experiment.ExperimentState) string {
	if state == nil {
		return "draft"
	}
	return string(state.Status)
}

func experimentTemplate() string {
	return `schema_version: 1
id: experiment-example
name: Example experiment
description: Planning-only example. Replace placeholder hashes before validation.
benchmark:
  suite_id: agent-fix
  suite_version: "1.0.0"
  suite_hash: REPLACE_WITH_64_LOWERCASE_HEX
  task_id: fix-greeting
  task_definition_hash: REPLACE_WITH_64_LOWERCASE_HEX
  fixture_manifest_hash: REPLACE_WITH_64_LOWERCASE_HEX
design:
  type: paired
  repetitions: 4
  control_id: control
pairing:
  mode: paired
  key:
    - benchmark.task_id
    - benchmark.fixture_manifest_hash
    - random.seed
  match:
    - benchmark.task_id
    - benchmark.fixture_manifest_hash
    - model.requested_model
    - agent.adapter
    - environment.fingerprint
  allowed_differences:
    - condition.skill
randomization:
  algorithm: block_shuffle_v1
  algorithm_version: 1
  seed: "4f3cc65f2dd7420f9e2ce6fc8f7b6a7d"
  block_size: 2
conditions:
  - id: control
    role: control
    label: No Skill
    agent:
      adapter: opencode
      adapter_version: "2.6.7"
      profile: apex-benchmark
    model:
      provider: example-provider
      requested_model: example/model-a
      sampling_available: false
    skill:
      mode: disabled
    prompt:
      text: Fix the greeting function.
      fingerprint: 6a72c4f99ae15e23d49a5cbc73af0665d851cfb7d08cb55f033d74b1d70ecdfe
    environment:
      metadata:
        os: unknown
        arch: unknown
  - id: treatment-full
    role: treatment
    label: Full Skill
    agent:
      adapter: opencode
      adapter_version: "2.6.7"
      profile: apex-benchmark
    model:
      provider: example-provider
      requested_model: example/model-a
      sampling_available: false
    skill:
      mode: full
      source_hash: REPLACE_WITH_64_LOWERCASE_HEX
      artifact_hash: REPLACE_WITH_64_LOWERCASE_HEX
    prompt:
      text: Fix the greeting function.
      fingerprint: 6a72c4f99ae15e23d49a5cbc73af0665d851cfb7d08cb55f033d74b1d70ecdfe
    environment:
      metadata:
        os: unknown
        arch: unknown
execution:
  per_trial_timeout_seconds: 120
  experiment_timeout_seconds: 3600
  max_concurrency: 2
  continue_on_failure: true
analysis:
  primary_metric: task_success
  notes: Planning metadata only; no statistical analysis in Phase 5B.
`
}
