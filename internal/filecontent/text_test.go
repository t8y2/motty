package filecontent

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// testTextLimit is a bound the fixtures stay far below; the package has no
// ceiling of its own.
const testTextLimit = 1 << 20

func TestEncodingRoundTripPreservesBOMAndMixedLineEndings(t *testing.T) {
	for _, name := range Encodings {
		value := "中文測試\nsecond\nthird\n"
		if name == "Shift_JIS" || name == "EUC-JP" {
			value = "日本語\nsecond\nthird\n"
		}
		if name == "EUC-KR" {
			value = "한국어\nsecond\nthird\n"
		}
		if name == "KOI8-R" {
			value = "Русский\nsecond\nthird\n"
		}
		if name == "Windows-1252" || name == "ISO-8859-1" || name == "ISO-8859-15" {
			value = "café\nsecond\nthird\n"
		}
		for _, withBOM := range []bool{false, true} {
			if withBOM && len(bom(name)) == 0 {
				continue
			}
			format := Format{Encoding: name, BOM: withBOM, LineEnding: "\r\n", Breaks: []string{"\r\n", "\n", "\r"}}
			encoded, err := Encode(value, format, testTextLimit)
			if err != nil {
				t.Fatalf("%s BOM=%v: %v", name, withBOM, err)
			}
			decoded, err := Decode(encoded, name, testTextLimit)
			if err != nil {
				t.Fatalf("%s decode: %v", name, err)
			}
			if decoded.Value != value || decoded.Format.BOM != withBOM || decoded.Format.Encoding != name {
				t.Fatalf("%s: %+v", name, decoded)
			}
			again, err := Encode(decoded.Value, decoded.Format, testTextLimit)
			if err != nil || !bytes.Equal(again, encoded) {
				t.Fatalf("%s round trip changed bytes", name)
			}
			changed := strings.Replace(decoded.Value, "second", "edited", 1)
			saved, err := Encode(changed, decoded.Format, testTextLimit)
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := Decode(saved, name, testTextLimit)
			if err != nil || reopened.Value != changed {
				t.Fatalf("%s edited bytes do not round-trip", name)
			}
			if strings.Join(reopened.Format.Breaks, "|") != "\r\n|\n|\r" {
				t.Fatalf("%s changed mixed endings", name)
			}
		}
	}
}

func TestAutoEncodingRequiresExplicitLegacyChoice(t *testing.T) {
	data, err := Encode("中文\n", Format{Encoding: "GB18030", LineEnding: "\r\n"}, testTextLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Decode(data, "", testTextLimit); !errors.Is(err, ErrChooseEncoding) {
		t.Fatalf("legacy guessed silently: %v", err)
	}
	if doc, err := Decode(data, "GB18030", testTextLimit); err != nil || doc.Value != "中文\n" {
		t.Fatalf("explicit encoding: %+v %v", doc, err)
	}
	for _, name := range []string{"UTF-8", "UTF-16LE", "UTF-16BE", "UTF-32LE", "UTF-32BE"} {
		data, err := Encode("中文😀\n", Format{Encoding: name, BOM: true, LineEnding: "\n"}, testTextLimit)
		if err != nil {
			t.Fatal(err)
		}
		doc, err := Decode(data, "", testTextLimit)
		if err != nil || doc.Format.Encoding != name || doc.Value != "中文😀\n" {
			t.Fatalf("BOM %s: %+v %v", name, doc, err)
		}
	}
}

func TestEncodingRejectsInvalidAndUnrepresentableInput(t *testing.T) {
	for _, test := range []struct {
		data []byte
		name string
	}{{[]byte{0xff}, "UTF-8"}, {[]byte{0x00, 0xd8}, "UTF-16LE"}, {[]byte{0x81}, "GBK"}, {[]byte("a\x00b"), "UTF-8"}} {
		if _, err := Decode(test.data, test.name, testTextLimit); err == nil {
			t.Fatalf("accepted invalid bytes %x as %s", test.data, test.name)
		}
	}
	if _, err := Encode("emoji 😀", Format{Encoding: "GBK"}, testTextLimit); !errors.Is(err, ErrEncoding) {
		t.Fatalf("unrepresentable text accepted: %v", err)
	}
	const smallLimit = 16
	if _, err := Decode(bytes.Repeat([]byte{'a'}, smallLimit+1), "", smallLimit); !errors.Is(err, ErrTooLarge) {
		t.Fatal("decoded past the caller's limit")
	}
	if doc, err := Decode(bytes.Repeat([]byte{'a'}, smallLimit), "", smallLimit); err != nil || len(doc.Value) != smallLimit {
		t.Fatalf("refused text at the caller's limit: %v", err)
	}
	if _, err := Encode(strings.Repeat("a", smallLimit+1), Format{Encoding: "UTF-8"}, smallLimit); !errors.Is(err, ErrTooLarge) {
		t.Fatal("encoded past the caller's limit")
	}
	if data, err := Encode(strings.Repeat("a", smallLimit), Format{Encoding: "UTF-8"}, smallLimit); err != nil || len(data) != smallLimit {
		t.Fatalf("refused an encoded document at the caller's limit: %v", err)
	}
	if _, err := Decode([]byte("a"), "", 0); err == nil || errors.Is(err, ErrTooLarge) {
		t.Fatalf("an invalid limit was treated as a size refusal: %v", err)
	}
}

// Terminal logs keep SGR color sequences, so ESC is text; opening, editing and
// saving must preserve it byte for byte while other control characters still
// identify binary content.
func TestTerminalEscapeSequencesRoundTripAsText(t *testing.T) {
	data := []byte("PLAY [coin_monitor_ct] *********************************************************\n\n" +
		"TASK [渲染服务脚本] **************\n" +
		"\x1b[0;33mchanged: [172.30.129.223]\x1b[0m\n")
	doc, err := Decode(data, "", testTextLimit)
	if err != nil {
		t.Fatalf("decode ANSI log: %v", err)
	}
	if doc.Value != string(data) {
		t.Fatalf("decoded value = %q", doc.Value)
	}
	again, err := Encode(doc.Value, doc.Format, testTextLimit)
	if err != nil || !bytes.Equal(again, data) {
		t.Fatalf("unchanged save = %q, %v", again, err)
	}
	edited := strings.Replace(doc.Value, "changed", "ok", 1)
	saved, err := Encode(edited, doc.Format, testTextLimit)
	if err != nil || string(saved) != strings.Replace(string(data), "changed", "ok", 1) {
		t.Fatalf("edited save = %q, %v", saved, err)
	}
	for _, name := range []string{"UTF-16LE", "GBK"} {
		encoded, err := Encode(doc.Value, Format{Encoding: name, LineEnding: "\n"}, testTextLimit)
		if err != nil {
			t.Fatalf("%s encode: %v", name, err)
		}
		legacy, err := Decode(encoded, name, testTextLimit)
		if err != nil || legacy.Value != doc.Value {
			t.Fatalf("%s ANSI round trip = %q, %v", name, legacy.Value, err)
		}
	}
	for _, control := range []string{"a\x07b", "a\x08b", "a\x00b"} {
		if _, err := Decode([]byte(control), "UTF-8", testTextLimit); !errors.Is(err, ErrControlCharacter) {
			t.Errorf("Decode(%q) err = %v, want ErrControlCharacter", control, err)
		}
		if _, err := Encode(control, Format{Encoding: "UTF-8"}, testTextLimit); !errors.Is(err, ErrControlCharacter) {
			t.Errorf("Encode(%q) err = %v, want ErrControlCharacter", control, err)
		}
	}
}

func TestWindowsPasteKeepsOriginalLineEnding(t *testing.T) {
	data, err := Encode("a\r\nb\r\n", Format{Encoding: "UTF-8", LineEnding: "\n"}, testTextLimit)
	if err != nil || string(data) != "a\nb\n" {
		t.Fatalf("paste normalization: %q %v", data, err)
	}
}
