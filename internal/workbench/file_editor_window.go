package workbench

import (
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
	"github.com/vivaui/viva/ui/desktop"
	"motty/internal/workbench/icons"
)

const (
	fileWindowTabScrollbarGap    = float32(2)
	fileWindowTabScrollbarHeight = float32(6)
)

// fileWindowPageSeq numbers the editor pages: every content window names its
// controls in the one window Tree, so no two windows may name them alike.
var fileWindowPageSeq atomic.Uint64

type fileWindowTabUI struct {
	viewport, scrollbar ui.Box
	contentWidth        float32
	geometry            components.ScrollAreaGeometry
	hovered             bool
	dragging            bool
	grab                float32
}

func (m *fileWindowManager) hasTab(d *fileDocument) bool {
	if d == nil {
		return false
	}
	for _, key := range m.order {
		if key == d.cacheKey {
			return m.documents[key] == d
		}
	}
	return false
}

func (m *fileWindowManager) activeDocument() *fileDocument {
	if m.active == "" {
		return nil
	}
	d := m.documents[m.active]
	if d == nil || d.closed || !m.hasTab(d) {
		return nil
	}
	return d
}

func (m *fileWindowManager) tabDocument(index int) *fileDocument {
	if index < 0 || index >= len(m.order) {
		return nil
	}
	d := m.documents[m.order[index]]
	if d == nil || d.closed {
		return nil
	}
	return d
}

func (m *fileWindowManager) tabLabel(d *fileDocument) string {
	if d == nil {
		return ""
	}
	if d.dirty() {
		return "* " + d.name
	}
	return d.name
}

func (m *fileWindowManager) activate(key string) {
	d := m.documents[key]
	if d == nil || d.closed || !m.hasTab(d) {
		return
	}
	// A tab the user picked now outranks a document that is still loading.
	m.pending = ""
	if previous := m.activeDocument(); previous != nil && previous != d && previous.note != nil {
		previous.note.content.view.previewSelect.EndDrag()
		previous.note.content.view.pointerValid = false
	} else if previous := m.activeDocument(); previous != nil && previous != d {
		previous.markdown.selection.EndDrag()
		previous.markdown.scrollDragging = false
		previous.markdown.scrollHovered = false
	}
	m.active = key
	if d.window != nil {
		d.window.Show()
		d.window.Invalidate()
	}
}

func (m *fileWindowManager) present(d *fileDocument) error {
	if d == nil || d.closed {
		return nil
	}
	hadTab := m.hasTab(d)
	prevOrderLen := len(m.order)
	prevActive := m.active
	prevPending := m.pending
	if !hadTab {
		m.order = append(m.order, d.cacheKey)
	}
	// Only the document the user asked for last becomes visible when it
	// finishes; an earlier, slower load keeps whatever tab is already shown.
	requested := m.pending == d.cacheKey
	if requested {
		m.pending = ""
	}
	if m.active == "" || requested {
		m.active = d.cacheKey
	}
	if m.window == nil {
		m.nextWindowEpoch++
		epoch := m.nextWindowEpoch
		m.windowEpoch = epoch
		config := m.configWithClosed(func() { m.onWindowClosed(epoch) })
		window, err := d.owner.options.OpenContentWindow(config, nil)
		if err != nil {
			if m.windowEpoch == epoch {
				m.windowEpoch = 0
			}
			if !hadTab && len(m.order) > prevOrderLen {
				m.order = m.order[:prevOrderLen]
			}
			m.active = prevActive
			m.pending = prevPending
			return err
		}
		m.window = window
		m.windowInactive = false
		for _, key := range m.order {
			if document := m.documents[key]; document != nil {
				document.window = window
			}
		}
	} else {
		d.window = m.window
		m.window.Show()
	}
	m.window.Invalidate()
	return nil
}

// detachForTab removes d from the standalone popup window without disposing d
// or removing it from m.documents, so the main window can host it as a tab.
func (m *fileWindowManager) detachForTab(d *fileDocument) {
	if d == nil {
		return
	}
	key := d.cacheKey
	index := -1
	for i, candidate := range m.order {
		if candidate == key {
			index = i
			break
		}
	}
	if index >= 0 {
		m.order = append(m.order[:index], m.order[index+1:]...)
	}
	if m.pending == key {
		m.pending = ""
	}
	if m.active == key {
		m.active = ""
		if len(m.order) > 0 {
			next := min(index, len(m.order)-1)
			if next < 0 {
				next = len(m.order) - 1
			}
			m.active = m.order[next]
		}
	}
	d.window = nil
	if len(m.order) == 0 && !m.closingAll {
		m.resetTabNavigation()
		if m.window != nil {
			window := m.window
			m.window = nil
			m.windowEpoch = 0
			m.page = nil
			window.Close()
			return
		}
	}
	if m.window != nil {
		m.window.Invalidate()
	}
}

func (m *fileWindowManager) forgetDocument(d *fileDocument) {
	if d == nil {
		return
	}
	key := d.cacheKey
	index := -1
	for i, candidate := range m.order {
		if candidate == key {
			index = i
			break
		}
	}
	if index >= 0 {
		m.order = append(m.order[:index], m.order[index+1:]...)
	}
	if m.documents[key] == d {
		delete(m.documents, key)
	}
	if m.pending == key {
		m.pending = ""
	}
	if m.active == key {
		m.active = ""
		if len(m.order) > 0 {
			next := min(index, len(m.order)-1)
			if next < 0 {
				next = len(m.order) - 1
			}
			m.active = m.order[next]
		}
	}
	d.dispose()
	if len(m.order) == 0 && !m.closingAll {
		m.resetTabNavigation()
		m.discardPendingDocuments()
		if m.window != nil {
			window := m.window
			m.window = nil
			m.windowEpoch = 0
			m.page = nil
			window.Close()
			return
		}
	}
	if m.window != nil {
		m.window.Invalidate()
	}
}

func (m *fileWindowManager) closeTab(index int) {
	if m.closingAll || m.confirming() {
		return
	}
	d := m.tabDocument(index)
	if d == nil {
		return
	}
	if d.dirty() || d.busy {
		// The pending close confirmation or completion belongs to this tab,
		// so make it the visible document before asking or waiting.
		m.activate(d.cacheKey)
	}
	d.closeCanceled = nil
	d.requestClose(func() { m.forgetDocument(d) })
}

func (m *fileWindowManager) closeActiveTab() {
	for i, key := range m.order {
		if key == m.active {
			m.closeTab(i)
			return
		}
	}
}

func (m *fileWindowManager) requestClose(allow func()) {
	if len(m.order) == 0 {
		allow()
		return
	}
	if m.closingAll {
		return
	}
	m.closingAll = true
	m.closeQueue = append(m.closeQueue[:0], m.order...)
	m.closeDone = allow
	m.continueClosing()
}

func (m *fileWindowManager) continueClosing() {
	for index := 0; index < len(m.closeQueue); {
		key := m.closeQueue[index]
		d := m.documents[key]
		if d == nil || d.closed {
			m.closeQueue = append(m.closeQueue[:index], m.closeQueue[index+1:]...)
			continue
		}
		if d.dirty() || d.busy {
			m.activate(d.cacheKey)
			m.closeQueue = append(m.closeQueue[:index], m.closeQueue[index+1:]...)
			d.closeCanceled = m.cancelClosing
			d.requestClose(func() {
				// A discarded document keeps its confirmation UI state in
				// the dialog controller, not in requestClose; clear it so the
				// document stays cleanly reopenable if a later confirmation is
				// cancelled.
				d.confirm = ""
				d.confirmCloseAfter = false
				d.closeCanceled = nil
				m.continueClosing()
			})
			if m.window != nil {
				m.window.Show()
				m.window.Invalidate()
			}
			return
		}
		index++
	}
	// Every document has agreed to close. Keep them until onWindowClosed
	// disposes them: the window is still alive while Viva finishes the close
	// request, and disposing them here would make the frame it paints before
	// destroying the window declare no document, no text input and no
	// accessibility controls. Losing the native text input on that last frame
	// tears down the input method context just before the window destroys it,
	// which on Wayland crashes GTK; keeping the documents matches every other
	// standalone window, which disposes its state in OnClosed.
	done := m.closeDone
	m.closeDone = nil
	m.closeQueue = nil
	if done == nil {
		m.closingAll = false
		return
	}
	// closingAll stays set until onWindowClosed, so a repeated close request
	// before the native window is gone does not start confirmation again.
	done()
}

func (m *fileWindowManager) cancelClosing() {
	m.closingAll = false
	m.closeQueue = nil
	m.closeDone = nil
	if m.window != nil {
		m.window.Show()
		m.window.Invalidate()
	}
}

func (m *fileWindowManager) onWindowClosed(epoch uint64) {
	if epoch == 0 || epoch != m.windowEpoch {
		return
	}
	m.window = nil
	m.windowEpoch = 0
	m.windowInactive = false
	m.page = nil
	m.active = ""
	m.pending = ""
	m.order = nil
	m.resetTabNavigation()
	m.closingAll = false
	m.closeQueue = nil
	m.closeDone = nil
	documents := make([]*fileDocument, 0, len(m.documents))
	for key, d := range m.documents {
		if d != nil && d.inMainTab {
			continue
		}
		delete(m.documents, key)
		documents = append(documents, d)
	}
	if len(m.documents) == 0 {
		m.documents = nil
	}
	for _, d := range documents {
		if d == nil {
			continue
		}
		d.window = nil
		d.allowClose = nil
		d.afterClosed = nil
		d.closeCanceled = nil
		d.closeAfter = false
		d.dispose()
	}
}

func (m *fileWindowManager) forceClose() {
	window := m.window
	m.window = nil
	m.windowEpoch = 0
	m.windowInactive = false
	m.page = nil
	m.active = ""
	m.pending = ""
	m.order = nil
	m.resetTabNavigation()
	m.closingAll = false
	m.closeQueue = nil
	m.closeDone = nil
	documents := make([]*fileDocument, 0, len(m.documents))
	for _, d := range m.documents {
		documents = append(documents, d)
	}
	m.documents = nil
	for _, d := range documents {
		d.window = nil
		d.allowClose = nil
		d.afterClosed = nil
		d.closeCanceled = nil
		d.closeAfter = false
		d.dispose()
	}
	if window != nil {
		window.Close()
	}
}

func (m *fileWindowManager) confirming() bool {
	for _, d := range m.documents {
		if d != nil && !d.inMainTab && d.confirm != "" {
			return true
		}
	}
	return false
}

func (m *fileWindowManager) config() app.Config {
	return m.configWithClosed(nil)
}

// configWithClosed is config for present, whose window reports its close through
// onClosed. The page routes the window's input and supplies its Invalidator; the
// window's Paint stays, because it also paints what the page only lays out (the
// editor, the menus and the notices).
func (m *fileWindowManager) configWithClosed(onClosed func()) app.Config {
	width, height := 1000, 760
	var origin *gfx.Point
	owner := m.pageOwner()
	if owner != nil {
		width, height, origin = owner.detachedWindowBounds(moduleDocuments, m.pendingOrigin)
	}
	base := app.Config{
		Title:          m.messagesTitle(),
		Icon:           m.ownerWindowIcon(),
		Width:          width,
		Height:         height,
		MinWidth:       fileWindowMinWidth,
		MinHeight:      fileWindowMinHeight,
		Origin:         origin,
		WindowMode:     app.WindowCustomTitlebar,
		TitlebarHeight: standaloneTitlebarHeight,
		WindowControls: m.windowControlsStyle,
		ClearColor:     windowClearColor(m.ownerTheme()),
		Tree:           Tree(),
		Paint:          m.paint,
		TextInput:      m.textInput,
		OnPointer:      m.pointer,
		OnKey:          m.key,
		OnShortcut:     m.shortcut,
		OnScroll:       m.scroll,
		OnCloseRequest: m.requestClose,
		OnClosed: func() {
			m.chipDrag.cancel()
			if onClosed != nil {
				onClosed()
			}
		},
		OnFrameChange: func(frame gfx.Rect) {
			if o := m.pageOwner(); o != nil {
				o.rememberModuleWindowFrame(moduleDocuments, frame)
			}
		},
	}
	fallbackBorder := base.ClearColor
	base.WindowBorderColor = func() app.Color {
		if owner := m.pageOwner(); owner != nil {
			return owner.WindowBorderColor()
		}
		return fallbackBorder
	}
	config := desktop.Configure(m.editPage(m.pageTheme(), m.pageEditMenu()), base)
	config.Paint = base.Paint
	previousActivate := config.OnActivate
	config.OnActivate = func() {
		m.windowInactive = false
		if previousActivate != nil {
			previousActivate()
		}
	}
	previousDeactivate := config.OnDeactivate
	config.OnDeactivate = func() gfx.EventResult {
		m.windowInactive = true
		if previousDeactivate != nil {
			return previousDeactivate()
		}
		return gfx.EventResult{}
	}
	pagePointer := config.OnPointer
	config.OnPointer = func(event gfx.PointerEvent) gfx.EventResult {
		if d := m.activeDocument(); d != nil && d.owner != nil {
			if res, handled := m.chipDrag.handlePointer(d.owner, event, hitDocumentDetachedChip, moduleDocuments,
				d.name, d.source,
				func(target *State, _ *components.DockEdge) {
					d.owner.moveDocumentToTab(d)
				}); handled {
				return res
			}
		}
		if pagePointer != nil {
			return pagePointer(event)
		}
		return m.pointer(event)
	}
	pageKey := config.OnKey
	config.OnKey = func(event gfx.KeyEvent) gfx.EventResult {
		if !event.Release && event.Key == gfx.KeyEscape && m.chipDrag.pressed {
			m.chipDrag.cancel()
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		if pageKey != nil {
			return pageKey(event)
		}
		return m.key(event)
	}
	m.windowBorder.attach(&config)
	return config
}

func (m *fileWindowManager) discardPendingDocuments() {
	documents := make([]*fileDocument, 0, len(m.documents))
	for _, d := range m.documents {
		if d != nil && !d.inMainTab && !m.hasTab(d) {
			documents = append(documents, d)
		}
	}
	for _, d := range documents {
		if m.documents[d.cacheKey] == d {
			delete(m.documents, d.cacheKey)
		}
		if m.pending == d.cacheKey {
			m.pending = ""
		}
		d.dispose()
	}
}

func (m *fileWindowManager) messagesTitle() string {
	for _, key := range m.order {
		if d := m.documents[key]; d != nil {
			return d.owner.messages.FileWindow.Title
		}
	}
	return ""
}

func (m *fileWindowManager) paint(canvas *gfx.Canvas, size gfx.Size) {
	d := m.activeDocument()
	if d == nil {
		canvas.Fill(gfx.Rect{Width: size.Width, Height: size.Height}, m.ownerTheme())
		m.windowBorder.paint(canvas, size, m.windowBorderStroke())
		return
	}
	m.painting = true
	defer func() { m.painting = false }()
	d.paint(canvas, size)
	m.windowBorder.paint(canvas, size, d.owner.pal.windowStroke)
}

func (m *fileWindowManager) windowBorderStroke() gfx.Color {
	if owner := m.pageOwner(); owner != nil {
		return owner.pal.windowStroke
	}
	return lightPalette.windowStroke
}

func (m *fileWindowManager) ownerTheme() gfx.Color {
	for _, key := range m.order {
		if d := m.documents[key]; d != nil {
			return d.owner.Theme().Background
		}
	}
	return gfx.LightTheme().Background
}

func (m *fileWindowManager) ownerWindowIcon() app.WindowIcon {
	for _, key := range m.order {
		if d := m.documents[key]; d != nil && d.owner != nil {
			return d.owner.WindowIcon()
		}
	}
	for _, d := range m.documents {
		if d != nil && d.owner != nil {
			return d.owner.WindowIcon()
		}
	}
	return AppIcon()
}

func (m *fileWindowManager) resetTabNavigation() {
	m.tabStrip = tabStrip{}
	m.tabs = fileWindowTabUI{}
}

func documentTabLayout(available float32, count int) (width, content float32, overflow bool) {
	if count <= 0 {
		return 0, 0, false
	}
	available = max(available, 1)
	minimum := float32(count)*barTabMin + float32(count-1)*barGap
	maximum := float32(count)*barTabMax + float32(count-1)*barGap
	switch {
	case maximum <= available:
		width = barTabMax
	case minimum <= available:
		width = (available - float32(count-1)*barGap) / float32(count)
	default:
		width, overflow = barTabMin, true
	}
	if count == 1 && width > available {
		width = available
		overflow = false
	}
	width = max(width, 1)
	content = float32(count)*width + float32(count-1)*barGap
	return width, content, overflow
}

// editPage is the page the window's controls are declared in. A shared window
// keeps one page for all its documents; a window opened for one document names
// its own. The root is unique per window, since every window names its controls
// in the one Tree.
func (m *fileWindowManager) editPage(theme *gfx.Theme, editMenu *ui.EditMenuLabels) *ui.Page {
	if m.page == nil {
		root := fmt.Sprintf("file-window-%d", fileWindowPageSeq.Add(1))
		m.page = ui.NewPage(ui.PageConfig{Tree: &tree, Root: root, Theme: theme, EditMenu: editMenu, View: m.declareWindow})
	}
	return m.page
}

// declareWindow is the window's page: the active document's own declaration.
func (m *fileWindowManager) declareWindow() {
	d := m.activeDocument()
	if d == nil {
		return
	}
	if d.note != nil {
		d.declareNoteWindow()
		return
	}
	d.declareEditWindow()
}

// windowControlsStyle styles the window buttons Viva draws at the trailing end
// of the strip on Windows and Linux. The window reads it at every paint, so the
// buttons follow the owner's palette and language as the appearance changes
// instead of keeping the look the window was opened with.
func (m *fileWindowManager) windowControlsStyle() app.WindowControlsStyle {
	if owner := m.pageOwner(); owner != nil {
		return owner.WindowControlsStyle()
	}
	return app.WindowControlsStyle{}
}

// invalidate repaints the window the documents share and every window a
// document opened for itself, so a look or language change shows in them
// without waiting for something else to repaint them.
func (m *fileWindowManager) invalidate() {
	if m.window != nil {
		m.window.Invalidate()
	}
	for _, d := range m.documents {
		if d != nil {
			d.invalidateWindows()
		}
	}
}

// pageTheme is the theme the shared page paints with: the active document's
// owner, whose theme the controls follow as the application's appearance changes.
func (m *fileWindowManager) pageTheme() *gfx.Theme {
	if owner := m.pageOwner(); owner != nil {
		return &owner.theme
	}
	theme := gfx.LightTheme()
	return &theme
}

// pageEditMenu is the words of the shared page's edit menu: the owner's, as the
// theme is; English when no document has one.
func (m *fileWindowManager) pageEditMenu() *ui.EditMenuLabels {
	if owner := m.pageOwner(); owner != nil {
		return &owner.editMenu
	}
	return nil
}

// pageOwner is the workbench the shared page follows: the active document's,
// else the first open one's.
func (m *fileWindowManager) pageOwner() *State {
	if d := m.activeDocument(); d != nil && d.owner != nil {
		return d.owner
	}
	for _, key := range m.order {
		if d := m.documents[key]; d != nil && d.owner != nil {
			return d.owner
		}
	}
	return nil
}

// documentPage is editPage for a document painted in a window of its own.
func (d *fileDocument) documentPage() *ui.Page {
	if d.ui.page == nil {
		root := fmt.Sprintf("file-document-%d", fileWindowPageSeq.Add(1))
		d.ui.page = ui.NewPage(ui.PageConfig{Tree: &tree, Root: root, Theme: &d.owner.theme, EditMenu: &d.owner.editMenu, View: d.declareWindow})
	}
	return d.ui.page
}

// declareWindow is a document's window page: the note or the editor it paints.
func (d *fileDocument) declareWindow() {
	if d.note != nil {
		d.declareNoteWindow()
		return
	}
	d.declareEditWindow()
}

// declareTabsSection declares the tab strip at the top of the window's page: the
// clipped row of tabs and, when they overflow, the slot the scrollbar is painted
// into.
func (m *fileWindowManager) declareTabsSection(width float32) {
	if len(m.order) == 0 {
		return
	}
	activeDocument := m.activeDocument()
	if activeDocument == nil {
		return
	}
	theme := activeDocument.owner.Theme()
	metrics := theme.Metrics
	actionReserve := float32(0)
	available := max(width-24-actionReserve, 1)
	tabWidth, contentWidth, overflow := documentTabLayout(available, len(m.order))
	pitch := tabWidth + barGap
	activeIndex := -1
	for index, key := range m.order {
		if key == m.active {
			activeIndex = index
			break
		}
	}
	scroll := m.tabStrip.layoutIndex(gfx.Rect{Width: available}, float32(len(m.order))*pitch, len(m.order), activeIndex, pitch, tabWidth, nil)
	m.tabs.contentWidth = contentWidth
	sectionHeight := barTabHeight
	if overflow {
		sectionHeight += fileWindowTabScrollbarGap + fileWindowTabScrollbarHeight
	}
	ui.Column().FillWidth().Height(sectionHeight).Shrink(0).Children(func() {
		ui.Row().FillWidth().Height(barTabHeight).Gap(barGap).Items(ui.Center).Shrink(0).Children(func() {
			m.tabs.viewport = ui.Row().Grow(1).MinWidth(0).Height(barTabHeight).Clip()
			m.tabs.viewport.Children(func() {
				m.declareDocumentTabRows(activeDocument, metrics, scroll)
			})
		})
		if overflow {
			m.tabs.scrollbar = ui.Slot().FillWidth().Height(fileWindowTabScrollbarHeight).Shrink(0).
				MarginSides(fileWindowTabScrollbarGap, actionReserve, 0, 0)
		} else {
			m.tabs.scrollbar = ui.Box{}
		}
	})
}

// declareDocumentTabRows declares one row per open document. A click on a row or
// its close button is handled in place, after the paint, so the window's central
// dispatcher does not see it as well.
func (m *fileWindowManager) declareDocumentTabRows(activeDocument *fileDocument, metrics gfx.Metrics, scroll float32) {
	pal := activeDocument.owner.pal
	canvas := ui.Canvas()
	for index, key := range m.order {
		d := m.documents[key]
		if d == nil || d.closed {
			continue
		}
		id, closeID := hitDocumentTabList.At(index), hitDocumentTabCloseList.At(index)
		active := key == m.active
		hovered := canvas != nil && (canvas.Hovered() == id || canvas.Hovered() == closeID)
		foreground := pal.muted
		fill := pal.tab
		switch {
		case active:
			fill, foreground = pal.tabActive, pal.text
		case hovered:
			fill, foreground = pal.tabHover, pal.text
		}
		color := d.hostColor()
		fill = tabFill(pal, fill, color, active)
		edge := tabBorderColor(pal, color, active)
		label := m.tabLabel(d)
		hint, icon := d.source+" · "+d.location, lucideIcons[iconFile]
		if d.note != nil {
			hint, icon = d.name, icons.Notebook
		}
		first := float32(0)
		if index == 0 {
			first = -scroll
		}
		width := m.tabStrip.tabWidth
		row := ui.Row().Size(width, barTabHeight).Shrink(0).MarginSides(0, barGap, 0, first).
			PadSides(0, 3, 0, 4).Items(ui.Center).Radius(radius.item).Border(1, edge).Background(fill).
			HitWith(id, label, gfx.HitOptions{
				Role: gfx.RoleTab, Selected: active, Hint: hint,
			})
		if row.Clicked() {
			tabIndex := index
			ui.After(func() {
				if tab := m.tabDocument(tabIndex); tab != nil {
					m.activate(tab.cacheKey)
				}
			})
		}
		row.Children(func() {
			// Progress remains visible even when the document's owner hides icons.
			if d.busy || !d.owner.tabIconsHidden {
				ui.Row().Size(20, 20).Shrink(0).Center().MarginSides(0, 7, 0, 0).Children(func() {
					if d.busy {
						ui.Spinner().Size(14, 14)
					} else {
						ui.Icon(icon).Size(14, 14).Color(foreground)
					}
				})
			}
			ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(foreground).LineHeight(20).Ellipsis()
			ui.Spacer()
			if !active && !hovered {
				ui.Slot().Size(20, 20)
				return
			}
			var closeFill gfx.Color
			if canvas != nil && canvas.Hovered() == closeID {
				closeFill = pal.line
				if active {
					closeFill = pal.tabCloseHot
				}
			}
			close := ui.Row().Size(20, 20).Shrink(0).Center().Radius(radius.item).Background(closeFill).
				HitWith(closeID, fmt.Sprintf(d.owner.messages.FileWindow.CloseTabFmt, d.name), gfx.HitOptions{Role: gfx.RoleButton, SkipFocus: true})
			if close.Clicked() {
				tabIndex := index
				ui.After(func() { m.closeTab(tabIndex) })
			}
			close.Children(func() {
				ui.Icon(lucideIcons[iconClose]).Size(14, 14).Color(foreground)
			})
		})
	}
}

func (d *fileDocument) hostColor() string {
	if d.owner == nil || d.local {
		return ""
	}
	if d.originTab != nil {
		return d.originTab.session.host.Color
	}
	if d.view == nil {
		return ""
	}
	if d.view.paneTab != nil {
		return d.view.paneTab.session.host.Color
	}
	for index := range d.owner.sessions {
		if d.owner.sessions[index].files == d.view {
			return d.owner.sessions[index].host.Color
		}
	}
	return ""
}

func (m *fileWindowManager) paintTabsScrollbar(canvas *gfx.Canvas) {
	m.tabStrip.area = m.tabs.viewport.Rect()
	m.tabs.geometry = components.ScrollAreaGeometry{}
	if m.tabStrip.max <= 0 {
		return
	}
	active := m.activeDocument()
	bounds := m.tabs.scrollbar.Rect()
	if active == nil || bounds.Width <= 0 || bounds.Height <= 0 {
		return
	}
	m.tabs.geometry = base.LayoutScrollArea(bounds, gfx.Size{Width: m.tabs.contentWidth, Height: bounds.Height},
		base.ScrollAreaLayout{OffsetX: m.tabStrip.offset, BarSize: scrollbarHoverSize})
	paintScrollbarBar(canvas, active.owner.Theme(), m.tabs.geometry, false,
		hitDocumentTabBar, active.owner.messages.FileWindow.TabsScrollbar, "",
		m.tabs.hovered || m.tabs.dragging, false)
}

func (m *fileWindowManager) trackTabPointer(event gfx.PointerEvent) bool {
	over := event.Kind != gfx.PointerExit && (pointInRect(event.X, event.Y, m.tabStrip.area) ||
		pointInRect(event.X, event.Y, m.tabs.geometry.HorizontalTrack))
	if m.tabs.hovered == over {
		return false
	}
	m.tabs.hovered = over
	return true
}

func (m *fileWindowManager) tabScrollbarPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if event.Target != hitDocumentTabBar && !m.tabs.dragging {
		return gfx.EventResult{}, false
	}
	if event.Kind == gfx.PointerDown && event.Button != gfx.PointerButtonPrimary {
		return gfx.EventResult{}, false
	}
	geometry := m.tabs.geometry
	switch event.Kind {
	case gfx.PointerDown:
		thumb := geometry.HorizontalThumb
		if thumb.Width <= 0 || geometry.MaxOffsetX <= 0 {
			return gfx.EventResult{}, false
		}
		m.tabs.dragging = true
		m.tabs.grab = thumb.Width / 2
		if pointInRect(event.X, event.Y, thumb) {
			m.tabs.grab = event.X - thumb.X
		}
		m.tabStrip.offset = geometry.HorizontalOffsetForThumb(event.X - m.tabs.grab)
	case gfx.PointerMove:
		if !m.tabs.dragging {
			return gfx.EventResult{}, false
		}
		m.tabStrip.offset = geometry.HorizontalOffsetForThumb(event.X - m.tabs.grab)
	case gfx.PointerUp, gfx.PointerExit:
		m.tabs.dragging = false
	default:
		return gfx.EventResult{}, false
	}
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

func (m *fileWindowManager) scrollTabs(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	overTabs := pointInRect(event.X, event.Y, m.tabStrip.area) ||
		pointInRect(event.X, event.Y, m.tabs.geometry.HorizontalTrack)
	if !overTabs {
		return gfx.EventResult{}, false
	}
	if m.tabStrip.max <= 0 {
		return gfx.EventResult{Handled: true}, true
	}
	delta := event.DeltaX
	if event.Pages != 0 {
		delta = event.StepXIn(1, m.tabStrip.area.Width)
	}
	if delta == 0 {
		delta = event.StepYIn(1, m.tabStrip.area.Width)
	}
	previous := m.tabStrip.offset
	m.tabStrip.offset = min(max(m.tabStrip.offset+delta, 0), m.tabStrip.max)
	return gfx.EventResult{Handled: true, Repaint: m.tabStrip.offset != previous}, true
}

// clickTab reports a tab or close-button click that the tab page handled in
// place: the window's central dispatcher claims it and does nothing more.
func (m *fileWindowManager) clickTab(id gfx.ID) bool {
	return id.Scope() == hitDocumentTabList || id.Scope() == hitDocumentTabCloseList
}

func (m *fileWindowManager) textInput(context app.TextInputContext) *app.TextInput {
	if d := m.activeDocument(); d != nil {
		return d.textInput(context)
	}
	return nil
}

func (m *fileWindowManager) pointer(event gfx.PointerEvent) gfx.EventResult {
	hoverChanged := m.trackTabPointer(event)
	if result, handled := m.tabScrollbarPointer(event); handled {
		if hoverChanged {
			result.Repaint = true
		}
		return result
	}
	if d := m.activeDocument(); d != nil {
		result := d.pointer(event)
		if hoverChanged {
			result.Repaint = true
		}
		return result
	}
	return gfx.EventResult{}
}

func (m *fileWindowManager) key(event gfx.KeyEvent) gfx.EventResult {
	if event.Release {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape && m.chipDrag.pressed {
		m.chipDrag.cancel()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if event.Target.Scope() == hitDocumentTabList || event.Target.Scope() == hitDocumentTabCloseList {
		return m.tabKey(event)
	}
	if d := m.activeDocument(); d != nil {
		return d.key(event)
	}
	return gfx.EventResult{}
}

func (m *fileWindowManager) tabKey(event gfx.KeyEvent) gfx.EventResult {
	index := -1
	if index, _ = event.Target.In(hitDocumentTabList); index < 0 {
		index, _ = event.Target.In(hitDocumentTabCloseList)
	}
	if index < 0 || index >= len(m.order) {
		return gfx.EventResult{}
	}
	switch event.Key {
	case gfx.KeyEnter, gfx.KeySpace:
		if event.Target.Scope() == hitDocumentTabCloseList {
			m.closeTab(index)
		} else {
			m.activate(m.order[index])
		}
		return gfx.EventResult{Handled: true, Repaint: true, Focus: event.Target, FocusVisible: true}
	case gfx.KeyDelete:
		m.closeTab(index)
		return gfx.EventResult{Handled: true, Repaint: true}
	case gfx.KeyLeft:
		index = max(index-1, 0)
	case gfx.KeyRight:
		index = min(index+1, len(m.order)-1)
	case gfx.KeyHome:
		index = 0
	case gfx.KeyEnd:
		index = len(m.order) - 1
	default:
		return gfx.EventResult{}
	}
	key := m.order[index]
	m.activate(key)
	focus := hitDocumentTabList.At(index)
	if event.Target.Scope() == hitDocumentTabCloseList {
		focus = hitDocumentTabCloseList.At(index)
	}
	return gfx.EventResult{Handled: true, Repaint: true, Focus: focus, FocusVisible: true}
}

func (m *fileWindowManager) shortcut(event gfx.KeyEvent) gfx.EventResult {
	if event.Release {
		return gfx.EventResult{}
	}
	if d := m.activeDocument(); d != nil && d.confirm != "" {
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if event.Modifiers&(gfx.ModifierControl|gfx.ModifierMeta) != 0 && strings.EqualFold(event.Text, "w") {
		m.closeActiveTab()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if d := m.activeDocument(); d != nil {
		return d.shortcut(event)
	}
	return gfx.EventResult{}
}

func (m *fileWindowManager) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if result, handled := m.scrollTabs(event); handled {
		return result
	}
	if d := m.activeDocument(); d != nil {
		return d.scroll(event)
	}
	return gfx.EventResult{}
}
