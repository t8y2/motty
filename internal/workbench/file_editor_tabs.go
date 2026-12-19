package workbench

import (
	"fmt"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const documentTabPart = "document-editor-tab"

func documentTabScope() gfx.Scope {
	return tree.Sub(tree.Feature(shellPageRoot), tree.Name(documentTabPart))
}

func (state *State) documentTabOwns(id gfx.ID) bool {
	return !id.IsZero() && tree.Within(id.Scope(), documentTabScope())
}

func (state *State) documentTabHit(id gfx.ID) bool {
	if id.IsZero() {
		return false
	}
	if state.documentTabOwns(id) || tree.Within(id.Scope(), documentHits) {
		return true
	}
	if doc := state.activeDocumentTabWindow(); doc != nil && doc.note != nil {
		return tree.Within(id.Scope(), notesHits)
	}
	return false
}

func (state *State) hasHostedTab() bool {
	return state.activeSFTPWindow() != nil || state.activeDocumentTabWindow() != nil
}

func (state *State) documentTabIndex(id uint32) int {
	for index, doc := range state.documentTabs {
		if doc != nil && !doc.closed && doc.inMainTab && doc.tabID == id {
			return index
		}
	}
	return -1
}

func (state *State) documentTabByID(id uint32) *fileDocument {
	if index := state.documentTabIndex(id); index >= 0 {
		return state.documentTabs[index]
	}
	return nil
}

func (state *State) activeDocumentTabWindow() *fileDocument {
	if state.activeSection != sectionDocument || state.activeDocumentTab == 0 {
		return nil
	}
	return state.documentTabByID(state.activeDocumentTab)
}

func (state *State) documentTabCount() int {
	count := 0
	for _, doc := range state.documentTabs {
		if doc != nil && !doc.closed && doc.inMainTab {
			count++
		}
	}
	return count
}

func (state *State) documentTabTitle(d *fileDocument) string {
	if d == nil {
		return state.messages.FileWindow.Title
	}
	if d.note != nil {
		d.syncNoteWindow()
	}
	if d.dirty() {
		return "* " + d.name
	}
	return d.name
}

func (state *State) documentTabHint(d *fileDocument) string {
	if d == nil {
		return ""
	}
	if d.note != nil {
		if d.source != "" {
			return d.source + " · " + d.name
		}
		return d.name
	}
	if d.source != "" && d.location != "" {
		return d.source + " · " + d.location
	}
	if d.location != "" {
		return d.location
	}
	return d.name
}

func (state *State) activateDocumentTab(id uint32) bool {
	index := state.documentTabIndex(id)
	if index < 0 {
		return false
	}
	doc := state.documentTabs[index]
	if prev := state.activeDocumentTabWindow(); prev != nil && prev != doc {
		prev.endTabDrags()
	}
	state.activeDocumentTab = id
	state.setActiveSection(sectionDocument)
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
	return true
}

func (state *State) activateDocumentTabAt(index int) bool {
	if index < 0 || index >= len(state.documentTabs) {
		return false
	}
	doc := state.documentTabs[index]
	if doc == nil || doc.closed || !doc.inMainTab {
		return false
	}
	return state.activateDocumentTab(doc.tabID)
}

func (d *fileDocument) endTabDrags() {
	if d == nil {
		return
	}
	if d.note != nil {
		d.note.content.view.previewSelect.EndDrag()
		d.note.content.view.pointerValid = false
		return
	}
	d.markdown.selection.EndDrag()
	d.markdown.scrollDragging = false
	d.markdown.scrollHovered = false
}

// openDocumentInMainTab hosts a newly loaded document or note directly in a
// main-window tab when moduleDocuments defaults to main-window hosting.
func (state *State) openDocumentInMainTab(d *fileDocument) {
	if d == nil || d.closed || d.owner != state {
		return
	}
	d.inMainTab = true
	if state.fileWindows.pending == d.cacheKey {
		state.fileWindows.pending = ""
	}
	if d.tabID == 0 {
		state.nextDocumentTabID++
		d.tabID = state.nextDocumentTabID
	}
	if state.documentTabIndex(d.tabID) < 0 {
		state.documentTabs = append(state.documentTabs, d)
	}
	state.activeDocumentTab = d.tabID
	state.setActiveSection(sectionDocument)
	state.rebuildFileTabOptions()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// popOutDocumentTabAt moves a document tab into the standalone editor window,
// placing a newly opened window at drop if supplied.
func (state *State) popOutDocumentTabAt(d *fileDocument, drop *gfx.Point) {
	state.fileWindows.pendingOrigin = drop
	defer func() { state.fileWindows.pendingOrigin = nil }()
	state.popOutDocumentTab(d)
}

// moveDocumentToTab moves only the active document out of the standalone file
// editor popup and hosts it as a new tab in the main workbench window,
// preserving all unsaved edits, undo history, selections, and note drafts.
func (state *State) moveDocumentToTab(d *fileDocument) {
	if d == nil || d.closed || d.inMainTab || d.owner != state || d.closePending() || state.fileWindows.closingAll {
		return
	}
	d.endTabDrags()
	d.inMainTab = true
	state.fileWindows.detachForTab(d)
	if d.tabID == 0 {
		state.nextDocumentTabID++
		d.tabID = state.nextDocumentTabID
	}
	if state.documentTabIndex(d.tabID) < 0 {
		state.documentTabs = append(state.documentTabs, d)
	}
	state.activeDocumentTab = d.tabID
	state.setActiveSection(sectionDocument)
	state.rebuildFileTabOptions()
	if state.options.Raise != nil {
		state.options.Raise()
	}
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// popOutDocumentTab moves a document hosted in a main-window tab back out into
// the standalone file editor popup without discarding its buffer or state.
func (state *State) popOutDocumentTab(d *fileDocument) {
	if d == nil || d.closed || !d.inMainTab || d.owner != state || state.options.OpenContentWindow == nil || d.closePending() {
		return
	}
	index := state.documentTabIndex(d.tabID)
	if index < 0 {
		return
	}
	d.endTabDrags()
	wasActive := state.activeSection == sectionDocument && state.activeDocumentTab == d.tabID
	prevOrder := append([]string(nil), state.fileWindows.order...)
	prevActive := state.fileWindows.active
	prevPending := state.fileWindows.pending
	state.detachDocumentTabAt(index, wasActive)
	d.inMainTab = false
	if state.fileWindows.documents == nil {
		state.fileWindows.documents = make(map[string]*fileDocument)
	}
	state.fileWindows.documents[d.cacheKey] = d
	state.fileWindows.pending = d.cacheKey
	if err := state.fileWindows.present(d); err != nil {
		// Roll back both the popup manager's tab state and the main-window tab
		// strip if opening the standalone window failed.
		state.fileWindows.order = prevOrder
		state.fileWindows.active = prevActive
		state.fileWindows.pending = prevPending
		d.window = nil
		d.inMainTab = true
		if index > len(state.documentTabs) {
			index = len(state.documentTabs)
		}
		state.documentTabs = append(state.documentTabs, nil)
		copy(state.documentTabs[index+1:], state.documentTabs[index:])
		state.documentTabs[index] = d
		if wasActive {
			state.activeDocumentTab = d.tabID
			state.setActiveSection(sectionDocument)
		}
		state.fileOpenNotice(nil, state.messages.FileWindow.CannotOpen, err.Error(), components.ToastError)
	}
	state.rebuildFileTabOptions()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) detachDocumentTabAt(index int, wasActive bool) {
	state.workspaceTabs = state.deck.Workspaces(state.workspaceTabs[:0])
	closedID := state.documentTabs[index].tabID
	place := state.windowTabIndex(windowTab{kind: windowTabDocument, id: closedID})
	copy(state.documentTabs[index:], state.documentTabs[index+1:])
	state.documentTabs[len(state.documentTabs)-1] = nil
	state.documentTabs = state.documentTabs[:len(state.documentTabs)-1]
	if !wasActive {
		return
	}
	if state.activeDocumentTab == closedID {
		state.activeDocumentTab = 0
	}
	if state.activateTabAfterClose(place) {
		return
	}
	state.setActiveSection(sectionHosts)
}

func (state *State) requestCloseDocumentTab(d *fileDocument) {
	if d == nil || d.closed || !d.inMainTab || state.documentTabIndex(d.tabID) < 0 {
		return
	}
	if d.dirty() || d.busy {
		state.activateDocumentTab(d.tabID)
	}
	d.closeCanceled = nil
	d.requestClose(func() { state.removeDocumentTab(d) })
}

func (state *State) removeDocumentTab(d *fileDocument) {
	if d == nil {
		return
	}
	index := -1
	for at, tab := range state.documentTabs {
		if tab == d {
			index = at
			break
		}
	}
	if index >= 0 {
		wasActive := state.activeSection == sectionDocument && state.activeDocumentTab == d.tabID
		state.detachDocumentTabAt(index, wasActive)
	}
	d.inMainTab = false
	d.dispose()
	state.rebuildFileTabOptions()
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) syncDocumentTabs() {
	kept := state.documentTabs[:0]
	for _, doc := range state.documentTabs {
		if doc != nil && !doc.closed && doc.inMainTab {
			kept = append(kept, doc)
		}
	}
	clear(state.documentTabs[len(kept):])
	state.documentTabs = kept
	if len(state.documentTabs) == 0 {
		state.activeDocumentTab = 0
		if state.activeSection == sectionDocument {
			switch {
			case state.deck.ActiveWorkspace() != 0:
				state.setActiveSection(sectionTerminal)
			default:
				state.setActiveSection(sectionHosts)
			}
		}
	} else if state.documentTabIndex(state.activeDocumentTab) < 0 {
		state.activeDocumentTab = state.documentTabs[0].tabID
	}
}

func (state *State) declareDocumentBarTab(doc *fileDocument, probe bool, geometry barGeometry, index int, first, scroll float32) barTab {
	if probe {
		return state.declareWindowTabProbe(geometry, index)
	}
	m, pal := state.messages, state.pal
	id, closeID := documentTabID(doc.tabID), documentTabCloseID(doc.tabID)
	entry := barTab{document: true, documentNote: doc.note != nil, id: id, closeID: closeID}
	if state.tabNumbers {
		entry.number = tabNumber(state.windowTabIndex(windowTab{kind: windowTabDocument, id: doc.tabID}) + 1)
	}
	active := state.activeSection == sectionDocument && state.activeDocumentTab == doc.tabID
	hovered := ui.Canvas().Hovered() == id || ui.Canvas().Hovered() == closeID
	foreground := pal.muted
	fill, edge := pal.tab, pal.line
	border := float32(1)
	var look activeTabLook
	switch {
	case active:
		look = state.activeTabLook("")
		fill, edge, foreground, border = look.fill, look.edge, look.foreground, look.border
	case hovered:
		fill, foreground = pal.tabHover, pal.text
	}
	entry.base, entry.background, entry.foreground = fill, fill, foreground
	label := state.documentTabTitle(doc)
	hint := state.documentTabHint(doc)
	entry.label = label
	entry.glided, entry.glideScroll = true, gfx.Point{X: scroll}
	tabOptions := gfx.HitOptions{Role: gfx.RoleTab, Selected: active}
	if state.tabHintAllowed(id) {
		tabOptions.Hint = hint
	}
	entry.box = ui.Row().Size(geometry.widthAt(index), barTabHeight).Shrink(0).MarginSides(0, barGap, 0, first).
		Glide(tabGlideMotion, gfx.Point{X: scroll}).HitOutset(barTabReach, 0, barTabReach, 0).PadSides(0, 3, 0, 4).Items(ui.Center).Radius(radius.item).Border(border, edge).Background(fill).
		HitWith(id, label, tabOptions).Children(func() {
		if active && look.mark {
			tabActiveMark(look.foreground, false)
		}
		if !state.tabIconsHidden {
			entry.badge = ui.Slot().Size(20, 20).MarginSides(0, 7, 0, 0)
		}
		if state.tabNumbers && entry.number != "" {
			ui.Text(entry.number).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(20).Shrink(0).MarginSides(0, tabNumberGap, 0, 0)
		}
		entry.title = ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(20).Ellipsis()
		ui.Spacer()
		if !active && !hovered {
			ui.Slot().Size(20, 20)
			return
		}
		var closeFill gfx.Color
		if ui.Canvas().Hovered() == closeID {
			closeFill = pal.line
			if active {
				closeFill = pal.tabCloseHot
				if look.accent {
					closeFill = pal.accentHot
				}
			}
		}
		ui.Row().Size(20, 20).Shrink(0).Center().Radius(radius.item).Background(closeFill).
			HitWith(closeID, m.LabelCloseTab, gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true}).Children(func() {
			ui.Icon(lucideIcons[iconClose]).Size(14, 14).Color(foreground)
		})
	})
	return entry
}

func (state *State) declareDocumentTab() {
	d := state.activeDocumentTabWindow()
	if d == nil {
		return
	}
	bounds := state.fileManagerPixelBounds(state.viewport)
	if bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.documentTabRect = bounds
	d.ui.size = gfx.Size{Width: bounds.Width, Height: bounds.Height}
	if canvas := ui.Canvas(); canvas != nil {
		d.ui.scale = canvas.PixelScale()
	}
	if d.ui.highlighter == nil {
		d.ui.highlighter = d.highlight
	}
	ui.Part(documentTabPart)
	ui.Key(fmt.Sprintf("doc-%d", d.tabID))
	ui.Column().Absolute().Left(bounds.X).Top(bounds.Y).Width(bounds.Width).Height(bounds.Height).
		Clip().Background(state.Theme().Background).Children(func() {
		if d.note != nil {
			d.declareNoteTabBody(bounds)
			return
		}
		d.declareEditBody(bounds, false)
	})
	if d.note == nil {
		d.declareSaveMenu()
		if d.confirm != "" {
			d.declareConfirmation()
		}
	}
}

func (state *State) paintDocumentTab(canvas *gfx.Canvas, bounds gfx.Rect) {
	d := state.activeDocumentTabWindow()
	if d == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	state.documentTabRect = bounds
	d.ui.size = gfx.Size{Width: bounds.Width, Height: bounds.Height}
	d.ui.scale = canvas.PixelScale()
	canvas.Clip(bounds)
	defer canvas.Unclip()
	if d.note != nil {
		if _, formatting := canvas.Hovered().In(hitNoteFormats); !formatting {
			d.ui.tooltip.Paint(canvas, state.Theme(), bounds, components.TooltipOptions{Layer: tooltipLayer, SideOffset: tooltipGap}, components.HoverTooltipDelay)
		}
		return
	}
	d.paintEditContent(canvas, state.Theme(), bounds)
}

func (state *State) DocumentTabInput(context app.TextInputContext) *app.TextInput {
	d := state.activeDocumentTabWindow()
	if d == nil || context.ID.IsZero() {
		return nil
	}
	return d.textInput(context)
}

func (state *State) documentTabClick(id gfx.ID) bool {
	d := state.activeDocumentTabWindow()
	if d == nil || state.modal != modalNone {
		return false
	}
	if !state.documentTabHit(id) {
		return false
	}
	d.click(id)
	return true
}

func (state *State) documentTabPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	d := state.activeDocumentTabWindow()
	if d == nil {
		return gfx.EventResult{}, false
	}
	if state.aiPanelVisible() && state.ai.panel.rect.Width > 0 &&
		pointInRect(event.X, event.Y, state.ai.panel.rect) {
		return gfx.EventResult{}, false
	}
	owns := state.documentTabOwns(event.Target)
	if !owns && !state.documentTabHit(event.Target) && !pointInRect(event.X, event.Y, state.documentTabRect) {
		return gfx.EventResult{}, false
	}
	return d.pointer(event), true
}

func (state *State) documentTabKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	d := state.activeDocumentTabWindow()
	if d == nil {
		return gfx.EventResult{}, false
	}
	if d.confirm != "" {
		return d.key(event), true
	}
	if !state.documentTabHit(event.Target) {
		return gfx.EventResult{}, false
	}
	return d.key(event), true
}

func (state *State) documentTabShortcut(event gfx.KeyEvent) (gfx.EventResult, bool) {
	d := state.activeDocumentTabWindow()
	if d == nil || !state.documentTabHit(event.Target) {
		return gfx.EventResult{}, false
	}
	result := d.shortcut(event)
	return result, result.Handled
}

func (state *State) documentTabScroll(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	d := state.activeDocumentTabWindow()
	if d == nil || !pointInRect(event.X, event.Y, state.documentTabRect) {
		return gfx.EventResult{}, false
	}
	return d.scroll(event), true
}

func declareDocumentActionButton(pal *palette, id gfx.ID, icon gfx.Icon, label string, size float32, disabled bool) {
	canvas := ui.Canvas()
	foreground := pal.muted
	var fill gfx.Color
	switch {
	case disabled:
		foreground = pal.muted.WithAlpha(0.45)
	case canvas != nil && canvas.Pressed() == id:
		fill, foreground = pal.tabActive, pal.text
	case canvas != nil && canvas.Hovered() == id:
		fill, foreground = pal.tabHover, pal.text
	}
	ui.ButtonBase(label).Size(size, size).Shrink(0).Center().Radius(radius.item).
		Background(fill).Focus(ui.Look{}.Ring(1.5, withAlpha(pal.focus, 0.5))).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleButton, Hint: label, Disabled: disabled}).Children(func() {
		ui.Icon(icon).Size(14, 14).Color(foreground)
	})
}
