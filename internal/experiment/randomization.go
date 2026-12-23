package experiment

import (
	"encoding/binary"
	"fmt"
)

const RandomizationAlgorithm = "block_shuffle_v1"
const RandomizationAlgorithmVersion = 1

// shuffleV1 implements a deterministic Fisher-Yates shuffle. Each selection
// uses raw SHA-256 digest bytes from a domain-separated canonical JSON input
// and rejection sampling to avoid modulo bias. It uses no Go global random
// state and no unspecified map iteration order.
func shuffleV1(seed string, values []string) ([]string, error) {
	out := append([]string(nil), values...)
	counter := 0
	for i := len(out) - 1; i > 0; i-- {
		j, err := unbiasedIndex(seed, i+1, &counter)
		if err != nil {
			return nil, err
		}
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}

func unbiasedIndex(seed string, n int, counter *int) (int, error) {
	if n <= 1 {
		return 0, nil
	}
	limit := (^uint64(0) / uint64(n)) * uint64(n)
	for {
		index := *counter
		*counter++
		digest, err := sha256CanonicalBytes(struct {
			Algorithm string `json:"algorithm"`
			Version   int    `json:"version"`
			Seed      string `json:"seed"`
			Counter   int    `json:"counter"`
		}{RandomizationAlgorithm, RandomizationAlgorithmVersion, seed, index})
		if err != nil {
			return 0, err
		}
		value := binary.BigEndian.Uint64(digest[:8])
		if value < limit {
			return int(value % uint64(n)), nil
		}
	}
}

// ApplyRandomizationUnits randomizes indivisible units. Every trial belongs to
// exactly one unit. Pair units contain both control and treatment trial IDs.
// BlockSize is the number of consecutive randomization units per shuffle block.
func ApplyRandomizationUnits(policy RandomizationPolicy, units []RandomizationUnit) ([]string, RandomizationRecord, error) {
	if policy.Algorithm != RandomizationAlgorithm || policy.AlgorithmVersion != RandomizationAlgorithmVersion {
		return nil, RandomizationRecord{}, fmt.Errorf("unsupported randomization algorithm %q version %d", policy.Algorithm, policy.AlgorithmVersion)
	}
	if policy.Seed == nil || *policy.Seed == "" {
		return nil, RandomizationRecord{}, fmt.Errorf("randomization seed is required")
	}
	if err := validateSeed(policy.Seed); err != nil {
		return nil, RandomizationRecord{}, err
	}
	if len(units) == 0 {
		return nil, RandomizationRecord{}, fmt.Errorf("randomization units are required")
	}
	if policy.BlockSize < 1 {
		return nil, RandomizationRecord{}, fmt.Errorf("randomization block size must be at least 1")
	}

	seed := *policy.Seed
	originalUnits := make([]string, 0, len(units))
	unitMembers := make(map[string][]string, len(units))
	seenTrials := make(map[string]bool)
	unitType := ""
	for i := range units {
		if units[i].UnitID == "" {
			return nil, RandomizationRecord{}, fmt.Errorf("randomization unit %d has no ID", i)
		}
		if _, exists := unitMembers[units[i].UnitID]; exists {
			return nil, RandomizationRecord{}, fmt.Errorf("duplicate randomization unit ID %q", units[i].UnitID)
		}
		if len(units[i].TrialIDs) == 0 {
			return nil, RandomizationRecord{}, fmt.Errorf("randomization unit %q has no trials", units[i].UnitID)
		}
		unitTypeCandidate := units[i].Type
		if unitTypeCandidate == "" {
			unitTypeCandidate = "trial"
		}
		switch unitTypeCandidate {
		case "trial":
			if len(units[i].TrialIDs) != 1 {
				return nil, RandomizationRecord{}, fmt.Errorf("trial randomization unit %q must contain exactly one trial", units[i].UnitID)
			}
		case "pair":
			if len(units[i].TrialIDs) != 2 {
				return nil, RandomizationRecord{}, fmt.Errorf("pair randomization unit %q must contain exactly two trials", units[i].UnitID)
			}
		default:
			return nil, RandomizationRecord{}, fmt.Errorf("unsupported randomization unit type %q", unitTypeCandidate)
		}
		if unitType == "" {
			unitType = unitTypeCandidate
		} else if unitType != unitTypeCandidate {
			return nil, RandomizationRecord{}, fmt.Errorf("randomization units mix unit types %q and %q", unitType, unitTypeCandidate)
		}
		for _, trialID := range units[i].TrialIDs {
			if trialID == "" {
				return nil, RandomizationRecord{}, fmt.Errorf("randomization unit %q contains an empty trial ID", units[i].UnitID)
			}
			if seenTrials[trialID] {
				return nil, RandomizationRecord{}, fmt.Errorf("trial ID %q appears in more than one randomization unit", trialID)
			}
			seenTrials[trialID] = true
		}
		originalUnits = append(originalUnits, units[i].UnitID)
		unitMembers[units[i].UnitID] = append([]string(nil), units[i].TrialIDs...)
	}

	randomizedUnits := make([]string, 0, len(originalUnits))
	blocks := make([]RandomizationBlock, 0, (len(originalUnits)+policy.BlockSize-1)/policy.BlockSize)
	for start, blockIndex := 0, 0; start < len(originalUnits); start, blockIndex = start+policy.BlockSize, blockIndex+1 {
		end := start + policy.BlockSize
		if end > len(originalUnits) {
			end = len(originalUnits)
		}
		blockSeed := fmt.Sprintf("seed=%s:block=%d", seed, blockIndex)
		shuffled, err := shuffleV1(blockSeed, originalUnits[start:end])
		if err != nil {
			return nil, RandomizationRecord{}, err
		}
		randomizedUnits = append(randomizedUnits, shuffled...)
		blocks = append(blocks, RandomizationBlock{
			Block:               blockIndex,
			OriginalUnitOrder:   append([]string(nil), originalUnits[start:end]...),
			RandomizedUnitOrder: append([]string(nil), shuffled...),
		})
	}

	originalTrials := make([]string, 0)
	for i := range units {
		originalTrials = append(originalTrials, units[i].TrialIDs...)
	}
	randomizedTrials := make([]string, 0, len(originalTrials))
	for _, unitID := range randomizedUnits {
		randomizedTrials = append(randomizedTrials, unitMembers[unitID]...)
	}

	record := RandomizationRecord{
		Algorithm:                policy.Algorithm,
		AlgorithmVersion:         policy.AlgorithmVersion,
		Seed:                     seed,
		SeedAvailable:            true,
		BlockSize:                policy.BlockSize,
		UnitType:                 unitType,
		OriginalTrialOrder:       originalTrials,
		RandomizedExecutionOrder: randomizedTrials,
		OriginalUnitOrder:        originalUnits,
		RandomizedUnitOrder:      randomizedUnits,
		Blocks:                   blocks,
	}
	return randomizedTrials, record, nil
}

// ApplyRandomization preserves the existing one-unit API for unpaired unit
// planning while the main experiment planner uses ApplyRandomizationUnits.
func ApplyRandomization(plan []string, policy RandomizationPolicy) ([]string, RandomizationRecord, error) {
	units := make([]RandomizationUnit, 0, len(plan))
	for _, trialID := range plan {
		units = append(units, RandomizationUnit{UnitID: trialID, Type: "trial", TrialIDs: []string{trialID}})
	}
	return ApplyRandomizationUnits(policy, units)
}
