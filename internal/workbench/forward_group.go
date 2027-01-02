package workbench

import (
	"time"

	"motty/internal/portforward"
)

// Port forwards live in the process, not in one window: the windows of a Group
// share the saved rules, and a listener or remote bind can exist only once.
// The window that starts a forward owns its runtime; the other windows mirror
// its display state and delegate stop/edit/remove to the owner.

// forwardShare is the live state of one forward rule owned by a window of the
// process. Other windows of the same Group copy its display fields and never
// start a second listener or remote bind for the same rule.
type forwardShare struct {
	owner         *State
	config        forwardRecord
	runner        *portforward.Forward
	pending       bool
	starting      bool
	adbActive     bool
	status        forwardStatus
	detail        string
	lastError     string
	runnerVersion uint64
	listenerURL   string
}

// active reports whether the owner has a listener, a waiting bind, or a start
// in flight for the rule.
func (share forwardShare) active() bool {
	return share.runner != nil || share.pending || share.starting || share.adbActive
}

// forwardConfigSnapshot keeps only the saved configuration of a forward for
// conflict checks between windows.
func forwardConfigSnapshot(forward forwardRecord) forwardRecord {
	forward.runner = nil
	forward.runnerVersion = 0
	forward.sessionID = 0
	forward.pending = false
	forward.starting = false
	forward.startID = 0
	forward.reviveSessionID = 0
	forward.lastError = ""
	forward.refusedNotified = false
	forward.status = forwardStopped
	forward.detail = ""
	forward.cells = [4]string{}
	forward.mirrorOwner = nil
	forward.adbActive = false
	forward.adbSerial = ""
	forward.adbRun = nil
	forward.adbActivatedAt = time.Time{}
	return forward
}

// publishForward stores this window's runtime state for the rest of the
// process and refreshes the other windows that show the same rule. When the
// forward is no longer active the share is dropped, unless another window owns
// it.
func (group *Group) publishForward(forward forwardRecord, owner *State) {
	if group == nil || forward.ID == 0 || owner == nil {
		return
	}
	active := forwardRunnerActive(&forward)
	var share *forwardShare
	if active {
		share = &forwardShare{
			owner: owner, config: forwardConfigSnapshot(forward),
			runner: forward.runner, pending: forward.pending, starting: forward.starting, adbActive: forward.adbActive,
			status: forward.status, detail: forward.detail, lastError: forward.lastError,
			runnerVersion: forward.runnerVersion, listenerURL: forward.listenerURL(),
		}
	}
	group.mu.Lock()
	if group.forwardShares == nil {
		group.forwardShares = make(map[uint32]*forwardShare)
	}
	existing := group.forwardShares[forward.ID]
	changed := active
	switch {
	case active:
		group.forwardShares[forward.ID] = share
	case existing != nil && existing.owner == owner:
		delete(group.forwardShares, forward.ID)
		changed = true
	}
	if !changed {
		group.mu.Unlock()
		return
	}
	members := append([]*State(nil), group.members...)
	group.mu.Unlock()
	for _, member := range members {
		if member == nil || member == owner || member.closed || member.callbacksClosed.Load() {
			continue
		}
		member.syncSharedForwards()
		if member.options.Invalidate != nil {
			member.options.Invalidate()
		}
	}
}

// forwardShareByID returns a copy of the active runtime of one forward rule.
func (group *Group) forwardShareByID(id uint32) (forwardShare, bool) {
	if group == nil || id == 0 {
		return forwardShare{}, false
	}
	group.mu.Lock()
	defer group.mu.Unlock()
	share := group.forwardShares[id]
	if share == nil || !share.active() {
		return forwardShare{}, false
	}
	return *share, true
}

// activeForwardShares returns copies of every active forward rule in the
// process, for conflict checks from another window.
func (group *Group) activeForwardShares() []forwardShare {
	if group == nil {
		return nil
	}
	group.mu.Lock()
	defer group.mu.Unlock()
	shares := make([]forwardShare, 0, len(group.forwardShares))
	for _, share := range group.forwardShares {
		if share != nil && share.active() {
			shares = append(shares, *share)
		}
	}
	return shares
}

func (state *State) forwardShareFor(id uint32) (forwardShare, bool) {
	if state == nil || state.options.Group == nil {
		return forwardShare{}, false
	}
	return state.options.Group.forwardShareByID(id)
}

// forwardOwnedElsewhere reports whether another window of this process owns
// the rule's live listener or bind.
func (state *State) forwardOwnedElsewhere(forward *forwardRecord) bool {
	if forward.sessionOnly {
		return false
	}
	share, ok := state.forwardShareFor(forward.ID)
	return ok && share.owner != nil && share.owner != state
}

// forwardActive reports whether a forward runs, waits for its host, or asks
// the server for its listener, in this window or another window of the
// process.
func (state *State) forwardActive(forward *forwardRecord) bool {
	if forwardRunnerActive(forward) {
		return true
	}
	_, ok := state.forwardShareFor(forward.ID)
	return ok
}

// forwardListenerURL returns the browser address for a local forward that is
// listening, whether this window or another window of the process owns it.
func (state *State) forwardListenerURL(forward *forwardRecord) string {
	if forward.Mode == portforward.ModeADBForward && forward.adbActive {
		return forward.listenerURL()
	}
	if forward.runner != nil {
		return forward.listenerURL()
	}
	if share, ok := state.forwardShareFor(forward.ID); ok && share.owner != state {
		return share.listenerURL
	}
	return ""
}

func (state *State) publishForward(forward *forwardRecord) {
	if state == nil || state.options.Group == nil || forward == nil || forward.sessionOnly {
		return
	}
	state.options.Group.publishForward(*forward, state)
}

// syncSharedForwards updates this window's rows with the live state of
// forwards owned by other windows of the process, and clears a mirrored row
// once that state is no longer active.
func (state *State) syncSharedForwards() {
	if state == nil {
		return
	}
	for index := range state.forwards {
		forward := &state.forwards[index]
		share, shared := state.forwardShareFor(forward.ID)
		if shared && share.owner != state {
			forward.mirrorOwner = share.owner
			forward.status = share.status
			forward.detail = share.detail
			forward.lastError = share.lastError
			forward.runnerVersion = share.runnerVersion
			continue
		}
		if forward.mirrorOwner != nil {
			forward.mirrorOwner = nil
			forward.runnerVersion = 0
			forward.lastError = ""
			forward.detail = ""
			forward.refresh(state.messages, state.forwardHostAvailable(*forward))
		}
	}
}

// stopForwardRuntime stops the listener of a forward that is about to be
// changed or removed, whichever window of the process owns it.
func (state *State) stopForwardRuntime(forward *forwardRecord) {
	if forward == nil {
		return
	}
	if share, ok := state.forwardShareFor(forward.ID); ok && share.owner != nil && share.owner != state {
		if ownerForward, found := share.owner.forwardByIDPointer(forward.ID); found {
			share.owner.stopForwardRuntime(ownerForward)
		}
		return
	}
	tunnelID := forward.sessionID
	forward.stop()
	state.publishForward(forward)
	state.releaseForwardTunnel(tunnelID)
}
