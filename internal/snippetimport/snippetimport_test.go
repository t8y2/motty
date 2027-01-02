package snippetimport

import (
	"errors"
	"testing"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
)

func TestParseMottySnippets(t *testing.T) {
	data := []byte(`{
		"format": "motty-snippets",
		"version": 1,
		"snippets": [
			{
				"name": "Restart nginx",
				"command": "systemctl restart nginx",
				"group": "Linux/Web",
				"run": false,
				"lines": true,
				"icon": "server",
				"shortcut": "primary+shift+k"
			},
			{
				"name": "Missing run flag",
				"command": "uptime"
			}
		]
	}`)
	result, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 0 || len(result.Entries) != 2 {
		t.Fatalf("got %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	first := result.Entries[0]
	if first.Name != "Restart nginx" || first.Command != "systemctl restart nginx" ||
		first.Group != "Linux/Web" || first.Run || !first.Lines || first.Icon != "server" {
		t.Fatalf("first entry = %+v", first)
	}
	if chord, ok := ParseChord(first.Shortcut); !ok || chord.Modifiers&keymap.Primary == 0 ||
		chord.Modifiers&gfx.ModifierShift == 0 || chord.Char != 'k' {
		t.Fatalf("shortcut %q = %+v, %v", first.Shortcut, chord, ok)
	}
	// A Motty snippet runs by default when the file omits the flag.
	if !result.Entries[1].Run {
		t.Fatalf("entry without run flag did not default to running: %+v", result.Entries[1])
	}
}

func TestParseNetcattySnippets(t *testing.T) {
	data := []byte(`{
		"kind": "netcatty.snippets",
		"version": 3,
		"exportedAt": "2026-12-16T00:00:00Z",
		"snippetPackages": ["Ops"],
		"snippets": [
			{
				"label": "Tail logs",
				"command": "tail -f /var/log/syslog",
				"package": "Ops/Web",
				"noAutoRun": true,
				"multiLineRunMode": "lineDelay",
				"shortkey": "Ctrl + F1"
			},
			{
				"label": "Script",
				"command": "console.log('hi')",
				"kind": "script",
				"language": "javascript"
			},
			{
				"label": "On connect",
				"command": "echo ready",
				"trigger": "onConnect"
			},
			{
				"label": "Empty",
				"command": "   "
			},
			{
				"command": 42
			},
			{
				"label": "Multi line",
				"command": "cd /srv\n./deploy.sh",
				"multiLineRunMode": "paste",
				"shortkey": "F8"
			}
		]
	}`)
	result, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if result.Skipped != 4 || len(result.Entries) != 2 {
		t.Fatalf("got %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	first := result.Entries[0]
	if first.Name != "Tail logs" || first.Command != "tail -f /var/log/syslog" ||
		first.Group != "Ops/Web" || first.Run || !first.Lines {
		t.Fatalf("first entry = %+v", first)
	}
	if chord, ok := ParseChord(first.Shortcut); !ok || chord.Modifiers != gfx.ModifierControl || chord.Key != gfx.KeyF1 {
		t.Fatalf("first shortcut = %q, parsed as %+v, %v; want Control+F1", first.Shortcut, chord, ok)
	}
	second := result.Entries[1]
	if second.Name != "Multi line" || !second.Run || second.Lines || second.Shortcut != "f8" {
		t.Fatalf("second entry = %+v", second)
	}
}

func TestParseBareArrayUsesEitherFieldSet(t *testing.T) {
	data := []byte(`[
		{"name": "Motty style", "command": "ls", "group": "Files", "run": false, "no_bar_hint": true, "note": "用途\n来源"},
		{"label": "Client style", "command": "pwd", "package": "Dirs"}
	]`)
	result, err := Parse(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Entries) != 2 || result.Skipped != 0 {
		t.Fatalf("got %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	if result.Entries[0].Name != "Motty style" || result.Entries[0].Group != "Files" || result.Entries[0].Run ||
		!result.Entries[0].NoBarHint || result.Entries[0].Note != "用途\n来源" {
		t.Fatalf("first entry = %+v", result.Entries[0])
	}
	if result.Entries[1].Name != "Client style" || result.Entries[1].Group != "Dirs" || !result.Entries[1].Run {
		t.Fatalf("second entry = %+v", result.Entries[1])
	}
}

func TestParseBareArrayPreservesBackgroundAndBoundHost(t *testing.T) {
	const data = `[{"name":"job","command":"uptime","background":true,"bound_host":"host-123"}]`
	want := Entry{Name: "job", Command: "uptime", Run: true, Background: true, BoundHost: "host-123"}
	for name, input := range map[string]string{
		"bare array": data,
		"motty":      `{"format":"motty-snippets","version":1,"snippets":` + data + `}`,
	} {
		t.Run(name, func(t *testing.T) {
			result, err := Parse([]byte(input))
			if err != nil {
				t.Fatal(err)
			}
			if len(result.Entries) != 1 || result.Skipped != 0 {
				t.Fatalf("got %d entries, %d skipped", len(result.Entries), result.Skipped)
			}
			if result.Entries[0] != want {
				t.Fatalf("entry = %+v, want %+v", result.Entries[0], want)
			}
		})
	}
}

func TestParseRejectsOtherFilesAndNewerVersions(t *testing.T) {
	for name, data := range map[string]string{
		"garbage":            `not json`,
		"other json":         `{"hosts": []}`,
		"other format":       `{"format": "something-else", "version": 1, "snippets": []}`,
		"missing snippets":   `{"format": "motty-snippets", "version": 1}`,
		"missing version":    `{"kind": "netcatty.snippets", "snippets": []}`,
		"unsupported client": `{"kind": "netcatty.snippets", "version": 99, "snippets": []}`,
	} {
		if _, err := Parse([]byte(data)); !errors.Is(err, ErrUnrecognized) && !errors.Is(err, ErrUnsupportedVersion) {
			t.Errorf("%s: err = %v, want unrecognized or unsupported version", name, err)
		}
	}
	if _, err := Parse([]byte(`{"format": "motty-snippets", "version": 2, "snippets": []}`)); !errors.Is(err, ErrUnsupportedVersion) {
		t.Fatalf("newer Motty file: err = %v, want unsupported version", err)
	}
	empty, err := Parse([]byte(`{"format": "motty-snippets", "version": 1, "snippets": []}`))
	if err != nil || len(empty.Entries) != 0 {
		t.Fatalf("empty Motty file: result = %+v, err = %v", empty, err)
	}
}

func TestParseTextReadsOneCommandPerLine(t *testing.T) {
	data := []byte("\xef\xbb\xbfuptime\r\n\n   \ntail -f app.log\necho done\n")
	result := ParseText(data)
	if result.Skipped != 0 || len(result.Entries) != 3 {
		t.Fatalf("got %d entries, %d skipped", len(result.Entries), result.Skipped)
	}
	for index, want := range []string{"uptime", "tail -f app.log", "echo done"} {
		entry := result.Entries[index]
		if entry.Command != want || !entry.Run || entry.Lines || entry.Name != "" || entry.Group != "" {
			t.Errorf("entry %d = %+v, want command %q", index, entry, want)
		}
	}
}

func TestChordTextRoundTrips(t *testing.T) {
	for name, want := range map[string]keymap.Chord{
		"f8":               {Key: gfx.KeyF8},
		"Ctrl + Shift + K": {Modifiers: gfx.ModifierControl | gfx.ModifierShift, Char: 'k'},
		"primary+shift+k":  {Modifiers: keymap.Primary | gfx.ModifierShift, Char: 'k'},
		"control++":        {Modifiers: gfx.ModifierControl, Char: '+'},
		"primary+ ":        {Modifiers: keymap.Primary, Char: ' '},
		"Alt + Page Up":    {Modifiers: gfx.ModifierAlt, Key: gfx.KeyPageUp},
		"Cmd+Option+Enter": {Modifiers: gfx.ModifierMeta | gfx.ModifierAlt, Key: gfx.KeyEnter},
	} {
		chord, ok := ParseChord(name)
		if !ok {
			t.Fatalf("ParseChord(%q) failed", name)
		}
		if chord != want {
			t.Errorf("ParseChord(%q) = %+v, want %+v", name, chord, want)
		}
		text := ChordText(chord)
		again, ok := ParseChord(text)
		if !ok || again != chord {
			t.Errorf("ChordText(%+v) = %q, parsed back as %+v, %v", chord, text, again, ok)
		}
	}
	for _, bad := range []string{"", "Shift", "Ctrl +", "Hyper + K", "F8 + F9"} {
		if chord, ok := ParseChord(bad); ok {
			t.Errorf("ParseChord(%q) = %+v, want failure", bad, chord)
		}
	}
}
