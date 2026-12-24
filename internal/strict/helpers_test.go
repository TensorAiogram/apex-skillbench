package strict

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
	"time"
)

func sumHex(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

func testUnit(t *testing.T) UnitIdentity {
	t.Helper()
	u := UnitIdentity{
		AttemptNonce:      "0123456789abcdef0123456789abcdef",
		Phase:             PhaseWorkload,
		SlotID:            "apex-wl-1",
		BootID:            "12345678-1234-1234-1234-123456789abc",
		FencingGeneration: 7,
	}
	if err := u.Validate(); err != nil {
		t.Fatalf("fixture unit invalid: %v", err)
	}
	return u
}

func testExpectation(t *testing.T, u UnitIdentity) QuiescenceExpectation {
	t.Helper()
	e, err := NewQuiescenceExpectation("attempt-00000001", u, "abcdef0123456789abcdef0123456789", "test-revocation-owner")
	if err != nil {
		t.Fatalf("fixture expectation invalid: %v", err)
	}
	return e
}

func testQuiescence(t *testing.T, u UnitIdentity) *QuiescenceEvidence {
	t.Helper()
	exp := testExpectation(t, u)
	f := false
	service, _ := u.ServiceName()
	slice, _ := u.SliceName()
	return &QuiescenceEvidence{
		SchemaVersion:         "1",
		Phase:                 exp.Phase,
		AttemptID:             exp.AttemptID,
		SlotID:                u.SlotID,
		UnitName:              service,
		SliceName:             slice,
		InvocationID:          exp.InvocationID,
		ControlGroupPath:      exp.ControlGroupPath,
		BootID:                u.BootID,
		FencingGeneration:     u.FencingGeneration,
		CgroupEventsPopulated: &f,
		ObservationSource:     "cgroup-events-unit-state",
		ObservedAt:            "2026-12-24T10:00:00Z",
	}
}

func completeQuiescence(q *QuiescenceEvidence) *QuiescenceEvidence {
	q.ScopePopulated = false
	q.LiveProcessCount = 0
	q.PendingStart = false
	q.PendingStop = false
	q.WriteAuthorityRevoked = true
	q.WriteRevocationOwner = "test-revocation-owner"
	return q
}

func testSnapshot(t *testing.T, u UnitIdentity) (SnapshotManifest, map[string][]byte, SnapshotExpectation) {
	t.Helper()
	exp, err := NewSnapshotExpectation("attempt-00000001", u, "abcdef0123456789abcdef0123456789", "test-revocation-owner")
	if err != nil {
		t.Fatal(err)
	}
	q := testQuiescence(t, u)
	completeQuiescence(q)
	contents := map[string][]byte{
		"a.txt":   []byte("alpha"),
		"b/c.bin": []byte{0, 1, 2, 3},
	}
	files := make([]SnapshotFile, 0, len(contents))
	for _, p := range []string{"a.txt", "b/c.bin"} {
		data := contents[p]
		files = append(files, SnapshotFile{Path: p, SizeBytes: int64(len(data)), SHA256: sumHex(data)})
	}
	root, err := ComputeSnapshotRootHash(files)
	if err != nil {
		t.Fatal(err)
	}
	service, _ := u.ServiceName()
	slice, _ := u.SliceName()
	m := SnapshotManifest{
		SchemaVersion: "1", AttemptID: exp.Quiescence.AttemptID, SlotID: u.SlotID,
		UnitName: service, SliceName: slice, BootID: u.BootID,
		FencingGeneration: u.FencingGeneration, Quiescence: *q,
		Files: files, RootHash: root,
	}
	if err := ValidateSnapshotManifest(&m, exp); err != nil {
		t.Fatalf("fixture snapshot invalid: %v", err)
	}
	return m, contents, exp
}

func validPolicyFixture() ResourcePolicy {
	// Test-only fixture values. These are not production ceilings or defaults.
	v := func(n int64) *int64 { x := n; return &x }
	return ResourcePolicy{
		SchemaVersion:                     ResourcePolicySchemaVersion,
		PolicyID:                          "test-policy-1",
		Revision:                          1,
		Approved:                          true,
		ApprovalRef:                       "test-approval-record-1",
		CPUQuotaMicrosecondsPerPeriod:     v(100000),
		MemoryMaxBytes:                    v(1 << 30),
		MemorySwapMaxBytes:                v(0),
		TasksMax:                          v(64),
		OpenFilesMax:                      v(256),
		FileSizeMaxBytes:                  v(1 << 20),
		WorkspaceMaxBytes:                 v(1 << 30),
		WallTimeSeconds:                   v(60),
		OutputMaxBytes:                    v(1 << 20),
		IOReadBandwidthMaxBytesPerSecond:  v(1 << 20),
		IOWriteBandwidthMaxBytesPerSecond: v(1 << 20),
	}
}

func validBindingFixture(t *testing.T) CapabilityBinding {
	t.Helper()
	u := testUnit(t)
	return CapabilityBinding{
		SchemaVersion: "1",
		CapabilityID:  "cap-0000000000000001",
		Category:      CapUnitStart,
		IssuerID:      "test-signer",
		KeyID:         "test-key-1",
		AttemptID:     "attempt-00000001",
		ExperimentID:  "experiment-0001",
		Unit:          u,
		ManifestHash:  sumHex([]byte("manifest")),
		PlanHash:      sumHex([]byte("plan")),
		PolicyHash:    sumHex([]byte("policy")),
		ProfileID:     "offline-profile-1",
		IssuedAt:      "2026-12-24T09:59:00Z",
		NotBefore:     "2026-12-24T10:00:00Z",
		NotAfter:      "2026-12-24T10:10:00Z",
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	tm, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return tm
}
