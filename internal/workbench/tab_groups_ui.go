package workbench

import (
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	layoutcore "motty/internal/workspace"
)

var (
	tabGroupHits             = tree.Feature("tab-group-editor")
	tabGroupEditorScope      = tree.Sub(tabGroupHits, tree.Name("popover"))
	hitTabGroupEditorDismiss = tree.ID(tabGroupHits, "dismiss")
	hitTabGroupNameField     = tree.ID(tabGroupHits, "name")
	hitTabGroupColors        = tree.Sub(tabGroupHits, tree.Name("colors"))
	hitTabGroupNewTab        = tree.ID(tabGroupHits, "new-tab")
	hitTabGroupToggle        = tree.ID(tabGroupHits, "toggle-collapse")
	hitTabGroupUngroup       = tree.ID(tabGroupHits, "ungroup")
	hitTabGroupClose         = tree.ID(tabGroupHits, "close")
)

const tabGroupEditorWidth = float32(236)

type tabGroupEditorState struct {
	open         bool
	groupID      layoutcore.TabGroupID
	editor       text.Editor
	input        ui.Field
	bound        bool
	lastSynced   string
	focusPending bool
}

func (state *State) openTabGroupEditor(groupID layoutcore.TabGroupID) {
	group, ok := state.deck.TabGroup(groupID)
	if !ok {
		return
	}
	ed := &state.tabGroupEditor
	ed.open = true
	ed.groupID = groupID
	ed.editor = text.Editor{}
	ed.editor.Insert(group.Title)
	ed.editor.SetSelection(text.Range{End: ed.editor.RuneCount()})
	ed.input.Bind(&ed.editor)
	ed.bound = true
	ed.lastSynced = group.Title
	ed.focusPending = true
	state.tabMenu.open = false
	state.tabPickerOpen = false
	state.pendingFocus = hitTabGroupNameField
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

func (state *State) closeTabGroupEditor() {
	ed := &state.tabGroupEditor
	if !ed.open {
		return
	}
	state.syncTabGroupEditorTitle()
	ed.open = false
	ed.groupID = 0
	ed.focusPending = false
}

func (state *State) openTabGroupEditorOn(canvas *gfx.Canvas, groupID layoutcore.TabGroupID, pillID gfx.ID) {
	event, ok := canvas.PointerOn(pillID)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.modal != modalNone {
		return
	}
	state.openTabGroupEditor(groupID)
	canvas.Consume()
}

func (state *State) syncTabGroupEditorTitle() {
	ed := &state.tabGroupEditor
	if !ed.open || ed.groupID == 0 {
		return
	}
	title := strings.TrimSpace(ed.editor.String())
	if title == ed.lastSynced {
		return
	}
	group, ok := state.deck.TabGroup(ed.groupID)
	if !ok {
		return
	}
	ed.lastSynced = title
	if group.Title != title {
		_ = state.deck.SetTabGroupMeta(ed.groupID, title, group.Color)
		state.chrome.geometry.valid = false
		state.save()
	}
}

func (state *State) tabGroupPillBox(groupID layoutcore.TabGroupID) (ui.Box, bool) {
	for index := range state.chrome.bar.tabs {
		tab := &state.chrome.bar.tabs[index]
		if tab.groupPill && tab.group.ID == groupID {
			return tab.box, true
		}
	}
	return ui.Box{}, false
}

// declareTabGroupEditor declares the floating Edge-style group editor popover
// anchored directly beneath the active group's pill.
func (state *State) declareTabGroupEditor() {
	ed := &state.tabGroupEditor
	if !ed.open {
		return
	}
	if state.tabOrientation != tabsHorizontal || state.modal != modalNone {
		state.closeTabGroupEditor()
		return
	}
	if _, ok := state.deck.TabGroup(ed.groupID); !ok {
		ed.open = false
		ed.groupID = 0
		return
	}
	state.syncTabGroupEditorTitle()

	anchor, found := state.tabGroupPillBox(ed.groupID)
	if !found {
		return
	}
	if !ed.bound {
		ed.input.Bind(&ed.editor)
		ed.bound = true
	}

	ui.PopupLayer(dialogLayer)
	spec := ui.PopoverSpec{
		Scope:            tabGroupEditorScope.ID(tree.Name("surface")),
		DismissID:        hitTabGroupEditorDismiss,
		InitialFocusID:   hitTabGroupNameField,
		Side:             components.PopoverBottom,
		Align:            ui.Start,
		Offset:           4,
		Width:            tabGroupEditorWidth,
		KeepOpenOnAnchor: false,
	}
	if ed.focusPending {
		ed.focusPending = false
	}
	if ui.Popover(anchor, &ed.open, spec, state.declareTabGroupEditorBody) {
		state.closeTabGroupEditor()
	}
}

func (state *State) declareTabGroupEditorBody() {
	ed := &state.tabGroupEditor
	group, ok := state.deck.TabGroup(ed.groupID)
	if !ok {
		return
	}
	m, pal := state.messages, state.pal
	labels := tabGroupColorLabels(&m)
	ui.Column().FillWidth().Gap(8).Children(func() {
		ui.TextField(&ed.input, m.TabGroupNamePlaceholder, m.TabGroupNamePlaceholder, ui.WithID(hitTabGroupNameField)).
			FillWidth().Height(28)

		// Color swatch selector row.
		ui.Row().FillWidth().Height(24).Items(ui.Center).Justify(ui.Between).Children(func() {
			for i, color := range tabGroupColors {
				checked := strings.EqualFold(group.Color, color)
				ui.ColorSwatch(hostAccent(color), checked, labels[i]).
					Hit(hitTabGroupColors.At(i), labels[i]).
					Size(20, 20).Shrink(0).Flush().TabStop(checked)
			}
		})

		ui.Divider().Height(1).FillWidth().Background(pal.line)

		ui.Column().FillWidth().Gap(2).Children(func() {
			state.declareTabGroupEditorAction(hitTabGroupNewTab, iconPlus, m.TabGroupNewTab, false)
			toggleLabel, toggleIcon := m.TabGroupCollapse, uint8(iconChevronLeft)
			if group.Collapsed {
				toggleLabel, toggleIcon = m.TabGroupExpand, uint8(iconChevronRight)
			}
			state.declareTabGroupEditorAction(hitTabGroupToggle, toggleIcon, toggleLabel, false)
			state.declareTabGroupEditorAction(hitTabGroupUngroup, iconColumns2, m.TabGroupUngroup, false)
			state.declareTabGroupEditorAction(hitTabGroupClose, iconClose, m.TabGroupClose, true)
		})
	})
}

func (state *State) declareTabGroupEditorAction(id gfx.ID, icon uint8, label string, danger bool) {
	pal := state.pal
	hovered := ui.Canvas().Hovered() == id
	fg := pal.text
	var bg gfx.Color
	if danger {
		fg = pal.danger
		if hovered {
			bg = pal.danger.WithAlpha(0.14)
		}
	} else if hovered {
		bg = pal.tabHover
	}
	ui.Row().FillWidth().Height(contextMenuRow).PadSides(0, 8, 0, 8).Gap(8).Items(ui.Center).
		Radius(radius.item).Background(bg).
		HitWith(id, label, gfx.HitOptions{Role: gfx.RoleMenuItem}).Children(func() {
		ui.Icon(lucideIcons[icon]).Size(14, 14).Color(fg).Shrink(0)
		ui.Text(label).FontSize(metrics.FontSizeS).Color(fg).Ellipsis().Grow(1)
	})
}

func (state *State) clickTabGroupEditor(id gfx.ID) bool {
	ed := &state.tabGroupEditor
	if !ed.open {
		return false
	}
	if id == hitTabGroupEditorDismiss {
		state.closeTabGroupEditor()
		return true
	}
	if index, ok := id.In(hitTabGroupColors); ok && index >= 0 && index < len(tabGroupColors) {
		if group, exists := state.deck.TabGroup(ed.groupID); exists {
			_ = state.deck.SetTabGroupMeta(ed.groupID, group.Title, tabGroupColors[index])
			state.chrome.geometry.valid = false
			state.save()
		}
		return true
	}
	switch id {
	case hitTabGroupNameField:
		return true
	case hitTabGroupNewTab:
		state.newTabInGroup(ed.groupID)
		return true
	case hitTabGroupToggle:
		gid := ed.groupID
		state.closeTabGroupEditor()
		state.toggleTabGroupCollapsed(gid)
		return true
	case hitTabGroupUngroup:
		state.ungroupTabGroup(ed.groupID)
		return true
	case hitTabGroupClose:
		state.closeTabGroup(ed.groupID)
		return true
	}
	return false
}

func (state *State) tabGroupEditorKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	ed := &state.tabGroupEditor
	if !ed.open || event.Release {
		return gfx.EventResult{}, false
	}
	if event.Key == gfx.KeyEscape {
		state.closeTabGroupEditor()
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	if event.Key == gfx.KeyEnter && event.Target == hitTabGroupNameField && !event.Repeat {
		if _, composing := ed.editor.Composition(); !composing {
			state.closeTabGroupEditor()
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
	}
	var options [len(tabGroupColors)]components.RadioOption
	for index := range tabGroupColors {
		options[index] = components.RadioOption{ID: hitTabGroupColors.At(index)}
	}
	if next, ok := components.RadioGroupKeyDown(event.Target, options[:], components.DirectionLTR, event.Key); ok {
		return gfx.EventResult{Handled: true, Repaint: true, Focus: next, FocusVisible: true}, true
	}
	return gfx.EventResult{}, false
}
