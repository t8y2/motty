package workbench

import (
	"strconv"
	"testing"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"motty/internal/sftpclient"
	"motty/internal/sshconn"
)

// One paint of the docked files panel declares more icon buttons than the roster
// it keeps for the passes after layout used to hold. A remote folder on a server
// that answers with POSIX ids, wide enough that no header action overflows into
// More, shows the title's two buttons, the fourteen header actions, the header's
// More button, the path row's four controls, the filter's search switch and one
// archive row's twelve actions: 34 in all. The 33rd write went past the old [32]
// array and took the window procedure down
// ("index out of range [32] with length 32").
func TestSFTPPanelRosterHoldsEveryButtonOnePaintDeclares(t *testing.T) {
	state := newTestState(t, testOptions(t))
	_, session := addConnectedTestSession(t, state, 201, "one", "one.example.com")
	// A remote listing that can open its files again: the search switch, the
	// ownership action and the unpack action all hang on that.
	view := &sftpView{openFiles: func() (sftpclient.Remote, error) { return nil, nil }}
	session.files = view
	state.showFilesPanel(session)
	entries := make([]sftpclient.Entry, 0, 60)
	for i := range 60 {
		entries = append(entries, sftpclient.Entry{Name: "release-" + strconv.Itoa(i) + ".tar.gz", Mode: 0o644})
	}
	state.showSFTPListing(view, "/srv", entries)

	size := gfx.Size{Width: 2400, Height: 1400}
	state.setPanelEdge(sidePanelFiles, components.DockRight)
	state.setPanelExtent(sidePanelFiles, 1400, size)
	state.Paint(&gfx.Canvas{}, size)

	// One archive row, with the filter open: the selection bar's full set of
	// actions, plus the switch the filter adds beside them.
	view.sftpFolder.rows[0].selected = true
	view.sftpFolder.filterOpen = true
	state.Paint(&gfx.Canvas{}, size)

	if view.local || view.container || view.localOnly {
		t.Fatalf("panel shows a %v view, want an ordinary remote folder", view)
	}
	if session.phase != sshconn.PhaseConnected {
		t.Fatalf("session phase %v, want connected", session.phase)
	}
	s := state.chrome.sftpPanel
	if s.buttonCount > len(s.buttons) {
		t.Fatalf("panel declared %d buttons for a roster of %d", s.buttonCount, len(s.buttons))
	}
	// The frame has to be the wide one the crash needs: at or below the old
	// roster's 32 slots the paint never went past its end, so it proved nothing.
	if s.buttonCount <= 32 {
		t.Fatalf("panel declared %d buttons, want the widest case past the old 32", s.buttonCount)
	}
	if s.headerButtonCount > s.buttonCount {
		t.Fatalf("header count %d is past the roster's %d", s.headerButtonCount, s.buttonCount)
	}
	// The roster is what a menu hangs off, so the anchored buttons have to
	// survive it and not only the ones declared first.
	wanted := map[gfx.ID]string{
		hitSFTPHeaderMore:      "the header's More button",
		hitSFTPUploadMenu:      "the upload button's arrow",
		hitSFTPDisplaySettings: "the display settings button",
		hitSFTPDelete:          "the selection bar's last action",
	}
	for _, button := range s.buttons[:s.buttonCount] {
		delete(wanted, button.id)
	}
	for id, what := range wanted {
		t.Errorf("the roster has no %v (%v)", what, id)
	}
}

// The roster is an array so that a repaint allocates nothing for it, which makes
// the count the thing that has to stop at its end: a frame that needs more room
// leaves the surplus out instead of writing past it.
func TestSFTPPanelRosterStaysInsideItsArray(t *testing.T) {
	var s sftpPanelScratch
	for range 4 * len(s.buttons) {
		s.recordButton(ui.Box{}, hitSFTPDelete)
	}
	if s.buttonCount != len(s.buttons) {
		t.Fatalf("roster holds %d of %d", s.buttonCount, len(s.buttons))
	}
	for _, button := range s.buttons[:s.buttonCount] {
		if button.id != hitSFTPDelete {
			t.Fatalf("roster entry %v, want the recorded id", button.id)
		}
	}
}
