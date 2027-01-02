package filecontent

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

func TestDecodeDocumentDetectsLegacyTextAndPreservesItsBytes(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
	}{
		{"GBK", "配置文件\n服务器地址和端口设置\n请检查系统日志并重新启动服务。\n"},
		{"GB18030", "配置文件\n服务器地址和端口设置\n请检查系统日志并重新启动服务。😀\n"},
		{"Big5", "這是一份繁體中文設定檔，請檢查系統日誌並重新啟動服務。伺服器位址以及連接埠。"},
		{"Shift_JIS", "これは日本語の設定ファイルです。サーバーのアドレスとポート番号を設定してください。"},
		{"Windows-1252", "Ce fichier contient les paramètres de connexion. Vérifiez l’adresse du serveur avant d’enregistrer."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			format := Format{Encoding: tc.name, LineEnding: "\r\n", Breaks: []string{"\r\n", "\n"}}
			data, err := Encode(tc.text, format, testTextLimit)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := DecodeDocument(data, "", testTextLimit)
			if err != nil || doc.Format.Encoding != tc.name || doc.Value != tc.text {
				t.Fatalf("automatic decode = %+v, %v", doc, err)
			}
			saved, err := Encode(doc.Value, doc.Format, testTextLimit)
			if err != nil || !bytes.Equal(saved, data) {
				t.Fatalf("save after automatic decode changed the original bytes: %x, %v", saved, err)
			}
		})
	}
}

// The detector scores short samples far below the confidence bar (several
// charsets often tie at its minimum score), but exactly one supported charset
// still decodes the whole file and round-trips its bytes. Those files must
// open automatically instead of asking for a manual choice (#4747).
func TestDecodeDocumentOpensShortLegacyTextWithoutManualChoice(t *testing.T) {
	for _, tc := range []struct {
		name string
		text string
	}{
		{"GBK", "中文\n"},
		{"GBK CRLF", "echo 部署\n"},
		{"KOI8-R", "Сервер запущен успешно.\n"},
		{"KOI8-R short", "Привет мир\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			encoding := strings.Fields(tc.name)[0]
			format := Format{Encoding: encoding, LineEnding: "\n", Breaks: []string{"\r\n", "\n"}}
			data, err := Encode(tc.text, format, testTextLimit)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := DecodeDocument(data, "", testTextLimit)
			if err != nil || doc.Format.Encoding != encoding || doc.Value != tc.text {
				t.Fatalf("automatic decode = %+v, %v", doc, err)
			}
			saved, err := Encode(doc.Value, doc.Format, testTextLimit)
			if err != nil || !bytes.Equal(saved, data) {
				t.Fatalf("save after automatic decode changed the original bytes: %x, %v", saved, err)
			}
		})
	}
}

// When the detector's top choice is a charset this package cannot decode, the
// ranked fallback must still consider the candidates below it instead of
// refusing the file.
func TestDecodeDocumentSkipsUnsupportedTopCandidateForARankedFallback(t *testing.T) {
	const text = "Сервер за\n"
	data, err := Encode(text, Format{Encoding: "KOI8-R"}, testTextLimit)
	if err != nil {
		t.Fatal(err)
	}
	// On this sample the detector ranks ISO-8859-7 first, which is not
	// supported, with KOI8-R a few points behind.
	doc, err := DecodeDocument(data, "", testTextLimit)
	if err != nil || doc.Format.Encoding != "KOI8-R" || doc.Value != text {
		t.Fatalf("automatic decode = %+v, %v", doc, err)
	}
}

// A confident win for a charset this package cannot decode still goes to the
// chooser: guessing a related charset would show different bytes as text.
func TestDecodeDocumentLeavesUnsupportedWinnersToTheChooser(t *testing.T) {
	data := []byte{0xd1, 0xf0, 0xe8, 0xe2, 0xe5, 0xf2, 0x20, 0xef, 0xf0, 0xe8, 0xe2, 0xe5, 0xf2} // "привет" in Windows-1251
	if _, err := DecodeDocument(data, "", testTextLimit); !errors.Is(err, ErrChooseEncoding) {
		t.Fatalf("unsupported confident winner: got %v, want manual choice", err)
	}
}

func TestDecodeDocumentLeavesUncertainAndInvalidGuessesToTheChooser(t *testing.T) {
	// Even a strong match in the sample cannot excuse malformed bytes after it.
	value := strings.Repeat("配置文件：请检查服务器地址和端口设置。\n", 2000)
	data, err := Encode(value, Format{Encoding: "GBK"}, testTextLimit)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{
		append(bytes.Clone(data), 0x81), // Dangling multibyte lead.
		append(bytes.Clone(data), 0x07), // Disallowed text control.
		append(bytes.Clone(data), 0, 0), // Embedded NUL, never legacy text.
	} {
		if _, err := DecodeDocument(input, "", testTextLimit); !errors.Is(err, ErrChooseEncoding) {
			t.Errorf("document ending in %x: got %v, want manual choice", input[len(input)-4:], err)
		}
	}
}

func TestDecodeDocumentGuessesWhenTheHostEncodingCannotDecodeTheFile(t *testing.T) {
	const value = "配置文件：请检查服务器地址和端口设置。\n服务器启动失败，请检查日志和配置文件。\n"
	data, err := Encode(value, Format{Encoding: "GBK"}, testTextLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decode(data, "UTF-8", testTextLimit); !errors.Is(err, ErrEncoding) {
		t.Fatalf("test fixture must fail with the host encoding, got %v", err)
	}
	decoded, err := DecodeDocument(data, "UTF-8", testTextLimit)
	if err != nil || decoded.Value != value || decoded.Format.Encoding != "GBK" {
		t.Fatalf("fallback = %+v, %v", decoded, err)
	}
}

func TestDecodeDocumentDetectsLegacyTextAfterALongASCIIStart(t *testing.T) {
	const comment = "配置文件：请检查服务器地址和端口设置。服务器启动失败，请检查日志。"
	for name, value := range map[string]string{
		"lines":             strings.Repeat("static const int value = 1;\n", 1500) + strings.Repeat("// "+comment+"\n", 5),
		"one long line":     strings.Repeat("value = 1; ", 4000) + "/* " + comment + comment + " */",
		"after a long line": strings.Repeat("x", 40000) + "// 中文\n" + strings.Repeat("// "+comment+"\n", 5),
		"few per page":      strings.Repeat(strings.Repeat("return compute(value, other);\n", 1200)+"// "+comment+"\n", 4),
	} {
		t.Run(name, func(t *testing.T) {
			data, err := Encode(value, Format{Encoding: "GBK"}, testTextLimit)
			if err != nil {
				t.Fatal(err)
			}
			doc, err := DecodeDocument(data, "", testTextLimit)
			if err != nil || doc.Format.Encoding != "GBK" || doc.Value != value {
				t.Fatalf("automatic decode = %s, %v; want the GBK text", doc.Format.Encoding, err)
			}
		})
	}
}

func TestDecodeDocumentKeepsASCIIContextForALegacySample(t *testing.T) {
	const context = "The application reads the configuration from the server and writes the result to the local file.\n"
	value := strings.Repeat(context, 25) + "Owner: O’Neil\n" + strings.Repeat(context, 400)
	data, err := Encode(value, Format{Encoding: "Windows-1252"}, testTextLimit)
	if err != nil {
		t.Fatal(err)
	}
	doc, err := DecodeDocument(data, "", testTextLimit)
	if err != nil || doc.Format.Encoding != "Windows-1252" || doc.Value != value {
		t.Fatalf("automatic decode = %s, %v; want the Windows-1252 text", doc.Format.Encoding, err)
	}
}
