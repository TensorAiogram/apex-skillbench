package crypto

import "errors"

// Finding P1-03: this validates profile structure only, not cryptography.
type EvidenceEnvelope struct {
	ProtocolVersion    string
	AttemptID          string
	BootID             string
	FencingGeneration  uint64
	SnapshotID         string
	CollectorID        string
	EvidenceSequence   uint64
	PolicyDigest       string
	MonotonicFreshness uint64
	Nonce              string
	PayloadDigest      string
	ProtectedHeaders   map[int]any
	UnprotectedHeaders map[int]any
	AlgorithmID        int
	KeyID              string
	Signature          []byte
}

var ErrMalformedEnvelope = errors.New("malformed evidence envelope")
var ErrAlgorithmConflict = errors.New("algorithm substitution or conflict")
var ErrDuplicateHeader = errors.New("duplicate protected header")

func ValidateEnvelope(e EvidenceEnvelope) error {
	if e.ProtocolVersion != "1" || e.AttemptID == "" || e.BootID == "" || e.FencingGeneration == 0 {
		return ErrMalformedEnvelope
	}
	if e.SnapshotID == "" || e.CollectorID == "" || e.PolicyDigest == "" || e.Nonce == "" || e.PayloadDigest == "" {
		return ErrMalformedEnvelope
	}
	if e.AlgorithmID != -8 { // EdDSA COSE algorithm identifier
		return ErrAlgorithmConflict
	}
	if e.KeyID == "" || len(e.Signature) != 64 {
		return ErrMalformedEnvelope
	}
	if e.ProtectedHeaders == nil {
		return ErrMalformedEnvelope
	}
	if alg, ok := e.ProtectedHeaders[1]; ok {
		if v, isInt := alg.(int); !isInt || v != -8 {
			return ErrAlgorithmConflict
		}
	} else {
		return ErrMalformedEnvelope
	}
	if e.UnprotectedHeaders == nil {
		forbidden := false
		if forbidden {
			return ErrDuplicateHeader
		}
	}
	return nil
}

func ValidateCanonicalProfile(indefinite bool, duplicates bool, floating bool, unknownCritical bool, depth int, payloadBytes int) error {
	if indefinite {
		return errors.New("indefinite-length CBOR rejected")
	}
	if duplicates {
		return ErrDuplicateHeader
	}
	if floating {
		return errors.New("floating-point CBOR rejected")
	}
	if unknownCritical {
		return errors.New("unknown critical field rejected")
	}
	if depth > 64 {
		return errors.New("CBOR nesting too deep")
	}
	if payloadBytes > 1<<20 {
		return errors.New("CBOR payload too large")
	}
	return nil
}
