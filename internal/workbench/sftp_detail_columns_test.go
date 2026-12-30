package workbench

import (
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"

	"motty/internal/sftpclient"
)

// The detail columns track their displayed text (#4293): a permissions cell
// holds four octal digits, so its column is just those four digits plus the
// gap (or the sort header, when that is wider) instead of the old fixed
// floor, and Size and Modified take the widest text in the listing. A column
// that kept extra room would squeeze the name for nothing.
func TestSFTPDetailColumnsFitTheirDisplayedText(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.sftpColumns = restoreSFTPColumnPreferences("name,permissions,size,modified")
	view := &sftpView{}
	folder := view.active()
	modified := time.Date(2026, 12, 29, 10, 0, 0, 0, time.Local)
	short := sftpclient.Entry{Name: "a.txt", Size: 10, Mode: 0o644, ModTime: modified}
	wide := sftpclient.Entry{Name: "b.txt", Size: 1 << 30, Mode: 0o777, ModTime: modified.Add(time.Hour)}
	folder.setListingRows(prepareSFTPRows(nil, []sftpclient.Entry{short, wide}))
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})

	const (
		permissionWidth = 20
		sizeWidth       = 40
		modifiedWidth   = 120
	)
	// Model a proportional font in which the second row contains the widest
	// cell of each column and the permission sample is narrower than that cell.
	cellWidths := map[string]float32{
		"0000":                                           18,
		sftpPermissionText(short.Mode):                   18,
		sftpPermissionText(wide.Mode):                    permissionWidth,
		formatBytes(short.Size):                          30,
		formatBytes(wide.Size):                           sizeWidth,
		short.ModTime.Local().Format(sftpModifiedLayout): 90,
		wide.ModTime.Local().Format(sftpModifiedLayout):  modifiedWidth,
	}
	var canvas gfx.Canvas
	canvas.SetMeasurer(func(text string, size, weight float32) float32 {
		if width, ok := cellWidths[text]; ok {
			return width
		}
		if strings.ContainsAny(text, "↑↓") {
			return 22
		}
		return 10
	})
	prefs := state.sftpColumns
	state.measureSFTPColumnText(&canvas, prefs)
	fit := folder.fitColumns(&canvas, prefs, sftpModifiedLayout)
	columns := state.sftpPanelColumnMetrics(prefs, 900, sftpColumnNameGap, false, fit)

	for _, check := range [...]struct {
		key     sftpColumnKey
		content float32
		name    string
	}{
		{sftpColumnPermissions, permissionWidth, "permissions"},
		{sftpColumnSize, sizeWidth, "size"},
		{sftpColumnModified, modifiedWidth, "modified"},
	} {
		want := check.content + sftpColumnNameGap
		if header := state.sftpHeaderTexts[check.key].width; header >= want {
			t.Fatalf("%s header width %v leaves no room to test a cell width of %v", check.name, header, want)
		}
		if got := columns[check.key]; got != want {
			t.Errorf("%s column = %v, want %v: the column does not fit its displayed text exactly", check.name, got, want)
		}
	}
	// The permissions column must not be held at the old 32px floor: four
	// digits with this font and their gap fit below that minimum.
	if columns[sftpColumnPermissions] >= sftpColumnMinPermissions {
		t.Fatalf("permissions column = %v, want the four-digit width below the old %v floor", columns[sftpColumnPermissions], sftpColumnMinPermissions)
	}
}
