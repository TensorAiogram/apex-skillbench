package experiment

import (
	"fmt"
	"time"
)

var validTransitions = map[Status]map[Status]bool{
	StatusDraft:     {StatusValidated: true},
	StatusValidated: {StatusActivated: true},
	StatusActivated: {},
}

func ValidTransition(from, to Status) bool {
	if next, ok := validTransitions[from]; ok {
		return next[to]
	}
	return false
}

func (s *ExperimentState) Transition(to Status, at time.Time) error {
	if !ValidTransition(s.Status, to) {
		return fmt.Errorf("invalid experiment state transition %s -> %s", s.Status, to)
	}
	s.Status = to
	s.UpdatedAt = at.UTC()
	return nil
}
