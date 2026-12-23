//go:build darwin || windows || linux

package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

func TestCommandEditorPanelEditsSavesAndSends(t *testing.T) {
	state, _, _, shell := liveSession(t)
	toolbarEntries := state.toolbars.customize(toolbarTerminal)
	toolbarEntries[state.toolbarEntryRank(toolbarTerminal, "command-editor")].Enabled = true
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1200, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnScroll: state.Scroll, OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	click := func(id gfx.ID) {
		t.Helper()
		bounds := dualHit(t, view, id)
		if err := view.Click(bounds.X+bounds.Width/2, bounds.Y+bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	typeText := func(value string) {
		t.Helper()
		if err := view.Type(value); err != nil {
			t.Fatal(err)
		}
	}

	mux, editor := dualHit(t, view, hitMuxToggle), dualHit(t, view, hitCommandEditorToggle)
	if editor.X != mux.X || editor.Y < mux.Y+mux.Height || editor.Y-mux.Y-mux.Height > 10 {
		t.Fatalf("command editor must be immediately below the multiplexer: editor=%+v mux=%+v", editor, mux)
	}
	click(hitServerLogs)
	click(hitCommandEditorToggle)
	input := commandEditorInputs.At(int(session.ID))
	logDivider := dualHit(t, view, hitRemoteLogDivider)
	editorDivider := dualHit(t, view, hitCommandEditorDivider)
	terminal := dualHit(t, view, terminalControlHit(session.ID))
	if terminal.Y+terminal.Height > logDivider.Y || logDivider.Y >= editorDivider.Y || dualHit(t, view, input).Y <= editorDivider.Y {
		t.Fatalf("terminal, logs and editor overlap: terminal=%+v logs=%+v editor=%+v", terminal, logDivider, editorDivider)
	}
	x, y := editorDivider.X+editorDivider.Width/2, editorDivider.Y+editorDivider.Height/2
	if err := view.Press(x, y); err != nil {
		t.Fatal(err)
	}
	if err := view.Move(x, y-40); err != nil {
		t.Fatal(err)
	}
	if err := view.Release(x, y-40); err != nil {
		t.Fatal(err)
	}
	if session.commandEditor.height != commandEditorStartHeight+40 {
		t.Fatalf("dragged height = %v", session.commandEditor.height)
	}

	click(input)
	const command = "printf '%s\\n' 你好\npwd"
	hostKey := state.commandEditorHostKey(session)
	typeText(command)
	click(hitCommandEditorSave)
	saved := state.commandEditorHistory[hostKey]
	if len(saved) != 1 || saved[0].label() != "printf '%s\\n' 你好" {
		t.Fatalf("default history title = %+v", saved)
	}
	if shell.typed() != "" {
		t.Fatalf("editing and saving typed into the shell: %q", shell.typed())
	}
	click(hitCommandEditorNew)
	if editor := session.commandEditor.editor.String(); editor != "" {
		t.Fatalf("new editor contains %q", editor)
	}
	typeText("hostname")
	if err := view.ClickLabel("printf '%s\\n' 你好"); err != nil {
		t.Fatal(err)
	}
	if editor := session.commandEditor.editor.String(); editor != command {
		t.Fatalf("restored editor contains %q", editor)
	}
	click(commandEditorTitles.At(int(session.ID)))
	const title = "查看工作目录"
	typeText(title)
	click(hitCommandEditorSave)
	click(hitCommandEditorSend)
	click(hitPasteReviewWhole)
	if got, want := shell.typed(), "printf '%s\\n' 你好\rpwd\r"; got != want {
		t.Fatalf("shell input = %q, want %q", got, want)
	}
	click(hitCommandEditorClose)
	if session.commandEditor.open || session.remoteLogs == nil {
		t.Fatal("closing the editor should leave server logs open")
	}
	reopened := newTestState(t, state.options)
	entries := reopened.commandEditorHistory[hostKey]
	if len(entries) != 1 || entries[0].ID != saved[0].ID || entries[0].Title != title || entries[0].Command != command {
		t.Fatalf("reopened history = %+v", entries)
	}
	other := &Session{HostID: session.HostID + 1, host: Host{CatalogID: "other-host"}}
	if entries := reopened.commandEditorHistory[reopened.commandEditorHostKey(other)]; len(entries) != 0 {
		t.Fatalf("another host sees saved commands: %+v", entries)
	}
}

func TestCommandEditorHistoryFollowsKeyboardSelection(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.commandEditorHistory = map[string][]commandEditorEntry{
		state.commandEditorHostKey(session): {
			{ID: "first", Title: "First command", Command: "echo one"},
			{ID: "second", Title: "Second command", Command: "echo two"},
			{ID: "third", Title: "Third command", Command: "echo three"},
		},
	}
	state.toggleCommandEditor()
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1200, Height: 900, Tree: Tree(),
		Paint: state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnScroll: state.Scroll, OnResize: state.Resize, OnWake: state.Wake,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.ClickLabel("First command"); err != nil {
		t.Fatal(err)
	}
	if got := session.commandEditor.editor.String(); got != "echo one" {
		t.Fatalf("editor after selecting the first row = %q, want %q", got, "echo one")
	}
	for _, want := range []string{"echo two", "echo three"} {
		if err := view.Keys("down"); err != nil {
			t.Fatal(err)
		}
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
		if got := session.commandEditor.editor.String(); got != want {
			t.Fatalf("editor after Down = %q, want %q", got, want)
		}
	}
	if shell.typed() != "" {
		t.Fatalf("navigating history typed into the shell: %q", shell.typed())
	}
}

func TestCommandEditorSendsOnlyToActivePane(t *testing.T) {
	state, first, second := twoLivePanes(t)
	firstID, secondID := state.sessions[0].ID, state.activeSessionID
	state.Click(hitBroadcastTab)
	if !state.broadcasting(secondID) {
		t.Fatal("broadcast must be active")
	}
	state.Click(hitCommandEditorToggle)
	session, _ := state.sessionByIDPointer(secondID)
	session.host.EnterCRLF = true
	session.term.screen.Write([]byte("\x1b[?2004h"))
	session.commandEditor.field.SetText("echo one\necho two\n")
	state.sendCommandEditor(session)
	if state.modal != modalPasteReview || first.typed() != "" || second.typed() != "" {
		t.Fatalf("shell input before confirmation: modal=%v first=%q second=%q", state.modal, first.typed(), second.typed())
	}
	state.Click(hitPasteReviewWhole)
	const want = "\x1b[200~echo one\recho two\r\x1b[201~\r\n"
	if got := second.typed(); got != want || first.typed() != "" {
		t.Fatalf("shell input: first = %q, active = %q, want active = %q", first.typed(), got, want)
	}
	if len(state.commandEditorHistory) != 0 {
		t.Fatalf("sending saved a draft: %+v", state.commandEditorHistory)
	}
	session.commandEditor.field.SetText("hostname")
	state.sendCommandEditor(session)
	const wantAfterSingleLine = want + "hostname\r\n"
	if state.modal != modalNone || first.typed() != "" || second.typed() != wantAfterSingleLine {
		t.Fatalf("single-line send: modal=%v first=%q second=%q", state.modal, first.typed(), second.typed())
	}
	state.Click(hitPanePrevious)
	if state.activeSessionID != firstID {
		t.Fatal("previous pane did not take focus")
	}
	state.sendCommandEditor(session)
	if first.typed() != "" || second.typed() != wantAfterSingleLine {
		t.Fatalf("an inactive editor sent input: first=%q second=%q", first.typed(), second.typed())
	}
}

func TestCommandEditorBracketedSendWithoutReview(t *testing.T) {
	state, _, _, shell := liveSession(t)
	session := &state.sessions[0]
	state.pasteConfirmOff = true
	state.toggleCommandEditor()
	session.term.screen.Write([]byte("\x1b[?2004h"))
	session.commandEditor.field.SetText("echo one\necho two")
	state.sendCommandEditor(session)
	const want = "\x1b[200~echo one\recho two\x1b[201~\r"
	if state.modal != modalNone || shell.typed() != want {
		t.Fatalf("send without review: modal=%v input=%q, want %q", state.modal, shell.typed(), want)
	}
}

func TestCommandEditorSendsLinesAtTheConfiguredInterval(t *testing.T) {
	state, first, second := twoLivePanes(t)
	secondID := state.activeSessionID
	state.Click(hitBroadcastTab)
	state.toggleCommandEditor()
	session, _ := state.sessionByIDPointer(secondID)
	session.term.screen.Write([]byte("\x1b[?2004h"))
	session.commandEditor.field.SetText("echo one\necho two")
	state.pasteLineDelayMS = 100
	var now time.Duration
	state.options.Now = func() time.Duration { return now }
	state.sendCommandEditor(session)
	state.Click(hitPasteReviewLines)
	for _, step := range []struct {
		at   time.Duration
		want string
	}{
		{0, "echo one\r"},
		{99 * time.Millisecond, "echo one\r"},
		{100 * time.Millisecond, "echo one\recho two\r"},
	} {
		now = step.at
		state.Wake()
		if got := second.typed(); got != step.want || first.typed() != "" {
			t.Fatalf("at %v first=%q active=%q, want active=%q", now, first.typed(), got, step.want)
		}
	}
}
