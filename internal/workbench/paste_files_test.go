package workbench

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
	"motty/internal/shellkind"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

func waitForAsyncPaste(t *testing.T, state *State, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		if done() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	state.Wake()
	if !done() {
		t.Fatal("timed out waiting for async file paste to finish")
	}
}

func pasteFilesLocalSession() (*State, *Session, *fakeShell) {
	state, session, shell, _ := pasteSession()
	session.HostID = localHostID
	session.conn = newLocalConn("", networkProxyDirect)
	if state.ai.inbox == nil {
		state.ai.inbox = &aiInbox{}
	}
	return state, session, shell
}

func pasteFilesRemoteSession() (*State, *Session, *fakeShell) {
	state, session, shell, _ := pasteSession()
	if state.ai.inbox == nil {
		state.ai.inbox = &aiInbox{}
	}
	return state, session, shell
}

func TestPasteFilesDialogOpensInsteadOfFilenameText(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "my notes.md")
	if err := os.WriteFile(filePath, []byte("hello world"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Simulate macOS Finder: ClipboardFiles holds the file path while ClipboardText
	// holds only the file's basename.
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }
	state.options.ClipboardText = func() (string, error) { return "my notes.md", nil }

	state.pasteIntoTerminal(session)
	// Classification runs off the window thread; modal opens after Wake drains it.
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
	if state.pasteFilesDialog.path != filePath {
		t.Fatalf("pasteFiles.path = %q, want %q", state.pasteFilesDialog.path, filePath)
	}
	if !state.pasteFilesDialog.canPastePath {
		t.Fatal("local session dialog should allow Paste path")
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("nothing should be typed before choosing, got %q", got)
	}

	// Render dialog in every supported language to ensure layout and strings are sound.
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
		state.setLanguage(lang)
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
		for _, id := range []gfx.ID{hitPasteFilesPath, hitPasteFilesBase64, hitPasteFilesText, hitPasteFilesCancel, hitPasteFilesRemember} {
			if _, ok := canvas.HitBounds(id); !ok {
				t.Fatalf("lang %v: missing hit %v in paste files dialog", lang, id)
			}
		}
	}

	// Choosing "Paste path" pastes the shell-escaped full path, not the bare filename.
	state.Click(hitPasteFilesPath)
	if state.modal != modalNone {
		t.Fatalf("modal = %v after clicking Paste path, want modalNone", state.modal)
	}
	want, err := formatPastedFilePaths([]string{filePath}, session)
	if err != nil {
		t.Fatalf("formatPastedFilePaths failed: %v", err)
	}
	if got := shell.typed(); got != want {
		t.Fatalf("typed = %q, want %q", got, want)
	}
	if !strings.Contains(want, `my\ notes.md`) && !strings.Contains(want, "my notes.md") {
		t.Fatalf("formatted path %q does not contain filename", want)
	}
}

func TestPasteFilesViaTextPasteEventChecksClipboardFiles(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(filePath, []byte("agent rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }

	// Native paste events on macOS deliver the filename as event.Text.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "AGENTS.md"})
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
	if got := shell.typed(); got != "" {
		t.Fatalf("unexpected typed text before choice: %q", got)
	}
	// Pressing Enter on the focused default button pastes the path.
	state.Key(gfx.KeyEvent{Target: hitPasteFilesPath, Key: gfx.KeyEnter})
	if state.modal != modalNone {
		t.Fatalf("modal = %v after Enter, want modalNone", state.modal)
	}
	want, err := formatPastedFilePaths([]string{filePath}, session)
	if err != nil {
		t.Fatalf("formatPastedFilePaths failed: %v", err)
	}
	if got := shell.typed(); got != want {
		t.Fatalf("typed = %q, want %q", got, want)
	}
}

func TestPasteFilesRemoteAndContainerSessionsRejectLocalPaths(t *testing.T) {
	dir := t.TempDir()
	raw := []byte("remote payload")
	filePath := filepath.Join(dir, "secret.txt")
	if err := os.WriteFile(filePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(dir, "folder")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}

	t.Run("remote SSH session", func(t *testing.T) {
		state, session, shell := pasteFilesRemoteSession()
		state.pasteConfirmOff = true
		state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }
		state.options.ClipboardText = func() (string, error) { return "secret.txt", nil }

		// Default Ask dialog omits Paste path and keeps Base64/text.
		state.pasteIntoTerminal(session)
		waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
		if state.pasteFilesDialog.canPastePath {
			t.Fatal("remote session dialog must not offer Paste path")
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
		if _, ok := canvas.HitBounds(hitPasteFilesPath); ok {
			t.Fatal("remote session dialog rendered Paste path button")
		}
		for _, id := range []gfx.ID{hitPasteFilesBase64, hitPasteFilesText, hitPasteFilesCancel} {
			if _, ok := canvas.HitBounds(id); !ok {
				t.Fatalf("remote session dialog missing hit %v", id)
			}
		}

		// Base64 still works remotely since the file is read locally.
		state.Click(hitPasteFilesBase64)
		wantB64 := base64.StdEncoding.EncodeToString(raw)
		waitForAsyncPaste(t, state, func() bool { return shell.typed() == wantB64 })

		// Text mode still works remotely too.
		state.terminalPasteFiles = terminalPasteFilesText
		state.pasteIntoTerminal(session)
		waitForAsyncPaste(t, state, func() bool { return shell.typed() == wantB64+string(raw) })

		// Remembered Paste path policy rejects local path paste instead of typing
		// the host path into the remote shell.
		state.terminalPasteFiles = terminalPasteFilesPath
		state.status = ""
		state.pasteIntoTerminal(session)
		if state.status != state.messages.PasteFiles.PathLocalOnly {
			t.Fatalf("status = %q, want %q", state.status, state.messages.PasteFiles.PathLocalOnly)
		}
		if got := shell.typed(); got != wantB64+string(raw) {
			t.Fatalf("remote shell received local path: %q", got)
		}

		// Folders and multiple files also refuse local path paste on remote shells.
		state.terminalPasteFiles = terminalPasteFilesAsk
		for _, paths := range [][]string{{subDir}, {filePath, subDir}} {
			state.options.ClipboardFiles = func() ([]string, error) { return paths, nil }
			state.status = ""
			state.pasteIntoTerminal(session)
			waitForAsyncPaste(t, state, func() bool { return state.status == state.messages.PasteFiles.PathLocalOnly })
			if state.modal != modalNone {
				t.Fatalf("modal = %v, want modalNone", state.modal)
			}
			if got := shell.typed(); got != wantB64+string(raw) {
				t.Fatalf("paths=%v leaked local path into remote shell: %q", paths, got)
			}
		}
	})

	t.Run("container shell", func(t *testing.T) {
		state, session, shell := pasteFilesLocalSession()
		session.containerCommand = "docker exec -it web sh"
		state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }
		state.terminalPasteFiles = terminalPasteFilesPath

		state.pasteIntoTerminal(session)
		if state.status != state.messages.PasteFiles.PathLocalOnly {
			t.Fatalf("status = %q, want %q", state.status, state.messages.PasteFiles.PathLocalOnly)
		}
		if got := shell.typed(); got != "" {
			t.Fatalf("container shell received host path: %q", got)
		}
	})
}

func TestPasteFilesBroadcastFiltersRecipientsAndQuotesPerShell(t *testing.T) {
	state, _, _ := pasteFilesLocalSession()
	state.sessions = nil
	state.deck = layoutcore.Deck{}

	ws, firstPane, err := state.deck.Create("broadcast")
	if err != nil {
		t.Fatal(err)
	}
	newPane := func(id uint32, local bool, shellProgram, container string) *fakeShell {
		sh := &fakeShell{done: make(chan struct{})}
		term := newTerminal(40, 10)
		term.live = true
		term.shell = sh
		sess := Session{
			ID:               id,
			Address:          "pane",
			phase:            sshconn.PhaseConnected,
			term:             term,
			containerCommand: container,
		}
		if local {
			sess.HostID = localHostID
			sess.conn = newLocalConn(shellProgram, networkProxyDirect)
		}
		state.sessions = append(state.sessions, sess)
		paneID := firstPane
		if id > 1 {
			var splitErr error
			paneID, splitErr = state.deck.Split(ws, firstPane, layoutcore.Horizontal)
			if splitErr != nil {
				t.Fatal(splitErr)
			}
		}
		if bindErr := state.deck.Bind(ws, paneID, layoutcore.SessionID(id)); bindErr != nil {
			t.Fatal(bindErr)
		}
		return sh
	}

	posixShell := newPane(1, true, "/bin/zsh", "")
	pwshShell := newPane(2, true, "/usr/local/bin/pwsh", "")
	remoteShell := newPane(3, false, "", "")
	containerShell := newPane(4, true, "/bin/zsh", "docker exec -it app sh")

	state.setTabBroadcast(ws, true)
	state.activeSessionID = 1
	state.terminalPasteFiles = terminalPasteFilesPath

	filePath := `/tmp/it's $(calc).txt`
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }

	state.pasteIntoTerminal(&state.sessions[0])

	wantPOSIX, err := formatPastedFilePaths([]string{filePath}, &state.sessions[0])
	if err != nil {
		t.Fatal(err)
	}
	wantPwsh, err := formatPastedFilePaths([]string{filePath}, &state.sessions[1])
	if err != nil {
		t.Fatal(err)
	}
	if wantPOSIX == wantPwsh {
		t.Fatalf("expected distinct POSIX vs PowerShell quoting, both were %q", wantPOSIX)
	}
	if got := posixShell.typed(); got != wantPOSIX {
		t.Fatalf("POSIX pane typed %q, want %q", got, wantPOSIX)
	}
	if got := pwshShell.typed(); got != wantPwsh {
		t.Fatalf("PowerShell peer typed %q, want %q", got, wantPwsh)
	}
	if got := remoteShell.typed(); got != "" {
		t.Fatalf("remote SSH peer must not receive local path, got %q", got)
	}
	if got := containerShell.typed(); got != "" {
		t.Fatalf("container peer must not receive host path, got %q", got)
	}
}

func TestFormatPastedFilePathsForShellQuotingAndControlRejection(t *testing.T) {
	t.Run("rejects whole selection when any path contains control characters", func(t *testing.T) {
		badPaths := []string{
			"/tmp/a\nb",
			"/tmp/a\rb",
			"/tmp/a\tb",
			"/tmp/a\x1bb",
			"/tmp/a\x7fb",
			"/tmp/a\x00b",
		}
		for _, windows := range []bool{false, true} {
			for _, kind := range []shellkind.Kind{shellkind.POSIX, shellkind.PowerShell, shellkind.Cmd, shellkind.Unknown} {
				for _, bad := range badPaths {
					if got, err := formatPastedFilePathsFor([]string{"/tmp/ok.txt", bad}, windows, "", kind); !errors.Is(err, errPasteFileUnsafePath) {
						t.Fatalf("windows=%v kind=%v bad=%q: got (%q, %v), want errPasteFileUnsafePath", windows, kind, bad, got, err)
					}
				}
			}
		}

		// End-to-end: whole selection with one control-char path writes nothing.
		state, session, shell := pasteFilesLocalSession()
		state.terminalPasteFiles = terminalPasteFilesPath
		state.options.ClipboardFiles = func() ([]string, error) { return []string{"/tmp/ok.txt", "/tmp/bad\x1b.txt"}, nil }
		state.pasteIntoTerminal(session)
		if state.status != state.messages.PasteFiles.UnsafePath {
			t.Fatalf("status = %q, want %q", state.status, state.messages.PasteFiles.UnsafePath)
		}
		if got := shell.typed(); got != "" {
			t.Fatalf("unsafe selection wrote %q, want empty", got)
		}
	})

	t.Run("Windows PowerShell single-quotes special characters", func(t *testing.T) {
		paths := []string{
			`C:\tmp\$(calc).txt`,
			"C:\\tmp\\a`nb.txt",
			`C:\tmp\%TEMP%\file.txt`,
			`C:\tmp\it's "here".txt`,
			"C:\\tmp\\curly\u2019$(calc).txt",
		}
		for _, kind := range []shellkind.Kind{shellkind.PowerShell, shellkind.Unknown} {
			got, err := formatPastedFilePathsFor(paths, true, "", kind)
			if err != nil {
				t.Fatalf("kind=%v unexpected error: %v", kind, err)
			}
			want := strings.Join([]string{
				`'C:\tmp\$(calc).txt'`,
				"'C:\\tmp\\a`nb.txt'",
				`'C:\tmp\%TEMP%\file.txt'`,
				`'C:\tmp\it''s "here".txt'`,
				"'C:\\tmp\\curly\u2019\u2019$(calc).txt'",
			}, " ")
			if got != want {
				t.Fatalf("kind=%v got %q, want %q", kind, got, want)
			}
		}
	})

	t.Run("Windows cmd.exe quotes safe names and rejects expansion or quote characters", func(t *testing.T) {
		safe := []string{
			`C:\tmp\$(calc).txt`,
			"C:\\tmp\\a`nb.txt",
			`C:\tmp\it's fine.txt`,
		}
		got, err := formatPastedFilePathsFor(safe, true, "", shellkind.Cmd)
		if err != nil {
			t.Fatalf("cmd safe paths error: %v", err)
		}
		want := `"C:\tmp\$(calc).txt" "C:\tmp\a` + "`" + `nb.txt" "C:\tmp\it's fine.txt"`
		if got != want {
			t.Fatalf("cmd safe paths = %q, want %q", got, want)
		}

		for _, unsafe := range []string{
			`C:\tmp\%TEMP%\file.txt`,
			`C:\tmp\bang!var!.txt`,
			`C:\tmp\has"quote.txt`,
			"C:\\tmp\\line\nbreak.txt",
		} {
			if got, err := formatPastedFilePathsFor([]string{unsafe}, true, "", shellkind.Cmd); !errors.Is(err, errPasteFileUnsafePath) {
				t.Fatalf("cmd unsafe path %q: got (%q, %v), want errPasteFileUnsafePath", unsafe, got, err)
			}
		}
	})

	t.Run("Windows Git Bash uses POSIX single quotes", func(t *testing.T) {
		got, err := formatPastedFilePathsFor([]string{`C:\tmp\$(calc)'s.txt`}, true, "", shellkind.POSIX)
		if err != nil {
			t.Fatalf("Git Bash error: %v", err)
		}
		want := `'C:\tmp\$(calc)'\''s.txt'`
		if got != want {
			t.Fatalf("Git Bash = %q, want %q", got, want)
		}
	})

	t.Run("POSIX escapes subexpressions, backticks, percent and quotes", func(t *testing.T) {
		got, err := formatPastedFilePathsFor([]string{
			`/tmp/$(calc).txt`,
			"/tmp/a`b.txt",
			`/tmp/%TEMP%.txt`,
			`/tmp/it's "here".txt`,
		}, false, "", shellkind.POSIX)
		if err != nil {
			t.Fatalf("POSIX error: %v", err)
		}
		want := `/tmp/\$\(calc\).txt /tmp/a\` + "`" + `b.txt /tmp/%TEMP%.txt /tmp/it\'s\ \"here\".txt`
		if got != want {
			t.Fatalf("POSIX = %q, want %q", got, want)
		}
	})

	t.Run("sessionLocalShellKind detects local shell executable", func(t *testing.T) {
		for shell, want := range map[string]shellkind.Kind{
			`C:\Program Files\PowerShell\7\pwsh.exe`: shellkind.PowerShell,
			`C:\Windows\System32\cmd.exe`:            shellkind.Cmd,
			`C:\Program Files\Git\bin\bash.exe`:      shellkind.POSIX,
		} {
			_, session, _ := pasteFilesLocalSession()
			session.conn = newLocalConn(shell, networkProxyDirect)
			if got := sessionLocalShellKind(session); got != want {
				t.Fatalf("shell=%q kind = %v, want %v", shell, got, want)
			}
		}
	})
}

func TestPasteFilesBase64AndTextModes(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	state.pasteConfirmOff = true
	dir := t.TempDir()
	raw := []byte("line1\nline2\n")
	filePath := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(filePath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }

	// Base64 mode via dialog.
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
	state.Click(hitPasteFilesBase64)
	wantB64 := base64.StdEncoding.EncodeToString(raw)
	waitForAsyncPaste(t, state, func() bool { return shell.typed() == wantB64 })

	// Text mode via dialog with multi-line confirmation enabled opens PasteReview.
	state.pasteConfirmOff = false
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
	state.Click(hitPasteFilesText)
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteReview })
	if got := state.pasteReviewText(); got != string(raw) {
		t.Fatalf("paste review text = %q, want %q", got, string(raw))
	}
	state.Click(hitPasteReviewWhole)
	if state.modal != modalNone {
		t.Fatalf("modal = %v after confirming review, want modalNone", state.modal)
	}
	wantCombined := wantB64 + "line1\rline2\r"
	if got := shell.typed(); got != wantCombined {
		t.Fatalf("typed = %q, want %q", got, wantCombined)
	}
}

func TestPasteFilesRememberChoiceAndCancel(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }

	// Checking Remember and clicking Cancel must not change the policy.
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
	state.Key(gfx.KeyEvent{Target: hitPasteFilesRemember, Key: gfx.KeySpace})
	if !state.pasteFilesDialog.remember {
		t.Fatal("Space did not toggle Remember checkbox")
	}
	state.Key(gfx.KeyEvent{Target: hitPasteFilesPath, Key: gfx.KeyEscape})
	if state.modal != modalNone {
		t.Fatalf("modal = %v after Escape, want modalNone", state.modal)
	}
	if state.terminalPasteFiles != terminalPasteFilesAsk {
		t.Fatalf("policy changed on cancel: got %v", state.terminalPasteFiles)
	}

	// Checking Remember and clicking Paste path saves the preference and skips
	// the dialog on subsequent pastes.
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.modal == modalPasteFiles })
	state.Click(hitPasteFilesRemember)
	state.Click(hitPasteFilesPath)
	if state.terminalPasteFiles != terminalPasteFilesPath {
		t.Fatalf("policy = %v, want terminalPasteFilesPath", state.terminalPasteFiles)
	}
	wantPath, err := formatPastedFilePaths([]string{filePath}, session)
	if err != nil {
		t.Fatalf("formatPastedFilePaths failed: %v", err)
	}
	if got := shell.typed(); got != wantPath {
		t.Fatalf("typed = %q, want %q", got, wantPath)
	}

	// Second paste runs directly without opening the dialog.
	state.pasteIntoTerminal(session)
	if state.modal != modalNone {
		t.Fatalf("modal = %v on remembered paste, want modalNone", state.modal)
	}
	if got := shell.typed(); got != wantPath+wantPath {
		t.Fatalf("typed after second paste = %q, want %q", got, wantPath+wantPath)
	}
}

func TestPasteFilesFolderAndMultipleFilesPastePathsDirectly(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	dir := t.TempDir()
	subDir := filepath.Join(dir, "my folder")
	if err := os.Mkdir(subDir, 0o700); err != nil {
		t.Fatal(err)
	}
	fileA := filepath.Join(dir, "a.txt")
	fileB := filepath.Join(dir, "b c.txt")
	if err := os.WriteFile(fileA, []byte("a"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(fileB, []byte("b"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Folder pastes its path directly after async classification without asking.
	state.options.ClipboardFiles = func() ([]string, error) { return []string{subDir}, nil }
	state.options.ClipboardText = func() (string, error) { return "my folder", nil }
	state.pasteIntoTerminal(session)
	wantFolder, err := formatPastedFilePaths([]string{subDir}, session)
	if err != nil {
		t.Fatalf("formatPastedFilePaths failed: %v", err)
	}
	waitForAsyncPaste(t, state, func() bool { return shell.typed() == wantFolder })
	if state.modal != modalNone {
		t.Fatalf("modal = %v for folder paste, want modalNone", state.modal)
	}

	// Multiple files paste space-separated escaped paths directly.
	state.options.ClipboardFiles = func() ([]string, error) { return []string{fileA, fileB}, nil }
	state.pasteIntoTerminal(session)
	if state.modal != modalNone {
		t.Fatalf("modal = %v for multi-file paste, want modalNone", state.modal)
	}
	wantMulti, err := formatPastedFilePaths([]string{fileA, fileB}, session)
	if err != nil {
		t.Fatalf("formatPastedFilePaths failed: %v", err)
	}
	if got := shell.typed(); got != wantFolder+wantMulti {
		t.Fatalf("multi typed = %q, want %q", got, wantFolder+wantMulti)
	}
}

func TestPasteFilesErrorsBinaryEmptyAndTooLarge(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	dir := t.TempDir()

	// Binary file rejected by Paste as text, accepted by Base64.
	binPath := filepath.Join(dir, "bin.dat")
	binData := []byte{0x00, 0xff, 0xfe, 0x01}
	if err := os.WriteFile(binPath, binData, 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{binPath}, nil }
	state.terminalPasteFiles = terminalPasteFilesText
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.status == state.messages.PasteFiles.NotText })
	if got := shell.typed(); got != "" {
		t.Fatalf("binary file pasted as text: %q", got)
	}

	// Empty file reports Empty status.
	emptyPath := filepath.Join(dir, "empty.txt")
	if err := os.WriteFile(emptyPath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{emptyPath}, nil }
	state.status = ""
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.status == state.messages.PasteFiles.Empty })

	// Oversized file (> maxPasteFileContentBytes) reports TooLargeFmt.
	bigPath := filepath.Join(dir, "big.bin")
	bigFile, err := os.Create(bigPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := bigFile.Truncate(maxPasteFileContentBytes + 1); err != nil {
		bigFile.Close()
		t.Fatal(err)
	}
	bigFile.Close()
	state.options.ClipboardFiles = func() ([]string, error) { return []string{bigPath}, nil }
	state.terminalPasteFiles = terminalPasteFilesBase64
	state.status = ""
	state.pasteIntoTerminal(session)
	waitForAsyncPaste(t, state, func() bool { return state.status != "" })
	if !strings.Contains(state.status, formatBytes(maxPasteFileContentBytes)) {
		t.Fatalf("status = %q, want size limit mentioned", state.status)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("oversized file should not be pasted, got %q", got)
	}
}

func TestPasteFilesPolicyPersistsAndRestoresDefault(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.terminalPasteFiles = terminalPasteFilesBase64
	saved := state.snapshot()
	if saved.TerminalPasteFiles != "base64" {
		t.Fatalf("saved.TerminalPasteFiles = %q, want base64", saved.TerminalPasteFiles)
	}

	restored := newTestState(t, testOptions(t))
	restored.restore(saved)
	if restored.terminalPasteFiles != terminalPasteFilesBase64 {
		t.Fatalf("restored.terminalPasteFiles = %v, want terminalPasteFilesBase64", restored.terminalPasteFiles)
	}

	restored.restoreSettingsDefaults(settingsTerminal, settingsTabTerminalInput)
	if restored.terminalPasteFiles != defaultTerminalPasteFiles {
		t.Fatalf("after restore defaults: terminalPasteFiles = %v, want %v", restored.terminalPasteFiles, defaultTerminalPasteFiles)
	}
}

func TestPasteFilesDropsSupersededAsyncClassificationAndRead(t *testing.T) {
	state, session, shell := pasteFilesLocalSession()
	session.term.pasteFileSeq = 5

	// Stale classification result must not open the dialog or write anything.
	state.finishClassifyPasteFile(session.ID, session.term, session.term.folderToken, 4, "/tmp/stale.txt", pasteFileRegular)
	if state.modal != modalNone {
		t.Fatalf("stale classification opened modal %v", state.modal)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("stale classification typed %q, want empty", got)
	}

	// Stale async content read must be dropped; matching sequence lands.
	state.finishPasteFileContent(session.ID, session.term, session.term.folderToken, 4, "stale", nil)
	if got := shell.typed(); got != "" {
		t.Fatalf("stale async read typed %q, want empty", got)
	}
	state.finishPasteFileContent(session.ID, session.term, session.term.folderToken, 5, "fresh", nil)
	if got := shell.typed(); got != "fresh" {
		t.Fatalf("current async read typed %q, want %q", got, "fresh")
	}
}
