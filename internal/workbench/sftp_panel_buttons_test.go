//go:build darwin || linux || windows

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/sftpclient"
	layoutcore "motty/internal/workspace"
)

func setSFTPTestPanelWidth(t *testing.T, state *State, width float32) {
	t.Helper()
	id := state.deck.ActiveWorkspace()
	c, _ := state.deck.Context(id)
	c.Width = min(max(width, layoutcore.MinContextWidth), layoutcore.MaxContextWidth)
	state.sftpPanelWidth = c.Width
	if err := state.deck.SetContext(id, c); err != nil {
		t.Fatal(err)
	}
}

func hasSFTPPanelButton(s *sftpPanelScratch, id gfx.ID) bool {
	for _, b := range s.buttons[:s.buttonCount] {
		if b.id == id {
			return true
		}
	}
	return false
}

func TestSFTPPanelWideSelectionDoesNotOverflowButtons(t *testing.T) {
	cases := []struct {
		name       string
		fileName   string
		filterOpen bool
		wantIDs    []gfx.ID
	}{
		{
			name:     "archive_selected",
			fileName: "app.tgz",
			wantIDs:  []gfx.ID{hitSFTPExtract, hitSFTPDelete},
		},
		{
			name:       "filter_open_regular_file",
			fileName:   "notes.txt",
			filterOpen: true,
			wantIDs:    []gfx.ID{hitSFTPSearchToggle, hitSFTPDelete},
		},
		{
			name:       "filter_open_archive_selected",
			fileName:   "app.tgz",
			filterOpen: true,
			wantIDs:    []gfx.ID{hitSFTPSearchToggle, hitSFTPExtract, hitSFTPDelete},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			state, session, fake, remote := openTestSFTP(t)
			session.conn = sidebarSudoTestConn{fake, remote}
			setSFTPTestPanelWidth(t, state, layoutcore.MaxContextWidth)
			session.files.local = false
			session.files.filterOpen = tc.filterOpen
			session.files.rows = []sftpRow{
				{entry: sftpclient.Entry{Name: tc.fileName, Size: 1024, Mode: 0o644}, selected: true},
			}

			_ = openSFTPColumnPreview(t, state)
			s := &state.chrome.sftpPanel
			if s.buttonCount > len(s.buttons) {
				t.Fatalf("buttonCount %d exceeds capacity %d", s.buttonCount, len(s.buttons))
			}
			for _, id := range tc.wantIDs {
				if !hasSFTPPanelButton(s, id) {
					t.Fatalf("expected button %v to be recorded (buttonCount=%d)", id, s.buttonCount)
				}
			}
		})
	}
}
