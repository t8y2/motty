package workbench

import (
	"errors"
	"testing"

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
