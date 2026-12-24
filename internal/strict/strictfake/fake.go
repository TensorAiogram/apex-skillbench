// Package strictfake provides pure, in-memory fakes and fault injection for the
// Phase 5C.2B strict-isolation foundations. It performs no system operation,
// privilege transition, filesystem access, systemd call or process launch. It
// exists only for deterministic tests and crash-window simulation.
package strictfake

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"reflect"
	"sort"
	"sync"

	"github.com/apex-skillbench/apex-skillbench/internal/strict"
)

// Operation names an injectable fake operation.
type Operation string

const (
	OpCreateUnit       Operation = "create_unit"
	OpStartUnit        Operation = "start_unit"
	OpStopUnit         Operation = "stop_unit"
	OpObserveUnit      Operation = "observe_unit"
	OpVerifyQuiescence Operation = "verify_quiescence"
	OpRecordCleanup    Operation = "record_cleanup"
	OpCollectSnapshot  Operation = "collect_snapshot"
	OpVerifySnapshot   Operation = "verify_snapshot"
	OpPublishSnapshot  Operation = "publish_snapshot"
)

// FaultKind selects when an injected fault is returned relative to the fake's
// in-memory side effect.
type FaultKind string

const (
	FaultErrorBefore          FaultKind = "error_before_effect"
	FaultErrorAfterEffect     FaultKind = "error_after_effect"
	FaultLostReplyAfterEffect FaultKind = "lost_reply_after_effect"
)

// ErrLostReply wraps a simulated lost reply after an in-memory side effect.
var ErrLostReply = errors.New("strictfake: lost reply after side effect")

// FaultRule injects one deterministic fault. Limit 0 means unlimited matches;
// otherwise the rule applies at most Limit times.
type FaultRule struct {
	Operation Operation
	Kind      FaultKind
	Err       error
	Limit     int
}

type faultRuleState struct {
	rule FaultRule
	used int
}

// FaultInjector is concurrency-safe deterministic fault injection.
type FaultInjector struct {
	mu    sync.Mutex
	rules []*faultRuleState
	calls map[Operation]int
}

// NewFaultInjector creates an empty injector.
func NewFaultInjector() *FaultInjector {
	return &FaultInjector{calls: make(map[Operation]int)}
}

// Add appends a fault rule.
func (f *FaultInjector) Add(rule FaultRule) {
	if f == nil {
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rules = append(f.rules, &faultRuleState{rule: rule})
}

// Before records one operation call and returns an ErrorBefore fault if armed.
func (f *FaultInjector) Before(op Operation) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.calls == nil {
		f.calls = make(map[Operation]int)
	}
	f.calls[op]++
	return f.triggerLocked(op, FaultErrorBefore)
}

// AfterEffect returns an ErrorAfterEffect or LostReplyAfterEffect fault if
// armed. It does not increment the operation call count.
func (f *FaultInjector) AfterEffect(op Operation) error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.triggerLocked(op, FaultErrorAfterEffect); err != nil {
		return err
	}
	return f.triggerLocked(op, FaultLostReplyAfterEffect)
}

func (f *FaultInjector) triggerLocked(op Operation, kind FaultKind) error {
	for _, st := range f.rules {
		if st.rule.Operation != op || st.rule.Kind != kind {
			continue
		}
		if st.rule.Limit > 0 && st.used >= st.rule.Limit {
			continue
		}
		st.used++
		if kind == FaultLostReplyAfterEffect {
			if st.rule.Err != nil {
				return fmt.Errorf("%w: %v", ErrLostReply, st.rule.Err)
			}
			return ErrLostReply
		}
		if st.rule.Err != nil {
			return st.rule.Err
		}
		return fmt.Errorf("strictfake: injected %s fault for %s", kind, op)
	}
	return nil
}

// Calls returns the recorded call count for op.
func (f *FaultInjector) Calls(op Operation) int {
	if f == nil {
		return 0
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[op]
}

// DispatchRequest identifies one deterministic unit creation/start request.
type DispatchRequest struct {
	AttemptID string
	Identity  strict.UnitIdentity
}

// StopRequest identifies one exact unit stop request.
type StopRequest struct {
	AttemptID    string
	Identity     strict.UnitIdentity
	InvocationID string
	Reason       strict.StopReason
}

// UnitObservation is the fake controller's report for one unit.
type UnitObservation struct {
	UnitName          string
	SliceName         string
	InvocationID      string
	ControlGroupPath  string
	BootID            string
	FencingGeneration uint64
	Loaded            bool
	Active            bool
	Stopped           bool
	LiveProcessCount  int
}

// Broker is the fake unit-controller interface.
type Broker interface {
	EnsureUnit(ctx context.Context, req DispatchRequest) (UnitObservation, error)
	StartUnit(ctx context.Context, req DispatchRequest) (UnitObservation, error)
	StopUnit(ctx context.Context, req StopRequest) (UnitObservation, error)
	ObserveUnit(ctx context.Context, id strict.UnitIdentity) (UnitObservation, error)
}

// Supervisor is the fake quiescence/cleanup authority interface.
type Supervisor interface {
	VerifyQuiescence(ctx context.Context, ev *strict.QuiescenceEvidence, expected strict.QuiescenceExpectation) error
	RecordCleanup(ctx context.Context, proof *strict.CleanupProof, expected strict.CleanupExpectation) error
}

// CollectRequest supplies synthetic staged file contents and quiescence proof.
type CollectRequest struct {
	Expected   strict.SnapshotExpectation
	Quiescence strict.QuiescenceEvidence
	Files      map[string][]byte
}

// StagedSnapshot is an immutable-by-convention staged snapshot in an in-memory
// fake. It is not a filesystem staging result.
type StagedSnapshot struct {
	Manifest strict.SnapshotManifest
	Contents map[string][]byte
}

// Collector is the fake collector interface.
type Collector interface {
	Collect(ctx context.Context, req CollectRequest) (StagedSnapshot, error)
	Verify(ctx context.Context, staged StagedSnapshot) (strict.IntegrityReport, error)
}

// PublishedSnapshot is an immutable published evidence record in the fake.
type PublishedSnapshot struct {
	AttemptID      string
	RootHash       string
	ManifestDigest string
	Manifest       strict.SnapshotManifest
}

// EvidencePublisher is the fake evidence-owner interface.
type EvidencePublisher interface {
	Publish(ctx context.Context, staged StagedSnapshot, expected strict.SnapshotExpectation) (PublishedSnapshot, error)
	Lookup(ctx context.Context, attemptID string) (PublishedSnapshot, bool, error)
}

// FakeBroker is a deterministic in-memory unit controller.
type FakeBroker struct {
	mu      sync.Mutex
	faults  *FaultInjector
	units   map[string]*fakeUnit
	creates int
	starts  int
	stops   int
}

type fakeUnit struct {
	attemptID  string
	identity   strict.UnitIdentity
	obs        UnitObservation
	stopReason strict.StopReason
}

// NewFakeBroker creates a fake broker with optional fault injector.
func NewFakeBroker(faults *FaultInjector) *FakeBroker {
	if faults == nil {
		faults = NewFaultInjector()
	}
	return &FakeBroker{faults: faults, units: make(map[string]*fakeUnit)}
}

func validateDispatchRequest(req DispatchRequest) error {
	if err := strict.ValidateAttemptID(req.AttemptID); err != nil {
		return fmt.Errorf("strictfake: invalid attempt id: %w", err)
	}
	return req.Identity.Validate()
}

func invocationFor(id strict.UnitIdentity) (string, error) {
	name, err := id.ServiceName()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte("strictfake.invocation.v1\n" + name))
	return hex.EncodeToString(sum[:16]), nil
}

func observationFor(id strict.UnitIdentity, inv string, loaded, active, stopped bool, live int) (UnitObservation, error) {
	service, err := id.ServiceName()
	if err != nil {
		return UnitObservation{}, err
	}
	slice, err := id.SliceName()
	if err != nil {
		return UnitObservation{}, err
	}
	cg, err := id.ExpectedCgroupPath()
	if err != nil {
		return UnitObservation{}, err
	}
	return UnitObservation{
		UnitName: service, SliceName: slice, InvocationID: inv,
		ControlGroupPath: cg, BootID: id.BootID,
		FencingGeneration: id.FencingGeneration,
		Loaded:            loaded, Active: active, Stopped: stopped, LiveProcessCount: live,
	}, nil
}

func (b *FakeBroker) EnsureUnit(ctx context.Context, req DispatchRequest) (UnitObservation, error) {
	if err := ctx.Err(); err != nil {
		return UnitObservation{}, err
	}
	if err := validateDispatchRequest(req); err != nil {
		return UnitObservation{}, err
	}
	if err := b.faults.Before(OpCreateUnit); err != nil {
		return UnitObservation{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name, err := req.Identity.ServiceName()
	if err != nil {
		return UnitObservation{}, err
	}
	if u, ok := b.units[name]; ok {
		if u.attemptID != req.AttemptID || !u.identity.Equal(req.Identity) {
			return UnitObservation{}, errors.New("strictfake: unit identity collision")
		}
		return u.obs, nil
	}
	inv, err := invocationFor(req.Identity)
	if err != nil {
		return UnitObservation{}, err
	}
	obs, err := observationFor(req.Identity, inv, true, false, false, 0)
	if err != nil {
		return UnitObservation{}, err
	}
	b.units[name] = &fakeUnit{attemptID: req.AttemptID, identity: req.Identity, obs: obs}
	b.creates++
	out := obs
	if err := b.faults.AfterEffect(OpCreateUnit); err != nil {
		return UnitObservation{}, err
	}
	return out, nil
}

func (b *FakeBroker) StartUnit(ctx context.Context, req DispatchRequest) (UnitObservation, error) {
	if err := ctx.Err(); err != nil {
		return UnitObservation{}, err
	}
	if err := validateDispatchRequest(req); err != nil {
		return UnitObservation{}, err
	}
	if err := b.faults.Before(OpStartUnit); err != nil {
		return UnitObservation{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name, err := req.Identity.ServiceName()
	if err != nil {
		return UnitObservation{}, err
	}
	u, ok := b.units[name]
	if !ok {
		return UnitObservation{}, errors.New("strictfake: unit not created")
	}
	if u.attemptID != req.AttemptID || !u.identity.Equal(req.Identity) {
		return UnitObservation{}, errors.New("strictfake: unit identity mismatch")
	}
	if u.obs.Active || u.obs.Stopped {
		return UnitObservation{}, errors.New("strictfake: unit already started or stopped; start is not retried")
	}
	u.obs.Active = true
	u.obs.LiveProcessCount = 1
	b.starts++
	out := u.obs
	if err := b.faults.AfterEffect(OpStartUnit); err != nil {
		return UnitObservation{}, err
	}
	return out, nil
}

func (b *FakeBroker) StopUnit(ctx context.Context, req StopRequest) (UnitObservation, error) {
	if err := ctx.Err(); err != nil {
		return UnitObservation{}, err
	}
	if err := strict.ValidateAttemptID(req.AttemptID); err != nil {
		return UnitObservation{}, fmt.Errorf("strictfake: invalid attempt id: %w", err)
	}
	if err := req.Identity.Validate(); err != nil {
		return UnitObservation{}, err
	}
	if err := strict.ValidateInvocationID(req.InvocationID); err != nil {
		return UnitObservation{}, fmt.Errorf("strictfake: invalid invocation id: %w", err)
	}
	if err := strict.ValidateStopReasonForAction(req.Reason); err != nil {
		return UnitObservation{}, err
	}
	if err := b.faults.Before(OpStopUnit); err != nil {
		return UnitObservation{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name, err := req.Identity.ServiceName()
	if err != nil {
		return UnitObservation{}, err
	}
	u, ok := b.units[name]
	if !ok {
		return UnitObservation{}, errors.New("strictfake: unit not found")
	}
	if u.attemptID != req.AttemptID || !u.identity.Equal(req.Identity) || u.obs.InvocationID != req.InvocationID {
		return UnitObservation{}, errors.New("strictfake: stop identity mismatch")
	}
	if !u.obs.Stopped {
		u.obs.Active = false
		u.obs.Stopped = true
		u.obs.LiveProcessCount = 0
		u.stopReason = req.Reason
		b.stops++
	} else if u.stopReason != req.Reason {
		return UnitObservation{}, errors.New("strictfake: conflicting stop reason for already stopped unit")
	}
	out := u.obs
	if err := b.faults.AfterEffect(OpStopUnit); err != nil {
		return UnitObservation{}, err
	}
	return out, nil
}

func (b *FakeBroker) ObserveUnit(ctx context.Context, id strict.UnitIdentity) (UnitObservation, error) {
	if err := ctx.Err(); err != nil {
		return UnitObservation{}, err
	}
	if err := id.Validate(); err != nil {
		return UnitObservation{}, err
	}
	if err := b.faults.Before(OpObserveUnit); err != nil {
		return UnitObservation{}, err
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	name, err := id.ServiceName()
	if err != nil {
		return UnitObservation{}, err
	}
	u, ok := b.units[name]
	if !ok {
		return UnitObservation{}, errors.New("strictfake: unit not found")
	}
	if !u.identity.Equal(id) {
		return UnitObservation{}, errors.New("strictfake: unit identity mismatch")
	}
	return u.obs, nil
}

// CreateEffects reports actual in-memory unit creations, not call attempts.
func (b *FakeBroker) CreateEffects() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.creates
}

// StartEffects reports actual in-memory unit starts, not call attempts.
func (b *FakeBroker) StartEffects() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.starts
}

// StopEffects reports actual in-memory unit stops, not call attempts.
func (b *FakeBroker) StopEffects() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.stops
}

type cleanupRecord struct {
	expected strict.CleanupExpectation
	proof    strict.CleanupProof
}

// FakeSupervisor records validated quiescence and cleanup evidence.
type FakeSupervisor struct {
	mu      sync.Mutex
	faults  *FaultInjector
	quiet   map[string]map[string]strict.QuiescenceExpectation
	cleanup map[string]cleanupRecord
}

// NewFakeSupervisor creates a fake supervisor.
func NewFakeSupervisor(faults *FaultInjector) *FakeSupervisor {
	if faults == nil {
		faults = NewFaultInjector()
	}
	return &FakeSupervisor{
		faults:  faults,
		quiet:   make(map[string]map[string]strict.QuiescenceExpectation),
		cleanup: make(map[string]cleanupRecord),
	}
}

func (s *FakeSupervisor) VerifyQuiescence(ctx context.Context, ev *strict.QuiescenceEvidence, expected strict.QuiescenceExpectation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.faults.Before(OpVerifyQuiescence); err != nil {
		return err
	}
	if err := strict.ValidateQuiescenceEvidence(ev, expected); err != nil {
		return err
	}
	s.mu.Lock()
	phases := s.quiet[expected.AttemptID]
	if existing, ok := phases[expected.Phase]; ok && existing != expected {
		s.mu.Unlock()
		return errors.New("strictfake: conflicting quiescence expectation for attempt phase")
	}
	if phases == nil {
		phases = make(map[string]strict.QuiescenceExpectation)
		s.quiet[expected.AttemptID] = phases
	}
	phases[expected.Phase] = expected
	s.mu.Unlock()
	if err := s.faults.AfterEffect(OpVerifyQuiescence); err != nil {
		return err
	}
	return nil
}

func (s *FakeSupervisor) RecordCleanup(ctx context.Context, proof *strict.CleanupProof, expected strict.CleanupExpectation) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := s.faults.Before(OpRecordCleanup); err != nil {
		return err
	}
	if err := strict.ValidateCleanupProof(proof, expected); err != nil {
		return err
	}
	s.mu.Lock()
	if existing, ok := s.cleanup[expected.AttemptID]; ok {
		if existing.expected != expected || existing.proof != *proof {
			s.mu.Unlock()
			return errors.New("strictfake: conflicting cleanup proof or expectation for attempt")
		}
		s.mu.Unlock()
		if err := s.faults.AfterEffect(OpRecordCleanup); err != nil {
			return err
		}
		return nil
	}
	s.cleanup[expected.AttemptID] = cleanupRecord{expected: expected, proof: *proof}
	s.mu.Unlock()
	if err := s.faults.AfterEffect(OpRecordCleanup); err != nil {
		return err
	}
	return nil
}

// QuiescenceRecorded reports whether any phase quiescence proof was accepted.
func (s *FakeSupervisor) QuiescenceRecorded(attemptID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.quiet[attemptID]) > 0
}

// QuiescenceRecordedForPhase reports whether a specific phase proof was accepted.
func (s *FakeSupervisor) QuiescenceRecordedForPhase(attemptID, phase string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.quiet[attemptID][phase]
	return ok
}

// CleanupRecorded reports whether a cleanup proof was accepted and its result.
func (s *FakeSupervisor) CleanupRecorded(attemptID string) (bool, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.cleanup[attemptID]
	if !ok {
		return false, false
	}
	return true, rec.proof.Passed
}

// FakeCollector stages and verifies in-memory snapshots.
type FakeCollector struct {
	mu       sync.Mutex
	faults   *FaultInjector
	staged   map[string]stagedEntry
	collects int
}

type stagedEntry struct {
	snapshot StagedSnapshot
	expected strict.SnapshotExpectation
}

// NewFakeCollector creates a fake collector.
func NewFakeCollector(faults *FaultInjector) *FakeCollector {
	if faults == nil {
		faults = NewFaultInjector()
	}
	return &FakeCollector{faults: faults, staged: make(map[string]stagedEntry)}
}

func cloneBytesMap(in map[string][]byte) map[string][]byte {
	out := make(map[string][]byte, len(in))
	for k, v := range in {
		out[k] = append([]byte(nil), v...)
	}
	return out
}

func cloneManifest(m strict.SnapshotManifest) strict.SnapshotManifest {
	return m.Clone()
}

func cloneStaged(s StagedSnapshot) StagedSnapshot {
	return StagedSnapshot{Manifest: cloneManifest(s.Manifest), Contents: cloneBytesMap(s.Contents)}
}

func stagedEqual(a, b StagedSnapshot) bool {
	if !reflect.DeepEqual(a.Manifest, b.Manifest) || len(a.Contents) != len(b.Contents) {
		return false
	}
	for path, data := range a.Contents {
		other, ok := b.Contents[path]
		if !ok || !bytes.Equal(data, other) {
			return false
		}
	}
	return true
}

func (c *FakeCollector) Collect(ctx context.Context, req CollectRequest) (StagedSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return StagedSnapshot{}, err
	}
	if err := c.faults.Before(OpCollectSnapshot); err != nil {
		return StagedSnapshot{}, err
	}
	if err := strict.ValidateQuiescenceEvidence(&req.Quiescence, req.Expected.Quiescence); err != nil {
		return StagedSnapshot{}, err
	}
	unit := req.Expected.Quiescence.Unit
	service, err := unit.ServiceName()
	if err != nil {
		return StagedSnapshot{}, err
	}
	slice, err := unit.SliceName()
	if err != nil {
		return StagedSnapshot{}, err
	}
	paths := make([]string, 0, len(req.Files))
	for p := range req.Files {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	files := make([]strict.SnapshotFile, 0, len(paths))
	for _, p := range paths {
		data := req.Files[p]
		sum := sha256.Sum256(data)
		files = append(files, strict.SnapshotFile{
			Path: p, SizeBytes: int64(len(data)), SHA256: hex.EncodeToString(sum[:]),
		})
	}
	root, err := strict.ComputeSnapshotRootHash(files)
	if err != nil {
		return StagedSnapshot{}, err
	}
	manifest := strict.SnapshotManifest{
		SchemaVersion: "1",
		AttemptID:     req.Expected.Quiescence.AttemptID,
		SlotID:        unit.SlotID,
		UnitName:      service, SliceName: slice,
		BootID: unit.BootID, FencingGeneration: unit.FencingGeneration,
		Quiescence: req.Quiescence.Clone(),
		Files:      append([]strict.SnapshotFile(nil), files...), RootHash: root,
	}
	if err := strict.ValidateSnapshotManifest(&manifest, req.Expected); err != nil {
		return StagedSnapshot{}, err
	}
	staged := StagedSnapshot{Manifest: manifest.Clone(), Contents: cloneBytesMap(req.Files)}
	attemptID := req.Expected.Quiescence.AttemptID

	c.mu.Lock()
	if existing, ok := c.staged[attemptID]; ok {
		existingCopy := stagedEntry{snapshot: cloneStaged(existing.snapshot), expected: existing.expected}
		c.mu.Unlock()
		if existingCopy.expected != req.Expected || !stagedEqual(existingCopy.snapshot, staged) {
			return StagedSnapshot{}, errors.New("strictfake: conflicting staged snapshot already exists for attempt")
		}
		if err := c.faults.AfterEffect(OpCollectSnapshot); err != nil {
			return StagedSnapshot{}, err
		}
		return cloneStaged(existingCopy.snapshot), nil
	}
	c.staged[attemptID] = stagedEntry{snapshot: cloneStaged(staged), expected: req.Expected}
	c.collects++
	c.mu.Unlock()
	if err := c.faults.AfterEffect(OpCollectSnapshot); err != nil {
		return StagedSnapshot{}, err
	}
	return cloneStaged(staged), nil
}

func (c *FakeCollector) Verify(ctx context.Context, staged StagedSnapshot) (strict.IntegrityReport, error) {
	report := strict.IntegrityReport{Authenticity: strict.AuthenticityNotEstablished}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	if err := c.faults.Before(OpVerifySnapshot); err != nil {
		return report, err
	}
	c.mu.Lock()
	entry, ok := c.staged[staged.Manifest.AttemptID]
	var stored StagedSnapshot
	var expected strict.SnapshotExpectation
	if ok {
		stored = cloneStaged(entry.snapshot)
		expected = entry.expected
	}
	c.mu.Unlock()
	if !ok {
		return report, errors.New("strictfake: staged snapshot not found")
	}
	report = strict.VerifySnapshotContents(&staged.Manifest, expected, func(p string) ([]byte, error) {
		b, ok := staged.Contents[p]
		if !ok {
			return nil, errors.New("missing staged content")
		}
		return b, nil
	})
	// A real collector verifies its own preserved staging, not a caller-supplied
	// replacement. Detect any difference between the supplied snapshot and the
	// original staged copy, even if the caller recomputed self-consistent hashes.
	if !stagedEqual(staged, stored) {
		report.ContentIntegrityValid = false
		report.Errors = append(report.Errors, "strictfake: supplied staged snapshot differs from the collector-preserved staging")
	}
	if err := c.faults.AfterEffect(OpVerifySnapshot); err != nil {
		return report, err
	}
	return report, nil
}

// CollectEffects reports actual newly staged snapshots, not reconciled retries.
func (c *FakeCollector) CollectEffects() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.collects
}

// StagedSnapshot retrieves the latest in-memory staged copy for reconciliation.
func (c *FakeCollector) StagedSnapshot(attemptID string) (StagedSnapshot, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.staged[attemptID]
	if !ok {
		return StagedSnapshot{}, false
	}
	return cloneStaged(entry.snapshot), true
}

type publishedEntry struct {
	snapshot PublishedSnapshot
	expected strict.SnapshotExpectation
}

// FakeEvidenceStore stores published snapshots in memory with idempotent
// reconciliation by attempt id and exact expectation.
type FakeEvidenceStore struct {
	mu        sync.Mutex
	faults    *FaultInjector
	published map[string]publishedEntry
	effects   int
}

// NewFakeEvidenceStore creates a fake evidence store.
func NewFakeEvidenceStore(faults *FaultInjector) *FakeEvidenceStore {
	if faults == nil {
		faults = NewFaultInjector()
	}
	return &FakeEvidenceStore{faults: faults, published: make(map[string]publishedEntry)}
}

func clonePublished(p PublishedSnapshot) PublishedSnapshot {
	p.Manifest = cloneManifest(p.Manifest)
	return p
}

func (e *FakeEvidenceStore) Publish(ctx context.Context, staged StagedSnapshot, expected strict.SnapshotExpectation) (PublishedSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return PublishedSnapshot{}, err
	}
	if err := e.faults.Before(OpPublishSnapshot); err != nil {
		return PublishedSnapshot{}, err
	}
	if err := strict.ValidateSnapshotManifest(&staged.Manifest, expected); err != nil {
		return PublishedSnapshot{}, err
	}
	report := strict.VerifySnapshotContents(&staged.Manifest, expected, func(p string) ([]byte, error) {
		b, ok := staged.Contents[p]
		if !ok {
			return nil, errors.New("missing staged content")
		}
		return b, nil
	})
	if !report.ContentIntegrityValid || report.ManifestDigest == "" {
		return PublishedSnapshot{}, errors.New("strictfake: cannot publish snapshot with invalid content integrity")
	}
	out := PublishedSnapshot{
		AttemptID:      staged.Manifest.AttemptID,
		RootHash:       staged.Manifest.RootHash,
		ManifestDigest: report.ManifestDigest,
		Manifest:       cloneManifest(staged.Manifest),
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if existing, ok := e.published[out.AttemptID]; ok {
		if existing.expected == expected && existing.snapshot.ManifestDigest == out.ManifestDigest {
			return clonePublished(existing.snapshot), nil
		}
		return PublishedSnapshot{}, errors.New("strictfake: conflicting snapshot or expectation already published for attempt")
	}
	e.published[out.AttemptID] = publishedEntry{snapshot: clonePublished(out), expected: expected}
	e.effects++
	if err := e.faults.AfterEffect(OpPublishSnapshot); err != nil {
		return PublishedSnapshot{}, err
	}
	return clonePublished(out), nil
}

func (e *FakeEvidenceStore) Lookup(ctx context.Context, attemptID string) (PublishedSnapshot, bool, error) {
	if err := ctx.Err(); err != nil {
		return PublishedSnapshot{}, false, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	entry, ok := e.published[attemptID]
	if !ok {
		return PublishedSnapshot{}, false, nil
	}
	return clonePublished(entry.snapshot), true, nil
}

// PublishEffects reports actual stored publications.
func (e *FakeEvidenceStore) PublishEffects() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.effects
}
