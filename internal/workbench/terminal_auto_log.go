package workbench

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"motty/internal/outputlog"
	"motty/internal/termoutput"
)

// The terminal owns the stream, even if its tab moves to another window.
// Window callbacks only enqueue decoded, filtered output. The writer owns all
// file operations, including opening the first segment and expiry checks.
type autoOutputWriter struct {
	owner     atomic.Pointer[State]
	days      atomic.Int32
	segmentMB atomic.Int32
	keepFiles atomic.Int32
	mu        sync.Mutex
	pending   []byte
	ready     chan struct{}
	done      chan struct{}
	err       error // published by closing done
}

func (w *autoOutputWriter) config() outputlog.Config {
	return outputlog.Config{
		RetentionDays: int(w.days.Load()),
		SegmentBytes:  int64(w.segmentMB.Load()) << 20,
		MaxFiles:      int(w.keepFiles.Load()),
	}
}

var errLogBacklog = errors.New("terminal output log writer fell behind")

func (state *State) startAutoOutputLog(session *Session) {
	cfg := state.autoLog
	t := session.term
	if !cfg.Enabled || t.outputLog.active || t.autoLogStopped || session.isLocal() || session.host.isLocal() ||
		(!session.host.isSSH() && session.host.Protocol != protocolTelnet && session.host.Protocol != protocolSerial) || browserPlatform() {
		return
	}
	host := session.host
	label := host.Label
	if label == "" {
		label = autoHostLabel(host)
	}
	// Never use an OSC title or a tab rename as a path. Same-named assets (and
	// names equivalent on a case-insensitive volume) need independent folders.
	id := sha256.Sum256(fmt.Appendf(nil, "%s\x00%d\x00%s\x00%d\x00%s", host.CatalogID, host.Protocol, host.Address, host.Port, host.User))
	folder := outputlog.HostFolder(label, id)
	w := &autoOutputWriter{ready: make(chan struct{}, 1), done: make(chan struct{})}
	w.owner.Store(state)
	w.days.Store(int32(cfg.retention()))
	w.segmentMB.Store(int32(cfg.fileSizeMB()))
	w.keepFiles.Store(int32(cfg.keepFiles()))
	t.outputLog = terminalOutputLog{auto: w, active: true, timeLayout: state.outputLogTimestamp.layout()}
	t.outputLog.markLiveLinePrefix(t)
	go w.run(cfg.Directory, folder, state.wallNow())
}

func (w *autoOutputWriter) run(directory, folder string, at time.Time) {
	file, err := outputlog.Open(directory, folder, at, w.config())
	if err == nil {
		var batch []byte
		for range w.ready {
			w.mu.Lock()
			batch, w.pending = w.pending, termoutput.AfterDrain(batch)
			w.mu.Unlock()
			file.SetPolicy(w.config())
			if _, err = file.Write(batch); err != nil {
				break
			}
		}
		err = errors.Join(err, file.Close())
	}
	w.err = err
	close(w.done)
	w.owner.Load().postWake()
}

// The producer and writer exchange buffers. Never block terminal input on a
// slow volume, and never silently skip bytes and report a complete log.
func (w *autoOutputWriter) enqueue(data []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.pending)+len(data) > outputLogMaxPending {
		return errLogBacklog
	}
	w.pending = append(w.pending, data...)
	select {
	case w.ready <- struct{}{}:
	default:
	}
	return nil
}

func (state *State) closeAutoOutputLog(t *terminal) {
	w := t.outputLog.auto
	close(w.ready)
	state.finishingLogs = append(state.finishingLogs, w)
	t.outputLog = terminalOutputLog{}
}

func (state *State) reportOutputLogError(err error) {
	m := state.messages.Tools
	switch {
	case errors.Is(err, outputlog.ErrFull):
		state.showActionError(m.AutoLogRow, m.AutoLogFull)
	case errors.Is(err, errLogBacklog):
		state.showActionError(m.AutoLogRow, m.AutoLogSlow)
	default:
		state.showFileSaveFailure(state.messages.OutputLogFileTitle, err)
	}
}

// A writer may fail before the shell prints anything. Wake also collects
// final close errors after a disconnect or removal of the owning tab.
func (state *State) drainOutputLogs() {
	if !state.autoLog.Enabled && len(state.finishingLogs) == 0 {
		return
	}
	for i := range state.sessions {
		t := state.sessions[i].term
		if t == nil || t.outputLog.auto == nil {
			continue
		}
		select {
		case <-t.outputLog.auto.done:
			state.closeAutoOutputLog(t)
		default:
		}
	}
	waiting := state.finishingLogs[:0]
	for _, w := range state.finishingLogs {
		select {
		case <-w.done:
			if w.err != nil {
				state.reportOutputLogError(w.err)
			}
		default:
			waiting = append(waiting, w)
		}
	}
	clear(state.finishingLogs[len(waiting):])
	state.finishingLogs = waiting
}
