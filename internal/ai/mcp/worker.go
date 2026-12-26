package mcp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"sync"
)

// Worker supplies the process-local checks for a supervised stdio session.
// The supervisor never opens the vault or handles SSH connections.
type Worker struct {
	Version     string
	HostIDs     []string
	SavedRoots  map[string]string
	ResumeState func(protocol string) string
	CanReload   func() bool
	OnReady     func()
}

// WorkerState is all a replacement needs in addition to the original flags.
// Resume pins the negotiated protocol and command-line transfer directories.
// SavedRoots tracks the settings page separately, mapping each configured
// path to its original resolved target, including while offline. An empty
// target means the directory was unavailable when it was first configured.
type WorkerState struct {
	Version    string
	HostIDs    []string
	Resume     string
	SavedRoots map[string]string
}

// Only the private pair of pipes carries frames. Data encloses a complete
// client line, even invalid JSON. Neither an RPC id nor a client-supplied
// method can acknowledge another call or signal readiness.
const workerProtocol = 2

type workerFrame struct {
	Seq        uint64
	Data       []byte
	Protocol   int
	Ready      *WorkerState
	Resume     string
	Idle       bool
	SavedRoots map[string]string // non-nil only on a settings change, even when cleared
}

type workerOutput struct {
	mu      sync.Mutex
	encoder *json.Encoder
}

func (o *workerOutput) send(f workerFrame) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.encoder.Encode(f)
}

// Write carries unsolicited tool-list notifications, outside any request.
func (o *workerOutput) Write(line []byte) (int, error) {
	if err := o.send(workerFrame{Data: line}); err != nil {
		return 0, err
	}
	return len(line), nil
}

// Both ends must be able to stop while the other end still holds its pipe
// open. As in the stdio bridge, only the reader goroutine blocks on input.
// The process owns the pipe and closes it on exit.
func readWorkerFrames(in io.Reader, done <-chan struct{}) <-chan workerFrame {
	frames := make(chan workerFrame)
	go func() {
		defer close(frames)
		decoder := json.NewDecoder(in)
		for {
			var f workerFrame
			if decoder.Decode(&f) != nil {
				return
			}
			select {
			case frames <- f:
			case <-done:
				return
			}
		}
	}()
	return frames
}

// SetSavedRoots publishes a new immutable snapshot even when changing a
// directory does not change the set of tools. Serialize with the ready frame
// so changes during startup cannot be lost or precede the handshake.
func (s *Stdio) SetSavedRoots(roots map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.Reload.Worker == nil {
		return nil
	}
	s.Reload.Worker.SavedRoots = roots
	if out, ok := s.out.(*workerOutput); ok {
		return out.send(workerFrame{SavedRoots: roots})
	}
	return nil
}

func (s *Stdio) idle() bool {
	return s.server.initialized.Load() && s.server.activeTools.Load() == 0
}

func (s *Stdio) serveWorker(ctx context.Context, in io.Reader, out io.Writer, endpoint string, client *http.Client, session *bridgeSession) error {
	w := s.Reload.Worker
	resume := func() string {
		session.mu.Lock()
		var version string
		if session.id != "" {
			version = protocolVersion(session.init)
		}
		session.mu.Unlock()
		return w.ResumeState(version)
	}
	output := &workerOutput{encoder: json.NewEncoder(out)}
	s.mu.Lock()
	state := &WorkerState{Version: w.Version, HostIDs: w.HostIDs, Resume: resume(), SavedRoots: w.SavedRoots}
	err := output.send(workerFrame{Protocol: workerProtocol, Ready: state})
	s.out = output
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if w.OnReady != nil {
		w.OnReady()
	}

	// Only the supervisor writes here and it limits the number in flight.
	// A status query is sent only after all outstanding lines are acknowledged.
	ctx, cancel := context.WithCancel(ctx)
	frames := readWorkerFrames(in, ctx.Done())
	var calls sync.WaitGroup
	defer calls.Wait()
	defer cancel()
	for {
		var f workerFrame
		select {
		case <-ctx.Done():
			return ctx.Err()
		case next, ok := <-frames:
			if !ok || ctx.Err() != nil {
				return ctx.Err()
			}
			f = next
		}
		if f.Seq == 0 {
			if err := output.send(workerFrame{Idle: s.idle() && w.CanReload(), Resume: resume()}); err != nil {
				return err
			}
			continue
		}
		calls.Go(func() {
			var reply []byte
			// The in-process transport has no HTTP flusher, so forward
			// produces at most one response, including for invalid JSON.
			forward(ctx, client, endpoint, s.token, f.Data, session, func(line []byte) { reply = line })
			// On shutdown leave the request unacknowledged. The supervisor
			// must report an unknown outcome, never an empty successful reply.
			if ctx.Err() != nil {
				return
			}
			// A notification has no JSON-RPC reply but still finishes a line.
			_ = output.send(workerFrame{Seq: f.Seq, Data: reply, Resume: resume()})
		})
	}
}
