package workbench

import (
	"os"
	"testing"
	"time"

	"motty/internal/i18n"
	"motty/internal/sftpclient"
)

func newFilterTestState(t *testing.T, entries []sftpclient.Entry, local bool) (*State, *sftpView, *sftpFolder) {
	t.Helper()
	state := &State{messages: i18n.EnglishMessages}
	view := &sftpView{local: local}
	folder := &view.sftpFolder
	if local {
		folder = &view.lfolder
	}
	folder.path = t.TempDir()
	folder.allRows = prepareSFTPRows(nil, entries)
	view.sftpFolder.rows = append([]sftpRow(nil), view.sftpFolder.allRows...)
	view.lfolder.rows = append([]sftpRow(nil), view.lfolder.allRows...)
	return state, view, folder
}

func TestSFTPFilterAppliesAdvancedConditionsToLocalAndRemoteRows(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	entries := []sftpclient.Entry{
		{Name: "report.docx", Size: 2 << 20, Mode: 0o644, ModTime: now},
		{Name: "app.log", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "README", Size: 5, Mode: 0o644, ModTime: now},
		{Name: "docs", Size: 4096, Mode: os.ModeDir | 0o755, ModTime: now},
		{Name: "report-link.docx", Size: 2 << 20, Mode: os.ModeSymlink | 0o777, ModTime: now},
		{Name: ".hidden-report.docx", Size: 2 << 20, Mode: 0o644, ModTime: now},
	}
	for _, local := range []bool{false, true} {
		state, view, folder := newFilterTestState(t, entries, local)
		folder.setFilter("type:document size:>=1MB")
		state.applySFTPFilter(view, folder, false)
		if folder.filterErr != nil {
			t.Fatalf("local=%v error = %v", local, folder.filterErr)
		}
		if len(folder.rows) != 1 || folder.rows[0].filenameLabel() != "report.docx" {
			t.Fatalf("local=%v rows = %v, want only report.docx", local, sftpRowLabels(folder.rows))
		}
		folder.showHidden = true
		state.applySFTPFilter(view, folder, false)
		got := sftpRowLabels(folder.rows)
		seen := map[string]bool{}
		for _, label := range got {
			seen[label] = true
		}
		if len(got) != 2 || !seen["report.docx"] || !seen[".hidden-report.docx"] {
			t.Fatalf("local=%v rows with hidden shown = %v", local, got)
		}
	}
}

func sftpRowLabels(rows []sftpRow) []string {
	labels := make([]string, len(rows))
	for i := range rows {
		labels[i] = rows[i].filenameLabel()
	}
	return labels
}

func TestSFTPFilterAttributeOnlyClearsHighlightsAndInvalidShowsError(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.Local)
	entries := []sftpclient.Entry{
		{Name: "photo.PNG", Size: 10, Mode: 0o644, ModTime: now},
		{Name: "年度报告.DOCX", Size: 2 << 20, Mode: 0o644, ModTime: now},
		{Name: "report-final.pdf", Size: 2 << 20, Mode: 0o644, ModTime: now},
	}
	state, view, folder := newFilterTestState(t, entries, true)

	folder.setFilter("type:image")
	state.applySFTPFilter(view, folder, false)
	if len(folder.rows) != 1 || folder.rows[0].matchStart != 0 || folder.rows[0].matchEnd != 0 {
		t.Fatalf("attribute-only filter rows = %+v, want one without name highlight", folder.rows)
	}

	folder.setFilter("报告 type:document")
	state.applySFTPFilter(view, folder, false)
	if len(folder.rows) != 1 || folder.rows[0].filenameLabel() != "年度报告.DOCX" {
		t.Fatalf("name+type rows = %v", sftpRowLabels(folder.rows))
	}
	row := folder.rows[0]
	if row.matchStart == 0 || row.matchEnd <= row.matchStart || row.filenameLabel()[row.matchStart:row.matchEnd] != "报告" {
		t.Fatalf("highlight range = %d..%d in %q, want 报告", row.matchStart, row.matchEnd, row.filenameLabel())
	}

	folder.setFilter("report")
	state.applySFTPFilter(view, folder, false)
	if len(folder.rows) != 1 || folder.rows[0].matchStart != 0 || folder.rows[0].matchEnd != len("report") {
		t.Fatalf("legacy highlight rows = %+v", folder.rows)
	}

	folder.allRows[0].selected = true
	folder.allRows[0].cells[0] = sftpSelectionCell(true)
	folder.setFilter("size:>")
	state.applySFTPFilter(view, folder, false)
	if len(folder.rows) != 0 || folder.filterErr == nil || folder.filterErr.Token != "size:>" {
		t.Fatalf("invalid query rows=%v err=%+v", sftpRowLabels(folder.rows), folder.filterErr)
	}
	if folder.allRows[0].selected {
		t.Fatal("a row hidden by an invalid query stayed selected")
	}
	if want := state.sftpFilterErrorMessage(folder.filterErr); want == "" || view.status != want {
		t.Fatalf("status = %q, want error %q", view.status, want)
	}

	folder.deep = true
	state.applySFTPFilter(view, folder, false)
	if folder.search != nil {
		t.Fatal("an invalid query started a recursive search")
	}
	if view.status != state.sftpFilterErrorMessage(folder.filterErr) {
		t.Fatalf("recursive invalid status = %q", view.status)
	}
	folder.deep = false

	folder.setFilter("size:>=1MB")
	state.applySFTPFilter(view, folder, false)
	if folder.filterErr != nil || len(folder.rows) != 2 {
		t.Fatalf("corrected query err=%v rows=%v", folder.filterErr, sftpRowLabels(folder.rows))
	}
	folder.setFilter("")
	state.applySFTPFilter(view, folder, false)
	if folder.filterErr != nil || len(folder.rows) != 3 {
		t.Fatalf("cleared query err=%v rows=%v", folder.filterErr, sftpRowLabels(folder.rows))
	}
}
