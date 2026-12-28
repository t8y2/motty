package workbench

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"motty/internal/configstore"
)

func (s *State) importNotes() {
	if !s.flushNoteDraft() {
		return
	}
	if s.options.PickFiles != nil {
		s.importNotesPicked()
		return
	}
	paths, err := s.options.OpenFiles(app.OpenFileOptions{Title: s.noteText("Import Markdown", "导入 Markdown", "Импорт Markdown"), AllowMultiple: true})
	if errors.Is(err, app.ErrCanceled) {
		return
	}
	if err != nil {
		s.notes.error = err.Error()
		return
	}
	var imported []savedNote
	for _, path := range paths {
		f, err := os.Open(path)
		if err != nil {
			s.notes.error = err.Error()
			return
		}
		body, err := io.ReadAll(io.LimitReader(f, configstore.MaxPayload+1))
		f.Close()
		if err != nil {
			s.notes.error = err.Error()
			return
		}
		var ok bool
		if imported, ok = s.addImportedNote(imported, filepath.Base(path), body); !ok {
			return
		}
	}
	s.notes.list = append(s.notes.list, imported...)
	s.save()
	if len(imported) > 0 {
		s.selectNote(imported[0].ID)
	}
}

// importNotesPicked reads the Markdown files a page picked. A page grants the
// chosen contents, so the note is built from those bytes; its title comes from
// the file name as on the desktop.
func (s *State) importNotesPicked() {
	err := s.options.PickFiles(app.OpenFileOptions{Title: s.noteText("Import Markdown", "导入 Markdown", "Импорт Markdown"), AllowMultiple: true}, func(files []app.FileRef, err error) {
		s.aiPost(func(state *State) {
			if errors.Is(err, app.ErrCanceled) || err == nil && len(files) == 0 {
				return
			}
			if err != nil {
				state.notes.error = err.Error()
				return
			}
			var imported []savedNote
			var read func(index int)
			read = func(index int) {
				if index >= len(files) {
					state.applyImportedNotes(imported)
					return
				}
				file := files[index]
				if file.IsDir() {
					state.notes.error = state.noteText("Markdown must be UTF-8.", "Markdown 文件必须使用 UTF-8 编码。", "Файл Markdown должен быть в кодировке UTF-8.")
					return
				}
				file.ReadAll(func(body []byte, readErr error) {
					if readErr != nil {
						state.notes.error = readErr.Error()
						return
					}
					var ok bool
					if imported, ok = state.addImportedNote(imported, file.Name(), body); !ok {
						return
					}
					read(index + 1)
				})
			}
			read(0)
		})
	})
	if err != nil {
		s.notes.error = err.Error()
	}
}

// addImportedNote validates one Markdown file and appends its note. ok is false
// when the file cannot be imported; the note list's error says why.
func (s *State) addImportedNote(imported []savedNote, name string, body []byte) ([]savedNote, bool) {
	if !utf8.Valid(body) {
		s.notes.error = s.noteText("Markdown must be UTF-8.", "Markdown 文件必须使用 UTF-8 编码。", "Файл Markdown должен быть в кодировке UTF-8.")
		return imported, false
	}
	now := s.options.WallNow().UTC().Format(time.RFC3339Nano)
	note := savedNote{Revision: noteID(), ID: noteID(), Title: strings.TrimSuffix(strings.TrimSuffix(name, ".md"), filepath.Ext(name)), Body: strings.TrimPrefix(string(body), "\ufeff"), Folder: s.notes.folder, Created: now, Updated: now, Order: len(s.notes.list) + len(imported)}
	if len(mustNoteJSON(recordPayload{Data: mustNoteJSON(note)})) > configstore.MaxPayload {
		s.notes.error = s.noteText("Imported note exceeds 1 MiB; no files imported.", "导入笔记超过 1 MiB，未导入任何文件。", "Размер заметки превышает 1 МиБ. Файлы не импортированы.")
		return imported, false
	}
	return append(imported, note), true
}

func (s *State) applyImportedNotes(imported []savedNote) {
	s.notes.list = append(s.notes.list, imported...)
	s.save()
	if len(imported) > 0 {
		s.selectNote(imported[0].ID)
	}
}
func noteFilename(v string) string {
	v = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || strings.ContainsRune(`/\:*?"<>|`, r) {
			return '_'
		}
		return r
	}, v)
	v = strings.Trim(strings.TrimSpace(v), ". ")
	if v == "" {
		v = "Untitled"
	}
	if len(v) > 120 {
		v = strings.ToValidUTF8(v[:120], "")
	}
	return v
}
func (s *State) notesZIP() ([]byte, error) {
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	used := map[string]bool{}
	for _, note := range s.notes.list {
		var dirs []string
		seen := map[string]bool{}
		id := note.Folder
		for id != "" && !seen[id] {
			seen[id] = true
			next := ""
			for _, f := range s.notes.folders {
				if f.ID == id {
					dirs = append([]string{noteFilename(f.Name)}, dirs...)
					next = f.Parent
					break
				}
			}
			id = next
		}
		base := strings.Join(append(dirs, noteFilename(note.Title)), "/")
		name := base + ".md"
		for i := 2; used[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s (%d).md", base, i)
		}
		used[strings.ToLower(name)] = true
		w, err := z.Create(name)
		if err != nil {
			return nil, err
		}
		if _, err = io.WriteString(w, note.Body); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// exportNotesFor exports the note view n shows, or every note as a ZIP when
// all is set.
func (s *State) exportNotesFor(n *notesUI, all bool) {
	if !s.flushNoteDraft() {
		return
	}
	s.save()
	var data []byte
	var err error
	name := "notes.zip"
	if all {
		data, err = s.notesZIP()
	} else {
		i := s.noteIndex(n.selected)
		if i < 0 {
			return
		}
		note := s.notes.list[i]
		name = noteFilename(note.Title) + ".md"
		data = []byte(note.Body)
	}
	if err != nil {
		n.error = err.Error()
		return
	}
	s.saveFileContent(app.SaveFileOptions{Title: s.noteText("Export notes", "导出笔记", "Экспорт заметок"), SuggestedName: name}, data, func(_ string, err error) {
		if err != nil {
			n.error = err.Error()
		}
	})
}
