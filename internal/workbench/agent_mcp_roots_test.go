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
	"motty/internal/ai/store"
	"motty/internal/ai/tools"
)

func waitPendingRoot(ctx context.Context, b *agentBackend, local string) (bool, error) {
	verifyCtx, cancel := context.WithTimeout(ctx, savedRootVerifyTimeout)
	defer cancel()
	return b.waitPendingTransferRoot(ctx, verifyCtx, local)
}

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
		_, err := waitPendingRoot(t.Context(), b, filepath.Join(dir, "file"))
		if err == nil || !strings.Contains(err.Error(), "timed out") || time.Since(start) != 3*time.Second {
			t.Fatalf("blocked transfer returned after %v: %v", time.Since(start), err)
		}
		// Command-line transfer roots take precedence and must not wait on a
		// hung saved root covering the same directory.
		b.commandRoots = []agentTransferRoot{{configured: dir, resolved: dir}}
		start = time.Now()
		if waited, err := waitPendingRoot(t.Context(), b, filepath.Join(dir, "missing")); err != nil || waited || time.Since(start) != 0 {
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
		if _, err := waitPendingRoot(t.Context(), b, local); err != nil || time.Since(start) != 500*time.Millisecond {
			t.Fatalf("wait returned after %v (want 500ms): %v", time.Since(start), err)
		}
		if got, err := b.transferPath(local, true, false); err != nil || got != local {
			t.Fatalf("transferPath = %q, %v", got, err)
		}
		// A second call once dir is already verified must return immediately.
		start = time.Now()
		if waited, err := waitPendingRoot(t.Context(), b, local); err != nil || waited || time.Since(start) != 0 {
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
				_, err := waitPendingRoot(t.Context(), b, local)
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
		if _, err := waitPendingRoot(ctx, b, path); !errors.Is(err, context.Canceled) {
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

// Once both an alias pointing to D and D itself have been verified at startup,
// an alias that later becomes unresponsive must not block transfers under D at
// queue time or after dialing, while a sole hung alias stays bounded and an
// explicit symlink keeps precedence ahead of its parent.
func TestAgentReloadVerifiedAliasHangsAfterStartup(t *testing.T) {
	t.Run("direct and canonical paths succeed through queue and dial", func(t *testing.T) {
		dir := t.TempDir()
		resolvedDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		directFile := filepath.Join(dir, "direct.txt")
		canonicalFile := filepath.Join(resolvedDir, "canonical.txt")
		if err := os.WriteFile(directFile, []byte("direct-ok"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(canonicalFile, []byte("canonical-ok"), 0600); err != nil {
			t.Fatal(err)
		}
		w, b := agentWithSavedRoots(t, alias, dir)
		if len(b.currentAccess().roots) != 2 {
			t.Fatalf("expected both alias and dir verified, got %+v", b.currentAccess().roots)
		}
		unblock := make(chan struct{})
		defer func() {
			close(unblock)
			waitSavedRootChecks(t, b)
		}()
		var aliasProbes atomic.Int32
		b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == alias {
				aliasProbes.Add(1)
				<-unblock
				return agentTransferRoot{}, os.ErrDeadlineExceeded
			}
			return validateTransferRoot(path)
		}
		ctx := gate.WithOutputOwner(t.Context(), "session-hung-alias")
		for _, tc := range []struct {
			local, remote, want string
		}{
			{directFile, "direct.txt", "direct-ok"},
			{canonicalFile, "canonical.txt", "canonical-ok"},
		} {
			start := time.Now()
			tr, err := b.StartTransfer(ctx, tools.TransferArgs{
				Session:    "host_web",
				LocalPath:  tc.local,
				RemotePath: tc.remote,
				Wait:       true,
			}, true)
			if err != nil || tr.State != "completed" {
				t.Fatalf("transfer %s failed after %v: %+v (%v)", tc.remote, time.Since(start), tr, err)
			}
			if time.Since(start) >= 2*time.Second {
				t.Fatalf("transfer %s waited %v on hung alias", tc.remote, time.Since(start))
			}
			if got, err := os.ReadFile(filepath.Join(w.server.root, tc.remote)); err != nil || string(got) != tc.want {
				t.Fatalf("uploaded %s = %q, err = %v", tc.remote, got, err)
			}
		}
		// At most one deduplicated goroutine may be blocked on the hung alias.
		if got := aliasProbes.Load(); got > 1 {
			t.Fatalf("expected deduplicated alias probe (<=1), got %d", got)
		}
	})

	t.Run("sole alias bounded and deduplicated", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		synctest.Test(t, func(t *testing.T) {
			var probes atomic.Int32
			release := make(chan struct{})
			b := &agentBackend{
				transferCtx: t.Context(),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					probes.Add(1)
					<-release
					return agentTransferRoot{}, os.ErrDeadlineExceeded
				},
			}
			b.access.Store(&agentAccess{
				mode: gate.ModeAllowAll,
				roots: []agentTransferRoot{{
					configured:   alias,
					resolved:     dir,
					verifyTarget: true,
				}},
			})
			defer func() {
				close(release)
				waitSavedRootChecks(t, b)
			}()
			// Both direct (queue-time) and canonical (post-dial) paths bound at 3s.
			for _, p := range []string{filepath.Join(alias, "a"), filepath.Join(dir, "b")} {
				start := time.Now()
				_, err := b.transferPathContext(t.Context(), p, false, false)
				if !errors.Is(err, errTransferRootVerifyTimeout) || time.Since(start) != savedRootVerifyTimeout {
					t.Fatalf("path %s returned %v after %v", p, err, time.Since(start))
				}
			}
			if got := probes.Load(); got != 1 {
				t.Fatalf("expected 1 deduplicated probe while hung, got %d", got)
			}
			// Parent context cancellation returns immediately.
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			start := time.Now()
			if _, err := b.transferPathContext(ctx, filepath.Join(dir, "c"), false, false); !errors.Is(err, context.Canceled) || time.Since(start) != 0 {
				t.Fatalf("canceled check returned %v after %v", err, time.Since(start))
			}
		})
	})

	t.Run("explicit symlink precedence preserved", func(t *testing.T) {
		parent, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		other, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(parent, "inner")
		if err := os.Symlink(other, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		synctest.Test(t, func(t *testing.T) {
			var hung atomic.Bool
			hung.Store(true)
			b := &agentBackend{
				transferCtx: t.Context(),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if path == link && hung.Load() {
						time.Sleep(5 * time.Second)
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					return validateTransferRoot(path)
				},
			}
			b.access.Store(&agentAccess{
				mode: gate.ModeAllowAll,
				roots: []agentTransferRoot{
					{configured: link, resolved: other, verifyTarget: true},
					{configured: parent, resolved: parent, verifyTarget: true},
				},
			})
			defer waitSavedRootChecks(t, b)
			// Unrelated files under parent succeed immediately.
			plain := filepath.Join(parent, "plain.txt")
			start := time.Now()
			if got, err := b.transferPathContext(t.Context(), plain, false, false); err != nil || got != plain || time.Since(start) != 0 {
				t.Fatalf("plain path returned %q (%v) after %v", got, err, time.Since(start))
			}
			// Requesting the explicit symlink must not fall through to parent
			// and misreport a symlink refusal while link's validation times out.
			start = time.Now()
			if _, err := b.transferPathContext(t.Context(), filepath.Join(link, "file"), false, false); !errors.Is(err, errTransferRootVerifyTimeout) || time.Since(start) != savedRootVerifyTimeout {
				t.Fatalf("hung explicit symlink returned %v after %v", err, time.Since(start))
			}
			// Once link recovers, it resolves to other as configured.
			hung.Store(false)
			waitSavedRootChecks(t, b)
			want := filepath.Join(other, "file")
			if got, err := b.transferPathContext(t.Context(), filepath.Join(link, "file"), false, false); err != nil || got != want {
				t.Fatalf("recovered explicit symlink = %q, want %q (%v)", got, want, err)
			}
		})
	})
}

// If background verification finishes and publishes a new access snapshot
// between queueTransfer's first transferPath lookup and waitPendingTransferRoot,
// queueTransfer must still recheck the latest snapshot instead of returning
// the stale failure.
func TestAgentReloadTransferRechecksSnapshotChangedBeforeWait(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(dir, alias); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	src := filepath.Join(dir, "race.txt")
	if err := os.WriteFile(src, []byte("snapshot-ok"), 0600); err != nil {
		t.Fatal(err)
	}
	w, b := agentWithSavedRoots(t, alias)
	releaseDir := make(chan struct{})
	unlockDir := sync.OnceFunc(func() { close(releaseDir) })
	defer func() {
		unlockDir()
		waitSavedRootChecks(t, b)
	}()
	var raceBefore atomic.Pointer[agentAccess]
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		if path == dir {
			<-releaseDir
			return validateTransferRoot(path)
		}
		if before := raceBefore.Load(); before != nil {
			// During queueTransfer's first transferPath lookup on the stale
			// snapshot (where only alias is active), complete dir's probe before
			// failing alias so waitPendingTransferRoot returns waited=false while
			// b.currentAccess() has already advanced.
			unlockDir()
			for deadline := time.Now().Add(waitBudget()); b.currentAccess() == before; time.Sleep(time.Millisecond) {
				if time.Now().After(deadline) {
					t.Error("dir verification did not publish a new access snapshot")
					break
				}
			}
			return agentTransferRoot{}, os.ErrNotExist
		}
		return validateTransferRoot(path)
	}
	// Configure [alias, dir]; wait until alias's settings-change probe finishes
	// while dir stays pending on releaseDir.
	saveAgentRoots(t, b, alias, dir)
	for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
		b.accessMu.Lock()
		onlyDir := len(b.savedRootChecks) == 1 && b.savedRootChecks[dir] != nil
		b.accessMu.Unlock()
		if onlyDir {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("alias background check did not finish")
		}
	}
	before := b.currentAccess()
	if len(before.roots) != 1 || before.roots[0].configured != alias {
		t.Fatalf("expected only alias active before race, got %+v", before.roots)
	}
	raceBefore.Store(before)
	ctx := gate.WithOutputOwner(t.Context(), "session-race")
	tr, err := b.StartTransfer(ctx, tools.TransferArgs{
		Session:    "host_web",
		LocalPath:  src,
		RemotePath: "race.txt",
		Wait:       true,
	}, true)
	if err != nil || tr.State != "completed" {
		t.Fatalf("transfer missed snapshot published before wait: %+v (%v)", tr, err)
	}
	if got, err := os.ReadFile(filepath.Join(w.server.root, "race.txt")); err != nil || string(got) != "snapshot-ok" {
		t.Fatalf("uploaded content = %q, err = %v", got, err)
	}
}

// Combining the snapshot race with a hung alias: if alias revalidation stays
// blocked while the independent direct directory grant D finishes verification
// and is published, the in-flight request for D/file must wake, re-read the
// snapshot, and validate D within the original 3-second deadline—while keeping
// explicit symlink precedence and never extending the deadline on unrelated
// grant updates.
func TestAgentReloadHungAliasWakesOnPublishedDirectGrant(t *testing.T) {
	t.Run("end-to-end StartTransfer with alias blocked after direct grant publishes", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		src := filepath.Join(dir, "race-hung.txt")
		if err := os.WriteFile(src, []byte("hung-snapshot-ok"), 0600); err != nil {
			t.Fatal(err)
		}
		w, b := agentWithSavedRoots(t, alias)
		releaseDir := make(chan struct{})
		unlockDir := sync.OnceFunc(func() { close(releaseDir) })
		releaseAlias := make(chan struct{})
		unlockAlias := sync.OnceFunc(func() { close(releaseAlias) })
		defer func() {
			unlockDir()
			unlockAlias()
			waitSavedRootChecks(t, b)
		}()
		var raceBefore atomic.Pointer[agentAccess]
		b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == dir {
				<-releaseDir
				return validateTransferRoot(path)
			}
			if before := raceBefore.Load(); before != nil {
				// Publish dir while alias stays blocked indefinitely.
				unlockDir()
				for deadline := time.Now().Add(waitBudget()); b.currentAccess() == before; time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Error("dir verification did not publish a new access snapshot")
						break
					}
				}
				<-releaseAlias
				return agentTransferRoot{}, os.ErrDeadlineExceeded
			}
			return validateTransferRoot(path)
		}
		saveAgentRoots(t, b, alias, dir)
		for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
			b.accessMu.Lock()
			onlyDir := len(b.savedRootChecks) == 1 && b.savedRootChecks[dir] != nil
			b.accessMu.Unlock()
			if onlyDir {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("alias background check did not finish")
			}
		}
		before := b.currentAccess()
		if len(before.roots) != 1 || before.roots[0].configured != alias {
			t.Fatalf("expected only alias active before race, got %+v", before.roots)
		}
		raceBefore.Store(before)
		ctx := gate.WithOutputOwner(t.Context(), "session-race-hung")
		start := time.Now()
		tr, err := b.StartTransfer(ctx, tools.TransferArgs{
			Session:    "host_web",
			LocalPath:  src,
			RemotePath: "race-hung.txt",
			Wait:       true,
		}, true)
		if err != nil || tr.State != "completed" {
			t.Fatalf("transfer timed out instead of waking for published direct grant (%v): %+v (%v)", time.Since(start), tr, err)
		}
		if time.Since(start) >= 2*time.Second {
			t.Fatalf("transfer waited %v on hung alias after direct grant was published", time.Since(start))
		}
		if got, err := os.ReadFile(filepath.Join(w.server.root, "race-hung.txt")); err != nil || string(got) != "hung-snapshot-ok" {
			t.Fatalf("uploaded content = %q, err = %v", got, err)
		}
	})

	t.Run("wakes single and multi-candidate hung aliases within original deadline", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		alias1 := filepath.Join(t.TempDir(), "alias1")
		alias2 := filepath.Join(t.TempDir(), "alias2")
		if err := os.Symlink(dir, alias1); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := os.Symlink(dir, alias2); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		file := filepath.Join(dir, "file.txt")
		for _, multi := range []bool{false, true} {
			name := "single-alias"
			if multi {
				name = "multi-alias"
			}
			t.Run(name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					release := make(chan struct{})
					b := &agentBackend{
						transferCtx: t.Context(),
						probeSavedRoot: func(path string) (agentTransferRoot, error) {
							if path == dir {
								return validateTransferRoot(path)
							}
							<-release
							return agentTransferRoot{}, os.ErrDeadlineExceeded
						},
					}
					initial := []agentTransferRoot{{configured: alias1, resolved: dir, verifyTarget: true}}
					if multi {
						initial = append(initial, agentTransferRoot{configured: alias2, resolved: dir, verifyTarget: true})
					}
					b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: initial})
					defer func() {
						close(release)
						waitSavedRootChecks(t, b)
					}()
					updated := append(append([]agentTransferRoot(nil), initial...), agentTransferRoot{
						configured:   dir,
						resolved:     dir,
						verifyTarget: true,
					})
					time.AfterFunc(400*time.Millisecond, func() {
						b.accessMu.Lock()
						b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: updated})
						b.accessMu.Unlock()
					})
					start := time.Now()
					if got, err := b.transferPathContext(t.Context(), file, false, false); err != nil || got != file {
						t.Fatalf("transferPathContext = %q (%v) after %v", got, err, time.Since(start))
					}
					if time.Since(start) != 400*time.Millisecond {
						t.Fatalf("took %v, want 400ms", time.Since(start))
					}
				})
			})
		}
	})

	t.Run("explicit symlink precedence preserved and unrelated updates do not extend deadline", func(t *testing.T) {
		parent, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		other, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		unrelated, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(parent, "inner")
		if err := os.Symlink(other, link); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			var linkProbes atomic.Int32
			b := &agentBackend{
				transferCtx: t.Context(),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if path == link {
						linkProbes.Add(1)
						<-release
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					return validateTransferRoot(path)
				},
			}
			linkRoot := agentTransferRoot{configured: link, resolved: other, verifyTarget: true}
			parentRoot := agentTransferRoot{configured: parent, resolved: parent, verifyTarget: true}
			unrelatedRoot := agentTransferRoot{configured: unrelated, resolved: unrelated, verifyTarget: true}
			b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{linkRoot}})
			defer func() {
				close(release)
				waitSavedRootChecks(t, b)
			}()
			// Publish parent behind link and churn unrelated directory during the
			// 3s wait: explicit symlink precedence must hold (no symlink refusal
			// from parent) and the original 3s deadline must not be extended.
			time.AfterFunc(400*time.Millisecond, func() {
				b.accessMu.Lock()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{linkRoot, parentRoot}})
				b.accessMu.Unlock()
			})
			time.AfterFunc(1200*time.Millisecond, func() {
				b.accessMu.Lock()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{linkRoot, parentRoot, unrelatedRoot}})
				b.accessMu.Unlock()
			})
			time.AfterFunc(2200*time.Millisecond, func() {
				b.accessMu.Lock()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{linkRoot, parentRoot}})
				b.accessMu.Unlock()
			})
			start := time.Now()
			_, err := b.transferPathContext(t.Context(), filepath.Join(link, "file"), false, false)
			if !errors.Is(err, errTransferRootVerifyTimeout) || time.Since(start) != savedRootVerifyTimeout {
				t.Fatalf("hung explicit symlink = %v after %v, want timeout at %v", err, time.Since(start), savedRootVerifyTimeout)
			}
			if got := linkProbes.Load(); got != 1 {
				t.Fatalf("expected 1 probe for hung explicit symlink, got %d", got)
			}
		})
	})

	t.Run("unrelated updates during hung alias wait do not extend deadline", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		unrelated, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		alias := filepath.Join(t.TempDir(), "alias")
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			var aliasProbes atomic.Int32
			b := &agentBackend{
				transferCtx: t.Context(),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if path == alias {
						aliasProbes.Add(1)
						<-release
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					return validateTransferRoot(path)
				},
			}
			aliasRoot := agentTransferRoot{configured: alias, resolved: dir, verifyTarget: true}
			unrelatedRoot := agentTransferRoot{configured: unrelated, resolved: unrelated, verifyTarget: true}
			b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{aliasRoot}})
			defer func() {
				close(release)
				waitSavedRootChecks(t, b)
			}()
			time.AfterFunc(500*time.Millisecond, func() {
				b.accessMu.Lock()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{aliasRoot, unrelatedRoot}})
				b.accessMu.Unlock()
			})
			time.AfterFunc(1500*time.Millisecond, func() {
				b.accessMu.Lock()
				b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{aliasRoot}})
				b.accessMu.Unlock()
			})
			start := time.Now()
			_, err := b.transferPathContext(t.Context(), filepath.Join(dir, "file"), false, false)
			if !errors.Is(err, errTransferRootVerifyTimeout) || time.Since(start) != savedRootVerifyTimeout {
				t.Fatalf("hung alias with unrelated updates = %v after %v, want timeout at %v", err, time.Since(start), savedRootVerifyTimeout)
			}
			if got := aliasProbes.Load(); got != 1 {
				t.Fatalf("expected 1 deduplicated alias probe, got %d", got)
			}
		})
	})

	t.Run("retains in-flight alias B when alias A is removed or added", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		aliasA := filepath.Join(t.TempDir(), "aliasA")
		aliasB := filepath.Join(t.TempDir(), "aliasB")
		if err := os.Symlink(dir, aliasA); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if err := os.Symlink(dir, aliasB); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		file := filepath.Join(dir, "file.txt")
		rootA := agentTransferRoot{configured: aliasA, resolved: dir, verifyTarget: true}
		rootB := agentTransferRoot{configured: aliasB, resolved: dir, verifyTarget: true}
		rootD := agentTransferRoot{configured: dir, resolved: dir, verifyTarget: true}

		for _, tc := range []struct {
			name     string
			initial  []agentTransferRoot
			updated  []agentTransferRoot
			bLatency time.Duration
			wantDur  time.Duration
			wantErr  error
		}{
			{
				name:     "remove A while B pending",
				initial:  []agentTransferRoot{rootA, rootB},
				updated:  []agentTransferRoot{rootB},
				bLatency: 2 * time.Second,
				wantDur:  2 * time.Second,
			},
			{
				name:     "add A while B pending",
				initial:  []agentTransferRoot{rootB},
				updated:  []agentTransferRoot{rootA, rootB},
				bLatency: 2 * time.Second,
				wantDur:  2 * time.Second,
			},
			{
				name:     "direct grant D takes precedence while B pending",
				initial:  []agentTransferRoot{rootB},
				updated:  []agentTransferRoot{rootB, rootD},
				bLatency: 2 * time.Second,
				wantDur:  400 * time.Millisecond,
			},
			{
				name:     "original 3s deadline kept when B exceeds budget after A removed",
				initial:  []agentTransferRoot{rootA, rootB},
				updated:  []agentTransferRoot{rootB},
				bLatency: 4 * time.Second,
				wantDur:  savedRootVerifyTimeout,
				wantErr:  errTransferRootVerifyTimeout,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					releaseA := make(chan struct{})
					var bProbes atomic.Int32
					b := &agentBackend{
						transferCtx: t.Context(),
						probeSavedRoot: func(path string) (agentTransferRoot, error) {
							switch path {
							case aliasA:
								<-releaseA
								return agentTransferRoot{}, os.ErrDeadlineExceeded
							case aliasB:
								bProbes.Add(1)
								time.Sleep(tc.bLatency)
								return validateTransferRoot(path)
							default:
								return validateTransferRoot(path)
							}
						},
					}
					b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: tc.initial})
					defer func() {
						close(releaseA)
						waitSavedRootChecks(t, b)
					}()
					time.AfterFunc(400*time.Millisecond, func() {
						b.accessMu.Lock()
						b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: tc.updated})
						b.accessMu.Unlock()
					})
					start := time.Now()
					got, err := b.transferPathContext(t.Context(), file, false, false)
					elapsed := time.Since(start)
					if tc.wantErr != nil {
						if !errors.Is(err, tc.wantErr) || elapsed != tc.wantDur {
							t.Fatalf("got (%q, %v) after %v, want (%v) at %v", got, err, elapsed, tc.wantErr, tc.wantDur)
						}
					} else if err != nil || got != file || elapsed != tc.wantDur {
						t.Fatalf("got (%q, %v) after %v, want %q at %v", got, err, elapsed, file, tc.wantDur)
					}
					if n := bProbes.Load(); n != 1 {
						t.Fatalf("expected B to validate once, got %d", n)
					}
				})
			})
		}
	})
}

// Removing A rechecks the unchanged alias B in the background while the
// transfer is still validating B against the same pinned directory.
func TestAgentReloadAliasRecheckDuringTransfer(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	aliasA, aliasB := filepath.Join(t.TempDir(), "aliasA"), filepath.Join(t.TempDir(), "aliasB")
	for _, alias := range []string{aliasA, aliasB} {
		if err := os.Symlink(dir, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	file := filepath.Join(dir, "recheck.txt")
	if err := os.WriteFile(file, []byte("recheck-ok"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, wedged := range []bool{false, true} {
		name := "healthy probe finishes within budget"
		if wedged {
			name = "wedged probe recovers on next call"
		}
		t.Run(name, func(t *testing.T) {
			log, err := store.Open(filepath.Join(t.TempDir(), "ai.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			if err := log.SetSetting(agentModeSetting, "allow-all"); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				b := &agentBackend{transferCtx: t.Context(), auditLog: log}
				b.options.Reload.Supervised = true
				saveAgentRoots(t, b, aliasA, aliasB)
				release := make(chan struct{})
				defer func() {
					close(release)
					waitSavedRootChecks(t, b)
				}()
				var bCalls atomic.Int32
				b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
					if path == aliasA {
						<-release
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					n := bCalls.Add(1)
					switch {
					case n == 2: // The settings edit starts B's background check.
						time.Sleep(900 * time.Millisecond)
					case !wedged:
						time.Sleep(2 * time.Second)
					case n == 1:
						<-release
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					return validateTransferRoot(path)
				}

				start := time.Now()
				done := make(chan struct{})
				var got string
				var callErr error
				go func() {
					got, callErr = b.transferPathContext(t.Context(), file, true, false)
					close(done)
				}()
				time.Sleep(400 * time.Millisecond)
				b.rootProbeMu.Lock()
				first := b.rootProbes[aliasB]
				b.rootProbeMu.Unlock()
				if first == nil {
					t.Fatal("B's transfer probe did not start")
				}
				saveAgentRoots(t, b, aliasB)
				b.accessMu.Lock()
				check := b.savedRootChecks[aliasB]
				b.accessMu.Unlock()
				if check == nil {
					t.Fatal("removing A did not recheck B")
				}
				<-check.done
				if elapsed := time.Since(start); elapsed != 1300*time.Millisecond {
					t.Fatalf("background check finished at %v, want 1.3s", elapsed)
				}
				select {
				case <-first.evicted:
					t.Error("background check evicted B before its deadline")
				default:
				}
				<-done
				if n := bCalls.Load(); n != 2 {
					t.Fatalf("B ran %d probes, want one transfer and one background check", n)
				}
				if !wedged {
					if got != file || callErr != nil || time.Since(start) != 2*time.Second {
						t.Fatalf("transfer = %q (%v) at %v, want success at 2s", got, callErr, time.Since(start))
					}
					return
				}
				if !errors.Is(callErr, errTransferRootVerifyTimeout) || time.Since(start) != 3*time.Second {
					t.Fatalf("first call = %v at %v, want timeout at 3s", callErr, time.Since(start))
				}
				select {
				case <-first.evicted:
				default:
					t.Fatal("timeout did not evict B after the earlier background check")
				}
				start = time.Now()
				got, callErr = b.transferPathContext(t.Context(), file, true, false)
				if got != file || callErr != nil || time.Since(start) != 0 || bCalls.Load() != 3 {
					t.Fatalf("retry = %q (%v) after %v with %d total probes, want immediate fresh validation", got, callErr, time.Since(start), bCalls.Load())
				}
			})
		})
	}

	t.Run("upload completes on the original queue probe", func(t *testing.T) {
		w, b := agentWithSavedRoots(t, aliasA, aliasB)
		started := make(chan struct{})
		release := make(chan struct{})
		unblock := sync.OnceFunc(func() { close(release) })
		defer func() {
			unblock()
			waitSavedRootChecks(t, b)
		}()
		var bCalls atomic.Int32
		b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == aliasA {
				<-release
				return agentTransferRoot{}, os.ErrDeadlineExceeded
			}
			if bCalls.Add(1) == 1 {
				close(started)
				<-release
			}
			return validateTransferRoot(path)
		}
		ctx := gate.WithOutputOwner(t.Context(), "session-recheck")
		done := make(chan struct{})
		var tr gate.Transfer
		var transferErr error
		go func() {
			tr, transferErr = b.StartTransfer(ctx, tools.TransferArgs{
				Session:    "host_web",
				LocalPath:  file,
				RemotePath: "recheck.txt",
				Wait:       true,
			}, true)
			close(done)
		}()
		select {
		case <-started:
		case <-time.After(waitBudget()):
			t.Fatal("B's transfer probe did not start")
		}
		saveAgentRoots(t, b, aliasB)
		b.accessMu.Lock()
		check := b.savedRootChecks[aliasB]
		b.accessMu.Unlock()
		if check != nil {
			select {
			case <-check.done:
			case <-time.After(waitBudget()):
				t.Fatal("background check did not finish")
			}
		}
		unblock()
		select {
		case <-done:
		case <-time.After(waitBudget()):
			t.Fatal("upload did not finish after B was released")
		}
		if transferErr != nil || tr.State != "completed" {
			t.Fatalf("upload = %+v (%v)", tr, transferErr)
		}
		if n := bCalls.Load(); n != 3 {
			t.Fatalf("B ran %d probes, want one each for queueing, background recheck and post-dial validation", n)
		}
		if got, err := os.ReadFile(filepath.Join(w.server.root, "recheck.txt")); err != nil || string(got) != "recheck-ok" {
			t.Fatalf("uploaded content = %q, err = %v", got, err)
		}
	})
}

// A non-initiator waiter that reaches its own earlier deadline while waiting on
// another request's healthy in-flight probe must not mark that probe stale or
// cause it to be evicted—whether a background recheck finishes before or after
// the waiter times out.
func TestAgentReloadWaiterTimeoutDoesNotEvictInitiatorProbe(t *testing.T) {
	parent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(parent, "nested")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	fileOne := filepath.Join(nested, "one.txt")
	fileTwo := filepath.Join(parent, "two.txt")
	for _, p := range []string{fileOne, fileTwo} {
		if err := os.WriteFile(p, []byte("ok"), 0600); err != nil {
			t.Fatal(err)
		}
	}

	for _, tc := range []struct {
		name      string
		bgLatency time.Duration
	}{
		{name: "background recheck finishes before waiter timeout", bgLatency: 400 * time.Millisecond},
		{name: "background recheck finishes after waiter timeout", bgLatency: 1300 * time.Millisecond},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log, err := store.Open(filepath.Join(t.TempDir(), "ai.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer log.Close()
			if err := log.SetSetting(agentModeSetting, "allow-all"); err != nil {
				t.Fatal(err)
			}
			synctest.Test(t, func(t *testing.T) {
				b := &agentBackend{transferCtx: t.Context(), auditLog: log}
				b.options.Reload.Supervised = true
				saveAgentRoots(t, b, nested, parent)
				releaseNested := make(chan struct{})
				defer func() {
					close(releaseNested)
					waitSavedRootChecks(t, b)
				}()
				var parentCalls atomic.Int32
				b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
					if path == nested {
						<-releaseNested
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					if parentCalls.Add(1) == 1 {
						time.Sleep(2 * time.Second)
					} else {
						time.Sleep(tc.bgLatency)
					}
					return validateTransferRoot(path)
				}

				start := time.Now()
				req1Done := make(chan error, 1)
				go func() {
					_, err := b.transferPathContext(t.Context(), fileOne, true, false)
					req1Done <- err
				}()

				// At t=1.50s, request 2 starts a healthy 2s probe on parent (completes at t=3.50s).
				time.Sleep(1500 * time.Millisecond)
				req2Start := time.Now()
				type req2Result struct {
					got     string
					err     error
					elapsed time.Duration
				}
				req2Done := make(chan req2Result, 1)
				go func() {
					got, err := b.transferPathContext(t.Context(), fileTwo, true, false)
					req2Done <- req2Result{got: got, err: err, elapsed: time.Since(req2Start)}
				}()
				synctest.Wait()
				b.rootProbeMu.Lock()
				parentProbe := b.rootProbes[parent]
				b.rootProbeMu.Unlock()
				if parentProbe == nil {
					t.Fatal("request 2 did not start parent's probe")
				}

				// At t=1.91s, removing nested redirects request 1 onto parent's
				// in-flight probe (fresh=false) and starts parent's background recheck.
				time.Sleep(410 * time.Millisecond)
				saveAgentRoots(t, b, parent)

				// At t=3.00s, request 1 times out; it must not mark request 2's
				// 1.5s-old probe stale or evict it.
				err1 := <-req1Done
				if !errors.Is(err1, errTransferRootVerifyTimeout) || time.Since(start) != savedRootVerifyTimeout {
					t.Fatalf("request 1 = %v at %v, want timeout at %v", err1, time.Since(start), savedRootVerifyTimeout)
				}
				select {
				case <-parentProbe.evicted:
					t.Fatal("waiter timeout evicted initiator's healthy probe")
				default:
				}

				// At t=3.50s (2.00s after request 2 started), request 2 finishes on its original probe.
				res2 := <-req2Done
				if res2.err != nil || res2.got != fileTwo || res2.elapsed != 2*time.Second {
					t.Fatalf("request 2 = (%q, %v) after %v, want %q at 2s", res2.got, res2.err, res2.elapsed, fileTwo)
				}
				if got := parentCalls.Load(); got != 2 {
					t.Fatalf("parent ran %d probes, want 1 initiator probe + 1 background recheck", got)
				}
			})
		})
	}

	// If the initiator was canceled (so it never marked the probe stale) and
	// a later waiter times out after the probe itself has exceeded 3s while a
	// background check already completed, eviction still runs so recovery works.
	t.Run("later waiter still evicts probe aged past verify timeout after canceled initiator", func(t *testing.T) {
		log, err := store.Open(filepath.Join(t.TempDir(), "ai.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer log.Close()
		if err := log.SetSetting(agentModeSetting, "allow-all"); err != nil {
			t.Fatal(err)
		}
		synctest.Test(t, func(t *testing.T) {
			b := &agentBackend{transferCtx: t.Context(), auditLog: log}
			b.options.Reload.Supervised = true
			saveAgentRoots(t, b, parent)
			release := make(chan struct{})
			defer func() {
				close(release)
				waitSavedRootChecks(t, b)
			}()
			var calls atomic.Int32
			b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
				if calls.Add(1) == 1 {
					<-release
					return agentTransferRoot{}, os.ErrDeadlineExceeded
				}
				return validateTransferRoot(path)
			}
			// Initiator starts probe #1 at t=0s and cancels at t=500ms; background check completes at t=200ms.
			initCtx, cancelInit := context.WithCancel(t.Context())
			time.AfterFunc(200*time.Millisecond, func() {
				b.checkSavedRoots(savedRootsAll)
			})
			time.AfterFunc(500*time.Millisecond, cancelInit)
			if _, err := b.transferPathContext(initCtx, fileTwo, true, false); !errors.Is(err, context.Canceled) {
				t.Fatalf("canceled initiator = %v, want context.Canceled", err)
			}
			// Later waiter arrives at t=1s and times out at t=4s (probe age = 4s >= 3s):
			// bgCompleted was recorded at 200ms, so timeout evicts probe #1 immediately.
			time.Sleep(500 * time.Millisecond)
			if _, err := b.transferPathContext(t.Context(), fileTwo, true, false); !errors.Is(err, errTransferRootVerifyTimeout) {
				t.Fatalf("later waiter = %v, want timeout", err)
			}
			// Next call recovers immediately at 0s on fresh probe #3.
			start := time.Now()
			if got, err := b.transferPathContext(t.Context(), fileTwo, true, false); err != nil || got != fileTwo || time.Since(start) != 0 {
				t.Fatalf("recovery call = (%q, %v) after %v, want immediate recovery", got, err, time.Since(start))
			}
		})
	})
}

// A concurrent unrelated access refresh (such as list_hosts publishing an
// identical snapshot) while queueTransfer is blocked on a hung root must not
// restart the 3-second verification budget into a 6-second wait.
func TestAgentReloadQueueVerifyBudgetSharedAcrossConcurrentRefresh(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	synctest.Test(t, func(t *testing.T) {
		host := Host{CatalogID: "host_web", Label: "web", Address: "127.0.0.1", Port: 22}
		release := make(chan struct{})
		b := &agentBackend{
			transferCtx: t.Context(),
			probeSavedRoot: func(path string) (agentTransferRoot, error) {
				<-release
				return agentTransferRoot{}, os.ErrDeadlineExceeded
			},
		}
		b.options.Reload.Supervised = true
		permitted := map[string]bool{host.CatalogID: true}
		b.view.Store(&hostCatalog{hosts: []Host{host}, agentHosts: permitted})
		roots := []agentTransferRoot{{configured: dir, resolved: dir, verifyTarget: true}}
		b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: roots})
		defer func() {
			close(release)
			waitSavedRootChecks(t, b)
		}()
		// Simulate an unrelated concurrent refreshAccess publishing a new
		// *agentAccess pointer with identical roots midway through the 3s wait.
		time.AfterFunc(time.Second, func() {
			b.accessMu.Lock()
			b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: roots})
			b.accessMu.Unlock()
		})
		ctx := gate.WithOutputOwner(t.Context(), "session-budget")
		start := time.Now()
		_, err := b.queueTransfer(ctx, tools.TransferArgs{
			Session:    host.CatalogID,
			LocalPath:  file,
			RemotePath: "file.txt",
		}, true, nil)
		if !errors.Is(err, errTransferRootVerifyTimeout) || time.Since(start) != savedRootVerifyTimeout {
			t.Fatalf("queueTransfer returned %v after %v (want timeout at %v)", err, time.Since(start), savedRootVerifyTimeout)
		}
	})
}

// When [alias->data (verified), data/inner->other (probing), data (verified)]
// are configured in that order, uploading data/inner/payload.txt must wait for
// the explicit inner symlink instead of letting the verified alias's resolved
// target (/data) terminate the wait early. Reordering to [alias, data, inner]
// must still reject the symlink under data.
func TestAgentReloadVerifiedAliasBeforePendingInnerSymlink(t *testing.T) {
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
	if err := os.WriteFile(filepath.Join(otherDir, "payload.txt"), []byte("alias-inner-ok"), 0600); err != nil {
		t.Fatal(err)
	}
	w, original := agentWithSavedRoots(t, alias, inner, dataDir)
	b := restoreAgentRoots(t, w, original)
	b.restoreProbeWait = 20 * time.Millisecond
	holdInner := make(chan struct{})
	releaseInner := sync.OnceFunc(func() { close(holdInner) })
	defer func() {
		releaseInner()
		waitSavedRootChecks(t, b)
	}()
	b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
		if path == inner {
			<-holdInner
		}
		return validateTransferRoot(path)
	}
	b.probeRetainedSavedRoots(t.Context())
	// Both alias and dataDir are verified; only inner is still probing.
	if len(b.currentAccess().roots) != 2 || b.currentAccess().roots[0].configured != alias || b.currentAccess().roots[1].configured != dataDir {
		t.Fatalf("expected alias and dataDir verified before call, got %+v", b.currentAccess().roots)
	}
	time.AfterFunc(60*time.Millisecond, releaseInner)
	ctx := gate.WithOutputOwner(t.Context(), "session-verified-alias")
	tr, err := b.StartTransfer(ctx, tools.TransferArgs{
		Session:    "host_web",
		LocalPath:  src,
		RemotePath: "alias-inner.txt",
		Wait:       true,
	}, true)
	if err != nil || tr.State != "completed" {
		t.Fatalf("first upload with verified alias ahead of pending inner symlink failed: %+v (%v)", tr, err)
	}
	if got, err := os.ReadFile(filepath.Join(w.server.root, "alias-inner.txt")); err != nil || string(got) != "alias-inner-ok" {
		t.Fatalf("uploaded content = %q, err = %v", got, err)
	}
	// Reordering parent dataDir ahead of inner must still enforce settings
	// order and refuse the symlink.
	saveAgentRoots(t, b, alias, dataDir, inner)
	waitSavedRootChecks(t, b)
	if _, err := b.transferPath(src, true, false); err == nil || !strings.Contains(err.Error(), "symbolic links are refused") {
		t.Fatalf("expected symlink refusal when dataDir precedes inner, got %v", err)
	}
}

// Home-relative saved transfer directories (~/...) must expand consistently on
// supervised first launch, restore, live settings edits, and symlink retargeting.
func TestAgentReloadHomeRelativeSavedRoots(t *testing.T) {
	home := transferTestHome(t)
	downloads := filepath.Join(home, "Downloads")
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(home, "missing")
	resolvedDownloads, err := filepath.EvalSymlinks(downloads)
	if err != nil {
		t.Fatal(err)
	}
	w := newAgentWorld(t)
	w.options.Reload.Supervised = true
	orig, _ := testAgentDispatch(t, w)
	// Simulate an original supervised launch reading saved ~/... paths from ai.db.
	raw, err := json.Marshal([]string{"~/Downloads", "~/missing"})
	if err != nil {
		t.Fatal(err)
	}
	if err := orig.auditLog.SetSetting(agentTransferRootsSetting, string(raw)); err != nil {
		t.Fatal(err)
	}
	firstLaunch := w.backend()
	firstLaunch.auditLog = orig.auditLog
	if err := firstLaunch.refreshAccessMode(probeSavedNone); err != nil {
		t.Fatal(err)
	}
	if got := firstLaunch.savedRootPins[downloads]; got != resolvedDownloads {
		t.Fatalf("first launch pin for %q = %q, want %q", downloads, got, resolvedDownloads)
	}
	if target, bound := firstLaunch.savedRootPins[missing]; !bound || target != "" {
		t.Fatalf("first launch missing pin = (%q, %t), want empty bound pin", target, bound)
	}
	if _, err := firstLaunch.transferPath(filepath.Join(downloads, "out.txt"), false, false); err != nil {
		t.Fatalf("first launch transfer under ~/Downloads: %v", err)
	}

	// Creating ~/missing later without a settings edit must not authorize it on restore.
	if err := os.Mkdir(missing, 0o755); err != nil {
		t.Fatal(err)
	}
	restored := restoreAgentRoots(t, w, firstLaunch)
	restored.probeRetainedSavedRoots(t.Context())
	waitSavedRootChecks(t, restored)
	if _, err := restored.transferPath(filepath.Join(downloads, "out.txt"), false, false); err != nil {
		t.Fatalf("restored transfer under ~/Downloads: %v", err)
	}
	if _, err := restored.transferPath(filepath.Join(missing, "out.txt"), false, false); err == nil {
		t.Fatal("restored worker authorized ~/missing that was absent at first grant")
	}

	// Adding a home-relative symlink via live settings edit must pin and enforce its target.
	realA, realB := t.TempDir(), t.TempDir()
	link := filepath.Join(home, "link")
	if err := os.Symlink(realA, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	saveAgentRoots(t, restored, "~/Downloads", "~/link")
	waitSavedRootChecks(t, restored)
	if _, err := restored.transferPath(filepath.Join(link, "ok.txt"), false, false); err != nil {
		t.Fatalf("live-added ~/link transfer failed: %v", err)
	}
	if err := os.Remove(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realB, link); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.transferPath(filepath.Join(link, "escaped.txt"), false, false); err == nil {
		t.Fatal("retargeted ~/link was still accepted")
	}
}

// A wedged probe on an old mount must not permanently block recovery once the
// directory becomes healthy again, whether recovery is observed by a background
// check, by bounded backoff on transfer retries, or by removing and re-adding
// the directory.
func TestAgentReloadHungProbeRecovery(t *testing.T) {
	t.Run("background check evicts stale hung transfer probe", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(dir, "recover.txt")
		if err := os.WriteFile(src, []byte("recovered-ok"), 0600); err != nil {
			t.Fatal(err)
		}
		w, b := agentWithSavedRoots(t, dir)
		hungProbe1 := make(chan struct{})
		releaseHung := sync.OnceFunc(func() { close(hungProbe1) })
		defer func() {
			releaseHung()
			waitSavedRootChecks(t, b)
		}()
		var probeCalls atomic.Int32
		b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == dir && probeCalls.Add(1) == 1 {
				<-hungProbe1
				return agentTransferRoot{}, os.ErrDeadlineExceeded
			}
			return validateTransferRoot(path)
		}
		// Start a transfer probe that stays wedged on the first call, then let
		// its 3s caller budget expire without unblocking the stuck probe.
		ctx := gate.WithOutputOwner(t.Context(), "session-recover-bg")
		shortCtx, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
		_, err = b.transferPathContext(shortCtx, src, true, false)
		cancel()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("first wedged check = %v, want context deadline exceeded", err)
		}
		// Background check (e.g. tools/list) succeeds after mount recovery
		// while probe #1 is still permanently blocked.
		b.checkSavedRoots(savedRootsAll)
		for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
			b.accessMu.Lock()
			bgDone := len(b.savedRootChecks) == 0 && len(b.savedRootQueue) == 0
			b.accessMu.Unlock()
			if bgDone {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("background check did not complete")
			}
		}
		// Subsequent transfer must recover immediately even while probe #1 is
		// still blocked on hungProbe1.
		start := time.Now()
		tr, err := b.StartTransfer(ctx, tools.TransferArgs{
			Session:    "host_web",
			LocalPath:  src,
			RemotePath: "recover.txt",
			Wait:       true,
		}, true)
		if err != nil || tr.State != "completed" {
			t.Fatalf("transfer after background recovery failed (%v): %+v (%v)", time.Since(start), tr, err)
		}
		if time.Since(start) >= 2*time.Second {
			t.Fatalf("transfer after background recovery waited %v on stale hung probe", time.Since(start))
		}
		if got, err := os.ReadFile(filepath.Join(w.server.root, "recover.txt")); err != nil || string(got) != "recovered-ok" {
			t.Fatalf("uploaded content = %q, err = %v", got, err)
		}
	})

	t.Run("backoff recovers without background check and caps goroutines under permanent hang", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		healthyDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "file.txt")
		healthyFile := filepath.Join(healthyDir, "ok.txt")
		synctest.Test(t, func(t *testing.T) {
			releaseFirst := make(chan struct{})
			unlockFirst := sync.OnceFunc(func() { close(releaseFirst) })
			releaseRest := make(chan struct{})
			unlockRest := sync.OnceFunc(func() { close(releaseRest) })
			var probes atomic.Int32
			var hangAll atomic.Bool
			b := &agentBackend{
				transferCtx: t.Context(),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if path == healthyDir {
						return validateTransferRoot(path)
					}
					n := probes.Add(1)
					if n == 1 {
						<-releaseFirst
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					if hangAll.Load() {
						<-releaseRest
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					return validateTransferRoot(path)
				},
			}
			b.access.Store(&agentAccess{
				mode: gate.ModeAllowAll,
				roots: []agentTransferRoot{
					{configured: dir, resolved: dir, verifyTarget: true},
					{configured: healthyDir, resolved: healthyDir, verifyTarget: true},
				},
			})
			defer func() {
				unlockFirst()
				unlockRest()
				waitSavedRootChecks(t, b)
			}()
			// t=0..3s: probe #1 hangs and times out.
			if _, err := b.transferPathContext(t.Context(), file, false, false); !errors.Is(err, errTransferRootVerifyTimeout) {
				t.Fatalf("call 1 = %v, want timeout", err)
			}
			// t=3..6s: still inside initial 10s retry window -> stays deduplicated.
			if _, err := b.transferPathContext(t.Context(), file, false, false); !errors.Is(err, errTransferRootVerifyTimeout) {
				t.Fatalf("call 2 = %v, want timeout", err)
			}
			if got := probes.Load(); got != 1 {
				t.Fatalf("expected 1 probe within retry window, got %d", got)
			}
			// t=8s: enter with 3s budget (until t=11s); at t=10s retry timer
			// supersedes wedged probe #1 with probe #2 and recovers without
			// waiting for probe #1 or any tools/list call.
			time.Sleep(2 * time.Second)
			start := time.Now()
			if got, err := b.transferPathContext(t.Context(), file, false, false); err != nil || got != file {
				t.Fatalf("call 3 = %q (%v) after %v, want recovery", got, err, time.Since(start))
			}
			if time.Since(start) != 2*time.Second || probes.Load() != 2 {
				t.Fatalf("recovery took %v with %d probes, want 2s and 2 probes", time.Since(start), probes.Load())
			}

			// Now simulate a permanent outage over 24 virtual hours: probe #1
			// is still wedged (inFlight=1), so at most maxRootProbesPerPath-1
			// additional wedged probes may accumulate before capping strictly
			// at maxRootProbesPerPath.
			hangAll.Store(true)
			for range 48 {
				if _, err := b.transferPathContext(t.Context(), file, false, false); !errors.Is(err, errTransferRootVerifyTimeout) {
					t.Fatalf("permanent hang call = %v, want timeout", err)
				}
				time.Sleep(30 * time.Minute)
			}
			b.rootProbeMu.Lock()
			inFlight := b.rootProbesByPath[dir]
			orphaned := b.rootProbesOrphaned
			b.rootProbeMu.Unlock()
			if inFlight != maxRootProbesPerPath {
				t.Fatalf("in-flight probes for %s = %d, want hard cap %d", dir, inFlight, maxRootProbesPerPath)
			}
			// Probe #2 succeeded earlier, so total started probes = 1 + maxRootProbesPerPath.
			if got := probes.Load(); got != maxRootProbesPerPath+1 {
				t.Fatalf("total probes after 24h permanent hang = %d, want %d", got, maxRootProbesPerPath+1)
			}
			if orphaned != maxRootProbesPerPath-1 {
				t.Fatalf("orphaned probes = %d, want %d", orphaned, maxRootProbesPerPath-1)
			}

			// A healthy directory must never be starved even when another path
			// is at its hard cap.
			start = time.Now()
			if got, err := b.transferPathContext(t.Context(), healthyFile, false, false); err != nil || got != healthyFile || time.Since(start) != 0 {
				t.Fatalf("healthy directory = %q (%v) after %v while sibling capped", got, err, time.Since(start))
			}

			// Once the mount recovers and even one old wedged syscall finally
			// returns, a waiting transfer immediately uses the freed slot.
			hangAll.Store(false)
			time.AfterFunc(250*time.Millisecond, unlockFirst)
			start = time.Now()
			if got, err := b.transferPathContext(t.Context(), file, false, false); err != nil || got != file {
				t.Fatalf("recovery after slot freed = %q (%v) after %v", got, err, time.Since(start))
			}
			if time.Since(start) != 250*time.Millisecond {
				t.Fatalf("recovery after slot freed took %v, want 250ms", time.Since(start))
			}
		})
	})

	t.Run("hung background probe recovers on re-add and backoff without stale overwrite", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "ok.txt")

		// Subcase 1: removing and re-adding the same directory while its
		// previous background probe is wedged must start a new probe and ignore
		// the stale error when the old probe eventually returns.
		_, b := agentWithSavedRoots(t, dir)
		hung1 := make(chan struct{})
		release1 := sync.OnceFunc(func() { close(hung1) })
		defer func() {
			release1()
			waitSavedRootChecks(t, b)
		}()
		var calls atomic.Int32
		b.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == dir && calls.Add(1) == 1 {
				<-hung1
				return agentTransferRoot{}, os.ErrNotExist
			}
			return validateTransferRoot(path)
		}
		b.checkSavedRoots(savedRootsAll)
		for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
			if calls.Load() >= 1 {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("initial hung background probe did not start")
			}
		}
		saveAgentRoots(t, b)
		saveAgentRoots(t, b, dir)
		for deadline := time.Now().Add(waitBudget()); ; time.Sleep(time.Millisecond) {
			if _, err := b.transferPath(file, false, false); err == nil {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("re-added directory did not recover while old background probe stayed hung")
			}
		}
		release1()
		waitSavedRootChecks(t, b)
		if _, err := b.transferPath(file, false, false); err != nil {
			t.Fatalf("stale discarded background probe corrupted recovered directory: %v", err)
		}

		// Subcase 2: without removing the directory, a wedged background check
		// is superseded once its backoff expires, and its later error is ignored.
		synctest.Test(t, func(t *testing.T) {
			release2 := make(chan struct{})
			unlock2 := sync.OnceFunc(func() { close(release2) })
			var bgCalls atomic.Int32
			saved := `["` + dir + `"]`
			sb := &agentBackend{
				transferCtx:   t.Context(),
				savedRoots:    &saved,
				savedDirs:     []agentTransferRoot{{configured: dir}},
				savedRootPins: map[string]string{dir: dir},
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if bgCalls.Add(1) == 1 {
						<-release2
						return agentTransferRoot{}, os.ErrNotExist
					}
					return validateTransferRoot(path)
				},
			}
			sb.options.Reload.Supervised = true
			sb.access.Store(&agentAccess{mode: gate.ModeAllowAll})
			defer func() {
				unlock2()
				waitSavedRootChecks(t, sb)
			}()
			sb.checkSavedRoots(savedRootsAll)
			synctest.Wait()
			if got := bgCalls.Load(); got != 1 {
				t.Fatalf("expected 1 background probe, got %d", got)
			}
			// Inside the 10s window, refreshing stays deduplicated.
			time.Sleep(5 * time.Second)
			sb.checkSavedRoots(savedRootsAll)
			synctest.Wait()
			if got := bgCalls.Load(); got != 1 {
				t.Fatalf("expected background probe to stay deduplicated at 5s, got %d", got)
			}
			// Past the 10s window, a refresh supersedes the wedged check and
			// restores the directory immediately.
			time.Sleep(5 * time.Second)
			sb.checkSavedRoots(savedRootsAll)
			synctest.Wait()
			if got := bgCalls.Load(); got != 2 {
				t.Fatalf("expected replacement background probe at 10s, got %d", got)
			}
			if _, err := sb.transferPath(file, false, false); err != nil {
				t.Fatalf("directory did not recover after superseding wedged background probe: %v", err)
			}
			// Unblocking the superseded probe with an error must not revoke it.
			unlock2()
			synctest.Wait()
			if _, err := sb.transferPath(file, false, false); err != nil {
				t.Fatalf("superseded background probe overwrote recovered state: %v", err)
			}
		})

		// Subcase 3: under a permanent background hang over 24 hours of
		// refreshes, background probes also stay strictly capped.
		synctest.Test(t, func(t *testing.T) {
			release3 := make(chan struct{})
			var bgCalls atomic.Int32
			saved := `["` + dir + `"]`
			sb := &agentBackend{
				transferCtx:   t.Context(),
				savedRoots:    &saved,
				savedDirs:     []agentTransferRoot{{configured: dir}},
				savedRootPins: map[string]string{dir: dir},
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					bgCalls.Add(1)
					<-release3
					return agentTransferRoot{}, os.ErrDeadlineExceeded
				},
			}
			sb.options.Reload.Supervised = true
			sb.access.Store(&agentAccess{mode: gate.ModeAllowAll})
			defer func() {
				close(release3)
				waitSavedRootChecks(t, sb)
			}()
			for range 48 {
				sb.checkSavedRoots(savedRootsAll)
				synctest.Wait()
				time.Sleep(30 * time.Minute)
			}
			if got := bgCalls.Load(); got != maxRootProbesPerPath {
				t.Fatalf("background probes after 24h permanent hang = %d, want hard cap %d", got, maxRootProbesPerPath)
			}
		})
	})

	t.Run("in-flight transfer waiting on wedged probe wakes immediately on background recovery", func(t *testing.T) {
		dir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(dir, "wake.txt")
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			var calls atomic.Int32
			saved := `["` + dir + `"]`
			b := &agentBackend{
				transferCtx:   t.Context(),
				savedRoots:    &saved,
				savedDirs:     []agentTransferRoot{{configured: dir, resolved: dir, verifyTarget: true}},
				savedRootPins: map[string]string{dir: dir},
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if calls.Add(1) == 1 {
						<-release
						return agentTransferRoot{}, os.ErrDeadlineExceeded
					}
					return validateTransferRoot(path)
				},
			}
			b.options.Reload.Supervised = true
			b.access.Store(&agentAccess{
				mode:  gate.ModeAllowAll,
				roots: []agentTransferRoot{{configured: dir, resolved: dir, verifyTarget: true}},
			})
			defer func() {
				close(release)
				waitSavedRootChecks(t, b)
			}()
			// Seed a wedged transfer probe #1.
			if _, err := b.transferPathContext(t.Context(), file, false, false); !errors.Is(err, errTransferRootVerifyTimeout) {
				t.Fatalf("seed call = %v, want timeout", err)
			}
			// Start call 2 waiting on wedged probe #1; 500ms later background
			// recovery runs and must evict probe #1 so call 2 completes at 500ms
			// instead of timing out at 3s.
			time.AfterFunc(500*time.Millisecond, func() {
				b.checkSavedRoots(savedRootsAll)
			})
			start := time.Now()
			if got, err := b.transferPathContext(t.Context(), file, false, false); err != nil || got != file {
				t.Fatalf("waiting call = %q (%v) after %v, want recovery", got, err, time.Since(start))
			}
			if time.Since(start) != 500*time.Millisecond {
				t.Fatalf("waiting call took %v, want 500ms", time.Since(start))
			}
		})
	})

	t.Run("global orphan cap bounds total wedged probes across all roots without starving healthy roots", func(t *testing.T) {
		hungDirs := make([]string, maxAgentTransferRoots)
		for i := range hungDirs {
			d, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			hungDirs[i] = d
		}
		healthyDir, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		synctest.Test(t, func(t *testing.T) {
			release := make(chan struct{})
			var totalHungProbes atomic.Int32
			roots := make([]agentTransferRoot, 0, len(hungDirs)+1)
			for _, d := range hungDirs {
				roots = append(roots, agentTransferRoot{configured: d, resolved: d, verifyTarget: true})
			}
			roots = append(roots, agentTransferRoot{configured: healthyDir, resolved: healthyDir, verifyTarget: true})
			b := &agentBackend{
				transferCtx: t.Context(),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if path == healthyDir {
						return validateTransferRoot(path)
					}
					totalHungProbes.Add(1)
					<-release
					return agentTransferRoot{}, os.ErrDeadlineExceeded
				},
			}
			b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: roots})
			defer func() {
				close(release)
				waitSavedRootChecks(t, b)
			}()
			for range 12 {
				for _, d := range hungDirs {
					if _, err := b.transferPathContext(t.Context(), filepath.Join(d, "f"), false, false); !errors.Is(err, errTransferRootVerifyTimeout) {
						t.Fatalf("hung root %s = %v, want timeout", d, err)
					}
				}
				time.Sleep(30 * time.Minute)
			}
			b.rootProbeMu.Lock()
			orphaned := b.rootProbesOrphaned
			active := b.rootProbesActive
			b.rootProbeMu.Unlock()
			if orphaned != maxOrphanedRootProbes {
				t.Fatalf("global orphaned probes = %d, want hard cap %d", orphaned, maxOrphanedRootProbes)
			}
			wantActive := maxOrphanedRootProbes + len(hungDirs)
			if active != wantActive || int(totalHungProbes.Load()) != wantActive {
				t.Fatalf("active=%d total=%d, want %d", active, totalHungProbes.Load(), wantActive)
			}
			// Even at the global orphan cap, a healthy directory with 0 in-flight probes succeeds immediately.
			healthyFile := filepath.Join(healthyDir, "ok.txt")
			start := time.Now()
			if got, err := b.transferPathContext(t.Context(), healthyFile, false, false); err != nil || got != healthyFile || time.Since(start) != 0 {
				t.Fatalf("healthy root at global orphan cap = %q (%v) after %v", got, err, time.Since(start))
			}
		})
	})

	t.Run("repeated distinct hung directory replacements cap at maxTotalRootProbes", func(t *testing.T) {
		rootBase, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		healthyDir := filepath.Join(rootBase, "healthy")
		if err := os.Mkdir(healthyDir, 0o755); err != nil {
			t.Fatal(err)
		}
		synctest.Test(t, func(t *testing.T) {
			releaseFirst := make(chan struct{})
			unlockFirst := sync.OnceFunc(func() { close(releaseFirst) })
			releaseRest := make(chan struct{})
			unlockRest := sync.OnceFunc(func() { close(releaseRest) })
			var started atomic.Int32
			saved := "[]"
			b := &agentBackend{
				transferCtx:   t.Context(),
				savedRoots:    &saved,
				savedRootPins: make(map[string]string),
				probeSavedRoot: func(path string) (agentTransferRoot, error) {
					if path == healthyDir {
						return validateTransferRoot(path)
					}
					if started.Add(1) == 1 {
						<-releaseFirst
					} else {
						<-releaseRest
					}
					return agentTransferRoot{}, os.ErrDeadlineExceeded
				},
			}
			b.options.Reload.Supervised = true
			b.access.Store(&agentAccess{mode: gate.ModeAllowAll})
			defer func() {
				unlockFirst()
				unlockRest()
				waitSavedRootChecks(t, b)
			}()
			for i := range maxTotalRootProbes + 20 {
				dir := filepath.Join(rootBase, fmt.Sprintf("hung-%d", i))
				raw, err := json.Marshal([]string{dir})
				if err != nil {
					t.Fatal(err)
				}
				b.accessMu.Lock()
				s := string(raw)
				b.savedRoots = &s
				b.configureSavedRootsLocked(s, false)
				b.checkSavedRootsLocked(savedRootsAll)
				b.accessMu.Unlock()
				synctest.Wait()
			}
			b.rootProbeMu.Lock()
			total := b.rootProbesTotal
			b.rootProbeMu.Unlock()
			if total != maxTotalRootProbes || int(started.Load()) != maxTotalRootProbes {
				t.Fatalf("total=%d started=%d, want hard ceiling %d", total, started.Load(), maxTotalRootProbes)
			}
			// Releasing a single wedged probe opens capacity for a healthy replacement.
			unlockFirst()
			synctest.Wait()
			raw, err := json.Marshal([]string{healthyDir})
			if err != nil {
				t.Fatal(err)
			}
			b.accessMu.Lock()
			s := string(raw)
			b.savedRoots = &s
			b.configureSavedRootsLocked(s, false)
			b.checkSavedRootsLocked(savedRootsAll)
			b.accessMu.Unlock()
			synctest.Wait()
			healthyFile := filepath.Join(healthyDir, "ok.txt")
			if got, err := b.transferPathContext(t.Context(), healthyFile, false, false); err != nil || got != healthyFile {
				t.Fatalf("healthy directory after freeing one slot = %q (%v)", got, err)
			}
		})
	})
}
