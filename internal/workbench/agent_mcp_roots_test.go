package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/mcp"
	"motty/internal/ai/tools"
)

func saveAgentRoots(t *testing.T, b *agentBackend, paths ...string) {
	t.Helper()
	raw, err := json.Marshal(paths)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(raw)); err != nil {
		t.Fatal(err)
	}
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
}

func agentWithSavedRoots(t *testing.T, paths ...string) (*agentWorld, *agentBackend) {
	t.Helper()
	w := newAgentWorld(t)
	w.options.Reload.Supervised = true
	b, _ := testAgentDispatch(t, w)
	saveAgentRoots(t, b, paths...)
	waitSavedRootChecks(t, b)
	if !b.currentAccess().allows(tools.NameSFTPUpload) {
		t.Fatal("original worker did not offer uploads")
	}
	return w, b
}

func restoreAgentRoots(t *testing.T, w *agentWorld, b *agentBackend) *agentBackend {
	t.Helper()
	w.options.Reload.Restoring = true
	w.options.Reload.Resume = "2025-03-26"
	w.options.Reload.SavedRoots = b.savedRootPins
	r := w.backend()
	r.auditLog = b.auditLog
	if err := r.refreshAccessMode(probeSavedNone); err != nil {
		t.Fatal(err)
	}
	if err := r.validateTools(); err != nil {
		t.Fatal(err)
	}
	return r
}

// On restore, a healthy directory settles before Ready while a hung mount hits
// the bounded restore wait without blocking Ready, list_hosts, or uploads to
// the healthy directory.
func TestAgentReloadRestoreWithBlockedAndHealthyRoots(t *testing.T) {
	dir, stuck := t.TempDir(), t.TempDir()
	src := filepath.Join(dir, "test.txt")
	if err := os.WriteFile(src, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	w, original := agentWithSavedRoots(t, stuck, dir)
	b := restoreAgentRoots(t, w, original)
	b.restoreProbeWait = 25 * time.Millisecond
	unblock := make(chan struct{})
	defer func() {
		close(unblock)
		waitSavedRootChecks(t, b)
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		if path == stuck {
			<-unblock
		}
		return validateTransferRoot(path)
	}
	server, err := mcp.NewStdio(b.agentConfig())
	if err != nil {
		t.Fatal(err)
	}
	server.Reload.Resume = w.options.Reload.Resume
	server.Reload.Worker = &mcp.Worker{
		Version: "test", SavedRoots: b.savedRootPins, CanReload: b.canReload,
		ResumeState: func(v string) string { return reloadState(v, b.commandRoots) },
		OnReady:     func() { b.checkSavedRoots(savedRootsUnpinned) },
	}
	b.accessChanged = func(a *agentAccess) {
		if err := server.SetTools(a.catalog); err != nil {
			t.Error(err)
		}
	}
	b.probeRetainedSavedRoots(t.Context())
	if !b.currentAccess().allows(tools.NameSFTPUpload) || len(b.currentAccess().roots) != 1 {
		t.Fatalf("expected only healthy root active before Ready, got %d roots", len(b.currentAccess().roots))
	}
	in, write := io.Pipe()
	read, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(t.Context(), in, out)
		out.Close()
	}()
	timer := time.AfterFunc(2*waitBudget(), func() { read.Close(); write.Close() })
	defer func() {
		timer.Stop()
		write.Close()
		read.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	type frame struct {
		Ready *mcp.WorkerState
		Seq   int
		Data  []byte
	}
	dec, enc := json.NewDecoder(read), json.NewEncoder(write)
	get := func() frame {
		t.Helper()
		var f frame
		if err := dec.Decode(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	send := func(seq int, line string) {
		t.Helper()
		if err := enc.Encode(frame{Seq: seq, Data: []byte(line)}); err != nil {
			t.Fatal(err)
		}
	}
	if get().Ready == nil {
		t.Fatal("missing Ready frame")
	}
	send(1, fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sftp_upload","arguments":{"session":"host_web","local_path":%q,"remote_path":"upload.txt","wait":true}}}`, src))
	if f := get(); f.Seq != 1 || !strings.Contains(string(f.Data), `"isError":false`) {
		t.Fatalf("first upload failed: %s", f.Data)
	}
	if data, err := os.ReadFile(filepath.Join(w.server.root, "upload.txt")); err != nil || string(data) != "hello" {
		t.Fatalf("uploaded content = %q, err = %v", data, err)
	}
	// The hung mount must not be granted while its probe is still running.
	if _, err := b.transferPath(filepath.Join(stuck, "file"), false, false); err == nil {
		t.Fatal("hung mount granted before probe completed")
	}
}

// Adding or replacing a saved directory in ai.db before watchAccess fires
// still lets the first transfer targeting that directory succeed.
func TestAgentReloadNewlyAddedRootBeforeWatch(t *testing.T) {
	for _, replaceAll := range []bool{false, true} {
		name := "added"
		if replaceAll {
			name = "replaced"
		}
		t.Run(name, func(t *testing.T) {
			dir1, dir2 := t.TempDir(), t.TempDir()
			src := filepath.Join(dir2, "note.txt")
			if err := os.WriteFile(src, []byte("fresh"), 0600); err != nil {
				t.Fatal(err)
			}
			w, b := agentWithSavedRoots(t, dir1)
			defer waitSavedRootChecks(t, b)
			paths := []string{dir1, dir2}
			if replaceAll {
				paths = []string{dir2}
			}
			rawPaths, err := json.Marshal(paths)
			if err != nil {
				t.Fatal(err)
			}
			if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(rawPaths)); err != nil {
				t.Fatal(err)
			}
			// Call dispatch directly without running watchAccess or refreshAccess first.
			call := b.agentConfig().Dispatch
			ctx := gate.WithOutputOwner(t.Context(), "session-1")
			args := fmt.Sprintf(`{"session":"host_web","local_path":%q,"remote_path":"note.txt","wait":true}`, src)
			res := call(ctx, tools.NameSFTPUpload, []byte(args))
			if res.IsError {
				t.Fatalf("upload to newly configured root failed: %s", res.Text)
			}
			if data, err := os.ReadFile(filepath.Join(w.server.root, "note.txt")); err != nil || string(data) != "fresh" {
				t.Fatalf("uploaded content = %q, err = %v", data, err)
			}
		})
	}
}

// A transfer wait timeout runs inside dispatch so it is audited, and tools
// excluded by --allow-tool never wait on a pending directory check.
func TestAgentReloadTransferWaitLimitAndAudit(t *testing.T) {
	dir := t.TempDir()
	raw := []byte(fmt.Sprintf(`{"session":"host_web","local_path":%q,"remote_path":"file"}`, filepath.Join(dir, "file")))
	synctest.Test(t, func(t *testing.T) {
		b := &agentBackend{
			transferCtx:     t.Context(),
			savedDirs:       []agentTransferRoot{{configured: dir}},
			savedRootChecks: map[string]*savedRootCheck{dir: {done: make(chan struct{})}},
		}
		b.access.Store(&agentAccess{mode: gate.ModeAllowAll})
		start := time.Now()
		_, err := b.waitPendingTransferRoot(t.Context(), filepath.Join(dir, "file"))
		if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) != 3*time.Second {
			t.Fatalf("blocked transfer returned after %v: %v", time.Since(start), err)
		}
		// Command-line transfer roots take precedence and must not wait on a
		// hung saved root covering the same directory.
		b.commandRoots = []agentTransferRoot{{configured: dir, resolved: dir}}
		start = time.Now()
		if waited, err := b.waitPendingTransferRoot(t.Context(), filepath.Join(dir, "missing")); err != nil || waited || time.Since(start) != 0 {
			t.Fatalf("command-line root waited on hung saved root: waited=%t after %v (%v)", waited, time.Since(start), err)
		}
		b.commandRoots = nil
		if len(b.currentAccess().roots) != 0 {
			t.Fatal("timeout granted an unchecked directory")
		}
	})

	// Also verify dispatch audits a refused/timed-out transfer and skips waiting
	// for tools disallowed by --allow-tool.
	w := newAgentWorld(t)
	w.options.Reload.Supervised = true
	w.options.AllowedTools = []string{tools.NameSFTPDownload}
	b, _ := testAgentDispatch(t, w)
	if err := b.refreshAccess(); err != nil {
		t.Fatal(err)
	}
	unblock := make(chan struct{})
	defer func() {
		close(unblock)
		waitSavedRootChecks(t, b)
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		<-unblock
		return validateTransferRoot(path)
	}
	rawPaths, _ := json.Marshal([]string{dir})
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(rawPaths)); err != nil {
		t.Fatal(err)
	}
	call := b.agentConfig().Dispatch
	// CLI-disallowed upload must return immediately without waiting on dir.
	start := time.Now()
	res := call(t.Context(), tools.NameSFTPUpload, raw)
	if !res.IsError || time.Since(start) > time.Second {
		t.Fatalf("CLI-disallowed upload waited or succeeded (%v): %+v", time.Since(start), res)
	}
	// Canceled context on allowed download must return quickly and write an audit row.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	res = call(ctx, tools.NameSFTPDownload, raw)
	if !res.IsError {
		t.Fatalf("canceled download succeeded: %+v", res)
	}
	entries, err := b.auditLog.Audit(10)
	if err != nil || len(entries) < 2 {
		t.Fatalf("expected audit entries for both calls, got %d (%v)", len(entries), err)
	}
}

// A hung alias configured ahead of an already-verified (or faster) target
// directory must never block or time out transfers to the healthy directory.
func TestAgentReloadHealthyDirNotBlockedByHungAlias(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	local := filepath.Join(dir, "file")
	if err := os.WriteFile(local, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		b := &agentBackend{
			transferCtx:   t.Context(),
			savedRootPins: map[string]string{alias: dir, dir: dir},
		}
		b.options.Reload = AgentReload{Supervised: true, Restoring: true}
		b.access.Store(&agentAccess{mode: gate.ModeAllowAll})
		data, _ := json.Marshal([]string{alias, dir})
		saved := string(data)
		b.accessMu.Lock()
		b.savedRoots = &saved
		b.configureSavedRootsLocked(saved, true)
		b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == alias {
				time.Sleep(5 * time.Second) // hung past 3s deadline
				return agentTransferRoot{}, os.ErrNotExist
			}
			time.Sleep(500 * time.Millisecond)
			return validateTransferRoot(path)
		}
		b.checkSavedRootsLocked(savedRootsAll)
		b.accessMu.Unlock()
		defer waitSavedRootChecks(t, b)

		start := time.Now()
		if _, err := b.waitPendingTransferRoot(t.Context(), local); err != nil || time.Since(start) != 500*time.Millisecond {
			t.Fatalf("wait returned after %v (want 500ms): %v", time.Since(start), err)
		}
		if got, err := b.transferPath(local, true, false); err != nil || got != local {
			t.Fatalf("transferPath = %q, %v", got, err)
		}
		// A second call once dir is already verified must return immediately.
		start = time.Now()
		if waited, err := b.waitPendingTransferRoot(t.Context(), local); err != nil || waited || time.Since(start) != 0 {
			t.Fatalf("already-verified dir waited=%t after %v: %v", waited, time.Since(start), err)
		}
	})
}

// Removing a hung alias wakes a waiting transfer so it can proceed with the
// remaining directory on the same shared deadline.
func TestAgentReloadTransferRechecksRemovedBusyAlias(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	local := filepath.Join(dir, "file")
	if err := os.WriteFile(local, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, timeout := range []bool{false, true} {
		name := "recovers"
		if timeout {
			name = "shared timeout"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				b := &agentBackend{
					transferCtx:   t.Context(),
					savedRootPins: map[string]string{alias: dir, dir: dir},
				}
				b.options.Reload = AgentReload{Supervised: true, Restoring: true}
				b.access.Store(&agentAccess{mode: gate.ModeAllowAll})
				configure := func(paths ...string) {
					raw, _ := json.Marshal(paths)
					saved := string(raw)
					b.accessMu.Lock()
					defer b.accessMu.Unlock()
					first := b.savedRoots == nil
					b.savedRoots = &saved
					b.configureSavedRootsLocked(saved, first)
					b.checkSavedRootsLocked(savedRootsAll)
				}
				b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
					if path == alias {
						time.Sleep(5 * time.Second)
						return agentTransferRoot{}, os.ErrNotExist
					}
					if timeout {
						time.Sleep(4 * time.Second)
					} else {
						time.Sleep(2 * time.Second)
					}
					return validateTransferRoot(path)
				}
				configure(alias, dir)
				defer waitSavedRootChecks(t, b)
				time.AfterFunc(time.Second, func() { configure(dir) })
				start := time.Now()
				_, err := b.waitPendingTransferRoot(t.Context(), local)
				if timeout {
					if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) != 3*time.Second {
						t.Fatalf("expected 3s timeout, got %v after %v", err, time.Since(start))
					}
					return
				}
				if err != nil || time.Since(start) != 2*time.Second {
					t.Fatalf("expected recovery at 2s, got %v after %v", err, time.Since(start))
				}
			})
		})
	}
}

// A transient probe failure must not cancel an already-running transfer, while
// confirmed symlink retargeting or removing the directory from settings must.
func TestAgentReloadTransientProbeErrorKeepsActiveTransfer(t *testing.T) {
	original, other := t.TempDir(), t.TempDir()
	link := filepath.Join(t.TempDir(), "shared")
	if err := os.Symlink(original, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, b := agentWithSavedRoots(t, link)
	resolved := b.currentAccess().roots[0].resolved
	addTransfer := func() *atomic.Bool {
		canceled := &atomic.Bool{}
		b.mu.Lock()
		b.transfers = []*agentTransfer{{
			value:  gate.Transfer{ID: "t-1", LocalPath: filepath.Join(resolved, "big.bin"), State: "running"},
			cancel: func() { canceled.Store(true) },
		}}
		b.mu.Unlock()
		return canceled
	}
	// Transient probe error disables new transfers but keeps the running one.
	c1 := addTransfer()
	b.probeSavedRoot = func(string) (agentTransferRoot, error) {
		return agentTransferRoot{}, os.ErrDeadlineExceeded
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	if c1.Load() {
		t.Fatal("transient probe error canceled an active transfer")
	}
	if b.currentAccess().allows(tools.NameSFTPUpload) {
		t.Fatal("failed probe did not disable new transfers")
	}
	// Restore the root, then confirm retargeting DOES cancel active transfers.
	b.probeSavedRoot = validateTransferRoot
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	c2 := addTransfer()
	if err := os.Rename(link, link+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	if !c2.Load() {
		t.Fatal("confirmed symlink retargeting did not cancel the active transfer")
	}
	// Restore again, then test the continuous transition:
	// active transfer -> transient disappearance (keeps transfer) ->
	// reappears pointing to a different target (must cancel transfer).
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(link+".old", link); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	c3 := addTransfer()
	if err := os.Rename(link, link+".old"); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	if c3.Load() {
		t.Fatal("transient disappearance canceled the active transfer")
	}
	if err := os.Symlink(other, link); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	if !c3.Load() {
		t.Fatal("retargeting after transient offline did not cancel the active transfer")
	}
}

// Retargeting or removing one directory while another directory is transiently
// offline must cancel only the affected directory's transfer and keep the
// transiently offline directory's transfer running until it is removed or
// retargeted itself.
func TestAgentReloadRetargetOnlyCancelsAffectedRootTransfer(t *testing.T) {
	targetA, targetB, otherB, dirC := t.TempDir(), t.TempDir(), t.TempDir(), t.TempDir()
	linkA := filepath.Join(t.TempDir(), "linkA")
	linkB := filepath.Join(t.TempDir(), "linkB")
	if err := os.Symlink(targetA, linkA); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(targetB, linkB); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	_, b := agentWithSavedRoots(t, linkA, linkB)
	resolvedA := b.savedRootPins[linkA]
	resolvedB := b.savedRootPins[linkB]
	canceledA, canceledB := &atomic.Bool{}, &atomic.Bool{}
	b.mu.Lock()
	b.transfers = []*agentTransfer{
		{value: gate.Transfer{ID: "t-a", LocalPath: filepath.Join(resolvedA, "a.bin"), State: "running"}, cancel: func() { canceledA.Store(true) }},
		{value: gate.Transfer{ID: "t-b", LocalPath: filepath.Join(resolvedB, "b.bin"), State: "running"}, cancel: func() { canceledB.Store(true) }},
	}
	b.mu.Unlock()
	// Both A and B go transiently offline: both transfers stay alive.
	if err := os.Rename(linkA, linkA+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(linkB, linkB+".old"); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	if canceledA.Load() || canceledB.Load() {
		t.Fatalf("transient offline canceled transfers: A=%t B=%t", canceledA.Load(), canceledB.Load())
	}
	// B comes back pointing at a different target while A stays offline:
	// only B's transfer is canceled; A's stays running.
	if err := os.Symlink(otherB, linkB); err != nil {
		t.Fatal(err)
	}
	b.agentConfig().OnToolsList()
	waitSavedRootChecks(t, b)
	if canceledA.Load() || !canceledB.Load() {
		t.Fatalf("after B retargeted: A canceled=%t (want false), B canceled=%t (want true)", canceledA.Load(), canceledB.Load())
	}
	// Editing settings to add C and remove B while A stays offline must still
	// keep A's transfer running.
	saveAgentRoots(t, b, linkA, dirC)
	waitSavedRootChecks(t, b)
	if canceledA.Load() {
		t.Fatal("unrelated settings edit canceled transiently offline A's transfer")
	}
	// Removing A itself from settings must cancel A's transfer immediately.
	saveAgentRoots(t, b, dirC)
	waitSavedRootChecks(t, b)
	if !canceledA.Load() {
		t.Fatal("removing offline A from settings did not cancel A's transfer")
	}
}

// Removing hung mounts over time must not permanently exhaust the probe slots
// for replacement directories.
func TestAgentReloadReplacesBlockedRootsAtCapacity(t *testing.T) {
	stuck := make([]string, maxAgentTransferRoots)
	for i := range stuck {
		stuck[i] = t.TempDir()
	}
	_, b := agentWithSavedRoots(t, stuck...)
	added := t.TempDir()
	release := make(chan struct{})
	defer func() {
		close(release)
		waitSavedRootChecks(t, b)
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		if path != added {
			<-release
		}
		return validateTransferRoot(path)
	}
	b.checkSavedRoots(savedRootsAll)
	for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
		b.accessMu.Lock()
		n := len(b.savedRootChecks)
		b.accessMu.Unlock()
		if n == maxAgentTransferRoots {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("expected %d running checks, got %d", maxAgentTransferRoots, n)
		}
	}
	// Replace all 8 hung mounts with a new healthy directory.
	saveAgentRoots(t, b, added)
	for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
		if _, err := b.transferPath(filepath.Join(added, "file"), false, false); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("removed hung mounts starved the replacement directory")
		}
	}
	if _, err := b.transferPath(filepath.Join(stuck[0], "file"), false, false); err == nil {
		t.Fatal("removed mount retained access")
	}
}

// Ordinary calls recheck inactive directories so a returning volume recovers,
// without re-probing healthy directories on every tool call.
func TestAgentReloadChecksReturningRootOnCall(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "shared")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	_, b := agentWithSavedRoots(t, dir)
	var probes atomic.Int32
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		probes.Add(1)
		return validateTransferRoot(path)
	}
	cfg := b.agentConfig()
	// Healthy directory must not be re-probed on an ordinary call.
	if result := cfg.Dispatch(t.Context(), tools.NameListHosts, []byte("{}")); result.IsError {
		t.Fatal(result.Text)
	}
	waitSavedRootChecks(t, b)
	if got := probes.Load(); got != 0 {
		t.Fatalf("healthy directory was probed %d times during list_hosts", got)
	}
	// Going offline is detected by tools/list.
	if err := os.Rename(dir, dir+".offline"); err != nil {
		t.Fatal(err)
	}
	cfg.OnToolsList()
	waitSavedRootChecks(t, b)
	if b.currentAccess().allows(tools.NameSFTPUpload) {
		t.Fatal("offline directory still enabled")
	}
	// Returning online is detected on the next ordinary call.
	if err := os.Rename(dir+".offline", dir); err != nil {
		t.Fatal(err)
	}
	var notified bool
	b.accessChanged = func(a *agentAccess) { notified = a.allows(tools.NameSFTPUpload) }
	if result := cfg.Dispatch(t.Context(), tools.NameListHosts, []byte("{}")); result.IsError {
		t.Fatal(result.Text)
	}
	waitSavedRootChecks(t, b)
	if !notified || !b.currentAccess().allows(tools.NameSFTPDownload) {
		t.Fatal("ordinary call failed to restore transfers and notify the client")
	}
}

// Settings order determines resolution when a symlink sits inside another
// granted parent directory.
func TestAgentReloadSavedRootOrder(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	link := filepath.Join(dir, "shared")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	w, original := agentWithSavedRoots(t, link, dir)
	local := filepath.Join(link, "file")
	want, err := original.transferPath(local, false, false)
	if err != nil {
		t.Fatal(err)
	}
	b := restoreAgentRoots(t, w, original)
	hold, first := make(chan struct{}), make(chan struct{})
	release := sync.OnceFunc(func() { close(hold) })
	defer release()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		if path == link {
			<-hold
		}
		return validateTransferRoot(path)
	}
	b.accessChanged = func(*agentAccess) { close(first) }
	b.checkSavedRoots(savedRootsAll)
	select {
	case <-first:
	case <-time.After(waitBudget()):
		t.Fatal("parent did not complete first")
	}
	// Even with parent active, waiting for link respects cancellation for both
	// the symlink path and its resolved target.
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, path := range []string{local, want} {
		if _, err := b.waitPendingTransferRoot(ctx, path); !errors.Is(err, context.Canceled) {
			t.Fatalf("download of %s skipped pending verification: %v", path, err)
		}
	}
	release()
	waitSavedRootChecks(t, b)
	check := func() {
		t.Helper()
		if got, err := b.transferPath(local, false, false); err != nil || got != want {
			t.Fatalf("nested grant resolved to %q, want %q: %v", got, want, err)
		}
	}
	check()
	saveAgentRoots(t, b, dir, link)
	waitSavedRootChecks(t, b)
	if _, err := b.transferPath(local, false, false); err == nil {
		t.Fatal("a settings reorder should put the parent first and refuse the nested symlink")
	}
	saveAgentRoots(t, b, link, dir)
	waitSavedRootChecks(t, b)
	check()
}

// canReload publishes removed directories before reporting idle so live
// handoffs see an up-to-date snapshot, and duplicate paths are deduplicated.
func TestAgentReloadCanReloadSyncsAndDeduplicatesRoots(t *testing.T) {
	dir1, dir2 := t.TempDir(), t.TempDir()
	_, b := agentWithSavedRoots(t, dir1, dir1+string(filepath.Separator), dir2)
	if len(b.savedDirs) != 2 {
		t.Fatalf("expected duplicate path deduplicated, got %d savedDirs", len(b.savedDirs))
	}
	published := 0
	b.savedRootsChanged = func() { published++ }
	raw, _ := json.Marshal([]string{dir2})
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(raw)); err != nil {
		t.Fatal(err)
	}
	if !b.canReload() {
		t.Fatal("expected idle backend to allow reload")
	}
	if published != 1 || len(b.savedRootPins) != 1 {
		t.Fatalf("canReload did not sync removed root: published=%d pins=%v", published, b.savedRootPins)
	}
	// If canReload records a newly added directory before a failed handoff,
	// a later watcher refresh must still probe that unpinned directory.
	dir3 := t.TempDir()
	raw, _ = json.Marshal([]string{dir2, dir3})
	if err := b.auditLog.SetSetting(agentTransferRootsSetting, string(raw)); err != nil {
		t.Fatal(err)
	}
	if !b.canReload() {
		t.Fatal("expected idle backend to allow reload after adding dir3")
	}
	if err := b.refreshAccessMode(probeSavedChanged); err != nil {
		t.Fatal(err)
	}
	waitSavedRootChecks(t, b)
	if _, err := b.transferPath(filepath.Join(dir3, "file"), false, false); err != nil {
		t.Fatalf("watchAccess refresh did not probe unpinned dir3 left by canReload: %v", err)
	}
}

// With three overlapping roots [alias->data (offline/probing), data/inner->other
// (probing), data (verified)], uploading data/inner/file must wait for the
// explicit symlink grant instead of letting the earlier indirect alias drop it.
func TestAgentReloadOverlappingThreeRoots(t *testing.T) {
	dataDir, otherDir := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	inner := filepath.Join(dataDir, "inner")
	if err := os.Symlink(dataDir, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if err := os.Symlink(otherDir, inner); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	src := filepath.Join(inner, "payload.txt")
	if err := os.WriteFile(filepath.Join(otherDir, "payload.txt"), []byte("inner-ok"), 0600); err != nil {
		t.Fatal(err)
	}
	w, original := agentWithSavedRoots(t, alias, inner, dataDir)
	b := restoreAgentRoots(t, w, original)
	b.restoreProbeWait = 20 * time.Millisecond
	holdAlias, holdInner := make(chan struct{}), make(chan struct{})
	releaseInner := sync.OnceFunc(func() { close(holdInner) })
	releaseAlias := sync.OnceFunc(func() { close(holdAlias) })
	defer func() {
		releaseInner()
		releaseAlias()
		waitSavedRootChecks(t, b)
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		switch path {
		case alias:
			<-holdAlias
			return agentTransferRoot{}, os.ErrNotExist
		case inner:
			<-holdInner
		}
		return validateTransferRoot(path)
	}
	b.probeRetainedSavedRoots(t.Context())
	if len(b.currentAccess().roots) != 1 || b.currentAccess().roots[0].configured != dataDir {
		t.Fatalf("expected only dataDir verified before Ready, got %+v", b.currentAccess().roots)
	}
	time.AfterFunc(40*time.Millisecond, releaseInner)
	call := b.agentConfig().Dispatch
	ctx := gate.WithOutputOwner(t.Context(), "session-three")
	args := fmt.Sprintf(`{"session":"host_web","local_path":%q,"remote_path":"inner.txt","wait":true}`, src)
	res := call(ctx, tools.NameSFTPUpload, []byte(args))
	if res.IsError {
		t.Fatalf("upload through explicit symlink with 3 overlapping roots failed: %s", res.Text)
	}
	if got, err := os.ReadFile(filepath.Join(w.server.root, "inner.txt")); err != nil || string(got) != "inner-ok" {
		t.Fatalf("uploaded content = %q, err = %v", got, err)
	}
}

// When the sole saved directory takes longer than restoreProbeWait, a client
// sending sftp_upload immediately after Ready using its cached tool list must
// wait for verification instead of receiving JSON-RPC "unknown tool".
func TestAgentReloadSlowSoleRootFirstUpload(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "slow.txt")
	if err := os.WriteFile(src, []byte("slow-ok"), 0600); err != nil {
		t.Fatal(err)
	}
	w, original := agentWithSavedRoots(t, dir)
	b := restoreAgentRoots(t, w, original)
	b.restoreProbeWait = 20 * time.Millisecond
	release := make(chan struct{})
	unlock := sync.OnceFunc(func() { close(release) })
	defer func() {
		unlock()
		waitSavedRootChecks(t, b)
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		<-release
		return validateTransferRoot(path)
	}
	server, err := mcp.NewStdio(b.agentConfig())
	if err != nil {
		t.Fatal(err)
	}
	server.Reload.Resume = w.options.Reload.Resume
	server.Reload.Worker = &mcp.Worker{
		Version: "test", SavedRoots: b.savedRootPins, CanReload: b.canReload,
		ResumeState: func(v string) string { return reloadState(v, b.commandRoots) },
		OnReady:     func() { b.checkSavedRoots(savedRootsUnpinned) },
	}
	b.accessChanged = func(a *agentAccess) {
		if err := server.SetTools(a.catalog); err != nil {
			t.Error(err)
		}
	}
	b.probeRetainedSavedRoots(t.Context())
	if b.currentAccess().allows(tools.NameSFTPUpload) {
		t.Fatal("slow sole root should not be enabled before probe finishes")
	}
	in, write := io.Pipe()
	read, out := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- server.Serve(t.Context(), in, out)
		out.Close()
	}()
	timer := time.AfterFunc(2*waitBudget(), func() { read.Close(); write.Close() })
	defer func() {
		timer.Stop()
		write.Close()
		read.Close()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	type frame struct {
		Ready *mcp.WorkerState
		Seq   int
		Data  []byte
	}
	dec, enc := json.NewDecoder(read), json.NewEncoder(write)
	get := func() frame {
		t.Helper()
		var f frame
		if err := dec.Decode(&f); err != nil {
			t.Fatal(err)
		}
		return f
	}
	if get().Ready == nil {
		t.Fatal("missing Ready frame")
	}
	// Release the sole directory shortly after the cached upload arrives.
	time.AfterFunc(60*time.Millisecond, unlock)
	req := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"sftp_upload","arguments":{"session":"host_web","local_path":%q,"remote_path":"slow.txt","wait":true}}}`, src)
	if err := enc.Encode(frame{Seq: 1, Data: []byte(req)}); err != nil {
		t.Fatal(err)
	}
	var reply frame
	for {
		f := get()
		if f.Seq == 1 {
			reply = f
			break
		}
	}
	if !strings.Contains(string(reply.Data), `"isError":false`) {
		t.Fatalf("first upload to slow sole root failed: %s", reply.Data)
	}
	if got, err := os.ReadFile(filepath.Join(w.server.root, "slow.txt")); err != nil || string(got) != "slow-ok" {
		t.Fatalf("uploaded content = %q, err = %v", got, err)
	}
}
