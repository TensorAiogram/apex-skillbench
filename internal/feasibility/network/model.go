package network

import "errors"

type State string

const (
	NetworkPrepared         State = "PREPARED"
	NetworkNamespaceCreated State = "NAMESPACE_CREATED"
	InterfaceConfigured     State = "INTERFACE_CONFIGURED"
	RulesCommitted          State = "RULES_COMMITTED"
	IPv4Verified            State = "IPv4_VERIFIED"
	IPv6Verified            State = "IPv6_VERIFIED"
	NetworkReady            State = "NETWORK_READY"
	NetworkQuarantined      State = "NETWORK_QUARANTINED"
)

var transitions = map[State][]State{
	NetworkPrepared:         {NetworkNamespaceCreated, NetworkQuarantined},
	NetworkNamespaceCreated: {InterfaceConfigured, NetworkQuarantined},
	InterfaceConfigured:     {RulesCommitted, NetworkQuarantined},
	RulesCommitted:          {IPv4Verified, NetworkQuarantined},
	IPv4Verified:            {IPv6Verified, NetworkQuarantined},
	IPv6Verified:            {NetworkReady, NetworkQuarantined},
	NetworkReady:            {NetworkQuarantined},
	NetworkQuarantined:      {},
}

func CanTransition(from, to State) bool {
	for _, candidate := range transitions[from] {
		if candidate == to {
			return true
		}
	}
	return false
}

func Advance(from, to State, setupSuccess bool) error {
	if !setupSuccess {
		return errors.New("network setup failed")
	}
	if !CanTransition(from, to) {
		return errors.New("prohibited network transition")
	}
	return nil
}
