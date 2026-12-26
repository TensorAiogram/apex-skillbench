package crypto

import "testing"

func validEnvelope() EvidenceEnvelope {
	return EvidenceEnvelope{
		ProtocolVersion: "1", AttemptID: "attempt-1", BootID: "boot-1", FencingGeneration: 7,
		SnapshotID: "snapshot-1", CollectorID: "collector-1", EvidenceSequence: 1,
		PolicyDigest: "policy", MonotonicFreshness: 10, Nonce: "nonce-1", PayloadDigest: "digest",
		ProtectedHeaders: map[int]any{1: -8}, UnprotectedHeaders: map[int]any{},
		AlgorithmID: -8, KeyID: "key-1", Signature: make([]byte, 64),
	}
}

func TestEvidenceEnvelopeProfile(t *testing.T) {
	if err := ValidateEnvelope(validEnvelope()); err != nil {
		t.Fatal(err)
	}
	bad := validEnvelope()
	bad.AlgorithmID = -7
	if err := ValidateEnvelope(bad); err != ErrAlgorithmConflict {
		t.Fatalf("algorithm substitution = %v", err)
	}
	bad = validEnvelope()
	bad.ProtectedHeaders = map[int]any{1: -7}
	if err := ValidateEnvelope(bad); err != ErrAlgorithmConflict {
		t.Fatalf("protected algorithm conflict = %v", err)
	}
	bad = validEnvelope()
	bad.Signature = make([]byte, 63)
	if err := ValidateEnvelope(bad); err == nil {
		t.Fatal("invalid signature length accepted")
	}
}

func TestCanonicalProfile(t *testing.T) {
	if err := ValidateCanonicalProfile(false, false, false, false, 64, 1<<20); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name                                      string
		indefinite, duplicates, floating, unknown bool
		depth, size                               int
	}{
		{"indefinite", true, false, false, false, 1, 1},
		{"duplicate", false, true, false, false, 1, 1},
		{"floating", false, false, true, false, 1, 1},
		{"unknown", false, false, false, true, 1, 1},
		{"depth", false, false, false, false, 65, 1},
		{"size", false, false, false, false, 1, 1<<20 + 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateCanonicalProfile(tc.indefinite, tc.duplicates, tc.floating, tc.unknown, tc.depth, tc.size); err == nil {
				t.Fatal("invalid canonical profile accepted")
			}
		})
	}
}
