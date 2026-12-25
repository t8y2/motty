package cli

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os/exec"
	"sync"
	"time"
)

// rpcMaxOutputLine bounds one JSON line from a child process. Completed items
// carry whole messages, which can be longer than the streamed deltas.
const rpcMaxOutputLine = 16 << 20

type rpcReply struct {
	result json.RawMessage
	errRaw json.RawMessage
	err    error
}

type rpcPending struct {
	reply   chan rpcReply
	onReply func()
}

// stdioRPC speaks newline-delimited JSON-RPC over the child's stdio.
type stdioRPC struct {
	cancelBlockedWrite bool
	cmd                *exec.Cmd
	cancel             context.CancelFunc
	stdin              io.WriteCloser
	writeMu            sync.Mutex

	mu      sync.Mutex
	nextID  int
	pending map[int]rpcPending
	closed  bool

	notify func(method string, params json.RawMessage)
	// serve answers a request the child sends; nil refuses every one. version
	// marks each message as JSON-RPC 2.0, which ACP agents require and the
	// Codex app server does not.
	serve   func(method string, params json.RawMessage) (any, error)
	version bool
	// stderr keeps the start of the child's diagnostics, read only after the
	// process is reaped, to tell a missing login from another failure.
	stderr *boundedWriter
	// stray keeps the start of what the child printed that is not JSON, such
	// as a login prompt; guarded by mu.
	stray     []byte
	done      chan struct{} // closed when the reader stops
	waitDone  chan struct{} // closed when the process is reaped
	closeOnce sync.Once
}

// startRPC starts the child and reads its messages. serve, when set, answers
// the child's requests in the reader's goroutine.
func startRPC(c command, notify func(string, json.RawMessage), serve func(string, json.RawMessage) (any, error), version bool) (*stdioRPC, error) {
	childCtx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(childCtx, c.program, c.args...)
	cmd.Dir = c.dir
	cmd.Env = processEnv(c.env)
	cmd.WaitDelay = 2 * time.Second
	configureProcess(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, errors.New("cli: execution_failed")
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		_ = stdin.Close()
		return nil, errors.New("cli: execution_failed")
	}
	// The process can warn on stderr for its whole life; an unread pipe would
	// eventually block it. Past its limit the writer drops what comes.
	stderr := &boundedWriter{limit: maxStderr}
	cmd.Stderr = stderr
	if err := cmd.Start(); err != nil {
		cancel()
		var missing *exec.Error
		if errors.As(err, &missing) {
			return nil, errors.New("cli: not_installed")
		}
		return nil, errors.New("cli: execution_failed")
	}
	r := &stdioRPC{
		cmd:      cmd,
		cancel:   cancel,
		stdin:    stdin,
		pending:  map[int]rpcPending{},
		notify:   notify,
		serve:    serve,
		version:  version,
		stderr:   stderr,
		done:     make(chan struct{}),
		waitDone: make(chan struct{}),
	}
	go func() {
		_ = cmd.Wait()
		close(r.waitDone)
	}()
	go r.readLoop(stdout)
	return r, nil
}

func (r *stdioRPC) readLoop(stdout io.Reader) {
	defer close(r.done)
	defer r.failPending(errors.New("cli: execution_failed"))
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 64<<10), rpcMaxOutputLine)
	for scanner.Scan() {
		r.handleLine(scanner.Bytes())
	}
}

func (r *stdioRPC) handleLine(line []byte) {
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var msg struct {
		ID     json.RawMessage `json:"id"`
		Method string          `json:"method"`
		Params json.RawMessage `json:"params"`
		Result json.RawMessage `json:"result"`
		Error  json.RawMessage `json:"error"`
	}
	if json.Unmarshal(line, &msg) != nil {
		r.mu.Lock()
		if len(r.stray) < 8<<10 {
			r.stray = append(append(r.stray, line[:min(len(line), 8<<10-len(r.stray))]...), '\n')
		}
		r.mu.Unlock()
		return
	}
	hasID := len(msg.ID) > 0 && !bytes.Equal(msg.ID, []byte("null"))
	if hasID && msg.Method != "" {
		if r.serve != nil {
			if result, err := r.serve(msg.Method, msg.Params); err == nil {
				_ = r.write(map[string]any{"id": msg.ID, "result": result})
				return
			}
		}
		// Refuse unhandled requests so the child does not wait indefinitely.
		_ = r.write(map[string]any{
			"id":    msg.ID,
			"error": map[string]any{"code": -32601, "message": "method not supported"},
		})
		return
	}
	if hasID {
		var id int
		if json.Unmarshal(msg.ID, &id) != nil {
			return
		}
		r.mu.Lock()
		pending := r.pending[id]
		delete(r.pending, id)
		r.mu.Unlock()
		if pending.reply != nil {
			if pending.onReply != nil {
				pending.onReply()
			}
			pending.reply <- rpcReply{result: msg.Result, errRaw: msg.Error}
		}
		return
	}
	if msg.Method != "" && r.notify != nil {
		r.notify(msg.Method, msg.Params)
	}
}

func (r *stdioRPC) failPending(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for id, pending := range r.pending {
		delete(r.pending, id)
		pending.reply <- rpcReply{err: err}
	}
}

func (r *stdioRPC) write(v any) error {
	r.writeMu.Lock()
	defer r.writeMu.Unlock()
	r.mu.Lock()
	closed := r.closed
	r.mu.Unlock()
	if closed {
		return errors.New("cli: execution_failed")
	}
	if m, ok := v.(map[string]any); ok && r.version {
		m["jsonrpc"] = "2.0"
	}
	if err := json.NewEncoder(r.stdin).Encode(v); err != nil {
		return errors.New("cli: execution_failed")
	}
	return nil
}

func (r *stdioRPC) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	return r.requestWithReply(ctx, method, params, nil)
}

// requestWithReply runs onReply in the reader before it handles the next message.
func (r *stdioRPC) requestWithReply(ctx context.Context, method string, params any, onReply func()) (json.RawMessage, error) {
	ch := make(chan rpcReply, 1)
	r.mu.Lock()
	select {
	case <-r.done:
		r.mu.Unlock()
		return nil, errors.New("cli: execution_failed")
	default:
	}
	r.nextID++
	id := r.nextID
	r.pending[id] = rpcPending{reply: ch, onReply: onReply}
	r.mu.Unlock()
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	// A child that stops reading stdin must not prevent context cancellation.
	var stop func() bool
	if r.cancelBlockedWrite {
		stop = context.AfterFunc(ctx, r.cancel)
	}
	err := r.write(msg)
	if stop != nil {
		stop()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
	}
	if err != nil {
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		return nil, err
	}
	select {
	case reply := <-ch:
		if reply.err != nil {
			return nil, reply.err
		}
		if len(reply.errRaw) > 0 && !bytes.Equal(reply.errRaw, []byte("null")) {
			return nil, classifyProviderError(string(reply.errRaw))
		}
		return reply.result, nil
	case <-r.done:
		return nil, errors.New("cli: execution_failed")
	case <-ctx.Done():
		r.mu.Lock()
		delete(r.pending, id)
		r.mu.Unlock()
		return nil, ctx.Err()
	}
}

// exitedForLogin waits briefly for a child that stopped answering to exit,
// and reports whether its stderr says it needs a login.
func (r *stdioRPC) exitedForLogin() bool {
	select {
	case <-r.waitDone:
		return loginRequired(r.stderr.data)
	case <-time.After(2 * time.Second):
		return false
	}
}

func (r *stdioRPC) close() {
	if r == nil {
		return
	}
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closed = true
		r.mu.Unlock()
		_ = r.stdin.Close()
		r.cancel()
		select {
		case <-r.waitDone:
		case <-time.After(2 * time.Second):
		}
		select {
		case <-r.done:
		case <-time.After(2 * time.Second):
		}
	})
}
