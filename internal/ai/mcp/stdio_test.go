package mcp

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

// ServeStdio has no way to change its tools, so it must not promise the
// notification NewStdio sends.
func TestServeStdioDoesNotDeclareListChanged(t *testing.T) {
	g := okGate(&fakeBackend{})
	var out strings.Builder
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n"
	if err := ServeStdio(context.Background(), strings.NewReader(input), &out, Config{Gate: func() gate.Gate { return g }}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"listChanged":false`) {
		t.Fatalf("initialize = %s", out.String())
	}
}

func TestServeStdioAnswersRequestsWithoutAListener(t *testing.T) {
	g := okGate(&fakeBackend{})
	var out strings.Builder
	input := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"list_sessions","arguments":{}}}` + "\n"
	err := ServeStdio(context.Background(), strings.NewReader(input), &out, Config{
		Gate: func() gate.Gate { return g }, ServerName: "motty", Version: "1",
	})
	if err != nil {
		t.Fatal(err)
	}
	replies := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(replies) != 3 {
		t.Fatalf("replies = %q", replies)
	}
	joined := strings.Join(replies, "\n")
	for _, want := range []string{`"protocolVersion":"2025-06-18"`, `"name":"terminal_exec"`, "web:22"} {
		if !strings.Contains(joined, want) {
			t.Errorf("replies lack %s:\n%s", want, joined)
		}
	}
}

func TestServeStdioCancelsARunningCallWhenTheContextEnds(t *testing.T) {
	backend := &fakeBackend{block: true, execStarted: make(chan struct{}), execCtxDone: make(chan struct{})}
	g := okGate(backend)
	g.Mode = gate.ModeAuto
	ctx, cancel := context.WithCancel(context.Background())
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	var out strings.Builder
	go func() {
		done <- ServeStdio(ctx, reader, &out, Config{Gate: func() gate.Gate { return g }})
	}()
	io.WriteString(writer, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"terminal_exec","arguments":{"command":"ls"}}}`+"\n")
	select {
	case <-backend.execStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("the command never started")
	}
	cancel()
	select {
	case <-backend.execCtxDone:
	case <-time.After(2 * time.Second):
		t.Fatal("the running command was not canceled")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("ServeStdio returned nil after its context ended")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeStdio did not return")
	}
}

func TestInstructionsAreTheCallersOrTheDefault(t *testing.T) {
	g := okGate(&fakeBackend{})
	initialize := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n"
	for _, test := range []struct{ configured, want string }{
		{"Work on saved hosts.", "Work on saved hosts."},
		{"", "terminal sessions the user has open"},
	} {
		var out strings.Builder
		cfg := Config{Gate: func() gate.Gate { return g }, Instructions: test.configured}
		if err := ServeStdio(context.Background(), strings.NewReader(initialize), &out, cfg); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.String(), test.want) {
			t.Errorf("instructions %q: reply %s lacks %q", test.configured, out.String(), test.want)
		}
	}
}

// TestStdioToolsChangeWhileServing covers a server whose tools follow a setting
// (#2200): the stdio transport declares listChanged, an initialized client is
// told when the list changed and nothing else, the next tools/list is the new
// list, and a tool taken away cannot be called through an older list.
func TestStdioToolsChangeWhileServing(t *testing.T) {
	g := okGate(&fakeBackend{})
	all := tools.All()
	var readOnly []tools.Spec
	for _, spec := range all {
		if spec.Kind == tools.Read {
			readOnly = append(readOnly, spec)
		}
	}
	server, err := NewStdio(Config{Gate: func() gate.Gate { return g }, Tools: readOnly})
	if err != nil {
		t.Fatal(err)
	}
	// Before the client initialized there is nobody to notify; its first
	// tools/list reads what is current.
	if err := server.SetTools(all); err != nil {
		t.Fatal(err)
	}
	if err := server.SetTools(readOnly); err != nil {
		t.Fatal(err)
	}
	input, requests := io.Pipe()
	output, replies := io.Pipe()
	done := make(chan error, 1)
	go func() { done <- server.Serve(context.Background(), input, replies); replies.Close() }()
	// Read on a goroutine of its own, as a client does: the pipe holds
	// nothing, so a notification waits for its reader.
	lines := make(chan string, 16)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	read := func() string {
		t.Helper()
		select {
		case line, ok := <-lines:
			if !ok {
				t.Fatal("the server stopped writing")
			}
			return line
		case <-time.After(5 * time.Second):
			t.Fatal("the server wrote nothing")
		}
		return ""
	}
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(requests, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if reply := read(); !strings.Contains(reply, `"listChanged":true`) {
		t.Fatalf("the stdio server does not declare listChanged: %s", reply)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if reply := read(); strings.Contains(reply, `"name":"terminal_exec"`) {
		t.Fatalf("the read-only list offers commands: %s", reply)
	}

	if err := server.SetTools(readOnly); err != nil {
		t.Fatal(err)
	}
	if err := server.SetTools(all); err != nil {
		t.Fatal(err)
	}
	if line := read(); line != `{"jsonrpc":"2.0","method":"notifications/tools/list_changed"}` {
		t.Fatalf("after the tools changed the client got %s", line)
	}
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if reply := read(); !strings.Contains(reply, `"name":"terminal_exec"`) {
		t.Fatalf("the list after the change = %s", reply)
	}

	if err := server.SetTools(readOnly); err != nil {
		t.Fatal(err)
	}
	if line := read(); !strings.Contains(line, "notifications/tools/list_changed") {
		t.Fatalf("taking tools away was not announced: %s", line)
	}
	send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"terminal_exec","arguments":{"command":"ls"}}}`)
	if reply := read(); !strings.Contains(reply, "unknown tool") {
		t.Fatalf("a tool taken away still runs: %s", reply)
	}
	requests.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The HTTP transport has no channel to the client between requests, so it must
// not promise notifications it cannot send.
func TestHTTPServerDoesNotDeclareListChanged(t *testing.T) {
	g := okGate(&fakeBackend{})
	server, err := New(Config{Token: GenerateToken(), Gate: func() gate.Gate { return g }})
	if err != nil {
		t.Fatal(err)
	}
	if reply := string(server.initialize(nil)); !strings.Contains(reply, `"listChanged":false`) {
		t.Fatalf("initialize = %s", reply)
	}
}

func TestStdioReloadRefusesUnsupportedProtocol(t *testing.T) {
	g := okGate(&fakeBackend{})
	server, err := NewStdio(Config{Gate: func() gate.Gate { return g }})
	if err != nil {
		t.Fatal(err)
	}
	server.Reload.Resume = "unsupported"
	var out strings.Builder
	err = server.Serve(context.Background(), strings.NewReader(""), &out)
	if err == nil || out.Len() != 0 {
		t.Fatalf("unsupported session resumed: output %q, error %v", out.String(), err)
	}
}

// A timeout completes the JSON-RPC request before a slow backend has
// necessarily finished cleaning up. A replacement must still wait for it.
func TestStdioReloadWaitsForTimedOutTool(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	release := make(chan struct{})
	defer close(release)
	server, err := NewStdio(Config{CallTimeout: 10 * time.Millisecond, Dispatch: func(context.Context, string, []byte) gate.Result {
		<-release
		return gate.Result{}
	}})
	if err != nil {
		t.Fatal(err)
	}
	input, requests := io.Pipe()
	defer requests.Close()
	output, replies := io.Pipe()
	defer output.Close()
	check := make(chan bool)
	defer close(check)
	server.Reload = StdioReload{Resume: supportedVersions[0], Pending: func() bool { return <-check }, Apply: func(string) { t.Error("reloaded during a tool call") }}
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, input, replies); replies.Close() }()
	read := bufio.NewReader(output)
	expect := func(want string) {
		t.Helper()
		line, err := read.ReadString('\n')
		if err != nil || !strings.Contains(line, want) {
			t.Fatalf("expected %s, got %q (%v)", want, line, err)
		}
	}
	expect("notifications/tools/list_changed")
	check <- false
	io.WriteString(requests, `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`+"\n")
	expect("timed out")
	check <- true
	io.WriteString(requests, `{"jsonrpc":"2.0","id":2,"method":"ping"}`+"\n")
	expect(`"id":2`)
	check <- false
	requests.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
