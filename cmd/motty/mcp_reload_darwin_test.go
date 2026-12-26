package main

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
	"syscall"
	"testing"
	"time"

	"motty/internal/ai/mcp"
	"motty/internal/ai/store"
	"motty/internal/appconfig"
	"motty/internal/configstore"
)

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
	err = checkMCPExecutable(exe, verified)
	if err == nil || !strings.Contains(err.Error(), "changed after verification") {
		t.Fatalf("expected to reject replacement before starting it, got %v", err)
	}
}

// Exercise the real signal handling, directory watch and restore checks with
// a private profile. The supervisor runs in the test process so we can signal
// only the worker it accepted.
func TestMCPWorkerHelper(t *testing.T) {
	dir := os.Getenv("MOTTY_TEST_WORKER_PROFILE")
	if dir == "" {
		t.Skip("worker subprocess only")
	}
	args := []string{"--data-dir", dir, "--allow-tool=list_hosts"}
	if os.Getenv("MOTTY_TEST_UPLOAD") != "" {
		args = append(args, "--allow-tool=sftp_upload")
	} else {
		args = append(args, "--access=observe")
	}
	os.Exit(runMCPServe(args))
}

func workerProfile(t *testing.T) (string, *store.Store, func(...string)) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := configstore.Open(filepath.Join(dir, "config.db"), appconfig.ConfigFormat)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Close()
	db, err := store.Open(aiDatabasePath(dir))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if os.Getenv("MOTTY_TEST_UPLOAD") != "" {
		if err := db.SetSetting("ai.mcp.stdio.mode", "allow-all"); err != nil {
			t.Fatal(err)
		}
	}
	return dir, db, func(paths ...string) {
		t.Helper()
		data, err := json.Marshal(paths)
		if err != nil {
			t.Fatal(err)
		}
		if err := db.SetSetting("ai.mcp.stdio.transfer_roots", string(data)); err != nil {
			t.Fatal(err)
		}
	}
}

func testWorkerCommand(dir string, previous *mcp.WorkerState) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^TestMCPWorkerHelper$")
	cmd.Env = append(mcpWorkerEnv("", previous), "MOTTY_TEST_WORKER_PROFILE="+dir)
	cmd.Stderr = os.Stderr
	return cmd
}

func TestMCPWorkerRecovery(t *testing.T) {
	for _, tc := range []struct {
		name        string
		signal      syscall.Signal
		changeRoots bool
		retarget    bool
		offline     bool
		upload      bool
		restrictKey string
		restrictTo  string
	}{
		{name: "SIGTERM", signal: syscall.SIGTERM},
		{name: "healthyUpload", signal: syscall.SIGKILL, upload: true},
		{name: "offlineSavedRoot", signal: syscall.SIGKILL, offline: true},
		{name: "offlineSavedRootWithUpload", signal: syscall.SIGKILL, offline: true, upload: true},
		{name: "lastRootRemoved", signal: syscall.SIGKILL, upload: true, restrictKey: "ai.mcp.stdio.transfer_roots"},
		{name: "accessLowered", signal: syscall.SIGKILL, upload: true, restrictKey: "ai.mcp.stdio.mode", restrictTo: "observe"},
		{name: "settingsChangedBeforeCrash", signal: syscall.SIGKILL, changeRoots: true},
		{name: "retargetedSavedRoot", signal: syscall.SIGKILL, retarget: true},
		{name: "retargetedOnlyUploadRoot", signal: syscall.SIGKILL, retarget: true, upload: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.upload {
				t.Setenv("MOTTY_TEST_UPLOAD", "1")
			}
			dir, db, setRoots := workerProfile(t)
			root := t.TempDir()
			link := filepath.Join(t.TempDir(), "shared")
			if err := os.Symlink(root, link); err != nil {
				t.Fatal(err)
			}
			setRoots(link)
			accepted := make(chan *os.Process, 2)
			supervisor := mcp.Supervisor{Log: os.Stderr, Command: func(_ context.Context, previous *mcp.WorkerState) (*exec.Cmd, func(mcp.WorkerState) error, error) {
				cmd := testWorkerCommand(dir, previous)
				return cmd, func(mcp.WorkerState) error {
					accepted <- cmd.Process
					return nil
				}, nil
			}}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			in, requests := io.Pipe()
			output, replies := io.Pipe()
			done := make(chan error, 1)
			go func() {
				err := supervisor.Serve(ctx, in, replies)
				replies.Close()
				in.Close()
				done <- err
			}()
			defer func() {
				requests.Close()
				output.Close()
				if err := <-done; err != nil {
					t.Errorf("supervisor: %v", err)
				}
			}()
			reader := bufio.NewReader(output)
			expect := func(want string) string {
				t.Helper()
				line, err := reader.ReadString('\n')
				if err != nil || !strings.Contains(line, want) {
					t.Fatalf("want %q, got %.300s (%v)", want, line, err)
				}
				return line
			}
			expectTools := func(upload bool) {
				t.Helper()
				line := expect(`"name":"list_hosts"`)
				if strings.Contains(line, `"name":"sftp_upload"`) != upload {
					t.Fatalf("expected sftp_upload=%t, got %.300s", upload, line)
				}
			}
			// A tools/list can return the existing catalog while a background
			// check verifies a returning volume. The notification and response
			// can arrive in either order. Fetch the new catalog after both.
			expectUploadRestored := func() {
				t.Helper()
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":13,"method":"tools/list"}`)
				list := expect("")
				if strings.Contains(list, "notifications/tools/list_changed") {
					list = expect(`"id":13`)
				} else {
					expect("notifications/tools/list_changed")
				}
				if !strings.Contains(list, `"id":13`) || !strings.Contains(list, `"name":"list_hosts"`) {
					t.Fatalf("missing tools/list response: %.300s", list)
				}
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":14,"method":"tools/list"}`)
				expectTools(true)
			}
			fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
			expect(`"protocolVersion":"2025-03-26"`)
			fmt.Fprintln(requests, `{"jsonrpc":"2.0","method":"notifications/initialized"}`)
			fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`)
			expectTools(tc.upload)
			old := <-accepted
			if tc.restrictKey != "" {
				if err := db.SetSetting(tc.restrictKey, tc.restrictTo); err != nil {
					t.Fatal(err)
				}
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":10,"method":"tools/list"}`)
				expect("notifications/tools/list_changed")
				expectTools(false)
			}
			if tc.changeRoots {
				// Same catalog, different path. Do not issue an intervening RPC
				// or wait for the filesystem to deliver the change.
				setRoots(t.TempDir())
			}
			stop := func(proc *os.Process) {
				t.Helper()
				if err := proc.Signal(tc.signal); err != nil {
					t.Fatal(err)
				}
				for deadline := time.Now().Add(4 * time.Second); !errors.Is(proc.Signal(syscall.Signal(0)), os.ErrProcessDone); time.Sleep(10 * time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatal("supervisor did not reap the signalled worker while idle")
					}
				}
			}
			stop(old)
			if tc.offline {
				if err := os.Rename(link, link+".old"); err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 2; i++ {
					fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":5,"method":"ping"}`)
					expect("notifications/tools/list_changed")
					expect(`"id":5`)
					fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":6,"method":"tools/list"}`)
					expectTools(false)
					if i == 0 {
						stop(<-accepted)
					}
				}
				if err := os.Symlink(t.TempDir(), link); err != nil {
					t.Fatal(err)
				}
				// A different target must not become usable, even after two
				// replacements saw only a missing directory.
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":7,"method":"tools/list"}`)
				expectTools(false)
				if tc.upload {
					// The original target can return without a settings edit,
					// another restart, or any other tool being called.
					if err := os.Rename(link+".old", link); err != nil {
						t.Fatal(err)
					}
					expectUploadRestored()
					return
				}
				stop(<-accepted)
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":8,"method":"ping"}`)
				expect("notifications/tools/list_changed")
				expect(`"id":8,"result":{}`)
				return
			}
			if tc.retarget {
				// Editing the saved list must not legitimize a different
				// symlink target for a directory that stayed in the list.
				if err := os.Rename(link, link+".old"); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(t.TempDir(), link); err != nil {
					t.Fatal(err)
				}
				if !tc.upload {
					setRoots(link, t.TempDir())
				}
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":99,"method":"ping"}`)
				expect("notifications/tools/list_changed")
				expect(`"id":99,"result":{}`)
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":100,"method":"tools/list"}`)
				expectTools(false)
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":101,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`)
				expect(`"isError":false`)
				if err := os.Rename(link+".old", link); err != nil {
					t.Fatal(err)
				}
				if tc.upload {
					expectUploadRestored()
				}
				return
			}
			fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":3,"method":"ping"}`)
			expect("notifications/tools/list_changed")
			expect(`"id":3`)
			fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":4,"method":"tools/list"}`)
			expectTools(tc.upload && tc.restrictKey == "")
			if tc.restrictKey != "" {
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"list_hosts","arguments":{}}}`)
				expect(`"isError":false`)
				fmt.Fprintln(requests, `{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"sftp_upload","arguments":{}}}`)
				expect("unknown tool: sftp_upload")
				setRoots(link)
				if err := db.SetSetting("ai.mcp.stdio.mode", "allow-all"); err != nil {
					t.Fatal(err)
				}
				expectUploadRestored()
			}
		})
	}
}

// Inspect only private frames. Replacing one saved folder with another does
// not alter the tool catalog and must not require even a ping from the client.
func TestMCPWorkerPublishesSavedRoots(t *testing.T) {
	dir, _, setRoots := workerProfile(t)
	link := filepath.Join(t.TempDir(), "shared")
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	setRoots(link)
	cmd := testWorkerCommand(dir, nil)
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
	timeout := time.AfterFunc(10*time.Second, func() { cmd.Process.Kill() })
	defer func() {
		defer timeout.Stop()
		in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("worker: %v", err)
		}
	}()
	decoder := json.NewDecoder(out)
	var start struct{ Ready *mcp.WorkerState }
	if err := decoder.Decode(&start); err != nil || start.Ready == nil || len(start.Ready.SavedRoots) != 1 {
		t.Fatalf("missing initial directory binding: %+v (%v)", start.Ready, err)
	}
	readUpdate := func() map[string]string {
		t.Helper()
		var update struct {
			SavedRoots map[string]string
			Data       []byte
			Seq        uint64
		}
		if err := decoder.Decode(&update); err != nil || update.SavedRoots == nil || len(update.Data) != 0 || update.Seq != 0 {
			t.Fatalf("expected a private settings update, got %+v (%v)", update, err)
		}
		return update.SavedRoots
	}
	if err := os.Rename(link, link+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(t.TempDir(), link); err != nil {
		t.Fatal(err)
	}
	added := t.TempDir()
	setRoots(link, added)
	next := readUpdate()
	for path, target := range start.Ready.SavedRoots {
		if len(next) != 2 || next[path] != target || target == "" {
			t.Fatalf("adding a folder changed a retained binding: %v -> %v", start.Ready.SavedRoots, next)
		}
	}
	setRoots(added)
	if next := readUpdate(); len(next) != 1 || maps.Equal(next, start.Ready.SavedRoots) {
		t.Fatalf("saved binding did not change: %v", next)
	}
	setRoots()
	if next := readUpdate(); len(next) != 0 {
		t.Fatalf("removed folder retained: %v", next)
	}
}
