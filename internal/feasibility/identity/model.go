package identity

import "errors"

var reserved = map[uint32]bool{}

func ValidateProvision(existing map[uint32]string, uid uint32, account string) error {
	if uid < 61990 || uid > 62999 {
		return errors.New("uid outside reserved strict range")
	}
	if owner, ok := existing[uid]; ok && owner != account {
		return errors.New("uid collision")
	}
	return nil
}

func ValidateSlot(slot uint32) (uint32, error) {
	if slot < 1 || slot > 1000 {
		return 0, errors.New("slot outside 1..1000")
	}
	return 61999 + slot, nil
}

func ValidateReuse(slotActive bool, cleanupPassed bool, quarantineReleased bool) error {
	if slotActive {
		return errors.New("slot is active")
	}
	if !cleanupPassed && !quarantineReleased {
		return errors.New("slot reuse lacks cleanup or quarantine release")
	}
	return nil
}
