package strict

import (
	"encoding/json"
	"math/rand"
	"sort"
	"strings"
	"testing"
	"time"
)

// TestDeterministicProperties exercises bounded, seeded invariants without
// wall-clock, filesystem or OS dependence.
func TestDeterministicProperties(t *testing.T) {
	rng := rand.New(rand.NewSource(20261224))
	u := testUnit(t)
	exp := testExpectation(t, u)

	t.Run("quiescence clone isolation", func(t *testing.T) {
		for i := 0; i < 200; i++ {
			q := testQuiescence(t, u)
			completeQuiescence(q)
			c := q.Clone()
			orig := *q.CgroupEventsPopulated
			*c.CgroupEventsPopulated = !orig
			if *q.CgroupEventsPopulated != orig {
				t.Fatalf("iteration %d: clone mutation affected original", i)
			}
			if err := ValidateQuiescenceEvidence(q, exp); err != nil {
				t.Fatalf("iteration %d: original invalidated by clone mutation: %v", i, err)
			}
		}
	})

	t.Run("capability window matches manual UTC comparison", func(t *testing.T) {
		base := validBindingFixture(t)
		windowStarts := []string{
			"2026-12-24T10:00:00Z",
			"2026-12-24T10:00:00+02:00",
			"2026-12-24T11:00:00+02:00",
			"2026-12-24T10:00:00-01:00",
		}
		for i := 0; i < 200; i++ {
			b := base
			b.IssuedAt = "2026-12-24T07:00:00Z"
			b.NotBefore = windowStarts[rng.Intn(len(windowStarts))]
			b.NotAfter = "2026-12-24T12:00:00Z"
			nb := mustTime(t, b.NotBefore)
			na := mustTime(t, b.NotAfter)
			iss := mustTime(t, b.IssuedAt)
			offset := rng.Intn(4*60*60) - 2*60*60
			now := nb.Add(na.Sub(nb)/2 + time.Duration(offset)*time.Second)
			wantValid := !now.Before(iss) && !now.Before(nb) && !now.After(na)
			err := b.ValidateAt(now)
			if wantValid && err != nil {
				t.Fatalf("iteration %d: valid time rejected: %v", i, err)
			}
			if !wantValid && err == nil {
				t.Fatalf("iteration %d: invalid time %s accepted", i, now)
			}
		}
	})

	t.Run("snapshot root is order independent and content sensitive", func(t *testing.T) {
		for i := 0; i < 150; i++ {
			n := 1 + rng.Intn(8)
			files := make([]SnapshotFile, 0, n)
			for j := 0; j < n; j++ {
				files = append(files, SnapshotFile{
					Path:      "dir" + string(rune('a'+rng.Intn(5))) + "/f" + string(rune('0'+j)),
					SizeBytes: int64(rng.Intn(10000)),
					SHA256:    sumHex([]byte{byte(i), byte(j)}),
				})
			}
			// Sort and deduplicate paths to create valid input.
			sort.Slice(files, func(a, b int) bool { return files[a].Path < files[b].Path })
			uniq := files[:0]
			for _, f := range files {
				if len(uniq) == 0 || uniq[len(uniq)-1].Path != f.Path {
					uniq = append(uniq, f)
				}
			}
			files = uniq
			root, err := ComputeSnapshotRootHash(files)
			if err != nil {
				t.Fatalf("iteration %d: valid files rejected: %v", i, err)
			}
			shuffled := append([]SnapshotFile(nil), files...)
			rng.Shuffle(len(shuffled), func(a, b int) { shuffled[a], shuffled[b] = shuffled[b], shuffled[a] })
			root2, err := ComputeSnapshotRootHash(shuffled)
			if err != nil || root2 != root {
				t.Fatalf("iteration %d: root depends on order: %v %s %s", i, err, root, root2)
			}
			changed := append([]SnapshotFile(nil), files...)
			changed[rng.Intn(len(changed))].SHA256 = sumHex([]byte("changed"))
			root3, err := ComputeSnapshotRootHash(changed)
			if err != nil || root3 == root {
				t.Fatalf("iteration %d: root insensitive to hash change", i)
			}
			// Duplicate path always rejects.
			dup := append(append([]SnapshotFile(nil), files...), files[0])
			if _, err := ComputeSnapshotRootHash(dup); err == nil {
				t.Fatalf("iteration %d: duplicate path accepted", i)
			}
		}
	})

	t.Run("identity determinism and phase separation", func(t *testing.T) {
		for i := 0; i < 100; i++ {
			// Construct a lowercase hex nonce of valid length.
			const hexdigits = "0123456789abcdef"
			var sb strings.Builder
			for j := 0; j < 32; j++ {
				sb.WriteByte(hexdigits[rng.Intn(16)])
			}
			x := u
			x.AttemptNonce = sb.String()
			x.SlotID = "apex-wl-" + string(rune('1'+rng.Intn(9)))
			x.FencingGeneration = uint64(1 + rng.Intn(1000))
			if err := x.Validate(); err != nil {
				t.Fatalf("iteration %d: generated identity invalid: %v", i, err)
			}
			service, err := x.ServiceName()
			if err != nil {
				t.Fatal(err)
			}
			nonce, phase, err := ParseServiceUnitName(service)
			if err != nil || nonce != x.AttemptNonce || phase != x.Phase {
				t.Fatalf("iteration %d: service parse mismatch: %q %q %v", i, nonce, phase, err)
			}
			slice, err := x.SliceName()
			if err != nil {
				t.Fatal(err)
			}
			n2, err := ParseSliceUnitName(slice)
			if err != nil || n2 != x.AttemptNonce {
				t.Fatalf("iteration %d: slice parse mismatch: %q %v", i, n2, err)
			}
			x.Phase = PhaseEvaluator
			evalService, err := x.ServiceName()
			if err != nil || evalService == service {
				t.Fatalf("iteration %d: phase separation failed: %q %v", i, evalService, err)
			}
			if _, _, err := ParseServiceUnitName(evalService); err != nil {
				t.Fatalf("iteration %d: evaluator service parse failed: %v", i, err)
			}
		}
	})

	t.Run("resource policy rejects random invalid mutations", func(t *testing.T) {
		base := validPolicyFixture()
		all := []func(*ResourcePolicy) **int64{
			func(p *ResourcePolicy) **int64 { return &p.CPUQuotaMicrosecondsPerPeriod },
			func(p *ResourcePolicy) **int64 { return &p.MemoryMaxBytes },
			func(p *ResourcePolicy) **int64 { return &p.MemorySwapMaxBytes },
			func(p *ResourcePolicy) **int64 { return &p.TasksMax },
			func(p *ResourcePolicy) **int64 { return &p.OpenFilesMax },
			func(p *ResourcePolicy) **int64 { return &p.FileSizeMaxBytes },
			func(p *ResourcePolicy) **int64 { return &p.WorkspaceMaxBytes },
			func(p *ResourcePolicy) **int64 { return &p.WallTimeSeconds },
			func(p *ResourcePolicy) **int64 { return &p.OutputMaxBytes },
			func(p *ResourcePolicy) **int64 { return &p.IOReadBandwidthMaxBytesPerSecond },
			func(p *ResourcePolicy) **int64 { return &p.IOWriteBandwidthMaxBytesPerSecond },
		}
		for i := 0; i < 200; i++ {
			x := base
			ptr := all[rng.Intn(len(all))](&x)
			if rng.Intn(2) == 0 {
				*ptr = nil
			} else {
				v := -(int64(rng.Intn(1000)) + 1)
				*ptr = &v
			}
			if err := x.Validate(); err == nil {
				t.Fatalf("iteration %d: invalid resource mutation accepted", i)
			}
		}
		data, err := json.Marshal(base)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 20; i++ {
			p, err := ParseResourcePolicy(data)
			if err != nil {
				t.Fatalf("iteration %d: valid JSON policy rejected: %v", i, err)
			}
			h1, _ := p.Hash()
			h2, _ := base.Hash()
			if h1 != h2 {
				t.Fatalf("iteration %d: hash mismatch after roundtrip", i)
			}
		}
	})

	t.Run("migration mapping invariants", func(t *testing.T) {
		states := []LegacyAttemptState{LegacyStateAdmitted, LegacyStateClaimed, LegacyStateAborted, LegacyStateIndeterminate, "BOGUS"}
		for i := 0; i < 200; i++ {
			state := states[rng.Intn(len(states))]
			rec := legacyRec(state, "prop")
			if state == LegacyStateAborted && rng.Intn(2) == 0 {
				rec.NoLaunchProof = legacyNoLaunchProof()
			}
			if state == LegacyStateClaimed && rng.Intn(2) == 0 {
				rec.LaunchObservation = legacyLaunchObservation()
			}
			m, err := MapLegacyAttempt(rec)
			if state == LegacyStateClaimed && rec.LaunchObservation != nil {
				if err == nil {
					t.Fatalf("iteration %d: claimed with launch observation accepted", i)
				}
				continue
			}
			if state == "BOGUS" {
				if err == nil {
					t.Fatalf("iteration %d: bogus state accepted", i)
				}
				continue
			}
			if err != nil {
				t.Fatalf("iteration %d: valid mapping rejected: %v", i, err)
			}
			if m.ProcessEvidence {
				t.Fatalf("iteration %d: mapping claimed process evidence", i)
			}
			switch state {
			case LegacyStateClaimed:
				if !m.OwnershipOnly {
					t.Fatalf("iteration %d: claimed lost ownership-only", i)
				}
			case LegacyStateAborted:
				if rec.NoLaunchProof != nil {
					if m.CanonicalState != StateFailed || !m.RequiresCleanup || m.RequiresHalt {
						t.Fatalf("iteration %d: proven aborted mapping wrong: %+v", i, m)
					}
				} else if m.CanonicalState != StateIndeterminate || !m.RequiresHalt || !m.RequiresCleanup {
					t.Fatalf("iteration %d: unproven aborted mapping wrong: %+v", i, m)
				}
			case LegacyStateIndeterminate:
				if m.CanonicalState != StateHalted || !m.RequiresHalt || !m.RequiresCleanup {
					t.Fatalf("iteration %d: indeterminate mapping wrong: %+v", i, m)
				}
			}
		}
	})

	t.Run("lifecycle table copy isolation", func(t *testing.T) {
		for i := 0; i < 50; i++ {
			all := Transitions()
			for j := range all {
				if len(all[j].Guards) > 0 {
					all[j].Guards[0] = 0
				}
				all[j].Authority = "mutated"
			}
			if err := ValidateLifecycleTable(); err != nil {
				t.Fatalf("iteration %d: table mutated: %v", i, err)
			}
		}
	})
}
