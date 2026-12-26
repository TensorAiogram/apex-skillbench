package linux

import "errors"

type EnforcementClass string

const (
	SupportedInPrinciple       EnforcementClass = "SUPPORTED_IN_PRINCIPLE"
	RequiresTargetVerification EnforcementClass = "REQUIRES_TARGET_VERIFICATION"
	NotEnforcedByProposal      EnforcementClass = "NOT_ENFORCED_BY_PROPOSED_MECHANISM"
	UnsupportedOrInsufficient  EnforcementClass = "UNSUPPORTED_OR_INSUFFICIENT"
)

type ResourceLimit struct {
	Name           string
	Primitive      string
	Hard           bool
	Owner          string
	EffectiveValue string
	Class          EnforcementClass
	Failure        string
}

func ResourceMatrix() []ResourceLimit {
	return []ResourceLimit{
		{"CPU", "cgroup cpu.max / systemd CPUQuota=", true, "Supervisor/Broker", "approved policy", RequiresTargetVerification, "timeout/throttle/quarantine"},
		{"Memory", "cgroup memory.max", true, "Supervisor/Broker", "approved policy", RequiresTargetVerification, "OOM/fail/quarantine"},
		{"Swap", "cgroup memory.swap.max=0", true, "Supervisor/Broker", "0", RequiresTargetVerification, "deny/kill/quarantine"},
		{"Tasks", "cgroup pids.max", true, "Supervisor/Broker", "approved policy", SupportedInPrinciple, "fork denied/quarantine"},
		{"FileDescriptors", "RLIMIT_NOFILE + systemd LimitNOFILE", true, "Supervisor/Broker", "approved policy", SupportedInPrinciple, "open denied/terminal"},
		{"Disk", "filesystem quota", true, "Storage Owner", "approved policy", RequiresTargetVerification, "write denied/quarantine"},
		{"PerFile", "Collector/application quota", true, "Collector", "approved policy", NotEnforcedByProposal, "reject/quarantine"},
		{"I/O", "cgroup io.max", true, "Supervisor/Broker", "approved policy", RequiresTargetVerification, "throttle/terminal"},
		{"WallTime", "systemd RuntimeMaxSec + Supervisor timer", true, "Supervisor", "approved policy", RequiresTargetVerification, "timeout/stop/quiescence"},
		{"Output", "output writer + storage quota", true, "Collector/Publisher", "approved policy", NotEnforcedByProposal, "reject/truncate/quarantine"},
		{"IPC", "protocol frame/rate limits", true, "Broker", "approved policy", RequiresTargetVerification, "deny no effect"},
	}
}

func ValidateResourceLimit(r ResourceLimit) error {
	if r.Name == "" || r.Primitive == "" || r.Owner == "" || r.EffectiveValue == "" {
		return errors.New("missing resource limit identity")
	}
	if r.Class == UnsupportedOrInsufficient {
		return errors.New("resource limit unsupported")
	}
	return nil
}
