// Package snippetimport reads quick-command files exported by Motty or another
// SSH client into neutral entries. It never touches the window or saved state;
// the workbench decides what to keep and how it is stored.
//
// Motty's own snippets JSON (format "motty-snippets"), the snippet export of
// Netcatty (kind "netcatty.snippets", versions 1 to 3), a bare JSON array of
// snippet objects using either set of field names, and Xshell quick-command
// sets (.qblx and .qbl) can be read here. A plain text file can also be read as
// commands written one per line.
package snippetimport

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

const (
	// MottyFormat and MottyVersion name the exchange file Motty writes.
	MottyFormat  = "motty-snippets"
	MottyVersion = 1

	netcattyKind   = "netcatty.snippets"
	netcattyOldest = 1
	netcattyNewest = 3
)

var (
	// ErrUnrecognized reports a file that is not a snippet export.
	ErrUnrecognized = errors.New("unrecognized snippet file")
	// ErrUnsupportedVersion reports a snippet export from a newer format.
	ErrUnsupportedVersion = errors.New("unsupported snippet file version")
)

// Entry is one imported quick command before Motty cleans and deduplicates it.
type Entry struct {
	Name       string
	Command    string
	Note       string
	Group      string
	Run        bool
	Background bool
	Lines      bool
	NoBarHint  bool
	BoundHost  string
	Shortcut   string // portable chord text, "" when none
	Icon       string
}

// Result is what a file held: the entries to import and how many items in the
// file could not be imported (malformed, script or automation entries).
type Result struct {
	Entries []Entry
	Skipped int
}

type envelope struct {
	Format   string             `json:"format"`
	Kind     string             `json:"kind"`
	Version  *int               `json:"version"`
	Snippets *[]json.RawMessage `json:"snippets"`
}

type rawItem struct {
	Name       *string `json:"name"`
	Command    *string `json:"command"`
	Note       string  `json:"note"`
	Group      *string `json:"group"`
	Run        *bool   `json:"run"`
	Background *bool   `json:"background"`
	Lines      *bool   `json:"lines"`
	BoundHost  string  `json:"bound_host,omitempty"`
	NoBarHint  bool    `json:"no_bar_hint"`
	Shortcut   *string `json:"shortcut"`
	Icon       *string `json:"icon"`

	Label            *string `json:"label"`
	Package          *string `json:"package"`
	NoAutoRun        *bool   `json:"noAutoRun"`
	MultiLineRunMode *string `json:"multiLineRunMode"`
	ShortKey         *string `json:"shortkey"`
	Kind             *string `json:"kind"`
	Trigger          *string `json:"trigger"`
}

// Parse reads a snippet export file. It returns ErrUnrecognized for JSON that
// is not a snippet file and ErrUnsupportedVersion for a newer format.
func Parse(data []byte) (Result, error) {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return Result{}, ErrUnrecognized
	}
	if trimmed[0] == '[' {
		var items []json.RawMessage
		if err := json.Unmarshal(trimmed, &items); err != nil {
			return Result{}, ErrUnrecognized
		}
		var result Result
		for _, raw := range items {
			result.add(raw, false)
		}
		return result, nil
	}
	var env envelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return Result{}, ErrUnrecognized
	}
	switch {
	case env.Format == MottyFormat:
		if env.Version == nil || *env.Version < 1 || env.Snippets == nil {
			return Result{}, ErrUnrecognized
		}
		if *env.Version > MottyVersion {
			return Result{}, ErrUnsupportedVersion
		}
		var result Result
		for _, raw := range *env.Snippets {
			result.add(raw, true)
		}
		return result, nil
	case env.Kind == netcattyKind:
		if env.Version == nil || *env.Version < netcattyOldest || env.Snippets == nil {
			return Result{}, ErrUnrecognized
		}
		if *env.Version > netcattyNewest {
			return Result{}, ErrUnsupportedVersion
		}
		var result Result
		for _, raw := range *env.Snippets {
			result.add(raw, false)
		}
		return result, nil
	}
	return Result{}, ErrUnrecognized
}

func (result *Result) add(raw json.RawMessage, motty bool) {
	var item rawItem
	if err := json.Unmarshal(raw, &item); err != nil || item.Command == nil {
		result.Skipped++
		return
	}
	command := *item.Command
	if strings.TrimSpace(command) == "" {
		result.Skipped++
		return
	}
	// Scripts and triggered automations have no Motty counterpart: importing
	// them as plain text would run something else than the source file did.
	if item.Kind != nil && *item.Kind == "script" {
		result.Skipped++
		return
	}
	if item.Trigger != nil && *item.Trigger != "" && *item.Trigger != "manual" {
		result.Skipped++
		return
	}
	entry := Entry{Command: command, Note: item.Note, Run: true, NoBarHint: item.NoBarHint}
	entry.BoundHost = item.BoundHost
	if item.Background != nil {
		entry.Background = *item.Background
	}
	if motty {
		if item.Name != nil {
			entry.Name = *item.Name
		}
		if item.Group != nil {
			entry.Group = *item.Group
		}
		if item.Run != nil {
			entry.Run = *item.Run
		}
		if item.Lines != nil {
			entry.Lines = *item.Lines
		}
		if item.Icon != nil {
			entry.Icon = *item.Icon
		}
		if item.Shortcut != nil {
			entry.Shortcut = normalizeShortcut(*item.Shortcut)
		}
	} else {
		if item.Name != nil {
			entry.Name = *item.Name
		} else if item.Label != nil {
			entry.Name = *item.Label
		}
		if item.Group != nil {
			entry.Group = *item.Group
		} else if item.Package != nil {
			entry.Group = *item.Package
		}
		if item.Run != nil {
			entry.Run = *item.Run
		} else if item.NoAutoRun != nil {
			entry.Run = !*item.NoAutoRun
		}
		if item.Lines != nil {
			entry.Lines = *item.Lines
		} else if item.MultiLineRunMode != nil && *item.MultiLineRunMode == "lineDelay" {
			entry.Lines = true
		}
		if item.Icon != nil {
			entry.Icon = *item.Icon
		}
		if item.Shortcut != nil {
			entry.Shortcut = normalizeShortcut(*item.Shortcut)
		} else if item.ShortKey != nil {
			entry.Shortcut = normalizeShortcut(*item.ShortKey)
		}
	}
	result.Entries = append(result.Entries, entry)
}

// ParseText reads commands written one per line: each non-blank line becomes
// an entry that runs on Enter. Names are left to the caller, which derives
// them from the command when the line does not carry one.
func ParseText(data []byte) Result {
	data = bytes.TrimPrefix(data, []byte("\xef\xbb\xbf"))
	var result Result
	for _, raw := range bytes.Split(data, []byte("\n")) {
		line := strings.TrimSuffix(string(raw), "\r")
		if strings.TrimSpace(line) == "" {
			continue
		}
		result.Entries = append(result.Entries, Entry{Command: line, Run: true})
	}
	return result
}

func normalizeShortcut(text string) string {
	chord, ok := ParseChord(text)
	if !ok {
		return ""
	}
	return ChordText(chord)
}

// ParseChord reads a shortcut in the portable exchange spelling: modifiers
// joined with "+" before the key name. "primary" is the platform's main
// modifier, as in a saved snippet; control, alt, meta and shift are explicit.
// Aliases from other clients' exports ("Ctrl", "Cmd", "Option") and spaces
// around "+" are accepted, as are F-key and named key names.
func ParseChord(text string) (keymap.Chord, bool) {
	s := strings.TrimLeft(text, " \t\r\n")
	if s == "" {
		return keymap.Chord{}, false
	}
	var modifiers gfx.Modifiers
	for {
		at := strings.IndexByte(s, '+')
		if at < 0 {
			break
		}
		modifier, ok := modifierWord(strings.ToLower(strings.TrimSpace(s[:at])))
		if !ok {
			break
		}
		modifiers |= modifier
		s = s[at+1:]
	}
	key := strings.TrimSpace(s)
	if key == "" && s != "" {
		key = s // the space character itself
	}
	key = normalizeKey(key)
	if key == "" {
		return keymap.Chord{}, false
	}
	return keymap.Parse(modifiers, key)
}

// ChordText is the portable spelling of a chord; an invalid chord is "".
func ChordText(chord keymap.Chord) string {
	if !chord.Valid() {
		return ""
	}
	var parts []string
	modifiers := chord.Modifiers
	if modifiers&keymap.Primary != 0 {
		parts = append(parts, "primary")
		modifiers &^= keymap.Primary
	}
	for _, pair := range [...]struct {
		modifier gfx.Modifiers
		name     string
	}{
		{gfx.ModifierControl, "control"},
		{gfx.ModifierAlt, "alt"},
		{gfx.ModifierMeta, "meta"},
		{gfx.ModifierShift, "shift"},
	} {
		if modifiers&pair.modifier != 0 {
			parts = append(parts, pair.name)
		}
	}
	parts = append(parts, chord.Name())
	return strings.Join(parts, "+")
}

func modifierWord(word string) (gfx.Modifiers, bool) {
	switch word {
	case "primary", "mod":
		return keymap.Primary, true
	case "ctrl", "control":
		return gfx.ModifierControl, true
	case "alt", "option", "opt":
		return gfx.ModifierAlt, true
	case "meta", "cmd", "command", "win", "super":
		return gfx.ModifierMeta, true
	case "shift":
		return gfx.ModifierShift, true
	}
	return 0, false
}

func normalizeKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		if key != "" {
			return key
		}
		return ""
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "space":
		return " "
	case "esc":
		return "escape"
	case "del":
		return "delete"
	case "ins":
		return "insert"
	case "return":
		return "enter"
	case "pgup", "pageup", "page up":
		return "page_up"
	case "pgdn", "pagedown", "page down":
		return "page_down"
	// The X key names GNOME writes in an accelerator, such as <Super>backslash.
	case "grave":
		return "`"
	case "minus":
		return "-"
	case "equal":
		return "="
	case "bracketleft":
		return "["
	case "bracketright":
		return "]"
	case "backslash":
		return "\\"
	case "semicolon":
		return ";"
	case "apostrophe":
		return "'"
	case "comma":
		return ","
	case "period":
		return "."
	case "slash":
		return "/"
	}
	return lower
}
