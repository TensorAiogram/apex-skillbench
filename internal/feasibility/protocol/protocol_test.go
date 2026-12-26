package protocol

import "testing"

func TestLegacyProtocolStateTable(t *testing.T) {
	valid := [][2]State{
		{StatePrepared, StateIntentDurable},
		{StateIntentDurable, StateTPMAdvancementRequested},
		{StateTPMAdvancementRequested, StateTPMAdvancementConfirmed},
		{StateTPMAdvancementConfirmed, StateEffectAuthorized},
		{StateEffectAuthorized, StateEffectStarted},
		{StateEffectStarted, StateEffectObserved},
		{StateEffectObserved, StateCompletionDurable},
	}
	for _, pair := range valid {
		if err := ValidateTransition(pair[0], pair[1]); err != nil {
			t.Fatalf("valid transition rejected: %s -> %s: %v", pair[0], pair[1], err)
		}
	}
	for _, pair := range [][2]State{{StatePrepared, StateEffectObserved}, {StateCompletionDurable, StateEffectStarted}, {StateQuarantined, StateEffectStarted}} {
		if err := ValidateTransition(pair[0], pair[1]); err == nil {
			t.Fatalf("prohibited transition accepted: %s -> %s", pair[0], pair[1])
		}
	}
}
