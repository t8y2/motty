package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"motty/internal/i18n"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/markdown"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

type savedNoteView struct {
	Mode      noteMode `json:"mode,omitempty"`
	Width     float32  `json:"width,omitempty"`
	Collapsed bool     `json:"collapsed,omitempty"`
	Expanded  []string `json:"expanded,omitempty"`
	Panel     bool     `json:"panel,omitempty"`
	Selected  string   `json:"selected,omitempty"`
	Folder    string   `json:"folder,omitempty"`
	// WindowMode is the mode a note window opens in: the one last chosen in a
	// note window, which is its own choice, not the library's.
	WindowMode noteMode `json:"window_mode,omitempty"`
}

type savedNote struct {
	ID      string   `json:"id"`
	Title   string   `json:"title"`
	Body    string   `json:"body"`
	Folder  string   `json:"folder,omitempty"`
	Tags    []string `json:"tags,omitempty"`
	Pinned  bool     `json:"pinned,omitempty"`
	Order   int      `json:"order,omitempty"`
	Created string   `json:"created"`
	Updated string   `json:"updated"`
	// Ancestors name earlier body revisions, allowing sync to distinguish an
	// ordinary later edit from two edits made independently on different devices.
	Revision  string   `json:"revision"`
	Ancestors []string `json:"ancestors,omitempty"`
	// Link names the local file the note's text lives in. Such a note is kept
	// in this device's own state, not in the shared records, because the path
	// means nothing elsewhere; Body is then the last text seen in the file.
	Link *noteLink `json:"link,omitempty"`
}

// noteLink is where a linked note's text is stored.
type noteLink struct {
	// WriteBase is the disk body fingerprint before a committed library edit.
	// It preserves pending text across restarts if the later file write fails.
	WriteBase string `json:"write_base,omitempty"`
	Path      string `json:"path"`
	// Tree is the linked folder this note's file belongs to, or empty for a file
	// linked on its own. The folder's own link follows its files.
	Tree string `json:"tree,omitempty"`
}
type savedNoteFolder struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Parent string `json:"parent,omitempty"`
	Order  int    `json:"order,omitempty"`
	// Link ties the folder to a directory on disk. Like a linked note it is kept
	// in this device's own state, never in shared records.
	Link *noteFolderLink `json:"link,omitempty"`
}

// noteFolderLink is the directory a folder mirrors.
type noteFolderLink struct {
	Path string `json:"path"`
	// Root marks the directory the user linked; the folders below it are found by
	// reading it.
	Root bool `json:"root,omitempty"`
	// Hidden are files, as paths below the root, that the user removed from Motty
	// and that must not come back when the directory is read again.
	Hidden []string `json:"hidden,omitempty"`
}
type notesUI struct {
	editing       noteEditing
	previewLayout notePreviewLayout
	*noteDraft
	input      app.TextInput
	drafts     map[string]*noteDraft
	windowView bool
	viewport   gfx.Rect
	selection  noteEditorSelection

	groupJobs []*noteGroupJob

	hostRefreshNeeded                       bool
	hostScanRunning, hostScanAgain          bool
	hostUpdates                             []noteHostUpdate
	view                                    noteViewState
	list                                    []savedNote
	folders                                 []savedNoteFolder
	selected, folder                        string
	query                                   text.Editor
	sideAll                                 bool
	error                                   string
	errorSelection                          ui.TextSelectionState // what the user selected of error, to copy it
	saveDetail                              string
	code                                    components.CodeEditor
	doc                                     markdown.Document
	rendered                                components.MarkdownView
	previewScroll                           float32
	confirm                                 string
	listBounds, sourceBounds, previewBounds gfx.Rect
	previewHeight                           float32
	// previewSeek applies previewScroll to the page's scroll area once, after a
	// program changed the position; the page owns the wheel.
	previewSeek bool
	// page is the views the page declares for this note: its tree, its
	// splitters and the fields bound to the editors above.
	page         notePageUI
	images       []noteImage
	assets       map[string]gfx.Bitmap
	assetVersion uint64
	// mermaid draws the note's mermaid blocks in the preview.
	mermaid        *mermaidDiagrams
	imagePath      string
	imageSource    string
	imageToken     uint64
	followConflict string
	imageCancel    context.CancelFunc
}
type noteRow struct {
	id     string
	folder bool
	bounds gfx.Rect
}

var notesHits = tree.Feature("notes")
var (
	hitNotes            = tree.ID(shellHits, "notes")
	hitNotesPanel       = tree.ID(notesHits, "panel")
	hitNoteAdd          = tree.ID(notesHits, "add")
	hitNoteTitle        = tree.ID(notesHits, "title")
	hitNoteBody         = tree.ID(notesHits, "body")
	hitNoteTags         = tree.ID(notesHits, "tags")
	hitNoteSearch       = tree.ID(notesHits, "search")
	hitNoteFolderAdd    = tree.ID(notesHits, "folder-add")
	hitNoteFolderRemove = tree.ID(notesHits, "folder-remove")
	hitNoteDelete       = tree.ID(notesHits, "delete")
	hitNotePin          = tree.ID(notesHits, "pin")
	hitNoteImport       = tree.ID(notesHits, "import")
	hitNoteExport       = tree.ID(notesHits, "export")
	hitNoteExportAll    = tree.ID(notesHits, "export-all")
	hitNoteConfirm      = tree.ID(notesHits, "confirm")
	hitNoteDeleteAll    = tree.ID(notesHits, "delete-all")
	hitNoteCancel       = tree.ID(notesHits, "cancel")
	hitNoteRows         = tree.Sub(notesHits, tree.Name("row"))
	hitNoteFolderRows   = tree.Sub(notesHits, tree.Name("folder"))
	hitNoteHostRows     = tree.Sub(notesHits, tree.Name("host"))
)

func (s *State) noteText(en, zh, ru string) string {
	switch s.language {
	case i18n.Russian:
		return ru
	case i18n.Chinese:
		return zh
	}
	return en
}

// noteSaveFailure describes a storage refusal in the current interface language.
func (s *State) noteSaveFailure() string {
	return s.noteText("Unable to save notes; changes retained in this window.", "无法保存笔记，更改已保留在此窗口中。", "Не удалось сохранить заметки. Изменения остались в этом окне.")
}

// noteNotice resolves a storage refusal at paint time. A draft's own
// validation problem still takes precedence, and storage failures do not
// overwrite unrelated view errors.
func (s *State) noteNotice(n *notesUI) (message, detail string) {
	if n.noteDraft != nil && n.problem != "" {
		return n.problem, ""
	}
	// The library, sidebar and note windows save the same snapshot, including
	// folder changes that don't belong to any one editor.
	if detail := s.notes.saveDetail; detail != "" {
		return s.noteSaveFailure(), detail
	}
	return n.error, ""
}

// logNoteSaveFailure puts the store's refusal in the diagnostics log. The
// notice names the cause on screen, but a report that arrives after the window
// is gone can only be traced through the log.
func (s *State) logNoteSaveFailure(err error) {
	if s.options.Log == nil {
		return
	}
	fmt.Fprintf(s.options.Log, "motty: notes: save refused: %v\n", err)
}

func noteID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}
func noteHash(body string) string { h := sha256.Sum256([]byte(body)); return hex.EncodeToString(h[:]) }
func (s *State) noteIndex(id string) int {
	return slices.IndexFunc(s.notes.list, func(n savedNote) bool { return n.ID == id })
}
func (s *State) noteEditor(id gfx.ID) *text.Editor {
	return s.noteViewEditor(s.noteContent(), id, true)
}
func (s *State) noteViewEditor(n *notesUI, id gfx.ID, activate bool) *text.Editor {
	if s.noteSidebarVisible() {
		if id == hitNoteSearch {
			return &s.noteSidebarState().content.query
		}
		// The panel edits the note it shows; the library's page is not on screen.
		if n != &s.noteSidebarState().content {
			return nil
		}
	}
	if !s.notesVisible() || n.confirm != "" {
		return nil
	}
	if id == hitNoteInline && (n.view.inlineID != "" || n.view.inlineNew) {
		return &n.view.inline
	}
	if n.view.popup != "" {
		if id == hitNotePicker {
			return &n.view.picker
		}
		return nil
	}
	if n.view.menu != "" {
		return nil
	}
	if !n.windowView && (s.modal != modalNone || (s.activeSection != sectionNotes && !(s.notesPanelOpen() && s.activeSection == sectionTerminal))) {
		return nil
	}
	switch id {
	case hitNoteSearch:
		return &n.query
	}
	if n.selected == "" {
		return nil
	}
	switch id {
	case hitNoteTitle:
		if activate && !s.activateNoteView(n) || !activate && n.owner != n && n.composing() {
			return nil
		}
		return &n.title
	case hitNoteBody:
		if n.windowView && n.displayMode() == notePreview {
			return nil
		}
		if activate && !s.activateNoteView(n) || !activate && n.owner != n && n.composing() {
			return nil
		}
		s.configureNoteEditor(&n.body)
		return &n.body
	case hitNoteTags:
		if activate && !s.activateNoteView(n) || !activate && n.owner != n && n.composing() {
			return nil
		}
		return &n.tags
	}
	return nil
}
func (s *State) noteComposing() bool {
	if s.notes.noteDraft == nil {
		s.notes.noteDraft = &noteDraft{}
	}
	for _, d := range s.noteDrafts() {
		if d.composing() {
			return true
		}
	}
	return false
}

func noteWords(v string) []string {
	var out []string
	for _, w := range strings.Split(v, ",") {
		w = strings.TrimSpace(w)
		if w != "" && !slices.Contains(out, w) {
			out = append(out, w)
		}
	}
	return out
}
func (s *State) flushNoteDraft() bool {
	s.runNoteGroupJobs()
	ok := true
	for id, draft := range s.noteDrafts() {
		if id != "" && !s.flushNoteBuffer(id, draft) {
			if draft == s.notes.noteDraft {
				s.notes.error = draft.problem
			}
			ok = false
		}
	}
	return ok
}
func (s *State) flushNoteBuffer(id string, buffer *noteDraft) bool {
	n := buffer
	i := s.noteIndex(id)
	if i < 0 {
		return true
	}
	if buffer.composing() {
		return false
	}
	next := s.notes.list[i]
	if n.conflictSuffix != "" {
		sel := n.title.Selection()
		n.title.MoveTo(n.title.RuneCount(), false)
		n.title.Insert(n.conflictSuffix)
		n.title.SetSelection(sel)
		n.conflictSuffix = ""
	}
	next.Title = n.title.String()
	next.Body = n.bodyForSave()
	next.Tags = noteWords(n.tags.String())
	rememberEditorBody := func() {
		if n.crlf {
			n.editorBodyBaseline = n.body.String()
		}
	}
	if next.Title == n.draft.Title && next.Body == n.draft.Body && slices.Equal(next.Tags, n.draft.Tags) {
		rememberEditorBody()
		return true
	}
	var err error
	next, err = prepareNoteUpdate(n.draft, next, s.options.WallNow())
	if err != nil {
		buffer.problem = s.noteText("Note exceeds the 1 MiB record limit; draft retained.", "笔记超过 1 MiB 记录上限，草稿已保留。", "Заметка превышает лимит в 1 МиБ. Черновик сохранён.")
		return false
	}
	if next.Link != nil && next.Body != n.draft.Body {
		s.noteLinkWrite(next)
	}
	s.notes.list[i] = next
	n.draft = next
	rememberEditorBody()
	buffer.problem = ""
	return true
}
func mustNoteJSON(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

// addNote appends an empty note and opens it in the view that asked for it:
// the library selects it, the panel beside the terminals shows it without
// moving the library's selection. Both focus its title so the next keystroke
// names it, and the panel starts a new note in source mode because there is
// nothing to preview yet.
//
// The panel shows the active host's notes unless the user asked for all of
// them, so a note written there while it does belongs to that host: it is
// linked to it, and stays in the list it was written in. Only a terminal with
// no saved host, whose notes the filter could never show, shows all of them.
func (s *State) addNote(n *notesUI) {
	if !s.flushNoteDraft() {
		return
	}
	now := s.options.WallNow().UTC().Format(time.RFC3339Nano)
	entry := savedNote{Revision: noteID(), ID: noteID(), Folder: n.folder, Order: len(s.notes.list), Created: now, Updated: now}
	if n != &s.notes && !n.sideAll {
		if host, ok := s.noteSidebarHost(); ok {
			entry.Tags = []string{encodeNoteHost(host)}
		} else {
			n.sideAll = true
		}
	}
	s.newLinkedNote(&entry)
	s.notes.list = append(s.notes.list, entry)
	if n == &s.notes {
		s.selectNoteWithoutSave(entry.ID)
		n.view.treeFolderSelection = false
		n.view.drawer = false
		s.noteOpenAncestors(n, entry.Folder)
	} else {
		n.selected = entry.ID
		n.view.mode = noteSource
		n.setPreviewScroll(0)
		n.view.clearPreviewSelection()
		s.resetNoteTreeSelection(n, entry.ID)
		s.syncNoteSidebarContent(n)
	}
	n.view.focus = hitNoteTitle
	s.save()
}

func (s *State) selectNote(id string) bool {
	if !s.flushNoteDraft() {
		return false
	}
	// A store that refuses this save must not lock the library. The flush above
	// moved every draft into the list, each note keeps its own draft, and the
	// notice over the editor names the refusal and its cause. Switching still
	// lets the user work and retry instead of leaving every entry dead.
	s.save()
	if s.notes.selected != id {
		s.selectNoteWithoutSave(id)
	}
	return true
}
func (s *State) restoreMainNotes(list []savedNote, folders []savedNoteFolder) {
	n := &s.notes
	n.hostRefreshNeeded = true
	dirty := n.selected != "" && (n.title.String() != n.draft.Title || n.bodyChanged() || !slices.Equal(noteWords(n.tags.String()), n.draft.Tags))
	var baseline *savedNote
	if s.hasSaved() {
		for i := range s.lastSaved().Notes {
			if s.lastSaved().Notes[i].ID == n.selected {
				normalized := s.normalizeNoteHosts(s.lastSaved().Notes[i])
				baseline = &normalized
				break
			}
		}
		if n.selected != "" && (baseline == nil || string(mustNoteJSON(*baseline)) != string(mustNoteJSON(n.draft))) {
			dirty = true
		}
	}
	old := n.draft
	n.list = make([]savedNote, len(list))
	for i, note := range list {
		n.list[i] = s.normalizeNoteHosts(note)
	}
	n.folders = append([]savedNoteFolder(nil), folders...)
	if dirty {
		at := s.noteIndex(n.selected)
		if at < 0 && baseline == nil {
			n.list = append(n.list, old)
			return
		}
		if at < 0 || n.list[at].Body != old.Body || noteRevision(n.list[at]) != noteRevision(old) {
			old.Revision = noteID()
			old.Updated = s.options.WallNow().UTC().Format(time.RFC3339Nano)
			originalTitle := old.Title
			old = s.noteConflict(old)
			n.conflictSuffix = strings.TrimPrefix(old.Title, originalTitle)
			n.selected = old.ID
			n.draft = old
			if s.noteIndex(old.ID) < 0 {
				n.list = append(n.list, old)
			}
		} else {
			// Rebase unchanged metadata onto the refresh while retaining pending fields.
			incoming := n.list[at]
			base := old
			if baseline != nil {
				base = *baseline
			}
			if n.title.String() == base.Title && n.title.String() != incoming.Title {
				replaceNoteEditorValue(&n.title, incoming.Title)
			}
			if slices.Equal(noteWords(n.tags.String()), base.Tags) && !slices.Equal(base.Tags, incoming.Tags) {
				replaceNoteEditorValue(&n.tags, strings.Join(incoming.Tags, ", "))
			}
			if old.Pinned != base.Pinned {
				incoming.Pinned = old.Pinned
			}
			if old.Folder != base.Folder {
				incoming.Folder = old.Folder
			}
			if old.Order != base.Order {
				incoming.Order = old.Order
			}
			n.list[at] = incoming
			n.draft = incoming
		}
		return
	}
	id := n.selected
	if n.followConflict != "" {
		id = n.followConflict
		n.followConflict = ""
	}
	if s.noteIndex(id) < 0 {
		id = ""
	}
	if i := s.noteIndex(id); i >= 0 {
		n.noteDraft = s.noteBuffer(id)
		applyNoteIncoming(n.noteDraft, s.notes.list[i])
	}
	if id != n.selected {
		s.selectNoteWithoutSave(id)
	}
}
func (s *State) selectNoteWithoutSave(id string) {
	s.storeNoteSelection(id)
	s.resetNoteTreeSelection(&s.notes, id)
}

// storeNoteSelection makes id the library's edited note without changing the
// tree's multiple selection; the tree paths use it after updating their choice.
func (s *State) storeNoteSelection(id string) {
	if s.notes.noteDraft != nil {
		s.notes.captureNoteSelection()
		if s.notes.selected != id && s.notes.owner == &s.notes {
			s.notes.owner = nil
		}
	}
	if s.notes.selected != id {
		s.notes.view.tagsExpanded = false
	}
	s.notes.view.clearPreviewSelection()
	s.notes.view.tagTokens = nil
	s.notes.view.tokenTags = nil
	s.notes.view.popup = ""
	s.notes.view.picker = text.Editor{}
	s.notes.previewScroll = 0
	s.notes.code = components.CodeEditor{}
	s.notes.view.splitScroll = noteSplitScroll{}
	s.notes.view.codeActions.source = ""
	s.notes.view.codeActions.targets = nil
	s.notes.view.codeActions.copied = gfx.ID{}
	n := &s.notes
	if n.selected != id {
		n.clearNotePreview()
	} else {
		n.clearNoteImages()
	}
	n.selected = id
	n.noteDraft = s.noteBuffer(id)
	n.selection = noteEditorSelection{}
}

// The layout also owns the bitmaps handed to it by the image hooks.
func (n *notesUI) clearNotePreview() {
	n.clearNoteImages()
	n.mermaid.close()
	n.mermaid = nil
	n.previewLayout = notePreviewLayout{}
	n.doc = markdown.Document{}
	n.rendered = components.MarkdownView{}
}

func (s *State) autosaveNotes(c *gfx.Canvas) {
	s.autosaveNoteSidebars(c)
	if len(s.notes.groupJobs) > 0 && !s.noteComposing() {
		c.AfterPaint(func() { s.save() })
	}

	if s.notes.hostRefreshNeeded && (s.activeSection == sectionNotes || s.activeSection == sectionTerminal && s.notesPanelOpen()) {
		c.AfterPaint(func() { s.refreshNoteHosts() })
	}
	if !s.noteComposing() && (len(s.notes.hostUpdates) > 0 || s.notes.hostScanAgain && !s.notes.hostScanRunning) {
		c.AfterPaint(func() { s.applyNoteHostUpdates() })
	}
	for id, n := range s.noteDrafts() {
		if id == "" || s.noteIndex(id) < 0 {
			continue
		}
		observed := n.title.String() + "\x00" + n.body.String() + "\x00" + n.tags.String()
		if observed != n.observed {
			n.observed, n.lastChange = observed, c.Now()
			c.RequestFrameIn(300 * time.Millisecond)
		} else if n.changed() && !n.composing() {
			if c.Now()-n.lastChange >= 300*time.Millisecond {
				c.AfterPaint(func() { s.save(); s.invalidateNoteViews() })
			} else {
				c.RequestFrameIn(300 * time.Millisecond)
			}
		}
	}

}
func (s *State) clickNotes(id gfx.ID) bool {
	if s.elevated {
		return false
	}
	s.noteTokens()
	n := &s.notes
	if id == hitNotes {
		if !s.flushNoteDraft() {
			return true
		}
		s.noteLinksRecheck()
		s.setActiveSection(sectionNotes)
		s.refreshNoteHosts()
		s.save()
		return true
	}
	if id == hitNotesPanel {
		v := s.noteSidebarState()
		if s.sidePanelDetached(sidePanelNotes) {
			s.closeDetachedSidePanel(sidePanelNotes)
			v.open = false
			v.stopCapture()
			s.fitWorkspaceTerminals(s.deck.ActiveWorkspace())
			s.save()
			return true
		}
		v.open = !s.notesPanelOpen()
		if v.open {
			s.revealBorderlessPanel(sidePanelNotes, s.deck.ActiveWorkspace())
			s.refreshNoteHosts()
			if s.moduleDefaultDetached(moduleNotesPanel) {
				s.detachSidePanelAt(sidePanelNotes, nil)
			}
		} else {
			v.stopCapture()
		}
		s.fitWorkspaceTerminals(s.deck.ActiveWorkspace())
		s.save()
		return true
	}
	if s.noteSidebarVisible() {
		return s.clickNoteSidebar(id)
	}

	if s.modalBlocksPanel() || (s.activeSection != sectionNotes && !(s.notesPanelOpen() && s.activeSection == sectionTerminal)) {
		return false
	}
	if n.confirm != "" {
		switch id {
		case hitNoteCancel:
			n.confirm = ""
		case hitNoteConfirm:
			s.deleteNoteSelection(n, false)
		case hitNoteDeleteAll:
			s.deleteNoteSelection(n, true)
		}
		return id.Scope() == notesHits
	}
	if s.clickNoteCodeCopy(id, n) {
		return true
	}
	if s.noteViewClick(id) {
		return true
	}
	switch id {
	case hitNoteAdd:
		s.addNote(n)
	case hitNoteDelete:
		if s.noteSelectedCount(n) > 0 {
			n.confirm = "note"
		}
	case hitNotePin:
		s.toggleNotePin(n)
	case hitNoteFolderAdd:
		s.beginNoteInline(n, "", true, true)
	case hitNoteFolderRemove:
		if n.folder != "" {
			n.confirm = "folder"
		}
	case hitNoteLoadImages:
		s.loadNoteImages()
	case hitNoteImport:
		s.importNotes()
	case hitNoteLinkFile:
		s.linkNotes()
	case hitNoteLinkFolder:
		s.linkFolder()
	case hitNoteFolderUnlink:
		s.noteFolderUnlink(n.folder)
	case hitNoteExport:
		s.exportNotesFor(n, false)
	case hitNoteExportAll:
		s.exportNotesFor(n, true)
	default:
		if i, ok := id.In(hitNoteLinks); ok {
			if url := n.rendered.Link(i); url != "" {
				if err := s.options.OpenURL(url); err != nil {
					n.error = err.Error()
				}
			}
			return true
		}
		if token, ok := id.In(hitNoteHostRows); ok {
			if catalogID, exists := n.view.tokenTags[token]; exists {
				s.toggleNoteHost(catalogID)
			}
			return true
		}
		return false
	}
	return true
}

// deleteNoteSelection carries out the deletion view n asked to confirm: the
// note it shows, or the folder it chose. Notes and folders belong to the shared
// library, whichever view asked.
func (s *State) deleteNoteSelection(n *notesUI, all bool) {
	if !s.flushNoteDraft() {
		return
	}
	clearSelection := func() {
		if n == &s.notes {
			s.selectNoteWithoutSave("")
			return
		}
		n.selected = ""
		n.noteDraft = &noteDraft{}
		n.clearNotePreview()
		n.view.clearPreviewSelection()
		s.resetNoteTreeSelection(n, "")
		if s.notes.selected != "" && s.noteIndex(s.notes.selected) < 0 {
			s.selectNoteWithoutSave("")
		}
	}
	if n.confirm == "note" {
		ids := s.noteSelectedIDs(n)
		doomed := map[string]bool{}
		for _, id := range ids {
			doomed[id] = true
		}
		s.noteHideMembers(doomed)
		s.notes.list = slices.DeleteFunc(s.notes.list, func(v savedNote) bool { return doomed[v.ID] })
		if n == &s.notes {
			s.selectNoteWithoutSave("")
		} else {
			if doomed[s.notes.selected] {
				s.selectNoteWithoutSave("")
			}
			if n.selected != "" && s.noteIndex(n.selected) < 0 {
				clearSelection()
			} else {
				s.resetNoteTreeSelection(n, n.selected)
			}
		}
	} else {
		folder := n.folder
		parent := ""
		for _, f := range s.notes.folders {
			if f.ID == folder {
				parent = f.Parent
			}
		}
		if all {
			descendants := map[string]bool{}
			for _, f := range s.notes.folders {
				if s.noteFolderWithin(f.ID, folder) {
					descendants[f.ID] = true
				}
			}
			doomed := map[string]bool{}
			for _, v := range s.notes.list {
				if s.noteFolderWithin(v.Folder, folder) {
					doomed[v.ID] = true
				}
			}
			s.noteHideMembers(doomed)
			s.notes.list = slices.DeleteFunc(s.notes.list, func(v savedNote) bool { return s.noteFolderWithin(v.Folder, folder) })
			s.notes.folders = slices.DeleteFunc(s.notes.folders, func(f savedNoteFolder) bool { return descendants[f.ID] })
		} else {
			for i := range s.notes.list {
				if s.notes.list[i].Folder == folder {
					s.notes.list[i].Folder = parent
				}
			}
			for i := range s.notes.folders {
				if s.notes.folders[i].Parent == folder {
					s.notes.folders[i].Parent = parent
				}
			}
			s.notes.folders = slices.DeleteFunc(s.notes.folders, func(f savedNoteFolder) bool { return f.ID == folder })
		}
		if n.selected != "" && s.noteIndex(n.selected) < 0 {
			clearSelection()
		} else if n != &s.notes && s.notes.selected != "" && s.noteIndex(s.notes.selected) < 0 {
			s.selectNoteWithoutSave("")
		}
		n.folder = parent
		if n != &s.notes && s.notes.folder == folder {
			s.notes.folder = parent
		}
		if n == &s.notes {
			s.resetNoteTreeSelection(n, s.notes.selected)
		} else if n.selected != "" && s.noteIndex(n.selected) >= 0 {
			s.resetNoteTreeSelection(n, n.selected)
		}
	}
	if i := s.noteIndex(n.selected); i >= 0 {
		incoming := s.notes.list[i]
		if n.noteDraft != nil {
			n.noteDraft.draft = incoming
		}
		if d := s.noteDrafts()[n.selected]; d != nil && d != n.noteDraft {
			d.draft = incoming
		}
	}
	n.confirm = ""
	s.pruneNoteDrafts()
	s.save()
}

// toggleNotePin flips the pinned state of the note view n shows.
func (s *State) toggleNotePin(n *notesUI) {
	if !s.flushNoteDraft() {
		return
	}
	i := s.noteIndex(n.selected)
	if i < 0 {
		return
	}
	s.notes.list[i].Pinned = !s.notes.list[i].Pinned
	incoming := s.notes.list[i]
	if n.noteDraft != nil {
		n.noteDraft.draft = incoming
	}
	if d := s.noteDrafts()[n.selected]; d != nil && d != n.noteDraft {
		d.draft = incoming
	}
	s.save()
	s.invalidateNoteViews()
}
func (s *State) noteFolderWithin(id, ancestor string) bool {
	return noteFolderWithin(s.notes.folders, id, ancestor)
}
func (s *State) moveNote(id, parent, before string, folder bool) bool {
	if s.notes.query.String() != "" || !s.flushNoteDraft() {
		return false
	}
	n := &s.notes
	if folder {
		if id == parent || s.noteFolderWithin(parent, id) {
			return false
		}
		for i := range n.folders {
			if n.folders[i].ID == id {
				n.folders[i].Parent = parent
				n.folders[i].Order = 0
				for _, sibling := range n.folders {
					if sibling.ID != id && sibling.Parent == parent {
						n.folders[i].Order = max(n.folders[i].Order, sibling.Order+1)
					}
				}
				if before != "" {
					for _, f := range n.folders {
						if f.ID == before {
							n.folders[i].Order = f.Order
						}
					}
				}
				for j := range n.folders {
					if n.folders[j].ID != id && n.folders[j].Parent == parent && n.folders[j].Order >= n.folders[i].Order {
						n.folders[j].Order++
					}
				}
				break
			}
		}
	} else {
		at := s.noteIndex(id)
		if at < 0 {
			return false
		}
		n.list[at].Folder = parent
		order := 0
		for _, sibling := range n.list {
			if sibling.ID != id && sibling.Folder == parent {
				order = max(order, sibling.Order+1)
			}
		}
		if i := s.noteIndex(before); i >= 0 {
			order = n.list[i].Order
		}
		for i := range n.list {
			if i != at && n.list[i].Folder == parent && n.list[i].Order >= order {
				n.list[i].Order++
			}
		}
		n.list[at].Order = order
		if n.selected == id {
			n.draft = n.list[at]
		}
	}
	s.save()
	return true
}

func (s *State) unlinkNoteHost(id string) {
	for i := range s.notes.list {
		n := &s.notes.list[i]
		s.updateNoteBufferTags(n.ID, removeNoteHost(s.noteTagsForID(n.ID), id))
	}
}
