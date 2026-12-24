package strict

import (
	"errors"
	"fmt"
	"strings"
)

const (
	PhaseWorkload  = "workload"
	PhaseEvaluator = "evaluator"

	unitPrefix    = "apex-agent-"
	slicePrefix   = "apex-attempt-"
	serviceSuffix = ".service"
	sliceSuffix   = ".slice"
)

// UnitIdentity is the deterministic identity of one workload or evaluator
// service instance. Unit names contain only fixed lowercase hex IDs and closed
// phase suffixes; no caller-supplied unit name or systemd property is accepted.
type UnitIdentity struct {
	AttemptNonce      string `json:"attempt_nonce"`
	Phase             string `json:"phase"`
	SlotID            string `json:"slot_id"`
	BootID            string `json:"boot_id"`
	FencingGeneration uint64 `json:"fencing_generation"`
}

// ValidateAttemptID checks the canonical safe attempt identifier grammar used
// by evidence, capability and planner records.
func ValidateAttemptID(id string) error {
	if !isSafeID(id, 8, 128) {
		return errors.New("attempt id must be a safe 8..128 character identifier")
	}
	return nil
}

// ValidateAttemptNonce checks the canonical lowercase-hex nonce grammar.
func ValidateAttemptNonce(nonce string) error {
	if !isLowerHex(nonce, 16, 64) {
		return errors.New("attempt nonce must be 16..64 lowercase hexadecimal characters")
	}
	return nil
}

// ValidateInvocationID checks the canonical lowercase-hex invocation id
// grammar accepted by quiescence expectations and evidence.
func ValidateInvocationID(id string) error {
	if !isLowerHex(id, 16, 128) {
		return errors.New("invocation id must be 16..128 lowercase hexadecimal characters")
	}
	return nil
}

// ValidatePhase checks the closed phase set.
func ValidatePhase(phase string) error {
	switch phase {
	case PhaseWorkload, PhaseEvaluator:
		return nil
	default:
		return fmt.Errorf("unknown phase %q", phase)
	}
}

// ValidateSlotID checks the permanent slot identity grammar apex-wl-N.
func ValidateSlotID(slot string) error {
	const p = "apex-wl-"
	if !strings.HasPrefix(slot, p) {
		return errors.New("slot id must have form apex-wl-N")
	}
	n := slot[len(p):]
	if n == "" || len(n) > 6 || n[0] < '1' || n[0] > '9' {
		return errors.New("slot id must have form apex-wl-N with a positive decimal number without leading zero")
	}
	for i := 1; i < len(n); i++ {
		if n[i] < '0' || n[i] > '9' {
			return errors.New("slot id must have form apex-wl-N")
		}
	}
	return nil
}

// ValidateBootID checks a canonical lowercase boot UUID.
func ValidateBootID(bootID string) error {
	if len(bootID) != 36 {
		return errors.New("boot id must be a canonical UUID")
	}
	for i := 0; i < len(bootID); i++ {
		c := bootID[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return errors.New("boot id must be a canonical UUID")
			}
		default:
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
				return errors.New("boot id must be a lowercase canonical UUID")
			}
		}
	}
	return nil
}

// Validate checks every field of the identity.
func (u UnitIdentity) Validate() error {
	if err := ValidateAttemptNonce(u.AttemptNonce); err != nil {
		return fmt.Errorf("strict: unit identity: %w", err)
	}
	if err := ValidatePhase(u.Phase); err != nil {
		return fmt.Errorf("strict: unit identity: %w", err)
	}
	if err := ValidateSlotID(u.SlotID); err != nil {
		return fmt.Errorf("strict: unit identity: %w", err)
	}
	if err := ValidateBootID(u.BootID); err != nil {
		return fmt.Errorf("strict: unit identity: %w", err)
	}
	if u.FencingGeneration == 0 {
		return errors.New("strict: unit identity: fencing generation must be positive")
	}
	return nil
}

// SliceName returns the deterministic attempt slice name.
func (u UnitIdentity) SliceName() (string, error) {
	if err := ValidateAttemptNonce(u.AttemptNonce); err != nil {
		return "", err
	}
	return slicePrefix + u.AttemptNonce + sliceSuffix, nil
}

// ServiceName returns the deterministic service name for the phase.
func (u UnitIdentity) ServiceName() (string, error) {
	if err := ValidateAttemptNonce(u.AttemptNonce); err != nil {
		return "", err
	}
	if err := ValidatePhase(u.Phase); err != nil {
		return "", err
	}
	return unitPrefix + u.AttemptNonce + "-" + u.Phase + serviceSuffix, nil
}

// ExpectedCgroupPath returns the exact cgroup v2 path implied by the name
// grammar. This is an identity binding, not evidence that the path exists.
func (u UnitIdentity) ExpectedCgroupPath() (string, error) {
	slice, err := u.SliceName()
	if err != nil {
		return "", err
	}
	service, err := u.ServiceName()
	if err != nil {
		return "", err
	}
	return "/sys/fs/cgroup/" + slice + "/" + service, nil
}

// Equal compares every identity field including slot, boot and fencing state.
func (u UnitIdentity) Equal(other UnitIdentity) bool {
	return u == other
}

// ParseServiceUnitName parses only the deterministic service name grammar.
// Slot, boot and fencing identity are not encoded in a unit name and must be
// matched separately.
func ParseServiceUnitName(name string) (nonce, phase string, err error) {
	if !strings.HasPrefix(name, unitPrefix) || !strings.HasSuffix(name, serviceSuffix) {
		return "", "", errors.New("strict: not a deterministic apex-agent service unit name")
	}
	body := strings.TrimSuffix(strings.TrimPrefix(name, unitPrefix), serviceSuffix)
	for _, p := range []string{PhaseWorkload, PhaseEvaluator} {
		suffix := "-" + p
		if strings.HasSuffix(body, suffix) {
			nonce = strings.TrimSuffix(body, suffix)
			phase = p
			if err := ValidateAttemptNonce(nonce); err != nil {
				return "", "", fmt.Errorf("strict: invalid service unit name: %w", err)
			}
			return nonce, phase, nil
		}
	}
	return "", "", errors.New("strict: service unit name phase must be workload or evaluator")
}

// ParseSliceUnitName parses only the deterministic slice name grammar.
func ParseSliceUnitName(name string) (nonce string, err error) {
	if !strings.HasPrefix(name, slicePrefix) || !strings.HasSuffix(name, sliceSuffix) {
		return "", errors.New("strict: not a deterministic apex-attempt slice name")
	}
	nonce = strings.TrimSuffix(strings.TrimPrefix(name, slicePrefix), sliceSuffix)
	if err := ValidateAttemptNonce(nonce); err != nil {
		return "", fmt.Errorf("strict: invalid slice name: %w", err)
	}
	return nonce, nil
}
