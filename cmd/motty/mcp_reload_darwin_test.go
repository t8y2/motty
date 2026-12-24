package main

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/workbench"
)

// The child runs twice under the same PID, like a client-owned mcp-serve.
// The marker stands in for a change to the installed application.
func TestMCPReloadHelper(t *testing.T) {
	marker := os.Getenv("MOTTY_TEST_RELOAD")
	if marker == "" {
		t.Skip("helper process")
	}
	ctx := context.Background()
	handoff := mcpReload(ctx, nil, workbench.AgentOptions{})
	reload := mcp.StdioReload{Resume: handoff.Resume}
	if state, _ := os.ReadFile(marker); reload.Resume != "" && string(state) == "incompatible" {
		os.Exit(0) // simulates an executable with no resume support
	}
	server, err := mcp.NewStdio(mcp.Config{Dispatch: func(ctx context.Context, _ string, _ []byte) gate.Result {
		return gate.Result{Text: fmt.Sprintf("pid=%d protocol=%s owner=%t", os.Getpid(), reload.Resume, gate.OutputOwner(ctx) != "")}
	}})
	if err != nil {
		t.Fatal(err)
	}
	if reload.Resume == "" {
		verified, err := os.Lstat(os.Args[0])
		if err != nil {
			t.Fatal(err)
		}
		reload.Pending = func() bool {
			if !mcpInputReady(os.Stdin) {
				return false
			}
			_, err := os.Stat(marker)
			return err == nil
		}
		reload.Apply = func(version string) {
			if state, _ := os.ReadFile(marker); string(state) == "incompatible" {
				// A process that exits successfully without resuming MCP
				// must leave the request on the original server.
				err := execMCP(ctx, os.Args[0], verified, version, os.Args)
				if err == nil || !strings.Contains(err.Error(), "did not resume") {
					os.Exit(1)
				}
				return
			}
			fmt.Fprintln(os.Stderr, execMCP(ctx, os.Args[0], verified, version, os.Args))
			os.Exit(1)
		}
	}
	server.Reload = reload
	if err := server.Serve(ctx, os.Stdin, os.Stdout); err != nil {
		t.Fatal(err)
	}
	os.Exit(0)
}

func TestMCPReloadRejectsChangedExecutable(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "motty")
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	verified, err := os.Lstat(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(exe, exe+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exe, nil, 0600); err != nil {
		t.Fatal(err)
	}
	err = execMCP(context.Background(), exe, verified, "2025-03-26", []string{exe})
	if err == nil || !strings.Contains(err.Error(), "changed after verification") {
		t.Fatalf("expected to reject replacement before starting it, got %v", err)
	}
}

func TestMCPReloadKeepsClientPipesAndSession(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	marker := filepath.Join(t.TempDir(), "updated")
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMCPReloadHelper$")
	cmd.Env = append(os.Environ(), "MOTTY_TEST_RELOAD="+marker)
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if cmd.ProcessState == nil {
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	reader := bufio.NewReader(out)
	read := func(want string) {
		t.Helper()
		line, err := reader.ReadString('\n')
		if err != nil || !strings.Contains(line, want) {
			t.Fatalf("want %q, got %.300s (%v)", want, line, err)
		}
	}
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	read(`"protocolVersion":"2025-03-26"`)
	fmt.Fprintln(in, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
	read(`"id":2`)
	if err := os.WriteFile(marker, []byte("incompatible"), 0600); err != nil {
		t.Fatal(err)
	}
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`)
	read(fmt.Sprintf("pid=%d protocol= owner=true", cmd.Process.Pid))
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	// The request waking the server must survive exec, including a partial line.
	fmt.Fprint(in, `{"jsonrpc":"2.0","id":3,`)
	read("notifications/tools/list_changed")
	fmt.Fprintln(in, `"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`)
	read(fmt.Sprintf("pid=%d protocol=2025-03-26 owner=true", cmd.Process.Pid))
	fmt.Fprintln(in, `{"jsonrpc":"2.0","id":4,"method":"ping"}`)
	read(`"id":4`)
	in.Close()
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
}
