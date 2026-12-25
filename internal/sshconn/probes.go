package sshconn

import (
	"context"
	"errors"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

const (
	// auxiliaryProbeSettle bounds how long a connection whose transport has
	// ended waits for its optional probes to report. A refused probe and the
	// disconnect it provokes are woken by the same transport error, so a report
	// can arrive a moment after the connection's own end.
	auxiliaryProbeSettle = 250 * time.Millisecond
	// auxiliaryProbeWindow is how soon after a failed probe the transport must
	// end for the failure to explain it. A probe that failed long before an
	// ordinary network loss says nothing about that loss.
	auxiliaryProbeWindow = 3 * time.Second
)

// auxiliaryProbes tracks the optional command sessions opened beside the user's
// shell. Some gateways permit only an interactive login and answer any of them
// by ending the whole connection, so this is how such a server is recognized.
// One transport has one set, however many tabs share it: the server's answer is
// about the connection, not the tab.
type auxiliaryProbes struct {
	mu       sync.Mutex
	inFlight int
	failedAt time.Time
	// answered is set once the server ran a probe command. A server that does
	// that permits command sessions, so a later end of the transport is the
	// link's, however recently a probe failed.
	answered bool
	// refused is set once the server refused one of the optional command
	// probes (for example an exec request or its session channel). It withholds
	// later command sessions on the same transport; it does not prove file
	// transports are refused, since a bastion may deny exec while serving SFTP.
	refused bool
	// cUTF8Known/cUTF8Supported cache the one-time probe checking whether the
	// remote host supports the fallback LC_CTYPE=C.UTF-8 locale.
	cUTF8Known     bool
	cUTF8Supported bool
	changed        chan struct{}
}

func newAuxiliaryProbes() *auxiliaryProbes {
	return &auxiliaryProbes{changed: make(chan struct{}, 1)}
}

// begin records a probe that is about to be sent.
func (probes *auxiliaryProbes) begin() {
	probes.mu.Lock()
	probes.inFlight++
	probes.mu.Unlock()
}

// end records how a probe ended: failure is what the server did to it, nil when
// it finished without a verdict, and answered reports that the server ran it.
// It reports whether this is the first probe the server ran and whether this
// probe newly recorded a refusal.
func (probes *auxiliaryProbes) end(failure error, answered bool) (first, refused bool) {
	probes.mu.Lock()
	probes.inFlight--
	if failure != nil {
		probes.failedAt = time.Now()
		if errors.Is(failure, ErrCommandRefused) && !probes.refused {
			probes.refused = true
			refused = true
		}
	}
	if answered && !probes.answered {
		probes.answered = true
		first = true
	}
	probes.mu.Unlock()
	select {
	case probes.changed <- struct{}{}:
	default:
	}
	return first, refused
}

// hasRefused reports whether the server refused an optional command probe on
// this transport.
func (probes *auxiliaryProbes) hasRefused() bool {
	if probes == nil {
		return false
	}
	probes.mu.Lock()
	defer probes.mu.Unlock()
	return probes.refused
}

// settle waits, bounded, for probes that a dead transport is still waking, and
// reports whether one failed recently enough to have ended it.
func (probes *auxiliaryProbes) settle(limit time.Duration) bool {
	timer := time.NewTimer(limit)
	defer timer.Stop()
	for {
		probes.mu.Lock()
		if probes.answered {
			probes.mu.Unlock()
			return false
		}
		failed, idle := probes.failedRecentlyLocked(), probes.inFlight == 0
		probes.mu.Unlock()
		if failed {
			return true
		}
		if idle {
			return false
		}
		select {
		case <-probes.changed:
		case <-timer.C:
			probes.mu.Lock()
			failed = probes.failedRecentlyLocked()
			probes.mu.Unlock()
			return failed
		}
	}
}

// failedRecentlyLocked reports whether a probe failed within the window that
// lets it explain a disconnect. The caller holds probes.mu. A server that has
// run one probe is not refusing them.
func (probes *auxiliaryProbes) failedRecentlyLocked() bool {
	return !probes.answered && !probes.failedAt.IsZero() && time.Since(probes.failedAt) <= auxiliaryProbeWindow
}

// endProbeCommand records how one of the connection's own probe commands ended
// and publishes the first answer the server gave, so that the owner learns this
// host permits command sessions while the connection is still up.
func (conn *Conn) endProbeCommand(failure error, answered bool) {
	first, refused := conn.probeState().end(failure, answered)
	if !first && !refused {
		return
	}
	conn.update(func(status *Status) {
		if first {
			status.ProbesAnswered = true
		}
		if refused {
			status.ProbeRefused = true
		}
	})
}

// probeState is the probe set of the transport this Conn uses: its own, or the
// owner's when the Conn shares one.
func (conn *Conn) probeState() *auxiliaryProbes {
	if conn.owner != nil {
		return conn.owner.probes
	}
	return conn.probes
}

// probeOutcome classifies how a probe command ended. The server answered when
// the command ran, whatever its exit status: only a server that permits command
// sessions reports one. Client-side timeouts and cancellations are no verdict,
// so they are not mistaken for a server refusing auxiliary probes.
func probeOutcome(ctx, connCtx context.Context, err error) (failure error, answered bool) {
	if err == nil {
		return nil, true
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		return nil, true
	}
	return probeFailure(ctx, connCtx, err), false
}

// probeFailure filters out client-side timeouts and cancellations so they are
// not mistaken for a server refusing auxiliary probes.
func probeFailure(ctx, connCtx context.Context, err error) error {
	if err == nil || errors.Is(err, ErrCanceled) {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		return nil
	}
	if connCtx != nil && connCtx.Err() != nil {
		return nil
	}
	return err
}
