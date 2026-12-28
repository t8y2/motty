package configformat

import (
	"errors"
	"testing"
)

func TestFormatXML(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{`<?xml version="1.0"?><r xmlns:x="urn:x"><!-- hi --><x:a n='1'/><b>a &amp; b</b></r>`,
			"<?xml version=\"1.0\"?>\n<r xmlns:x=\"urn:x\">\n  <!-- hi -->\n  <x:a n='1'/>\n  <b>a &amp; b</b>\n</r>\n"},
		{"<r><one/>\n\n<two/></r>", "<r>\n  <one/>\n\n  <two/>\n</r>\n"},
		{"<r>\r\n <p><b>one</b> two</p><n>  </n></r>", "<r>\n  <p><b>one</b> two</p>\n  <n>  </n>\n</r>\n"},
		{`<r><a xml:space="preserve"> <b/>  <c/> </a><d><![CDATA[ <x/> ]]></d></r>`,
			"<r>\n  <a xml:space=\"preserve\"> <b/>  <c/> </a>\n  <d><![CDATA[ <x/> ]]></d>\n</r>\n"},
	} {
		got, err := Format(DetectKind("xml"), tc.source, 2)
		if err != nil || got != tc.want {
			t.Fatalf("format %q = %q, %v, want %q", tc.source, got, err, tc.want)
		}
		if again, err := Format(DetectKind("xml"), got, 2); err != nil || again != got {
			t.Fatalf("formatting twice = %q, %v", again, err)
		}
	}
}

func TestFormatXMLReportsInvalidDocument(t *testing.T) {
	for _, source := range []string{"<r>\n<x></r>", "<a/><b/>", "text<r/>", "<r/>tail", "<!-- missing root -->"} {
		_, err := Format(DetectKind("xml"), source, 2)
		var syntax *FormatError
		if !errors.As(err, &syntax) || syntax.Line < 1 || syntax.Column < 1 {
			t.Errorf("%q: want a located format error, got %v", source, err)
		}
	}
}

func TestFormatXMLAcceptsDecodedNonUTF8Declaration(t *testing.T) {
	for _, encoding := range []string{"ISO-8859-1", "GBK", "UTF-16"} {
		declaration := `<?xml version="1.0" encoding="` + encoding + `"?>`
		src := declaration + `<root><item>café 中文</item></root>`
		want := declaration + "\n<root>\n  <item>café 中文</item>\n</root>\n"
		got, err := Format(DetectKind("xml"), src, 2)
		if err != nil || got != want {
			t.Fatalf("Format(%s) = %q, %v, want %q", encoding, got, err, want)
		}
	}
}
