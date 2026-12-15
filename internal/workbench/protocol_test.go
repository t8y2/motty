package workbench

import (
	"context"
	"sync"
	"testing"
	"time"
)

// streamWorld replaces the opener of Telnet and serial streams with one that
// hands out fake shells (or an error), and records what was asked for.
type streamWorld struct {
	mu               sync.Mutex
	recordedRequests []streamRequest
	shells           []*fakeShell
	err              error
	hold             chan struct{} // when set, opening waits for it to close
}

func (world *streamWorld) install(state *State) {
	state.openStream = func(ctx context.Context, request streamRequest) (Shell, error) {
		world.mu.Lock()
		world.recordedRequests = append(world.recordedRequests, request)
		world.mu.Unlock()
		if world.hold != nil {
			select {
			case <-world.hold:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		if world.err != nil {
			return nil, world.err
		}
		shell := &fakeShell{done: make(chan struct{})}
		world.mu.Lock()
		world.shells = append(world.shells, shell)
		world.mu.Unlock()
		return shell, nil
	}
}

func (world *streamWorld) requests() []streamRequest {
	world.mu.Lock()
	defer world.mu.Unlock()
	return append([]streamRequest(nil), world.recordedRequests...)
}

func addStreamHost(state *State, host Host) Host {
	host.ID = state.nextHostID
	state.nextHostID++
	host.normalizeEndpoint()
	host.finish()
	state.hosts = append(state.hosts, host)
	state.selectedHostID = host.ID
	state.hostDataChanged()
	return host
}

func waitUntil(t *testing.T, state *State, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if done() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}
