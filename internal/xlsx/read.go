package xlsx

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"
	"strings"
	"unicode/utf16"
)

// Read limits keep a damaged or hostile workbook from using the machine. A host
// sheet is a few kilobytes; a whole catalog of ten thousand hosts stays well
// under them.
const (
	// MaxSize is the largest workbook file Read accepts.
	MaxSize = 16 << 20
	// maxEntries is how many parts a workbook may hold.
	maxEntries = 2000
	// maxEntryBytes is one part's uncompressed size, and maxWorkbookBytes the
	// size of all of them together.
	maxEntryBytes    = 32 << 20
	maxWorkbookBytes = 96 << 20
	// maxRows and maxCells bound what the first sheet may declare.
	maxRows  = 100000
	maxCells = 500000
)

var (
	// ErrNotWorkbook means data is not a workbook Read can take a sheet from.
	ErrNotWorkbook = errors.New("xlsx: not an Excel workbook")
	// ErrTooLarge means the workbook declares more than Read accepts.
	ErrTooLarge = errors.New("xlsx: the workbook is too large to read")
)

// Row is one row of the first sheet with the number it has in the sheet, so a
// caller reporting a bad row names the row the user sees.
type Row struct {
	Number int
	Cells  []string
}

// Sheet is the first sheet of a workbook, its values as text: a number is its
// digits, a boolean TRUE or FALSE, and a formula its last calculated result.
type ReadResult struct {
	Name string
	Rows []Row
}

// Read returns the first sheet of the workbook in data.
func Read(data []byte) (ReadResult, error) {
	if len(data) > MaxSize {
		return ReadResult{}, ErrTooLarge
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return ReadResult{}, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
	}
	if len(archive.File) > maxEntries {
		return ReadResult{}, ErrTooLarge
	}
	files := make(map[string]*zip.File, len(archive.File))
	var total uint64
	for _, file := range archive.File {
		files[strings.TrimPrefix(file.Name, "/")] = file
		total += file.UncompressedSize64
		if total > maxWorkbookBytes {
			return ReadResult{}, ErrTooLarge
		}
	}
	relationships := relationshipsOf(files)
	workbook, err := readPart(files, "xl/workbook.xml")
	if err != nil {
		return ReadResult{}, err
	}
	name, target, err := firstSheet(workbook, relationships)
	if err != nil {
		return ReadResult{}, err
	}
	part, err := sheetPart(target)
	if err != nil {
		return ReadResult{}, err
	}
	var shared []string
	if _, ok := files["xl/sharedStrings.xml"]; ok {
		data, err := readPart(files, "xl/sharedStrings.xml")
		if err != nil {
			return ReadResult{}, err
		}
		if shared, err = readSharedStrings(data, !legacyMottyWorkbook(files, workbook, name)); err != nil {
			return ReadResult{}, err
		}
	}
	partData, err := readPart(files, part)
	if err != nil {
		return ReadResult{}, err
	}
	rows, err := sheetRows(partData, shared)
	if err != nil {
		return ReadResult{}, err
	}
	return ReadResult{Name: name, Rows: rows}, nil
}

// legacyMottyWorkbook recognizes the exact metadata envelope emitted by the
// pre-ST_Xstring writer. It wrote literal shared strings without a producer
// marker. Workbooks saved by another application use standard XLSX decoding.
func legacyMottyWorkbook(files map[string]*zip.File, workbook []byte, name string) bool {
	if len(files) != 7 || string(workbook) != strings.Replace(workbookXML(name), workbookFileVersionXML, "", 1) {
		return false
	}
	for _, part := range []zipPart{
		{"[Content_Types].xml", contentTypesXML},
		{"_rels/.rels", rootRelsXML},
		{"xl/_rels/workbook.xml.rels", workbookRelsXML},
		{"xl/styles.xml", stylesXML},
	} {
		data, err := readPart(files, part.name)
		if err != nil || string(data) != part.data {
			return false
		}
	}
	return files["xl/worksheets/sheet1.xml"] != nil
}

// readPart returns one part of the package, refusing one larger than a part may
// be. A compressed file is inflated no further than that.
func readPart(files map[string]*zip.File, name string) ([]byte, error) {
	file, ok := files[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s is missing", ErrNotWorkbook, name)
	}
	if file.UncompressedSize64 > maxEntryBytes {
		return nil, ErrTooLarge
	}
	reader, err := file.Open()
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxEntryBytes+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
	}
	if len(data) > maxEntryBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// relationshipsOf reads the workbook's relationship targets by ID. A workbook
// without them keeps no entry, and its sheet then cannot be found.
func relationshipsOf(files map[string]*zip.File) map[string]string {
	targets := make(map[string]string)
	if _, ok := files["xl/_rels/workbook.xml.rels"]; !ok {
		return targets
	}
	data, err := readPart(files, "xl/_rels/workbook.xml.rels")
	if err != nil {
		return targets
	}
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if err != nil {
			return targets
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "Relationship" {
			continue
		}
		id, target := attribute(start, "Id"), attribute(start, "Target")
		if id != "" && target != "" {
			targets[id] = target
		}
	}
}

// firstSheet returns the name and relationship target of the first sheet the
// workbook lists.
func firstSheet(workbook []byte, targets map[string]string) (string, string, error) {
	decoder := xml.NewDecoder(bytes.NewReader(workbook))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return "", "", fmt.Errorf("%w: the workbook has no sheet", ErrNotWorkbook)
		}
		if err != nil {
			return "", "", fmt.Errorf("%w: %v", ErrNotWorkbook, err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "sheet" {
			continue
		}
		target := targets[attribute(start, "r:id")]
		if target == "" {
			target = targets[attribute(start, "id")]
		}
		if target == "" {
			return "", "", fmt.Errorf("%w: the first sheet has no part", ErrNotWorkbook)
		}
		return attribute(start, "name"), target, nil
	}
}

// sheetPart is where a relationship target points, kept inside the workbook's
// own xl folder so a package cannot point the reader elsewhere.
func sheetPart(target string) (string, error) {
	if strings.HasPrefix(target, "/") {
		target = strings.TrimPrefix(target, "/")
	} else {
		target = path.Join("xl", target)
	}
	target = path.Clean(target)
	if !strings.HasPrefix(target, "xl/") {
		return "", fmt.Errorf("%w: sheet part %q is outside the workbook", ErrNotWorkbook, target)
	}
	return target, nil
}

// sharedStrings reads the shared string table: one entry per distinct text,
// rich runs joined and phonetic hints left out.
func readSharedStrings(data []byte, escaped bool) ([]string, error) {
	var table []string
	var text, run strings.Builder
	inText, inPhonetic := false, false
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return table, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "si":
				text.Reset()
				inPhonetic = false
			case "rPh":
				inPhonetic = true
			case "t":
				inText = !inPhonetic
				run.Reset()
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				if inText {
					value := run.String()
					if escaped {
						value = DecodeSpreadsheetText(value)
					}
					text.WriteString(value)
				}
				inText = false
			case "rPh":
				inPhonetic = false
			case "si":
				table = append(table, text.String())
			}
		case xml.CharData:
			if inText {
				run.Write(t)
			}
		}
	}
}

// sheetRows reads the cells of a worksheet. A row or a cell may leave out its
// reference, in which case it follows the one before it; a cell whose value is
// a shared string is looked up in table.
func sheetRows(data []byte, shared []string) ([]Row, error) {
	var rows []Row
	var cells []string
	var text, kind string
	var inlineText strings.Builder
	rowNumber, nextRow := 0, 1
	column, sequential, total := 0, 0, 0
	inCell, inValue, inInline, inPhonetic, inText := false, false, false, false, false
	decoder := xml.NewDecoder(bytes.NewReader(data))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return rows, nil
		}
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrNotWorkbook, err)
		}
		switch t := token.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "row":
				number, err := strconv.Atoi(attribute(t, "r"))
				if err != nil || number < 1 {
					number = nextRow
				}
				if number > maxRows {
					return nil, ErrTooLarge
				}
				rowNumber, nextRow = number, number+1
				cells, sequential = cells[:0], 0
			case "c":
				inCell = true
				kind = attribute(t, "t")
				text = ""
				if at := cellColumn(attribute(t, "r")); at >= 0 {
					column = at
				} else {
					column = sequential
				}
				sequential = column + 1
			case "v":
				inValue = inCell
			case "is":
				inInline = inCell
			case "rPh":
				inPhonetic = true
			case "t":
				inText = inInline && !inPhonetic
				inlineText.Reset()
			}
		case xml.EndElement:
			switch t.Name.Local {
			case "t":
				if inText {
					text += DecodeSpreadsheetText(inlineText.String())
				}
				inText = false
			case "rPh":
				inPhonetic = false
			case "v":
				inValue = false
			case "is":
				inInline = false
			case "c":
				inCell = false
				value := text
				switch kind {
				case "str":
					value = DecodeSpreadsheetText(value)
				case "s":
					index, err := strconv.Atoi(strings.TrimSpace(value))
					if err != nil || index < 0 || index >= len(shared) {
						value = ""
					} else {
						value = shared[index]
					}
				case "b":
					if strings.TrimSpace(value) == "1" {
						value = "TRUE"
					} else {
						value = "FALSE"
					}
				}
				total++
				if total > maxCells {
					return nil, ErrTooLarge
				}
				if column >= MaxColumns {
					continue
				}
				for len(cells) < column {
					cells = append(cells, "")
				}
				if column < len(cells) {
					cells[column] = value
				} else {
					cells = append(cells, value)
				}
			case "row":
				if trimmed := trimCells(cells); len(trimmed) > 0 {
					// cells is reused for the next row, so the row keeps a copy.
					rows = append(rows, Row{Number: rowNumber, Cells: append([]string(nil), trimmed...)})
				}
			}
		case xml.CharData:
			if inValue {
				text += string(t)
			} else if inInline && inText {
				inlineText.Write(t)
			}
		}
	}
}

// DecodeSpreadsheetText decodes _xHHHH_ UTF-16 escapes once, so an escaped
// underscore leaves a literal escape sequence rather than decoding it again.
func DecodeSpreadsheetText(text string) string {
	if !strings.Contains(text, "_x") {
		return text
	}
	var decoded strings.Builder
	for index := 0; index < len(text); {
		if index+7 <= len(text) && text[index:index+2] == "_x" && text[index+6] == '_' {
			value, err := strconv.ParseUint(text[index+2:index+6], 16, 16)
			if err == nil {
				r := rune(value)
				index += 7
				if r >= 0xD800 && r <= 0xDBFF && index+7 <= len(text) && text[index:index+2] == "_x" && text[index+6] == '_' {
					low, err := strconv.ParseUint(text[index+2:index+6], 16, 16)
					if err == nil && low >= 0xDC00 && low <= 0xDFFF {
						r = utf16.DecodeRune(r, rune(low))
						index += 7
					}
				}
				decoded.WriteRune(r)
				continue
			}
		}
		decoded.WriteByte(text[index])
		index++
	}
	return decoded.String()
}

// trimCells drops the empty cells after the last value, which carry nothing.
func trimCells(cells []string) []string {
	last := len(cells)
	for last > 0 && cells[last-1] == "" {
		last--
	}
	return cells[:last]
}

// cellColumn is the zero-based column of a reference such as "C12", or -1 when
// the reference names no column.
func cellColumn(reference string) int {
	column := 0
	for index := 0; index < len(reference); index++ {
		switch r := reference[index]; {
		case r >= 'A' && r <= 'Z':
			column = column*26 + int(r-'A'+1)
		case r >= 'a' && r <= 'z':
			column = column*26 + int(r-'a'+1)
		default:
			return column - 1
		}
	}
	return column - 1
}

// attribute is the value of a start element's attribute, or "" when it has none.
func attribute(start xml.StartElement, name string) string {
	for _, attr := range start.Attr {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}
