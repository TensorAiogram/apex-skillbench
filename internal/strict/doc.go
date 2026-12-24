// Package strict contains pure, unprivileged foundations for Phase 5C.2B
// strict isolation.
//
// The package deliberately performs no process launch, filesystem access,
// namespace, cgroup, systemd, privilege or network operation. It models
// canonical lifecycle transitions, authority ownership, capability claims,
// deterministic unit identity, resource policy validation, snapshot evidence,
// legacy store migration planning and strict/development surface authorization.
//
// Passing these validations proves only local data consistency. It does not
// prove runtime isolation, host support, signature authenticity or that a
// privileged owner exists. Strict execution remains blocked until the
// privileged ownership gaps described in the canonical specification are
// established and verified natively.
package strict

const (
	// PhaseName is the canonical phase identifier for these foundations.
	PhaseName = "5C.2B"
)
