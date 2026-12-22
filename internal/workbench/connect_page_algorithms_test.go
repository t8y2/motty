package workbench

import (
	"fmt"
	"slices"
	"testing"

	"golang.org/x/crypto/ssh"

	"motty/internal/sshconn"
)

func negotiationFailure(t *testing.T, what string, peer ...string) error {
	t.Helper()
	return fmt.Errorf("ssh: handshake failed: %w", &ssh.AlgorithmNegotiationError{
		What:                what,
		SupportedAlgorithms: []string{ssh.KeyAlgoED25519},
		RequestedAlgorithms: peer,
	})
}

// A legacy device that only offers ssh-dss cannot be reached with the
// defaults. The failure page offers the compatibility algorithms in one click
// and remembers the choice on that host, without replacing a list the user set
// on purpose.
func TestNegotiationFailureOffersCompatibleAlgorithmsRetry(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseFailed
		s.Err = negotiationFailure(t, "host key", ssh.InsecureKeyAlgoDSA)
	})
	state.Wake()

	session := &state.sessions[0]
	if !state.offersCompatibleAlgorithmsRetry(session) {
		t.Fatal("the failure page does not offer the compatibility retry")
	}
	canvas, texts := paintedTexts(state)
	if _, ok := hitByID(canvas, hitConnCompatibleAlgorithms); !ok {
		t.Fatalf("the compatibility retry button is missing: %q", texts)
	}
	if !contains(texts, state.messages.ConnCompatibleAlgorithms) || !contains(texts, state.messages.ConnRetry) {
		t.Fatalf("the failure page misses its actions: %q", texts)
	}

	dialed := len(world.conns)
	state.Click(hitConnCompatibleAlgorithms)
	if len(world.conns) != dialed+1 {
		t.Fatalf("the compatibility retry dialed %d connections, want one more", len(world.conns)-dialed)
	}
	index := state.hostIndex(session.HostID)
	if index < 0 {
		t.Fatal("the host is not saved")
	}
	if mode := state.hosts[index].algoMode(); mode != algoCompatible {
		t.Fatalf("the host saved algorithm mode %v, want compatible", mode)
	}
	if mode := session.host.algoMode(); mode != algoCompatible {
		t.Fatalf("the next connection used algorithm mode %v, want compatible", mode)
	}
	algorithms := world.configs[len(world.configs)-1].Algorithms[sshconn.EndpointKey(session.host.Address, session.host.Port)]
	if !slices.Contains(algorithms.HostKeys, ssh.InsecureKeyAlgoDSA) {
		t.Fatalf("the retry did not offer ssh-dss: %+v", algorithms)
	}
	if state.offersCompatibleAlgorithmsRetry(session) {
		t.Fatal("a host already on compatible algorithms was offered the retry again")
	}
}

func TestCompatibleAlgorithmsRetryIsNotOfferedWhenItCannotHelp(t *testing.T) {
	for _, test := range []struct {
		name string
		err  error
		mode *hostAlgo
	}{
		{"unimplemented MAC", negotiationFailure(t, "client to server MAC", "umac-64-etm@openssh.com"), nil},
		{"compression", negotiationFailure(t, "client to server compression", "zlib@openssh.com"), nil},
		{"compatible already chosen", negotiationFailure(t, "host key", ssh.InsecureKeyAlgoDSA), &hostAlgo{mode: algoCompatible}},
		{"custom list", negotiationFailure(t, "host key", ssh.InsecureKeyAlgoDSA), &hostAlgo{mode: algoCustom, list: ssh.KeyAlgoED25519}},
	} {
		t.Run(test.name, func(t *testing.T) {
			world, options := newWorld(t)
			state := newTestState(t, options)
			if test.mode != nil {
				state.hosts[0].Algo = &hostAlgo{mode: test.mode.mode, list: test.mode.list}
			}
			fake := connect(t, state, world)
			fake.set(func(s *sshconn.Status) {
				s.Phase = sshconn.PhaseFailed
				s.Err = test.err
			})
			state.Wake()

			session := &state.sessions[0]
			if state.offersCompatibleAlgorithmsRetry(session) {
				t.Fatal("offered a retry the compatibility algorithms cannot help with")
			}
			canvas, texts := paintedTexts(state)
			if _, ok := hitByID(canvas, hitConnCompatibleAlgorithms); ok {
				t.Fatalf("the compatibility retry button is painted: %q", texts)
			}
			if _, ok := hitByID(canvas, hitConnRetry); !ok {
				t.Fatal("the ordinary retry is missing")
			}
		})
	}
}

// When the jump host is the one that cannot negotiate, the retry changes that
// jump host instead of the destination the user opened.
func TestNegotiationFailureAtAJumpHostRetriesTheJumpHost(t *testing.T) {
	world, options := newWorld(t)
	state := newTestState(t, options)
	target, jump := state.hosts[0], state.hosts[1]
	state.proxies = []proxyRecord{{ID: 1, TargetID: target.ID, JumpID: jump.ID}}
	fake := connect(t, state, world)
	fake.set(func(s *sshconn.Status) {
		s.Phase = sshconn.PhaseFailed
		s.Err = negotiationFailure(t, "host key", ssh.InsecureKeyAlgoDSA)
		s.EndpointRole = sshconn.EndpointProxyJump
		s.Endpoint = sshconn.Endpoint{Host: jump.Address, Port: jump.Port, User: jump.User}
	})
	state.Wake()

	session := &state.sessions[0]
	if !state.offersCompatibleAlgorithmsRetry(session) {
		t.Fatal("the jump negotiation failure did not offer the compatibility retry")
	}
	dialed := len(world.conns)
	state.Click(hitConnCompatibleAlgorithms)
	if len(world.conns) != dialed+1 {
		t.Fatalf("the compatibility retry dialed %d connections, want one more", len(world.conns)-dialed)
	}
	targetIndex, jumpIndex := state.hostIndex(target.ID), state.hostIndex(jump.ID)
	if targetIndex < 0 || jumpIndex < 0 {
		t.Fatal("the route hosts are not saved")
	}
	if mode := state.hosts[targetIndex].algoMode(); mode != algoDefault {
		t.Fatalf("the destination's algorithm mode changed to %v", mode)
	}
	if mode := state.hosts[jumpIndex].algoMode(); mode != algoCompatible {
		t.Fatalf("the jump host's algorithm mode is %v, want compatible", mode)
	}
	algorithms := world.configs[len(world.configs)-1].Algorithms[sshconn.EndpointKey(jump.Address, jump.Port)]
	if !slices.Contains(algorithms.HostKeys, ssh.InsecureKeyAlgoDSA) {
		t.Fatalf("the retry did not offer ssh-dss to the jump host: %+v", algorithms)
	}
}
