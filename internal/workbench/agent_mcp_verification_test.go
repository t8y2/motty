package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

// A and B authorize the same file through different directories. Removing A
// changes the candidate set, but leaves B's binding intact. Control completion
// of B relative to the notification and publication, not goroutine scheduling.
func TestAgentReloadReconcileProbeResult(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "nested")
	if err := os.Mkdir(inner, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(inner, "file")
	a := agentTransferRoot{configured: filepath.Join(t.TempDir(), "A"), resolved: inner, verifyTarget: true}
	b := agentTransferRoot{configured: filepath.Join(t.TempDir(), "B"), resolved: dir, verifyTarget: true}

	for _, order := range []string{"before update", "during publication", "after reconciliation"} {
		for _, result := range []string{"filesystem error", "target mismatch", "success"} {
			t.Run(order+"/"+result, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					backend := &agentBackend{transferCtx: t.Context()}
					backend.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{a, b}})
					holdA, holdB := make(chan struct{}), make(chan struct{})
					releaseB := sync.OnceFunc(func() { close(holdB) })
					defer func() {
						close(holdA)
						releaseB()
						waitSavedRootChecks(t, backend)
					}()
					var calls atomic.Int32
					backend.probeSavedRoot = func(path string) (agentTransferRoot, error) {
						if path == a.configured {
							<-holdA
							return agentTransferRoot{}, os.ErrNotExist
						}
						if calls.Add(1) == 1 {
							<-holdB
							switch result {
							case "filesystem error":
								return agentTransferRoot{}, os.ErrNotExist
							case "target mismatch":
								return agentTransferRoot{configured: path, resolved: inner}, nil
							}
						}
						return b, nil
					}

					done := make(chan struct{})
					var got string
					var callErr error
					go func() {
						got, callErr = backend.transferPathContext(t.Context(), file, false, false)
						close(done)
					}()
					synctest.Wait()
					backend.rootProbeMu.Lock()
					first := backend.rootProbes[b.configured]
					backend.rootProbeMu.Unlock()
					if first == nil {
						t.Fatal("B's initial verification did not start")
					}
					if order == "before update" {
						releaseB()
						<-first.done
						synctest.Wait()
					}
					backend.accessMu.Lock()
					backend.notifySavedRootWaitersLocked()
					if order == "during publication" {
						// Waiters have been notified but cannot read the new snapshot yet.
						releaseB()
						<-first.done
					}
					backend.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{b}})
					backend.accessMu.Unlock()
					if order == "after reconciliation" {
						synctest.Wait()
						releaseB()
					}
					<-done
					wantCalls := int32(2)
					if result == "success" {
						wantCalls = 1
					}
					if got != file || callErr != nil || calls.Load() != wantCalls {
						t.Fatalf("got %q (%v), %d B probes, want %q and %d probes", got, callErr, calls.Load(), file, wantCalls)
					}
				})
			})
		}
	}
}

// A failed and the request is waiting on B. Removing the fallback C must
// neither restart A nor leave C available if B fails. A change ahead of B
// still matters, including when B itself needs a fresh check.
func TestAgentReloadReconcileDirectPriority(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(dir, "project")
	src := filepath.Join(project, "src")
	if err := os.MkdirAll(src, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(src, "payload")
	if err := os.WriteFile(file, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	a := agentTransferRoot{configured: src, resolved: src, verifyTarget: true}
	b := agentTransferRoot{configured: project, resolved: project, verifyTarget: true}
	c := agentTransferRoot{configured: dir, resolved: dir, verifyTarget: true}
	for _, tc := range []struct {
		name     string
		updated  []agentTransferRoot
		failB    bool
		wantErr  error
		wantTime time.Duration
		wantB    int32
		wantC    int32
	}{
		{"remove C", []agentTransferRoot{a, b}, false, nil, 2 * time.Second, 1, 0},
		{"remove C then B fails", []agentTransferRoot{a, b}, true, errOutsideTransferRoots, 2 * time.Second, 1, 0},
		{"remove A then B fails", []agentTransferRoot{b, c}, true, nil, 2 * time.Second, 2, 0},
		{"promote C", []agentTransferRoot{c, a, b}, false, nil, time.Second, 1, 1},
		{"revoke all", nil, false, errOutsideTransferRoots, time.Second, 1, 0},
	} {
		for _, phase := range []string{"queue", "post-dial"} {
			t.Run(phase+"/"+tc.name, func(t *testing.T) {
				synctest.Test(t, func(t *testing.T) {
					backend := &agentBackend{transferCtx: t.Context()}
					backend.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{a, b, c}})
					holdA := make(chan struct{})
					defer func() {
						close(holdA)
						waitSavedRootChecks(t, backend)
					}()
					var callsA, callsB, callsC atomic.Int32
					backend.probeSavedRoot = func(path string) (agentTransferRoot, error) {
						switch path {
						case src:
							if callsA.Add(1) == 1 {
								return agentTransferRoot{}, os.ErrNotExist
							}
							<-holdA // a spurious retry would exhaust the request's deadline
						case project:
							if callsB.Add(1) == 1 {
								time.Sleep(2 * time.Second)
								if tc.failB {
									return agentTransferRoot{}, os.ErrNotExist
								}
							}
						case dir:
							callsC.Add(1)
						}
						return validateTransferRoot(path)
					}
					// Virtual time advances only once A has failed and B is blocked.
					start := time.Now()
					time.AfterFunc(time.Second, func() {
						backend.accessMu.Lock()
						backend.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: tc.updated})
						backend.accessMu.Unlock()
					})
					var got string
					var callErr error
					if phase == "queue" {
						verifyCtx, cancel := context.WithTimeout(t.Context(), savedRootVerifyTimeout)
						defer cancel()
						got, callErr = backend.transferPathLive(t.Context(), verifyCtx, file, true, false, true)
					} else {
						got, callErr = backend.transferPathContext(t.Context(), file, true, false)
					}
					if !errors.Is(callErr, tc.wantErr) || (callErr == nil && got != file) || time.Since(start) != tc.wantTime {
						t.Fatalf("got %q (%v) at %v, want %v at %v", got, callErr, time.Since(start), tc.wantErr, tc.wantTime)
					}
					if callsA.Load() != 1 || callsB.Load() != tc.wantB || callsC.Load() != tc.wantC {
						t.Fatalf("A/B/C probes = %d/%d/%d, want 1/%d/%d", callsA.Load(), callsB.Load(), callsC.Load(), tc.wantB, tc.wantC)
					}
				})
			})
		}
	}
}

// A persistent mismatch must not start a retry loop, even if the candidate
// set keeps changing. An unrelated edit must not grant a retry at all.
func TestAgentReloadReconcileRetryBound(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "file")
	a := agentTransferRoot{configured: filepath.Join(t.TempDir(), "A"), resolved: dir, verifyTarget: true}
	b := agentTransferRoot{configured: filepath.Join(t.TempDir(), "B"), resolved: dir, verifyTarget: true}
	c := agentTransferRoot{configured: filepath.Join(t.TempDir(), "C"), resolved: dir, verifyTarget: true}
	unrelated := agentTransferRoot{configured: t.TempDir(), resolved: t.TempDir(), verifyTarget: true}

	direct := agentTransferRoot{configured: dir, resolved: dir, verifyTarget: true}
	for _, tc := range []struct {
		name      string
		wantErr   error
		wantTime  time.Duration
		wantCalls int32
	}{
		{"unrelated edit", errOutsideTransferRoots, 2 * time.Second, 1},
		{"repeated edits", errOutsideTransferRoots, 2400 * time.Millisecond, 2},
		{"slow retry", errTransferRootVerifyTimeout, savedRootVerifyTimeout, 2},
		{"revoke during retry", errOutsideTransferRoots, 2400 * time.Millisecond, 2},
		{"lower access during retry", errAgentLowered, 2400 * time.Millisecond, 2},
		{"cancel during retry", context.Canceled, 2400 * time.Millisecond, 2},
		{"direct grant during retry", nil, 2400 * time.Millisecond, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				hold := make(chan struct{})
				var calls atomic.Int32
				backend := &agentBackend{transferCtx: t.Context()}
				backend.probeSavedRoot = func(path string) (agentTransferRoot, error) {
					if path == dir {
						return validateTransferRoot(dir)
					}
					if path != b.configured {
						<-hold
						return agentTransferRoot{}, os.ErrNotExist
					}
					if calls.Add(1) == 1 {
						time.Sleep(2 * time.Second)
						return agentTransferRoot{}, os.ErrNotExist
					}
					if tc.name != "repeated edits" {
						<-hold
					}
					return agentTransferRoot{configured: path, resolved: unrelated.resolved}, nil
				}
				defer func() {
					close(hold)
					waitSavedRootChecks(t, backend)
				}()
				publish := func(mode gate.Mode, roots ...agentTransferRoot) {
					backend.accessMu.Lock()
					backend.applyAccessLocked(&agentAccess{mode: mode, roots: roots})
					backend.accessMu.Unlock()
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				start := time.Now()
				if tc.name == "unrelated edit" {
					publish(gate.ModeAllowAll, b)
					time.AfterFunc(time.Second, func() { publish(gate.ModeAllowAll, b, unrelated) })
				} else {
					publish(gate.ModeAllowAll, a, b)
					time.AfterFunc(time.Second, func() { publish(gate.ModeAllowAll, a, b, c) })
					time.AfterFunc(2200*time.Millisecond, func() { publish(gate.ModeAllowAll, a, b) })
					time.AfterFunc(2400*time.Millisecond, func() {
						switch tc.name {
						case "revoke during retry":
							publish(gate.ModeAllowAll)
						case "lower access during retry":
							publish(gate.ModeObserve, b)
						case "cancel during retry":
							cancel()
						case "direct grant during retry":
							publish(gate.ModeAllowAll, b, direct)
						default:
							publish(gate.ModeAllowAll, b)
						}
					})
				}
				got, err := backend.transferPathContext(ctx, file, false, false)
				if !errors.Is(err, tc.wantErr) || (err == nil && got != file) || time.Since(start) != tc.wantTime {
					t.Fatalf("got %q (%v) at %v, want %v at %v", got, err, time.Since(start), tc.wantErr, tc.wantTime)
				}
				if calls.Load() != tc.wantCalls {
					t.Fatalf("started %d B probes, want %d", calls.Load(), tc.wantCalls)
				}
				if tc.name == "slow retry" || tc.name == "cancel during retry" {
					backend.rootProbeMu.Lock()
					inFlight := backend.rootProbesByPath[b.configured]
					backend.rootProbeMu.Unlock()
					if inFlight != 1 {
						t.Fatalf("blocked syscall holds %d slots, want one until it returns", inFlight)
					}
				}
			})
		})
	}
}

// A waiter may observe the same candidate update as the owner, but starts
// its own first probe only after the update. It cannot inherit the owner's
// success or a retry for a failure that occurred entirely on the new snapshot.
func TestAgentReloadReconcileWaiterIsolation(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := agentTransferRoot{configured: filepath.Join(t.TempDir(), "A"), resolved: dir, verifyTarget: true}
	b := agentTransferRoot{configured: filepath.Join(t.TempDir(), "B"), resolved: dir, verifyTarget: true}
	synctest.Test(t, func(t *testing.T) {
		var calls atomic.Int32
		holdA, holdB := make(chan struct{}), make(chan struct{})
		backend := &agentBackend{transferCtx: t.Context()}
		backend.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{a, b}})
		backend.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if path == a.configured {
				<-holdA
			} else if calls.Add(1) == 1 {
				<-holdB
				return b, nil
			}
			return agentTransferRoot{}, os.ErrNotExist
		}
		defer func() {
			close(holdA)
			waitSavedRootChecks(t, backend)
		}()
		request := func() <-chan error {
			done := make(chan error, 1)
			go func() {
				_, err := backend.transferPathContext(t.Context(), filepath.Join(dir, "file"), false, false)
				done <- err
			}()
			synctest.Wait()
			return done
		}
		owner := request()
		waiter := request()
		backend.accessMu.Lock()
		backend.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{b}})
		backend.accessMu.Unlock()
		synctest.Wait()
		close(holdB)
		if err := <-owner; err != nil {
			t.Fatalf("owner lost its successful probe: %v", err)
		}
		if err := <-waiter; !errors.Is(err, errOutsideTransferRoots) || calls.Load() != 2 {
			t.Fatalf("waiter = %v after %d probes, want independent denial after two probes", err, calls.Load())
		}
	})
}

// A removal followed by a new grant can be coalesced into a single wakeup.
// A completed success from the previous grant must not cover the new one.
func TestAgentReloadReconcileRegrant(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := agentTransferRoot{configured: dir, resolved: dir, verifyTarget: true}
	synctest.Test(t, func(t *testing.T) {
		backend := &agentBackend{
			transferCtx:   t.Context(),
			savedDirs:     []agentTransferRoot{root},
			savedRootPins: map[string]string{dir: dir},
		}
		backend.options.Reload.Supervised = true
		backend.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{root}})
		var calls atomic.Int32
		hold := make(chan struct{})
		backend.probeSavedRoot = func(path string) (agentTransferRoot, error) {
			if calls.Add(1) == 1 {
				<-hold
				return root, nil
			}
			return agentTransferRoot{}, os.ErrNotExist
		}
		done := make(chan error, 1)
		go func() {
			_, err := backend.transferPathContext(t.Context(), filepath.Join(dir, "file"), false, false)
			done <- err
		}()
		synctest.Wait()
		backend.rootProbeMu.Lock()
		first := backend.rootProbes[dir]
		backend.rootProbeMu.Unlock()
		if first == nil {
			close(hold)
			t.Fatal("original verification did not start")
		}
		backend.accessMu.Lock()
		backend.notifySavedRootWaitersLocked()
		close(hold)
		<-first.done
		backend.configureSavedRootsLocked("[]", false)
		backend.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll})
		raw, _ := json.Marshal([]string{dir})
		backend.configureSavedRootsLocked(string(raw), false)
		backend.applySavedRootLocked(root, true)
		backend.accessMu.Unlock()
		if err := <-done; err == nil || calls.Load() != 2 {
			t.Fatalf("new grant reused an old result: %v, probes = %d", err, calls.Load())
		}
	})
}

// Exercise settings publication and real queue/post-dial verification. The
// supervisor callback runs under accessMu after notification and before the
// new access snapshot is visible, so B completes exactly inside that window.
func TestAgentReloadReconcileUpload(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	inner := filepath.Join(dir, "nested")
	if err := os.Mkdir(inner, 0700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(inner, "payload")
	if err := os.WriteFile(file, []byte("verified"), 0600); err != nil {
		t.Fatal(err)
	}
	a, b := filepath.Join(t.TempDir(), "A"), filepath.Join(t.TempDir(), "B")
	for alias, target := range map[string]string{a: inner, b: dir} {
		if err := os.Symlink(target, alias); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	for _, result := range []string{"filesystem error", "target mismatch"} {
		t.Run(result, func(t *testing.T) {
			world, backend := agentWithSavedRoots(t, a, b)
			started, holdA, holdB := make(chan struct{}), make(chan struct{}), make(chan struct{})
			releaseB := sync.OnceFunc(func() { close(holdB) })
			defer func() {
				close(holdA)
				releaseB()
				waitSavedRootChecks(t, backend)
			}()
			var calls atomic.Int32
			backend.probeSavedRoot = func(path string) (agentTransferRoot, error) {
				if path == a {
					<-holdA
					return agentTransferRoot{}, os.ErrNotExist
				}
				if calls.Add(1) == 1 {
					close(started)
					<-holdB
					if result == "target mismatch" {
						return agentTransferRoot{configured: path, resolved: inner}, nil
					}
					return agentTransferRoot{}, os.ErrNotExist
				}
				return validateTransferRoot(path)
			}
			backend.savedRootsChanged = func() {
				backend.rootProbeMu.Lock()
				first := backend.rootProbes[b]
				backend.rootProbeMu.Unlock()
				releaseB()
				if first == nil {
					t.Fatal("B's first verification was discarded before publication")
				}
				awaitSFTPEvent(t, first.done, "B's first verification")
			}
			ctx := gate.WithOutputOwner(t.Context(), "session-reconcile")
			done := make(chan struct{})
			var tr gate.Transfer
			var callErr error
			go func() {
				tr, callErr = backend.StartTransfer(ctx, tools.TransferArgs{
					Session: "host_web", LocalPath: file, RemotePath: "payload", Wait: true,
				}, true)
				close(done)
			}()
			awaitSFTPEvent(t, started, "B's transfer probe")
			saveAgentRoots(t, backend, b)
			awaitSFTPEvent(t, done, "first upload")
			if callErr != nil || tr.State != "completed" {
				t.Fatalf("first upload = %+v (%v)", tr, callErr)
			}
			if got, err := os.ReadFile(filepath.Join(world.server.root, "payload")); err != nil || string(got) != "verified" {
				t.Fatalf("uploaded content = %q (%v)", got, err)
			}
			backend.accessMu.Lock()
			check := backend.savedRootChecks[b]
			backend.accessMu.Unlock()
			if check != nil {
				awaitSFTPEvent(t, check.done, "B's background recheck")
			}
			if calls.Load() != 4 {
				t.Fatalf("got %d B probes, want initial, background, retry and post-dial", calls.Load())
			}
		})
	}
}

// Model the gap between reading a snapshot and entering the probe pool.
// Removing the directory in that gap must not leave a new, possibly wedged,
// probe behind to block a later grant of the same path.
func TestAgentReloadReconcileRemovalBeforeProbeAdmission(t *testing.T) {
	dir := t.TempDir()
	root := agentTransferRoot{configured: dir, resolved: dir, verifyTarget: true}
	b := &agentBackend{
		transferCtx:   t.Context(),
		savedDirs:     []agentTransferRoot{root},
		savedRootPins: map[string]string{dir: dir},
	}
	b.options.Reload.Supervised = true
	b.access.Store(&agentAccess{mode: gate.ModeAllowAll, roots: []agentTransferRoot{root}})
	var calls atomic.Int32
	b.probeSavedRoot = func(string) (agentTransferRoot, error) {
		calls.Add(1)
		return root, nil
	}
	access, updates := b.currentAccessWithUpdates()
	v := transferVerification{local: filepath.Join(dir, "file")}
	v.reconcile(access.roots)
	b.accessMu.Lock()
	b.configureSavedRootsLocked("[]", false)
	b.applyAccessLocked(&agentAccess{mode: gate.ModeAllowAll})
	b.accessMu.Unlock()
	choice, _, _ := v.poll(b, updates)
	waitSavedRootChecks(t, b)
	if choice != nil || calls.Load() != 0 {
		t.Fatalf("revoked snapshot selected %v and started %d probes", choice, calls.Load())
	}
}
