package sftpclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime/pprof"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"golang.org/x/crypto/ssh"
)

// fileSessions are the ways to open a file session on an SSH connection.
var fileSessions = []struct {
	name string
	open func(context.Context, *ssh.Client) (Remote, error)
}{
	{"sftp", OpenWithin},
	{"sudo", func(ctx context.Context, client *ssh.Client) (Remote, error) { return OpenSudo(ctx, client, "") }},
	{"scp", func(_ context.Context, client *ssh.Client) (Remote, error) { return OpenSCP(client) }},
}

// fileTree is a folder with docs/guide.txt and a big.bin of many reads.
func fileTree(t *testing.T) (string, []byte) {
	t.Helper()
	root, content := t.TempDir(), bytes.Repeat([]byte("0123456789abcdef"), 32<<10)
	if err := os.Mkdir(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "guide.txt"), []byte("guide"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "big.bin"), content, 0o600); err != nil {
		t.Fatal(err)
	}
	return root, content
}

// filePanel uses a worker as the file panel does, one listing after another.
type filePanel struct {
	*Worker
	t              *testing.T
	lists, changes chan Result
}

func openFilePanel(t *testing.T, client *ssh.Client, open func(context.Context, *ssh.Client) (Remote, error)) *filePanel {
	panel := &filePanel{t: t, lists: make(chan Result, 64), changes: make(chan Result, 64)}
	panel.Worker = NewWorkerContext(func(ctx context.Context) (Remote, error) { return open(ctx, client) }, nil)
	t.Cleanup(panel.Close)
	go func() {
		for result := range panel.Results() {
			if result.Operation == OperationList {
				panel.lists <- result
			} else {
				panel.changes <- result
			}
		}
	}()
	return panel
}

func (panel *filePanel) next(what string, results <-chan Result) Result {
	panel.t.Helper()
	select {
	case result := <-results:
		return result
	case <-time.After(5 * time.Second):
		panel.t.Fatalf("%s: no answer", what)
		return Result{}
	}
}

func (panel *filePanel) listing(id uint64) Result {
	panel.t.Helper()
	for {
		if result := panel.next(fmt.Sprint("listing ", id), panel.lists); result.ListID == id && !result.FollowUp {
			return result
		}
	}
}

func (panel *filePanel) requireCanceled(id uint64) {
	panel.t.Helper()
	if result := panel.listing(id); !errors.Is(result.Err, ErrCanceled) {
		panel.t.Fatalf("listing %d = %v, want it canceled", id, result.Err)
	}
}

func hasDocs(result Result) bool {
	return result.Err == nil && len(result.Entries) == 1 && result.Entries[0].Name == "guide.txt"
}

// refresh lists docs, which has to arrive.
func (panel *filePanel) refresh(id uint64) {
	panel.t.Helper()
	panel.ListWithID("docs", id)
	if result := panel.listing(id); !hasDocs(result) {
		panel.t.Fatalf("listing %d = %d entries, %v", id, len(result.Entries), result.Err)
	}
}

// openTerminal returns a check that a shell on the same connection still answers.
func openTerminal(t *testing.T, client *ssh.Client) func() {
	t.Helper()
	session, err := client.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	in, _ := session.StdinPipe()
	out, _ := session.StdoutPipe()
	if err := session.Shell(); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		echo := make(chan string, 1)
		go func() {
			line := make([]byte, 5)
			_, _ = io.WriteString(in, "echo\n")
			_, _ = io.ReadFull(out, line)
			echo <- string(line)
		}()
		select {
		case line := <-echo:
			if line != "echo\n" {
				t.Fatalf("the terminal echoed %q", line)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("the terminal of the same connection stopped answering")
		}
	}
}

// waitingForServer counts the goroutines at work for a session on the client's
// side of the connection, all of which wait for the server when it is silent.
func waitingForServer() int {
	calls := []string{
		"pkg/sftp.(*Client)", "pkg/sftp.(*clientConn)",
		"crypto/ssh.(*Session)", "crypto/ssh.(*channel)", "crypto/ssh.(*mux).openChannel",
		"sftpclient.openSessionChannel", "sftpclient.untilAborted", "sshconn.openCommandSession", "internal/scpclient.",
	}
	var stacks strings.Builder
	_ = pprof.Lookup("goroutine").WriteTo(&stacks, 2)
	waiting := 0
	for _, stack := range strings.Split(stacks.String(), "\n\n") {
		if slices.ContainsFunc(calls, func(call string) bool { return strings.Contains(stack, call) }) {
			waiting++
		}
	}
	return waiting
}

// besidePausedDownload opens a panel with a download paused halfway and, on the
// same subsystem, a listing of docs with id 1 that the server keeps to itself.
// finish resumes the download and checks what it brings.
func besidePausedDownload(t *testing.T, script func(*scriptedPeer)) (panel *filePanel, download uint64, listing *heldRequest, finish func()) {
	t.Helper()
	root, content := fileTree(t)
	var read *heldRequest
	_, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
		script(peer)
		read, listing = peer.holdFirst("read 131072"), peer.holdFirst("opendir docs")
	})
	panel = openFilePanel(t, client, OpenWithin)
	saved := filepath.Join(t.TempDir(), "big.bin")
	download, _ = panel.QueueDownload("big.bin", saved, false, ExistingFail)
	waitSignal(t, "download", read.reached)
	panel.Pause(download)
	close(read.answer)
	panel.ListWithID("docs", 1)
	waitSignal(t, "listing", listing.reached)
	return panel, download, listing, func() {
		t.Helper()
		if state := snapshotOf(panel.Worker, download).State; state != TransferPaused {
			t.Fatalf("download is %v, want paused", state)
		}
		panel.Resume(download)
		if result := panel.next("resumed download", panel.changes); result.Err != nil {
			t.Fatalf("resumed download: %v", result.Err)
		}
		if got, err := os.ReadFile(saved); err != nil || !bytes.Equal(got, content) {
			t.Fatalf("downloaded %d bytes of %d, %v", len(got), len(content), err)
		}
	}
}

// A paused download stays on its subsystem, so closing that is no way to end a
// listing there that the server does not answer.
func TestRefreshBesideAPausedDownload(t *testing.T) {
	panel, _, listing, finish := besidePausedDownload(t, func(*scriptedPeer) {})
	panel.CancelListing(1)
	panel.requireCanceled(1)
	panel.refresh(2)
	close(listing.answer)
	finish()
}

// A server that allows one file session refuses the one that a refresh opens
// beside a transfer. The first takes listings again once the server has answered
// the one that was given up.
func TestRefreshReturnsToTheOnlySubsystemAllowed(t *testing.T) {
	panel, _, listing, finish := besidePausedDownload(t, func(peer *scriptedPeer) { peer.maxChannels = 1 })
	panel.CancelListing(1)
	panel.requireCanceled(1)
	id := uint64(2)
	panel.ListWithID("docs", id)
	if result := panel.listing(id); result.Err == nil {
		t.Fatal("the server refused the second subsystem, yet the listing succeeded")
	}
	close(listing.answer)
	waitFor(t, "the first subsystem to take listings again", func() bool {
		id++
		panel.ListWithID("docs", id)
		return hasDocs(panel.listing(id))
	})
	finish()
}

// Canceling the only transfer closes the subsystem under it, which must not
// cancel a listing that reads from there too.
func TestCancelingATransferSparesTheListing(t *testing.T) {
	panel, download, _, _ := besidePausedDownload(t, func(*scriptedPeer) {})
	panel.CancelTransfer(download)
	if result := panel.listing(1); !hasDocs(result) {
		t.Fatalf("listing beside the canceled download = %d entries, %v", len(result.Entries), result.Err)
	}
}

// The server stops answering a download, and with it all that comes behind it.
func TestRefreshBesideAStalledDownload(t *testing.T) {
	root, _ := fileTree(t)
	var read *heldRequest
	peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) { read = peer.holdFirst("read 131072") })
	terminal := openTerminal(t, client)
	panel := openFilePanel(t, client, OpenWithin)
	download, _ := panel.QueueDownload("big.bin", filepath.Join(t.TempDir(), "big.bin"), false, ExistingFail)
	waitSignal(t, "download", read.reached)
	panel.ListWithID("docs", 1)
	waitFor(t, "the listing to join the download", func() bool {
		panel.mu.Lock()
		defer panel.mu.Unlock()
		return panel.listings[0].on != nil
	})
	panel.CancelListing(1)
	panel.requireCanceled(1)
	panel.refresh(2)
	terminal()
	if state := snapshotOf(panel.Worker, download).State; state != TransferRunning {
		t.Fatalf("download is %v, want running", state)
	}
	panel.CancelTransfer(download)
	if result := panel.next("canceled download", panel.changes); !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("canceled download: %v", result.Err)
	}
	panel.refresh(3)
	if opened, _ := peer.counts(); opened != 3 { // the terminal's, the download's and that of the listings
		t.Fatalf("%d channels opened, so the canceled download took the subsystem of the listings with it", opened)
	}
}

// The user leaves a folder while its listing still waits behind one that was
// read ahead of need, which the server does not answer.
func TestCancelListingReachesTheQueue(t *testing.T) {
	root, _ := fileTree(t)
	var listing *heldRequest
	_, client := newScriptedPeer(t, root, func(peer *scriptedPeer) { listing = peer.holdFirst("opendir docs") })
	panel := openFilePanel(t, client, OpenWithin)
	panel.PrefetchWithID("docs", 1)
	waitSignal(t, "listing", listing.reached)
	panel.ListWithID("docs", 2)
	panel.CancelListing(2)
	panel.requireCanceled(1)
	panel.requireCanceled(2)
	panel.refresh(3)
}

// endsOnceAsked is the context of a listing that is given up right after the
// worker has looked whether it still is wanted.
type endsOnceAsked struct {
	context.Context
	end context.CancelFunc
}

func (ctx endsOnceAsked) Err() error {
	defer ctx.end()
	return ctx.Context.Err()
}

// The user leaves a folder before the goroutine that is to read it has begun. What
// that then does with the result of the listing is for the race detector to see.
func TestCancelListingBeforeItIsRead(t *testing.T) {
	root, _ := fileTree(t)
	peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
	panel := openFilePanel(t, client, OpenWithin)
	ctx, end := context.WithCancel(context.Background())
	listing := &pendingList{id: 1, ctx: endsOnceAsked{ctx, end}, cancel: end}
	if result := panel.executeList(request{remote: "docs", listing: listing}, Result{}); !errors.Is(result.Err, ErrCanceled) {
		t.Fatalf("listing = %v, want it canceled", result.Err)
	}
	panel.refresh(2)
	if opened, _ := peer.counts(); opened != 1 {
		t.Fatalf("%d channels opened, want that of the next listing only", opened)
	}
}

// The server answers neither the listing nor the close of its channel.
func TestRefreshWhenTheServerIgnoresTheClose(t *testing.T) {
	for _, session := range fileSessions {
		for _, reason := range []error{ErrCanceled, context.DeadlineExceeded} {
			request := "opendir docs"
			if session.name == "scp" {
				if request = "exec"; reason != ErrCanceled {
					continue // no limit: ls prints nothing while it reads a large folder
				}
			}
			t.Run(fmt.Sprint(session.name, " ", reason), func(t *testing.T) {
				root, _ := fileTree(t)
				var listing *heldRequest
				_, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
					peer.ignoreClose = true
					listing = peer.holdFirst(request)
				})
				terminal := openTerminal(t, client)
				before := waitingForServer()
				panel := openFilePanel(t, client, session.open)
				if reason != ErrCanceled {
					panel.listTimeout = 100 * time.Millisecond
				}
				panel.ListWithID("docs", 1)
				if reason == ErrCanceled {
					waitSignal(t, "listing", listing.reached)
					panel.CancelListing(1)
				}
				if result := panel.listing(1); !errors.Is(result.Err, reason) {
					t.Fatalf("listing without an answer = %v, want %v", result.Err, reason)
				}
				panel.listTimeout = listIdleTimeout
				panel.refresh(2)
				terminal()
				panel.Close()
				waitFor(t, "the local reads to end", func() bool { return waitingForServer() <= before })
			})
		}
	}
}

// The server confirms a channel only after the panel has given up on it.
func TestRefreshAfterAnUnansweredOpen(t *testing.T) {
	for _, session := range fileSessions {
		t.Run(session.name, func(t *testing.T) {
			root, _ := fileTree(t)
			var open *heldRequest
			peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) { open = peer.holdFirst("open 2") })
			terminal := openTerminal(t, client) // channel 1
			panel := openFilePanel(t, client, session.open)
			panel.ListWithID("docs", 1)
			waitSignal(t, "channel open", open.reached)
			panel.CancelListing(1)
			panel.requireCanceled(1)
			panel.refresh(2)
			terminal()

			close(open.answer)
			panel.Close()
			waitFor(t, "every channel but the terminal's to be closed", func() bool {
				opened, closed := peer.counts()
				return closed == opened-1
			})
			terminal()
		})
	}
}

// Many attempts time out before the server answers any of them.
func TestUnansweredOpensDoNotPileUp(t *testing.T) {
	const attempts = 40
	for _, session := range fileSessions {
		t.Run(session.name, func(t *testing.T) {
			root, _ := fileTree(t)
			late := make(chan struct{})
			peer, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
				peer.hold = func(request string) <-chan struct{} {
					if strings.HasPrefix(request, "open ") {
						return late
					}
					return nil
				}
			})
			browse := func(limit time.Duration) error {
				ctx, cancel := context.WithTimeout(context.Background(), limit)
				defer cancel()
				remote, err := session.open(ctx, client)
				if err != nil {
					return err
				}
				defer remote.Close()
				defer context.AfterFunc(ctx, func() { _ = remote.Close() })()
				_, err = remote.ReadDir("docs")
				return err
			}
			before := waitingForServer()
			for attempt := range attempts {
				done := make(chan error, 1)
				go func() { done <- browse(20 * time.Millisecond) }()
				select {
				case err := <-done:
					if err == nil {
						t.Fatal("a listing without an answer succeeded")
					}
				case <-time.After(5 * time.Second):
					t.Fatalf("attempt %d still waits for the server", attempt+1)
				}
			}
			waitFor(t, "the attempts to leave nothing behind", func() bool { return waitingForServer() <= before })

			close(late)
			waitFor(t, "every late channel to be closed", func() bool {
				opened, closed := peer.counts()
				return opened > 0 && opened == closed
			})
			if err := browse(5 * time.Second); err != nil {
				t.Fatalf("listing once the server answers: %v", err)
			}
		})
	}
}

// A connection that takes no more data blocks every write on it, that of the
// request for another channel included.
func TestCancelListingOnABlockedConnection(t *testing.T) {
	root, _ := fileTree(t)
	peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
	panel := openFilePanel(t, client, OpenWithin)
	panel.refresh(1)
	peer.reading.Lock()
	for id := uint64(2); id <= 4; id++ {
		panel.ListWithID("docs", id)
		time.Sleep(20 * time.Millisecond) // let it get as far as it can
		panel.CancelListing(id)
		panel.requireCanceled(id)
	}
	peer.reading.Unlock()
	panel.refresh(5)
}

// The server confirms the channel and then takes no more data, so not even the
// request for SFTP on it can be sent.
func TestOpenEndsOnABlockedConnection(t *testing.T) {
	for _, session := range fileSessions[:2] {
		t.Run(session.name, func(t *testing.T) {
			root, _ := fileTree(t)
			peer, client := newScriptedPeer(t, root, func(*scriptedPeer) {})
			peer.reading.Lock() // once the peer has read the first packet
			defer peer.reading.Unlock()
			ctx, cancel := context.WithCancel(t.Context())
			ended := make(chan error, 1)
			go func() {
				_, err := session.open(ctx, client)
				ended <- err
			}()
			waitFor(t, "the channel to be asked for", func() bool { opened, _ := peer.counts(); return opened == 1 })
			time.Sleep(20 * time.Millisecond) // let it get as far as it can
			cancel()
			select {
			case err := <-ended:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("open = %v, want it canceled", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the open still waits for the connection")
			}
		})
	}
}

// A listing that takes long is left alone while anything keeps arriving, be it
// the data of a download it has to wait behind, and while its own answers come
// one by one. The clock is the test's own and moves when everyone waits.
func TestASlowListingIsNotGivenUp(t *testing.T) {
	const files, accounts = 300, 8000
	root, _ := fileTree(t)
	for _, folder := range []string{"large", "etc"} {
		if err := os.Mkdir(filepath.Join(root, folder), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for i := range files {
		if err := os.WriteFile(filepath.Join(root, "large", fmt.Sprint("file", i)), nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var passwd strings.Builder
	for i := range accounts {
		_, _ = fmt.Fprintf(&passwd, "user%d:x:%d:%d::/home/user%d:/bin/sh\n", i, i, i, i)
	}
	if err := os.WriteFile(filepath.Join(root, "etc", "passwd"), []byte(passwd.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	addZeros(t, filepath.Join(root, "zeros.bin"), 16<<20)
	for _, slow := range []struct {
		name, folder string
		entries      int
		answer, read time.Duration // what the server takes for each
		download     func(own, other *filePanel) *filePanel
	}{
		{"large folder", "large", files, listIdleTimeout / 2, listIdleTimeout / 2, nil},
		// Up to 64 reads of a download are ahead of whatever is asked next.
		{"behind a download", "docs", 1, 0, listBusyTimeout / 180, func(own, _ *filePanel) *filePanel { return own }},
		{"behind another panel's download", "large", files, 2 * listBusyTimeout / 5, listIdleTimeout / 2, func(_, other *filePanel) *filePanel { return other }},
	} {
		t.Run(slow.name, func(t *testing.T) {
			saved := filepath.Join(t.TempDir(), "zeros.bin")
			synctest.Test(t, func(t *testing.T) {
				_, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
					peer.hold = func(request string) <-chan struct{} {
						kind, _, _ := strings.Cut(request, " ")
						switch {
						case kind == "read":
							return after(slow.read)
						case kind == "opendir", kind == "readdir", request == "openfile /etc/passwd":
							return after(slow.answer)
						}
						return nil
					}
				})
				panel := openFilePanel(t, client, OpenWithin)
				if slow.download != nil {
					slow.download(panel, openFilePanel(t, client, OpenWithin)).QueueDownload("zeros.bin", saved, false, ExistingFail)
					synctest.Wait()
				}
				started := time.Now()
				panel.ListWithID(slow.folder, 1)
				result := <-panel.lists
				if result.Err != nil || len(result.Entries) != slow.entries || result.Entries[0].Owner == "" {
					t.Fatalf("slow listing = %d entries, %v", len(result.Entries), result.Err)
				}
				if took := time.Since(started); took < listBusyTimeout {
					t.Fatalf("the listing took %s, too short to show anything", took)
				}
			})
		})
	}
}

// addZeros makes a file of that many zeros without writing them.
func addZeros(t *testing.T, path string, size int64) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(path, size); err != nil {
		t.Fatal(err)
	}
}

// after is a signal to come once that time has passed.
func after(wait time.Duration) <-chan struct{} {
	signal := make(chan struct{})
	time.AfterFunc(wait, func() { close(signal) })
	return signal
}

// steadily answers one request every interval, however many wait.
func steadily(interval time.Duration) func() <-chan struct{} {
	var mu sync.Mutex
	var due time.Time
	return func() <-chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		if now := time.Now(); due.Before(now) {
			due = now
		}
		due = due.Add(interval)
		return after(time.Until(due))
	}
}

// The server answers everything but the listing, so the connection never falls
// silent. That must not keep the user in the folder, nor hide for good that the
// answer is not coming.
func TestAnUnansweredListingBesideOtherTraffic(t *testing.T) {
	const beside = listBusyTimeout + 5*listIdleTimeout // how long the traffic lasts at least
	root, _ := fileTree(t)
	addZeros(t, filepath.Join(root, "zeros.bin"), 4<<20)
	for _, traffic := range []string{"terminal", "another panel's download", "its own panel's download"} {
		for _, reason := range []error{ErrCanceled, context.DeadlineExceeded} {
			t.Run(fmt.Sprint(traffic, " ", reason), func(t *testing.T) {
				saved := filepath.Join(t.TempDir(), "zeros.bin")
				synctest.Test(t, func(t *testing.T) {
					var listing *heldRequest
					_, client := newScriptedPeer(t, root, func(peer *scriptedPeer) {
						peer.atOnce = true
						reads := steadily(listIdleTimeout / 2)
						peer.hold = func(request string) <-chan struct{} {
							if strings.HasPrefix(request, "read ") {
								return reads()
							}
							return nil
						}
						listing = peer.holdFirst("opendir docs")
					})
					terminal := openTerminal(t, client)
					panel, other := openFilePanel(t, client, OpenWithin), openFilePanel(t, client, OpenWithin)
					downloading := map[string]*filePanel{"another panel's download": other, "its own panel's download": panel}[traffic]
					if downloading != nil {
						downloading.QueueDownload("zeros.bin", saved, false, ExistingFail)
						synctest.Wait()
					}
					started := time.Now()
					panel.ListWithID("docs", 1)
					waitSignal(t, "listing", listing.reached)

					var result Result
					for answered := false; !answered; {
						select {
						case result = <-panel.lists:
							answered = true
						case <-time.After(listIdleTimeout / 5):
							if time.Since(started) > beside {
								t.Fatalf("still waiting after %s", time.Since(started))
							}
							if traffic == "terminal" {
								terminal()
							}
							if reason == ErrCanceled && time.Since(started) == 2*listIdleTimeout {
								panel.CancelListing(1)
								synctest.Wait()
								if len(panel.lists) == 0 {
									t.Fatal("the canceled listing still waits for something")
								}
							}
						}
					}
					if took := time.Since(started); !errors.Is(result.Err, reason) {
						t.Fatalf("listing without an answer = %v after %s, want %v", result.Err, took, reason)
					} else if reason != ErrCanceled && took < listBusyTimeout {
						t.Fatalf("given up after %s, though the answer may still have been on its way", took)
					}
					panel.refresh(2)
					terminal()
					if downloading != nil {
						if result := <-downloading.changes; result.Err != nil {
							t.Fatalf("the download beside it: %v", result.Err)
						}
						if took := time.Since(started); took < beside {
							t.Fatalf("the download took %s, too short to show anything", took)
						}
					}
				})
			})
		}
	}
}

// A server that has stopped reading folders may well go on answering keepalives.
func TestAKeepaliveDoesNotCountAsProgress(t *testing.T) {
	root, _ := fileTree(t)
	synctest.Test(t, func(t *testing.T) {
		_, client := newScriptedPeer(t, root, func(peer *scriptedPeer) { peer.holdFirst("opendir docs") })
		panel := openFilePanel(t, client, OpenWithin)
		panel.ListWithID("docs", 1)
		for range 6 {
			time.Sleep(listIdleTimeout / 5)
			if _, _, err := client.SendRequest("keepalive@openssh.com", true, nil); err != nil {
				t.Fatal(err)
			}
		}
		if result := panel.listing(1); !errors.Is(result.Err, context.DeadlineExceeded) {
			t.Fatalf("listing without an answer = %v", result.Err)
		}
	})
}

// stuckLinks never says where its links point.
type stuckLinks struct {
	linkRemote
	asked chan struct{}
}

func (remote *stuckLinks) ReadLink(string) (string, error) {
	close(remote.asked)
	<-remote.closed
	return "", io.ErrClosedPipe
}

// Whoever reads a folder ahead of need keeps it back until its links are known,
// and so has to hear that they never will be.
func TestReadAheadHearsThatItsLinksWereGivenUp(t *testing.T) {
	remote := &stuckLinks{asked: make(chan struct{}), linkRemote: linkRemote{fakeRemote: fakeRemote{
		closed: make(chan struct{}), infos: []os.FileInfo{fakeInfo{name: "link", mode: os.ModeSymlink | 0o777}},
	}}}
	worker := NewWorker(func() (Remote, error) { return remote, nil }, nil)
	defer worker.Close()
	worker.PrefetchWithID("/", 1)
	if first := resultWithin(t, worker, 10*time.Second); first.Err != nil || !first.LinksPending {
		t.Fatalf("listing = %+v", first)
	}
	waitSignal(t, "link lookup", remote.asked)
	worker.Cancel()
	if second := resultWithin(t, worker, 10*time.Second); !second.FollowUp || second.ListID != 1 || !errors.Is(second.Err, ErrCanceled) {
		t.Fatalf("follow-up = %+v", second)
	}
}
