package workbench

import (
	"testing"

	"github.com/vivaui/viva/text"
	"motty/internal/filecontent"
	"motty/internal/i18n"
)

func newFormatDocument(value string, format filecontent.Format) *fileDocument {
	d := &fileDocument{ready: true, previewMB: 10, format: format, original: value}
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
