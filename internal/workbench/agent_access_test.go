package workbench

import (
	"bufio"
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"motty/internal/ai/store"
)

// TestServeAgentMCPFollowsTheAccessLevelWhileRunning covers #2200: a client
// keeps `motty mcp-serve` running, so a level changed in Motty must reach the
// running server. Raising it offers the new tools without a restart, and the
// client is told so before it makes another call; lowering it takes them away
// at once and stops the background command the higher level started.
func TestServeAgentMCPFollowsTheAccessLevelWhileRunning(t *testing.T) {
	world := newAgentWorld(t)
	saveAgentState(t, world, true)
	started, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	world.server.commandHandler = func(channel ssh.Channel, command string, closed <-chan struct{}) {
		if command != "sleep 30" {
			io.WriteString(channel, "ran "+command+"\n")
			channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			channel.Close()
			return
		}
		started <- struct{}{}
		<-closed
		ended <- struct{}{}
	}
	setMode := func(value string) {
		t.Helper()
		db, err := store.Open(world.options.AIDatabasePath)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		if err := db.SetSetting(agentModeSetting, value); err != nil {
			t.Fatal(err)
		}
	}
	setMode(AgentModeReadOnly)

	input, requests := io.Pipe()
	output, replies := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeAgentMCP(ctx, input, replies, world.options)
		replies.Close()
	}()
	t.Cleanup(func() {
		requests.Close()
		cancel()
		<-done
	})
	lines := make(chan string, 64)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(output)
		scanner.Buffer(nil, 1<<20)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
	}()
	send := func(line string) {
		t.Helper()
		if _, err := io.WriteString(requests, line+"\n"); err != nil {
			t.Fatal(err)
		}
	}
	// next waits for the line that contains want.
	next := func(want string) string {
		t.Helper()
		deadline := time.After(10 * time.Second)
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					t.Fatalf("the server ended while waiting for %s", want)
				}
				if strings.Contains(line, want) {
					return line
				}
			case <-deadline:
				t.Fatalf("no line with %s", want)
			}
		}
	}
	const changed = `"method":"notifications/tools/list_changed"`
	send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`)
	if reply := next(`"id":1`); !strings.Contains(reply, `"listChanged":true`) {
		t.Fatalf("initialize = %s", reply)
	}
	send(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	if reply := next(`"id":2`); strings.Contains(reply, `"name":"terminal_exec"`) {
		t.Fatalf("the read-only list offers commands: %s", reply)
	}

	// Raised in Motty: the client hears of it without calling anything.
	setMode(AgentModeCommands)
	next(changed)
	send(`{"jsonrpc":"2.0","id":3,"method":"tools/list"}`)
	if reply := next(`"id":3`); !strings.Contains(reply, `"name":"terminal_exec"`) || !strings.Contains(reply, `"name":"terminal_start"`) {
		t.Fatalf("the list after raising the level = %s", reply)
	}
	send(`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"terminal_exec","arguments":{"command":"echo hello"}}}`)
	if reply := next(`"id":4`); !strings.Contains(reply, "ran echo hello") {
		t.Fatalf("a command after raising the level = %s", reply)
	}
	send(`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"terminal_start","arguments":{"command":"sleep 30"}}}`)
	if reply := next(`"id":5`); strings.Contains(reply, `"isError":true`) {
		t.Fatalf("terminal_start = %s", reply)
	}
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		t.Fatal("the background command never started")
	}

	// Lowered in Motty: the tools go, and so does what they started.
	setMode(AgentModeReadOnly)
	next(changed)
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the background command kept running after the level was lowered")
	}
	send(`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"terminal_exec","arguments":{"command":"echo again"}}}`)
	if reply := next(`"id":6`); !strings.Contains(reply, "unknown tool") {
		t.Fatalf("a command after lowering the level = %s", reply)
	}
	for _, command := range world.server.ran() {
		if command == "echo again" {
			t.Fatal("a command ran after the level was lowered")
		}
	}
}
