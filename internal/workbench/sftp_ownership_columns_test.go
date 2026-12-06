package workbench

import (
	"os"
	"strings"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/sftpclient"
)

func TestSFTPOwnershipColumnsInFileLists(t *testing.T) {
	state, session, _, _ := openTestSFTP(t)
	entries := []sftpclient.Entry{
		{Name: "team", Mode: os.ModeDir | os.ModeSetgid | 0o750, HasOwner: true, UID: 0, GID: 55, Owner: "deploy", Group: "staff"},
		{Name: "build.log", Mode: 0o640, HasOwner: true, UID: 1012, GID: 220},
		{Name: "unknown", Mode: 0o600},
	}
	state.updateSFTPRows(session.files, entries)
	state.sftpColumns = restoreSFTPColumnPreferences("name,owner,group,permissions")
	m := state.messages.SFTPWindow
	check := func(t *testing.T, canvas *gfx.Canvas) {
		t.Helper()
		texts := make(map[string]bool)
		for _, text := range canvas.Texts() {
			texts[text.Value] = true
		}
		for _, want := range []string{m.PropertiesOwner, m.PropertiesGroup, m.PropertiesPermissions, "deploy", "staff", "1012", "220", "2750", "0640"} {
			if !texts[want] {
				t.Errorf("file list missing %q", want)
			}
		}
		if texts["0"] {
			t.Error("missing ownership shown as root")
		}
	}
	t.Run("sidebar", func(t *testing.T) {
		workspace := state.deck.ActiveWorkspace()
		context, _ := state.deck.Context(workspace)
		context.Width = 560
		if err := state.deck.SetContext(workspace, context); err != nil {
			t.Fatal(err)
		}
		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
		check(t, &canvas)
	})
	t.Run("file transfer", func(t *testing.T) {
		w := &sftpWindow{owner: state, session: *session, view: session.files}
		// The window paints the view's directory trees, which it aliases.
		w.directoryTree = &w.view.directoryTree
		var canvas gfx.Canvas
		w.paint(&canvas, gfx.Size{Width: 1200, Height: 600})
		check(t, &canvas)
	})
}

func TestSFTPOwnershipColumnPreferences(t *testing.T) {
	for _, name := range []string{"owner", "group", "permissions"} {
		key, ok := sftpColumnKeyFromName(name)
		if !ok {
			t.Fatalf("%s is not a configurable column", name)
		}
		for _, saved := range []string{"", "name,size", "name:1,modified:0,size:1"} {
			prefs := restoreSFTPColumnPreferences(saved)
			if prefs.enabled(key) {
				t.Fatalf("%q enabled %s on upgrade", saved, name)
			}
			prefs.setEnabled(key, true)
			restored := restoreSFTPColumnPreferences(prefs.String())
			if !restored.enabled(key) {
				t.Fatalf("%s preference was lost", name)
			}
		}
	}
}

func TestSFTPOwnershipColumnsSortThroughBothHeaders(t *testing.T) {
	for _, window := range []bool{false, true} {
		state, session, _, _ := openTestSFTP(t)
		view := session.files
		state.updateSFTPRows(view, []sftpclient.Entry{
			{Name: "a", HasOwner: true, UID: 100, Group: "builders", Mode: 0o700},
			{Name: "b", HasOwner: true, UID: 9, Group: "qa", Mode: 0o600},
			{Name: "c", HasOwner: true, UID: 12, Group: "admins", Mode: 0o666},
			{Name: "dir", Mode: os.ModeDir | 0o755},
		})
		state.sftpColumns = restoreSFTPColumnPreferences("name,owner,group,permissions")
		w := &sftpWindow{owner: state, session: *session, view: view}
		for _, tc := range []struct{ column, order string }{
			{"owner", "dir,b,c,a"}, {"group", "dir,c,a,b"}, {"permissions", "dir,b,c,a"},
		} {
			key, _ := sftpColumnKeyFromName(tc.column)
			if window {
				w.click(sftpWindowSortHits[1].At(int(key)))
			} else {
				state.Click(hitSFTPColumnList.At(int(key)))
			}
			names := make([]string, len(view.rows))
			for i, row := range view.rows {
				names[i] = row.entry.Name
			}
			if got := strings.Join(names, ","); got != tc.order {
				t.Fatalf("window=%v %s sort = %s, want %s", window, tc.column, got, tc.order)
			}
		}
	}
}

func TestSFTPResizesReorderedOwnershipColumns(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sftpColumns = restoreSFTPColumnPreferences("name,permissions,owner,modified")
	area := gfx.Rect{X: 10, Width: 690}
	widths := state.sftpColumnMetrics(area.Width, 0)
	x := area.X + widths[sftpColumnName] + widths[sftpColumnPermissions] + 16
	if !state.resizeSFTPColumns(1, x, area, 0) {
		t.Fatal("could not resize permissions column")
	}
	resized := state.sftpColumnMetrics(area.Width, 0)
	if resized[sftpColumnPermissions] != widths[sftpColumnPermissions]+16 || resized[sftpColumnOwner] != widths[sftpColumnOwner]-16 {
		t.Fatalf("reordered drag %v became %v", widths, resized)
	}
	state.sftpColumns = restoreSFTPColumnPreferences("name,size,modified,group,owner,permissions")
	narrow := state.sftpColumnMetrics(250, 8)
	total := state.sftpColumnTotalWidth(narrow, 8)
	if narrow[sftpColumnName] < sftpColumnMinName || total <= 250 {
		t.Fatalf("narrow columns should keep readable widths and overflow to horizontal scroll: %v (total=%v)", narrow, total)
	}
	for _, key := range []sftpColumnKey{sftpColumnSize, sftpColumnModified, sftpColumnGroup, sftpColumnOwner, sftpColumnPermissions} {
		if narrow[key] < sftpColumnMinimums[key] {
			t.Fatalf("narrow column %s was crushed below minimum: %v < %v", sftpColumnKeyName(key), narrow[key], sftpColumnMinimums[key])
		}
	}
}
