package workbench

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"time"
	"weak"

	"motty/internal/ai/capture"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/shellkind"
)

const (
	// jobRetainWindow is how much of a job's newest output is kept for polling.
	jobRetainWindow = 2 << 20
	jobTTL          = 10 * time.Minute
	maxJobs         = 64
	// stopPromptWait is how long a stop waits to see the shell prompt return.
	stopPromptWait = 3 * time.Second
)

// aiJob is a command the assistant typed into a terminal and did not wait for.
// It belongs to one MCP client session and lives on the window thread, as does
// everything that touches it.
type aiJob struct {
	id, owner string
	// calls is the calls of the HTTP service that asked for the job, nil for a
	// job another door started.
	calls   context.Context
	session string
	// A completed result can outlive its terminal. Only the running
	// execution owns the terminal; polling may still observe a live prompt.
	t              weak.Pointer[terminal]
	scheduleExpiry func(time.Time)
	exec           *aiExec
	tap            *capture.Tap
	state          gate.JobState
	exitCode       int
	finished       time.Time
}

// finish records how the command ended. It runs from finishExec.
func (j *aiJob) finish(end execEnd, exitCode int) {
	switch end {
	case endMarker:
		j.state, j.exitCode = gate.JobCompleted, exitCode
	case endStop:
		j.state = gate.JobCancelled
	case endShell:
		j.state = gate.JobDisconnected
	default:
		j.state = gate.JobInterrupted
	}
	j.finished = time.Now()
	j.exec, j.calls = nil, nil
	j.scheduleExpiry(j.finished.Add(jobTTL))
	j.scheduleExpiry = nil
}

// terminalState says whether the next command typed would reach a prompt.
func (j *aiJob) terminalState() string {
	t := j.t.Value()
	switch {
	case t == nil || t.shell == nil || t.ended:
		return gate.TerminalClosed
	case t.exec != nil:
		return gate.TerminalBusy
	case t.execUnsettled && t.shellKind() != shellkind.Console && !t.execPromptReady():
		return gate.TerminalBusy
	case j.state == gate.JobCompleted:
		return gate.TerminalReady
	case t.shellKind() == shellkind.Console:
		// A console reports no prompt markers. Its screen is the one thing
		// that says whether the device is waiting again after a stop or a
		// timeout, so report that rather than "unconfirmed" for every job.
		if !t.scrolledBack() && t.consolePrompt() != "" {
			return gate.TerminalReady
		}
		return gate.TerminalUnconfirmed
	case t.commandReporting:
		if t.promptReady {
			return gate.TerminalReady
		}
		return gate.TerminalBusy
	}
	return gate.TerminalUnconfirmed
}

func (j *aiJob) status(offset, maxBytes int) gate.JobStatus {
	page := j.tap.Page(offset, maxBytes)
	return gate.JobStatus{
		ID: j.id, Session: j.session, State: j.state, ExitCode: j.exitCode, Terminal: j.terminalState(),
		Data: page.Data, Start: page.Start, Next: page.Next, Total: page.Total, Pending: page.Pending,
	}
}

func (t *terminal) releasePromptWait() {
	if t.promptWait != nil {
		close(t.promptWait)
		t.promptWait = nil
	}
}

// startJob types the command into the session's terminal. calls is the calls
// of the HTTP service that asked for the job, nil for another door's. Window
// thread.
func (state *State) startJob(owner string, args tools.TerminalExecArgs, calls context.Context) (gate.JobStatus, error) {
	args.Background = true
	exec, err := state.beginAgentExec(args, calls != nil)
	if err != nil {
		return gate.JobStatus{}, err
	}
	var random [18]byte
	if _, err := rand.Read(random[:]); err != nil {
		exec.t.finishExec(endStop)
		return gate.JobStatus{}, err
	}
	job := &aiJob{
		id: base64.RawURLEncoding.EncodeToString(random[:]), owner: owner, calls: calls, session: args.Session,
		t: weak.Make(exec.t), scheduleExpiry: state.scheduleJobExpiry, exec: exec, tap: exec.tap, state: gate.JobRunning,
	}
	exec.job = job
	state.pruneJobs()
	if state.ai.jobs == nil {
		state.ai.jobs = map[string]*aiJob{}
	}
	state.ai.jobs[job.id] = job
	return job.status(0, 4), nil
}

// Completion times are ordered on the window thread. A later completion
// cannot move the first deadline forward. An earlier eviction may cause
// one harmless wake, but never a permanent timer or a per-job goroutine.
func (state *State) scheduleJobExpiry(deadline time.Time) {
	if state.ai.jobExpiry != nil || state.closed {
		return
	}
	state.ai.jobExpiry = time.AfterFunc(time.Until(deadline), func() {
		state.aiPost(func(s *State) {
			s.ai.jobExpiry = nil
			if next := s.expireJobs(time.Now()); !next.IsZero() {
				s.scheduleJobExpiry(next)
			}
		})
	})
}

func (state *State) expireJobs(now time.Time) time.Time {
	var next time.Time
	for id, job := range state.ai.jobs {
		if job.state == gate.JobRunning {
			continue
		}
		deadline := job.finished.Add(jobTTL)
		if !now.Before(deadline) {
			delete(state.ai.jobs, id)
		} else if next.IsZero() || deadline.Before(next) {
			next = deadline
		}
	}
	return next
}

// Make room only on admission. An expiry wake must never evict a result
// before its deadline just because the table happens to be full.
func (state *State) pruneJobs() {
	state.expireJobs(time.Now())
	for len(state.ai.jobs) >= maxJobs {
		var oldest *aiJob
		for _, job := range state.ai.jobs {
			if job.state != gate.JobRunning && (oldest == nil || job.finished.Before(oldest.finished)) {
				oldest = job
			}
		}
		if oldest == nil {
			return
		}
		delete(state.ai.jobs, oldest.id)
	}
}

// job finds a live or recently finished job of this owner.
func (state *State) job(owner, id string) (*aiJob, error) {
	job := state.ai.jobs[id]
	if job == nil || owner == "" || job.owner != owner ||
		job.state != gate.JobRunning && time.Since(job.finished) >= jobTTL {
		return nil, gate.ErrNoJob
	}
	return job, nil
}

// stopEndedJobs interrupts the running jobs the HTTP service's calls of an
// ended level started: the user lowered its access level or turned it off. A
// job another door started is not that service's to stop. Window thread.
func (state *State) stopEndedJobs() {
	for _, job := range state.ai.jobs {
		if job.calls != nil && job.calls.Err() != nil && job.state == gate.JobRunning {
			state.stopJob(job.owner, job.id)
		}
	}
}

// stopJob interrupts a running job and, when the terminal reports prompts,
// returns a channel that closes when the prompt is back. Window thread.
func (state *State) stopJob(owner, id string) (gate.JobStatus, <-chan struct{}, error) {
	job, err := state.job(owner, id)
	if err != nil {
		return gate.JobStatus{}, nil, err
	}
	t := job.t.Value()
	if job.state != gate.JobRunning || t == nil || t.exec != job.exec {
		return job.stopped(false), nil, nil
	}
	var wait chan struct{}
	if t.commandReporting {
		wait = make(chan struct{})
		t.releasePromptWait()
		t.promptWait = wait
	}
	t.finishExec(endStop)
	return job.stopped(true), wait, nil
}

// stopped is the status a stop reports: no output page, positioned at the end.
func (j *aiJob) stopped(sent bool) gate.JobStatus {
	status := j.status(1<<62, 4)
	status.Interrupted = sent
	return status
}
