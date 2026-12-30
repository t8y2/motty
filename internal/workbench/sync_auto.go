package workbench

import (
	"errors"
	"time"

	"motty/internal/backup"
	"motty/internal/cloudsync"
	"motty/internal/sftpsync"
	"motty/internal/vault"
)

// Syncing by itself. A change to anything that is shared, or to a saved
// password, starts a sync a few seconds later, so a burst of edits is sent once.
// The application also syncs once when it starts, to pick up what the other
// computers did meanwhile. There is no timer between those: an application with
// nothing to say to the server holds no timer and does no work, and what another
// computer changed arrives the next time this one syncs.

const (
	// syncDelayDefault is how long a change waits for more before it is sent.
	syncDelayDefault = 5 * time.Second
	// syncRetryBaseDefault is the wait before the first retry of a failed sync;
	// each further failure doubles it, up to syncRetryMax.
	syncRetryBaseDefault = 30 * time.Second
	syncRetryMax         = 30 * time.Minute
)

// scheduleSync asks for a sync soon. Windows of one process share the work: the
// first one does it, and the others hand their changes to it.
func (state *State) scheduleSync() {
	if state.sync.holdBack {
		return
	}
	leader := state.syncLeader()
	if leader != state {
		leader.scheduleSync()
		return
	}
	if state.syncScope.empty() {
		// Every category is closed: there is nothing to send or receive, so a
		// change here must not open a request or keep a timer.
		return
	}
	state.scheduleSFTPServerPublish()
	delay := state.syncDelay
	if state.sync.kind == syncSFTP && delay == syncDelayDefault {
		delay = sftpSyncDelayDefault
	}
	switch {
	case state.closed || !state.sync.configured() || state.sync.manual:
	case state.sync.working:
		state.sync.again = true
	case state.sync.timer == nil:
		state.armSyncTimer(delay)
	case state.sync.retries > 0:
		// A change while a failed sync waits to be retried is worth trying now.
		state.armSyncTimer(delay)
	}
}

// requestSync is scheduleSync from any goroutine, for a change the vault made. The
// vault is shared by the windows, so the window that set its stamper may be gone;
// then the oldest window still open takes the request.
func (state *State) requestSync() {
	target := state
	if state.callbacksClosed.Load() && state.options.Group != nil {
		target = state.options.Group.first()
	}
	if target != nil {
		target.aiPost(func(state *State) { state.scheduleSync() })
	}
}

// armSyncTimer starts the one pending sync.
func (state *State) armSyncTimer(delay time.Duration) {
	state.stopSyncTimer()
	epoch := state.syncEpoch
	state.sync.timer = time.AfterFunc(delay, func() {
		state.aiPost(func(state *State) {
			if state.syncEpoch != epoch {
				return
			}
			state.sync.timer = nil
			state.autoSync()
		})
	})
}

func (state *State) stopSyncTimer() {
	if state.sync.timer != nil {
		state.sync.timer.Stop()
		state.sync.timer = nil
	}
}

// autoSync is a sync nobody asked for.
func (state *State) autoSync() {
	if state.closed || !state.sync.configured() || state.sync.manual {
		return
	}
	if state.sync.working {
		// A request can start after the timer was armed. Keep the scheduled
		// work for when the current request releases the sync slot.
		state.sync.again = true
		return
	}
	state.runSync(true)
}

// syncLeader is the window that syncs for the process.
func (state *State) syncLeader() *State {
	if group := state.options.Group; group != nil {
		if leader := group.first(); leader != nil {
			return leader
		}
	}
	return state
}

// reloadOtherWindows brings the other windows' shared data up to date after a
// sync took records in.
func (state *State) reloadOtherWindows() {
	if state.options.Group == nil {
		return
	}
	for _, window := range state.options.Group.windows() {
		if window != state && !window.closed && window.hasStore() {
			_ = window.reloadShared()
		}
	}
}

// syncRetryable says whether trying again later could help: a network that was
// down can come back, a wrong password cannot.
func syncRetryable(err error) bool {
	var hostKeyErr *sftpsync.HostKeyError
	if errors.As(err, &hostKeyErr) {
		return false
	}
	switch {
	case errors.Is(err, cloudsync.ErrUnauthorized), errors.Is(err, cloudsync.ErrInsecure), errors.Is(err, cloudsync.ErrTooLarge),
		errors.Is(err, backup.ErrWrongPassword), errors.Is(err, backup.ErrNotBackup), errors.Is(err, backup.ErrTooNew),
		errors.Is(err, backup.ErrWeakPassword), errors.Is(err, vault.ErrNeedsConversion), errors.Is(err, vault.ErrTooLarge),
		errors.Is(err, sftpsync.ErrHostMissing), errors.Is(err, sftpsync.ErrInteractiveOnly),
		errors.Is(err, sftpsync.ErrNoCredentials), errors.Is(err, sftpsync.ErrUnsupportedAuth):
		return false
	}
	return true
}

// first is the oldest window still open.
func (group *Group) first() *State {
	for _, window := range group.windows() {
		if !window.callbacksClosed.Load() {
			return window
		}
	}
	return nil
}

// windows is a copy of the group's windows, oldest first.
func (group *Group) windows() []*State {
	group.mu.Lock()
	defer group.mu.Unlock()
	return append([]*State(nil), group.members...)
}
