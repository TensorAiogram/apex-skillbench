package strict

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestCapabilityDigestCanonicalAndFieldSensitive(t *testing.T) {
	b := validBindingFixture(t)
	digest, err := b.ClaimDigest()
	if err != nil {
		t.Fatal(err)
	}
	if len(digest) != 64 {
		t.Fatalf("digest length = %d", len(digest))
	}
	again, err := b.ClaimDigest()
	if err != nil || again != digest {
		t.Fatalf("digest not deterministic: %v", err)
	}
	if err := b.VerifyClaimDigest(digest); err != nil {
		t.Fatalf("verify failed: %v", err)
	}
	if err := b.VerifyClaimDigest(strings.Repeat("0", 64)); err == nil {
		t.Fatal("wrong digest accepted")
	}

	mutations := map[string]func(*CapabilityBinding){
		"capability id": func(x *CapabilityBinding) { x.CapabilityID = "cap-0000000000000002" },
		"category":      func(x *CapabilityBinding) { x.Category = CapUnitStop },
		"issuer":        func(x *CapabilityBinding) { x.IssuerID = "other-signer" },
		"key":           func(x *CapabilityBinding) { x.KeyID = "test-key-2" },
		"attempt":       func(x *CapabilityBinding) { x.AttemptID = "attempt-00000002" },
		"experiment":    func(x *CapabilityBinding) { x.ExperimentID = "experiment-0002" },
		"nonce":         func(x *CapabilityBinding) { x.Unit.AttemptNonce = "ffffffffffffffffffffffffffffffff" },
		"phase":         func(x *CapabilityBinding) { x.Unit.Phase = PhaseEvaluator },
		"slot":          func(x *CapabilityBinding) { x.Unit.SlotID = "apex-wl-2" },
		"boot":          func(x *CapabilityBinding) { x.Unit.BootID = "12345678-1234-1234-1234-123456789abd" },
		"fencing":       func(x *CapabilityBinding) { x.Unit.FencingGeneration++ },
		"manifest hash": func(x *CapabilityBinding) { x.ManifestHash = sumHex([]byte("manifest2")) },
		"plan hash":     func(x *CapabilityBinding) { x.PlanHash = sumHex([]byte("plan2")) },
		"policy hash":   func(x *CapabilityBinding) { x.PolicyHash = sumHex([]byte("policy2")) },
		"profile":       func(x *CapabilityBinding) { x.ProfileID = "offline-profile-2" },
		"issued":        func(x *CapabilityBinding) { x.IssuedAt = "2026-12-24T09:58:00Z" },
		"not before":    func(x *CapabilityBinding) { x.NotBefore = "2026-12-24T10:01:00Z" },
		"not after":     func(x *CapabilityBinding) { x.NotAfter = "2026-12-24T10:11:00Z" },
	}
	for name, mut := range mutations {
		t.Run(name, func(t *testing.T) {
			x := b
			mut(&x)
			d, err := x.ClaimDigest()
			if err != nil {
				t.Fatalf("mutated binding invalid: %v", err)
			}
			if d == digest {
				t.Fatalf("digest unchanged after mutating %s", name)
			}
		})
	}
}

func TestCapabilityValidationAndTimeWindow(t *testing.T) {
	b := validBindingFixture(t)
	if err := b.ValidateAt(mustTime(t, "2026-12-24T10:00:00Z")); err != nil {
		t.Fatalf("valid at not_before: %v", err)
	}
	if err := b.ValidateAt(mustTime(t, "2026-12-24T10:05:00Z")); err != nil {
		t.Fatalf("valid inside window: %v", err)
	}
	if err := b.ValidateAt(mustTime(t, "2026-12-24T10:10:00Z")); err != nil {
		t.Fatalf("valid at not_after should be accepted at inclusive boundary: %v", err)
	}
	if err := b.ValidateAt(mustTime(t, "2026-12-24T09:59:59Z")); err == nil {
		t.Fatal("accepted capability before not_before")
	}
	if err := b.ValidateAt(mustTime(t, "2026-12-24T09:58:59Z")); err == nil {
		t.Fatal("accepted capability before issued_at")
	}
	if err := b.ValidateAt(mustTime(t, "2026-12-24T10:10:01Z")); err == nil {
		t.Fatal("accepted expired capability")
	}
	if err := b.RequireAuthenticatedCapability(); err == nil {
		t.Fatal("structurally valid capability authorized without authenticity/replay proof")
	}

	bad := b
	bad.Category = CapEvidencePublish
	if err := bad.Validate(); err == nil {
		t.Fatal("evidence publish without snapshot root accepted")
	}
	bad.SnapshotRootHash = sumHex([]byte("snapshot"))
	bad.Category = CapEvaluationAdmit
	if err := bad.Validate(); err != nil {
		t.Fatalf("evaluation admit with snapshot root rejected: %v", err)
	}
	bad = b
	bad.Category = "unit.arbitrary"
	if err := bad.Validate(); err == nil {
		t.Fatal("unknown category accepted")
	}
	bad = b
	bad.ManifestHash = "XYZ"
	if err := bad.Validate(); err == nil {
		t.Fatal("invalid manifest hash accepted")
	}
	bad = b
	bad.NotAfter = bad.NotBefore
	if err := bad.Validate(); err == nil {
		t.Fatal("empty validity window accepted")
	}
	bad = b
	bad.IssuedAt = "not-a-time"
	if err := bad.Validate(); err == nil {
		t.Fatal("invalid issued timestamp accepted")
	}
	bad = b
	bad.IssuedAt = "2026-12-24T10:00:01Z"
	if err := bad.Validate(); err == nil {
		t.Fatal("capability issued after not_before accepted")
	}
	bad = b
	bad.IssuedAt = bad.NotBefore
	if err := bad.Validate(); err != nil {
		t.Fatalf("issued_at equal to not_before should be accepted: %v", err)
	}
	bad = b
	bad.NotAfter = "2026-12-24T09:59:00Z"
	if err := bad.Validate(); err == nil {
		t.Fatal("not_after before not_before accepted")
	}
	bad = b
	bad.NotBefore = "2026-12-24T10:10:00Z"
	bad.NotAfter = bad.NotBefore
	if err := bad.Validate(); err == nil {
		t.Fatal("zero-length window accepted")
	}
	bad = b
	bad.NotBefore = "2026-12-24T10:00:00"
	if err := bad.Validate(); err == nil {
		t.Fatal("non-RFC3339 timestamp accepted")
	}
	bad = validBindingFixture(t)
	bad.IssuedAt = "2026-12-24T10:00:00+02:00"  // 08:00Z, before window
	bad.NotBefore = "2026-12-24T11:00:00+02:00" // 09:00Z
	bad.NotAfter = "2026-12-24T12:00:00+02:00"  // 10:00Z
	if err := bad.ValidateAt(mustTime(t, "2026-12-24T09:30:00Z")); err != nil {
		t.Fatalf("UTC offset normalization rejected valid time: %v", err)
	}
	if err := bad.ValidateAt(mustTime(t, "2026-12-24T10:00:01Z")); err == nil {
		t.Fatal("offset-normalized expired capability accepted")
	}
}

func TestCapabilityRequiresExactBindingFields(t *testing.T) {
	base := validBindingFixture(t)
	mutations := map[string]func(*CapabilityBinding){
		"empty schema":      func(b *CapabilityBinding) { b.SchemaVersion = "" },
		"bad capability id": func(b *CapabilityBinding) { b.CapabilityID = "bad id" },
		"bad issuer":        func(b *CapabilityBinding) { b.IssuerID = "bad issuer" },
		"bad key":           func(b *CapabilityBinding) { b.KeyID = "" },
		"bad attempt":       func(b *CapabilityBinding) { b.AttemptID = "short" },
		"bad experiment":    func(b *CapabilityBinding) { b.ExperimentID = "bad id" },
		"bad profile":       func(b *CapabilityBinding) { b.ProfileID = "bad/profile" },
		"bad unit": func(b *CapabilityBinding) {
			b.Unit.FencingGeneration = 0
		},
		"uppercase manifest hash": func(b *CapabilityBinding) {
			b.ManifestHash = strings.ToUpper(b.ManifestHash)
		},
		"invalid snapshot hash": func(b *CapabilityBinding) { b.SnapshotRootHash = "bad" },
	}
	for name, mut := range mutations {
		t.Run(name, func(t *testing.T) {
			b := base
			mut(&b)
			if err := b.Validate(); err == nil {
				t.Fatalf("invalid capability mutation accepted: %s", name)
			}
			if _, err := b.ClaimDigest(); err == nil {
				t.Fatalf("invalid capability produced digest: %s", name)
			}
		})
	}
}

func TestCapabilityStrictDecodeRejectsSecretsAndDuplicates(t *testing.T) {
	b := validBindingFixture(t)
	data, err := json.Marshal(b)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeCapabilityBinding(data)
	if err != nil {
		t.Fatalf("decode valid binding: %v", err)
	}
	if decoded.CapabilityID != b.CapabilityID {
		t.Fatal("decoded binding mismatch")
	}
	if strings.Contains(string(data), "private") || strings.Contains(string(data), "secret") {
		t.Fatal("capability payload unexpectedly contains secret field names")
	}

	withPrivate := strings.TrimSuffix(string(data), "}") + `,"private_key":"secret"}`
	if _, err := DecodeCapabilityBinding([]byte(withPrivate)); err == nil {
		t.Fatal("unknown secret field accepted")
	}
	dup := strings.Replace(string(data), `"schema_version":"1"`, `"schema_version":"1","schema_version":"1"`, 1)
	if _, err := DecodeCapabilityBinding([]byte(dup)); err == nil {
		t.Fatal("duplicate key accepted")
	}
	if _, err := DecodeCapabilityBinding(append(data, []byte(`{}`)...)); err == nil {
		t.Fatal("trailing data accepted")
	}
}
