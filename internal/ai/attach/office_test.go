package attach

import (
	"archive/zip"
	"bytes"
	"testing"
)

func TestXLSXDecodesSpreadsheetEscapesOnce(t *testing.T) {
	var data bytes.Buffer
	archive := zip.NewWriter(&data)
	for _, part := range []struct{ name, text string }{
		{"xl/workbook.xml", `<workbook xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"><sheets><sheet name="Sheet1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<Relationships><Relationship Id="rId1" Target="worksheets/sheet1.xml"/></Relationships>`},
		{"xl/sharedStrings.xml", `<sst>
<si><t>before_x000D_after _x00<![CDATA[4]]>1_ _xD83D__xDE00_</t></si>
<si><t>_x005F_x0041_</t></si>
<si><r><t>_x00</t></r><r><t>41_</t></r></si>
<si><r><t>_x005F_</t></r><r><t>_x0041_</t></r></si>
</sst>`},
		{"xl/worksheets/sheet1.xml", `<worksheet><sheetData>
<row>
<c t="s"><v>0</v></c>
<c t="inlineStr"><is><t>before_x000D_after _x00<![CDATA[4]]>1_ _xD83D__xDE00_</t></is></c>
<c t="str"><f>"cached"</f><v>before_x000D_after _x00<![CDATA[4]]>1_ _xD83D__xDE00_</v></c>
</row>
<row>
<c t="s"><v>1</v></c>
<c t="inlineStr"><is><t>_x005F_x0041_</t></is></c>
<c t="str"><f>"cached"</f><v>_x005F_x0041_</v></c>
</row>
<row>
<c t="s"><v>2</v></c>
<c t="inlineStr"><is><r><t>_x00</t></r><r><t>41_</t></r></is></c>
</row>
<row>
<c t="s"><v>3</v></c>
<c t="inlineStr"><is><r><t>_x005F_</t></r><r><t>_x0041_</t></r></is></c>
</row>
</sheetData></worksheet>`},
	} {
		writer, err := archive.Create(part.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write([]byte(part.text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	file, err := Decode("escapes.xlsx", data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	want := "## Sheet: Sheet1\n" +
		"before after A 😀\tbefore after A 😀\tbefore after A 😀\n" +
		"_x0041_\t_x0041_\t_x0041_\n" +
		"_x0041_\t_x0041_\n" +
		"_A\t_A\n"
	if file.Text != want {
		t.Fatalf("text = %q, want %q", file.Text, want)
	}
}
