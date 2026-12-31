package workbench

import (
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

type noteMode string

const (
	noteSource  noteMode = "source"
	notePreview noteMode = "preview"
	noteSplit   noteMode = "split"
)

// A linked text file always opens as source. Keep the user's Markdown
// preference intact when switching back to a library note.
func (n *notesUI) sourceLanguage() string {
	if n.noteDraft == nil || n.draft.Link == nil || isMarkdownName(n.draft.Link.Path) {
		return "markdown"
	}
	if lang := documentLanguage(n.draft.Link.Path); lang != "" {
		return lang
	}
	return "text"
}

func (n *notesUI) displayMode() noteMode {
	if n.sourceLanguage() != "markdown" {
		return noteSource
	}
	return n.view.mode
}

type noteViewState struct {
	splitScroll                                          noteSplitScroll
	codeActions                                          noteCodeActions
	previewSelect                                        ui.TextSelection
	previewSource                                        string
	pointer                                              gfx.Point
	pointerValid                                         bool
	tagsExpanded                                         bool
	hostPickerCollapsed                                  map[string]bool
	hostPicker                                           noteHostPicker
	tagTokens                                            map[string]int
	tokenTags                                            map[int]string
	tagQuery                                             string
	returnFocus                                          gfx.ID
	treeFolderSelection                                  bool
	mode                                                 noteMode
	width                                                float32
	collapsed                                            bool
	expanded                                             map[string]bool
	searchOpen, drawer                                   bool
	treeBounds, workspace, documentBounds, overlayAnchor gfx.Rect
	// overlayFrom is the control the open menu or popup hangs under, found by
	// its identity each paint; without one the overlay hangs at overlayAnchor,
	// the point a context menu was opened at.
	overlayFrom              gfx.ID
	listArea                 components.ScrollArea
	treeScratch              noteTreeScratch
	noteTokens, folderTokens map[string]int
	tokenNotes, tokenFolders map[int]string
	// selection holds the notes chosen in the tree by Shift/Primary click or
	// keys. The tree keys them by noteTreeKey; resetNoteTreeSelection keeps it
	// in step with a programmatic single-note selection.
	selection               ui.Selection
	inlineID, inlineParent  string
	inlineFolder, inlineNew bool
	inline                  text.Editor
	focus                   gfx.ID
	outline                 noteOutline
	menu                    string
	menuID                  string
	menuFolder              bool
	popup                   string
	picker                  text.Editor
	// windowMode is the mode a note window opens in, remembered here because
	// every window is created fresh while the choice outlives it.
	windowMode noteMode
}

var (
	hitNoteTreeMore      = tree.ID(notesHits, "tree-more")
	hitNoteTreeToggle    = tree.ID(notesHits, "tree-toggle")
	hitNoteSearchToggle  = tree.ID(notesHits, "search-toggle")
	hitNoteExpandAll     = tree.ID(notesHits, "expand-all")
	hitNoteRename        = tree.ID(notesHits, "rename")
	hitNoteInline        = tree.ID(notesHits, "inline")
	hitNoteDismiss       = tree.ID(notesHits, "dismiss")
	hitNoteTagsOpen      = tree.ID(notesHits, "tags-open")
	hitNoteHostsOpen     = tree.ID(notesHits, "hosts-open")
	hitNotePicker        = tree.ID(notesHits, "picker")
	hitNoteTagSubmit     = tree.ID(notesHits, "tag-submit")
	hitNoteDrawerDismiss = tree.ID(notesHits, "drawer-dismiss")
	hitNoteModes         = tree.Sub(notesHits, tree.Name("mode-item"))
	hitNoteDisclosures   = tree.Sub(notesHits, tree.Name("disclosure"))
	hitNoteRowMore       = tree.Sub(notesHits, tree.Name("row-more"))
	hitNoteFolderMore    = tree.Sub(notesHits, tree.Name("folder-more"))
	hitNoteTagHints      = tree.Sub(notesHits, tree.Name("tag-hint"))
	hitNoteTagRows       = tree.Sub(notesHits, tree.Name("tag-row"))
	hitNoteTagRemove     = tree.Sub(notesHits, tree.Name("tag-remove"))
	hitNoteFormats       = tree.Sub(notesHits, tree.Name("format"))
)

func (s *State) noteTokens() {
	v := &s.notes.view
	if v.noteTokens == nil {
		v.noteTokens = map[string]int{}
		v.tokenNotes = map[int]string{}
		v.folderTokens = map[string]int{}
		v.tokenFolders = map[int]string{}
	}
	for _, n := range s.notes.list {
		if _, ok := v.noteTokens[n.ID]; !ok {
			i := len(v.noteTokens)
			v.noteTokens[n.ID] = i
			v.tokenNotes[i] = n.ID
		}
	}
	for _, n := range s.notes.folders {
		if _, ok := v.folderTokens[n.ID]; !ok {
			i := len(v.folderTokens)
			v.folderTokens[n.ID] = i
			v.tokenFolders[i] = n.ID
		}
	}
	if v.expanded == nil {
		v.expanded = map[string]bool{}
	}
	if v.width == 0 {
		v.width = 300
	}
	if v.mode == "" {
		v.mode = noteSource
	}
}
func (s *State) noteFolder(id string) (savedNoteFolder, bool) {
	for _, f := range s.notes.folders {
		if f.ID == id {
			return f, true
		}
	}
	return savedNoteFolder{}, false
}
func (s *State) noteOpenAncestors(n *notesUI, parent string) {
	seen := map[string]bool{}
	for parent != "" && !seen[parent] {
		seen[parent] = true
		n.view.expanded[parent] = true
		f, ok := s.noteFolder(parent)
		if !ok {
			break
		}
		parent = f.Parent
	}
}

// beginNoteInline starts renaming a folder or note in the tree of view n, or
// naming a new one.
func (s *State) beginNoteInline(n *notesUI, id string, folder, newItem bool) {
	if !s.flushNoteDraft() {
		return
	}
	v := &n.view
	v.inline = text.Editor{}
	v.inlineID = id
	v.inlineFolder = folder
	v.inlineNew = newItem
	v.inlineParent = n.folder
	v.searchOpen = false
	if n == &s.notes {
		n.query = text.Editor{}
	}
	if !newItem {
		if folder {
			f, _ := s.noteFolder(id)
			v.inline.Insert(f.Name)
			v.inlineParent = f.Parent
		} else if i := s.noteIndex(id); i >= 0 {
			v.inline.Insert(s.notes.list[i].Title)
			v.inlineParent = s.notes.list[i].Folder
		}
	}
	v.inline.SetSelection(text.Range{End: v.inline.RuneCount()})
	s.noteOpenAncestors(n, v.inlineParent)
	v.focus = hitNoteInline
}

// commitNoteInline applies the name of the folder or note being renamed in the
// tree of view n.
func (s *State) commitNoteInline(n *notesUI) bool {
	v := &n.view
	if v.inlineID == "" && !v.inlineNew {
		return true
	}
	if r, ok := v.inline.Composition(); ok && r.Start != r.End {
		return false
	}
	name := strings.TrimSpace(v.inline.String())
	if name == "" {
		n.error = s.noteText("Name cannot be empty.", "名称不能为空。", "Введите название.")
		return false
	}
	if v.inlineFolder {
		if v.inlineNew {
			f := savedNoteFolder{ID: noteID(), Name: name, Parent: v.inlineParent, Order: len(s.notes.folders)}
			s.notes.folders = append(s.notes.folders, f)
			n.folder = f.ID
			v.treeFolderSelection = true
			s.noteOpenAncestors(n, f.ID)
		} else {
			for i := range s.notes.folders {
				if s.notes.folders[i].ID == v.inlineID {
					s.notes.folders[i].Name = name
				}
			}
		}
	} else if i := s.noteIndex(v.inlineID); i >= 0 {
		if n == &s.notes {
			if !s.selectNote(v.inlineID) {
				return false
			}
		} else if !s.selectNoteSidebarContent(n, v.inlineID) {
			return false
		}
		buffer := s.noteBuffer(v.inlineID)
		buffer.title.SetSelection(text.Range{End: buffer.title.RuneCount()})
		buffer.title.Insert(name)
		s.flushNoteBuffer(v.inlineID, buffer)
	}
	v.inlineID = ""
	v.inlineNew = false
	n.error = ""
	s.noteTokens()
	s.save()
	return true
}

func (s *State) noteViewClick(id gfx.ID) bool {
	n, v := s.noteContent(), &s.noteContent().view
	if id == hitNoteDismiss {
		v.menu = ""
		v.popup = ""
		v.focus = v.returnFocus
		return true
	}
	if id == hitNoteDrawerDismiss {
		v.drawer = false
		return true
	}
	if v.menu == "note" || v.menu == "folder" {
		switch id {
		case hitNoteRename, hitNotePin, hitNoteDelete, hitNoteExport, hitNoteFolderRemove, hitNoteAdd, hitNoteFolderAdd, hitNoteImport, hitNoteLinkFile, hitNoteLinkUnlink, hitNoteLinkFolder, hitNoteFolderUnlink:
			if v.menuFolder {
				n.folder = v.menuID

			} else if !(id == hitNoteDelete && s.noteSelectedCount(n) > 1) && !s.selectNote(v.menuID) {
				return true
			}
		}
	}
	v.menu = ""
	if s.clickNoteLink(id) {
		return true
	}
	switch id {
	case hitNoteOutline:
		n.openNoteOutline()
	case hitNoteTreeMore:
		v.menu = "tree"
		v.overlayFrom = id
	case hitNoteTreeToggle:
		if v.workspace.Width < v.width+480 {
			v.drawer = !v.drawer
		} else {
			v.collapsed = !v.collapsed
		}
		s.save()
	case hitNoteSearchToggle:
		v.searchOpen = !v.searchOpen
		if v.searchOpen {
			v.focus = hitNoteSearch
		} else {
			n.query = text.Editor{}
		}
	case hitNoteExpandAll:
		expand := s.noteCanExpandAll()
		for _, f := range n.folders {
			v.expanded[f.ID] = expand
		}
		s.save()
	case hitNoteTagsExpand:
		v.tagsExpanded = !v.tagsExpanded
	case hitNoteTagsOpen:
		v.overlayFrom = id
		v.tagQuery = ""
		v.returnFocus = hitNoteTagsOpen
		v.popup = "tags"
		v.picker = text.Editor{}
		v.focus = hitNotePicker
	case hitNoteHostsOpen:
		v.overlayFrom = id
		v.tagQuery = ""
		v.returnFocus = hitNoteHostsOpen
		v.popup = "hosts"
		v.picker = text.Editor{}
		v.focus = hitNotePicker
	case hitNoteTagSubmit:
		if _, composing := v.picker.Composition(); composing {
			return true
		}
		tags := noteWords(n.tags.String())
		for _, tag := range noteWords(v.picker.String()) {
			if !slices.Contains(tags, tag) {
				tags = append(tags, tag)
			}
		}
		s.setNoteTags(tags)
		v.picker = text.Editor{}
		v.focus = hitNotePicker
	case hitNoteRename:
		s.beginNoteInline(n, v.menuID, v.menuFolder, false)
	default:
		if token, ok := id.In(hitNoteGroupSelect); ok {
			if path, exists := v.tokenTags[token]; exists {
				s.toggleNoteGroup(path)
			}
			return true
		}
		if token, ok := id.In(hitNoteHostGroups); ok {
			if path, exists := v.tokenTags[token]; exists && strings.TrimSpace(v.picker.String()) == "" {
				if v.hostPickerCollapsed == nil {
					v.hostPickerCollapsed = map[string]bool{}
				}
				v.hostPickerCollapsed[path] = !v.hostPickerCollapsed[path]
			}
			return true
		}
		if i, ok := id.In(hitNoteModes); ok {
			v.mode = []noteMode{noteSource, notePreview, noteSplit}[min(i, 2)]
			v.focus = hitNoteBody
			if v.mode == notePreview {
				v.focus = id
			}
			if n.windowView {
				s.notes.view.windowMode = v.mode
			}
			s.save()
			return true
		}
		if token, ok := id.In(hitNoteTagRows); ok {
			if tag, exists := v.tokenTags[token]; exists {
				s.toggleNoteTag(tag)
			}
			return true
		}
		if token, ok := id.In(hitNoteTagRemove); ok {
			if tag, exists := v.tokenTags[token]; exists {
				if path, special := parseNoteHostGroup(tag); special {
					s.removeNoteGroup(path)
					return true
				}
				if host, special := parseNoteHost(tag); special {
					s.replaceNoteTagEditor(removeNoteHost(noteWords(n.tags.String()), host.CatalogID))
					s.save()
					return true
				}
				tags := noteWords(n.tags.String())
				if at := slices.Index(tags, tag); at >= 0 {
					s.setNoteTags(slices.Delete(tags, at, at+1))
				}
			}
			return true
		}
		if i, ok := id.In(hitNoteFormats); ok {
			s.formatNote(i)
			return true
		}
		if token, ok := id.In(hitNoteDisclosures); ok {
			folder := v.tokenFolders[token]
			v.expanded[folder] = !v.expanded[folder]
			s.save()
			return true
		}
		if token, ok := id.In(hitNoteRowMore); ok {
			v.menu = "note"
			noteID := v.tokenNotes[token]
			v.menuID = noteID
			v.menuFolder = false
			v.overlayFrom = id
			s.noteMenuTarget(n, noteID, false)
			return true
		}
		if token, ok := id.In(hitNoteFolderMore); ok {
			v.menu = "folder"
			folder := v.tokenFolders[token]
			v.menuID = folder
			v.menuFolder = true
			v.overlayFrom = id
			n.folder = folder
			v.treeFolderSelection = true
			s.save()
			return true
		}
		if token, ok := id.In(hitNoteRows); ok {
			if s.selectNote(v.tokenNotes[token]) {
				v.treeFolderSelection = false
				if at := s.noteIndex(s.noteContent().selected); at >= 0 {
					n.folder = n.list[at].Folder
				}
				v.drawer = false
				v.focus = hitNoteBody
			}
			return true
		}
		if token, ok := id.In(hitNoteFolderRows); ok {
			n.folder = v.tokenFolders[token]
			v.treeFolderSelection = true
			s.save()
			return true
		}
		return false
	}
	return true
}

func (s *State) savedNotesView() savedNoteView {
	v := &s.notes.view
	expanded := []string{}
	for id, open := range v.expanded {
		if open {
			expanded = append(expanded, id)
		}
	}
	slices.Sort(expanded)
	return savedNoteView{Selected: s.notes.selected, Folder: s.notes.folder, Mode: v.mode, WindowMode: v.windowMode, Width: v.width, Collapsed: v.collapsed, Expanded: expanded}
}
func (s *State) restoreNotesView(saved savedNoteView) {
	v := &s.notes.view
	v.mode = saved.Mode
	if v.mode != noteSource && v.mode != notePreview && v.mode != noteSplit {
		v.mode = noteSource
	}
	v.windowMode = saved.WindowMode
	if v.windowMode != noteSource && v.windowMode != notePreview && v.windowMode != noteSplit {
		v.windowMode = noteSource
	}
	v.width = saved.Width
	if v.width == 0 {
		v.width = 300
	}
	v.width = min(max(v.width, 160), 520)
	v.collapsed = saved.Collapsed
	v.expanded = map[string]bool{}
	for _, id := range saved.Expanded {
		v.expanded[id] = true
	}
}

// noteWindowMode is the mode a new note window opens in: the one last chosen
// in a note window, or source before the user has chosen one.
func (s *State) noteWindowMode() noteMode {
	switch m := s.notes.view.windowMode; m {
	case noteSource, notePreview, noteSplit:
		return m
	default:
		return noteSource
	}
}

func (s *State) noteCanExpandAll() bool {
	for _, folder := range s.notes.folders {
		if !s.notes.view.expanded[folder.ID] {
			return true
		}
	}
	return false
}
func (s *State) noteExpandLabel() string {
	if s.noteCanExpandAll() || len(s.notes.folders) == 0 {
		return s.noteText("Expand all", "展开全部", "Развернуть всё")
	}
	return s.noteText("Collapse all", "收起全部", "Свернуть всё")
}
