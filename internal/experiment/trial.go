package experiment

import "fmt"

func Expand(e *Experiment) (*TrialPlanSet, []PlannedPair, error) {
	set, err := expandTrialPlans(e)
	if err != nil {
		return nil, nil, err
	}
	var pairs []PlannedPair
	if e.Design.Type == DesignPaired {
		pairs, err = buildPairsFromCanonicalSet(e, set)
		if err != nil {
			return nil, nil, err
		}
	}
	return set, pairs, nil
}

// expandTrialPlans validates e, fills its derived fingerprints, and computes
// the canonical trial plan set. It deliberately does not build pairs so that
// public pairing APIs can verify supplied plans against the canonical expansion
// without circular recursion through BuildPairs.
func expandTrialPlans(e *Experiment) (*TrialPlanSet, error) {
	if err := Validate(e); err != nil {
		return nil, err
	}
	if err := e.FillFingerprints(); err != nil {
		return nil, err
	}

	plans := make([]TrialPlan, 0, len(e.Conditions)*e.Design.Repetitions)
	units := make([]RandomizationUnit, 0)

	if e.Design.Type == DesignPaired {
		control := findCondition(e, e.Design.ControlID)
		if control == nil || control.Role != RoleControl {
			return nil, fmt.Errorf("paired control condition is invalid")
		}
		var treatment *Condition
		for i := range e.Conditions {
			if e.Conditions[i].Role == RoleTreatment {
				if treatment != nil {
					return nil, fmt.Errorf("paired designs require exactly one treatment condition")
				}
				treatment = &e.Conditions[i]
			}
		}
		if treatment == nil {
			return nil, fmt.Errorf("paired treatment condition is missing")
		}
		for repetition := 1; repetition <= e.Design.Repetitions; repetition++ {
			unitIndex := repetition - 1
			block := unitIndex / e.Randomization.BlockSize
			pairID, pairKey, err := pairIdentity(e, repetition)
			if err != nil {
				return nil, err
			}
			unitTrialIDs := make([]string, 0, 2)
			for _, condition := range []*Condition{control, treatment} {
				condFingerprint, err := ConditionFingerprint(*condition)
				if err != nil {
					return nil, err
				}
				trialID, err := StableID("trial", e.ID, pairID, condition.ID, condFingerprint)
				if err != nil {
					return nil, err
				}
				seed := fmt.Sprintf("%s:pair:%04d", *e.Randomization.Seed, repetition)
				unitTrialIDs = append(unitTrialIDs, trialID)
				plans = append(plans, TrialPlan{
					SchemaVersion:        TrialPlanSchemaVersion,
					TrialID:              trialID,
					ExperimentID:         e.ID,
					ExperimentHash:       e.ManifestHash,
					ConditionID:          condition.ID,
					PairID:               pairID,
					PairKey:              pairKey,
					Repetition:           repetition,
					Block:                block,
					Seed:                 seed,
					ConditionFingerprint: condFingerprint,
					Benchmark:            e.Benchmark,
				})
			}
			units = append(units, RandomizationUnit{UnitID: pairID, Type: "pair", TrialIDs: unitTrialIDs})
		}
	} else {
		for repetition := 1; repetition <= e.Design.Repetitions; repetition++ {
			for i := range e.Conditions {
				condition := e.Conditions[i]
				condFingerprint, err := ConditionFingerprint(condition)
				if err != nil {
					return nil, err
				}
				unitIndex := len(units)
				trialID, err := StableID("trial", e.ID, condition.ID, fmt.Sprintf("%04d", repetition), condFingerprint)
				if err != nil {
					return nil, err
				}
				seed := fmt.Sprintf("%s:trial:%04d", *e.Randomization.Seed, unitIndex)
				plans = append(plans, TrialPlan{
					SchemaVersion:        TrialPlanSchemaVersion,
					TrialID:              trialID,
					ExperimentID:         e.ID,
					ExperimentHash:       e.ManifestHash,
					ConditionID:          condition.ID,
					Repetition:           repetition,
					Block:                unitIndex / e.Randomization.BlockSize,
					Seed:                 seed,
					ConditionFingerprint: condFingerprint,
					Benchmark:            e.Benchmark,
				})
				units = append(units, RandomizationUnit{UnitID: trialID, Type: "trial", TrialIDs: []string{trialID}})
			}
		}
	}

	for i := range plans {
		plans[i].OriginalOrder = i
	}

	executionIDs, randomRecord, err := ApplyRandomizationUnits(e.Randomization, units)
	if err != nil {
		return nil, err
	}
	position := make(map[string]int, len(executionIDs))
	for i, id := range executionIDs {
		if _, duplicate := position[id]; duplicate {
			return nil, fmt.Errorf("randomized execution order contains duplicate trial ID")
		}
		position[id] = i
	}
	if len(position) != len(plans) {
		return nil, fmt.Errorf("randomized execution order does not cover all trials")
	}
	for i := range plans {
		planned, ok := position[plans[i].TrialID]
		if !ok {
			return nil, fmt.Errorf("trial %q missing from randomized execution order", plans[i].TrialID)
		}
		plans[i].PlannedOrder = planned
		fingerprint, err := SHA256Canonical(plans[i])
		if err != nil {
			return nil, err
		}
		plans[i].PlanFingerprint = fingerprint
	}

	sortTrialsByOriginal(plans)
	planHash, err := SHA256Canonical(plans)
	if err != nil {
		return nil, err
	}
	return &TrialPlanSet{
		SchemaVersion:  TrialPlanSchemaVersion,
		ExperimentID:   e.ID,
		ExperimentHash: e.ManifestHash,
		Randomization:  randomRecord,
		Trials:         plans,
		PlanHash:       planHash,
	}, nil
}

func sortTrialsByOriginal(plans []TrialPlan) {
	for i := 1; i < len(plans); i++ {
		for j := i; j > 0 && plans[j].OriginalOrder < plans[j-1].OriginalOrder; j-- {
			plans[j], plans[j-1] = plans[j-1], plans[j]
		}
	}
}
