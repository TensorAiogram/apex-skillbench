package strict

import (
	"strings"
	"testing"
)

func TestQuiescenceEvidenceValidation(t *testing.T) {
	u := testUnit(t)
	exp := testExpectation(t, u)
	base := func() *QuiescenceEvidence {
		q := testQuiescence(t, u)
		return completeQuiescence(q)
	}
	if err := ValidateQuiescenceEvidence(base(), exp); err != nil {
		t.Fatalf("valid quiescence rejected: %v", err)
	}

	mutations := map[string]func(*QuiescenceEvidence){
		"nil cgroup events": func(q *QuiescenceEvidence) { q.CgroupEventsPopulated = nil },
		"populated cgroup":  func(q *QuiescenceEvidence) { t := true; q.CgroupEventsPopulated = &t },
		"scope populated":   func(q *QuiescenceEvidence) { q.ScopePopulated = true },
		"live process":      func(q *QuiescenceEvidence) { q.LiveProcessCount = 1 },
		"negative live":     func(q *QuiescenceEvidence) { q.LiveProcessCount = -1 },
		"pending start":     func(q *QuiescenceEvidence) { q.PendingStart = true },
		"pending stop":      func(q *QuiescenceEvidence) { q.PendingStop = true },
		"not revoked":       func(q *QuiescenceEvidence) { q.WriteAuthorityRevoked = false },
		"wrong owner":       func(q *QuiescenceEvidence) { q.WriteRevocationOwner = "other-owner" },
		"wrong boot":        func(q *QuiescenceEvidence) { q.BootID = "12345678-1234-1234-1234-123456789abd" },
		"wrong generation":  func(q *QuiescenceEvidence) { q.FencingGeneration++ },
		"wrong slot":        func(q *QuiescenceEvidence) { q.SlotID = "apex-wl-2" },
		"wrong unit name": func(q *QuiescenceEvidence) {
			q.UnitName = "apex-agent-ffffffffffffffffffffffffffffffff-workload.service"
		},
		"wrong invocation":  func(q *QuiescenceEvidence) { q.InvocationID = "ffffffffffffffffffffffffffffffff" },
		"wrong phase":       func(q *QuiescenceEvidence) { q.Phase = PhaseEvaluator },
		"wrong cgroup":      func(q *QuiescenceEvidence) { q.ControlGroupPath = "/sys/fs/cgroup/other" },
		"wrong attempt":     func(q *QuiescenceEvidence) { q.AttemptID = "attempt-00000002" },
		"wrong schema":      func(q *QuiescenceEvidence) { q.SchemaVersion = "2" },
		"bad source":        func(q *QuiescenceEvidence) { q.ObservationSource = "bad source" },
		"bad timestamp":     func(q *QuiescenceEvidence) { q.ObservedAt = "yesterday" },
		"control in source": func(q *QuiescenceEvidence) { q.ObservationSource = "source\n" },
	}
	for name, mut := range mutations {
		t.Run(name, func(t *testing.T) {
			q := base()
			mut(q)
			if err := ValidateQuiescenceEvidence(q, exp); err == nil {
				t.Fatalf("expected rejection for %s", name)
			}
		})
	}
	if err := ValidateQuiescenceEvidence(nil, exp); err == nil {
		t.Fatal("nil evidence accepted")
	}
	badExp := exp
	badExp.ApprovedWriteRevocationOwner = ""
	if err := ValidateQuiescenceEvidence(base(), badExp); err == nil {
		t.Fatal("expectation without approved revocation owner accepted")
	}
}

func TestSnapshotManifestIntegrity(t *testing.T) {
	u := testUnit(t)
	m, contents, exp := testSnapshot(t, u)
	if err := ValidateSnapshotManifest(&m, exp); err != nil {
		t.Fatalf("valid manifest rejected: %v", err)
	}
	read := func(p string) ([]byte, error) { return contents[p], nil }
	report := VerifySnapshotContents(&m, exp, read)
	if !report.ContentIntegrityValid || report.FilesVerified != 2 || report.FilesTotal != 2 {
		t.Fatalf("valid contents not verified: %+v", report)
	}
	if report.Authenticity != AuthenticityNotEstablished {
		t.Fatalf("authenticity = %q, want not established", report.Authenticity)
	}
	if err := report.RequireAuthenticatedEvidence(); err == nil {
		t.Fatal("content integrity alone authorized evaluation evidence")
	}
	notValid := report
	notValid.ContentIntegrityValid = false
	if err := notValid.RequireAuthenticatedEvidence(); err == nil {
		t.Fatal("invalid content integrity passed authenticated-evidence seam")
	}
	claimed := report
	claimed.Authenticity = "authenticated"
	if err := claimed.RequireAuthenticatedEvidence(); err == nil {
		t.Fatal("caller-claimed authenticity passed authenticated-evidence seam")
	}

	// Content tampering is detected.
	tampered := map[string][]byte{}
	for k, v := range contents {
		tampered[k] = append([]byte(nil), v...)
	}
	tampered["a.txt"] = []byte("alphX")
	r := VerifySnapshotContents(&m, exp, func(p string) ([]byte, error) { return tampered[p], nil })
	if r.ContentIntegrityValid {
		t.Fatal("tampered content accepted")
	}
	if r.Authenticity != AuthenticityNotEstablished {
		t.Fatal("tampered report changed authenticity status")
	}

	// Missing content, nil reader and size tampering fail.
	r = VerifySnapshotContents(&m, exp, func(p string) ([]byte, error) { return nil, nil })
	if r.ContentIntegrityValid {
		t.Fatal("empty content accepted")
	}
	r = VerifySnapshotContents(&m, exp, nil)
	if r.ContentIntegrityValid {
		t.Fatal("nil reader accepted")
	}

	// Manifest structural mutations fail.
	bad := m
	bad.Files = append([]SnapshotFile(nil), m.Files...)
	bad.Files[0].SHA256 = strings.Repeat("0", 64)
	if err := ValidateSnapshotManifest(&bad, exp); err == nil {
		t.Fatal("manifest with wrong file hash accepted")
	}
	bad = m
	bad.RootHash = strings.Repeat("0", 64)
	if err := ValidateSnapshotManifest(&bad, exp); err == nil {
		t.Fatal("manifest with wrong root hash accepted")
	}
	bad = m
	bad.Files = []SnapshotFile{m.Files[1], m.Files[0]}
	if err := ValidateSnapshotManifest(&bad, exp); err == nil {
		t.Fatal("unsorted file list accepted")
	}
	bad = m
	bad.SlotID = "apex-wl-2"
	if err := ValidateSnapshotManifest(&bad, exp); err == nil {
		t.Fatal("manifest with wrong slot accepted")
	}
	bad = m
	bad.BootID = "12345678-1234-1234-1234-123456789abd"
	if err := ValidateSnapshotManifest(&bad, exp); err == nil {
		t.Fatal("manifest with wrong boot accepted")
	}
	bad = m
	bad.SchemaVersion = "2"
	if err := ValidateSnapshotManifest(&bad, exp); err == nil {
		t.Fatal("manifest with unknown schema accepted")
	}

	// Path grammar rejects traversal, absolute paths, control characters and duplicates.
	for _, p := range []string{"", "/abs", "../x", "a/../b", "a//b", "a/", "a\\b", "a\x00b", "a\nb", "a\u0085b", "./a"} {
		files := []SnapshotFile{{Path: p, SizeBytes: 1, SHA256: sumHex([]byte("x"))}}
		if _, err := ComputeSnapshotRootHash(files); err == nil {
			t.Fatalf("accepted invalid snapshot path %q", p)
		}
	}
	files := []SnapshotFile{
		{Path: "a", SizeBytes: 1, SHA256: sumHex([]byte("x"))},
		{Path: "a", SizeBytes: 1, SHA256: sumHex([]byte("x"))},
	}
	if _, err := ComputeSnapshotRootHash(files); err == nil {
		t.Fatal("duplicate snapshot paths accepted")
	}
	// Root hash is independent of input order but bound to content metadata.
	r1, err := ComputeSnapshotRootHash([]SnapshotFile{m.Files[1], m.Files[0]})
	if err != nil {
		t.Fatal(err)
	}
	if r1 != m.RootHash {
		t.Fatal("root hash depends on input order")
	}

	// Manifest digest binds manifest content.
	d1, err := m.ManifestDigest(exp)
	if err != nil {
		t.Fatal(err)
	}
	m2 := m
	m2.SlotID = "apex-wl-2"
	if _, err := m2.ManifestDigest(exp); err == nil {
		t.Fatal("digest accepted manifest mismatching expectation")
	}
	m3 := m
	m3.Files = append([]SnapshotFile(nil), m.Files...)
	m3.Files[0].SizeBytes++
	if _, err := m3.ManifestDigest(exp); err == nil {
		// Root hash no longer matches, so validation must fail before hashing.
		t.Fatal("digest accepted manifest with mismatched root")
	}
	if len(d1) != 64 {
		t.Fatalf("manifest digest length = %d", len(d1))
	}
}

func TestCleanupProofValidation(t *testing.T) {
	u := testUnit(t)
	exp := CleanupExpectation{AttemptID: "attempt-00000001", Unit: u}
	base := func() *CleanupProof {
		return &CleanupProof{
			SchemaVersion: "1", AttemptID: "attempt-00000001", SlotID: u.SlotID,
			UnitName: mustService(t, u), BootID: u.BootID, FencingGeneration: u.FencingGeneration,
			Passed: true, ResidueRemoved: true, SlotReset: true,
			EvidenceSource: "cleanup-verifier", ObservedAt: "2026-12-24T10:05:00Z",
		}
	}
	if err := ValidateCleanupProof(base(), exp); err != nil {
		t.Fatalf("valid cleanup proof rejected: %v", err)
	}
	failed := base()
	failed.Passed = false
	failed.ResidueRemoved = false
	failed.SlotReset = false
	failed.Reason = "residual cgroup"
	if err := ValidateCleanupProof(failed, exp); err != nil {
		t.Fatalf("valid failed cleanup proof rejected: %v", err)
	}
	noReason := *failed
	noReason.Reason = ""
	if err := ValidateCleanupProof(&noReason, exp); err == nil {
		t.Fatal("failed cleanup proof without reason accepted")
	}
	badPass := *base()
	badPass.RemainingProcesses = 1
	if err := ValidateCleanupProof(&badPass, exp); err == nil {
		t.Fatal("passing cleanup proof with live process accepted")
	}
	badPass = *base()
	badPass.ResidueRemoved = false
	if err := ValidateCleanupProof(&badPass, exp); err == nil {
		t.Fatal("passing cleanup proof without residue removal accepted")
	}
	badSlot := *base()
	badSlot.SlotID = "apex-wl-2"
	if err := ValidateCleanupProof(&badSlot, exp); err == nil {
		t.Fatal("cleanup proof for wrong slot accepted")
	}
	badTime := *base()
	badTime.ObservedAt = "bad"
	if err := ValidateCleanupProof(&badTime, exp); err == nil {
		t.Fatal("cleanup proof with invalid timestamp accepted")
	}
	badSource := *base()
	badSource.EvidenceSource = "bad source"
	if err := ValidateCleanupProof(&badSource, exp); err == nil {
		t.Fatal("cleanup proof with invalid source accepted")
	}
	negativeRemaining := *base()
	negativeRemaining.Passed = false
	negativeRemaining.Reason = "residue"
	negativeRemaining.RemainingProcesses = -1
	if err := ValidateCleanupProof(&negativeRemaining, exp); err == nil {
		t.Fatal("cleanup proof with negative remaining processes accepted")
	}
	if err := ValidateCleanupProof(nil, exp); err == nil {
		t.Fatal("nil cleanup proof accepted")
	}
}

func TestQuiescenceCloneAndOwnerGrammar(t *testing.T) {
	u := testUnit(t)
	q := testQuiescence(t, u)
	clone := q.Clone()
	if clone.CgroupEventsPopulated == q.CgroupEventsPopulated {
		t.Fatal("clone aliases cgroup pointer")
	}
	*clone.CgroupEventsPopulated = true
	if *q.CgroupEventsPopulated {
		t.Fatal("mutating clone mutated original")
	}

	for _, good := range []string{"owner", "owner-1", "owner:unit@A.b_c-d"} {
		e := testExpectation(t, u)
		e.ApprovedWriteRevocationOwner = good
		if err := e.Validate(); err != nil {
			t.Fatalf("valid owner token %q rejected: %v", good, err)
		}
	}
	for _, bad := range []string{"", "has space", "slash/owner", "owner\n", "owner\x00", "ünïcode", "owner;x", "a..b"} {
		e := testExpectation(t, u)
		e.ApprovedWriteRevocationOwner = bad
		if err := e.Validate(); err == nil {
			t.Fatalf("invalid owner token %q accepted", bad)
		}
	}
}

func TestStructuredProofValidators(t *testing.T) {
	u := testUnit(t)
	noCreate := testNoCreateProof(u)
	if err := ValidateNoCreateProof(noCreate); err != nil {
		t.Fatalf("valid no-create proof rejected: %v", err)
	}
	stop := testStopIntent(u, StopReasonTimeout)
	if err := ValidateStopIntentEvidence(stop); err != nil {
		t.Fatalf("valid stop intent rejected: %v", err)
	}
	terminal := testTerminalEvidence(u, StateCompleted)
	if err := ValidateTerminalEvidence(terminal); err != nil {
		t.Fatalf("valid terminal evidence rejected: %v", err)
	}
	failure := testWorkloadFailureEvidence(u)
	if err := ValidateWorkloadFailureEvidence(failure); err != nil {
		t.Fatalf("valid workload failure rejected: %v", err)
	}
	req := testEvaluationRequirement(u, true)
	if err := ValidateEvaluationRequirementEvidence(req); err != nil {
		t.Fatalf("valid evaluation requirement rejected: %v", err)
	}
	eu := u
	eu.Phase = PhaseEvaluator
	eval := testEvaluationEvidence(eu, sumHex([]byte("root")), sumHex([]byte("manifest")), EvaluationOutcomePassed, TrustTrustedHarness)
	if err := ValidateEvaluationEvidence(eval); err != nil {
		t.Fatalf("valid evaluation evidence rejected: %v", err)
	}

	invalid := []struct {
		name string
		err  func() error
	}{
		{"nil no-create", func() error { return ValidateNoCreateProof(nil) }},
		{"nil stop", func() error { return ValidateStopIntentEvidence(nil) }},
		{"nil terminal", func() error { return ValidateTerminalEvidence(nil) }},
		{"nil failure", func() error { return ValidateWorkloadFailureEvidence(nil) }},
		{"nil requirement", func() error { return ValidateEvaluationRequirementEvidence(nil) }},
		{"nil evaluation", func() error { return ValidateEvaluationEvidence(nil) }},
		{"no-create schema", func() error { p := *noCreate; p.SchemaVersion = "2"; return ValidateNoCreateProof(&p) }},
		{"no-create phase", func() error { p := *noCreate; p.Unit.Phase = PhaseEvaluator; return ValidateNoCreateProof(&p) }},
		{"no-create empty reason", func() error { p := *noCreate; p.Reason = ""; return ValidateNoCreateProof(&p) }},
		{"no-create bad time", func() error { p := *noCreate; p.ObservedAt = "bad"; return ValidateNoCreateProof(&p) }},
		{"stop none reason", func() error { p := *stop; p.Reason = StopReasonNone; return ValidateStopIntentEvidence(&p) }},
		{"stop unknown reason", func() error { p := *stop; p.Reason = "shutdown"; return ValidateStopIntentEvidence(&p) }},
		{"stop bad policy hash", func() error { p := *stop; p.PolicyHash = "x"; return ValidateStopIntentEvidence(&p) }},
		{"terminal non-result", func() error { p := *terminal; p.TerminalState = StateHalted; return ValidateTerminalEvidence(&p) }},
		{"terminal bad digest", func() error { p := *terminal; p.EvidenceDigest = "x"; return ValidateTerminalEvidence(&p) }},
		{"failure empty reason", func() error { p := *failure; p.Reason = ""; return ValidateWorkloadFailureEvidence(&p) }},
		{"failure bad digest", func() error { p := *failure; p.EvidenceDigest = "x"; return ValidateWorkloadFailureEvidence(&p) }},
		{"requirement bad policy hash", func() error { p := *req; p.PolicyHash = "x"; return ValidateEvaluationRequirementEvidence(&p) }},
		{"evaluation workload phase", func() error { p := *eval; p.Unit.Phase = PhaseWorkload; return ValidateEvaluationEvidence(&p) }},
		{"evaluation bad snapshot root", func() error { p := *eval; p.SnapshotRootHash = "x"; return ValidateEvaluationEvidence(&p) }},
		{"evaluation bad snapshot digest", func() error { p := *eval; p.SnapshotManifestDigest = "x"; return ValidateEvaluationEvidence(&p) }},
		{"evaluation unknown outcome", func() error { p := *eval; p.Outcome = "maybe"; return ValidateEvaluationEvidence(&p) }},
		{"evaluation unknown trust", func() error { p := *eval; p.TrustClass = "authoritative"; return ValidateEvaluationEvidence(&p) }},
		{"evaluation bad result digest", func() error { p := *eval; p.ResultDigest = "x"; return ValidateEvaluationEvidence(&p) }},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.err(); err == nil {
				t.Fatalf("invalid structured proof accepted: %s", tc.name)
			}
		})
	}
}

func TestSnapshotPublicationAndIntegrityReportValidation(t *testing.T) {
	u := testUnit(t)
	m, sexp, report, pub := testSnapshotBundles(t, u)
	if err := ValidateIntegrityReport(&report, &m, sexp); err != nil {
		t.Fatalf("valid integrity report rejected: %v", err)
	}
	if err := ValidateSnapshotPublication(pub, &m, sexp); err != nil {
		t.Fatalf("valid snapshot publication rejected: %v", err)
	}

	badReport := report
	badReport.Authenticity = "authenticated"
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("unsupported authenticity status accepted")
	}
	badReport = report
	badReport.Errors = []string{"error"}
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("integrity report with errors accepted")
	}
	badReport = report
	badReport.Limitations = nil
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("integrity report without limitations accepted")
	}
	badReport = report
	badReport.Limitations = []string{" "}
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("integrity report with blank limitation accepted")
	}
	badReport = report
	badReport.Limitations = []string{"limitation\nsecond line"}
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("integrity report with control character in limitation accepted")
	}
	badReport = report
	badReport.FilesVerified--
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("integrity report with wrong verified count accepted")
	}
	badReport = report
	badReport.ManifestDigest = sumHex([]byte("wrong"))
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("integrity report for wrong manifest accepted")
	}
	badReport = report
	badReport.ContentIntegrityValid = false
	if err := ValidateIntegrityReport(&badReport, &m, sexp); err == nil {
		t.Fatal("invalid content report accepted")
	}
	if err := ValidateIntegrityReport(nil, &m, sexp); err == nil {
		t.Fatal("nil integrity report accepted")
	}

	badPub := *pub
	badPub.RootHash = sumHex([]byte("wrong"))
	if err := ValidateSnapshotPublication(&badPub, &m, sexp); err == nil {
		t.Fatal("publication with wrong root hash accepted")
	}
	badPub = *pub
	badPub.ManifestDigest = sumHex([]byte("wrong"))
	if err := ValidateSnapshotPublication(&badPub, &m, sexp); err == nil {
		t.Fatal("publication with wrong manifest digest accepted")
	}
	badPub = *pub
	badPub.FencingGeneration++
	if err := ValidateSnapshotPublication(&badPub, &m, sexp); err == nil {
		t.Fatal("publication with wrong fencing generation accepted")
	}
	badPub = *pub
	badPub.PublicationID = "bad id"
	if err := ValidateSnapshotPublication(&badPub, &m, sexp); err == nil {
		t.Fatal("publication with invalid publication id accepted")
	}
	badPub = *pub
	badPub.ObservedAt = "bad"
	if err := ValidateSnapshotPublication(&badPub, &m, sexp); err == nil {
		t.Fatal("publication with invalid timestamp accepted")
	}
	if err := ValidateSnapshotPublication(nil, &m, sexp); err == nil {
		t.Fatal("nil publication accepted")
	}

	// A nil and empty file slice canonicalize to the same empty manifest digest.
	empty := m
	empty.Files = nil
	empty.Quiescence = m.Quiescence.Clone()
	root, err := ComputeSnapshotRootHash(nil)
	if err != nil {
		t.Fatal(err)
	}
	empty.RootHash = root
	if err := ValidateSnapshotManifest(&empty, sexp); err != nil {
		t.Fatalf("empty manifest rejected: %v", err)
	}
	dNil, err := empty.ManifestDigest(sexp)
	if err != nil {
		t.Fatal(err)
	}
	empty.Files = []SnapshotFile{}
	dEmpty, err := empty.ManifestDigest(sexp)
	if err != nil {
		t.Fatal(err)
	}
	if dNil != dEmpty {
		t.Fatal("nil and empty file lists produced different manifest digests")
	}

	manifest := m.Clone()
	manifest.Files[0].Path = "changed"
	if m.Files[0].Path == "changed" {
		t.Fatal("manifest clone aliases file slice")
	}
	manifest.Quiescence.CgroupEventsPopulated = new(bool)
	if m.Quiescence.CgroupEventsPopulated == manifest.Quiescence.CgroupEventsPopulated {
		t.Fatal("manifest clone aliases quiescence pointer")
	}
}
