package workbench

import (
	"os"
	"strings"
	"testing"
	"time"

	"motty/internal/sftpclient"
)

func regularEntry(name string, size int64, mod time.Time) sftpclient.Entry {
	return sftpclient.Entry{Name: name, Size: size, Mode: 0o644, ModTime: mod}
}

func mustFilterQuery(t *testing.T, raw string) sftpFilterQuery {
	t.Helper()
	q, err := parseSFTPFilterQuery(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return q
}

func TestSFTPFilterLegacyAndNameCompatibility(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	file := regularEntry("README.md", 1, now)
	if !mustFilterQuery(t, "").match(file, "README.md", now) {
		t.Fatal("empty query must match")
	}
	legacy := mustFilterQuery(t, "  Readme  ")
	if legacy.advanced() {
		t.Fatal("plain name query became advanced")
	}
	if legacy.match(file, "README.md", now) {
		t.Fatal("legacy query was trimmed before matching")
	}
	if !legacy.match(file, "x  readme  y", now) {
		t.Fatal("legacy query did not match its literal case-insensitive substring")
	}
	if legacy.nameHighlight() != "  Readme  " || legacy.render() != "  Readme  " {
		t.Fatalf("legacy query changed: highlight=%q render=%q", legacy.nameHighlight(), legacy.render())
	}

	named := mustFilterQuery(t, "  发布   报告   type:document  报告 ")
	if named.nameHighlight() != "发布 报告 报告" {
		t.Fatalf("advanced name phrase = %q", named.nameHighlight())
	}
	if !named.match(file, "2026 发布 报告 报告.docx", now) || named.match(file, "发布报告.docx", now) {
		t.Fatal("advanced name phrase is not a whitespace-collapsed substring")
	}

	unknown := mustFilterQuery(t, "foo:bar kind:file")
	if unknown.advanced() == false || unknown.nameHighlight() != "foo:bar" {
		t.Fatalf("unknown key was not kept as a name: %+v", unknown)
	}
	if !unknown.match(file, "notes foo:bar.txt", now) || unknown.match(file, "notes.txt", now) {
		t.Fatal("unknown key name text did not match")
	}
	if q := mustFilterQuery(t, "report.tar.gz"); q.advanced() || !q.match(file, "REPORT.TAR.GZ", now) {
		t.Fatal("plain dotted query stopped being a name")
	}
	if q := mustFilterQuery(t, "SIZE:>=1B"); !q.advanced() || q.nameHighlight() != "" {
		t.Fatalf("keys are not ASCII case-insensitive: %+v", q)
	}

	for _, test := range []struct{ raw, token string }{
		{"size:", "size:"}, {"ext:", "ext:"}, {"kind:", "kind:"}, {"type:", "type:"},
		{"age:", "age:"}, {"mtime:", "mtime:"}, {"size: >1MB", "size:"}, {"report ext: .log", "ext:"},
	} {
		if _, err := parseSFTPFilterQuery(test.raw); err == nil || err.Kind != sftpFilterErrMissingValue || err.Token != test.token {
			t.Fatalf("parse %q error = %+v, want missing value for %q", test.raw, err, test.token)
		}
	}
}

func TestSFTPFilterKindsByRawMode(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	dir := sftpclient.Entry{Name: "docs", Mode: os.ModeDir | 0o755, ModTime: now}
	linkDir := sftpclient.Entry{Name: "latest", Mode: os.ModeSymlink | 0o777, LinkDir: true, LinkTarget: "docs", ModTime: now}
	linkFile := sftpclient.Entry{Name: "readme", Mode: os.ModeSymlink | 0o777, LinkTarget: "README.md", ModTime: now}
	file := regularEntry("main.go", 10, now)
	device := sftpclient.Entry{Name: "tty", Mode: os.ModeDevice | 0o600, ModTime: now}
	for _, test := range []struct {
		raw  string
		want map[string]bool
	}{
		{"kind:folder", map[string]bool{"docs": true}},
		{"kind:link", map[string]bool{"latest": true, "readme": true}},
		{"kind:file", map[string]bool{"main.go": true, "tty": true}},
		{"kind:file,link", map[string]bool{"latest": true, "readme": true, "main.go": true, "tty": true}},
		{"kind:folder kind:link", map[string]bool{"latest": true, "readme": true, "docs": true}},
	} {
		q := mustFilterQuery(t, test.raw)
		for _, entry := range []sftpclient.Entry{dir, linkDir, linkFile, file, device} {
			if got := q.match(entry, entry.Name, now); got != test.want[entry.Name] {
				t.Errorf("%s on %s = %v, want %v", test.raw, entry.Name, got, test.want[entry.Name])
			}
		}
	}
}

func TestSFTPFilterTypesAndExtensions(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	for ext, want := range map[string]sftpFileCategory{
		"a.jpg": sftpCategoryImage, "a.png": sftpCategoryImage, "a.svg": sftpCategoryImage,
		"a.pdf": sftpCategoryDocument, "a.MD": sftpCategoryDocument, "a.log": sftpCategoryDocument,
		"a.csv": sftpCategorySpreadsheet, "a.xlsx": sftpCategorySpreadsheet,
		"a.ppt": sftpCategoryPresentation, "a.pptx": sftpCategoryPresentation,
		"a.zip": sftpCategoryArchive, "a.tar.gz": sftpCategoryArchive, "a.zst": sftpCategoryArchive,
		"a.mp3": sftpCategoryAudio, "a.ogg": sftpCategoryAudio,
		"a.mp4": sftpCategoryVideo, "a.mkv": sftpCategoryVideo,
		"a.go": sftpCategoryCode, "a.ts": sftpCategoryCode, "a.json": sftpCategoryCode, "a.d.ts": sftpCategoryCode,
		"a.key": sftpCategoryOther, "a.pdf.bak": sftpCategoryOther, "a.db": sftpCategoryOther, "a.exe": sftpCategoryOther,
		"README": sftpCategoryOther, ".gitignore": sftpCategoryOther, ".env": sftpCategoryCode,
	} {
		got, ok := classifySFTPFile(ext)
		if !ok || got != want {
			t.Errorf("classify %q = %v,%v want %v", ext, got, ok, want)
		}
	}
	for label, want := range map[string]string{"a.tar.gz": "gz", "A.LOG": "log", ".env": "env", ".gitignore": "gitignore", "README": "", "trailing.": ""} {
		if got := sftpFilterFileExtension(label); got != want {
			t.Errorf("extension of %q = %q, want %q", label, got, want)
		}
	}

	q := mustFilterQuery(t, "type:image,code")
	for _, test := range []struct {
		entry sftpclient.Entry
		label string
		want  bool
	}{
		{regularEntry("a.png", 1, now), "a.png", true},
		{regularEntry("a.GO", 1, now), "a.GO", true},
		{regularEntry("a.pdf", 1, now), "a.pdf", false},
		{sftpclient.Entry{Name: "fake.go", Mode: os.ModeDir | 0o755}, "fake.go", false},
		{sftpclient.Entry{Name: "link.go", Mode: os.ModeSymlink | 0o777}, "link.go", false},
		{sftpclient.Entry{Name: "dev.go", Mode: os.ModeDevice}, "dev.go", false},
	} {
		if got := q.match(test.entry, test.label, now); got != test.want {
			t.Errorf("type:image,code on %s = %v, want %v", test.label, got, test.want)
		}
	}
	other := mustFilterQuery(t, "type:other")
	for _, test := range []struct {
		entry sftpclient.Entry
		label string
		want  bool
	}{
		{regularEntry("README", 1, now), "README", true},
		{regularEntry("a.log.bak", 1, now), "a.log.bak", true},
		{regularEntry("a.log", 1, now), "a.log", false},
		{sftpclient.Entry{Name: "dir", Mode: os.ModeDir | 0o755}, "dir", false},
		{sftpclient.Entry{Name: "link", Mode: os.ModeSymlink | 0o777}, "link", false},
	} {
		if got := other.match(test.entry, test.label, now); got != test.want {
			t.Errorf("type:other on %s = %v, want %v", test.label, got, test.want)
		}
	}

	appLog := regularEntry("App.log", 1, now)
	backup := regularEntry("x.log.bak", 1, now)
	tarGz := regularEntry("a.tar.gz", 1, now)
	plainGz := regularEntry("b.GZ", 1, now)
	for _, test := range []struct {
		raw   string
		entry sftpclient.Entry
		want  bool
	}{
		{"ext:LOG,.log", appLog, true}, {"ext:log", backup, false}, {"ext:bak", backup, true},
		{"ext:gz", tarGz, true}, {"ext:tar.gz", tarGz, true}, {"ext:GZ", plainGz, true},
		{"ext:tar.gz", plainGz, false}, {"ext:log,.LOG", appLog, true},
	} {
		q := mustFilterQuery(t, test.raw)
		if got := q.match(test.entry, test.entry.Name, now); got != test.want {
			t.Errorf("%s on %s = %v, want %v", test.raw, test.entry.Name, got, test.want)
		}
	}
	if q := mustFilterQuery(t, "ext:log,.LOG,log"); strings.Join(q.exts, ",") != "log" {
		t.Fatalf("extensions were not normalized/deduplicated: %v", q.exts)
	}
	if q := mustFilterQuery(t, "ext:log"); q.match(sftpclient.Entry{Name: "d.log", Mode: os.ModeDir | 0o755}, "d.log", now) || q.match(sftpclient.Entry{Name: "l.log", Mode: os.ModeSymlink | 0o777}, "l.log", now) {
		t.Fatal("ext matched a non-regular entry")
	}
}

func TestSFTPFilterSize(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	file := func(size int64) sftpclient.Entry { return regularEntry("f.bin", size, now) }
	for _, test := range []struct {
		raw  string
		size int64
		want bool
	}{
		{"size:0", 0, true}, {"size:0", 1, false},
		{"size:10MB", 10485760, true}, {"size:10MB", 10485761, false},
		{"size:1024", 1024, true}, {"size:1.5KB", 1536, true}, {"size:1.5KiB", 1536, true},
		{"size:>=1MB size:<2MB", 1048576, true}, {"size:>=1MB size:<2MB", 2097151, true}, {"size:>=1MB size:<2MB", 2097152, false}, {"size:>=1MB size:<2MB", 1048575, false},
		{"size:1MB..100MB", 1048576, true}, {"size:1MB..100MB", 104857600, true}, {"size:1MB..100MB", 1048575, false}, {"size:1MB..100MB", 104857601, false},
		{"size:>2MB size:<=3MB", 2097152, false}, {"size:>2MB size:<=3MB", 2097153, true}, {"size:>2MB size:<=3MB", 3145728, true}, {"size:>2MB size:<=3MB", 3145729, false},
		{"size:1K", 1024, true}, {"size:1KB", 1024, true}, {"size:1M", 1048576, true}, {"size:1G", 1 << 30, true}, {"size:1GiB", 1 << 30, true}, {"size:1T", 1 << 40, true}, {"size:1TiB", 1 << 40, true},
		{"size:>0", 1, true}, {"size:>0", 0, false},
	} {
		q := mustFilterQuery(t, test.raw)
		if got := q.match(file(test.size), "f.bin", now); got != test.want {
			t.Errorf("%s on %d bytes = %v, want %v", test.raw, test.size, got, test.want)
		}
	}
	for _, raw := range []string{"size:1.2.3MB", "size:-1MB", "size:+1MB", "size:NaN", "size:Inf", "size:1e3", "size:1XB", "size:.5MB", "size:1.MB", "size:99999999999TB", "size:"} {
		if _, err := parseSFTPFilterQuery(raw); err == nil {
			t.Errorf("%s parsed successfully", raw)
		}
	}
	if _, err := parseSFTPFilterQuery("size:2MB..1MB"); err == nil || err.Kind != sftpFilterErrBadRange {
		t.Fatalf("reversed range error = %+v, want bad range", err)
	}
	size := mustFilterQuery(t, "size:>1B")
	for _, entry := range []sftpclient.Entry{
		{Name: "dir", Size: 1 << 30, Mode: os.ModeDir | 0o755, ModTime: now},
		{Name: "link", Size: 1 << 30, Mode: os.ModeSymlink | 0o777, ModTime: now},
		{Name: "dev", Size: 1 << 30, Mode: os.ModeDevice, ModTime: now},
	} {
		if size.match(entry, entry.Name, now) {
			t.Errorf("size matched non-regular %s", entry.Name)
		}
	}
}

func TestSFTPFilterAge(t *testing.T) {
	zone := time.FixedZone("test", 8*3600)
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, zone)
	at := func(age time.Duration) sftpclient.Entry {
		return regularEntry("f", 1, now.Add(-age))
	}
	for _, test := range []struct {
		raw  string
		age  time.Duration
		want bool
	}{
		{"age:<=24h", 24 * time.Hour, true}, {"age:<=24h", 24*time.Hour + time.Nanosecond, false}, {"age:<24h", 24 * time.Hour, false},
		{"age:<=7d", 7 * 24 * time.Hour, true}, {"age:<=168h", 7 * 24 * time.Hour, true}, {"age:<=1w", 7 * 24 * time.Hour, true},
		{"age:>30d", 30 * 24 * time.Hour, false}, {"age:>30d", 30*24*time.Hour + time.Nanosecond, true}, {"age:>=30d", 30 * 24 * time.Hour, true},
		{"age:>=7d age:<=30d", 7 * 24 * time.Hour, true}, {"age:>=7d age:<=30d", 31 * 24 * time.Hour, false}, {"age:>=7d age:<=30d", 6 * 24 * time.Hour, false},
		{"age:<1.5h", 90 * time.Minute, false}, {"age:<=90min", 90 * time.Minute, true}, {"age:<=2w", 14 * 24 * time.Hour, true}, {"age:<=3600s", time.Hour, true},
		{"age:<=1h", -time.Hour, true}, {"age:<1h", -time.Hour, true}, {"age:>1h", -time.Hour, false}, {"age:>=1h", -time.Hour, false},
	} {
		q := mustFilterQuery(t, test.raw)
		if got := q.match(at(test.age), "f", now); got != test.want {
			t.Errorf("%s at age %s = %v, want %v", test.raw, test.age, got, test.want)
		}
	}
	for _, raw := range []string{"age:0h", "age:-1h", "age:NaNh", "age:Inf d", "age:1x", "age:1", "age:h", "age:>", "age:<=999999999999999w"} {
		if _, err := parseSFTPFilterQuery(raw); err == nil || err.Kind != sftpFilterErrBadAge {
			t.Errorf("%s error = %+v, want bad age", raw, err)
		}
	}
	dir := sftpclient.Entry{Name: "dir", Mode: os.ModeDir | 0o755, ModTime: now.Add(-time.Hour)}
	if !mustFilterQuery(t, "age:<=2h").match(dir, "dir", now) {
		t.Error("age did not match a directory")
	}
	zero := sftpclient.Entry{Name: "zero", Mode: 0o644}
	for _, raw := range []string{"age:<=24h", "age:>1000000h", "mtime:2020-01-01"} {
		if mustFilterQuery(t, raw).match(zero, "zero", now) {
			t.Errorf("%s matched zero ModTime", raw)
		}
	}
}

func TestSFTPFilterAbsoluteDates(t *testing.T) {
	oldLocal := time.Local
	time.Local = time.FixedZone("test", 8*3600)
	defer func() { time.Local = oldLocal }()
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, time.Local) }
	at := func(t time.Time) sftpclient.Entry { return regularEntry("f", 1, t) }
	nextDay := func(t time.Time) time.Time { return t.AddDate(0, 0, 1) }
	d17 := day(2026, 12, 17)
	for _, test := range []struct {
		raw  string
		mt   time.Time
		want bool
	}{
		{"mtime:2026-12-17", d17, true}, {"mtime:2026-12-17", nextDay(d17).Add(-time.Nanosecond), true}, {"mtime:2026-12-17", nextDay(d17), false}, {"mtime:2026-12-17", d17.Add(-time.Nanosecond), false},
		{"mtime:>=2026-12-17", d17, true}, {"mtime:>=2026-12-17", d17.Add(-time.Nanosecond), false},
		{"mtime:>2026-12-17", d17, false}, {"mtime:>2026-12-17", nextDay(d17).Add(-time.Nanosecond), false}, {"mtime:>2026-12-17", nextDay(d17), true},
		{"mtime:<2026-12-17", d17.Add(-time.Nanosecond), true}, {"mtime:<2026-12-17", d17, false},
		{"mtime:<=2026-12-17", nextDay(d17).Add(-time.Nanosecond), true}, {"mtime:<=2026-12-17", nextDay(d17), false},
		{"mtime:2026-12-01..2026-12-17", day(2026, 12, 1), true}, {"mtime:2026-12-01..2026-12-17", nextDay(d17).Add(-time.Nanosecond), true}, {"mtime:2026-12-01..2026-12-17", day(2026, 12, 1).Add(-time.Nanosecond), false}, {"mtime:2026-12-01..2026-12-17", nextDay(d17), false},
		{"mtime:>=2026-12-01 mtime:<2026-12-17", day(2026, 12, 1), true}, {"mtime:>=2026-12-01 mtime:<2026-12-17", d17, false},
		{"mtime:2024-02-29", day(2024, 2, 29).Add(time.Hour), true},
		{"mtime:2026-02-28..2026-03-01", day(2026, 3, 1).Add(23 * time.Hour), true},
	} {
		if got := mustFilterQuery(t, test.raw).match(at(test.mt), "f", time.Now()); got != test.want {
			t.Errorf("%s at %s = %v, want %v", test.raw, test.mt, got, test.want)
		}
	}
	for _, raw := range []string{"mtime:2025-02-29", "mtime:2026-02-30", "mtime:2026-13-01", "mtime:2026-1-1", "mtime:today", "mtime:2026-12-17T00:00:00Z", "mtime:>="} {
		if _, err := parseSFTPFilterQuery(raw); err == nil || err.Kind != sftpFilterErrBadDate {
			t.Errorf("%s error = %+v, want bad date", raw, err)
		}
	}
	if _, err := parseSFTPFilterQuery("mtime:2026-12-17..2026-12-01"); err == nil || err.Kind != sftpFilterErrBadRange {
		t.Fatalf("reversed date range error = %+v", err)
	}
	dir := sftpclient.Entry{Name: "dir", Mode: os.ModeDir | 0o755, ModTime: d17.Add(time.Hour)}
	if !mustFilterQuery(t, "mtime:2026-12-17").match(dir, "dir", time.Now()) {
		t.Error("mtime did not match a directory")
	}
}

func TestSFTPFilterUnknownValuesAndCombination(t *testing.T) {
	for _, test := range []struct {
		raw  string
		kind sftpFilterErrorKind
	}{
		{"kind:dir", sftpFilterErrUnknownKind}, {"kind:file,", sftpFilterErrUnknownKind}, {"type:zip", sftpFilterErrUnknownType}, {"type:image,", sftpFilterErrUnknownType},
		{"ext:log,", sftpFilterErrBadExtension}, {"ext:.", sftpFilterErrBadExtension}, {"ext:..png", sftpFilterErrBadExtension}, {"ext:tar.", sftpFilterErrBadExtension},
		{"mtime:>=2026-12-01..2026-12-02", sftpFilterErrBadDate}, {"size:>", sftpFilterErrBadSize}, {"age:<=7d,", sftpFilterErrBadAge},
	} {
		_, err := parseSFTPFilterQuery("report " + test.raw)
		if err == nil || err.Kind != test.kind || err.Token != test.raw {
			t.Errorf("%q error = %+v, want kind %v token %q", test.raw, err, test.kind, test.raw)
		}
	}
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	q := mustFilterQuery(t, "报告 kind:file type:document ext:docx size:>=1MB age:<=7d")
	good := regularEntry("年度报告.DOCX", 2<<20, now.Add(-24*time.Hour))
	if !q.match(good, good.Name, now) {
		t.Fatal("entry satisfying every condition did not match")
	}
	for name, entry := range map[string]sftpclient.Entry{
		"name":     regularEntry("其他.DOCX", 2<<20, now.Add(-24*time.Hour)),
		"type":     regularEntry("年度报告.PDF", 2<<20, now.Add(-24*time.Hour)),
		"ext":      regularEntry("年度报告.docx.bak", 2<<20, now.Add(-24*time.Hour)),
		"size":     regularEntry("年度报告.DOCX", 1024, now.Add(-24*time.Hour)),
		"age":      regularEntry("年度报告.DOCX", 2<<20, now.Add(-8*24*time.Hour)),
		"kindLink": {Name: "年度报告.DOCX", Size: 2 << 20, Mode: os.ModeSymlink | 0o777, ModTime: now.Add(-24 * time.Hour)},
	} {
		if q.match(entry, entry.Name, now) {
			t.Errorf("entry failing %s matched", name)
		}
	}
	if mustFilterQuery(t, "foo:bar").advanced() {
		t.Fatal("unknown key alone was advanced")
	}
}

func TestSFTPFilterRenderRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC)
	raw := "报告 kind:file,link type:image,document ext:LOG,.tar.gz size:>=1MB age:<=7d mtime:2026-12-17"
	q := mustFilterQuery(t, raw)
	rendered := q.render()
	if strings.Contains(rendered, "  ") || strings.Contains(rendered, ".LOG") || !strings.HasPrefix(rendered, "报告 kind:file,link type:image,document ext:log,tar.gz size:>=1MB age:<=7d mtime:2026-12-17") {
		t.Fatalf("canonical render = %q", rendered)
	}
	q2 := mustFilterQuery(t, rendered)
	if q2.render() != rendered {
		t.Fatalf("render is not stable: %q -> %q", rendered, q2.render())
	}
	for _, entry := range []sftpclient.Entry{
		regularEntry("报告.tar.gz", 2<<20, now.Add(-time.Hour)),
		regularEntry("报告.LOG", 1<<20, now.Add(-7*24*time.Hour)),
		regularEntry("其他.log", 1<<20, now),
		regularEntry("报告.png", 2<<20, now.Add(-8*24*time.Hour)),
	} {
		if q.match(entry, entry.Name, now) != q2.match(entry, entry.Name, now) {
			t.Errorf("round trip changed match for %s", entry.Name)
		}
	}
	rangeQuery := mustFilterQuery(t, "size:1MB..100MB")
	rangeRender := rangeQuery.render()
	if !strings.Contains(rangeRender, "size:>=1MB") || !strings.Contains(rangeRender, "size:<=100MB") {
		t.Fatalf("range render = %q", rangeRender)
	}
	again := mustFilterQuery(t, rangeRender)
	for _, size := range []int64{1<<20 - 1, 1 << 20, 100 << 20, 100<<20 + 1} {
		entry := regularEntry("f", size, now)
		if rangeQuery.match(entry, "f", now) != again.match(entry, "f", now) {
			t.Errorf("range round trip changed match at %d", size)
		}
	}
}
