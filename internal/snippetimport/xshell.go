package snippetimport

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"sort"
	"strconv"
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
)

// Xshell keeps a quick-command set in commands.qbl, an INI file in UTF-16 with
// the entries under [QuickButton]. Exporting a folder of sets to .qblx zips the
// folder tree: each set's commands.qbl sits inside folders named after the
// hierarchy path, and the entry's folder becomes its group.
//
// Only Send String entries have a Motty counterpart. Menu actions, Xshell
// scripts, application launches and text files run something else, so they are
// counted as skipped like scripts in the other import formats.

const (
	maxXshellArchiveEntries = 100000
	maxXshellArchiveBytes   = 64 << 20
)

// ParseXshell reads an Xshell quick-command export: a .qblx archive holding a
// folder tree of commands.qbl files, or one .qbl file. It returns
// ErrUnrecognized for data that is neither.
func ParseXshell(data []byte) (Result, error) {
	if len(data) == 0 {
		return Result{}, ErrUnrecognized
	}
	if isZipData(data) {
		return parseXshellArchive(data)
	}
	text, ok := decodeXshellText(data)
	if !ok {
		return Result{}, ErrUnrecognized
	}
	return parseXshellQbl(text, "")
}

func isZipData(data []byte) bool {
	return bytes.HasPrefix(data, []byte("PK\x03\x04")) ||
		bytes.HasPrefix(data, []byte("PK\x05\x06")) ||
		bytes.HasPrefix(data, []byte("PK\x07\x08"))
}

func parseXshellArchive(data []byte) (Result, error) {
	reader, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(reader.File) > maxXshellArchiveEntries {
		return Result{}, ErrUnrecognized
	}
	var result Result
	found := false
	var total int64
	for _, file := range reader.File {
		name := strings.ReplaceAll(file.Name, "\\", "/")
		name = strings.TrimLeft(name, "/")
		if name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		parts := strings.Split(name, "/")
		clean := make([]string, 0, len(parts))
		safe := true
		for _, part := range parts {
			part = strings.TrimSpace(part)
			if part == "" || part == "." {
				continue
			}
			if part == ".." {
				safe = false
				break
			}
			clean = append(clean, part)
		}
		if !safe || len(clean) == 0 {
			continue
		}
		base := clean[len(clean)-1]
		lowerBase := strings.ToLower(base)
		if lowerBase != "commands.qbl" && !strings.HasSuffix(lowerBase, ".qbl") {
			continue
		}
		found = true
		groupParts := clean[:len(clean)-1]
		if len(groupParts) == 0 && lowerBase != "commands.qbl" {
			groupParts = []string{base[:len(base)-len(".qbl")]}
		}
		remaining := int64(maxXshellArchiveBytes) - total
		if remaining <= 0 {
			return Result{}, ErrUnrecognized
		}
		member, openErr := file.Open()
		if openErr != nil {
			return Result{}, ErrUnrecognized
		}
		raw, readErr := io.ReadAll(io.LimitReader(member, remaining+1))
		closeErr := member.Close()
		if readErr != nil || closeErr != nil || int64(len(raw)) > remaining {
			return Result{}, ErrUnrecognized
		}
		total += int64(len(raw))
		text, ok := decodeXshellText(raw)
		if !ok {
			return Result{}, ErrUnrecognized
		}
		parsed, parseErr := parseXshellQbl(text, strings.Join(groupParts, "/"))
		if parseErr != nil {
			return Result{}, parseErr
		}
		result.Entries = append(result.Entries, parsed.Entries...)
		result.Skipped += parsed.Skipped
	}
	if !found {
		return Result{}, ErrUnrecognized
	}
	return result, nil
}

// decodeXshellText decodes the encodings an Xshell-exported file uses: UTF-16
// with a BOM (what Xshell writes), UTF-8, or the GB18030 ANSI codepage of a
// Chinese Windows install.
func decodeXshellText(data []byte) (string, bool) {
	switch {
	case bytes.HasPrefix(data, []byte{0xff, 0xfe}):
		data = data[2:]
		if len(data)%2 != 0 {
			return "", false
		}
		return decodeXshellUTF16(data, false), true
	case bytes.HasPrefix(data, []byte{0xfe, 0xff}):
		data = data[2:]
		if len(data)%2 != 0 {
			return "", false
		}
		return decodeXshellUTF16(data, true), true
	case bytes.HasPrefix(data, []byte{0xef, 0xbb, 0xbf}):
		data = data[3:]
		if !utf8.Valid(data) {
			return "", false
		}
		return string(data), true
	}
	if utf8.Valid(data) {
		return string(data), true
	}
	if decoded, ok := decodeXshellGB18030(data); ok {
		return decoded, true
	}
	return "", false
}

func decodeXshellUTF16(data []byte, bigEndian bool) string {
	units := make([]uint16, 0, len(data)/2)
	for index := 0; index+1 < len(data); index += 2 {
		if bigEndian {
			units = append(units, uint16(data[index])<<8|uint16(data[index+1]))
		} else {
			units = append(units, uint16(data[index+1])<<8|uint16(data[index]))
		}
	}
	return string(utf16.Decode(units))
}

func decodeXshellGB18030(data []byte) (string, bool) {
	decoded, err := simplifiedchinese.GB18030.NewDecoder().Bytes(data)
	if err != nil {
		return "", false
	}
	encoded, err := simplifiedchinese.GB18030.NewEncoder().Bytes(decoded)
	if err != nil || !bytes.Equal(data, encoded) {
		return "", false
	}
	return string(decoded), true
}

// xshellINI keeps each section's keys lower-cased; values stay as written so a
// command's leading spaces survive.
type xshellINI struct {
	sections map[string]map[string]string
}

func parseXshellINI(text string) xshellINI {
	file := xshellINI{sections: map[string]map[string]string{}}
	section := ""
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSuffix(raw, "\r")
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || trimmed[0] == ';' || trimmed[0] == '#' {
			continue
		}
		if trimmed[0] == '[' {
			end := strings.IndexByte(trimmed, ']')
			if end < 0 {
				continue
			}
			section = strings.ToLower(strings.TrimSpace(trimmed[1:end]))
			if file.sections[section] == nil {
				file.sections[section] = map[string]string{}
			}
			continue
		}
		if section == "" {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		file.sections[section][strings.ToLower(strings.TrimSpace(key))] = value
	}
	return file
}

func parseXshellQbl(text, group string) (Result, error) {
	file := parseXshellINI(text)
	info, ok := file.sections["info"]
	if !ok {
		return Result{}, ErrUnrecognized
	}
	version, ok := parseXshellVersion(info["version"])
	if !ok {
		return Result{}, ErrUnrecognized
	}
	section := file.sections["quickbutton"]
	if section == nil {
		return Result{}, ErrUnrecognized
	}
	switch {
	case xshellVersionAtLeast(version, 8, 2):
		return parseXshellVersion82(section, version, group), nil
	case xshellVersionAtLeast(version, 6, 0):
		return parseXshellVersionBefore82(section, version, group), nil
	default:
		return parseXshellVersionBefore60(section, group), nil
	}
}

func parseXshellVersion(text string) ([3]int, bool) {
	text = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(text), "v"))
	if text == "" {
		return [3]int{}, false
	}
	parts := strings.Split(text, ".")
	var version [3]int
	for index := 0; index < len(parts) && index < len(version); index++ {
		part := parts[index]
		end := 0
		for end < len(part) && part[end] >= '0' && part[end] <= '9' {
			end++
		}
		if end == 0 {
			return [3]int{}, false
		}
		value, err := strconv.Atoi(part[:end])
		if err != nil {
			return [3]int{}, false
		}
		version[index] = value
	}
	return version, true
}

func xshellVersionAtLeast(version [3]int, major, minor int) bool {
	return version[0] > major || version[0] == major && version[1] >= minor
}

func xshellButtonIndices(section map[string]string, suffixes ...string) []int {
	seen := map[int]struct{}{}
	for key := range section {
		rest, ok := strings.CutPrefix(key, "button_")
		if !ok {
			continue
		}
		if len(suffixes) > 0 {
			matched := false
			for _, suffix := range suffixes {
				if strings.HasSuffix(rest, "_"+suffix) {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
			rest = rest[:strings.IndexByte(rest, '_')]
		} else if strings.Contains(rest, "_") {
			continue
		}
		index, err := strconv.Atoi(rest)
		if err != nil || index < 0 {
			continue
		}
		seen[index] = struct{}{}
	}
	indices := make([]int, 0, len(seen))
	for index := range seen {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	return indices
}

func atoiOr(value string, fallback int) int {
	number, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil {
		return fallback
	}
	return number
}

// parseXshellVersion82 reads the per-field Button_<n>_* keys that Xshell 8.2
// writes. Only Send String (type 1) can be imported.
func parseXshellVersion82(section map[string]string, version [3]int, group string) Result {
	var result Result
	before75 := !xshellVersionAtLeast(version, 7, 5)
	for _, index := range xshellButtonIndices(section, "name", "type", "action", "param", "desc") {
		prefix := fmt.Sprintf("button_%d_", index)
		buttonType := atoiOr(section[prefix+"type"], 0)
		if buttonType != 1 {
			result.Skipped++
			continue
		}
		text := decodeXshellCommand(section[prefix+"action"], before75)
		entry, ok := xshellSendString(section[prefix+"name"], text, group)
		if !ok {
			result.Skipped++
			continue
		}
		result.Entries = append(result.Entries, entry)
	}
	return result
}

// parseXshellVersionBefore82 reads the older single-key form:
// Button_<n>=<label>\n[<type>[,<icon>]]<action>.
func parseXshellVersionBefore82(section map[string]string, version [3]int, group string) Result {
	var result Result
	before75 := !xshellVersionAtLeast(version, 7, 5)
	for _, index := range xshellButtonIndices(section) {
		value := section[fmt.Sprintf("button_%d", index)]
		label, rest, ok := strings.Cut(value, `\n`)
		if !ok || strings.TrimSpace(label) == "" || !strings.HasPrefix(rest, "[") {
			result.Skipped++
			continue
		}
		end := strings.IndexByte(rest, ']')
		if end < 0 {
			result.Skipped++
			continue
		}
		spec := rest[1:end]
		buttonType, err := strconv.Atoi(strings.TrimSpace(strings.SplitN(spec, ",", 2)[0]))
		if err != nil {
			result.Skipped++
			continue
		}
		if buttonType != 1 {
			result.Skipped++
			continue
		}
		text := decodeXshellCommand(rest[end+1:], before75)
		entry, ok := xshellSendString(label, text, group)
		if !ok {
			result.Skipped++
			continue
		}
		result.Entries = append(result.Entries, entry)
	}
	return result
}

// parseXshellVersionBefore60 reads the Xshell 5 keys: Type_<n> maps 0 to Send
// String, 1 to Send Text File, 2 to Launch Application and 3 to Run Script;
// CR_<n> asks Xshell to append the Enter key.
func parseXshellVersionBefore60(section map[string]string, group string) Result {
	seen := map[int]struct{}{}
	for key := range section {
		for _, prefix := range []string{"type_", "label_", "text_", "cr_", "textfile_", "command_", "parameter_", "scriptfile_"} {
			rest, ok := strings.CutPrefix(key, prefix)
			if !ok {
				continue
			}
			if index, err := strconv.Atoi(rest); err == nil && index >= 0 {
				seen[index] = struct{}{}
			}
		}
	}
	indices := make([]int, 0, len(seen))
	for index := range seen {
		indices = append(indices, index)
	}
	sort.Ints(indices)
	var result Result
	for _, index := range indices {
		oldType := atoiOr(section[fmt.Sprintf("type_%d", index)], 4)
		if oldType != 0 {
			result.Skipped++
			continue
		}
		text := strings.ReplaceAll(section[fmt.Sprintf("text_%d", index)], "$(HOST_NAME)", "%HOSTNAME")
		text = decodeXshellCommand(text, true)
		run := atoiOr(section[fmt.Sprintf("cr_%d", index)], 0) != 0
		text, trailing := trimTrailingLineBreak(text)
		if trailing {
			run = true
		}
		if strings.TrimSpace(text) == "" {
			result.Skipped++
			continue
		}
		result.Entries = append(result.Entries, Entry{
			Name:    section[fmt.Sprintf("label_%d", index)],
			Command: text,
			Group:   group,
			Run:     run,
		})
	}
	return result
}

var (
	xshellCommandReplacer = strings.NewReplacer(
		`\\r`, `\r`,
		`\\n`, `\n`,
		`\r\n`, "\r\n",
	)
	xshellBefore75CommandReplacer = strings.NewReplacer(
		`\\r`, `\r`,
		`\\n`, `\n`,
		`\r\n`, "\r\n",
		`\n`, "\r\n",
	)
)

// decodeXshellCommand undoes Xshell's escaping of a Send String action. Before
// 7.5 a lone \n stood for a line break; newer files write actual line breaks
// as \r\n, and a literal backslash before r or n is doubled.
func decodeXshellCommand(value string, before75 bool) string {
	if !strings.Contains(value, `\`) {
		return value
	}
	if before75 {
		return xshellBefore75CommandReplacer.Replace(value)
	}
	return xshellCommandReplacer.Replace(value)
}

// xshellSendString turns a Send String action into a Motty entry. Xshell sends
// the action text as written, so a trailing line break is what presses Enter;
// Motty presses Enter through Run, so one trailing line break moves there.
func xshellSendString(name, text, group string) (Entry, bool) {
	text, trailing := trimTrailingLineBreak(text)
	if strings.TrimSpace(text) == "" {
		return Entry{}, false
	}
	return Entry{Name: name, Command: text, Group: group, Run: trailing}, true
}

func trimTrailingLineBreak(text string) (string, bool) {
	switch {
	case strings.HasSuffix(text, "\r\n"):
		return text[:len(text)-2], true
	case strings.HasSuffix(text, "\n"), strings.HasSuffix(text, "\r"):
		return text[:len(text)-1], true
	}
	return text, false
}
