package workbench

import (
	"sync"

	"motty/internal/configstore"
)

// A save after a change (a tab switched, a tab closed, a setting moved) does not
// write on the window thread. The window takes a snapshot and hands it to one
// writer goroutine, which commits the newest snapshot it is holding; snapshots
// that arrive while a commit runs replace each other, so a burst of changes is
// one write. The window never waits for the disk.
//
// What the writer reads and changes is the window's persisted state: the store,
// the base the next write is a patch of, and the last snapshot written. Only
// the writer touches it while a save is queued or running, and the window is the
// only thing that queues one. Any other code on the window thread reaches that
// state through the accessors below (store, base, lastSaved, hasSaved), which
// first wait for the writer to go idle and apply what it finished; once they
// return nothing runs until the window queues another save. What a commit
// changes on the window itself (the status line, the notes' failure notice, the
// sync a change asks for, the other windows) is applied on the window thread,
// never by the writer.
//
// A window without an application loop to post results to (a test, a headless
// state) writes in the calling thread, as it always did: saveWithResult.

// persisted is what the store holds as far as this window knows.
type persisted struct {
	// store is the configuration store; it is set when the window is made and
	// never replaced, so comparing it with nil needs no wait (hasStore).
	store *configstore.Store
	// base is what this window last read from or wrote to the store.
	base     *configBase
	defaults configDefaults
	// last is the last state written, to skip a save that would write the same
	// bytes. has tells a zero value from no save yet.
	last savedState
	has  bool
}

// saveOutcome is what one commit did, for the window thread to act on.
type saveOutcome struct {
	// wrote is false for a save that found nothing to write.
	wrote        bool
	seq, snippet uint64
	changes      []savedFieldChange
	// shared says records every window shows were written; stored says the store
	// took anything at all, which is what the other windows read back for.
	shared, stored bool
	err            error
	after          []func(error)
}

type savedCatalog struct {
	hosts []savedHost
	steps map[string]savedLoginSteps
}

type queuedSave struct {
	snapshot       savedState
	seq, snippet   uint64
	finish         bool
	syncAuto       bool
	keepSyncManual bool
	after          []func(error)
}

// persistQueue is the writer goroutine's inbox. The zero value is ready.
type persistQueue struct {
	mu   sync.Mutex
	idle *sync.Cond // signalled when the writer has nothing queued and is not committing
	// pending is the newest snapshot not yet committed.
	pending *queuedSave
	// The window alone updates these fields.
	catalog savedCatalog
	seq     uint64
	running bool
	// done are commits finished and not yet applied; failing says the last one
	// failed, so the first success after it is reported to clear the notice.
	done    []saveOutcome
	failing bool
	// applying is set while the window thread applies done, which only it reads.
	applying bool
}

// hasStore reports whether the window has a configuration store.
func (state *State) hasStore() bool { return state.persisted.store != nil }

// store is the configuration store, after any queued save has been written.
func (state *State) store() *configstore.Store {
	state.settleSaves()
	return state.persisted.store
}

// base is what the window last read from or wrote to the store, after any queued
// save has been written.
func (state *State) base() *configBase {
	state.settleSaves()
	return state.persisted.base
}

// setBase replaces the base after the window read the store again.
func (state *State) setBase(base *configBase) {
	state.settleSaves()
	state.persist.catalog = savedCatalog{}
	state.persisted.base = base
}

// lastSaved is the last state written; the caller may edit it in place.
func (state *State) lastSaved() *savedState {
	state.settleSaves()
	return &state.persisted.last
}

// hasSaved reports whether a state has been written yet.
func (state *State) hasSaved() bool {
	state.settleSaves()
	return state.persisted.has
}

// forgetSaved makes the next save compare against nothing.
func (state *State) forgetSaved() {
	state.settleSaves()
	state.persist.catalog = savedCatalog{}
	state.persisted.has = false
}

// recordSaved says snapshot is what the store now holds.
func (state *State) recordSaved(snapshot savedState) {
	state.settleSaves()
	state.persist.catalog = savedCatalog{snapshot.Hosts, snapshot.LoginSteps}
	state.persisted.last, state.persisted.has = snapshot, true
}

// asyncSaves reports whether saves are written off the window thread: only a
// window the application drives, which has a way to post the result back.
func (state *State) asyncSaves() bool {
	return state.post != nil && !state.closed
}

// queueSave hands snapshot to the writer, starting it if it is idle.
func (state *State) queueSave(snapshot savedState) {
	state.queueSaveWith(snapshot, false, state.sync.pendingAutoSeq != 0, nil)
}

// queueSaveSyncAuto hands a snapshot containing an explicit automatic-sync
// toggle to the writer and runs done on the window thread once the commit settles.
func (state *State) queueSaveSyncAuto(snapshot savedState, done func(error)) uint64 {
	return state.queueSaveWith(snapshot, true, false, done)
}

func (state *State) queueSaveWith(snapshot savedState, syncAuto, keepSyncManual bool, done func(error)) uint64 {
	queue := &state.persist
	queue.mu.Lock()
	queue.seq++
	seq := queue.seq
	var after []func(error)
	if queue.pending != nil {
		after = queue.pending.after
		if queue.pending.syncAuto && !syncAuto {
			if queue.pending.snapshot.Sync != nil && snapshot.Sync != nil {
				snapshot.Sync.Manual = queue.pending.snapshot.Sync.Manual
			}
			syncAuto = true
			keepSyncManual = false
		}
	}
	if done != nil {
		after = append(after, done)
	}
	queue.catalog = savedCatalog{snapshot.Hosts, snapshot.LoginSteps}
	queue.pending = &queuedSave{
		snapshot:       snapshot,
		seq:            seq,
		snippet:        state.snippets.inline.saveSeq,
		finish:         state.snippets.inline.dirty || state.sshSync.pending,
		syncAuto:       syncAuto,
		keepSyncManual: keepSyncManual,
		after:          after,
	}
	start := !queue.running
	queue.running = true
	queue.mu.Unlock()
	if start {
		post, invalidate := state.post, state.options.Invalidate
		go queue.writeSaves(&state.persisted, func() {
			post(func() {
				if state.callbacksClosed.Load() {
					return
				}
				state.drainSaved()
				if invalidate != nil {
					invalidate()
				}
			})
		})
	}
	return seq
}

// writeSaves commits what is queued until nothing is, then returns. It is the
// only place the persisted state is used off the window thread.
func (queue *persistQueue) writeSaves(p *persisted, reportDone func()) {
	for {
		queue.mu.Lock()
		snapshot := queue.pending
		queue.pending = nil
		if snapshot == nil {
			queue.running = false
			if queue.idle != nil {
				queue.idle.Broadcast()
			}
			queue.mu.Unlock()
			return
		}
		queue.mu.Unlock()

		if snapshot.keepSyncManual && p.has && p.last.Sync != nil && snapshot.snapshot.Sync != nil {
			snapshot.snapshot.Sync.Manual = p.last.Sync.Manual
		}
		outcome := p.commit(snapshot.snapshot)
		outcome.seq, outcome.snippet, outcome.after = snapshot.seq, snapshot.snippet, snapshot.after

		queue.mu.Lock()
		report := outcome.err != nil || outcome.wrote || queue.failing
		queue.failing = outcome.err != nil
		report = report || snapshot.finish || len(outcome.after) > 0
		wake := report && len(queue.done) == 0
		if report {
			queue.done = append(queue.done, outcome)
		}
		queue.mu.Unlock()
		if wake {
			reportDone()
		}
	}
}

// settleSaves waits until the writer has written everything queued, then applies
// what it finished. It runs on the window thread.
func (state *State) settleSaves() {
	queue := &state.persist
	queue.mu.Lock()
	if queue.pending != nil || queue.running {
		if queue.idle == nil {
			queue.idle = sync.NewCond(&queue.mu)
		}
		for queue.pending != nil || queue.running {
			queue.idle.Wait()
		}
	}
	waiting := len(queue.done) > 0
	queue.mu.Unlock()
	if waiting {
		state.drainSaved()
	}
}

// drainSaved applies the commits the writer finished, in order, on the window
// thread. A save applied here may read the store again, which settles and so
// calls this; the outer call picks up whatever that left.
func (state *State) drainSaved() {
	queue := &state.persist
	if queue.applying {
		return
	}
	queue.applying = true
	defer func() { queue.applying = false }()
	for {
		queue.mu.Lock()
		batch := queue.done
		queue.done = nil
		queue.mu.Unlock()
		if len(batch) == 0 {
			return
		}
		for _, outcome := range batch {
			state.applySaved(outcome)
		}
	}
}

// applySaved does on the window what a synchronous save does after it commits:
// the status line, a conflict another window caused, the sync and the other
// windows a shared change asks for, and the notes' notices.
func (state *State) applySaved(outcome saveOutcome) {
	previous := state.status
	err := state.finishCommit(outcome, true, true)
	err = state.recoverConflict(err, previous, true, true)
	if outcome.seq == state.persist.seq {
		// An older successful commit cannot cancel a later inline edit.
		state.afterSave(err, true, outcome.snippet)
	}
	// Conflict recovery saves changes from the live window. It may succeed
	// without replaying the explicit preference held in the queued snapshot.
	for _, done := range outcome.after {
		done(outcome.err)
	}
}

// saveRefused reports whether this save must take the synchronous path, which
// handles a refusal (a locked profile, a state from a newer build, a store held
// back) without writing.
func (state *State) saveRefused() bool {
	return state.appAccessBlocked() || state.saveBlocked || state.persisted.store == nil || state.pauseSave > 0
}
