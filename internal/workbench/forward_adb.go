package workbench

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"

	"motty/internal/adb"
	"motty/internal/i18n"
	"motty/internal/portforward"
)

// adbForwardOps serializes create and remove commands for the same device
// port, so a stop followed quickly by a start cannot have the older remove
// delete the rule the new start just created.
type adbForwardOps struct {
	mu      sync.Mutex
	tails   map[string]chan struct{}
	pending map[string]adbForwardMapping // failed removals outlive their window
	gen     map[string]uint64            // incremented when a run creates a mapping on key
}

var adbForwardCommands adbForwardOps

type adbForwardMapping struct {
	client         adbForwardClient
	serial         string
	direction      adb.ForwardDirection
	listen, target int
}

func (q *adbForwardOps) claim(m adbForwardMapping) uint64 {
	key := adbForwardOpKey(m.serial, m.direction, m.listen)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.gen == nil {
		q.gen = make(map[string]uint64)
	}
	q.gen[key]++
	delete(q.pending, key)
	return q.gen[key]
}

func (q *adbForwardOps) superseded(m adbForwardMapping, gen uint64) bool {
	if gen == 0 {
		return false
	}
	key := adbForwardOpKey(m.serial, m.direction, m.listen)
	q.mu.Lock()
	current := q.gen[key]
	q.mu.Unlock()
	return current != gen
}

func (q *adbForwardOps) setPending(m adbForwardMapping, pending bool) {
	key := adbForwardOpKey(m.serial, m.direction, m.listen)
	q.mu.Lock()
	defer q.mu.Unlock()
	if !pending {
		delete(q.pending, key)
		return
	}
	if q.pending == nil {
		q.pending = make(map[string]adbForwardMapping)
	}
	q.pending[key] = m
}

func adbForwardOpKey(serial string, direction adb.ForwardDirection, listen int) string {
	if direction == adb.ForwardToDevice {
		serial = "" // The local listener belongs to the adb server across all devices.
	}
	return fmt.Sprintf("%s|%d|%d", serial, direction, listen)
}

func (q *adbForwardOps) enqueue(key string) (<-chan struct{}, chan struct{}) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.tails == nil {
		q.tails = make(map[string]chan struct{})
	}
	wait := q.tails[key]
	done := make(chan struct{})
	q.tails[key] = done
	return wait, done
}

func (q *adbForwardOps) finish(key string, done chan struct{}) {
	q.mu.Lock()
	if q.tails[key] == done {
		delete(q.tails, key)
	}
	q.mu.Unlock()
	close(done)
}

// ADB forwards are carried out by the local adb server rather than by a
// listener Motty owns: starting one runs `adb -s <serial> forward|reverse`,
// stopping one removes it, and a periodic `--list` keeps the page honest when
// the device disconnects or something else removes the rule.

// adbForwardCheckInterval is how often running ADB forwards are verified.
const adbForwardCheckInterval = 3 * time.Second

// adbForwardClient runs the adb commands ADB forwards need. Tests replace it.
type adbForwardClient interface {
	Forward(ctx context.Context, serial string, direction adb.ForwardDirection, listen, target int) error
	RemoveForward(ctx context.Context, serial string, direction adb.ForwardDirection, listen int) error
	ListForwards(ctx context.Context, serial string, direction adb.ForwardDirection) ([]adb.ForwardEntry, error)
}

// systemADBForwards runs the adb found on this computer.
type systemADBForwards struct{ client adb.Client }

func (s systemADBForwards) Forward(ctx context.Context, serial string, direction adb.ForwardDirection, listen, target int) error {
	return s.client.Forward(ctx, "", serial, direction, listen, target)
}

func (s systemADBForwards) RemoveForward(ctx context.Context, serial string, direction adb.ForwardDirection, listen int) error {
	return s.client.RemoveForward(ctx, "", serial, direction, listen)
}

func (s systemADBForwards) ListForwards(ctx context.Context, serial string, direction adb.ForwardDirection) ([]adb.ForwardEntry, error) {
	return s.client.ListForwards(ctx, "", serial, direction)
}

var defaultADBForwards adbForwardClient = systemADBForwards{}

func (state *State) adbForwards() adbForwardClient {
	if state.adbForwardClient != nil {
		return state.adbForwardClient
	}
	return defaultADBForwards
}

// adbForwardCheck is the result of verifying one device's forwards.
type adbForwardCheck struct {
	startedAt time.Time
	serial    string
	direction adb.ForwardDirection
	entries   []adb.ForwardEntry
	err       error
}

func adbDirection(mode portforward.Mode) adb.ForwardDirection {
	if mode == portforward.ModeADBReverse {
		return adb.ReverseToHost
	}
	return adb.ForwardToDevice
}

// adbForwardMessage turns an adb failure into words the page shows.
func adbForwardMessage(messages i18n.Messages, forward forwardRecord, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return messages.ForwardADBTimeout
	}
	switch adb.ForwardKind(err) {
	case adb.ForwardErrADBMissing:
		return messages.ForwardADBMissing
	case adb.ForwardErrDeviceOffline:
		return messages.ForwardADBDeviceOffline
	case adb.ForwardErrDeviceMissing:
		return messages.ForwardADBDeviceMissing
	case adb.ForwardErrUnauthorized:
		return messages.ForwardADBUnauthorized
	case adb.ForwardErrPortInUse:
		return fmt.Sprintf(messages.ForwardADBPortInUseFmt, forward.adbListenerText(messages))
	case adb.ForwardErrUnsupported:
		return messages.ForwardADBUnsupported
	}
	return err.Error()
}

// adbListenerText and adbTargetText name both ends of an ADB forward with the
// side they are on, so the direction reads in the list.
func (forward *forwardRecord) adbListenerText(messages i18n.Messages) string {
	if forward.Mode == portforward.ModeADBReverse {
		return fmt.Sprintf(messages.ForwardADBDeviceFmt, forward.LocalPort)
	}
	return fmt.Sprintf(messages.ForwardADBComputerFmt, forward.LocalPort)
}

func (forward *forwardRecord) adbTargetText(messages i18n.Messages) string {
	if forward.Mode == portforward.ModeADBReverse {
		return fmt.Sprintf(messages.ForwardADBComputerFmt, forward.DestinationPort)
	}
	return fmt.Sprintf(messages.ForwardADBDeviceFmt, forward.DestinationPort)
}

// adbHostCount counts the saved Android devices.
func (state *State) adbHostCount() int {
	count := 0
	for _, host := range state.hosts {
		if host.Protocol == protocolADB {
			count++
		}
	}
	return count
}

// forwardHostFits reports whether host can carry a forward of mode.
func forwardHostFits(host Host, mode portforward.Mode) bool {
	if mode.IsADB() {
		return host.Protocol == protocolADB
	}
	return host.isSSH() && !host.bootTerminal()
}

// adbForwardPortConflict reports why an ADB forward cannot take its port
// because another running forward Motty knows of already holds it.
func (state *State) adbForwardPortConflict(forward forwardRecord) string {
	conflict := func(other *forwardRecord) string {
		switch forward.Mode {
		case portforward.ModeADBForward:
			// adb listens on this computer's loopback, like a local forward.
			if portforward.ListensRemotely(other.Mode) || other.Mode == portforward.ModeADBReverse {
				return ""
			}
			if forwardListenersOverlap(*other, forward) {
				return fmt.Sprintf(state.messages.ForwardADBPortInUseFmt, forward.adbListenerText(state.messages))
			}
		case portforward.ModeADBReverse:
			if other.Mode == portforward.ModeADBReverse && other.HostAddress == forward.HostAddress && other.LocalPort == forward.LocalPort {
				return state.messages.ErrForwardADBReverseTaken
			}
		}
		return ""
	}
	for index := range state.forwards {
		other := &state.forwards[index]
		if other.ID == forward.ID || !(other.runner != nil || other.adbActive) {
			continue
		}
		if message := conflict(other); message != "" {
			return message
		}
	}
	for _, share := range state.options.Group.activeForwardShares() {
		if share.owner == state || share.config.ID == forward.ID || (share.runner == nil && !share.adbActive) {
			continue
		}
		other := share.config
		if message := conflict(&other); message != "" {
			return message
		}
	}
	return ""
}

// startADBForward asks adb for the forward in the background. The result comes
// back through forwardStarts like a remote SSH forward's.
func (state *State) startADBForward(forward *forwardRecord, host Host) {
	forward.pending = false
	forward.reviveSessionID = 0
	forward.lastError = ""
	client := state.adbForwards()
	state.nextForwardStartID++
	startID := state.nextForwardStartID
	forward.startID = startID
	forward.starting = true
	forward.sessionID = 0
	forward.adbSerial = host.Address
	run := &adbForwardRun{
		owner: state, stopped: make(chan struct{}),
		adbForwardMapping: adbForwardMapping{
			client: client, serial: host.Address, direction: adbDirection(forward.Mode),
			listen: int(forward.LocalPort), target: int(forward.DestinationPort),
		},
	}
	forward.adbRun = run
	forward.refresh(state.messages, true)
	state.publishForward(forward)
	state.status = fmt.Sprintf(state.messages.ForwardStartingFmt, forward.adbListenerText(state.messages))

	forwardID := forward.ID
	invalidate := state.options.Invalidate
	run.enqueue(func() {
		select {
		case <-run.stopped:
			return
		default:
		}
		err := client.Forward(context.Background(), run.serial, run.direction, run.listen, run.target)
		run.created = err == nil
		if run.created {
			// A new listener on this port supersedes any cleanup left from an
			// older mapping, including detached runs in other windows.
			run.gen = adbForwardCommands.claim(run.adbForwardMapping)
		}
		select {
		case state.forwardStarts <- forwardStartResult{forwardID: forwardID, startID: startID, err: err}:
			if invalidate != nil {
				invalidate()
			}
		case <-run.stopped:
		}
	})
}

// finishADBForwardStart applies the outcome of startADBForward.
func (state *State) finishADBForwardStart(forward *forwardRecord, err error) {
	if err != nil {
		forward.adbRun = nil
		forward.adbSerial = ""
		state.failForward(forward, adbForwardMessage(state.messages, *forward, err))
		return
	}
	forward.adbActive = true
	forward.adbActivatedAt = time.Now()
	forward.refresh(state.messages, true)
	state.publishForward(forward)
	state.status = fmt.Sprintf(state.messages.ForwardStartedFmt, forward.adbListenerText(state.messages), forward.adbTargetText(state.messages))
	state.scheduleADBForwardCheck()
}

// Both commands for one run use the listener queue. Only queued work
// touches created, including when the window closes before the start result.
type adbForwardRun struct {
	adbForwardMapping
	owner    *State
	stopped  chan struct{}
	created  bool
	gen      uint64
	stopping bool // window thread only
}

func (run *adbForwardRun) enqueue(command func()) {
	key := adbForwardOpKey(run.serial, run.direction, run.listen)
	wait, done := adbForwardCommands.enqueue(key)
	run.owner.adbForwardJobs.Go(func() {
		defer adbForwardCommands.finish(key, done)
		if wait != nil {
			<-wait
		}
		command()
	})
}

func (run *adbForwardRun) stop() {
	select {
	case <-run.stopped:
	default:
		close(run.stopped)
	}
	run.stopping = true
	invalidate := run.owner.options.Invalidate
	run.enqueue(func() {
		var err error
		if run.created {
			if adbForwardCommands.superseded(run.adbForwardMapping, run.gen) {
				run.created = false
			} else {
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				err = run.remove(ctx)
				cancel()
				run.created = err != nil
				adbForwardCommands.setPending(run.adbForwardMapping, err != nil)
			}
		}
		run.owner.aiPostWithInvalidator(func(state *State) {
			run.stopping = false
			if err == nil {
				delete(state.detachedADBForwards, run)
			}
			for i := range state.forwards {
				f := &state.forwards[i]
				if f.adbRun != run {
					continue
				}
				if err == nil {
					f.adbRun = nil
					f.adbActive = false
					f.adbSerial = ""
					f.lastError = ""
					state.status = state.messages.ForwardStoppedStatus + f.Label
				} else {
					f.adbActive = true
					// A stop can supersede the start result before it sets the activation time.
					f.adbActivatedAt = time.Now()
					f.lastError = fmt.Sprintf(state.messages.ForwardADBStopFailedFmt, err.Error())
					state.status = f.lastError
				}
				f.starting = false
				f.refresh(state.messages, state.forwardHostAvailable(*f))
				state.publishForward(f)
				break
			}
			if err != nil {
				state.showActionWarning(fmt.Sprintf("ADB %s tcp:%d", run.serial, run.listen), fmt.Sprintf(state.messages.ForwardADBStopFailedFmt, err.Error()))
			}
		}, invalidate)
	})
}

func (m adbForwardMapping) remove(ctx context.Context) error {
	// adb removes by port alone. Recheck before each attempt in case
	// another tool has since replaced our mapping.
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var entries []adb.ForwardEntry
		entries, err = m.client.ListForwards(ctx, m.serial, m.direction)
		if err == nil {
			if !slices.ContainsFunc(entries, func(e adb.ForwardEntry) bool { return e.Listen == m.listen && e.Target == m.target }) {
				return nil
			}
			err = m.client.RemoveForward(ctx, m.serial, m.direction, m.listen)
		}
		if err == nil {
			return nil
		}
		// adb drops listeners with the transport, even if the periodic
		// check has not yet observed the disconnect.
		switch adb.ForwardKind(err) {
		case adb.ForwardErrDeviceMissing, adb.ForwardErrDeviceOffline:
			return nil
		}
		if ctx.Err() != nil {
			break
		}
	}
	return err
}

// WaitForADBForwards waits at application exit. Each tail includes all
// commands queued before it, and all listeners share one deadline. Cleanups
// left by a closed window are retried until that same deadline.
func WaitForADBForwards(timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	q := &adbForwardCommands
	q.mu.Lock()
	keys := slices.Collect(maps.Keys(q.tails))
	for key := range q.pending {
		if q.tails[key] == nil {
			keys = append(keys, key)
		}
	}
	q.mu.Unlock()

	// Queue behind each listener's last command. A slow adb command must
	// neither block other ports nor keep the application waiting past exit.
	tails := make([]chan struct{}, 0, len(keys))
	for _, key := range keys {
		wait, done := q.enqueue(key)
		tails = append(tails, done)
		go func() {
			defer q.finish(key, done)
			if wait != nil {
				<-wait
			}
			q.mu.Lock()
			m, pending := q.pending[key]
			q.mu.Unlock()
			for pending && ctx.Err() == nil {
				if m.remove(ctx) == nil {
					q.setPending(m, false)
					return
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(100 * time.Millisecond):
				}
			}
		}()
	}
	for _, tail := range tails {
		select {
		case <-tail:
		case <-ctx.Done():
			return
		}
	}
}

// scheduleADBForwardCheck wakes the window when the next verification is due.
func (state *State) scheduleADBForwardCheck() {
	if state.adbForwardCheckTimer != nil || state.options.Invalidate == nil {
		return
	}
	invalidate := state.options.Invalidate
	state.adbForwardCheckTimer = time.AfterFunc(adbForwardCheckInterval, func() {
		state.adbForwardTimerFired.Store(true)
		invalidate()
	})
}

// pumpADBForwards applies finished verifications and starts the next round
// once it is due.
func (state *State) pumpADBForwards() {
	for {
		select {
		case check := <-state.adbForwardChecks:
			state.applyADBForwardCheck(check)
			continue
		default:
		}
		break
	}
	if state.adbForwardTimerFired.Swap(false) {
		state.adbForwardCheckTimer = nil
	}
	if state.adbForwardCheckTimer != nil || state.adbForwardChecking > 0 {
		return
	}
	type query struct {
		serial    string
		direction adb.ForwardDirection
	}
	var queries map[query]bool
	for i := range state.forwards {
		f := &state.forwards[i]
		if !f.adbActive {
			continue
		}
		if queries == nil {
			queries = make(map[query]bool)
		}
		queries[query{f.adbSerial, adbDirection(f.Mode)}] = true
	}
	if len(queries) == 0 {
		return
	}
	if time.Since(state.adbForwardCheckedAt) < adbForwardCheckInterval {
		state.scheduleADBForwardCheck()
		return
	}
	state.adbForwardCheckedAt = time.Now()
	client := state.adbForwards()
	invalidate := state.options.Invalidate
	for q := range queries {
		state.adbForwardChecking++
		check := adbForwardCheck{serial: q.serial, direction: q.direction, startedAt: state.adbForwardCheckedAt}
		go func() {
			check.entries, check.err = client.ListForwards(context.Background(), check.serial, check.direction)
			select {
			case state.adbForwardChecks <- check:
				if invalidate != nil {
					invalidate()
				}
			case <-state.adbForwardClosed:
			}
		}()
	}
}

// applyADBForwardCheck stops the forwards of a device that went away, and the
// ones adb no longer holds, with the reason on their rows.
func (state *State) applyADBForwardCheck(check adbForwardCheck) {
	state.adbForwardChecking = max(state.adbForwardChecking-1, 0)
	kind := adb.ForwardKind(check.err)
	deviceGone := kind == adb.ForwardErrDeviceOffline || kind == adb.ForwardErrDeviceMissing ||
		kind == adb.ForwardErrUnauthorized
	for index := range state.forwards {
		forward := &state.forwards[index]
		if (forward.adbRun != nil && forward.adbRun.stopping) || !forward.adbActive || forward.adbSerial != check.serial || adbDirection(forward.Mode) != check.direction || forward.adbActivatedAt.After(check.startedAt) {
			continue
		}
		var message string
		switch {
		case deviceGone:
			message = adbForwardMessage(state.messages, *forward, check.err)
		case check.err != nil:
			// A transient failure (a timeout, say) proves nothing either way.
			continue
		default:
			if slices.ContainsFunc(check.entries, func(entry adb.ForwardEntry) bool {
				return entry.Listen == int(forward.LocalPort) && entry.Target == int(forward.DestinationPort)
			}) {
				continue
			}
			message = state.messages.ForwardADBRemovedOutside
		}
		// The rule is already gone from adb: forget it without removing it.
		forward.adbRun = nil
		forward.adbActive = false
		forward.adbSerial = ""
		forward.lastError = message
		forward.refresh(state.messages, state.forwardHostAvailable(*forward))
		state.publishForward(forward)
		state.status = fmt.Sprintf(state.messages.ForwardStartFailedFmt, message)
	}
}

// startADBAutoForwards starts the idle ADB forwards marked to follow their
// device when a tab connects to it.
func (state *State) startADBAutoForwards(session *Session) {
	for index := range state.forwards {
		forward := &state.forwards[index]
		if !forward.Mode.IsADB() || !forward.AutoStart || forwardRunnerActive(forward) || !forward.matchesHost(session.host) {
			continue
		}
		state.beginForwardStart(forward, session)
	}
}
