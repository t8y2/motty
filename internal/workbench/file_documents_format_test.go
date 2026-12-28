package workbench

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/text"
	"motty/internal/filecontent"
	"motty/internal/i18n"
)

func newFormatDocument(value string, format filecontent.Format) *fileDocument {
	d := &fileDocument{ready: true, previewMB: 10, format: cloneFileFormat(format), sourceFormat: cloneFileFormat(format), original: value}
	d.editor = *text.NewEditor(value)
	d.edit.options = text.CodeOptions{TabWidth: 4, AutoIndent: true}
	return d
}

func TestFileProblemMapsEncodingError(t *testing.T) {
	messages := i18n.For(i18n.English)
	d := &fileDocument{owner: &State{messages: messages}}
	if got := d.fileProblem(filecontent.ErrEncoding); got != messages.FileWindow.EncodingDecode {
		t.Errorf("fileProblem(ErrEncoding) = %q, want the localized decode message", got)
	}
	if got := d.fileProblem(filecontent.ErrControlCharacter); got != messages.FileWindow.ControlCharacters {
		t.Errorf("fileProblem(ErrControlCharacter) = %q, want the control character message", got)
	}
}

func TestChooseLineEndingConvertsBreaks(t *testing.T) {
	d := newFormatDocument("first\nsecond\n", filecontent.Format{
		Encoding: "UTF-8", LineEnding: "\n", Breaks: []string{"\n", "\n"},
	})
	if d.dirty() {
		t.Fatal("fresh document must not be dirty")
	}

	d.chooseLineEnding("\r\n")
	if d.format.LineEnding != "\r\n" {
		t.Errorf("line ending %q, want CRLF", d.format.LineEnding)
	}
	for i, b := range d.format.Breaks {
		if b != "\r\n" {
			t.Errorf("break %d is %q, want CRLF", i, b)
		}
	}
	if !d.dirty() {
		t.Error("changing the line ending must mark the document dirty")
	}

	data, err := filecontent.Encode(d.editor.String(), d.format, d.previewLimitBytes())
	if err != nil {
		t.Fatalf("encode after line ending change: %v", err)
	}
	if string(data) != "first\r\nsecond\r\n" {
		t.Errorf("encoded %q, want %q", data, "first\r\nsecond\r\n")
	}

	// Picking the ending the document already has uniformly changes nothing.
	d.chooseLineEnding("\r\n")
	if len(d.format.Breaks) != 2 {
		t.Errorf("re-picking the same ending rewrote breaks: %v", d.format.Breaks)
	}

	// New lines added after the switch follow the format's default.
	d.editor.Insert("\nthird")
	data, err = filecontent.Encode(d.editor.String(), d.format, d.previewLimitBytes())
	if err != nil {
		t.Fatalf("encode after edit: %v", err)
	}
	if string(data) != "first\r\nsecond\r\n\r\nthird" {
		t.Errorf("encoded %q, want %q", data, "first\r\nsecond\r\n\r\nthird")
	}

	// A busy or comparing document ignores the switch.
	d.chooseLineEnding("\n")
	if d.format.LineEnding != "\n" {
		t.Errorf("line ending %q, want LF after switch", d.format.LineEnding)
	}
	d.busy = true
	d.chooseLineEnding("\r\n")
	if d.format.LineEnding != "\n" {
		t.Error("busy document must ignore the line ending switch")
	}
}

func TestChooseEncodingDirtyConverts(t *testing.T) {
	d := newFormatDocument("echo 部署\n", filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})

	// Even a clean, decoded document converts: the text is never reinterpreted.
	d.chooseEncoding("GBK")
	if d.format.Encoding != "GBK" {
		t.Errorf("encoding %q, want GBK", d.format.Encoding)
	}
	if d.busy {
		t.Error("converting must not start a reinterpret read")
	}
	if !d.dirty() {
		t.Error("converting the encoding must mark the document dirty")
	}
	if d.editor.String() != "echo 部署\n" {
		t.Errorf("text changed to %q", d.editor.String())
	}

	d.editor.Insert("x") // text edit on top of the format change

	d.chooseEncoding("Big5")
	if d.format.Encoding != "Big5" {
		t.Errorf("encoding %q, want Big5", d.format.Encoding)
	}
	if d.busy {
		t.Error("dirty document must not start a reinterpret read either")
	}

	data, err := filecontent.Encode(d.editor.String(), d.format, d.previewLimitBytes())
	if err != nil {
		t.Fatalf("encode after conversion: %v", err)
	}
	decoded, err := filecontent.Decode(data, "Big5", d.previewLimitBytes())
	if err != nil {
		t.Fatalf("decode converted bytes: %v", err)
	}
	if decoded.Value != d.editor.String() {
		t.Errorf("round trip %q, want %q", decoded.Value, d.editor.String())
	}

	// Picking Automatic converts to UTF-8 without a BOM.
	d.chooseEncoding("")
	if d.format.Encoding != "UTF-8" || d.format.BOM {
		t.Errorf("automatic conversion gave %q BOM=%v, want UTF-8 without BOM", d.format.Encoding, d.format.BOM)
	}

	// An encoding without a byte order mark drops the BOM flag.
	d.format.BOM = true
	d.chooseEncoding("GBK")
	if d.format.BOM {
		t.Error("GBK has no BOM; the flag must be dropped")
	}
}

func TestChooseIndent(t *testing.T) {
	d := newFormatDocument("value\n", filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})

	d.chooseIndent("tab")
	if !d.edit.options.HardTabs {
		t.Error("chooseIndent(tab) must switch to hard tabs")
	}

	d.chooseIndent("2")
	if d.edit.options.HardTabs || d.edit.options.TabWidth != 2 {
		t.Errorf("chooseIndent(2) gave %+v", d.edit.options)
	}

	d.chooseIndent("bogus")
	if d.edit.options.HardTabs || d.edit.options.TabWidth != 2 {
		t.Errorf("invalid choice must be ignored, got %+v", d.edit.options)
	}

	d.chooseIndent("17")
	if d.edit.options.TabWidth != 2 {
		t.Errorf("out of range width must be ignored, got %+v", d.edit.options)
	}

	// Indentation is an editing setting: it never makes the document dirty.
	if d.dirty() {
		t.Error("changing indentation must not mark the document dirty")
	}

	d.busy = true
	d.chooseIndent("8")
	if d.edit.options.TabWidth != 2 {
		t.Error("busy document must ignore the indent switch")
	}
}

func TestChooseIndentConvertsText(t *testing.T) {
	source := "root:\n  a: 1\n    b: 2\n   aligned\n"
	d := newFormatDocument(source, filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})
	d.edit.options.TabWidth, d.edit.options.HardTabs = 2, false
	d.editor.SetCode(d.edit.options)

	// Two spaces per level becomes four; the odd alignment column stays.
	d.chooseIndent("4")
	want := "root:\n    a: 1\n        b: 2\n     aligned\n"
	if got := d.editor.String(); got != want {
		t.Fatalf("4-space conversion = %q, want %q", got, want)
	}
	if !d.dirty() {
		t.Error("converting indentation must mark the document dirty")
	}
	if d.formatDirty {
		t.Error("indentation conversion is a text edit, not a format change")
	}
	if !d.editor.Undo() || d.editor.String() != source {
		t.Fatal("one undo did not restore the original indentation")
	}

	// Tabs: each 4-space level becomes one tab.
	fresh := newFormatDocument(source, filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})
	fresh.edit.options.TabWidth, fresh.edit.options.HardTabs = 4, false
	fresh.editor.SetCode(fresh.edit.options)
	fresh.chooseIndent("tab")
	wantTabs := "root:\n  a: 1\n\tb: 2\n   aligned\n"
	// Two spaces at width 4 are below one level, so they stay; the four-space
	// level becomes one tab, and the odd alignment offset stays as spaces.
	if got := fresh.editor.String(); got != wantTabs {
		t.Fatalf("tab conversion = %q, want %q", got, wantTabs)
	}

	// Tabs back to four spaces restores the original columns.
	fresh.chooseIndent("4")
	if got := fresh.editor.String(); got != source {
		t.Fatalf("4-space conversion from tabs = %q, want %q", got, source)
	}
}

func TestMixedLineEndingState(t *testing.T) {
	d := newFormatDocument("a\nb\r\n", filecontent.Format{
		Encoding: "UTF-8", LineEnding: "\n", Breaks: []string{"\n", "\r\n"},
	})
	if got := d.lineEndingState(); got != "" {
		t.Fatalf("mixed state = %q, want empty", got)
	}

	// Leaving a mixed document's breaks alone keeps it clean, even after an
	// encoding round trip.
	d.chooseEncoding("GBK")
	d.chooseEncoding("UTF-8")
	if d.dirty() {
		t.Error("an encoding round trip must not dirty a mixed document left unchanged")
	}

	// Picking an ending unifies every break and marks the document dirty.
	d.chooseLineEnding("\n")
	if got := d.lineEndingState(); got != "\n" {
		t.Fatalf("state after unify = %q, want LF", got)
	}
	if !d.dirty() {
		t.Error("unifying mixed breaks must mark the document dirty")
	}
	data, err := filecontent.Encode(d.editor.String(), d.format, d.previewLimitBytes())
	if err != nil {
		t.Fatalf("encode unified text: %v", err)
	}
	if string(data) != "a\nb\n" {
		t.Errorf("encoded %q, want %q", data, "a\nb\n")
	}
}

func TestChooseEncodingLeavesSourceFormat(t *testing.T) {
	d := newFormatDocument("echo 部署\n", filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})
	d.chooseEncoding("GBK")
	if d.sourceFormat.Encoding != "UTF-8" {
		t.Errorf("source encoding %q, want UTF-8: the choice is for saving only", d.sourceFormat.Encoding)
	}
	if d.format.Encoding != "GBK" {
		t.Errorf("save encoding %q, want GBK", d.format.Encoding)
	}
}

func TestFormatChoicesRevertCleanly(t *testing.T) {
	format := filecontent.Format{
		Encoding: "UTF-8", BOM: true, LineEnding: "\n", Breaks: []string{"\n", "\n"},
	}
	d := newFormatDocument("first\nsecond\n", format)

	d.chooseEncoding("GBK")
	if d.format.BOM {
		t.Error("GBK has no BOM; the flag must be dropped")
	}
	if !d.dirty() {
		t.Fatal("converting the encoding must mark the document dirty")
	}

	// Picking the original encoding again restores its BOM and clears the
	// format change: nothing is left to save.
	d.chooseEncoding("UTF-8")
	if !d.format.BOM {
		t.Error("converting back to the source encoding must restore its BOM")
	}
	if d.dirty() {
		t.Error("returning to the source format must leave the document clean")
	}

	d.chooseLineEnding("\r\n")
	if !d.dirty() {
		t.Fatal("changing the line ending must mark the document dirty")
	}
	d.chooseLineEnding("\n")
	if d.dirty() {
		t.Error("returning to the source line ending must leave the document clean")
	}

	// A text edit keeps the document dirty whatever the format is.
	d.editor.Insert("x")
	d.chooseEncoding("GBK")
	d.chooseEncoding("UTF-8")
	if !d.dirty() {
		t.Error("text edit must keep the document dirty after format reverts")
	}
}

func TestReloadDecodesWithSourceEncoding(t *testing.T) {
	dir := testProfileDir(t)
	state := newTestState(t, Options{
		StatePath:      filepath.Join(dir, "state.json"),
		KnownHostsPath: filepath.Join(dir, "known_hosts"),
	})
	_, session := addConnectedTestSession(t, state, 302, "local", "127.0.0.1")
	view := &sftpView{local: true, localOnly: true}
	session.files = view

	file := filepath.Join(t.TempDir(), "notes.txt")
	if err := os.WriteFile(file, []byte("部署\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	state.openFileWindow(view, file, true)
	deadline := time.Now().Add(5 * time.Second)
	for len(state.documentTabs) == 0 && time.Now().Before(deadline) {
		state.pumpFileWindows()
		time.Sleep(5 * time.Millisecond)
	}
	if len(state.documentTabs) != 1 {
		t.Fatal("document did not open")
	}
	d := state.documentTabs[0]

	// The encoding pick is a save target; the bytes on disk are still UTF-8.
	d.chooseEncoding("GBK")
	if !d.formatDirty {
		t.Fatal("encoding choice did not mark the format dirty")
	}
	if !d.reload() {
		t.Fatal("reload did not start")
	}
	for d.busy && time.Now().Before(deadline) {
		state.pumpFileWindows()
		time.Sleep(5 * time.Millisecond)
	}
	if d.busy {
		t.Fatal("reload did not finish")
	}
	if !d.ready {
		t.Fatalf("reload left the document unreadable: %q", d.problem)
	}
	if d.editor.String() != "部署\n" {
		t.Errorf("reloaded text = %q, want the UTF-8 text intact", d.editor.String())
	}
	if d.format.Encoding != "UTF-8" || d.sourceFormat.Encoding != "UTF-8" {
		t.Errorf("after reload format %q source %q, want both UTF-8", d.format.Encoding, d.sourceFormat.Encoding)
	}
	if d.formatDirty || d.dirty() {
		t.Error("reload must clear the format change")
	}
}

func TestApplyDecodesSavedBytesWithPendingFormat(t *testing.T) {
	messages := i18n.For(i18n.English)
	d := newFormatDocument("echo 部署\n", filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})
	d.owner = &State{messages: messages}
	d.local = true
	d.chooseEncoding("GBK")
	d.pending = d.editor.String()
	d.pendingFormat = d.format

	data, err := filecontent.Encode(d.pending, d.pendingFormat, d.previewLimitBytes())
	if err != nil {
		t.Fatalf("encode saved bytes: %v", err)
	}
	d.busy = true
	d.apply(fileDocumentEvent{document: d, data: data, saved: true})

	if d.problem != "" {
		t.Fatalf("apply reported %q", d.problem)
	}
	if d.format.Encoding != "GBK" || d.sourceFormat.Encoding != "GBK" {
		t.Errorf("after save format %q source %q, want both GBK", d.format.Encoding, d.sourceFormat.Encoding)
	}
	if d.formatDirty || d.dirty() {
		t.Error("a successful save must leave the document clean")
	}
}

func TestUploadFormatFollowsPickedFormat(t *testing.T) {
	d := newFormatDocument("echo 部署\n", filecontent.Format{Encoding: "UTF-8", LineEnding: "\n"})
	d.comparison.format = filecontent.Format{Encoding: "GBK", LineEnding: "\r\n"}
	if got := d.uploadFormat(); got.Encoding != "GBK" || got.LineEnding != "\r\n" {
		t.Errorf("unchanged upload format = %+v, want the server copy's GBK/CRLF", got)
	}
	d.chooseEncoding("Big5")
	d.chooseLineEnding("\r\n")
	if got := d.uploadFormat(); got.Encoding != "Big5" || got.LineEnding != "\r\n" {
		t.Errorf("picked upload format = %+v, want Big5/CRLF", got)
	}
}
