package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

// The VNC host form saves the switch that shows the local pointer when the
// server provides none, restores it when the host is edited again, and keeps
// the switch to VNC hosts alone.
func TestVNCHostShowLocalPointerOptionRoundTrips(t *testing.T) {
	options := testOptions(t)
	state := newTestState(t, options)
	state.openHostDialog()
	state.editor.setProtocol(protocolVNC)
	typeInto(state, hitDialogLabel, "Desk")
	typeInto(state, hitDialogAddress, "desk.example.com")
	state.Click(hitDialogShowLocalPointer)
	if !state.editor.showLocalPointer {
		t.Fatal("local pointer switch did not turn on")
	}

	canvas, texts := paintAt(state, gfx.Size{Width: 900, Height: 1100})
	if !contains(texts, state.messages.Desktop.ShowLocalPointer) {
		t.Fatalf("local pointer switch was not painted: %q", texts)
	}
	checkbox, ok := hitByID(canvas, hitDialogShowLocalPointer)
	if !ok || !checkbox.Checked {
		t.Fatalf("local pointer checkbox = %+v, painted=%v", checkbox, ok)
	}

	state.Click(hitDialogSubmit)
	if state.modal != modalNone || state.dialogError != "" {
		t.Fatalf("submit: modal=%d error=%q", state.modal, state.dialogError)
	}
	saved, ok := state.hostByID(state.hosts[len(state.hosts)-1].ID)
	if !ok || saved.Protocol != protocolVNC || !saved.ShowLocalPointer {
		t.Fatalf("saved VNC host = %+v, want the local pointer switch on", saved)
	}

	transport := saved.transport()
	if !transport.ShowLocalPointer {
		t.Fatal("saved transport dropped the local pointer switch")
	}
	restored := Host{}
	if !restored.applyTransport(transport) || !restored.ShowLocalPointer {
		t.Fatalf("restored VNC host = %+v", restored)
	}
	rdpHost := Host{Protocol: protocolRDP, ShowLocalPointer: true}
	if rdpHost.transport().ShowLocalPointer {
		t.Fatal("an RDP host saved the VNC local pointer switch")
	}
	var rdp Host
	if !rdp.applyTransport(savedTransport{Protocol: "rdp", ShowLocalPointer: true}) || rdp.ShowLocalPointer {
		t.Fatalf("an RDP host restored the VNC local pointer switch: %+v", rdp)
	}
	savedRecord := savedHost{ID: "desk", savedTransport: transport}
	withoutPointer := savedHost{ID: "desk", savedTransport: transport}
	withoutPointer.ShowLocalPointer = false
	if sameSavedHost(savedRecord, withoutPointer) {
		t.Fatal("incremental persistence treated the local pointer switch as unchanged")
	}

	state.openEditHostID(saved.ID)
	if !state.editor.showLocalPointer {
		t.Fatal("editing the host did not restore the local pointer switch")
	}
	canvas, _ = paintAt(state, gfx.Size{Width: 900, Height: 1100})
	checkbox, ok = hitByID(canvas, hitDialogShowLocalPointer)
	if !ok || !checkbox.Checked {
		t.Fatalf("reopened local pointer checkbox = %+v, painted=%v", checkbox, ok)
	}

	state.Close()
	again := newTestState(t, options)
	reloaded, ok := again.hostByID(saved.ID)
	if !ok || !reloaded.ShowLocalPointer {
		t.Fatalf("host after restart = %+v (found=%v)", reloaded, ok)
	}
}
