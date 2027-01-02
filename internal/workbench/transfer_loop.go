package workbench

import (
	"errors"
	"log"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/trzsz"
	"motty/internal/zmodem"
)

// progressSlot is the newest progress a transfer goroutine has published.
// The window copies it onto the card; the goroutine is the only writer.
type progressSlot struct {
	ptr atomic.Pointer[zmodem.Progress]
}

// transferLoop reads one shell and drives its transfer without waiting for the
// window to paint. The window only hears about progress and the ending.
type transferLoop struct {
	state      *State
	id         uint32
	shell      Shell
	engine     zmodem.Engine
	slot       *progressSlot
	trace      bool
	initial    []byte
	now        func() time.Duration
	lastActive time.Duration
	// closedAt is the clock when a finished transfer started waiting for the
	// closing "OO". closingMarked tells a clock that is still zero from "not yet".
	closedAt      time.Duration
	closingMarked bool

	poke     chan struct{}
	stopCh   chan struct{}
	cancelCh chan struct{}
	started  chan struct{}
	released chan struct{}

	stopOnce    sync.Once
	startOnce   sync.Once
	releaseOnce sync.Once

	halted       bool
	completed    bool
	closingArmed bool
}

func newTransferLoop(state *State, session *Session, shell Shell, initial []byte) *transferLoop {
	return &transferLoop{
		state:      state,
		id:         session.ID,
		shell:      shell,
		engine:     session.transfer.engine,
		slot:       session.transfer.progressSlot,
		trace:      zmodemDetailEnabled(),
		initial:    initial,
		now:        state.now,
		lastActive: state.now(),
		poke:       make(chan struct{}, 1),
		stopCh:     make(chan struct{}),
		cancelCh:   make(chan struct{}, 1),
		started:    make(chan struct{}),
		released:   make(chan struct{}),
	}
}

// stop tells the loop to drop the shell and waits until it has. The window
// then owns the engine and whatever bytes are still buffered.
func (loop *transferLoop) stop() {
	if loop == nil {
		return
	}
	loop.interrupt(errTransferStopped)
	loop.stopOnce.Do(func() { close(loop.stopCh) })
	<-loop.released
}

// interrupt frees the loop when it is blocked inside the engine, waiting for a
// slow disk to take a download, so a cancel or a stop reaches it at once.
func (loop *transferLoop) interrupt(err error) {
	if interrupter, ok := loop.engine.(interface{ Interrupt(error) }); ok {
		interrupter.Interrupt(err)
	}
}

// errTransferStopped is why a download that stop freed from the disk failed.
// stop runs when the tab closes or the shell goes away, never on a user's
// cancel, so it says what the window says for those.
var errTransferStopped = errors.New("the shell ended")

func (loop *transferLoop) cancel() {
	loop.interrupt(trzsz.ErrCancelled)
	select {
	case loop.cancelCh <- struct{}{}:
	default:
	}
	loop.wake()
}

func (loop *transferLoop) wake() {
	select {
	case loop.poke <- struct{}{}:
	default:
	}
}

func (loop *transferLoop) run() {
	defer loop.release()
	defer func() { loop.shell.WatchOutput(nil) }()
	defer loop.markStarted()

	loop.shell.WatchOutput(loop.wake)
	if _, tunnel := loop.shell.(*tunnelShell); tunnel {
		// The terminal holds nothing for a tunnel transfer, so the window need
		// not wait for the first write, which can wait on the remote.
		loop.markStarted()
	}
	loop.feed(loop.initial)
	loop.markStarted()

	timer := time.NewTimer(transferQuiet)
	defer timer.Stop()
	for {
		if loop.halted {
			return
		}
		if loop.readyToFinish() {
			loop.complete()
			return
		}
		if loop.engine.Finished() && !loop.closingArmed {
			loop.closingArmed = true
			timer.Reset(time.Second)
		}
		select {
		case <-loop.poke:
			loop.onPoke(timer)
		case <-timer.C:
			loop.onWallQuiet(timer)
		case <-loop.cancelCh:
			loop.engine.Cancel()
			loop.writeOut()
			loop.publish()
		case <-loop.stopCh:
			loop.drainFeed()
			return
		case <-loop.shell.Done():
			loop.onShellEnded()
			return
		}
	}
}

func (loop *transferLoop) onPoke(timer *time.Timer) {
	if loop.drainFeed() {
		loop.lastActive = loop.now()
		timer.Reset(transferQuiet)
	}
	if loop.halted {
		return
	}
	loop.applyQuiet(timer)
}

func (loop *transferLoop) onWallQuiet(timer *time.Timer) {
	if !loop.engine.Finished() {
		loop.applyQuiet(timer)
	}
	if loop.closingArmed {
		timer.Reset(time.Second)
		return
	}
	timer.Reset(transferQuiet)
}

// applyQuiet turns silence on the workbench clock into one timeout per quiet
// period. Wakes coalesce, so several missed periods arrive as one reading.
// The wall timer only wakes this loop; it is not a second clock.
func (loop *transferLoop) applyQuiet(timer *time.Timer) {
	now := loop.now()
	fired := false
	for now-loop.lastActive >= transferQuiet {
		if loop.engine.Finished() {
			break
		}
		loop.lastActive += transferQuiet
		loop.engine.Timeout()
		loop.writeOut()
		loop.publish()
		fired = true
	}
	if fired {
		timer.Reset(transferQuiet)
	}
}

func (loop *transferLoop) onShellEnded() {
	loop.drainFeed()
	if loop.halted {
		return
	}
	if !loop.engine.Finished() {
		loop.engine.Abort(errors.New("the shell ended"))
		loop.writeOut()
		loop.publish()
	}
	loop.complete()
}

// drainFeed pulls whatever the shell has and answers it. A write often makes
// the peer reply before this returns, and that reply is taken too.
func (loop *transferLoop) drainFeed() bool {
	fed := false
	for {
		select {
		case <-loop.stopCh:
			if buf := loop.shell.Drain(nil); len(buf) > 0 {
				loop.feed(buf)
			}
			loop.halted = true
			return true
		default:
		}
		select {
		case <-loop.cancelCh:
			loop.engine.Cancel()
			loop.writeOut()
			loop.publish()
			return true
		default:
		}
		buf := loop.shell.Drain(nil)
		if len(buf) == 0 {
			return fed
		}
		loop.feed(buf)
		fed = true
		if loop.engine.Finished() {
			return true
		}
	}
}

func (loop *transferLoop) feed(rx []byte) {
	if len(rx) > 0 {
		if loop.trace {
			log.Printf("motty: zmodem: session %d %s read %d bytes %s", loop.id, time.Now().Format("15:04:05.000"), len(rx), zmodemHexPrefix(rx))
		}
		loop.engine.Feed(rx)
	}
	loop.writeOut()
	loop.publish()
}

func (loop *transferLoop) writeOut() {
	out := loop.engine.TakeOutput(nil)
	if len(out) == 0 {
		return
	}
	if loop.trace {
		log.Printf("motty: zmodem: session %d %s write %d bytes %s", loop.id, time.Now().Format("15:04:05.000"), len(out), zmodemHexPrefix(out))
	}
	if !loop.shell.Write(out) {
		log.Printf("motty: zmodem: session %d: the shell refused %d bytes", loop.id, len(out))
		loop.engine.Abort(errTransferOutputRefused)
	}
}

func (loop *transferLoop) publish() {
	if loop.slot == nil {
		return
	}
	progress := loop.engine.Progress()
	loop.slot.ptr.Store(&progress)
}

func (loop *transferLoop) readyToFinish() bool {
	if loop.engine.Settled() {
		return true
	}
	if !loop.engine.Finished() {
		return false
	}
	if !loop.closingMarked {
		loop.closingMarked = true
		loop.closedAt = loop.now()
		return false
	}
	return loop.now()-loop.closedAt >= time.Second
}

func (loop *transferLoop) complete() {
	if loop.completed {
		return
	}
	loop.completed = true
	loop.shell.WatchOutput(nil)
	loop.release()
	id := loop.id
	loop.state.aiPost(func(state *State) {
		state.settleTransfer(id)
	})
}

func (loop *transferLoop) markStarted() {
	loop.startOnce.Do(func() { close(loop.started) })
}

func (loop *transferLoop) release() {
	loop.releaseOnce.Do(func() { close(loop.released) })
}

// publishTransferProgress copies the goroutine's latest progress onto the
// session for the card and the status listeners.
func (state *State) publishTransferProgress(session *Session) {
	if session == nil || session.transfer.progressSlot == nil {
		return
	}
	if snap := session.transfer.progressSlot.ptr.Load(); snap != nil {
		session.transfer.progress = *snap
	}
}

// settleTransfer runs on the window after the goroutine has stopped using the
// engine. The same wake already skipped the shell, so the bytes left after the
// transfer are pumped once the session belongs to the window again.
func (state *State) settleTransfer(id uint32) {
	session, ok := state.sessionByIDPointer(id)
	if !ok || session.transfer.phase == transferNone {
		return
	}
	session.transfer.ownsRead = false
	session.transfer.loop = nil
	state.publishTransferProgress(session)
	state.afterTransferFeed(session)
	if session.transfer.phase == transferClosing {
		state.endTransfer(session)
	}
	if session.term != nil && session.term.shell != nil {
		// What followed the end in the same read comes before anything the
		// shell has said since.
		session.term.rx = append(session.term.rx, state.takeTransferLeftover(session)...)
		state.pump(session)
	}
}
