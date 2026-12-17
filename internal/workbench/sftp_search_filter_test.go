package workbench

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"motty/internal/i18n"
)

func TestSFTPFilterSearchMatchesAttributesAndStreams(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	item := func(dir, name, label string, mode os.FileMode, size int64, mod time.Time) sftpSearchItem {
		return sftpSearchItem{dir: dir, name: name, label: label, mode: mode, size: size, modTime: mod}
	}
	docOld := item("docs", "报告.DOCX", "报告.DOCX", 0o644, 2<<20, now.Add(-48*time.Hour))
	zeroDoc := item("docs", "zero.docx", "", 0o644, 2<<20, time.Time{})
	logNew := item("logs", "app.log", "app.log", 0o644, 10, now.Add(-time.Hour))
	directory := item("docs", "docs", "docs", os.ModeDir|0o755, 5<<20, now.Add(-72*time.Hour))
	readme := item("", "README", "README", 0o644, 5, time.Time{})
	linkDir := item("docs", "alias.docx", "alias.docx", os.ModeSymlink|0o777, 2<<20, now.Add(-72*time.Hour))
	items := []sftpSearchItem{docOld, zeroDoc, logNew, directory, readme, linkDir}

	search := &sftpSearch{}
	search.matchAt("type:document size:>=1MB", now)
	search.add(items)
	if search.parseErr != nil || search.matched != 2 || len(search.rows) != 2 {
		t.Fatalf("type+size matched=%d rows=%d err=%v", search.matched, len(search.rows), search.parseErr)
	}
	if search.rows[0].filenameLabel() != "报告.DOCX" || search.rows[0].entry.Size != 2<<20 || !search.rows[0].entry.ModTime.Equal(docOld.modTime) || search.rows[0].where != "docs" || search.rows[0].entry.Name != "报告.DOCX" {
		t.Fatalf("result row lost metadata or origin: %+v", search.rows[0])
	}
	if search.rows[1].filenameLabel() != "zero.docx" {
		t.Fatalf("second result = %q", search.rows[1].filenameLabel())
	}

	search.matchAt("age:<=24h", now)
	if search.matched != 1 || len(search.rows) != 1 || search.rows[0].filenameLabel() != "app.log" {
		t.Fatalf("age search matched=%d rows=%v", search.matched, rowLabelsForFilterTest(search.rows))
	}
	search.matchAt("报告 type:document mtime:2026-12-17", now)
	if search.matched != 0 {
		t.Fatalf("date+name+type matched %d, want 0 without a same-day report", search.matched)
	}
	sameDay := item("reports", "年度报告.docx", "年度报告.docx", 0o644, 2<<20, time.Date(2026, 12, 17, 8, 0, 0, 0, time.UTC))
	search.add([]sftpSearchItem{sameDay})
	if search.matched != 1 || len(search.rows) != 1 || search.rows[0].where != "reports" {
		t.Fatalf("name+type+date matched=%d rows=%+v", search.matched, search.rows)
	}
	row := search.rows[0]
	if row.matchStart == 0 || row.matchEnd <= row.matchStart || row.filenameLabel()[row.matchStart:row.matchEnd] != "报告" {
		t.Fatalf("highlight = %d..%d in %q", row.matchStart, row.matchEnd, row.filenameLabel())
	}

	// A later Walk batch is judged against the now fixed by matchAt, not the
	// wall clock when the batch arrives.
	fixed := time.Date(2020, 1, 2, 12, 0, 0, 0, time.UTC)
	streaming := &sftpSearch{}
	streaming.matchAt("age:<=24h", fixed)
	streaming.add([]sftpSearchItem{
		{name: "first.log", label: "first.log", mode: 0o644, modTime: fixed.Add(-time.Hour)},
		{name: "boundary.log", label: "boundary.log", mode: 0o644, modTime: fixed.Add(-24 * time.Hour)},
		{name: "too-old.log", label: "too-old.log", mode: 0o644, modTime: fixed.Add(-24*time.Hour - time.Nanosecond)},
	})
	if streaming.matched != 2 || len(streaming.rows) != 2 || streaming.rows[0].filenameLabel() != "first.log" || streaming.rows[1].filenameLabel() != "boundary.log" {
		t.Fatalf("streaming matched=%d rows=%v", streaming.matched, rowLabelsForFilterTest(streaming.rows))
	}

	truncated := &sftpSearch{}
	truncated.matchAt("kind:file", now)
	many := make([]sftpSearchItem, maxSearchResults+2)
	for i := range many {
		name := fmt.Sprintf("f%05d.txt", i)
		many[i] = sftpSearchItem{name: name, label: name, mode: 0o644}
	}
	truncated.add(many)
	if truncated.matched != maxSearchResults+2 || len(truncated.rows) != maxSearchResults {
		t.Fatalf("truncation matched=%d rows=%d, want %d/%d", truncated.matched, len(truncated.rows), maxSearchResults+2, maxSearchResults)
	}
}

func rowLabelsForFilterTest(rows []sftpRow) []string {
	labels := make([]string, len(rows))
	for i := range rows {
		labels[i] = rows[i].filenameLabel()
	}
	return labels
}

func TestSFTPFilterSearchRejectsInvalidSyntaxAndKeepsCache(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	search := &sftpSearch{root: "/remote", running: true}
	search.matchAt("size:>", now)
	search.add([]sftpSearchItem{
		{dir: "a", name: "big.bin", label: "big.bin", mode: 0o644, size: 2 << 20},
		{dir: "a", name: "small.bin", label: "small.bin", mode: 0o644, size: 10},
	})
	if search.parseErr == nil || search.parseErr.Kind != sftpFilterErrBadSize || search.parseErr.Token != "size:>" {
		t.Fatalf("parseErr = %+v", search.parseErr)
	}
	if len(search.rows) != 0 || search.matched != 0 {
		t.Fatalf("invalid query produced rows=%d matched=%d", len(search.rows), search.matched)
	}
	if len(search.items) != 2 {
		t.Fatalf("invalid query dropped cached items: %d", len(search.items))
	}

	view := &sftpView{}
	folder := &view.sftpFolder
	folder.deep = true
	folder.search = search
	folder.setFilter("size:>")
	state := &State{messages: i18n.EnglishMessages}
	state.refreshSFTPFilterStatus(view, folder)
	want := state.sftpFilterErrorMessage(search.parseErr)
	if want == "" || view.status != want {
		t.Fatalf("search status = %q, want error %q", view.status, want)
	}

	// Correcting the query reuses the cached items, including ones that arrived
	// while the syntax was invalid.
	search.add([]sftpSearchItem{{dir: "b", name: "huge.bin", label: "huge.bin", mode: 0o644, size: 4 << 20}})
	search.matchAt("size:>1MB", now)
	if search.parseErr != nil || len(search.items) != 3 || search.matched != 2 || len(search.rows) != 2 {
		t.Fatalf("corrected query err=%v items=%d matched=%d rows=%d", search.parseErr, len(search.items), search.matched, len(search.rows))
	}
	if !strings.HasPrefix(search.rows[0].where, "a") || !strings.HasPrefix(search.rows[1].where, "b") {
		t.Fatalf("results lost their folders: %+v", search.rows)
	}
}
