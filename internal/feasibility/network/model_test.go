package network

import "testing"

func TestAtomicNetworkSequence(t *testing.T) {
	sequence := []State{NetworkPrepared, NetworkNamespaceCreated, InterfaceConfigured, RulesCommitted, IPv4Verified, IPv6Verified, NetworkReady}
	for i := 1; i < len(sequence); i++ {
		if err := Advance(sequence[i-1], sequence[i], true); err != nil {
			t.Fatalf("valid transition rejected: %s -> %s: %v", sequence[i-1], sequence[i], err)
		}
	}
	if err := Advance(NetworkPrepared, NetworkReady, true); err == nil {
		t.Fatal("network setup bypass accepted")
	}
	if err := Advance(NetworkPrepared, NetworkQuarantined, false); err == nil {
		t.Fatal("failure should fail closed")
	}
}

func TestFailClosedSetup(t *testing.T) {
	for _, pair := range [][2]State{{InterfaceConfigured, RulesCommitted}, {RulesCommitted, IPv4Verified}, {IPv4Verified, IPv6Verified}} {
		if err := Advance(pair[0], pair[1], false); err == nil {
			t.Fatalf("failed setup advanced: %s -> %s", pair[0], pair[1])
		}
	}
}
