package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"slices"
	"strings"
	"time"
)

// Supervisor owns one client's stdio for its lifetime. Command selects a
// verified executable and returns a final identity check to run after ready.
// A command must outlive its startup context.
type Supervisor struct {
	Pending        func() bool
	Command        func(context.Context, *WorkerState) (*exec.Cmd, func(WorkerState) error, error)
	Log            io.Writer
	StartupTimeout time.Duration
}

type workerProcess struct {
	cmd      *exec.Cmd
	in       *os.File
	frames   <-chan workerFrame
	done     chan struct{}
	checking bool // a status query may outlive its timeout
}

func (p *workerProcess) stop() {
	close(p.done)
	p.in.Close()
	// Give the backend a chance to close SSH connections. A wedged candidate
	// must not keep the old worker or the client waiting indefinitely.
	timer := time.AfterFunc(time.Second, func() { p.cmd.Process.Kill() })
	defer timer.Stop()
	p.cmd.Wait()
}

// Only a zero-byte failure proves the worker could not have seen the request.
func (p *workerProcess) send(f workerFrame) (int, error) {
	data, err := json.Marshal(f)
	if err != nil {
		return 0, err
	}
	if err := p.in.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
		return 0, err
	}
	return p.in.Write(append(data, '\n'))
}

// An update can add or remove paths. It cannot change the grant for a
// path that stayed configured, even if the worker no longer sees its target.
func (s *workerSlot) updateSavedRoots(next map[string]string) {
	for path, target := range s.state.SavedRoots {
		if _, retained := next[path]; retained {
			next[path] = target
		}
	}
	s.state.SavedRoots = next
}

// During a handoff the live worker can confirm the entire snapshot. After
// a crash, settings may have been saved before its watcher was notified.
// Accept additions/removals, but never a different target for a retained path.
func (s *workerSlot) compatibleRoots(next map[string]string) bool {
	previous := s.state.SavedRoots
	if s.current != nil || previous == nil || next == nil {
		return maps.Equal(previous, next)
	}
	for path, target := range previous {
		if now, ok := next[path]; ok && target != now {
			return false
		}
	}
	return true
}

func (s *workerSlot) start(ctx context.Context) (*workerProcess, *WorkerState, error) {
	previous := s.state
	ctx, cancel := context.WithTimeout(ctx, s.StartupTimeout)
	defer cancel()
	cmd, commit, err := s.Command(ctx, previous)
	if err != nil {
		return nil, nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	p := &workerProcess{cmd: cmd, in: in.(*os.File), done: make(chan struct{})}
	p.frames = readWorkerFrames(out, p.done)
	select {
	case f, ok := <-p.frames:
		switch {
		case !ok || f.Protocol != workerProtocol || f.Ready == nil:
			err = errors.New("worker exited or sent an incompatible handshake")
		case previous != nil && (previous.Resume != f.Ready.Resume || !slices.Equal(previous.HostIDs, f.Ready.HostIDs)):
			err = errors.New("worker did not restore the original session and host scope")
		case previous != nil && !s.compatibleRoots(f.Ready.SavedRoots):
			err = errors.New("worker transfer directories changed")
		case ctx.Err() != nil:
			err = ctx.Err()
		default:
			if err = commit(*f.Ready); err == nil {
				return p, f.Ready, nil
			}
		}
	case <-ctx.Done():
		err = ctx.Err()
	}
	p.cmd.Process.Kill()
	p.stop()
	return nil, nil, err
}

type clientLine struct {
	data    []byte
	tooLong bool
	err     error
}

func clientLines(ctx context.Context, in io.Reader) <-chan clientLine {
	lines := make(chan clientLine)
	go func() {
		defer close(lines)
		br := bufio.NewReaderSize(in, 64<<10)
		for {
			line, tooLong, err := readLine(br)
			if tooLong || len(line) != 0 || err != nil {
				select {
				case lines <- clientLine{line, tooLong, err}:
				case <-ctx.Done():
					return
				}
			}
			if err != nil {
				return
			}
		}
	}()
	return lines
}

// A slot holds one client's worker. Keep its last acknowledged state after
// a crash so a later request can start a replacement without replaying work.
type workerSlot struct {
	Supervisor
	current *workerProcess
	state   *WorkerState
	pending map[uint64]pendingLine
	retry   time.Time
	out     io.Writer
}

func (s *workerSlot) write(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if data[len(data)-1] != '\n' {
		data = append(data, '\n')
	}
	_, err := s.out.Write(data)
	return err
}

// Retain only the IDs needed to report a transport failure. A batch still
// needs an array reply when only one of its messages expects a response.
type pendingLine struct {
	id    json.RawMessage
	batch []json.RawMessage
}

func pendingID(item []byte) json.RawMessage {
	var req rpcRequest
	if json.Unmarshal(item, &req) != nil || len(req.ID) == 0 || !validID(req.ID) || req.isResponse() {
		return nil
	}
	return req.ID
}

func pendingRequests(line []byte) pendingLine {
	if line[0] != '[' {
		return pendingLine{id: pendingID(line)}
	}
	var items []json.RawMessage
	if json.Unmarshal(line, &items) != nil || len(items) > maxBatch {
		return pendingLine{}
	}
	var pending pendingLine
	for _, item := range items {
		if id := pendingID(item); id != nil {
			pending.batch = append(pending.batch, id)
		}
	}
	return pending
}

func (s *workerSlot) fail(line pendingLine, message string) error {
	if line.id != nil {
		return s.write(errorResponse(line.id, codeTransport, message))
	}
	if len(line.batch) == 0 {
		return nil
	}
	replies := make([]json.RawMessage, len(line.batch))
	for i, id := range line.batch {
		replies[i] = errorResponse(id, codeTransport, message)
	}
	data, err := json.Marshal(replies)
	if err != nil {
		return err
	}
	return s.write(data)
}

func (s *workerSlot) stop() {
	if s.current != nil {
		s.current.stop()
		s.current = nil
	}
}

func (s *workerSlot) replace(ctx context.Context) error {
	candidate, ready, err := s.start(ctx)
	if err != nil {
		if s.current == nil {
			return err
		}
		fmt.Fprintln(s.Log, "motty mcp-serve: keeping the current worker:", err)
		s.retry = time.Now().Add(time.Minute)
		return nil
	}
	s.stop()
	s.current, s.state = candidate, ready
	s.retry = time.Time{}
	if version, _, _ := strings.Cut(ready.Resume, ":"); version != "" {
		return s.write(listChangedLine)
	}
	return nil
}

// prepare runs between requests, while the next line still belongs to the
// supervisor. A status check never sends client data to the old process.
func (s *workerSlot) prepare(ctx context.Context) error {
	if p := s.current; p != nil {
		if !p.checking && (s.Pending == nil || time.Now().Before(s.retry) || !s.Pending()) {
			return nil
		}
		status, err := s.status(ctx)
		switch {
		case errors.Is(err, errWorkerStopped):
			s.stop()
		case err != nil:
			return err
		case !status.Idle:
			return nil
		default:
			s.state.Resume = status.Resume
		}
	}
	return s.replace(ctx)
}

func (s *workerSlot) lost() error {
	s.stop()
	for seq, line := range s.pending {
		delete(s.pending, seq)
		if err := s.fail(line, "Motty worker stopped; outcome unknown, request not retried"); err != nil {
			return err
		}
	}
	return nil
}

func (s *workerSlot) receive(f workerFrame, ok bool) error {
	if !ok {
		return s.lost()
	}
	if f.SavedRoots != nil {
		s.updateSavedRoots(f.SavedRoots)
		return nil
	}
	if f.Seq != 0 {
		delete(s.pending, f.Seq)
		s.state.Resume = f.Resume
	} else if len(f.Data) == 0 {
		s.current.checking = false // late status, recheck on next input
	}
	return s.write(f.Data)
}

func (s *workerSlot) forward(ctx context.Context, frame workerFrame) error {
	// Client input can win the select even with EOF already waiting. Consume
	// ready replies and settings in order before deciding which worker to use.
drain:
	for s.current != nil {
		select {
		case f, ok := <-s.current.frames:
			if err := s.receive(f, ok); err != nil {
				return err
			}
		default:
			break drain
		}
	}
	requests := pendingRequests(frame.Data)
	for attempt := 0; attempt < 2; attempt++ {
		if len(s.pending) == 0 {
			if err := s.prepare(ctx); err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if s.current != nil && !errors.Is(err, errStatusTimeout) {
					return err
				}
				fmt.Fprintln(s.Log, "motty mcp-serve: cannot reach worker:", err)
				break
			}
		}
		n, err := s.current.send(frame)
		if n > 0 {
			s.pending[frame.Seq] = requests
		}
		if err == nil {
			return nil
		}
		// Older calls and any partial write have an unknown outcome. Only
		// this line, if completely unsent, may go to a replacement once.
		if err := s.lost(); err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
	return s.fail(requests, "Motty worker unavailable; request not sent")
}

// Serve serializes handoffs and client writes, while the worker dispatches
// requests concurrently. At most one worker ever receives a given line.
func (supervisor Supervisor) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	s := workerSlot{Supervisor: supervisor, out: out, pending: make(map[uint64]pendingLine)}
	if s.StartupTimeout == 0 {
		s.StartupTimeout = 10 * time.Second
	}
	if s.Log == nil {
		s.Log = io.Discard
	}
	defer s.stop()
	if err := s.replace(ctx); err != nil {
		return err
	}
	var seq uint64
	var readErr error
	lines := clientLines(ctx, in)
	for lines != nil || len(s.pending) != 0 {
		next := lines
		if len(s.pending) >= maxBridgeInFlight {
			next = nil
		}
		var frames <-chan workerFrame
		if s.current != nil {
			frames = s.current.frames
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case f, ok := <-frames:
			if err := s.receive(f, ok); err != nil {
				return err
			}
		case line, ok := <-next:
			if !ok || line.err != nil {
				lines = nil
				if !errors.Is(line.err, io.EOF) {
					readErr = line.err
				}
			}
			if line.tooLong {
				if err := s.write(errorResponse(nil, codeInvalidRequest, fmt.Sprintf("line longer than %d bytes", MaxLine))); err != nil {
					return err
				}
			}
			if len(line.data) == 0 {
				continue
			}
			seq++
			if err := s.forward(ctx, workerFrame{Seq: seq, Data: line.data}); err != nil {
				return err
			}
		}
	}
	return readErr
}

var errWorkerStopped = errors.New("worker stopped during status check")
var errStatusTimeout = errors.New("worker status timed out")

func (s *workerSlot) status(ctx context.Context) (workerFrame, error) {
	p := s.current
	if !p.checking {
		if _, err := p.send(workerFrame{}); err != nil {
			return workerFrame{}, errWorkerStopped
		}
		p.checking = true
	}
	timeout := time.NewTimer(3 * time.Second)
	defer timeout.Stop()
	for {
		select {
		case <-ctx.Done():
			return workerFrame{}, ctx.Err()
		case <-timeout.C:
			// A slow worker may still own jobs. Leave it running.
			return workerFrame{}, errStatusTimeout
		case f, ok := <-p.frames:
			if !ok {
				return workerFrame{}, errWorkerStopped
			}
			if f.SavedRoots != nil {
				s.updateSavedRoots(f.SavedRoots)
				continue
			}
			if len(f.Data) == 0 {
				p.checking = false
				return f, nil
			}
			if err := s.write(f.Data); err != nil {
				return workerFrame{}, err
			}
		}
	}
}
