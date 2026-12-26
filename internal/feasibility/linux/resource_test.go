package linux

import "testing"

func TestResourceMatrix(t *testing.T) {
	for _, r := range ResourceMatrix() {
		if err := ValidateResourceLimit(r); err != nil {
			t.Fatal(err)
		}
		if r.Class == UnsupportedOrInsufficient {
			t.Fatalf("unsupported resource listed as valid: %s", r.Name)
		}
	}
}

func TestMissingResourceLimitFails(t *testing.T) {
	bad := ResourceLimit{Name: "", Primitive: "", Owner: "", EffectiveValue: ""}
	if err := ValidateResourceLimit(bad); err == nil {
		t.Fatal("missing resource limit accepted")
	}
	unsupported := ResourceLimit{Name: "Memory", Primitive: "monitoring only", Owner: "unknown", EffectiveValue: "2GiB", Class: UnsupportedOrInsufficient}
	if err := ValidateResourceLimit(unsupported); err == nil {
		t.Fatal("unsupported resource limit accepted")
	}
}
