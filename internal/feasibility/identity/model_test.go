package identity

import "testing"

func TestUIDProvisioning(t *testing.T) {
	existing := map[uint32]string{61990: "apex-orchestrator"}
	if err := ValidateProvision(existing, 61990, "apex-orchestrator"); err != nil {
		t.Fatal(err)
	}
	if err := ValidateProvision(existing, 61990, "other"); err == nil {
		t.Fatal("uid collision accepted")
	}
	if err := ValidateProvision(existing, 1000, "apex-test"); err == nil {
		t.Fatal("outside reserved range accepted")
	}
	uid, err := ValidateSlot(1)
	if err != nil || uid != 62000 {
		t.Fatalf("slot uid = %d, %v", uid, err)
	}
	if _, err := ValidateSlot(1001); err == nil {
		t.Fatal("slot 1001 accepted")
	}
}

func TestSlotReuse(t *testing.T) {
	if err := ValidateReuse(true, true, false); err == nil {
		t.Fatal("active slot reused")
	}
	if err := ValidateReuse(false, false, false); err == nil {
		t.Fatal("unclean slot reused")
	}
	if err := ValidateReuse(false, true, false); err != nil {
		t.Fatal(err)
	}
	if err := ValidateReuse(false, false, true); err != nil {
		t.Fatal(err)
	}
}
