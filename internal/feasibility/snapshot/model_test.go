package snapshot

import "testing"

func validSnapshot() State {
	return State{SnapshotID: "snap-1", SourceVolumeID: "vol-1", SnapshotGeneration: 1, AttemptID: "attempt-1", ReadOnly: true, Detached: true, CollectorAuthorized: true, PublisherAuthorized: true, IntegrityDigest: "digest-1"}
}

func TestSnapshotPublishValidation(t *testing.T) {
	published := map[string]string{}
	if err := ValidatePublish(validSnapshot(), published); err != nil {
		t.Fatal(err)
	}
	published["snap-1"] = "attempt-1"
	if err := ValidatePublish(validSnapshot(), published); err != ErrDuplicatePublication {
		t.Fatalf("duplicate publication = %v", err)
	}

	cases := []State{
		func() State { s := validSnapshot(); s.AttemptID = ""; return s }(),
		func() State { s := validSnapshot(); s.SnapshotGeneration = 0; return s }(),
		func() State { s := validSnapshot(); s.ReadOnly = false; return s }(),
		func() State { s := validSnapshot(); s.Detached = false; return s }(),
		func() State { s := validSnapshot(); s.CollectorAuthorized = false; return s }(),
		func() State { s := validSnapshot(); s.PublisherAuthorized = false; return s }(),
	}
	for i, s := range cases {
		if err := ValidatePublish(s, map[string]string{}); err == nil {
			t.Fatalf("invalid snapshot %d accepted", i)
		}
	}
}

func TestBackendComparisonIsExplicit(t *testing.T) {
	foundPrimaryCandidate := false
	for _, c := range Compare() {
		if c.Backend == BackendBtrfs {
			foundPrimaryCandidate = true
		}
		if c.Backend == "" {
			t.Fatal("empty backend comparison")
		}
	}
	if !foundPrimaryCandidate {
		t.Fatal("btrfs candidate missing")
	}
}
