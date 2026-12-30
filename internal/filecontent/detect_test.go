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

func TestDecodeDocumentLeavesUncertainAndInvalidGuessesToTheChooser(t *testing.T) {
	// Even a strong match in the sample cannot excuse malformed bytes after it.
	value := strings.Repeat("配置文件：请检查服务器地址和端口设置。\n", 2000)
	data, err := Encode(value, Format{Encoding: "GBK"}, testTextLimit)
	if err != nil {
		t.Fatal(err)
	}
	for _, input := range [][]byte{
		{0xd6, 0xd0, 0xce, 0xc4},        // Short, matches several encodings.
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
