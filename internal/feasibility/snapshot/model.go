package snapshot

import "errors"

// Finding P0-02/P1-01: this is a model only.
type Backend string

const (
	BackendBtrfs        Backend = "btrfs"
	BackendZFS          Backend = "zfs"
	BackendLVMThin      Backend = "lvm-thin"
	BackendDeviceMapper Backend = "device-mapper"
	BackendOverlayFS    Backend = "overlayfs"
	BackendCopyOut      Backend = "ordinary-copy-out"
)

type State struct {
	SnapshotID          string
	SourceVolumeID      string
	SnapshotGeneration  uint64
	AttemptID           string
	ReadOnly            bool
	Detached            bool
	CollectorAuthorized bool
	PublisherAuthorized bool
	IntegrityDigest     string
}

var ErrCrossAttempt = errors.New("snapshot belongs to another attempt")
var ErrStaleGeneration = errors.New("stale snapshot generation")
var ErrWritableSource = errors.New("publication source is writable")
var ErrMissingIdentity = errors.New("missing snapshot identity")
var ErrAmbiguousDetach = errors.New("ambiguous detach state")
var ErrDuplicatePublication = errors.New("duplicate publication")

var publications = map[string]string{}

func ValidatePublish(s State, published map[string]string) error {
	if s.AttemptID == "" || s.SnapshotID == "" || s.SourceVolumeID == "" {
		return ErrMissingIdentity
	}
	if s.SnapshotGeneration == 0 {
		return ErrStaleGeneration
	}
	if !s.ReadOnly || !s.Detached {
		return ErrAmbiguousDetach
	}
	if !s.CollectorAuthorized {
		return errors.New("collector not authorized")
	}
	if !s.PublisherAuthorized {
		return errors.New("publisher not authorized")
	}
	if s.IntegrityDigest == "" {
		return errors.New("integrity digest missing")
	}
	if _, ok := published[s.SnapshotID]; ok {
		return ErrDuplicatePublication
	}
	return nil
}

type BackendComparison struct {
	Backend           Backend
	PointInTime       bool
	ReadOnly          bool
	ExistingOpenFiles bool
	HardLinks         string
	CrossMount        bool
	DebianFeasibility string
	Privilege         string
	Verdict           string
}

func Compare() []BackendComparison {
	return []BackendComparison{
		{BackendBtrfs, true, true, true, "native semantics require verification", true, "requires target support", "privileged", "PRIMARY CANDIDATE ONLY AFTER NATIVE TEST"},
		{BackendZFS, true, true, true, "native semantics require verification", true, "not default on Debian", "privileged", "SECONDARY TARGET-SPECIFIC"},
		{BackendLVMThin, true, true, true, "layer behavior requires verification", true, "target storage dependent", "privileged", "REQUIRES STORAGE SUPPORT"},
		{BackendDeviceMapper, true, true, true, "device semantics require verification", true, "target storage dependent", "privileged", "REQUIRES STORAGE SUPPORT"},
		{BackendOverlayFS, false, false, true, "copy-up/alias semantics not sufficient", true, "not equivalent to immutable snapshot", "privileged", "REJECTED FOR DIRECT PUBLICATION"},
		{BackendCopyOut, false, true, false, "copy does not prove source immutability", true, "portable", "privileged collector", "REJECTED AS SOLE GUARD"},
	}
}
