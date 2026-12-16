package workbench

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/keymap"
	"github.com/vivaui/viva/ui"
	"motty/internal/snippetimport"
)

// maxSnippetImportBytes bounds what an import reads. A snippet's command may be
// a whole script, and the list has no entry limit, so the cap is generous
// enough for a real migration and still keeps a wrong file from exhausting
// memory.
const maxSnippetImportBytes = 64 << 20

// snippetExportEntry is one snippet in Motty's exchange file. It is independent
// of the saved record: booleans are always written and the shortcut uses the
// portable spelling ("primary+shift+k") so another platform reads its own
// primary modifier.
type snippetExportEntry struct {
	Name     string `json:"name"`
	Command  string `json:"command"`
	Group    string `json:"group,omitempty"`
	Run      bool   `json:"run"`
	Lines    bool   `json:"lines"`
	Icon     string `json:"icon,omitempty"`
	Shortcut string `json:"shortcut,omitempty"`
}

type snippetExportDocument struct {
	Format   string               `json:"format"`
	Version  int                  `json:"version"`
	Snippets []snippetExportEntry `json:"snippets"`
}

// declareSnippetTransferMenu declares the import/export menu under the
// Snippets page's transfer button.
func (state *State) declareSnippetTransferMenu(anchor ui.Box) {
	form, m := &state.snippets, state.messages.Tools
	if !form.transferMenu {
		return
	}
	if state.activeSection != sectionSnippets || state.modal != modalNone {
		form.transferMenu = false
		return
	}
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitSnippetImport, Label: m.SnippetImportMenu})
	rows.add(components.ContextMenuItem{ID: hitSnippetExport, Label: m.SnippetExportMenu, Disabled: len(form.list) == 0})
	state.declareMenuOn(&form.transferMenu, anchor, &rows, state.chooseSnippetTransferMenu)
}

func (state *State) chooseSnippetTransferMenu(id gfx.ID) {
	state.snippets.transferMenu = false
	switch id {
	case hitSnippetImport:
		state.importSnippets()
	case hitSnippetExport:
		state.exportSnippets()
	}
}

// importSnippets reads a snippet file the user picked and appends its commands.
// Duplicates (the same command already saved) and entries that cannot be saved
// are skipped; nothing already saved is overwritten.
func (state *State) importSnippets() {
	state.flushInlineSnippetSave()
	m := state.messages.Tools
	title := m.SnippetImportPickerTitle
	paths, err := state.options.OpenFiles(app.OpenFileOptions{
		Title: title,
		Filters: []app.FileFilter{
			{Name: m.SnippetJSONFilter, Pattern: "*.json"},
			{Name: m.SnippetTextFilter, Pattern: "*.txt"},
		},
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && len(paths) == 0 {
		return
	}
	if err != nil {
		state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	data, tooLarge, err := readSnippetImportFile(paths[0])
	if err != nil {
		state.showFileReadFailure(title, err, state.messages.ActionFeedback.ReadFailed)
		return
	}
	if tooLarge {
		state.showActionWarning(title, m.SnippetImportTooLarge)
		return
	}
	parsed, err := parseSnippetImportFile(paths[0], data)
	if err != nil {
		state.showActionWarning(title, m.SnippetImportInvalid)
		return
	}
	if len(parsed.Entries) == 0 {
		if parsed.Skipped > 0 {
			state.showActionWarning(title, fmt.Sprintf(m.SnippetImportAllSkipFmt, parsed.Skipped))
		} else {
			state.showActionWarning(title, m.SnippetImportEmpty)
		}
		return
	}
	imported, skipped := state.applySnippetImport(parsed)
	if imported == 0 {
		state.showActionWarning(title, fmt.Sprintf(m.SnippetImportAllSkipFmt, skipped))
		return
	}
	result := fmt.Sprintf(m.SnippetImportResultFmt, imported, skipped)
	if skipped > 0 {
		state.showActionWarning(title, result)
	} else {
		state.showActionInfo(title, result)
	}
}

// parseSnippetImportFile chooses the reader by the file the user picked: a
// .json file is an export and must parse as one; any other file whose content
// looks like JSON is tried as an export first and otherwise read as commands
// written one per line. The JSON filter says the format can be seen by
// exporting, and the text filter says a line is one command.
func parseSnippetImportFile(path string, data []byte) (snippetimport.Result, error) {
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return snippetimport.Parse(data)
	}
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(data, []byte("\xef\xbb\xbf")))
	if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
		if parsed, err := snippetimport.Parse(data); err == nil {
			return parsed, nil
		}
	}
	return snippetimport.ParseText(data), nil
}

func readSnippetImportFile(path string) (data []byte, tooLarge bool, err error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	data, err = io.ReadAll(io.LimitReader(file, maxSnippetImportBytes+1))
	if err != nil {
		return nil, false, err
	}
	if len(data) > maxSnippetImportBytes {
		return nil, true, nil
	}
	return data, false, nil
}

// snippetImportedName is the name an imported entry gets: its own cleaned name,
// or the first line of the command when the file gave none.
func snippetImportedName(entry snippetimport.Entry, command string) string {
	if name := cleanSnippetText(entry.Name, maxSnippetName); name != "" {
		return name
	}
	for _, line := range strings.Split(command, "\n") {
		if name := cleanSnippetText(line, maxSnippetName); name != "" {
			return name
		}
	}
	return ""
}

func (state *State) applySnippetImport(parsed snippetimport.Result) (imported, skipped int) {
	form := &state.snippets
	skipped = parsed.Skipped
	existing := make(map[string]struct{}, len(form.list)+len(parsed.Entries))
	for index := range form.list {
		existing[form.list[index].Command] = struct{}{}
	}
	first := -1
	for _, item := range parsed.Entries {
		command := sanitizeSnippetCommand(item.Command)
		if strings.TrimSpace(command) == "" || len(command) > maxSnippetCommand {
			skipped++
			continue
		}
		if _, duplicate := existing[command]; duplicate {
			skipped++
			continue
		}
		name := snippetImportedName(item, command)
		if name == "" {
			skipped++
			continue
		}
		candidate := snippet{
			Name:    name,
			Command: command,
			Group:   cleanSnippetGroup(item.Group),
			Run:     item.Run,
			Lines:   item.Lines,
			Icon:    snippetIconFrom(item.Icon),
		}
		if item.Shortcut != "" {
			if chord, ok := snippetimport.ParseChord(item.Shortcut); ok && validForSnippet(chord) &&
				state.chordOwner(chord, -1) == "" && !snippetChordTaken(form.list, chord) {
				candidate.Shortcut = chord
			}
		}
		order := len(form.list)
		if !snippetRecordFits(candidate, order) {
			skipped++
			continue
		}
		form.list = append(form.list, candidate)
		existing[command] = struct{}{}
		if first < 0 {
			first = order
		}
		imported++
	}
	if imported == 0 {
		return 0, skipped
	}
	if form.inline.draft {
		state.stashInlineSnippetDraft()
		form.inline.draft = false
	}
	form.selected = first
	form.selectedFolder = form.list[first].Group
	form.showSnippet(first)
	state.snippetTreeExpandAncestors(form.list[first].Group)
	state.refreshSnippets()
	state.save()
	return imported, skipped
}

func snippetChordTaken(list []snippet, chord keymap.Chord) bool {
	for index := range list {
		if list[index].Shortcut == chord {
			return true
		}
	}
	return false
}

// exportSnippets writes every saved snippet to a Motty exchange file so it can
// be backed up or imported elsewhere.
func (state *State) exportSnippets() {
	state.flushInlineSnippetSave()
	m := state.messages.Tools
	title := m.SnippetExportPickerTitle
	form := &state.snippets
	if len(form.list) == 0 {
		state.showActionInfo(title, m.SnippetExportNothing)
		return
	}
	document := snippetExportDocument{
		Format:   snippetimport.MottyFormat,
		Version:  snippetimport.MottyVersion,
		Snippets: make([]snippetExportEntry, 0, len(form.list)),
	}
	for index := range form.list {
		entry := form.list[index]
		document.Snippets = append(document.Snippets, snippetExportEntry{
			Name:     entry.Name,
			Command:  entry.Command,
			Group:    entry.Group,
			Run:      entry.Run,
			Lines:    entry.Lines,
			Icon:     entry.Icon.saved(),
			Shortcut: snippetimport.ChordText(entry.Shortcut),
		})
	}
	data, err := json.MarshalIndent(document, "", "  ")
	if err != nil {
		state.showFileSaveFailure(title, err)
		return
	}
	data = append(data, '\n')
	path, err := state.options.SaveFile(app.SaveFileOptions{
		Title: title, SuggestedName: "motty-snippets.json", DefaultExtension: "json",
		Filters: []app.FileFilter{{Name: m.SnippetJSONFilter, Pattern: "*.json"}},
	})
	if errors.Is(err, app.ErrCanceled) || err == nil && path == "" {
		return
	}
	if err != nil {
		state.showActionFailure(title, err, state.messages.ActionFeedback.FilePickerFailed)
		return
	}
	if err := writePrivateAtomic(path, data); err != nil {
		state.showFileSaveFailure(title, err)
		return
	}
	state.showActionInfo(title, fmt.Sprintf(m.SnippetExportResultFmt, len(form.list)))
}
