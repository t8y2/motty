package workbench

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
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

func pasteFilesSession() (*State, *Session, *fakeShell) {
	state, session, shell, _ := pasteSession()
	if state.ai.inbox == nil {
		state.ai.inbox = &aiInbox{}
	}
	return state, session, shell
}

func TestPasteFilesDialogOpensInsteadOfFilenameText(t *testing.T) {
	state, session, shell := pasteFilesSession()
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
	if state.modal != modalPasteFiles {
		t.Fatalf("modal = %v, want modalPasteFiles", state.modal)
	}
	if state.pasteFilesDialog.path != filePath {
		t.Fatalf("pasteFiles.path = %q, want %q", state.pasteFilesDialog.path, filePath)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("nothing should be typed before choosing, got %q", got)
	}

	// Render dialog in every supported language to ensure layout and strings are sound.
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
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
	want := formatPastedFilePaths([]string{filePath}, session)
	if got := shell.typed(); got != want {
		t.Fatalf("typed = %q, want %q", got, want)
	}
	if !strings.Contains(want, `my\ notes.md`) && !strings.Contains(want, "my notes.md") {
		t.Fatalf("formatted path %q does not contain filename", want)
	}
}

func TestPasteFilesViaTextPasteEventChecksClipboardFiles(t *testing.T) {
	state, session, shell := pasteFilesSession()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "AGENTS.md")
	if err := os.WriteFile(filePath, []byte("agent rules"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }

	// Native paste events on macOS deliver the filename as event.Text.
	state.terminalText(session.ID, app.TextEvent{Kind: app.TextPaste, Text: "AGENTS.md"})
	if state.modal != modalPasteFiles {
		t.Fatalf("modal = %v, want modalPasteFiles", state.modal)
	}
	if got := shell.typed(); got != "" {
		t.Fatalf("unexpected typed text before choice: %q", got)
	}
	// Pressing Enter on the focused default button pastes the path.
	state.Key(gfx.KeyEvent{Target: hitPasteFilesPath, Key: gfx.KeyEnter})
	if state.modal != modalNone {
		t.Fatalf("modal = %v after Enter, want modalNone", state.modal)
	}
	if got, want := shell.typed(), formatPastedFilePaths([]string{filePath}, session); got != want {
		t.Fatalf("typed = %q, want %q", got, want)
	}
}

func TestPasteFilesBase64AndTextModes(t *testing.T) {
	state, session, shell := pasteFilesSession()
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
	state.Click(hitPasteFilesBase64)
	wantB64 := base64.StdEncoding.EncodeToString(raw)
	waitForAsyncPaste(t, state, func() bool { return shell.typed() == wantB64 })

	// Text mode via dialog with multi-line confirmation enabled opens PasteReview.
	state.pasteConfirmOff = false
	state.pasteIntoTerminal(session)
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
	state, session, shell := pasteFilesSession()
	dir := t.TempDir()
	filePath := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(filePath, []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	state.options.ClipboardFiles = func() ([]string, error) { return []string{filePath}, nil }

	// Checking Remember and clicking Cancel must not change the policy.
	state.pasteIntoTerminal(session)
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
	state.Click(hitPasteFilesRemember)
	state.Click(hitPasteFilesPath)
	if state.terminalPasteFiles != terminalPasteFilesPath {
		t.Fatalf("policy = %v, want terminalPasteFilesPath", state.terminalPasteFiles)
	}
	wantPath := formatPastedFilePaths([]string{filePath}, session)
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
	state, session, shell := pasteFilesSession()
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

	// Folder pastes its path directly without asking.
	state.options.ClipboardFiles = func() ([]string, error) { return []string{subDir}, nil }
	state.options.ClipboardText = func() (string, error) { return "my folder", nil }
	state.pasteIntoTerminal(session)
	if state.modal != modalNone {
		t.Fatalf("modal = %v for folder paste, want modalNone", state.modal)
	}
	wantFolder := formatPastedFilePaths([]string{subDir}, session)
	if got := shell.typed(); got != wantFolder {
		t.Fatalf("folder typed = %q, want %q", got, wantFolder)
	}

	// Multiple files paste space-separated escaped paths directly.
	state.options.ClipboardFiles = func() ([]string, error) { return []string{fileA, fileB}, nil }
	state.pasteIntoTerminal(session)
	if state.modal != modalNone {
		t.Fatalf("modal = %v for multi-file paste, want modalNone", state.modal)
	}
	wantMulti := formatPastedFilePaths([]string{fileA, fileB}, session)
	if got := shell.typed(); got != wantFolder+wantMulti {
		t.Fatalf("multi typed = %q, want %q", got, wantFolder+wantMulti)
	}
}

func TestPasteFilesErrorsBinaryEmptyAndTooLarge(t *testing.T) {
	state, session, shell := pasteFilesSession()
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

func TestPasteFilesDropsSupersededAsyncRead(t *testing.T) {
	state, session, shell := pasteFilesSession()
	session.term.pasteFileSeq = 5
	state.finishPasteFileContent(session.ID, session.term, session.term.folderToken, 4, "stale", nil)
	if got := shell.typed(); got != "" {
		t.Fatalf("stale async read typed %q, want empty", got)
	}
	state.finishPasteFileContent(session.ID, session.term, session.term.folderToken, 5, "fresh", nil)
	if got := shell.typed(); got != "fresh" {
		t.Fatalf("current async read typed %q, want %q", got, "fresh")
	}
}
