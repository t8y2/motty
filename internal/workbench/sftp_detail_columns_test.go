package workbench

import (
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
	entries := []sftpclient.Entry{
		{Name: "a.txt", Size: 10, Mode: 0o644, ModTime: modified},
		{Name: "b.txt", Size: 1<<30 + (1 << 20), Mode: 0o777, ModTime: modified},
	}
	folder.setListingRows(prepareSFTPRows(nil, entries))
	folder.filterRows(folder.sortOrder, true, sftpFilterPlace{})

	var canvas gfx.Canvas
	canvas.SetMeasurer(func(text string, size, weight float32) float32 {
		switch {
		case text == "0000" || text == "0777" || text == "0644":
			return 20 // four digits
		case text == "1.5 GB" || text == "10 B":
			return 40 // the widest size in the listing
		case text == "2026/12/29 10:00":
			return 120 // the widest modified time
		case containsSortArrow(text):
			return 22 // the sortable header, narrower than every cell
		default:
			return 10
		}
	})
	prefs := state.sftpColumns
	state.measureSFTPColumnText(&canvas, prefs)
	fit := folder.fitColumns(&canvas, prefs, sftpModifiedLayout)
	columns := state.sftpPanelColumnMetrics(prefs, 900, sftpColumnNameGap, false, fit)

	want := func(content, header float32) float32 { return max(content+sftpColumnNameGap, header) }
	for _, check := range [...]struct {
		key     sftpColumnKey
		content float32
		name    string
	}{
		{sftpColumnPermissions, 20, "permissions"},
		{sftpColumnSize, 40, "size"},
		{sftpColumnModified, 120, "modified"},
	} {
		if header := state.sftpHeaderTexts[check.key].width; header > 22+sftpColumnHeaderInset {
			t.Fatalf("%s header measured %v, want the test's narrow header", check.name, header)
		}
		if got, want := columns[check.key], want(check.content, state.sftpHeaderTexts[check.key].width); got != want {
			t.Errorf("%s column = %v, want %v: the column does not fit its displayed text exactly", check.name, got, want)
		}
	}
	// The permissions column must not be held at the old 32px floor: four
	// digits and their gap measure 28 here.
	if columns[sftpColumnPermissions] >= sftpColumnMinPermissions {
		t.Fatalf("permissions column = %v, want the four-digit width below the old %v floor", columns[sftpColumnPermissions], sftpColumnMinPermissions)
	}
}

func containsSortArrow(text string) bool {
	for _, r := range text {
		if r == '↑' || r == '↓' {
			return true
		}
	}
	return false
}
