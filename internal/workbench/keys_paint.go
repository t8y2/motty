package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// keysSectionUI is what the keychain page's declaration leaves for its paint.
type keysSectionUI struct {
	empty, addButton, removeButton, editButton, moreButton ui.Box
	removeWidth, editWidth, moreWidth, addWidth            float32
	removeIcon, editIcon, moreIcon, addIcon                uint8
	condensed                                              bool
	// draw is the page hook that paints the empty state and the Add Key menu. It
	// is kept so a paint does not build a closure for the hook.
	draw func(*ui.DrawContext)
}

// declareKeysWorkspace declares the keychain page in the workbench page: its
// header, its open/empty body and its footer. The buttons, the table and the
// empty state's icon are painted into the slots it leaves.
func (state *State) declareKeysWorkspace() {
	if state.keychainTab == keychainIdentities {
		state.declareCredentialsWorkspace()
		return
	}
	state.syncKeyTable()
	canvas := ui.Canvas()
	pal, messages := state.pal, state.messages
	bounds := state.catalogSectionBounds()
	narrow := bounds.Width < 620
	// The title keeps a readable column beside the buttons; a card too narrow for
	// both shows the buttons as their icons, whose tooltips name them.
	const (
		titleLeast = float32(220)
		gap        = float32(10)
	)
	labeled := toolbarButtonWidth(canvas, messages.KeyEdit, true) + gap + toolbarButtonWidth(canvas, messages.KeyRemove, false) + gap + toolbarIconButton + gap + toolbarButtonWidth(canvas, messages.KeyAdd, true) + gap + titleLeast
	condensed := labeled > bounds.Width-36
	editWidth, editIcon := toolbarButtonLayout(canvas, messages.KeyEdit, iconPencil, iconPencil, condensed)
	removeWidth, removeIcon := toolbarButtonLayout(canvas, messages.KeyRemove, 0, iconTrash, condensed)
	// More is always its icon: its label is the tooltip.
	moreWidth, moreIcon := toolbarIconButton, iconEllipsis
	addWidth, addIcon := toolbarButtonLayout(canvas, messages.KeyAdd, iconPlus, iconPlus, condensed)
	titleRoom := max(bounds.Width-36-editWidth-gap-removeWidth-gap-moreWidth-gap-addWidth, 0)
	statusColor, statusValue := pal.muted, ""
	selected, hasSelection := state.identityByID(state.selectedIdentityID)
	if hasSelection {
		statusValue = selected.Path
		if selected.Stored {
			statusValue = messages.KeyStoredIn
		}
		if selected.Error != "" {
			statusColor, statusValue = pal.danger, selected.Error
		}
	}
	canEdit := state.keyCan(keyActionEdit)
	moreEnabled := hasSelection
	selectedCount := state.keySelection.checked.Len()
	selectedRow := state.keysTable.Selected()
	singleKey := selectedCount == 1 && selectedRow >= 0 && selectedRow < len(state.identities) && state.keySelection.checked.Has(selectedRow)
	canRemove := selectedCount > 0
	hasPublicKey := false
	for _, identity := range state.selectedKeyRecords() {
		hasPublicKey = hasPublicKey || identity.Error == "" && identity.PublicKey != ""
	}
	view := &state.sectionBodies.keys
	draw := view.draw
	*view = keysSectionUI{
		editWidth: editWidth, removeWidth: removeWidth, moreWidth: moreWidth, addWidth: addWidth,
		editIcon: editIcon, removeIcon: removeIcon, moreIcon: moreIcon, addIcon: addIcon,
		condensed: condensed,
	}
	if draw == nil {
		draw = func(d *ui.DrawContext) { state.paintKeysWorkspace(d.Canvas) }
	}
	view.draw = draw
	body := ui.Column().Fill().PadSides(12, 18, 0, 18)
	body.Children(func() {
		if narrow {
			ui.Row().Children(func() { state.declareKeychainTabs() })
		}
		if selectedCount > 0 {
			count := fmt.Sprintf(messages.Keychain.SelectedFmt, selectedCount)
			compact := keychainSelectionToolbarCompact(canvas, bounds.Width-36, count,
				messages.RuleManagement.ClearSelection, messages.Keychain.CopySelectedPublic,
				messages.Keychain.ExportSelectedPublic, messages.Keychain.RemoveSelected)
			selectedAddWidth, _ := toolbarButtonLayout(canvas, messages.KeyAdd, iconPlus, iconPlus, condensed)
			selectedTitleRoom := max(bounds.Width-36-selectedAddWidth-gap, 0)
			ui.Column().FillWidth().Gap(keychainSelectionGap).Children(func() {
				ui.Row().Items(ui.Center).Children(func() {
					ui.Column().Grow(1).PadSides(3, 0, 0, 0).Children(func() {
						if !narrow {
							state.declareKeychainTabs()
						}
						ui.Paragraph(messages.KeyDescription, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Width(min(bounds.Width*0.62, selectedTitleRoom)).MarginSides(6, 0, 0, 0)
					})
					view.addButton = state.declareButtonSized(hitKeysAdd, messages.KeyAdd, addIcon, true, false, true, toolbarFont, condensed).Size(addWidth, toolbarHeight).Shrink(0)
				})
				ui.Divider().Background(pal.line)
				ui.Row().FillWidth().MinHeight(40).Items(ui.Center).Gap(keychainSelectionGap).PadSides(3, 4, 3, 4).Children(func() {
					countWidth := canvas.TextWidthWeight(count, metrics.FontSizeS, gfx.WeightMedium)
					ui.Text(count).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Grow(1).MinWidth(countWidth).Shrink(1)
					clearWidth, clearIcon := toolbarButtonLayout(canvas, messages.RuleManagement.ClearSelection, iconClose, iconClose, compact)
					copyWidth, copyIcon := toolbarButtonLayout(canvas, messages.Keychain.CopySelectedPublic, iconCopy, iconCopy, compact)
					exportWidth, exportIcon := toolbarButtonLayout(canvas, messages.Keychain.ExportSelectedPublic, iconDownload, iconDownload, compact)
					removeWidth, removeIcon := toolbarButtonLayout(canvas, messages.Keychain.RemoveSelected, iconTrash, iconTrash, compact)
					state.declareKeychainSelectionAction(canvas, hitKeysClearSelection, messages.RuleManagement.ClearSelection, clearIcon, true, false, compact, clearWidth)
					state.declareKeychainSelectionAction(canvas, hitKeysCopySelectedPublic, messages.Keychain.CopySelectedPublic, copyIcon, hasPublicKey, false, compact, copyWidth)
					state.declareKeychainSelectionAction(canvas, hitKeysExportSelectedPublic, messages.Keychain.ExportSelectedPublic, exportIcon, hasPublicKey, false, compact, exportWidth)
					state.declareKeychainSelectionAction(canvas, hitKeysRemoveSelected, messages.Keychain.RemoveSelected, removeIcon, canRemove, true, compact, removeWidth)
				})
			})
			state.declareKeysMenu(view.addButton)
			state.declareKeysRowMenu()
			state.openKeysRowMenuOn(ui.Canvas())
		} else {
			ui.Row().Items(ui.Center).Children(func() {
				ui.Column().Grow(1).PadSides(3, 0, 0, 0).Children(func() {
					if !narrow {
						state.declareKeychainTabs()
					}
					ui.Paragraph(messages.KeyDescription, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Width(min(bounds.Width*0.62, titleRoom)).MarginSides(6, 0, 0, 0)
				})
				view.editButton = state.declareButtonSized(hitKeysEdit, messages.KeyEdit, editIcon, false, false, singleKey && canEdit, toolbarFont, condensed).Size(editWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
				view.removeButton = state.declareButtonSized(hitKeysRemove, messages.KeyRemove, removeIcon, false, false, singleKey, toolbarFont, condensed).Size(removeWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
				view.moreButton = state.declareButtonSized(hitKeysMore, messages.KeyMore, moreIcon, false, false, singleKey && moreEnabled, toolbarFont, true).Size(moreWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
				view.addButton = state.declareButtonSized(hitKeysAdd, messages.KeyAdd, addIcon, true, false, true, toolbarFont, condensed).Size(addWidth, toolbarHeight).Shrink(0)
				state.declareKeysMenu(view.addButton)
				state.declareKeysMoreMenu(view.moreButton)
				state.declareKeysRowMenu()
				state.openKeysRowMenuOn(ui.Canvas())
			})
		}
		if len(state.identities) == 0 {
			view.empty = state.reserveEmptyPage(bounds, messages.KeyEmpty, "", messages.KeyAdd, hitKeysAdd, iconKey, true)
		} else {
			state.keysColumns = [...]components.TableColumn{
				{Title: messages.KeyColumnName, Width: 190},
				{Title: messages.KeyColumnType, Width: 150},
				{Title: messages.KeyColumnProtection, Width: 120},
				{Title: messages.KeyColumnCertificate, Width: 105},
				{Title: messages.KeyColumnFingerprint},
			}
			state.keysTable.Selection = &state.keySelection.checked
			ui.Table(&state.keysTable, ui.TableSpec{
				Rows: hitKeyRowList, Columns: state.keysColumns[:], FitHeadings: true, Source: &state.keysRows,
				Checkboxes: true, SelectAllLabel: messages.Keychain.SelectAll, SelectRowLabel: messages.Keychain.SelectRow,
				Scrollbar: hitKeysScrollThumb, ScrollbarLabel: messages.KeyListScroll,
				ScrollbarGutter: catalogBarGutter,
			}).Grow(1).Shrink(1)
			// A click or an arrow key chose a row: the detail follows it. Otherwise
			// the table shows the key the application selected; the table lays out
			// after the declaration, so this paint already shows it.
			if state.keysTable.Changed() && state.modal == modalNone {
				state.takeKeyTableSelection()
			}
		}
		ui.Divider().Background(pal.line)
		ui.Row().Height(50).PadSides(8, 0, 0, 0).Gap(4).Items(ui.Start).Children(func() {
			ui.Text(state.identityCountText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).LineHeight(22).Width(120).Shrink(0)
			if statusValue != "" {
				ui.Text(statusValue).FontSize(metrics.FontSizeS).Color(statusColor).LineHeight(22).Grow(1)
			}
		})
	})
	body.Clip().DrawOver(view.draw)
}

// paintKeysWorkspace paints the keychain page's empty state and Add Key menu into
// the slots its declaration left. A table is painted by the page itself.
func (state *State) paintKeysWorkspace(canvas *gfx.Canvas) {
	view := &state.sectionBodies.keys
	if len(state.identities) == 0 {
		state.drawReservedEmptyPage(canvas, view.empty, iconKey)
	}
}

// declareKeysMenu declares the ways to add a key under the Add Key button. A
// choice runs as if its control had been clicked.
func (state *State) declareKeysMenu(anchor ui.Box) {
	if !state.keysMenu {
		return
	}
	m := state.messages
	ui.PopupLayer(dialogLayer)
	ui.Menu(anchor, &state.keysMenu, func(menu *ui.MenuItems) {
		menu.WidthRange(220, 220)
		for _, way := range [...]struct {
			id    gfx.ID
			label string
		}{{hitKeysImport, m.KeyImport}, {hitKeysPaste, m.KeyPaste}, {hitKeysGenerate, m.KeyGenerate}} {
			if menu.Item(way.label).Clicked() {
				ui.After(func() { state.click(way.id, true) })
			}
		}
	})
}

// keyAction is something the Keychain page can do with the selected key.
type keyAction uint8

const (
	keyActionCopyPublic keyAction = iota
	keyActionCopyPrivate
	keyActionEdit
	keyActionExport
	keyActionDeploy
	keyActionPassphrase
	keyActionCertificate
)

// keyCan says whether an action applies to the selected key. It is the one place
// the toolbar, the More menu and a row's menu take their disabled rows from.
func (state *State) keyCan(action keyAction) bool {
	selected, ok := state.identityByID(state.selectedIdentityID)
	if !ok {
		return false
	}
	usable := selected.Error == ""
	switch action {
	case keyActionCopyPublic, keyActionExport:
		return usable
	case keyActionCopyPrivate:
		// A security key keeps its private half in the device: there is none to copy.
		return usable && !selected.SecurityKey
	case keyActionEdit:
		// Only a key Motty keeps is Motty's to rewrite.
		return usable && !selected.SecurityKey && selected.Stored
	case keyActionDeploy:
		return usableDeployIdentity(selected)
	case keyActionPassphrase:
		return selected.Encrypted && !selected.SecurityKey
	case keyActionCertificate:
		return usable && selected.Stored
	}
	return false
}

// keyActionRows is what a key's More menu and its row's menu offer: handing the
// key over, then what is kept with it. Edit and Remove are on the toolbar, and a
// row's menu adds them in front.
func (state *State) keyActionRows(rows *menuRows, withToolbarActions bool) {
	m := state.messages
	icon := func(kind uint8) gfx.Icon { return lucideIcons[kind] }
	if withToolbarActions {
		rows.add(components.ContextMenuItem{ID: hitKeysEdit, Label: m.KeyEdit, Icon: icon(iconPencil), Disabled: state.keySelection.checked.Len() != 1 || !state.keyCan(keyActionEdit)})
		rows.separate()
	}
	rows.add(components.ContextMenuItem{ID: hitKeysCopyPublic, Label: m.KeyCopyPublic, Icon: icon(iconCopy), Disabled: !state.keyCan(keyActionCopyPublic)})
	rows.add(components.ContextMenuItem{ID: hitKeysCopyPrivate, Label: m.KeyCopyPrivate, Icon: icon(iconCopy), Disabled: !state.keyCan(keyActionCopyPrivate)})
	rows.add(components.ContextMenuItem{ID: hitKeysExport, Label: m.KeyExport, Icon: icon(iconDownload), Disabled: !state.keyCan(keyActionExport)})
	rows.add(components.ContextMenuItem{ID: hitKeysDeploy, Label: m.KeyDeploy, Icon: icon(iconUpload), Disabled: !state.keyCan(keyActionDeploy)})
	rows.separate()
	rows.add(components.ContextMenuItem{ID: hitKeysPassphrase, Label: m.KeySavePassphrase, Icon: icon(iconLock), Disabled: !state.keyCan(keyActionPassphrase)})
	rows.add(components.ContextMenuItem{ID: hitKeysCertificate, Label: m.KeyCertificate, Icon: icon(iconCircleCheck), Disabled: !state.keyCan(keyActionCertificate)})
	if withToolbarActions {
		rows.separate()
		rows.add(components.ContextMenuItem{ID: hitKeysRemove, Label: m.KeyRemove, Icon: icon(iconTrash), Variant: components.ContextMenuItemDestructive})
	}
}

// declareKeysMoreMenu declares the menu under the toolbar's More button.
func (state *State) declareKeysMoreMenu(anchor ui.Box) {
	if !state.keysMore {
		return
	}
	if _, ok := state.identityByID(state.selectedIdentityID); !ok || state.modal != modalNone {
		state.keysMore = false
		return
	}
	var rows menuRows
	state.keyActionRows(&rows, false)
	state.declareMenuOn(&state.keysMore, anchor, &rows, state.chooseKeysMenu)
}

// openKeysRowMenuOn is called while painting a key's row: when this paint is the
// event pass of a secondary press on it, the key is selected and its menu opens
// there.
func (state *State) openKeysRowMenuOn(canvas *gfx.Canvas) {
	index, event, ok := canvas.PointerIn(hitKeyRowList)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary || state.modal != modalNone || state.activeSection != sectionKeys {
		return
	}
	if index < 0 || index >= len(state.identities) {
		return
	}
	state.selectKeyRow(index)
	state.keysMenu, state.keysMore = false, false
	state.keysRowMenu, state.keysRowMenuAt = true, gfx.Point{X: event.X, Y: event.Y}
	canvas.Consume()
}

// declareKeysRowMenu declares the menu of the row a right click opened.
func (state *State) declareKeysRowMenu() {
	if !state.keysRowMenu {
		return
	}
	if _, ok := state.identityByID(state.selectedIdentityID); !ok || state.modal != modalNone || state.activeSection != sectionKeys || state.keychainTab != keychainKeys {
		state.keysRowMenu = false
		return
	}
	var rows menuRows
	state.keyActionRows(&rows, true)
	state.declareRowsMenu(&state.keysRowMenu, state.keysRowMenuAt, hitKeysMenuDismiss, &rows, state.chooseKeysMenu)
}

// chooseKeysMenu runs a choice of the More menu or a row's menu, which closed
// with it. The choices are the toolbar's own identities.
func (state *State) chooseKeysMenu(id gfx.ID) {
	if id == hitKeysDeploy {
		state.openHostKeyDeployment()
		return
	}
	if id == hitKeysEdit {
		state.editSelectedKey()
		return
	}
	state.clickKeys(id)
}
