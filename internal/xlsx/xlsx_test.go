package xlsx

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
)

func writeSheet(t *testing.T, sheet Sheet) []byte {
	t.Helper()
	data, err := Write(sheet)
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	return data
}

func TestWriteReadRoundTripKeepsValuesAndNames(t *testing.T) {
	sheet := Sheet{
		Name:   "主机",
		Header: []string{"分组", "名称", "地址", "端口", "备注"},
		Rows: [][]Cell{
			{TextCell("生产"), TextCell("数据库"), TextCell("db.example.test"), NumberCell(22122), TextCell("主库\n只读副本在下面")},
			{TextCell(""), TextCell(" 前后有空格 "), TextCell("10.0.0.1"), TextCell(""), TextCell("a & b < c > d \"e\" 'f'")},
			{TextCell(""), TextCell("=1+1"), TextCell("00123"), TextCell(""), TextCell("")},
		},
		WrapColumns: []int{4},
	}
	read, err := Read(writeSheet(t, sheet))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if read.Name != "主机" {
		t.Fatalf("sheet name = %q, want 主机", read.Name)
	}
	if len(read.Rows) != 1+len(sheet.Rows) {
		t.Fatalf("read %d rows, want %d", len(read.Rows), 1+len(sheet.Rows))
	}
	for rowIndex, row := range sheet.Rows {
		got := read.Rows[rowIndex+1]
		if got.Number != rowIndex+2 {
			t.Fatalf("row %d has number %d, want %d", rowIndex, got.Number, rowIndex+2)
		}
		for column, cell := range trimTrailingEmpty(row) {
			if cell.Text != got.Cells[column] {
				t.Fatalf("row %d column %d = %q, want %q", rowIndex, column, got.Cells[column], cell.Text)
			}
		}
	}
	for column, header := range sheet.Header {
		if got := read.Rows[0].Cells[column]; got != header {
			t.Fatalf("header %d = %q, want %q", column, got, header)
		}
	}
}

// trimTrailingEmpty is what a written row reads back as: the cells after the
// last value are not written, and the reader drops them too.
func trimTrailingEmpty(row []Cell) []Cell {
	last := len(row)
	for last > 0 && row[last-1].Text == "" {
		last--
	}
	return row[:last]
}

// The header and every value share one width per column, and a full-width
// character takes two of its units, so a Chinese label gives a wider column
// than the same number of Latin letters.
func TestWriteSizesColumnsToTheirWidestValue(t *testing.T) {
	widthOf := func(header string, value string) string {
		t.Helper()
		data := writeSheet(t, Sheet{Header: []string{header}, Rows: [][]Cell{{TextCell(value)}}})
		read, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		for _, file := range read.File {
			if file.Name != "xl/worksheets/sheet1.xml" {
				continue
			}
			contents := new(bytes.Buffer)
			reader, err := file.Open()
			if err != nil {
				t.Fatal(err)
			}
			defer reader.Close()
			if _, err := contents.ReadFrom(reader); err != nil {
				t.Fatal(err)
			}
			start := strings.Index(contents.String(), `<col min="1" max="1" width="`)
			if start < 0 {
				t.Fatal("the sheet declares no column width")
			}
			rest := contents.String()[start+len(`<col min="1" max="1" width="`):]
			return rest[:strings.IndexByte(rest, '"')]
		}
		t.Fatal("the workbook holds no sheet")
		return ""
	}
	latin := widthOf("abc", "abc")
	chinese := widthOf("中文中文", "中文中文")
	if latin == chinese {
		t.Fatalf("a full-width name gives the same width %q as three letters", chinese)
	}
	if displayWidth("中文中文") <= displayWidth("abc") {
		t.Fatalf("displayWidth counts full-width characters as narrow")
	}
}

func TestWriteEscapesCharactersXMLCannotHold(t *testing.T) {
	const want = "a\x00b\x07c"
	sheet := Sheet{Header: []string{"名称"}, Rows: [][]Cell{{TextCell(want)}}}
	data := writeSheet(t, sheet)
	if shared := writtenPart(t, data, "xl/sharedStrings.xml"); !strings.Contains(shared, "a_x0000_b_x0007_c") {
		t.Fatalf("shared strings do not encode the control characters: %q", shared)
	}
	read, err := Read(data)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := read.Rows[1].Cells[0]; got != want {
		t.Fatalf("cell = %q, want %q", got, want)
	}
}

func TestWriteRefusesACellLongerThanExcelAllows(t *testing.T) {
	sheet := Sheet{Header: []string{"名称"}, Rows: [][]Cell{{TextCell(strings.Repeat("a", MaxCellRunes+1))}}}
	if _, err := Write(sheet); err == nil {
		t.Fatal("a cell longer than Excel allows was written")
	}
}

// A workbook saved by a spreadsheet program may store text inline, leave the
// optional references out, and keep a formula's last result; all of that reads.
func TestReadTakesWhatSpreadsheetProgramsWrite(t *testing.T) {
	sheet := `<?xml version="1.0" encoding="UTF-8"?>
<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main"><sheetData>
<row><c t="inlineStr"><is><t>Name</t></is></c><c t="inlineStr"><is><r><t>Po</t></r><r><t>rt</t></r></is></c></row>
<row r="3"><c t="inlineStr"><is><t>web</t></is></c><c><v>22</v></c></row>
<row r="5"><c r="B5" t="b"><v>1</v></c></row>
<row r="6"><c><f>1+1</f><v>2</v></c><c t="s"><v>0</v></c></row>
</sheetData></worksheet>`
	shared := `<?xml version="1.0" encoding="UTF-8"?>
<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="1" uniqueCount="1">
<si><r><t>Hello</t></r><r><t xml:space="preserve"> world</t></r><rPh sb="0" eb="1"><t>IGNORED</t></rPh></si></sst>`
	read, err := Read(workbookFixture(t, sheet, shared))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := []Row{
		{Number: 1, Cells: []string{"Name", "Port"}},
		{Number: 3, Cells: []string{"web", "22"}},
		{Number: 5, Cells: []string{"", "TRUE"}},
		{Number: 6, Cells: []string{"2", "Hello world"}},
	}
	if len(read.Rows) != len(want) {
		t.Fatalf("read %d rows, want %d: %+v", len(read.Rows), len(want), read.Rows)
	}
	for index, row := range want {
		got := read.Rows[index]
		if got.Number != row.Number || strings.Join(got.Cells, "|") != strings.Join(row.Cells, "|") {
			t.Fatalf("row %d = %+v, want %+v", index, got, row)
		}
	}
}

func TestReadDecodesSpreadsheetEscapesOnce(t *testing.T) {
	for _, test := range []struct {
		text string
		want string
	}{
		{"before_x000D_after", "before\rafter"},
		{"_x005F_x0041_", "_x0041_"},
		{"_x005f_x000D_", "_x000D_"},
		{"_x0041__x0042_", "AB"},
		{"_xD83D__xDE00_", "😀"},
		{"_x00&#52;1_", "A"},
		{"_xZZZZ_ _x123_ _x12345_", "_xZZZZ_ _x123_ _x12345_"},
	} {
		t.Run(test.text, func(t *testing.T) {
			sheet := `<worksheet><sheetData><row>
<c t="s"><v>0</v></c>
<c t="inlineStr"><is><t>` + test.text + `</t></is></c>
<c t="str"><f>"cached"</f><v>` + test.text + `</v></c>
</row></sheetData></worksheet>`
			shared := `<sst><si><t>` + test.text + `</t></si></sst>`
			read, err := Read(workbookFixture(t, sheet, shared))
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			if len(read.Rows) != 1 || len(read.Rows[0].Cells) != 3 {
				t.Fatalf("read rows = %+v, want one row with three cells", read.Rows)
			}
			for column, got := range read.Rows[0].Cells {
				if got != test.want {
					t.Errorf("column %d = %q, want %q", column, got, test.want)
				}
			}
		})
	}
}

func TestReadRefusesWhatIsNotAWorkbook(t *testing.T) {
	if _, err := Read([]byte("not a zip")); !errors.Is(err, ErrNotWorkbook) {
		t.Fatalf("Read of text = %v, want ErrNotWorkbook", err)
	}
	data := writeSheet(t, Sheet{Header: []string{"名称"}})
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(archive.File) == 0 {
		t.Fatal("the written workbook holds no parts")
	}
	// A workbook without its workbook part has no sheet to name.
	var parts []zipPart
	for _, file := range archive.File {
		if file.Name == "xl/workbook.xml" {
			continue
		}
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents := new(bytes.Buffer)
		if _, err := contents.ReadFrom(reader); err != nil {
			t.Fatal(err)
		}
		parts = append(parts, zipPart{file.Name, contents.String()})
	}
	broken, err := zipParts(parts)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Read(broken); !errors.Is(err, ErrNotWorkbook) {
		t.Fatalf("Read without a workbook part = %v, want ErrNotWorkbook", err)
	}
}

func TestReadRefusesAnInflatedPartLargerThanItAccepts(t *testing.T) {
	// A workbook whose string table inflates past the per-part limit is what a
	// zip bomb looks like: it compresses down to almost nothing.
	data := workbookFixture(t, `<worksheet/>`, "")
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var buffer bytes.Buffer
	packageWriter := zip.NewWriter(&buffer)
	for _, file := range archive.File {
		reader, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		contents := new(bytes.Buffer)
		if _, err := contents.ReadFrom(reader); err != nil {
			t.Fatal(err)
		}
		writer, err := packageWriter.Create(file.Name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := writer.Write(contents.Bytes()); err != nil {
			t.Fatal(err)
		}
	}
	writer, err := packageWriter.Create("xl/sharedStrings.xml")
	if err != nil {
		t.Fatal(err)
	}
	chunk := make([]byte, 1<<20)
	for written := 0; written <= maxEntryBytes; written += len(chunk) {
		if _, err := writer.Write(chunk); err != nil {
			t.Fatal(err)
		}
	}
	if err := packageWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(buffer.Bytes()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("Read of a bomb = %v, want ErrTooLarge", err)
	}
}

func workbookFixture(t *testing.T, sheet, shared string) []byte {
	t.Helper()
	parts := []zipPart{
		{"xl/workbook.xml", `<?xml version="1.0" encoding="UTF-8"?>
<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">
<sheets><sheet name="Sheet1" sheetId="1" r:id="rId1"/></sheets></workbook>`},
		{"xl/_rels/workbook.xml.rels", `<?xml version="1.0" encoding="UTF-8"?>
<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">
<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>
</Relationships>`},
		{"xl/worksheets/sheet1.xml", sheet},
	}
	if shared != "" {
		parts = append(parts, zipPart{"xl/sharedStrings.xml", shared})
	}
	data, err := zipParts(parts)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestWrittenTextThatLooksEscapedReadsBackUnchanged(t *testing.T) {
	want := []string{"_x0041_", "_x0041_x0042_", "a_x000D_b", "_x005F_", "_xyz_", "ab\x08cd", "ab\uffffcd", "_x0008_"}
	row := make([]Cell, len(want))
	for index, text := range want {
		row[index] = TextCell(text)
	}
	data, err := Write(Sheet{Name: "Sheet", Header: want, Rows: [][]Cell{row}})
	if err != nil {
		t.Fatal(err)
	}
	if shared := writtenPart(t, data, "xl/sharedStrings.xml"); !strings.Contains(shared, ">_x005F_x0041_<") {
		t.Fatalf("shared strings do not escape the underscore: %s", shared)
	}
	sheet, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	for _, got := range sheet.Rows {
		if !slices.Equal(got.Cells, want) {
			t.Fatalf("row %d = %q, want %q", got.Number, got.Cells, want)
		}
	}
}

func TestLegacyMottyWorkbookPreservesLiteralSharedStrings(t *testing.T) {
	const literal = "_x0041_"
	current := writeSheet(t, Sheet{Name: "Sheet", Header: []string{literal}})
	shared := strings.ReplaceAll(writtenPart(t, current, "xl/sharedStrings.xml"), "_x005F_"+literal[1:], literal)
	parts := []zipPart{
		{"[Content_Types].xml", contentTypesXML},
		{"_rels/.rels", rootRelsXML},
		{"xl/workbook.xml", strings.Replace(workbookXML("Sheet"), workbookFileVersionXML, "", 1)},
		{"xl/_rels/workbook.xml.rels", workbookRelsXML},
		{"xl/styles.xml", stylesXML},
		{"xl/sharedStrings.xml", shared},
		{"xl/worksheets/sheet1.xml", writtenPart(t, current, "xl/worksheets/sheet1.xml")},
	}
	data, err := zipParts(parts)
	if err != nil {
		t.Fatal(err)
	}
	sheet, err := Read(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(sheet.Rows) != 1 || !slices.Equal(sheet.Rows[0].Cells, []string{literal}) {
		t.Fatalf("legacy cells = %v, want %q", sheet.Rows, literal)
	}
}

func writtenPart(t *testing.T, data []byte, name string) string {
	t.Helper()
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	part, err := archive.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer part.Close()
	content, err := io.ReadAll(part)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}
