// Package xlsx writes and reads the part of the Office Open XML spreadsheet
// format a list of rows needs: one sheet with a header row kept in view,
// columns fitted to their widest value, and cells that keep their text exactly
// as given.
//
// The writer emits a workbook Excel, Numbers and LibreOffice open. The reader
// takes the first sheet of a workbook those programs saved, whatever way they
// stored its values, so a round trip through Excel keeps what Motty wrote.
package xlsx

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/text/width"
)

// MaxCellRunes is the longest text one cell holds: Excel's own limit.
const MaxCellRunes = 32767

// MaxColumns is the widest sheet Excel writes.
const MaxColumns = 16384

// Column widths are in Excel's character unit, which is the width of one digit
// of the default font.
const (
	minColumnWidth  = 8
	maxColumnWidth  = 60
	maxWrappedWidth = 40
)

// Cell is one written value. Text is the value in both cases; Number writes it
// as a number, so a port column sorts and filters as numbers rather than as
// text. An empty Text writes no cell at all.
type Cell struct {
	Text   string
	Number bool
}

// TextCell is a cell holding text exactly as given.
func TextCell(text string) Cell { return Cell{Text: text} }

// NumberCell is a cell holding a non-negative integer.
func NumberCell(number int) Cell {
	if number < 0 {
		panic("xlsx: negative number cell")
	}
	return Cell{Text: strconv.Itoa(number), Number: true}
}

// Sheet is one worksheet: a header row, then rows of cells. WrapColumns names
// the 0-based columns whose text wraps instead of being cut at the column edge,
// for free-form values such as notes.
type Sheet struct {
	Name        string
	Header      []string
	Rows        [][]Cell
	WrapColumns []int
}

// Write returns the bytes of a workbook holding sheet. The header row is bold,
// frozen and carries a filter, and every column is as wide as its widest value
// needs, so the file opens ready to read and to fill in.
func Write(sheet Sheet) ([]byte, error) {
	columns := len(sheet.Header)
	for _, row := range sheet.Rows {
		columns = max(columns, len(row))
	}
	if columns > MaxColumns {
		return nil, fmt.Errorf("xlsx: %d columns is more than Excel's %d", columns, MaxColumns)
	}
	wrap := make(map[int]bool, len(sheet.WrapColumns))
	for _, column := range sheet.WrapColumns {
		if column < 0 || column >= columns {
			return nil, fmt.Errorf("xlsx: no column %d to wrap", column)
		}
		wrap[column] = true
	}

	header := make([]string, len(sheet.Header))
	for index, text := range sheet.Header {
		clean, err := cellText(text)
		if err != nil {
			return nil, err
		}
		header[index] = clean
	}
	rows := make([][]Cell, len(sheet.Rows))
	for index, row := range sheet.Rows {
		clean := make([]Cell, len(row))
		for cellIndex, cell := range row {
			if cell.Number {
				if !isNumberText(cell.Text) {
					return nil, fmt.Errorf("xlsx: %q is not a number", cell.Text)
				}
				clean[cellIndex] = cell
				continue
			}
			text, err := cellText(cell.Text)
			if err != nil {
				return nil, err
			}
			clean[cellIndex] = Cell{Text: text}
		}
		rows[index] = clean
	}

	widths := columnWidths(header, rows, columns, wrap)
	table := newStringTable()
	worksheet := worksheetXML(header, rows, widths, wrap, table)

	parts := []zipPart{
		{"[Content_Types].xml", contentTypesXML},
		{"_rels/.rels", rootRelsXML},
		{"xl/workbook.xml", workbookXML(sheetName(sheet.Name))},
		{"xl/_rels/workbook.xml.rels", workbookRelsXML},
		{"xl/styles.xml", stylesXML},
		{"xl/sharedStrings.xml", table.xml()},
		{"xl/worksheets/sheet1.xml", worksheet},
	}
	return zipParts(parts)
}

// cellText is the text a cell can hold: the characters Excel accepts, cut of
// nothing, and an error when the text is longer than a cell allows.
func cellText(text string) (string, error) {
	if utf8.RuneCountInString(text) > MaxCellRunes {
		return "", fmt.Errorf("xlsx: a cell holds at most %d characters", MaxCellRunes)
	}
	return text, nil
}

// sanitize drops characters XML 1.0 cannot carry in metadata such as sheet names.
func sanitize(text string) string {
	clean := true
	for _, r := range text {
		if !validXMLRune(r) {
			clean = false
			break
		}
	}
	if clean {
		return text
	}
	var builder strings.Builder
	builder.Grow(len(text))
	for _, r := range text {
		if validXMLRune(r) {
			builder.WriteRune(r)
		}
	}
	return builder.String()
}

func validXMLRune(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return true
	case r < 0x20:
		return false
	case r == 0xFFFE || r == 0xFFFF:
		return false
	}
	return true
}

// isNumberText reports whether text is a plain non-negative number, the only
// thing a number cell may hold.
func isNumberText(text string) bool {
	if text == "" {
		return false
	}
	for _, r := range text {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// columnWidths fits every column to its widest value: the header and every
// cell, measured in the width the interface font would take for that text. A
// wrapped column is kept narrower and wraps instead.
func columnWidths(header []string, rows [][]Cell, columns int, wrap map[int]bool) []int {
	widths := make([]int, columns)
	measure := func(column int, text string) {
		if column < columns {
			widths[column] = max(widths[column], displayWidth(text))
		}
	}
	for column, text := range header {
		measure(column, text)
	}
	for _, row := range rows {
		for column, cell := range row {
			measure(column, cell.Text)
		}
	}
	for column := range widths {
		width := widths[column] + 2
		if wrap[column] {
			width = min(width, maxWrappedWidth)
		}
		widths[column] = min(max(width, minColumnWidth), maxColumnWidth)
	}
	return widths
}

// displayWidth is how many digits wide text is: a full-width character, such as
// a Chinese name, takes two, and only the longest line of a multi-line value
// counts.
func displayWidth(text string) int {
	longest, current := 0, 0
	for _, r := range text {
		if r == '\n' || r == '\r' {
			longest, current = max(longest, current), 0
			continue
		}
		switch width.LookupRune(r).Kind() {
		case width.EastAsianWide, width.EastAsianFullwidth:
			current += 2
		default:
			current++
		}
	}
	return max(longest, current)
}

// sheetName makes a name Excel accepts: at most 31 characters, without the
// characters the format reserves and without a leading or trailing apostrophe.
func sheetName(name string) string {
	name = sanitize(strings.TrimSpace(name))
	name = strings.Map(func(r rune) rune {
		switch {
		case r < 0x20, r == 0x7f:
			return -1
		case r == '[', r == ']', r == ':', r == '*', r == '?', r == '/', r == '\\':
			return -1
		}
		return r
	}, name)
	name = strings.Trim(name, "'")
	if runes := []rune(name); len(runes) > 31 {
		name = strings.TrimSpace(string(runes[:31]))
	}
	if name == "" {
		return "Sheet1"
	}
	return name
}

// stringTable is the workbook's string table: every distinct text once, in
// the order the cells first name it, which is how spreadsheet programs write it.
type stringTable struct {
	index map[string]int
	list  []string
	refs  int
}

func newStringTable() *stringTable {
	return &stringTable{index: make(map[string]int)}
}

func (table *stringTable) add(text string) int {
	table.refs++
	if index, ok := table.index[text]; ok {
		return index
	}
	table.index[text] = len(table.list)
	table.list = append(table.list, text)
	return len(table.list) - 1
}

func (table *stringTable) xml() string {
	var builder strings.Builder
	builder.Grow(128 + len(table.list)*8)
	builder.WriteString(xmlHeader)
	builder.WriteString(`<sst xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" count="`)
	builder.WriteString(strconv.Itoa(table.refs))
	builder.WriteString(`" uniqueCount="`)
	builder.WriteString(strconv.Itoa(len(table.list)))
	builder.WriteString(`">`)
	for _, text := range table.list {
		builder.WriteString(`<si><t xml:space="preserve">`)
		escapeXML(&builder, escapeSpreadsheetText(text))
		builder.WriteString(`</t></si>`)
	}
	builder.WriteString(`</sst>`)
	return builder.String()
}

func worksheetXML(header []string, rows [][]Cell, widths []int, wrap map[int]bool, table *stringTable) string {
	lastColumn := columnName(max(1, len(widths)))
	lastRow := 1 + len(rows)
	var builder strings.Builder
	builder.Grow(512 + lastRow*64)
	builder.WriteString(xmlHeader)
	builder.WriteString(`<worksheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">`)
	builder.WriteString(`<dimension ref="A1:`)
	builder.WriteString(lastColumn)
	builder.WriteString(strconv.Itoa(lastRow))
	builder.WriteString(`"/>`)
	if len(header) > 0 {
		builder.WriteString(`<sheetViews><sheetView workbookViewId="0"><pane ySplit="1" topLeftCell="A2" activePane="bottomLeft" state="frozen"/><selection pane="bottomLeft" activeCell="A2" sqref="A2"/></sheetView></sheetViews>`)
	}
	builder.WriteString(`<sheetFormatPr defaultRowHeight="15"/>`)
	if len(widths) > 0 {
		builder.WriteString(`<cols>`)
		for column, width := range widths {
			builder.WriteString(`<col min="`)
			builder.WriteString(strconv.Itoa(column + 1))
			builder.WriteString(`" max="`)
			builder.WriteString(strconv.Itoa(column + 1))
			builder.WriteString(`" width="`)
			builder.WriteString(strconv.Itoa(width))
			builder.WriteString(`" customWidth="1"/>`)
		}
		builder.WriteString(`</cols>`)
	}
	builder.WriteString(`<sheetData>`)
	if len(header) > 0 {
		builder.WriteString(`<row r="1">`)
		for column, text := range header {
			if text == "" {
				continue
			}
			writeCell(&builder, columnName(column+1)+"1", styleHeader, Cell{Text: text}, table)
		}
		builder.WriteString(`</row>`)
	}
	for rowIndex, row := range rows {
		number := rowIndex + 2
		hasCell := false
		for _, cell := range row {
			if cell.Text != "" {
				hasCell = true
				break
			}
		}
		if !hasCell {
			continue
		}
		builder.WriteString(`<row r="`)
		builder.WriteString(strconv.Itoa(number))
		builder.WriteString(`">`)
		for column, cell := range row {
			if cell.Text == "" {
				continue
			}
			style := styleText
			if wrap[column] {
				style = styleWrappedText
			}
			writeCell(&builder, columnName(column+1)+strconv.Itoa(number), style, cell, table)
		}
		builder.WriteString(`</row>`)
	}
	builder.WriteString(`</sheetData>`)
	// A filter over the header and its rows is what makes a long sheet
	// searchable by group; it is left off an empty template, which has no rows
	// to filter.
	if len(header) > 0 && len(rows) > 0 {
		builder.WriteString(`<autoFilter ref="A1:`)
		builder.WriteString(lastColumn)
		builder.WriteString(strconv.Itoa(lastRow))
		builder.WriteString(`"/>`)
	}
	builder.WriteString(`</worksheet>`)
	return builder.String()
}

// The cell styles the writer refers to: the header, a text cell, and a text
// cell that wraps. See stylesXML.
const (
	styleNumber      = 0
	styleHeader      = 1
	styleText        = 2
	styleWrappedText = 3
	styleCount       = 4
)

func writeCell(builder *strings.Builder, reference string, style int, cell Cell, table *stringTable) {
	builder.WriteString(`<c r="`)
	builder.WriteString(reference)
	builder.WriteString(`" s="`)
	if cell.Number {
		// A number keeps the general format, so a port typed into its column
		// later is a number too.
		builder.WriteString(strconv.Itoa(styleNumber))
		builder.WriteString(`"><v>`)
		builder.WriteString(cell.Text)
		builder.WriteString(`</v></c>`)
		return
	}
	builder.WriteString(strconv.Itoa(style))
	builder.WriteString(`" t="s"><v>`)
	builder.WriteString(strconv.Itoa(table.add(cell.Text)))
	builder.WriteString(`</v></c>`)
}

// columnName is the letters of a 1-based column: 1 is A, 27 is AA.
func columnName(column int) string {
	var letters [8]byte
	position := len(letters)
	for column > 0 {
		column--
		position--
		letters[position] = byte('A' + column%26)
		column /= 26
	}
	return string(letters[position:])
}

// escapeSpreadsheetText writes ST_Xstring escapes for characters XML cannot
// carry, and protects underscores that start literal escape-like sequences.
func escapeSpreadsheetText(text string) string {
	if !strings.Contains(text, "_x") && strings.IndexFunc(text, func(r rune) bool { return !validXMLRune(r) }) < 0 {
		return text
	}
	var escaped strings.Builder
	escaped.Grow(len(text))
	for index := 0; index < len(text); {
		if index+7 <= len(text) && text[index] == '_' && text[index+1] == 'x' && text[index+6] == '_' {
			if _, err := strconv.ParseUint(text[index+2:index+6], 16, 16); err == nil {
				escaped.WriteString("_x005F_")
				index++
				continue
			}
		}
		r, size := utf8.DecodeRuneInString(text[index:])
		if validXMLRune(r) {
			escaped.WriteRune(r)
		} else {
			fmt.Fprintf(&escaped, "_x%04X_", r)
		}
		index += size
	}
	return escaped.String()
}

// escapeXML writes text as element content or an attribute value. Line breaks
// are written as character references so a parser keeps them exactly.
func escapeXML(builder *strings.Builder, text string) {
	for _, r := range text {
		switch r {
		case '&':
			builder.WriteString("&amp;")
		case '<':
			builder.WriteString("&lt;")
		case '>':
			builder.WriteString("&gt;")
		case '"':
			builder.WriteString("&quot;")
		case '\n':
			builder.WriteString("&#10;")
		case '\r':
			builder.WriteString("&#13;")
		case '\t':
			builder.WriteString("&#9;")
		default:
			builder.WriteRune(r)
		}
	}
}

const xmlHeader = `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"

const contentTypesXML = xmlHeader + `<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">` +
	`<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>` +
	`<Default Extension="xml" ContentType="application/xml"/>` +
	`<Override PartName="/xl/workbook.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sheet.main+xml"/>` +
	`<Override PartName="/xl/worksheets/sheet1.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.worksheet+xml"/>` +
	`<Override PartName="/xl/styles.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.styles+xml"/>` +
	`<Override PartName="/xl/sharedStrings.xml" ContentType="application/vnd.openxmlformats-officedocument.spreadsheetml.sharedStrings+xml"/>` +
	`</Types>`

const rootRelsXML = xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="xl/workbook.xml"/>` +
	`</Relationships>`

const workbookFileVersionXML = `<fileVersion appName="Motty"/>`

func workbookXML(name string) string {
	var builder strings.Builder
	builder.WriteString(xmlHeader)
	builder.WriteString(`<workbook xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships">`)
	builder.WriteString(workbookFileVersionXML)
	builder.WriteString(`<sheets><sheet name="`)
	escapeXML(&builder, name)
	builder.WriteString(`" sheetId="1" r:id="rId1"/></sheets></workbook>`)
	return builder.String()
}

const workbookRelsXML = xmlHeader + `<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">` +
	`<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/worksheet" Target="worksheets/sheet1.xml"/>` +
	`<Relationship Id="rId2" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/styles" Target="styles.xml"/>` +
	`<Relationship Id="rId3" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/sharedStrings" Target="sharedStrings.xml"/>` +
	`</Relationships>`

// stylesXML gives the sheet its three cell styles: the bold header on a light
// fill, text (which Excel keeps as text when the user types in it, so a name
// like 00123 stays what it says), and text that wraps. Number formats are
// left general, so a port typed into the port column is a number.
var stylesXML = xmlHeader + `<styleSheet xmlns="http://schemas.openxmlformats.org/spreadsheetml/2006/main">` +
	`<fonts count="2">` +
	`<font><sz val="11"/><name val="Calibri"/><family val="2"/></font>` +
	`<font><b/><sz val="11"/><name val="Calibri"/><family val="2"/></font>` +
	`</fonts>` +
	`<fills count="3">` +
	`<fill><patternFill patternType="none"/></fill>` +
	`<fill><patternFill patternType="gray125"/></fill>` +
	`<fill><patternFill patternType="solid"><fgColor rgb="FFF2F2F2"/><bgColor indexed="64"/></patternFill></fill>` +
	`</fills>` +
	`<borders count="1"><border><left/><right/><top/><bottom/><diagonal/></border></borders>` +
	`<cellStyleXfs count="1"><xf numFmtId="0" fontId="0" fillId="0" borderId="0"/></cellStyleXfs>` +
	`<cellXfs count="` + strconv.Itoa(styleCount) + `">` +
	`<xf numFmtId="0" fontId="0" fillId="0" borderId="0" xfId="0"/>` +
	`<xf numFmtId="0" fontId="1" fillId="2" borderId="0" xfId="0" applyFont="1" applyFill="1" applyAlignment="1"><alignment vertical="center"/></xf>` +
	`<xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1"/>` +
	`<xf numFmtId="49" fontId="0" fillId="0" borderId="0" xfId="0" applyNumberFormat="1" applyAlignment="1"><alignment vertical="top" wrapText="1"/></xf>` +
	`</cellXfs>` +
	`<cellStyles count="1"><cellStyle name="Normal" xfId="0" builtinId="0"/></cellStyles>` +
	`</styleSheet>`

type zipPart struct {
	name string
	data string
}

// zipParts writes the package. The entry time is fixed so the same sheet always
// gives the same bytes, which keeps a test able to compare them.
func zipParts(parts []zipPart) ([]byte, error) {
	var buffer bytes.Buffer
	archive := zip.NewWriter(&buffer)
	for _, part := range parts {
		header := &zip.FileHeader{
			Name:     part.name,
			Method:   zip.Deflate,
			Modified: time.Date(1980, time.January, 1, 0, 0, 0, 0, time.UTC),
		}
		writer, err := archive.CreateHeader(header)
		if err != nil {
			return nil, err
		}
		if _, err := io.WriteString(writer, part.data); err != nil {
			return nil, err
		}
	}
	if err := archive.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
