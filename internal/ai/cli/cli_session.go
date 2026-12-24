package cli

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// sessionIdleTimeout bounds how long an unused conversation keeps its process.
const sessionIdleTimeout = 10 * time.Minute

type sessionSetup struct {
	program string
	args    string
	model   string
	system  string
	tools   string
}

var sessionCache = struct {
	mu    sync.Mutex
	byKey map[string]*cliSession
}{byKey: map[string]*cliSession{}}

func sessionLookup(key string) *cliSession {
	sessionCache.mu.Lock()
	defer sessionCache.mu.Unlock()
	return sessionCache.byKey[key]
}

// sessionInstall puts s in the cache unless a live session already holds key.
func sessionInstall(key string, s *cliSession) bool {
	sessionCache.mu.Lock()
	defer sessionCache.mu.Unlock()
	if old := sessionCache.byKey[key]; old != nil && old != s {
		old.mu.Lock()
		closed := old.closed || old.broken
		old.mu.Unlock()
		if !closed {
			return false
		}
	}
	sessionCache.byKey[key] = s
	return true
}

func sessionForget(key string, s *cliSession) {
	sessionCache.mu.Lock()
	defer sessionCache.mu.Unlock()
	if sessionCache.byKey[key] == s {
		delete(sessionCache.byKey, key)
	}
}

func sessionModel(model string) string {
	if model == "" || model == "default" {
		return ""
	}
	return model
}

func sessionToolsSignature(specs []llm.ToolSpec) string {
	h := sha256.New()
	for _, spec := range specs {
		for _, part := range []string{spec.Name, spec.Description} {
			h.Write([]byte(strconv.Itoa(len(part))))
			h.Write([]byte{':'})
			h.Write([]byte(part))
		}
		h.Write([]byte(strconv.Itoa(len(spec.Schema))))
		h.Write([]byte{':'})
		h.Write(spec.Schema)
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

// sessionContinuable reports whether msgs extends the previous request of the
// conversation unchanged and adds one new user message. A retried, edited,
// deleted or trimmed conversation does not qualify and starts a fresh thread.
func sessionContinuable(last, msgs []llm.Message) (llm.Message, bool) {
	if len(last) == 0 || len(msgs) <= len(last) {
		return llm.Message{}, false
	}
	for i := range last {
		if !sessionMessageEqual(last[i], msgs[i]) {
			return llm.Message{}, false
		}
	}
	tail := msgs[len(last):]
	for _, message := range tail[:len(tail)-1] {
		if message.Role == llm.RoleUser {
			return llm.Message{}, false
		}
	}
	next := tail[len(tail)-1]
	if next.Role != llm.RoleUser {
		return llm.Message{}, false
	}
	if next.Text == "" && len(next.Images) == 0 {
		return llm.Message{}, false
	}
	return next, true
}

func sessionMessageEqual(a, b llm.Message) bool {
	if a.Role != b.Role || a.Text != b.Text || a.ToolCallID != b.ToolCallID || len(a.ToolCalls) != len(b.ToolCalls) {
		return false
	}
	for i := range a.ToolCalls {
		if a.ToolCalls[i].ID != b.ToolCalls[i].ID || a.ToolCalls[i].Name != b.ToolCalls[i].Name || a.ToolCalls[i].Arguments != b.ToolCalls[i].Arguments {
			return false
		}
	}
	return true
}

func cloneSessionMessages(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, len(msgs))
	for i, message := range msgs {
		message.Images = nil
		message.Thinking = nil
		if message.ToolCalls != nil {
			message.ToolCalls = append([]llm.ToolCall(nil), message.ToolCalls...)
		}
		out[i] = message
	}
	return out
}

// serveSession runs req on the cached Codex or ACP session of the
// conversation, or on a fresh one when none can continue it.
func serveSession(ctx context.Context, kind, providerPath string, c command, req llm.Request, call func(context.Context, llm.ToolCall) gate.Result, emit func(llm.Event)) error {
	setup := sessionSetup{
		program: c.program,
		args:    strings.Join(c.args, "\x00"),
		model:   sessionModel(req.Model),
		system:  req.System,
		tools:   sessionToolsSignature(req.Tools),
	}
	if req.SessionID == "" {
		s, err := newSession(ctx, kind, c, req, setup, "")
		if err != nil {
			return err
		}
		defer s.close()
		if err := s.beginRun(call); err != nil {
			return err
		}
		err = s.runTurn(ctx, req, emit, false)
		s.finishRun(err, req.Messages)
		return err
	}
	key := providerPath + "\x00" + req.SessionID
	for attempt := 0; attempt < 2; attempt++ {
		if s := sessionLookup(key); s != nil {
			s.runMu.Lock()
			if s.tryClaim(setup, req.Messages, call) {
				err := s.runTurn(ctx, req, emit, true)
				s.finishRun(err, req.Messages)
				s.runMu.Unlock()
				if err != nil {
					s.close()
				}
				return err
			}
			s.runMu.Unlock()
			s.close()
		}
		s, err := newSession(ctx, kind, c, req, setup, key)
		if err != nil {
			return err
		}
		if !sessionInstall(key, s) {
			s.close()
			continue
		}
		s.runMu.Lock()
		err = s.beginRun(call)
		if err == nil {
			err = s.runTurn(ctx, req, emit, false)
			s.finishRun(err, req.Messages)
		}
		s.runMu.Unlock()
		if err != nil {
			s.close()
		}
		return err
	}
	return errors.New("cli: provider_failed")
}

type cliSession struct {
	key   string
	setup sessionSetup
	dir   string
	rpc   *stdioRPC

	listener   net.Listener
	mcpServer  *mcp.Server
	mcpStopped chan struct{}
	serverName string
	acp        *acpClient
	codex      *codexClient

	closedCh chan struct{}

	runMu sync.Mutex // one turn at a time on this session
	mu    sync.Mutex
	// running, closed and broken are guarded by mu.
	running bool
	closed  bool
	broken  bool
	idle    *time.Timer
	lastReq []llm.Message

	activeCall atomic.Pointer[func(context.Context, llm.ToolCall) gate.Result]
}

func newSession(parent context.Context, kind string, base command, req llm.Request, setup sessionSetup, key string) (*cliSession, error) {
	dir, err := os.MkdirTemp("", "motty-cli-")
	if err != nil {
		return nil, errors.New("cli: runtime_directory_failed")
	}
	s := &cliSession{
		key:      key,
		setup:    setup,
		dir:      dir,
		closedCh: make(chan struct{}),
	}
	fail := func(err error) (*cliSession, error) {
		s.close()
		return nil, err
	}
	var endpoint, token string
	if len(req.Tools) > 0 {
		s.serverName = sessionName()
		token = mcp.GenerateToken()
		server, err := mcp.New(mcp.Config{
			Token:       token,
			Tools:       sessionTools(req.Tools),
			Dispatch:    s.dispatch,
			CallTimeout: 15 * time.Minute,
		})
		if err != nil {
			return fail(errors.New("cli: mcp_start_failed"))
		}
		listener, err := mcp.Listen("127.0.0.1:0")
		if err != nil {
			return fail(errors.New("cli: mcp_start_failed"))
		}
		s.mcpServer, s.listener = server, listener
		s.mcpStopped = make(chan struct{})
		go func() {
			defer close(s.mcpStopped)
			_ = server.Serve(listener)
		}()
		endpoint = "http://" + listener.Addr().(*net.TCPAddr).String() + mcp.Path
	}

	c := base
	c.dir = dir
	if kind == store.KindACP {
		s.acp = &acpClient{}
		s.rpc, err = s.acp.start(c)
		if err != nil {
			return fail(err)
		}
		if err = s.acp.open(parent, s, endpoint, token); err != nil {
			return fail(err)
		}
		return s, nil
	}
	s.codex = &codexClient{cliSession: s}
	if err := s.codex.open(parent, c, req, endpoint, token); err != nil {
		return fail(err)
	}
	return s, nil
}

// beginRun makes call the target of MCP tool calls and opens a fresh turn.
func (s *cliSession) beginRun(call func(context.Context, llm.ToolCall) gate.Result) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.broken {
		return errors.New("cli: provider_failed")
	}
	s.stopIdleLocked()
	s.running = true
	s.activeCall.Store(&call)
	return nil
}

// tryClaim takes the session for a new question when it is healthy and its
// setup and recorded history still match the request.
func (s *cliSession) tryClaim(setup sessionSetup, msgs []llm.Message, call func(context.Context, llm.ToolCall) gate.Result) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.broken || s.running || s.setup != setup || s.rpc == nil {
		return false
	}
	select {
	case <-s.rpc.done:
		return false
	default:
	}
	if _, ok := sessionContinuable(s.lastReq, msgs); !ok {
		return false
	}
	s.stopIdleLocked()
	s.running = true
	s.activeCall.Store(&call)
	return true
}

func (s *cliSession) finishRun(err error, msgs []llm.Message) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.running = false
	s.activeCall.Store(nil)
	if err != nil {
		s.broken = true
		return
	}
	if s.key != "" {
		s.lastReq = cloneSessionMessages(msgs)
		s.armIdleLocked()
	}
}

func (s *cliSession) stopIdleLocked() {
	if s.idle != nil {
		s.idle.Stop()
		s.idle = nil
	}
}

func (s *cliSession) armIdleLocked() {
	if s.key == "" || s.closed {
		return
	}
	s.stopIdleLocked()
	s.idle = time.AfterFunc(sessionIdleTimeout, func() { s.close() })
}

// close ends the process and its private resources. It is safe to call from
// the idle timer and from a failed run.
func (s *cliSession) close() {
	s.mu.Lock()
	if s.closed || s.running {
		// A close request that lands during a turn is left to finishRun: the
		// run closes its session on failure, and a completed one arms the idle
		// timer again.
		s.mu.Unlock()
		return
	}
	s.closed = true
	s.stopIdleLocked()
	key := s.key
	s.mu.Unlock()
	if key != "" {
		sessionForget(key, s)
	}
	close(s.closedCh)
	if s.rpc != nil {
		s.rpc.close()
	}
	if s.mcpServer != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		_ = s.mcpServer.Shutdown(ctx)
		cancel()
	}
	if s.listener != nil {
		s.listener.Close()
	}
	if s.mcpStopped != nil {
		select {
		case <-s.mcpStopped:
		case <-time.After(time.Second):
		}
	}
	if s.dir != "" {
		_ = os.RemoveAll(s.dir)
	}
}

func (s *cliSession) dispatch(ctx context.Context, name string, args []byte) gate.Result {
	if fn := s.activeCall.Load(); fn != nil && *fn != nil {
		return (*fn)(ctx, llm.ToolCall{Name: name, Arguments: string(args)})
	}
	return gate.Result{Text: "no assistant run is active", IsError: true}
}

// runTurn forwards a claimed turn to the session's protocol client.
func (s *cliSession) runTurn(ctx context.Context, req llm.Request, emit func(llm.Event), reuse bool) error {
	if s.acp != nil {
		return s.acp.prompt(ctx, s.rpc, req, emit, reuse)
	}
	return s.codex.runTurn(ctx, req, emit, reuse)
}
