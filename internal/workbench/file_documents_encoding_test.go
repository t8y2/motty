package workbench

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"golang.org/x/text/encoding/simplifiedchinese"
	"motty/internal/filecontent"
)

func gbkBytes(t *testing.T, text string) []byte {
	t.Helper()
	data, err := simplifiedchinese.GBK.NewEncoder().String(text)
	if err != nil {
		t.Fatalf("encode %q as GBK: %v", text, err)
	}
	return []byte(data)
}

func TestFileEncodingForHost(t *testing.T) {
	for name, want := range map[string]string{
		"GBK":         "GBK",
		"GB18030":     "GB18030",
		"Big5":        "Big5",
		"Shift_JIS":   "Shift_JIS",
		"EUC-JP":      "EUC-JP",
		"EUC-KR":      "EUC-KR",
		"KOI8-R":      "KOI8-R",
		"ISO-8859-15": "ISO-8859-15",
		"GB2312":      "GBK",
		"UTF-8":       "",
		"":            "",
	} {
		if got := fileEncodingForHost(name); got != want {
			t.Errorf("fileEncodingForHost(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestDecodeFileEventAcceptsANSILog(t *testing.T) {
	data := []byte("\x1b[0;33mchanged: [172.30.129.223]\x1b[0m\n")
	d := &fileDocument{name: "陪伴券系统-monitor-ct.log", previewMB: 10}
	event := decodeFileEvent(d, data, nil)
	if event.err != nil {
		t.Fatalf("decodeFileEvent ANSI log failed: %v", event.err)
	}
	if event.decoded.Value != string(data) {
		t.Errorf("decoded %q, want %q", event.decoded.Value, data)
	}
	saved, err := filecontent.Encode(event.decoded.Value, event.decoded.Format, d.previewLimitBytes())
	if err != nil || string(saved) != string(data) {
		t.Fatalf("save ANSI log = %q, %v", saved, err)
	}
}

func TestDecodeFileEventUsesHostEncoding(t *testing.T) {
	data := gbkBytes(t, "echo 部署\r\n")

	d := &fileDocument{name: "deploy.sh", previewMB: 10, hostEncoding: "GBK"}
	event := decodeFileEvent(d, data, nil)
	if event.err != nil {
		t.Fatalf("decodeFileEvent with host GBK failed: %v", event.err)
	}
	if event.decoded.Value != "echo 部署\n" {
		t.Errorf("decoded %q, want %q", event.decoded.Value, "echo 部署\n")
	}
	if event.decoded.Format.Encoding != "GBK" {
		t.Errorf("format encoding %q, want GBK", event.decoded.Format.Encoding)
	}
	if event.decoded.Format.LineEnding != "\r\n" {
		t.Errorf("line ending %q, want CRLF", event.decoded.Format.LineEnding)
	}

	// Without a host encoding the same file still asks for a manual choice.
	d = &fileDocument{name: "deploy.sh", previewMB: 10}
	event = decodeFileEvent(d, data, nil)
	if !errors.Is(event.err, filecontent.ErrChooseEncoding) {
		t.Fatalf("decodeFileEvent without host encoding returned %v, want ErrChooseEncoding", event.err)
	}

	// A UTF-8 file on a GBK host stays UTF-8: automatic detection wins.
	utf8 := &fileDocument{name: "utf8.sh", previewMB: 10, hostEncoding: "GBK"}
	event = decodeFileEvent(utf8, []byte("echo 部署\n"), nil)
	if event.err != nil {
		t.Fatalf("decodeFileEvent of UTF-8 file failed: %v", event.err)
	}
	if event.decoded.Format.Encoding != "UTF-8" {
		t.Errorf("format encoding %q, want UTF-8", event.decoded.Format.Encoding)
	}

	// A BOM is authoritative even on a GBK host.
	bom := &fileDocument{name: "bom.sh", previewMB: 10, hostEncoding: "GBK"}
	event = decodeFileEvent(bom, append([]byte{0xef, 0xbb, 0xbf}, []byte("echo ok\n")...), nil)
	if event.err != nil {
		t.Fatalf("decodeFileEvent of BOM file failed: %v", event.err)
	}
	if event.decoded.Format.Encoding != "UTF-8" || !event.decoded.Format.BOM {
		t.Errorf("format %q BOM=%v, want UTF-8 with BOM", event.decoded.Format.Encoding, event.decoded.Format.BOM)
	}
}

func TestDocumentReopensOriginalBytesWithSelectedEncoding(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	raw := gbkBytes(t, "中文\n")
	doc := &fileDocument{owner: state, cacheKey: "local:legacy", name: "legacy.txt", local: true, raw: raw}
	wrong, err := filecontent.Decode(raw, "Windows-1252", doc.previewLimitBytes())
	if err != nil {
		t.Fatal(err)
	}
	doc.setText(wrong, nil)
	state.openDocumentInMainTab(doc)
	editor := openWorkbenchHeadless(t, state)
	m := state.messages.FileWindow

	if err := editor.ClickLabel(m.ReloadOptions); err != nil {
		t.Fatal(err)
	}
	if err := editor.ClickLabel(m.ReopenEncoding + "…"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	if !editor.HasText(m.ReopenEncoding) {
		t.Fatal("encoding correction did not open")
	}
	if err := editor.ClickLabel(m.Encoding); err != nil {
		t.Fatal(err)
	}
	if err := editor.Type("GBK"); err != nil {
		t.Fatal(err)
	}
	if err := editor.ClickLabel("GBK"); err != nil {
		t.Fatal(err)
	}
	if err := editor.ClickLabel(m.Reopen); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for doc.busy && time.Now().Before(deadline) {
		state.pumpFileWindows()
		time.Sleep(5 * time.Millisecond)
	}
	if doc.editor.String() != "中文\n" || doc.dirty() || doc.sourceFormat.Encoding != "GBK" {
		t.Errorf("reopen: text=%q dirty=%v original encoding=%q", doc.editor.String(), doc.dirty(), doc.sourceFormat.Encoding)
	}
	doc.convertEncoding("UTF-8")
	if doc.canReopenEncoding() {
		t.Error("reopening would discard an unsaved format change")
	}
}

// The web client has no content windows, so a remote file opens in a main-window
// document tab. A non-UTF-8 file there asks for its encoding instead of failing
// with the UTF-8-only inline editor's unsupported-encoding error (#4235).
func TestRemoteANSIFileOpensInWebDocumentTab(t *testing.T) {
	state, session, _, remote := openTestSFTP(t)
	view := session.files
	want := "中文\n" // Too few characters to distinguish the legacy encodings.
	data := gbkBytes(t, want)
	remote.mu.Lock()
	remote.entries[view.path] = append(remote.entries[view.path], workbenchFileInfo{
		name: "ansi.txt", size: int64(len(data)), mode: 0o644, when: time.Unix(1_700_000_300, 0),
	})
	remote.files[view.path+"/ansi.txt"] = data
	remote.mu.Unlock()

	state.Click(hitSFTPRefresh)
	waitSFTP(t, state, session, func(view *sftpView) bool { return !view.busy && len(view.rows) == 3 })
	clickSFTPRow(t, state, view, "ansi.txt")
	state.Click(hitSFTPOpenEntry)

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if len(state.documentTabs) == 1 && !state.documentTabs[0].busy {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(state.documentTabs) != 1 {
		t.Fatalf("document tabs = %d, status=%q error=%q", len(state.documentTabs), view.status.text, view.errorText)
	}
	doc := state.documentTabs[0]
	if doc.name != "ansi.txt" || !doc.inMainTab {
		t.Fatalf("opened document = %+v, want ansi.txt hosted in a main-window tab", doc)
	}
	if status := doc.footerStatus(); doc.ready || status != state.messages.FileWindow.ChooseEncoding {
		t.Fatalf("opened ANSI file: ready=%v status=%q problem=%q, want the encoding choice", doc.ready, status, doc.problem)
	}
	if strings.Contains(strings.ToLower(doc.problem), "utf-8") || strings.Contains(strings.ToLower(view.errorText), "utf-8") {
		t.Fatalf("ANSI file was rejected as non-UTF-8: problem=%q error=%q", doc.problem, view.errorText)
	}

	editor := openWorkbenchHeadless(t, state)
	if !editor.HasText("GBK") {
		t.Fatal("opening an undecoded file did not show the encoding choices")
	}
	if err := editor.Keys("Escape"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	if editor.HasText("GBK") || doc.ready || doc.canEditCode() {
		t.Fatal("dismissing the picker must leave the undecoded file read-only")
	}
	clickRectCenter(t, editor, findPaintedText(t, editor, state.messages.FileWindow.Encoding+":"))
	if err := editor.ClickLabel("GBK"); err != nil {
		t.Fatal(err)
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.pumpFileWindows()
		if doc.ready && !doc.busy {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !doc.ready || doc.problem != "" {
		t.Fatalf("choosing GBK: ready=%v problem=%q", doc.ready, doc.problem)
	}
	if got := doc.editor.String(); got != want {
		t.Errorf("decoded text = %q, want %q", got, want)
	}
	if doc.format.Encoding != "GBK" {
		t.Errorf("format encoding = %q, want GBK", doc.format.Encoding)
	}
}

// Both the caption and the field must open the same keyboard-accessible
// picker. For decoded files Automatic changes the save format, not the text.
func TestDocumentEncodingPicker(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	d := &fileDocument{owner: state, cacheKey: "local:file", name: "example.txt", local: true}
	const original = "中文\n"
	d.setText(filecontent.Text{Value: original, Format: filecontent.Format{Encoding: "GBK", LineEnding: "\n"}}, nil)
	state.openDocumentInMainTab(d)
	editor := openWorkbenchHeadless(t, state)
	if err := editor.Resize(720, 480); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}

	m := state.messages.FileWindow
	autoOption := func() gfx.ID {
		t.Helper()
		if err := editor.Type(m.Auto); err != nil {
			t.Fatal(err)
		}
		if err := editor.Rest(); err != nil {
			t.Fatal(err)
		}
		for _, hit := range editor.Snapshot().Hits {
			if hit.Role == gfx.RoleOption && hit.Label == m.Auto {
				return hit.ID
			}
		}
		t.Fatal("encoding picker did not offer Automatic")
		return gfx.ID{}
	}
	clickRectCenter(t, editor, findPaintedText(t, editor, m.Encoding+":"))
	id := autoOption()
	if err := editor.Keys("Escape"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	for _, hit := range editor.Snapshot().Hits {
		if hit.ID == id {
			t.Fatal("Escape left the encoding picker open")
		}
	}
	if d.dirty() {
		t.Fatalf("Escape: dirty=%v, text=%q", d.dirty(), d.editor.String())
	}
	clickRectCenter(t, editor, findPaintedText(t, editor, "GBK"))
	if autoOption() != id {
		t.Fatal("the encoding field and label opened different pickers")
	}
	if err := editor.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	if d.format.Encoding != "UTF-8" || d.sourceFormat.Encoding != "GBK" || d.editor.String() != original || !d.dirty() {
		t.Fatalf("Automatic: format=%q source=%q text=%q dirty=%t", d.format.Encoding, d.sourceFormat.Encoding, d.editor.String(), d.dirty())
	}
}

func TestDocumentEncodingPromptAfterReload(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	d := &fileDocument{owner: state, cacheKey: "local:file", name: "example.txt", local: true, previewMB: 10}
	d.raw = gbkBytes(t, "中文")
	d.setText(filecontent.Text{}, filecontent.ErrChooseEncoding)
	state.openDocumentInMainTab(d)
	editor := openWorkbenchHeadless(t, state)
	if err := editor.Keys("Escape"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	if editor.HasText("GBK") || d.canEditCode() {
		t.Fatal("Escape must leave the undecoded file read-only with the picker closed")
	}
	d.setText(filecontent.Text{}, filecontent.ErrChooseEncoding)
	if err := editor.Resize(720, 480); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	if !editor.HasText("GBK") {
		t.Fatal("an undecoded reload did not prompt for the encoding again")
	}
	if err := editor.Type("GBK"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Keys("Enter"); err != nil {
		t.Fatal(err)
	}
	if err := editor.Rest(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for d.busy && time.Now().Before(deadline) {
		state.pumpFileWindows()
		time.Sleep(5 * time.Millisecond)
	}
	if !d.ready || d.format.Encoding != "GBK" || d.editor.String() != "中文" {
		t.Fatalf("keyboard selection: ready=%v encoding=%q text=%q", d.ready, d.format.Encoding, d.editor.String())
	}
}
