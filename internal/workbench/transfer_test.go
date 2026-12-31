package workbench

import (
	"bytes"
	"io"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/serial"
	"motty/internal/zmodem"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// zrqinit is what sz prints first: "rz\r" and a ZRQINIT hex header.
const (
	zrqinitHeader = "**\x18B00000000000000\r\x8a\x11"
	zrqinit       = "rz\r" + zrqinitHeader
)

type memWriter struct{ bytes.Buffer }

func (*memWriter) Close() error { return nil }

type collect struct{ files map[string]*memWriter }

func (c *collect) Open(info zmodem.FileInfo) (io.WriteCloser, error) {
	if c.files == nil {
		c.files = map[string]*memWriter{}
	}
	w := &memWriter{}
	c.files[info.Name] = w
	return w, nil
}

// transferState opens a serial tab whose "device" is the shell the test plays
// the remote end on.
func transferState(t *testing.T) (*State, *Session, *fakeShell) {
	t.Helper()
	return transferStateForHost(t, Host{Label: "Console", Address: "/dev/ttyUSB0", Protocol: protocolSerial, Line: serial.Default})
}

func transferStateForHost(t *testing.T, host Host) (*State, *Session, *fakeShell) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	streams := &streamWorld{}
	streams.install(state)
	addStreamHost(state, host)
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the shell", func() bool { return session.term.shell != nil })
	return state, session, streams.shells[0]
}

func TestAnIncomingTransferIsOfferedAndNothingIsSavedUntilTheUserChooses(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }

	random := rand.New(rand.NewSource(1))
	payload := make([]byte, 50000)
	random.Read(payload)
	sender := zmodem.NewSender([]zmodem.SendFile{
		{Name: "../../evil.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload), Mode: 0o644},
		{Name: "second.txt", Size: 5, Source: strings.NewReader("hello")},
	}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) {
		sender.Feed(p)
		shell.say(string(sender.TakeOutput(nil)))
	}

	shell.say("before\r\n" + zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	if session.transfer.sending || session.transfer.phase != transferOffered {
		t.Fatalf("transfer = %+v", session.transfer)
	}
	if shell.typed() != "" {
		t.Fatalf("the terminal answered before the user chose: %q", shell.typed())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal("files appeared before the user chose")
	}
	if !strings.Contains(screenText(state, 0), "before") || strings.Contains(screenText(state, 0), "B00000") {
		t.Fatalf("screen = %q: the header must not be shown", screenText(state, 0))
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitTransferChoose); !ok {
		t.Fatal("no way to choose a folder")
	}

	state.Click(hitTransferChoose)
	waitUntil(t, state, "the transfer to end", func() bool { return session.transfer.phase == transferNone })
	got, err := os.ReadFile(filepath.Join(dir, "evil.bin"))
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("evil.bin: %d bytes, %v", len(got), err)
	}
	if second, _ := os.ReadFile(filepath.Join(dir, "second.txt")); string(second) != "hello" {
		t.Fatalf("second.txt = %q", second)
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "evil.bin")); err == nil {
		t.Fatal("a file was written outside the chosen folder")
	}
	if !strings.Contains(screenText(state, 0), "Received 2 files") {
		t.Fatalf("screen = %q", screenText(state, 0))
	}
	clickReceivedLocation(t, state, dir, true)
	// The shell is the terminal's again.
	shell.say("$ ")
	waitUntil(t, state, "the prompt", func() bool { return strings.Contains(screenText(state, 0), "$") })
	_ = session
}

func TestAnIncomingTransferQuickSaveUsesTheConfiguredDownloadFolder(t *testing.T) {
	state, session, shell := transferState(t)
	destination := filepath.Join(t.TempDir(), "ssh-inbox")
	state.sftpDownloadDirectory = destination
	payload := "into the setting"
	sender := zmodem.NewSender([]zmodem.SendFile{
		{Name: "from-server.txt", Size: int64(len(payload)), Source: strings.NewReader(payload), Mode: 0o644},
	}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) {
		sender.Feed(p)
		shell.say(string(sender.TakeOutput(nil)))
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, ok := hitByID(&canvas, hitTransferDownloads); !ok {
		t.Fatal("the offer has no way to save into the configured download folder")
	}
	state.Click(hitTransferDownloads)
	waitUntil(t, state, "the transfer to end", func() bool { return session.transfer.phase == transferNone })
	got, err := os.ReadFile(filepath.Join(destination, "from-server.txt"))
	if err != nil || string(got) != payload {
		t.Fatalf("received file = %q, %v", got, err)
	}
}

func TestATerminalReceiveIsSavedWithoutAskingWhenTheUserChoseSo(t *testing.T) {
	state, session, shell := transferState(t)
	destination := filepath.Join(t.TempDir(), "quiet-inbox")
	state.sftpDownloadDirectory = destination
	state.terminalReceiveQuiet = true
	payload := "no dialog"
	sender := zmodem.NewSender([]zmodem.SendFile{
		{Name: "quiet.txt", Size: int64(len(payload)), Source: strings.NewReader(payload), Mode: 0o644},
	}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) {
		sender.Feed(p)
		shell.say(string(sender.TakeOutput(nil)))
	}
	shell.say(zrqinit)
	path := filepath.Join(destination, "quiet.txt")
	waitUntil(t, state, "the file saved without an offer", func() bool {
		got, err := os.ReadFile(path)
		return err == nil && string(got) == payload && session.transfer.phase == transferNone
	})
	if state.modal == modalFileTransfer {
		t.Fatal("the receive dialog asked although the user chose not to be asked")
	}
	if session.term.transferHoldsInput {
		t.Fatal("the shell is still held after the transfer")
	}
}

func TestATerminalReceiveStillAsksWhenNoDownloadFolderIsSet(t *testing.T) {
	state, session, shell := transferState(t)
	// Ask every time clears the folder; the switch cannot outlive it.
	state.sftpDownloadDirectory = ""
	state.terminalReceiveQuiet = true
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	if session.transfer.sending || session.transfer.phase != transferOffered {
		t.Fatalf("transfer = %+v", session.transfer)
	}
}

func TestAReceiveThatCannotUseTheDownloadFolderAsksAndSaysWhy(t *testing.T) {
	state, session, shell := transferState(t)
	blocked := filepath.Join(t.TempDir(), "not-a-folder")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	state.sftpDownloadDirectory = blocked
	state.terminalReceiveQuiet = true
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	if session.transfer.dialogError == "" {
		t.Fatal("the offer does not say why it cannot save into the download folder")
	}
	if session.transfer.phase != transferOffered {
		t.Fatalf("transfer = %+v", session.transfer)
	}
}

func TestAReceivedFileNeverReplacesAnExistingOne(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.txt"), []byte("mine"), 0o644)
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "a.txt", Size: 3, Source: strings.NewReader("new")}}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) { sender.Feed(p); shell.say(string(sender.TakeOutput(nil))) }
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if kept, _ := os.ReadFile(filepath.Join(dir, "a.txt")); string(kept) != "mine" {
		t.Fatalf("a.txt = %q", kept)
	}
	if added, _ := os.ReadFile(filepath.Join(dir, "a (1).txt")); string(added) != "new" {
		t.Fatalf("a (1).txt = %q", added)
	}
	clickReceivedLocation(t, state, filepath.Join(dir, "a (1).txt"), false)
}

func TestTerminalSZOverwriteReplacesTheNamedFile(t *testing.T) {
	state, session, shell := transferState(t)
	state.szOverwrite = true
	dir := t.TempDir()
	name := filepath.Join(dir, "app.bin")
	if err := os.WriteFile(name, []byte("old build"), 0o700); err != nil {
		t.Fatal(err)
	}
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "app.bin", Size: 3, Source: strings.NewReader("new")}}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) { sender.Feed(p); shell.say(string(sender.TakeOutput(nil))) }
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if got, err := os.ReadFile(name); err != nil || string(got) != "new" {
		t.Fatalf("received file = %q, %v", got, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatalf("download folder contains %v: %v", entries, err)
	}
	clickReceivedLocation(t, state, name, false)
}

func TestTerminalSZOverwriteWaitsForACompleteFile(t *testing.T) {
	for _, test := range []struct {
		name    string
		size    int64
		data    string
		end     bool
		wantErr bool
		want    string
	}{
		{"known size interrupted", 3, "new", false, false, "old"},
		{"empty interrupted", 0, "", false, false, "old"},
		{"unknown size interrupted", -1, "part", false, false, "old"},
		{"short at EOF", 5, "part", true, true, "old"},
		{"excess at EOF", 2, "part", true, true, "old"},
		{"empty at EOF", 0, "", true, false, ""},
		{"unknown size at EOF", -1, "new", true, false, "new"},
	} {
		t.Run(test.name, func(t *testing.T) {
			state := &State{szOverwrite: true}
			session := &Session{}
			dir := t.TempDir()
			name := filepath.Join(dir, "image.bin")
			if err := os.WriteFile(name, []byte("old"), 0o700); err != nil {
				t.Fatal(err)
			}
			state.receiveEngine(session, dir)
			file, err := session.transfer.target.Open(zmodem.FileInfo{Name: "image.bin", Size: test.size})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(file, test.data); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(name); err != nil || string(got) != "old" {
				t.Fatalf("destination during receive = %q, %v", got, err)
			}
			if test.end {
				staged, ok := file.(interface{ Commit() error })
				if !ok {
					t.Fatal("receive file has no EOF commit")
				}
				err = staged.Commit()
			} else {
				err = file.Close()
			}
			if (err != nil) != test.wantErr {
				t.Fatalf("file completion: %v", err)
			}
			if got, err := os.ReadFile(name); err != nil || string(got) != test.want {
				t.Fatalf("destination at end = %q, %v; want %q", got, err, test.want)
			}
			if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
				t.Fatalf("download folder contains %v: %v", entries, err)
			}
		})
	}
}

func TestTerminalSZOverwriteDisconnectDuringTheNextFile(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.szOverwrite = true
	session := &Session{transfer: fileTransfer{phase: transferRunning}}
	dir := t.TempDir()
	for _, name := range []string{"first", "second"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("old"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	receiver := state.receiveEngine(session, dir)
	session.transfer.engine = receiver
	sender := zmodem.NewSender([]zmodem.SendFile{
		{Name: "first", Size: 3, Source: strings.NewReader("new")},
		{Name: "second", Size: 32768, Source: bytes.NewReader(make([]byte, 32768))},
	}, zmodem.SendOptions{BlockSize: 1024, Window: 2048})
	receiver.Feed([]byte(zrqinitHeader))
	for range 100 {
		sender.Feed(receiver.TakeOutput(nil))
		receiver.Feed(sender.TakeOutput(nil))
		if p := receiver.Progress(); p.Name == "second" && p.Done > 0 && p.Done < p.Size {
			break
		}
	}
	if p := receiver.Progress(); p.Files != 1 || p.Name != "second" || p.Done == 0 {
		t.Fatalf("expected an interrupted second file, got %+v", p)
	}
	state.abandonTransfer(session)
	for name, want := range map[string]string{"first": "new", "second": "old"} {
		if got, err := os.ReadFile(filepath.Join(dir, name)); err != nil || string(got) != want {
			t.Fatalf("%s after disconnect = %q, %v", name, got, err)
		}
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 2 {
		t.Fatalf("download folder after disconnect contains %v: %v", entries, err)
	}
}

func clickReceivedLocation(t *testing.T, state *State, want string, folder bool) {
	t.Helper()
	locations := make(chan string, 1)
	unexpected := func(path string) error { locations <- "unexpected file manager action for " + path; return nil }
	state.options.OpenFolder, state.options.RevealPath = unexpected, unexpected
	open := func(path string) error { locations <- path; return nil }
	if folder {
		state.options.OpenFolder = open
	} else {
		state.options.RevealPath = open
	}
	for _, notice := range state.fileNotices.items {
		if notice.action != (gfx.ID{}) && notice.actionLabel == state.messages.Transfers.ShowInFolder {
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
			if _, ok := hitByID(&canvas, notice.action); !ok {
				t.Fatal("the completion notice has no clickable location")
			}
			state.Click(notice.action)
			select {
			case got := <-locations:
				if got != want {
					t.Fatalf("opened %q, want %q", got, want)
				}
			case <-time.After(time.Second):
				t.Fatal("the location did not open")
			}
			return
		}
	}
	t.Fatal("the completed download offers no way to locate it")
}

func TestCompletedDownloadsKeepSeparateActionsUntilUsed(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	var calls []int
	for i := range 2 {
		state.fileNotices.showAction(fileNotice{title: "Downloads", detail: "Received 2 files",
			actionLabel: state.messages.Transfers.ShowInFolder, onAction: func() { calls = append(calls, i) }})
	}
	items := state.fileNotices.items
	if len(items) != 2 || items[0].action == items[1].action {
		t.Fatal("two downloads must have independent actions")
	}
	first, second := items[0].action, items[1].action
	state.Click(second)
	var canvas gfx.Canvas
	canvas.SetInteraction(gfx.ID{}, gfx.ID{}, first, true)
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	if _, expired := state.fileNotices.queue.Expire(time.Now().Add(time.Minute)); expired {
		t.Fatal("the focused download action expired")
	}
	state.Click(first)
	if len(calls) != 2 || calls[0] != 1 || calls[1] != 0 {
		t.Fatalf("download actions ran in order %v", calls)
	}
}

func TestDecliningAnOfferTellsTheOtherEndToStop(t *testing.T) {
	state, session, shell := transferState(t)
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferDecline)
	if state.modal != modalNone || session.transfer.phase != transferNone {
		t.Fatalf("modal %d phase %d", state.modal, session.transfer.phase)
	}
	if !strings.HasPrefix(shell.typed(), "\x18\x18\x18\x18\x18") {
		t.Fatalf("sent %q", shell.typed())
	}
}

func TestAnOfferSplitAcrossReadsIsStillSeen(t *testing.T) {
	state, _, shell := transferState(t)
	for _, piece := range []string{"x*", "*\x18B0", "00000000000000\r\x8a\x11"} {
		shell.say(piece)
		state.Wake()
	}
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
}

func TestOrdinaryOutputIsNeverTakenForATransfer(t *testing.T) {
	state, session, shell := transferState(t)
	shell.say("**bold** \x18 and B00 and \x1b[1m**\x1b[0m\r\n")
	waitUntil(t, state, "the text", func() bool { return strings.Contains(screenText(state, 0), "bold") })
	if state.modal == modalFileTransfer || session.transfer.phase != transferNone {
		t.Fatal("ordinary output started a transfer")
	}
}

func TestSendingFilesWhenTheOtherEndIsReadyToReceive(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "up.bin")
	payload := bytes.Repeat([]byte("0123456789abcdef"), 5000)
	os.WriteFile(path, payload, 0o644)
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }

	target := &collect{}
	receiver := zmodem.NewReceiver(target)
	shell.onWrite = func(p []byte) { receiver.Feed(p); shell.say(string(receiver.TakeOutput(nil))) }
	receiver.Feed([]byte(zrqinit)) // the receiver wakes up and says ZRINIT
	shell.say("waiting\r\n" + string(receiver.TakeOutput(nil)))
	// Picking the files is the answer: no dialog comes first.
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if got := target.files["up.bin"]; got == nil || !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("the receiver got %v", got)
	}
	if !strings.Contains(screenText(state, 0), "Sent 1 files") {
		t.Fatalf("screen = %q", screenText(state, 0))
	}
}

// The bytes of a running transfer are read by the transfer itself. A window
// that is not woken — no paint, no Wake — still lets the file finish.
func TestARunningTransferKeepsMovingWhileTheWindowSleeps(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := bytes.Repeat([]byte("q"), 64<<10)
	sender := zmodem.NewSender([]zmodem.SendFile{
		{Name: "asleep.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload), Mode: 0o644},
	}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) {
		sender.Feed(p)
		shell.say(string(sender.TakeOutput(nil)))
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	deadline := time.Now().Add(2 * time.Second)
	var got []byte
	var err error
	for time.Now().Before(deadline) {
		got, err = os.ReadFile(filepath.Join(dir, "asleep.bin"))
		if err == nil && bytes.Equal(got, payload) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("transfer waited for the window: %d bytes, %v", len(got), err)
	}
	waitUntil(t, state, "the transfer to end", func() bool { return session.transfer.phase == transferNone })
}

func TestARunningTransferKeepsGoingWhenTheRestOfTheWindowIsUsed(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := make([]byte, 400000)
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "big.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload)}}, zmodem.SendOptions{Window: 2048})
	answers := 0
	shell.onWrite = func(p []byte) {
		if answers < 3 {
			answers++
			sender.Feed(p)
			shell.say(string(sender.TakeOutput(nil)))
		}
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the transfer to run", func() bool {
		return session.transfer.phase == transferRunning && session.transfer.progress.Name == "big.bin"
	})
	if state.modal != modalNone {
		t.Fatalf("a running transfer took the window: modal %d", state.modal)
	}
	if !session.term.transferHoldsInput {
		t.Fatal("the terminal still accepts input during the transfer")
	}
	// The receiver keeps answering the sender meanwhile, so the shell may see
	// more protocol frames here: only the keystroke must not reach it.
	before := len(shell.typed())
	if sent := session.term.send([]byte("ls\n")); sent || strings.Contains(shell.typed()[before:], "ls\n") {
		t.Fatal("a keystroke was written into the transfer")
	}
	state.Click(hitTransferDismiss)
	state.Click(hitTransferClose)
	state.Click(hitHosts)
	if session.transfer.phase != transferRunning || state.activeSection != sectionHosts {
		t.Fatalf("using the window changed phase %d section %d", session.transfer.phase, state.activeSection)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	cancelID := hitTransferCancelFor.At(int(session.ID))
	var cancel, dismiss bool
	for _, hit := range canvas.Hits() {
		switch hit.ID {
		case cancelID:
			cancel = true
		case hitTransferDismiss:
			dismiss = true
		}
	}
	if !cancel || dismiss {
		t.Fatalf("progress card hits: cancel %v dismiss %v", cancel, dismiss)
	}
	state.Click(cancelID)
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if session.term.transferHoldsInput {
		t.Fatal("the terminal stayed silent after the transfer")
	}
}

// A receiver repeats its ZRINIT every few seconds until it is answered, so a
// file chosen after a while leaves several copies waiting. Only the newest one
// is still being asked; answering each would send the file header twice, and a
// receiver takes the second for a second file.
func TestARepeatedSendOfferIsAnsweredOnce(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "up.bin")
	payload := []byte("one file, once")
	os.WriteFile(path, payload, 0o644)
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }

	target := &collect{}
	remote := zmodem.NewReceiver(target)
	shell.onWrite = func(p []byte) { remote.Feed(p); shell.say(string(remote.TakeOutput(nil))) }
	remote.Feed([]byte(zrqinit))
	ready := append([]byte(nil), remote.TakeOutput(nil)...)
	if len(ready) == 0 {
		t.Fatal("the receiver did not ask for the file")
	}
	// The user decides slowly enough that the request is repeated.
	var sent bytes.Buffer
	shell.onWrite = func(p []byte) {
		sent.Write(p)
		remote.Feed(p)
		shell.say(string(remote.TakeOutput(nil)))
	}
	shell.say("waiting\r\n" + string(ready) + string(ready))
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if got := countFileHeaders(sent.Bytes()); got != 1 {
		t.Fatalf("the receiver was told about %d files: %q", got, sent.Bytes())
	}
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if got := target.files["up.bin"]; got == nil || !bytes.Equal(got.Bytes(), payload) {
		t.Fatalf("the receiver got %v", got)
	}
}

// The same from the other side: sz repeats its ZRQINIT while the user decides,
// and answering each copy makes the sender offer the file again, which lands as
// a duplicate download.
func TestARepeatedReceiveOfferIsAnsweredOnce(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := []byte("one file, once")
	sender := zmodem.NewSender([]zmodem.SendFile{
		{Name: "down.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload), Mode: 0o644},
	}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) { sender.Feed(p); shell.say(string(sender.TakeOutput(nil))) }
	shell.say("rz\r" + zrqinitHeader + zrqinitHeader)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })

	var sent bytes.Buffer
	shell.onWrite = func(p []byte) {
		sent.Write(p)
		sender.Feed(p)
		shell.say(string(sender.TakeOutput(nil)))
	}
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	// Two ZRINIT frames: the answer to the one offer that was kept, then the
	// ready a finished file sends (ZEOF). The repeated ZRQINIT is folded away
	// before the engine starts, so it is not a third answer. The second '1'
	// comes after the ZRPOS that accepted the file, and before ZFIN.
	kinds := hexHeaderKinds(sent.Bytes())
	if got := bytes.Count(kinds, []byte{'1'}); got != 2 {
		t.Fatalf("ZRINIT count = %d, headers %q, bytes %q", got, kinds, sent.Bytes())
	}
	fileAccepted := bytes.IndexByte(kinds, '9')
	secondReady := bytes.LastIndexByte(kinds, '1')
	if fileAccepted < 0 || secondReady < fileAccepted || bytes.IndexByte(kinds, '8') < secondReady {
		t.Fatalf("headers = %q, want ZRINIT, ZRPOS, ZRINIT, ZFIN", kinds)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "down.bin")); err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("down.bin = %q, %v", got, err)
	}
}

// hexHeaderKinds is the type digit of each hex header, in order. '1' is ZRINIT,
// '9' is ZRPOS, '8' is ZFIN.
func hexHeaderKinds(data []byte) []byte {
	var kinds []byte
	sig := []byte("**\x18B0")
	for {
		at := bytes.Index(data, sig)
		if at < 0 || at+len(sig) >= len(data) {
			return kinds
		}
		kinds = append(kinds, data[at+len(sig)])
		data = data[at+len(sig):]
	}
}

// countFileHeaders counts ZFILE headers, the frame that offers one file.
func countFileHeaders(data []byte) int {
	return bytes.Count(data, []byte{'*', 0x18, 'A', 4}) + bytes.Count(data, []byte{'*', 0x18, 'C', 4})
}

// A transfer whose protocol bytes the shell will not carry has already counted
// them as sent. Going on would only drift away from a peer that never receives
// them, until it gives up: the transfer fails here instead.
func TestATransferFailsWhenTheShellWillNotTakeItsBytes(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "up.bin")
	os.WriteFile(path, []byte("payload"), 0o644)
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }

	target := &collect{}
	remote := zmodem.NewReceiver(target)
	shell.onWrite = func(p []byte) { remote.Feed(p); shell.say(string(remote.TakeOutput(nil))) }
	remote.Feed([]byte(zrqinit))
	shell.mu.Lock()
	shell.refuse = true
	shell.mu.Unlock()
	shell.say("waiting\r\n" + string(remote.TakeOutput(nil)))
	waitUntil(t, state, "the transfer to end", func() bool { return session.transfer.phase == transferNone })
	if len(target.files) != 0 {
		t.Fatalf("the receiver got %v", target.files)
	}
	if !strings.Contains(screenText(state, 0), "failed") {
		t.Fatalf("screen = %q", screenText(state, 0))
	}
	if strings.Contains(screenText(state, 0), "Sent") {
		t.Fatalf("a transfer that never reached the other end was reported as sent: %q", screenText(state, 0))
	}
}

func TestCancellingARunningTransferEndsItAndRemovesTheUnfinishedFile(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := make([]byte, 400000)
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "big.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload)}}, zmodem.SendOptions{Window: 2048})
	// The remote answers only the first exchange, so the transfer stays running.
	answers := 0
	shell.onWrite = func(p []byte) {
		if answers < 3 {
			answers++
			sender.Feed(p)
			shell.say(string(sender.TakeOutput(nil)))
		}
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the transfer to run", func() bool {
		return session.transfer.phase == transferRunning && session.transfer.progress.Name == "big.bin"
	})
	state.Click(hitTransferCancel)
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("an unfinished file was left behind: %v", entries)
	}
	if !strings.Contains(screenText(state, 0), "cancelled") {
		t.Fatalf("screen = %q", screenText(state, 0))
	}
	for _, item := range state.fileNotices.items {
		if item.action.Scope() == hitFileNoticeAction {
			t.Fatal("a cancelled download offered to open its location")
		}
	}
}

// The prompt often comes in the same read as the last bytes of the protocol.
func TestOutputThatArrivesWithTheEndOfATransferIsDrawn(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := []byte("payload")
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "small.txt", Size: int64(len(payload)), Source: bytes.NewReader(payload)}}, zmodem.SendOptions{})
	shell.onWrite = func(p []byte) {
		sender.Feed(p)
		answer := string(sender.TakeOutput(nil))
		if sender.Finished() {
			answer += "remote$ "
		}
		shell.say(answer)
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the end", func() bool { return session.transfer.phase == transferNone })
	waitUntil(t, state, "the prompt", func() bool { return strings.Contains(screenText(state, 0), "remote$") })
}

// rz acknowledges the window it was already sent before it reads the
// cancellation, and that header must not be drawn next to the prompt.
func TestCancellingAnUploadDoesNotPrintTheReceiversLastAnswer(t *testing.T) {
	for _, stop := range []string{"card", "tool"} {
		t.Run(stop, func(t *testing.T) {
			state, session, shell := transferState(t)
			path := filepath.Join(t.TempDir(), "up.bin")
			if err := os.WriteFile(path, make([]byte, 400000), 0o600); err != nil {
				t.Fatal(err)
			}
			state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{path}, nil }
			target := &collect{}
			remote := zmodem.NewReceiver(target)
			remote.Feed([]byte(zrqinit))
			hello := string(remote.TakeOutput(nil))
			// The remote takes the first window and its answer stays on the way.
			var lastAnswer atomic.Pointer[string]
			shell.onWrite = func(p []byte) {
				if lastAnswer.Load() != nil {
					return
				}
				remote.Feed(p)
				answer := string(remote.TakeOutput(nil))
				if remote.Progress().Done > 0 {
					lastAnswer.Store(&answer)
					return
				}
				shell.say(answer)
			}
			shell.say("rz waiting to receive.\r\n" + hello)
			waitUntil(t, state, "the first window", func() bool { return lastAnswer.Load() != nil })

			var job *rzszJob
			if stop == "tool" {
				job = &rzszJob{sessionID: session.ID, upload: true, engine: session.transfer.engine, done: make(chan rzszResult, 1)}
				session.rzsz = job
			}
			before := len(shell.typed())
			if job != nil {
				state.abortRZSZ(job, io.ErrUnexpectedEOF)
			} else {
				state.Click(hitTransferCancel)
			}
			waitUntil(t, state, "the cancellation", func() bool { return len(shell.typed()) > before })
			shell.say(*lastAnswer.Load())
			shell.say(strings.Repeat("\x18", 10) + strings.Repeat("\b", 10) + "\r\nrz: up.bin removed.\r\n$ ")
			waitUntil(t, state, "the prompt", func() bool {
				return session.transfer.phase == transferNone && strings.Contains(screenText(state, 0), "removed.")
			})
			if screen := screenText(state, 0); strings.Contains(screen, "B0300") || !strings.Contains(screen, "cancelled") {
				t.Fatalf("screen = %q", screen)
			}
			if session.term.transferHoldsInput {
				t.Fatal("the keyboard was not given back")
			}
			if typed := shell.typed()[before:]; strings.ContainsRune(typed, 3) {
				t.Fatalf("a cancelled transfer also interrupted the shell: %q", typed)
			}
			if job != nil {
				if res := <-job.done; res.err != io.ErrUnexpectedEOF || session.rzsz != nil {
					t.Fatalf("job ended with %v", res.err)
				}
			}
		})
	}
}

func TestAQuietTransferAsksAgainAndEventuallyGivesUp(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	var now atomic.Int64
	state.options.Now = func() time.Duration { return time.Duration(now.Load()) }
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	if session.transfer.phase != transferRunning {
		t.Fatalf("phase = %d", session.transfer.phase)
	}
	for range 20 {
		now.Add(int64(transferQuiet))
		state.Wake()
	}
	waitUntil(t, state, "the transfer to give up", func() bool {
		return session.transfer.phase == transferNone && strings.Contains(screenText(state, 0), "failed")
	})
	// A transfer that gave up leaves its frames for the log and the report.
	trace := strings.Join(session.transferTrace(), "\n")
	if !strings.Contains(trace, "timeout") || !strings.Contains(trace, "rx ZRQINIT") {
		t.Fatalf("the failed transfer left no trace: %q", trace)
	}
	if log := string(appendConnectionLog(nil, session)); !strings.Contains(log, "Last ZMODEM transfer") || !strings.Contains(log, "timeout") {
		t.Fatalf("the connection log lacks the transfer trace:\n%s", log)
	}
}

func TestAnotherTabCanTransferWhileOneIsAlreadyRunning(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	streams := &streamWorld{}
	streams.install(state)
	t.Cleanup(func() {
		for index := range state.sessions {
			if state.sessions[index].transfer.phase != transferNone {
				state.abandonTransfer(&state.sessions[index])
			}
		}
	})
	addStreamHost(state, Host{Label: "Console", Address: "/dev/ttyUSB0", Protocol: protocolSerial, Line: serial.Default})
	openHost(state)
	firstID := state.activeSessionID
	waitUntil(t, state, "the first shell", func() bool {
		session, ok := state.sessionByIDPointer(firstID)
		return ok && session.term != nil && session.term.shell != nil
	})
	shell := streams.shells[0]
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	payload := make([]byte, 400000)
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "big.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload)}}, zmodem.SendOptions{Window: 2048})
	answers := 0
	shell.onWrite = func(p []byte) {
		if answers < 3 {
			answers++
			sender.Feed(p)
			shell.say(string(sender.TakeOutput(nil)))
		}
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the first offer", func() bool { return state.modal == modalFileTransfer && state.modalSession == firstID })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the first transfer to run", func() bool {
		session, ok := state.sessionByIDPointer(firstID)
		return ok && session.transfer.phase == transferRunning
	})

	addStreamHost(state, Host{Label: "Console 2", Address: "/dev/ttyUSB1", Protocol: protocolSerial, Line: serial.Default})
	state.Click(hitHosts)
	openHost(state)
	secondID := state.activeSessionID
	if secondID == firstID {
		t.Fatal("the second host did not open its own tab")
	}
	waitUntil(t, state, "the second shell", func() bool {
		session, ok := state.sessionByIDPointer(secondID)
		return ok && session.term != nil && session.term.shell != nil
	})
	if len(streams.shells) < 2 {
		t.Fatal("the second shell was not opened")
	}
	streams.shells[1].say(zrqinit)
	waitUntil(t, state, "the second offer", func() bool {
		session, ok := state.sessionByIDPointer(secondID)
		return ok && session.transfer.phase == transferOffered && state.modal == modalFileTransfer && state.modalSession == secondID
	})
	first, ok := state.sessionByIDPointer(firstID)
	if !ok || first.transfer.phase != transferRunning {
		t.Fatalf("the first transfer stopped")
	}
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the second transfer to run", func() bool {
		session, ok := state.sessionByIDPointer(secondID)
		return ok && session.transfer.phase == transferRunning
	})
	first, ok = state.sessionByIDPointer(firstID)
	if !ok || first.transfer.phase != transferRunning {
		t.Fatal("accepting the second transfer stopped the first")
	}
	if state.modal != modalNone {
		t.Fatalf("both transfers running still held a dialog: modal %d", state.modal)
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
	firstHit := hitTransferCancelFor.At(int(firstID))
	secondHit := hitTransferCancelFor.At(int(secondID))
	var sawFirst, sawSecond bool
	for _, hit := range canvas.Hits() {
		switch hit.ID {
		case firstHit:
			sawFirst = true
		case secondHit:
			sawSecond = true
		}
	}
	if !sawFirst || !sawSecond {
		t.Fatalf("progress cards: first %v second %v", sawFirst, sawSecond)
	}
}

// The shell closing mid-transfer still has the file's bytes buffered. Those
// bytes are the transfer's, and drawing them rings the bell for every 0x07.
func TestADisconnectedTransferDoesNotPaintItsBytes(t *testing.T) {
	state, session, shell := transferState(t)
	dir := t.TempDir()
	state.options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	state.options.Bell = func() error { return nil }
	payload := make([]byte, 400000)
	sender := zmodem.NewSender([]zmodem.SendFile{{Name: "big.bin", Size: int64(len(payload)), Source: bytes.NewReader(payload)}}, zmodem.SendOptions{Window: 2048})
	answers := 0
	shell.onWrite = func(p []byte) {
		if answers < 3 {
			answers++
			sender.Feed(p)
			shell.say(string(sender.TakeOutput(nil)))
		}
	}
	shell.say(zrqinit)
	waitUntil(t, state, "the offer", func() bool { return state.modal == modalFileTransfer })
	state.Click(hitTransferChoose)
	waitUntil(t, state, "the transfer to run", func() bool {
		return session.transfer.phase == transferRunning && session.transfer.progress.Name == "big.bin"
	})
	shell.mu.Lock()
	shell.onWrite = nil
	shell.mu.Unlock()
	shell.say("\a\aLEAKED-BYTES")
	state.closeDisconnectedShell(session)
	if strings.Contains(screenText(state, 0), "LEAKED-BYTES") {
		t.Fatalf("the transfer's bytes were drawn: %q", screenText(state, 0))
	}
	state.abandonTransfer(session)
}

// Picking files is the consent to send them, so an upload offer opens the
// picker at once; cancelling it declines, and a picker that fails leaves the
// dialog to show why.
func TestAnUploadOfferOpensThePickerAndCancelDeclinesIt(t *testing.T) {
	state, session, shell := transferState(t)
	asked := 0
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { asked++; return nil, app.ErrCanceled }
	shell.say("waiting\r\n" + zrinit)
	waitUntil(t, state, "the offer to be declined", func() bool { return asked > 0 && session.transfer.phase == transferNone })
	if state.modal == modalFileTransfer {
		t.Fatal("an upload offer asked for confirmation before the picker")
	}
}

func TestAnUploadOfferWhoseFilesCannotBeReadFallsBackToTheDialog(t *testing.T) {
	state, session, shell := transferState(t)
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		return []string{filepath.Join(t.TempDir(), "missing")}, nil
	}
	shell.say("waiting\r\n" + zrinit)
	waitUntil(t, state, "the dialog", func() bool { return state.modal == modalFileTransfer })
	if session.transfer.dialogError == "" || session.transfer.phase != transferOffered {
		t.Fatalf("transfer = %+v", session.transfer)
	}
}

// While the native file picker blocks the window thread, remote rz repeats
// ZRINIT into the shell's output buffer. startTransfer must drain and fold
// those buffered copies before feeding the engine so ZFILE is sent only once.
func TestStartTransferFoldsRepeatedHeadersBufferedDuringPicker(t *testing.T) {
	state, session, shell := transferState(t)
	file := filepath.Join(t.TempDir(), "delayed.bin")
	if err := os.WriteFile(file, []byte("hello zmodem"), 0o644); err != nil {
		t.Fatal(err)
	}
	var writes [][]byte
	shell.onWrite = func(p []byte) {
		writes = append(writes, append([]byte(nil), p...))
	}
	state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		// Simulate remote rz repeating ZRINIT while the picker is open.
		shell.say(zrinit)
		shell.say(zrinit)
		return []string{file}, nil
	}
	shell.say("rz waiting to receive.\r\n" + zrinit)
	waitUntil(t, state, "the upload to start", func() bool {
		return session.transfer.phase == transferRunning && len(writes) > 0
	})
	// Give the transfer loop a moment to drain anything left in the shell.
	time.Sleep(50 * time.Millisecond)
	if len(writes) != 1 {
		t.Fatalf("expected 1 ZFILE write after folding buffered ZRINITs, got %d writes", len(writes))
	}
	state.abandonTransfer(session)
}
