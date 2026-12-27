package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/shellkind"
)

// scriptProbe records the script each integration upload was given.
type scriptProbe struct {
	Connection
	scripts chan string
	err     error
}

func (scriptProbe) ProbeShellResult(context.Context) (string, shellkind.Kind, error) {
	return "/bin/bash", shellkind.POSIX, nil
}
func (scriptProbe) ProbeUserShell(context.Context, string) string     { return "/bin/bash" }
func (scriptProbe) PtyShellIntegration(string, string) (string, bool) { return "", false }
func (p scriptProbe) UploadIntegration(_ context.Context, _, _, _, script string) (string, error) {
	p.scripts <- script
	return "install\r", p.err
}

func TestLoginSnippetReachesLoginAndRootShells(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.snippets.list = []snippet{{recordID: "env", Name: "Env", Command: "alias x=y"}, {recordID: "big", Name: "Big", Command: strings.Repeat("#", maxLoginSnippet+1)}}
	session := &state.sessions[0]
	session.term.integrated = true
	m := state.messages.Tools
	synctest.Test(t, func(t *testing.T) {
		state.options.Now = func() time.Duration { return time.Second }
		prober := scriptProbe{Connection: session.conn, scripts: make(chan string, 1)}
		login := func(id string, err error) string {
			t.Helper()
			state.status = ""
			prober.err = err
			session.conn, session.host.LoginSnippet = prober, id
			state.startInjection(session, kindShell{fakeShell: shell})
			synctest.Wait()
			state.advanceInjection(session, time.Second)
			return <-prober.scripts
		}
		if got := login("env", nil); got != "alias x=y" || state.status != "" {
			t.Errorf("login loaded %q, status %q", got, state.status)
		}
		state.startSubshellInjection(session, subshellInjection{targetUser: "root"})
		synctest.Wait()
		if got := <-prober.scripts; got != "alias x=y" {
			t.Errorf("the root shell loaded %q", got)
		}
		// Whatever keeps the snippet out is reported and never stops the login.
		if got := login("gone", nil); got != "" || !strings.Contains(state.status, m.LoginSnippetMissing) {
			t.Errorf("a deleted snippet loaded %q, status %q", got, state.status)
		}
		if got := login("big", nil); got != "" || !strings.Contains(state.status, "128") {
			t.Errorf("an oversized snippet loaded %d bytes, status %q", len(got), state.status)
		}
		if login("env", errors.New("refused")); !strings.Contains(state.status, m.LoginSnippetNotLoaded) {
			t.Errorf("a refused upload was not reported: %q", state.status)
		}
		if login("", errors.New("refused")); state.status != "" {
			t.Errorf("a host without a snippet reported %q", state.status)
		}
	})
}

func TestLoginSnippetIsChosenSavedAndNotImported(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.snippets.list = []snippet{{recordID: "env", Name: "Env", Command: "alias x=y"}}
	state.refreshSnippets()
	first, second := state.hosts[0].ID, state.hosts[1].ID

	state.openHostsPanelBatchEdit([]uint32{first, second})
	form := &state.form
	form.selectedFields[batchLoginSnippet], form.batch.loginSnippet = true, "env"
	if problem := state.applyHostsPanelBatchEdit([]uint32{first, second}, form); problem != "" {
		t.Fatal(problem)
	}
	restarted := newTestState(t, options)
	for _, id := range []uint32{first, second} {
		if host, _ := restarted.hostByID(id); host.LoginSnippet != "env" {
			t.Fatalf("%s kept %q", host.Label, host.LoginSnippet)
		}
	}

	picker := func(state *State) (gfx.Hit, bool) {
		canvas, _ := paintAt(state, gfx.Size{Width: 1400, Height: 1600})
		return hitByID(canvas, hitDialogLoginSnippet)
	}
	m := restarted.messages.Tools
	restarted.openEditHostID(first)
	if hit, ok := picker(restarted); !ok || hit.Label != m.LoginSnippetField {
		t.Fatalf("the form does not offer the snippet: %v %q", ok, hit.Label)
	}
	// Saving a host whose snippet cannot load now keeps the choice.
	restarted.Click(hitDialogNoShellIntegration)
	if !hasTextIn(restarted, m.LoginSnippetUnavailable) {
		t.Fatal("the form does not say why the snippet is off")
	}
	restarted.Click(hitDialogSubmit)
	host, _ := restarted.hostByID(first)
	if host.LoginSnippet != "env" || !host.NoShellIntegration {
		t.Fatalf("after editing: %q, integration off = %v", host.LoginSnippet, host.NoShellIntegration)
	}

	if imported, ok := restarted.hostFromCatalogEntry(savedHostFromHost(host)); !ok || imported.LoginSnippet != "" {
		t.Fatalf("an imported host names a local snippet: %v %q", ok, imported.LoginSnippet)
	}
}

func hasTextIn(state *State, text string) bool {
	_, texts := paintAt(state, gfx.Size{Width: 1400, Height: 1600})
	return hasText(texts, text)
}

func TestSnippetTabsKeepWordsApart(t *testing.T) {
	if got, want := sanitizeSnippetCommand("if x; then\r\n\t\texport\tA=1\n\tEOF\nfi"), "if x; then\nexport A=1\nEOF\nfi"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}
