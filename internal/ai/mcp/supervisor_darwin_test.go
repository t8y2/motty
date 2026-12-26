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
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
)

// Use real private pipes and process exits. The marker files stand in for
// a new installation, retained work and a command with a visible side effect.
func TestSupervisorWorkerHelper(t *testing.T) {
	dir := os.Getenv("MOTTY_TEST_WORKER")
	if dir == "" {
		t.Skip("worker subprocess only")
	}
	version := os.Getenv("MOTTY_TEST_VERSION")
	protocol := os.Getenv("MOTTY_TEST_PROTOCOL")
	if err := os.WriteFile(filepath.Join(dir, "attempt"), []byte(version), 0600); err != nil {
		panic(err)
	}
	ids := []string{"host_a"}
	switch version {
	case "exit":
		os.Exit(0)
	case "hang":
		time.Sleep(time.Minute)
	case "scope":
		ids = nil
	case "protocol":
		protocol = ""
	}
	exists := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	server, err := NewStdio(Config{Dispatch: func(ctx context.Context, _ string, _ []byte) gate.Result {
		if exists("crash") {
			file, err := os.OpenFile(filepath.Join(dir, "effects"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
			if err != nil {
				panic(err)
			}
			file.WriteString("ran")
			file.Close()
			os.Exit(2)
		}
		if exists("block") {
			if err := os.WriteFile(filepath.Join(dir, "started"), nil, 0600); err != nil {
				panic(err)
			}
		}
		for exists("block") {
			time.Sleep(time.Millisecond)
		}
		return gate.Result{Text: fmt.Sprintf("version=%s protocol=%s owner=%t", version, protocol, gate.OutputOwner(ctx) != "")}
	}})
	if err != nil {
		panic(err)
	}
	roots := func() map[string]string {
		if version == "roots" || exists("saved-folder") {
			return map[string]string{"new-folder": "target"}
		}
		return map[string]string{}
	}
	server.Reload = StdioReload{Resume: protocol, Worker: &Worker{
		Version: version, HostIDs: ids, SavedRoots: roots(),
		ResumeState: func(v string) string { return v + ":roots" },
		CanReload: func() bool {
			if exists("saved-folder") {
				if err := server.SetSavedRoots(roots()); err != nil {
					panic(err)
				}
			}
			if exists("slow") {
				time.Sleep(3500 * time.Millisecond)
				return false
			}
			if exists("stop-on-check") {
				os.Exit(2)
			}
			return !exists("busy")
		},
	}}
	if err := server.Serve(context.Background(), os.Stdin, os.Stdout); err != nil {
		panic(err)
	}
	os.Exit(0)
}

type supervisorClient struct {
	t   *testing.T
	dir string
	in  *io.PipeWriter
	out *bufio.Reader
}

func (c supervisorClient) mark(name, value string) {
	c.t.Helper()
	if err := os.WriteFile(filepath.Join(c.dir, name), []byte(value), 0600); err != nil {
		c.t.Fatal(err)
	}
}

func (c supervisorClient) send(line string) {
	c.t.Helper()
	if _, err := fmt.Fprintln(c.in, line); err != nil {
		c.t.Fatal(err)
	}
}

func (c supervisorClient) expect(want string) {
	c.t.Helper()
	line, err := c.out.ReadString('\n')
	if err != nil || !strings.Contains(line, want) {
		c.t.Fatalf("want %q, got %.300s (%v)", want, line, err)
	}
}

func testSupervisor(dir string) Supervisor {
	path := filepath.Join(dir, "update")
	return Supervisor{
		Log:            io.Discard,
		StartupTimeout: 2 * time.Second,
		Pending: func() bool {
			_, err := os.Stat(path)
			return err == nil
		},
		Command: func(ctx context.Context, previous *WorkerState) (*exec.Cmd, func(WorkerState) error, error) {
			version, protocol := "1", ""
			if previous != nil {
				version = previous.Version
				protocol, _, _ = strings.Cut(previous.Resume, ":")
				if b, err := os.ReadFile(path); err == nil {
					version = string(b)
				}
			}
			cmd := exec.Command(os.Args[0], "-test.run=^TestSupervisorWorkerHelper$")
			cmd.Env = append(os.Environ(), "MOTTY_TEST_WORKER="+dir, "MOTTY_TEST_VERSION="+version, "MOTTY_TEST_PROTOCOL="+protocol)
			cmd.Stderr = os.Stderr
			commit := func(state WorkerState) error {
				if state.Version == "changed" {
					return errors.New("executable changed during startup")
				}
				if state.Version != "1" {
					os.Remove(path)
				}
				return nil
			}
			return cmd, commit, nil
		},
	}
}

func startTestSupervisor(t *testing.T) supervisorClient {
	t.Helper()
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	s := testSupervisor(dir)
	in, requests := io.Pipe()
	output, replies := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := s.Serve(ctx, in, replies)
		in.Close()
		replies.Close()
		done <- err
	}()
	t.Cleanup(func() {
		defer cancel()
		requests.Close()
		output.Close()
		if err := <-done; err != nil {
			t.Errorf("supervisor: %v", err)
		}
	})
	c := supervisorClient{t, dir, requests, bufio.NewReader(output)}
	c.send(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	c.expect(`"protocolVersion":"2025-03-26"`)
	// tools/list marks the session initialized and has a reply we can wait
	// for. A concurrent notification could still be in flight at handoff.
	c.send(`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	c.expect(`"id":2`)
	return c
}

const workerCall = `{"jsonrpc":"2.0","id":"rpc","method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`

func TestSupervisorRejectsFailedCandidate(t *testing.T) {
	for _, failure := range []string{"exit", "hang", "scope", "protocol", "changed", "roots"} {
		t.Run(failure, func(t *testing.T) {
			c := startTestSupervisor(t)
			c.mark("update", failure)
			c.send(workerCall)
			c.expect("version=1 protocol= owner=true")
			if got, err := os.ReadFile(filepath.Join(c.dir, "attempt")); err != nil || string(got) != failure {
				t.Fatalf("candidate %q did not start: %q (%v)", failure, got, err)
			}
		})
	}
}

func TestSupervisorHandoff(t *testing.T) {
	c := startTestSupervisor(t)
	c.mark("busy", "")
	c.mark("update", "2")
	c.send(workerCall)
	c.expect("version=1 protocol= owner=true")
	if err := os.Remove(filepath.Join(c.dir, "busy")); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"2", "3"} {
		c.mark("update", version)
		fmt.Fprint(c.in, workerCall[:15])
		c.send(workerCall[15:])
		c.expect("notifications/tools/list_changed")
		c.expect("version=" + version + " protocol=2025-03-26 owner=true")
	}
}

func TestSupervisorRetainsSavedTargets(t *testing.T) {
	s := workerSlot{state: &WorkerState{SavedRoots: map[string]string{
		"link": "original", "offline": "volume", "removed": "old",
	}}}
	s.updateSavedRoots(map[string]string{"link": "other", "offline": "", "added": "new"})
	if !maps.Equal(s.state.SavedRoots, map[string]string{"link": "original", "offline": "volume", "added": "new"}) {
		t.Fatalf("retained target changed: %v", s.state.SavedRoots)
	}
	s.updateSavedRoots(map[string]string{})
	s.updateSavedRoots(map[string]string{"link": "other"})
	if !maps.Equal(s.state.SavedRoots, map[string]string{"link": "other"}) {
		t.Fatal("explicit re-grant retained the old target")
	}
}

func TestSupervisorRootUpdateDuringHandoff(t *testing.T) {
	c := startTestSupervisor(t)
	c.mark("saved-folder", "")
	c.mark("update", "2")
	c.send(workerCall)
	// The old worker sends the settings frame before its idle reply. It
	// must update the pinned directories without reaching the client.
	c.expect("notifications/tools/list_changed")
	c.expect("version=2 protocol=2025-03-26 owner=true")
}

func TestSupervisorConcurrentCalls(t *testing.T) {
	c := startTestSupervisor(t)
	c.mark("block", "")
	c.send(workerCall)
	for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(time.Millisecond) {
		if _, err := os.Stat(filepath.Join(c.dir, "started")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("worker did not start dispatch")
		}
	}
	c.mark("update", "2")
	c.send(`{"jsonrpc":"2.0","id":3,"method":"ping","Seq":7,"Ready":{}}`)
	c.expect(`"id":3`)
	if err := os.Remove(filepath.Join(c.dir, "block")); err != nil {
		t.Fatal(err)
	}
	c.expect("version=1 protocol= owner=true")
	c.send(workerCall)
	c.expect("notifications/tools/list_changed")
	c.expect("version=2 protocol=2025-03-26 owner=true")
}

func TestSupervisorKeepsSlowWorker(t *testing.T) {
	c := startTestSupervisor(t)
	c.mark("slow", "")
	c.mark("update", "2")
	c.send(workerCall)
	c.expect("request not sent")
	c.send(workerCall)
	c.expect("version=1 protocol= owner=true")
}

func TestSupervisorLosesWorkerDuringStatus(t *testing.T) {
	c := startTestSupervisor(t)
	c.mark("stop-on-check", "")
	c.mark("update", "2")
	c.send(workerCall)
	c.expect("notifications/tools/list_changed")
	c.expect("version=2 protocol=2025-03-26 owner=true")
}

// Enter the input branch directly so the test doesn't depend on which ready
// channel select picks. An open pipe after EOF catches writes to the old worker.
func TestSupervisorExitAtForward(t *testing.T) {
	for _, failure := range []string{"EOF", "zero", "zero-no-replacement", "partial"} {
		t.Run(failure, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			dir := t.TempDir()
			var out strings.Builder
			s := workerSlot{Supervisor: testSupervisor(dir), out: &out, pending: make(map[uint64]pendingLine)}
			if err := s.replace(ctx); err != nil {
				t.Fatal(err)
			}
			defer s.stop()
			s.state.Resume = "2025-03-26:roots"
			old := s.current
			frames := make(chan workerFrame)
			old.frames = frames
			data := workerCall
			if failure == "EOF" {
				close(frames)
			} else {
				r, w, err := os.Pipe()
				if err != nil {
					t.Fatal(err)
				}
				old.in.Close()
				old.in = w
				switch failure {
				case "partial":
					// Force a short write by closing the reader after the first
					// bytes of a frame larger than the pipe buffer.
					data += strings.Repeat(" ", 1<<20)
					go func() {
						var b [1]byte
						r.Read(b[:])
						r.Close()
					}()
				case "zero":
					r.Close()
					s.pending[1] = pendingLine{id: json.RawMessage("1")}
				case "zero-no-replacement":
					r.Close()
					s.Pending = nil // fail the replacement, not a pre-send update check
					if err := os.WriteFile(filepath.Join(dir, "update"), []byte("exit"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			if err := s.forward(ctx, workerFrame{Seq: 2, Data: []byte(data)}); err != nil {
				t.Fatal(err)
			}
			if failure == "partial" || failure == "zero-no-replacement" {
				want := "outcome unknown"
				if failure == "zero-no-replacement" {
					want = "request not sent"
				}
				if !strings.Contains(out.String(), want) || !strings.Contains(out.String(), `"id":"rpc"`) || s.current != nil || len(s.pending) != 0 {
					t.Fatalf("unexpected failure or replay: %s", out.String())
				}
				return
			}
			if s.current == nil || s.current == old || len(s.pending) != 1 || string(s.pending[2].id) != `"rpc"` {
				t.Fatalf("first request did not go to a replacement: %s", out.String())
			}
			if failure == "zero" && (!strings.Contains(out.String(), `"id":1`) || !strings.Contains(out.String(), "outcome unknown")) {
				t.Fatalf("lost the older in-flight request: %s", out.String())
			}
			select {
			case f := <-s.current.frames:
				if f.Seq != 2 || !strings.Contains(string(f.Data), "protocol=2025-03-26 owner=true") {
					t.Fatalf("replacement did not answer: %s", f.Data)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestSupervisorDoesNotReplay(t *testing.T) {
	c := startTestSupervisor(t)
	c.mark("crash", "")
	c.send(workerCall)
	c.expect("outcome unknown")
	if err := os.Remove(filepath.Join(c.dir, "crash")); err != nil {
		t.Fatal(err)
	}
	c.send(`{"jsonrpc":"2.0","id":3,"method":"ping"}`)
	c.expect("notifications/tools/list_changed")
	c.expect(`"id":3`)
	b, err := os.ReadFile(filepath.Join(c.dir, "effects"))
	if err != nil || string(b) != "ran" {
		t.Fatalf("expected exactly one side effect, got %q (%v)", b, err)
	}
}

func TestSupervisorBatchRecovery(t *testing.T) {
	c := startTestSupervisor(t)
	expectErrors := func(message string, ids ...string) {
		t.Helper()
		line, err := c.out.ReadBytes('\n')
		var replies []rpcResponse
		if err != nil || json.Unmarshal(line, &replies) != nil || len(replies) != len(ids) {
			t.Fatalf("expected errors for %v, got %.400s (%v)", ids, line, err)
		}
		for i, r := range replies {
			if string(r.ID) != ids[i] || r.Error == nil || r.Error.Code != codeTransport || !strings.Contains(r.Error.Message, message) {
				t.Fatalf("expected %q for %s, got %.400s", message, ids[i], line)
			}
		}
	}
	const notice = `{"jsonrpc":"2.0","method":"notifications/initialized"}`
	const ping = `{"jsonrpc":"2.0","id":9007199254740993,"method":"ping"}`
	const missingMethod = `{"jsonrpc":"2.0","id":"missing"}`
	const response = `{"jsonrpc":"2.0","id":4,"error":{"code":-1,"message":"ignored"}}`
	c.mark("crash", "")
	c.send("[" + workerCall + "," + notice + "," + missingMethod + "," + response + "," + ping + "]")
	expectErrors("outcome unknown", `"rpc"`, `"missing"`, "9007199254740993")
	if err := os.Remove(filepath.Join(c.dir, "crash")); err != nil {
		t.Fatal(err)
	}

	// Failed startup must also answer in batch form, even for a single
	// request. Notifications and client responses need no reply.
	c.mark("update", "exit")
	c.send("[" + notice + "]")
	c.send("[" + response + "," + missingMethod + "]")
	expectErrors("request not sent", `"missing"`)
	c.send(`[{"jsonrpc":"2.0","id":4,"result":{}},` + ping + "]")
	expectErrors("request not sent", "9007199254740993")
	c.mark("update", "2")
	c.send("[" + ping + "]")
	c.expect("notifications/tools/list_changed")
	c.expect(`[{"jsonrpc":"2.0","id":9007199254740993,"result":{}}]`)
	if b, err := os.ReadFile(filepath.Join(c.dir, "effects")); err != nil || string(b) != "ran" {
		t.Fatalf("expected exactly one side effect, got %q (%v)", b, err)
	}
}
