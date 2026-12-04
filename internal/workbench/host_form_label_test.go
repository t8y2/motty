package workbench

import (
	"testing"

	"github.com/vivaui/viva/text"
)

// A host the user did not name is named after where it goes: the form asks for
// the address and port, and a name is only what the list shows.
func TestHostFormNamesAnUnnamedHostAfterItsEndpoint(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.hosts = state.hosts[:0]

	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "192.0.2.42")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("an unnamed host was refused: modal=%d error=%q", state.modal, state.dialogError)
	}
	if len(state.hosts) != 1 || state.hosts[0].Label != "192.0.2.42" {
		t.Fatalf("hosts = %+v, want one named after its address", state.hosts)
	}

	// A port the protocol does not imply is part of the name: the same address
	// on another port is another destination.
	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "192.0.2.43")
	state.editor.port = text.Editor{}
	typeInto(state, hitDialogPort, "2222")
	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("unnamed host on a custom port was refused: modal=%d error=%q", state.modal, state.dialogError)
	}
	if len(state.hosts) != 2 || state.hosts[1].Label != "192.0.2.43:2222" {
		t.Fatalf("hosts = %+v, want the port in the name", state.hosts)
	}
}

// The name the form derives is the name the duplicate check reads, so leaving
// the field empty does not let the same accidental repeat in.
func TestAnUnnamedHostStillCountsAsTheSameHost(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.hosts = state.hosts[:0]

	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "192.0.2.42")
	state.Click(hitDialogSubmit)

	state.Click(hitAddHost)
	typeInto(state, hitDialogAddress, "192.0.2.42")
	state.Click(hitDialogSubmit)
	if state.modal != modalNewHost || state.dialogError != state.messages.ErrAddressTaken {
		t.Fatalf("repeat = modal=%d error=%q, want the address taken", state.modal, state.dialogError)
	}
}
