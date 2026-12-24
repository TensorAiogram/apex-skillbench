package strict

import (
	"strings"
	"testing"
)

func TestUnitIdentityDeterministicGrammar(t *testing.T) {
	u := testUnit(t)
	service, err := u.ServiceName()
	if err != nil {
		t.Fatal(err)
	}
	if service != "apex-agent-0123456789abcdef0123456789abcdef-workload.service" {
		t.Fatalf("unexpected service name %q", service)
	}
	slice, err := u.SliceName()
	if err != nil {
		t.Fatal(err)
	}
	if slice != "apex-attempt-0123456789abcdef0123456789abcdef.slice" {
		t.Fatalf("unexpected slice name %q", slice)
	}
	cg, err := u.ExpectedCgroupPath()
	if err != nil {
		t.Fatal(err)
	}
	if cg != "/sys/fs/cgroup/"+slice+"/"+service {
		t.Fatalf("unexpected cgroup path %q", cg)
	}
	n, p, err := ParseServiceUnitName(service)
	if err != nil || n != u.AttemptNonce || p != PhaseWorkload {
		t.Fatalf("parse service failed: %q %q %v", n, p, err)
	}
	n2, err := ParseSliceUnitName(slice)
	if err != nil || n2 != u.AttemptNonce {
		t.Fatalf("parse slice failed: %q %v", n2, err)
	}
	ev := u
	ev.Phase = PhaseEvaluator
	es, err := ev.ServiceName()
	if err != nil {
		t.Fatal(err)
	}
	if _, p, err := ParseServiceUnitName(es); err != nil || p != PhaseEvaluator {
		t.Fatalf("parse evaluator service failed: %q %v", p, err)
	}
}

func TestUnitIdentityRejectsInvalidValues(t *testing.T) {
	base := testUnit(t)
	mutations := map[string]func(*UnitIdentity){
		"empty nonce":       func(u *UnitIdentity) { u.AttemptNonce = "" },
		"short nonce":       func(u *UnitIdentity) { u.AttemptNonce = "abc" },
		"uppercase nonce":   func(u *UnitIdentity) { u.AttemptNonce = "0123456789ABCDEF0123456789abcdef" },
		"nonhex nonce":      func(u *UnitIdentity) { u.AttemptNonce = "0123456789abcdef0123456789abcdeg" },
		"bad phase":         func(u *UnitIdentity) { u.Phase = "cleanup" },
		"phase injection":   func(u *UnitIdentity) { u.Phase = "workload.service/../x" },
		"empty slot":        func(u *UnitIdentity) { u.SlotID = "" },
		"slot zero":         func(u *UnitIdentity) { u.SlotID = "apex-wl-0" },
		"slot leading zero": func(u *UnitIdentity) { u.SlotID = "apex-wl-01" },
		"slot uppercase":    func(u *UnitIdentity) { u.SlotID = "APEX-WL-1" },
		"bad boot id":       func(u *UnitIdentity) { u.BootID = "12345678-1234-1234-1234-123456789ab" },
		"uppercase boot":    func(u *UnitIdentity) { u.BootID = "12345678-1234-1234-1234-123456789ABC" },
		"zero generation":   func(u *UnitIdentity) { u.FencingGeneration = 0 },
	}
	for name, mut := range mutations {
		t.Run(name, func(t *testing.T) {
			u := base
			mut(&u)
			if err := u.Validate(); err == nil {
				t.Fatalf("expected invalid identity for %s", name)
			}
		})
	}
	for _, bad := range []string{
		"apex-agent-0123456789abcdef0123456789abcdef-workload.service\n",
		"apex-agent-0123456789abcdef0123456789abcdef-evil.service",
		"other-agent-0123456789abcdef0123456789abcdef-workload.service",
		"apex-agent-0123456789abcdef0123456789abcdef-workload",
	} {
		if _, _, err := ParseServiceUnitName(bad); err == nil {
			t.Fatalf("accepted invalid service name %q", bad)
		}
	}
	for _, bad := range []string{"apex-attempt-.slice", "apex-attempt-0123.slice", "apex-attempt-0123456789ABCDEF.slice"} {
		if _, err := ParseSliceUnitName(bad); err == nil {
			t.Fatalf("accepted invalid slice name %q", bad)
		}
	}
}

func TestIdentifierGrammarHelpers(t *testing.T) {
	validAttempts := []string{"attempt-00000001", "abc_1234", "ab.cd-e:f"}
	for _, s := range validAttempts {
		if err := ValidateAttemptID(s); err != nil {
			t.Fatalf("valid attempt id %q rejected: %v", s, err)
		}
	}
	for _, s := range []string{"", "short", "UPPER123", "has space", "bad/name", "a..b", "attempt\x00id", "attempt\nid", "attempt-é", "........", "-attempt1", "attempt1-", ".attempt1", "attempt1."} {
		if err := ValidateAttemptID(s); err == nil {
			t.Fatalf("invalid attempt id %q accepted", s)
		}
	}
	for _, s := range []string{"0123456789abcdef", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"} {
		if err := ValidateAttemptNonce(s); err != nil {
			t.Fatalf("valid nonce %q rejected: %v", s, err)
		}
	}
	for _, s := range []string{"", "0123456789abcde", "0123456789ABCDEF", "0123456789abcdeg", "0123456789abcdef0g"} {
		if err := ValidateAttemptNonce(s); err == nil {
			t.Fatalf("invalid nonce %q accepted", s)
		}
	}
	for _, s := range []string{"0123456789abcdef", strings.Repeat("ab", 64)} {
		if err := ValidateInvocationID(s); err != nil {
			t.Fatalf("valid invocation %q rejected: %v", s, err)
		}
	}
	for _, s := range []string{"", "0123456789abcde", strings.Repeat("A", 16), "not-hex-invocation"} {
		if err := ValidateInvocationID(s); err == nil {
			t.Fatalf("invalid invocation %q accepted", s)
		}
	}
}

func TestUnitIdentityEqualIsExact(t *testing.T) {
	u := testUnit(t)
	if !u.Equal(u) {
		t.Fatal("identity should equal itself")
	}
	other := u
	other.SlotID = "apex-wl-2"
	if u.Equal(other) {
		t.Fatal("slot difference must break identity equality")
	}
	other = u
	other.FencingGeneration++
	if u.Equal(other) {
		t.Fatal("fencing difference must break identity equality")
	}
}
