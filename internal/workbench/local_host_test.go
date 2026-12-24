package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
)

func TestLocalShellHostTransportRoundTrip(t *testing.T) {
	host := Host{
		Label:          "Project",
		Protocol:       protocolLocal,
		Address:        "/bin/zsh",
		LocalDirectory: "/tmp/project",
		LoginCommand:   "echo ready",
		NoHistory:      true,
		AutoRecord:     true,
	}
	host.normalizeEndpoint()
	if host.Port != 0 || host.User != "" || host.System != localSystem() {
		t.Fatalf("normalized local host = %+v", host)
	}
	if !validLocalHostEndpoint(host) {
		t.Fatal("a valid local shell host was refused")
	}
	transport := host.transport()
	if transport.Protocol != "local" || transport.LocalDirectory != "/tmp/project" || transport.LoginCommand != "echo ready" || !transport.NoHistory || !transport.AutoRecord {
		t.Fatalf("local transport = %+v", transport)
	}
	restored := Host{Address: host.Address}
	if !restored.applyTransport(transport) {
		t.Fatal("local transport did not apply")
	}
	restored.normalizeEndpoint()
	if restored.Protocol != protocolLocal || restored.Address != "/bin/zsh" || restored.LocalDirectory != "/tmp/project" || restored.LoginCommand != "echo ready" || !restored.NoHistory || !restored.AutoRecord {
		t.Fatalf("restored local host = %+v", restored)
	}

	// The default shell may leave the shell program empty; a synchronized
	// record for another computer keeps a path that is absolute there.
	for _, address := range []string{"", `C:\Windows\System32\cmd.exe`} {
		if !validLocalHostProgram(address) {
			t.Fatalf("shell %q was refused", address)
		}
	}
	for _, directory := range []string{"relative/dir", "\\", `C:relative`, "/tmp/bad\x01"} {
		if validLocalHostDirectory(directory) {
			t.Fatalf("relative or malformed folder %q was accepted", directory)
		}
	}
	if autoHostLabel(Host{Protocol: protocolLocal}) == "" {
		t.Fatal("a default-shell local host has no automatic label")
	}
	if got := autoHostLabel(Host{Protocol: protocolLocal, Address: `C:\Program Files\PowerShell\7\pwsh.exe`}); got != "pwsh.exe" {
		t.Fatalf("local shell host label = %q, want pwsh.exe", got)
	}

	a := Host{Protocol: protocolLocal, Address: "/bin/sh", LocalDirectory: "/tmp/a", LoginCommand: "echo a"}
	b := a
	if !sameEndpoint(a, b) {
		t.Fatal("identical local hosts are different endpoints")
	}
	b.LocalDirectory = "/tmp/b"
	if sameEndpoint(a, b) {
		t.Fatal("local hosts with different startup folders folded together")
	}
	b = a
	b.LoginCommand = "echo b"
	if sameEndpoint(a, b) {
		t.Fatal("local hosts with different startup commands folded together")
	}
	b = a
	b.Address = "/bin/bash"
	if sameEndpoint(a, b) {
		t.Fatal("local hosts with different shells folded together")
	}
	for _, change := range []func(*Host){
		func(h *Host) { h.LocalDirectory = "/tmp/b" },
		func(h *Host) { h.LoginCommand = "echo b" },
		func(h *Host) { h.Address = "/bin/bash" },
	} {
		b = a
		change(&b)
		if reusePolicyFor(a) == reusePolicyFor(b) {
			t.Fatalf("changed local host %+v reuses the session of %+v", b, a)
		}
		if merged, _ := mergeSameHosts([]Host{a, b}); len(merged) != 2 {
			t.Fatalf("local host %+v merged with %+v into %d hosts", b, a, len(merged))
		}
	}
}

func TestDecodeHostsKeepsLocalShellHosts(t *testing.T) {
	saved := []savedHost{
		{ID: "local-default", Label: "Default", savedTransport: savedTransport{Protocol: "local", LocalDirectory: "/tmp/work", LoginCommand: "echo hi"}},
		{ID: "local-bad-dir", Label: "Bad", savedTransport: savedTransport{Protocol: "local", LocalDirectory: "relative"}},
		{ID: "local-bad-command", Label: "Bad command", savedTransport: savedTransport{Protocol: "local", LoginCommand: "echo a\necho b"}},
	}
	hosts, _ := decodeHosts(saved, nil, 1)
	if len(hosts) != 1 {
		t.Fatalf("decoded hosts = %+v, want only the valid local shell host", hosts)
	}
	host := hosts[0]
	if host.Protocol != protocolLocal || host.Address != "" || host.LocalDirectory != "/tmp/work" || host.LoginCommand != "echo hi" || host.System != localSystem() {
		t.Fatalf("decoded local host = %+v", host)
	}
}

func TestLocalShellHostFormValidatesAndRoundTrips(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolLocal)
	state.editor.localShell = "/bin/sh"
	state.editor.advancedOpen = true
	typeInto(state, hitDialogLabel, "Dev")
	typeInto(state, hitDialogStartupDirectory, "relative/dir")
	typeInto(state, hitDialogStartupCommand, "echo ready")
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.LocalShell.ErrDirectory || !state.editor.advancedOpen {
		t.Fatalf("relative folder accepted: modal=%d error=%q advanced=%v", state.modal, state.dialogError, state.editor.advancedOpen)
	}

	state.editor.startupDirectory = text.Editor{}
	typeInto(state, hitDialogStartupDirectory, "/tmp/dev")
	state.editor.startupCommand = text.Editor{}
	typeInto(state, hitDialogStartupCommand, "echo a\necho b")
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.SettingsLocalStartupInvalid {
		t.Fatalf("multiline startup command accepted: modal=%d error=%q", state.modal, state.dialogError)
	}

	state.editor.startupCommand = text.Editor{}
	typeInto(state, hitDialogStartupCommand, "echo ready")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit failed: modal=%d error=%q", state.modal, state.dialogError)
	}
	saved, ok := state.hostByID(state.hosts[len(state.hosts)-1].ID)
	if !ok || saved.Protocol != protocolLocal || saved.Label != "Dev" || saved.Address != "/bin/sh" ||
		saved.LocalDirectory != "/tmp/dev" || saved.LoginCommand != "echo ready" || saved.System != localSystem() {
		t.Fatalf("saved local host = %+v", saved)
	}

	state.openEditHostID(saved.ID)
	editor := &state.editor
	if editor.localShell != "/bin/sh" || editor.startupDirectory.String() != "/tmp/dev" ||
		editor.startupCommand.String() != "echo ready" || !editor.advancedOpen {
		t.Fatalf("reopened local host form = shell %q dir %q command %q advanced %v", editor.localShell, editor.startupDirectory.String(), editor.startupCommand.String(), editor.advancedOpen)
	}
	if message := editor.validate(state.hosts, saved.ID, state.messages); message != "" {
		t.Fatalf("reopened local host form did not validate: %s", message)
	}
	state.Click(hitDialogCancel)

	state.Close()
	again := newTestState(t, options)
	reloaded, ok := again.hostByID(saved.ID)
	if !ok || reloaded.Protocol != protocolLocal || reloaded.Address != "/bin/sh" ||
		reloaded.LocalDirectory != "/tmp/dev" || reloaded.LoginCommand != "echo ready" {
		t.Fatalf("reloaded local host = %+v, found=%v", reloaded, ok)
	}
}

func TestLocalShellHostFormOffersTheShellAndStartupFields(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.openHostDialog()
	state.editor.setProtocol(protocolLocal)
	state.editor.advancedOpen = true
	canvas, texts := paintAt(state, gfx.Size{Width: 1100, Height: 900})
	for _, want := range []string{state.messages.LocalShell.Shell, state.messages.LocalShell.DefaultShell, state.messages.LocalShell.Directory, state.messages.LocalShell.StartupCommand} {
		if !contains(texts, want) {
			t.Fatalf("local host form does not show %q: %q", want, texts)
		}
	}
	if !state.editor.form.localShellBox.Valid() || len(state.editor.form.localShellChoices) == 0 {
		t.Fatal("local host form has no shell select")
	}
	if _, ok := hitByID(canvas, hitDialogStartupDirectory); !ok {
		t.Fatal("local host form has no startup folder field")
	}
	if _, ok := hitByID(canvas, hitDialogStartupCommand); !ok {
		t.Fatal("local host form has no startup command field")
	}
	for _, hidden := range []gfx.ID{hitDialogAddress, hitDialogPort, hitDialogUser} {
		if hit, ok := hitByID(canvas, hidden); ok && hit.Bounds.Width > 0 {
			t.Fatalf("local host form shows the network field %v", hidden)
		}
	}
}

func TestWSLHostStillLoadsItsStartupFields(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{
		Protocol:     protocolWSL,
		Address:      "Ubuntu",
		WSLDirectory: "/home/me/proj",
		LoginCommand: "cd app",
		WSLNoGUI:     true,
		NoHistory:    true,
		AutoRecord:   true,
	}
	state.editor.load(host)
	editor := &state.editor
	if editor.localShell != "" || editor.wslDistro != "Ubuntu" || editor.startupDirectory.String() != "/home/me/proj" ||
		editor.startupCommand.String() != "cd app" || !editor.wslNoGUI || !editor.advancedOpen || !editor.noHistory || !editor.autoRecord {
		t.Fatalf("WSL form = shell %q distro %q dir %q command %q graphics %v advanced %v", editor.localShell, editor.wslDistro, editor.startupDirectory.String(), editor.startupCommand.String(), !editor.wslNoGUI, editor.advancedOpen)
	}
	if message := editor.validate(nil, 0, state.messages); message != "" {
		t.Fatalf("reloaded WSL host did not validate: %s", message)
	}
	got := editor.host(1)
	if got.Protocol != protocolWSL || got.WSLDirectory != "/home/me/proj" || got.LoginCommand != "cd app" || !got.WSLNoGUI || !got.NoHistory || !got.AutoRecord {
		t.Fatalf("WSL host built by the form = %+v", got)
	}
}

func TestLocalShellHostStartsInFolderAndRunsStartupCommand(t *testing.T) {
	skipWithoutUnixShell(t)
	state := newTestState(t, testOptions(t))
	state.options.Invalidate = func() {}
	closeShells(t, state)
	shell := os.Getenv("SHELL")
	directory := realTempDir(t)
	state.localStartupCommands = map[string]string{localStartupKey(shell): "echo per-shell-should-not-run"}
	host := addStreamHost(state, Host{
		Label:          "Project",
		Protocol:       protocolLocal,
		Address:        shell,
		LocalDirectory: directory,
		LoginCommand:   "echo host-ok-$((40+2))",
	})
	if got := localHostStartupDirectory(host, "", shell); got != filepath.Clean(directory) {
		t.Fatalf("configured startup folder = %q, want %q", got, filepath.Clean(directory))
	}
	state.selectedHostID = host.ID
	openHost(state)
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session == nil || !session.isLocal() || session.conn == nil || session.host.Protocol != protocolLocal {
		t.Fatalf("opening local shell host made session %+v", session)
	}
	localShellOutput(t, state, session, "host-ok-42")
	session.term.send([]byte("pwd\n"))
	localShellOutput(t, state, session, directory)
	if got := screenText(state, 0); strings.Contains(got, "per-shell-should-not-run") {
		t.Fatalf("the per-shell command ran instead of the host's startup command: %q", got)
	}
}

func TestLocalShellHostRefusesAnInvalidShellProgram(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{Label: "Bad", Protocol: protocolLocal, Address: "relative/shell"}
	conn := state.localConnection(&Session{host: host}, host)
	if conn.startErr == nil || conn.startErr.Error() != state.messages.LocalShell.ErrInvalidHost {
		t.Fatalf("invalid shell program start error = %v, want %q", conn.startErr, state.messages.LocalShell.ErrInvalidHost)
	}
}
