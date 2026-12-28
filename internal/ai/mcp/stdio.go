package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"sync"

	"motty/internal/ai/tools"
)

// ServeStdio serves cfg over the stdio transport: newline-delimited JSON-RPC
// requests on in, replies on out, until in ends. There is no listener and no
// port; the requests go to the same handler the HTTP server uses, in this
// process, with a token made up for the occasion. It returns nil once in has
// ended and the pending replies are written, or the context's error if ctx ends
// first, and it cancels any tool call still running when it returns.
func ServeStdio(ctx context.Context, in io.Reader, out io.Writer, cfg Config) error {
	// Its tools never change, so it does not promise a notification it will
	// not send; a caller whose tools do change uses NewStdio.
	server, err := newStdio(cfg, false)
	if err != nil {
		return err
	}
	return server.Serve(ctx, in, out)
}

// StdioReload transfers an initialized stdio connection to an updated
// executable. Pending waits for input without reading it. Apply runs only
// with no requests or writes in flight and returns only if the old server
// should continue. Resume is the negotiated version in the new process.
type StdioReload struct {
	Pending func() bool
	Apply   func(version string)
	Resume  string
}

// Stdio is a server on the stdio transport whose tools can change while it
// runs. Unlike the HTTP transport it has a channel to the client between
// requests, so it declares the tools capability's listChanged and tells the
// client when SetTools changed the list.
type Stdio struct {
	Reload StdioReload
	server *Server
	token  string

	mu  sync.Mutex // guards out, and is held while a notification is written
	out io.Writer  // the client's side while Serve runs; nil otherwise
}

// listChangedLine is the notification that makes a client fetch tools/list
// again.
var listChangedLine = []byte(`{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` + "\n")

// NewStdio validates cfg and builds a stdio server. Serve runs it.
func NewStdio(cfg Config) (*Stdio, error) { return newStdio(cfg, true) }

func newStdio(cfg Config, listChanged bool) (*Stdio, error) {
	if cfg.Token == "" {
		cfg.Token = GenerateToken()
	}
	server, err := New(cfg)
	if err != nil {
		return nil, err
	}
	server.listChanged = listChanged
	return &Stdio{server: server, token: cfg.Token}, nil
}

// Serve answers the requests on in with replies on out, as ServeStdio does. A
// Stdio serves once.
func (s *Stdio) Serve(ctx context.Context, in io.Reader, out io.Writer) error {
	defer s.server.Shutdown(context.Background())
	lines := &lineWriter{w: out}
	s.mu.Lock()
	s.out = lines
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.out = nil
		s.mu.Unlock()
	}()
	client := &http.Client{Transport: inProcess{s.server.Handler()}}
	endpoint := "http://127.0.0.1" + Path
	session := newBridgeSession()
	reload := s.Reload
	if reload.Resume != "" {
		if !supported(reload.Resume) {
			return errors.New("cannot resume an unsupported MCP protocol version")
		}
		// The client already negotiated. Recreate the internal output owner
		// before any tool can start a job, without a second initialize reply.
		params, _ := json.Marshal(map[string]string{"protocolVersion": reload.Resume})
		session.rememberInitialize(params)
		if err := session.renew(ctx, client, endpoint, s.token, ""); err != nil {
			return err
		}
		if _, err := lines.Write(listChangedLine); err != nil {
			return err
		}
	}
	if reload.Apply != nil {
		reload.Apply = func(version string) {
			s.mu.Lock() // finish any concurrent tool-list notification
			defer s.mu.Unlock()
			if s.server.initialized.Load() && s.server.activeTools.Load() == 0 && ctx.Err() == nil {
				s.Reload.Apply(version)
			}
		}
	} else {
		reload.Pending = nil
	}
	return session.serve(ctx, in, lines, endpoint, s.token, client, &reload)
}

// SetTools replaces the tools offered. When the list changed and the client
// has finished initializing, the client is sent
// notifications/tools/list_changed so it fetches the list again; before that,
// its first tools/list reads the new list anyway. A client that ignores the
// notification still has every call checked against the new list.
func (s *Stdio) SetTools(specs []tools.Spec) error {
	changed, err := s.server.SetTools(specs)
	if err != nil || !changed || !s.server.initialized.Load() {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.out == nil {
		return nil
	}
	_, err = s.out.Write(listChangedLine)
	return err
}

// lineWriter writes each line in one piece, so a notification never lands in
// the middle of a reply the bridge is writing.
type lineWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (writer *lineWriter) Write(line []byte) (int, error) {
	writer.mu.Lock()
	defer writer.mu.Unlock()
	return writer.w.Write(line)
}

// inProcess is an http.RoundTripper that hands each request to a handler in the
// same process and returns what it wrote.
type inProcess struct{ handler http.Handler }

func (transport inProcess) RoundTrip(request *http.Request) (*http.Response, error) {
	recorded := &recordedResponse{header: http.Header{}, status: http.StatusOK}
	transport.handler.ServeHTTP(recorded, request)
	return &http.Response{
		Status:        strconv.Itoa(recorded.status) + " " + http.StatusText(recorded.status),
		StatusCode:    recorded.status,
		Proto:         "HTTP/1.1",
		ProtoMajor:    1,
		ProtoMinor:    1,
		Header:        recorded.header,
		Body:          io.NopCloser(bytes.NewReader(recorded.body.Bytes())),
		ContentLength: int64(recorded.body.Len()),
		Request:       request,
	}, nil
}

// recordedResponse is the http.ResponseWriter inProcess gives the handler.
type recordedResponse struct {
	header http.Header
	status int
	wrote  bool
	body   bytes.Buffer
}

func (response *recordedResponse) Header() http.Header { return response.header }

func (response *recordedResponse) WriteHeader(status int) {
	if !response.wrote {
		response.status, response.wrote = status, true
	}
}

func (response *recordedResponse) Write(data []byte) (int, error) {
	response.wrote = true
	return response.body.Write(data)
}
