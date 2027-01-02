package workbench

import (
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// The Keychain page keeps two kinds of login material side by side: the SSH keys
// and the identities (a login name and password that several hosts share). A
// tab strip at the page's head switches between them, so the identities are
// found where a user looks for "where my logins are kept".
const (
	keychainKeys uint8 = iota
	keychainIdentities
)

var keychainTabs = [...]uint8{keychainKeys, keychainIdentities}

const keychainSelectionGap = float32(6)

// keychainSelectionToolbarCompact measures exactly what the action row paints:
// count, labelled actions, gaps and its side padding. It chooses named icons
// when the labelled buttons would run outside the table's inner width.
func keychainSelectionToolbarCompact(canvas *gfx.Canvas, available float32, count string, labels ...string) bool {
	width := canvas.TextWidthWeight(count, metrics.FontSizeS, gfx.WeightMedium)
	for _, label := range labels {
		width += toolbarButtonWidth(canvas, label, true)
	}
	width += float32(len(labels))*keychainSelectionGap + 8
	return width > available
}

// declareKeychainSelectionAction gives a batch action a quiet icon in compact
// layouts and its complete labelled button when the header has room.
func (state *State) declareKeychainSelectionAction(canvas *gfx.Canvas, id gfx.ID, label string, icon uint8, enabled, destructive, compact bool, width float32) {
	if compact {
		style := iconButtonQuiet
		if destructive {
			style = iconButtonDanger
		}
		state.declareIconButton(id, icon, label, !enabled, style).Size(toolbarIconButton, toolbarHeight).Shrink(0)
		return
	}
	state.declareButtonSized(id, label, icon, false, destructive, enabled, toolbarFont, false).Size(width, toolbarHeight).Shrink(0)
}

var (
	hitCredentialAdd              = tree.ID(credentialHits, "credential-add")
	hitCredentialEdit             = tree.ID(credentialHits, "credential-edit")
	hitCredentialDelete           = tree.ID(credentialHits, "credential-delete")
	hitCredentialClearSelection   = tree.ID(credentialHits, "credential-clear-selection")
	hitCredentialCopySelectedUser = tree.ID(credentialHits, "credential-copy-selected-user")
	hitCredentialDeleteSelected   = tree.ID(credentialHits, "credential-delete-selected")
	hitCredentialRowMenuDismiss   = tree.ID(credentialHits, "credential-row-menu-dismiss")
	hitCredentialRowList          = tree.Sub(credentialHits, tree.Name("credential-row"))
)

// credentialsSectionUI is what the identities tab's declaration leaves for its
// paint.
type credentialsSectionUI struct {
	empty ui.Box
	// draw paints the empty state's icon. It is kept so a paint does not build a
	// closure for the hook.
	draw func(*ui.DrawContext)
}

// credentialTableSource reads the identities tab's table cells.
type credentialTableSource struct {
	state *State
	// rows are the rows' texts, kept between paints: the usage sentence is
	// formatted again only when the number of hosts or the language changed, so a
	// steady paint allocates nothing.
	rows []credentialRow
	// count is the footer's text, kept the same way.
	count      string
	counted    int
	countedFmt string
}

type credentialRow struct {
	cells    [3]string
	uses     int
	usesFmt  string
	usesNone string
}

func (source *credentialTableSource) Len() int { return len(source.rows) }

func (source *credentialTableSource) Cell(row, column int) string {
	if row < 0 || row >= len(source.rows) || column < 0 || column >= len(source.rows[row].cells) {
		return ""
	}
	return source.rows[row].cells[column]
}

func (source *credentialTableSource) refresh() {
	state := source.state
	m := state.messages.Credentials
	source.rows = slices.Grow(source.rows[:0], len(state.credentials))
	for index, entry := range state.credentials {
		uses := state.credentialUses(entry.ID)
		// What the slot held at the last paint, read before it is overwritten.
		var previous credentialRow
		if index < cap(source.rows) {
			previous = source.rows[:cap(source.rows)][index]
		}
		row := credentialRow{uses: uses, usesFmt: m.UsedByFmt, usesNone: m.UsedByNone}
		row.cells[0], row.cells[1] = entry.Name, entry.User
		switch {
		case previous.cells[2] != "" && previous.uses == uses && previous.usesFmt == m.UsedByFmt && previous.usesNone == m.UsedByNone:
			row.cells[2] = previous.cells[2]
		case uses > 0:
			row.cells[2] = fmt.Sprintf(m.UsedByFmt, uses)
		default:
			row.cells[2] = m.UsedByNone
		}
		source.rows = append(source.rows, row)
	}
	if source.countedFmt != m.CountFmt || source.counted != len(state.credentials) || source.count == "" {
		source.count, source.counted, source.countedFmt = fmt.Sprintf(m.CountFmt, len(state.credentials)), len(state.credentials), m.CountFmt
	}
}

// declareKeychainTabs declares the strip that switches the Keychain page between
// its SSH keys and its identities. It is the page's title: each tab names what
// it shows.
func (state *State) declareKeychainTabs() {
	if state.keychainTabLabel == nil {
		// Kept so a paint builds no closure for the strip.
		state.keychainTabLabel = func(tab uint8) string {
			if tab == keychainIdentities {
				return state.messages.Credentials.Title
			}
			return state.messages.KeyTitle
		}
	}
	state.keychainChoice = state.keychainTab
	ui.Tabs(&state.keychainChoice, keychainTabs[:], state.keychainTabLabel).Size(min(float32(260), state.catalogSectionBounds().Width-32), 34)
	if state.keychainChoice != state.keychainTab {
		state.keychainTab = state.keychainChoice
		state.keysMenu, state.keysMore, state.keysRowMenu = false, false, false
		state.credentialRowMenu = false
	}
}

func (state *State) selectedCredentialIndex() int {
	return slices.IndexFunc(state.credentials, func(entry credential) bool { return entry.ID == state.selectedCredentialID })
}

// declareCredentialsWorkspace declares the Keychain page's identities tab: its
// header, its table or empty state, and its footer.
func (state *State) declareCredentialsWorkspace() {
	canvas := ui.Canvas()
	pal, messages := state.pal, state.messages
	m := messages.Credentials
	selection := m.Selection
	bounds := state.catalogSectionBounds()
	narrow := bounds.Width < 620
	const (
		titleLeast = float32(220)
		gap        = float32(10)
	)
	labeled := toolbarButtonWidth(canvas, m.Edit, true) + gap + toolbarButtonWidth(canvas, m.Delete, false) + gap + toolbarButtonWidth(canvas, m.Add, true) + gap + titleLeast
	condensed := labeled > bounds.Width-36
	editWidth, editIcon := toolbarButtonLayout(canvas, m.Edit, iconPencil, iconPencil, condensed)
	removeWidth, removeIcon := toolbarButtonLayout(canvas, m.Delete, 0, iconTrash, condensed)
	addWidth, addIcon := toolbarButtonLayout(canvas, m.Add, iconPlus, iconPlus, condensed)
	titleRoom := max(bounds.Width-36-editWidth-gap-removeWidth-gap-addWidth, 0)
	if state.selectedCredentialIndex() < 0 && len(state.credentials) > 0 {
		state.selectedCredentialID = state.credentials[0].ID
	}
	row := state.credentialSelection.sync(&state.credentialsTable, len(state.credentials), state.selectedCredentialID, func(index int) string {
		return state.credentials[index].ID
	})
	state.credentialsTable.Select(row)
	selected := state.selectedCredentialIndex()
	selectedCount := state.credentialSelection.checked.Len()
	hasSelectedLoginName := false
	for _, id := range state.credentialSelection.selectedIDs() {
		if entry, ok := state.credentialByID(id); ok && entry.User != "" {
			hasSelectedLoginName = true
			break
		}
	}

	view := &state.sectionBodies.credentials
	draw := view.draw
	*view = credentialsSectionUI{}
	if draw == nil {
		draw = func(d *ui.DrawContext) {
			if len(state.credentials) == 0 {
				state.drawReservedEmptyPage(d.Canvas, state.sectionBodies.credentials.empty, iconKey)
			}
		}
	}
	view.draw = draw
	body := ui.Column().Fill().PadSides(12, 18, 0, 18)
	body.Children(func() {
		if narrow {
			ui.Row().Children(func() { state.declareKeychainTabs() })
		}
		if selectedCount > 0 {
			count := fmt.Sprintf(selection.SelectedFmt, selectedCount)
			compact := keychainSelectionToolbarCompact(canvas, bounds.Width-36, count,
				selection.ClearSelection, selection.CopySelected, selection.DeleteSelected)
			selectedAddWidth, _ := toolbarButtonLayout(canvas, m.Add, iconPlus, iconPlus, condensed)
			selectedTitleRoom := max(bounds.Width-36-selectedAddWidth-gap, 0)
			ui.Column().FillWidth().Gap(keychainSelectionGap).Children(func() {
				ui.Row().Items(ui.Center).Children(func() {
					ui.Column().Grow(1).PadSides(3, 0, 0, 0).Children(func() {
						if !narrow {
							state.declareKeychainTabs()
						}
						ui.Paragraph(m.Description, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Width(min(bounds.Width*0.62, selectedTitleRoom)).MarginSides(6, 0, 0, 0)
					})
					state.declareButtonSized(hitCredentialAdd, m.Add, addIcon, true, false, len(state.credentials) < maxCredentials, toolbarFont, condensed).
						Size(addWidth, toolbarHeight).Shrink(0)
				})
				ui.Divider().Background(pal.line)
				ui.Row().FillWidth().MinHeight(40).Items(ui.Center).Gap(keychainSelectionGap).PadSides(3, 4, 3, 4).Children(func() {
					countWidth := canvas.TextWidthWeight(count, metrics.FontSizeS, gfx.WeightMedium)
					ui.Text(count).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).Grow(1).MinWidth(countWidth).Shrink(1)
					clearWidth, clearIcon := toolbarButtonLayout(canvas, selection.ClearSelection, iconClose, iconClose, compact)
					copyWidth, copyIcon := toolbarButtonLayout(canvas, selection.CopySelected, iconCopy, iconCopy, compact)
					deleteWidth, deleteIcon := toolbarButtonLayout(canvas, selection.DeleteSelected, iconTrash, iconTrash, compact)
					state.declareKeychainSelectionAction(canvas, hitCredentialClearSelection, selection.ClearSelection, clearIcon, true, false, compact, clearWidth)
					state.declareKeychainSelectionAction(canvas, hitCredentialCopySelectedUser, selection.CopySelected, copyIcon, hasSelectedLoginName, false, compact, copyWidth)
					state.declareKeychainSelectionAction(canvas, hitCredentialDeleteSelected, selection.DeleteSelected, deleteIcon, true, true, compact, deleteWidth)
				})
			})
			state.openCredentialRowMenuOn(ui.Canvas())
			state.declareCredentialRowMenu()
		} else {
			ui.Row().Children(func() {
				ui.Column().Grow(1).PadSides(3, 0, 0, 0).Children(func() {
					if !narrow {
						state.declareKeychainTabs()
					}
					ui.Paragraph(m.Description, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Width(min(bounds.Width*0.62, titleRoom)).MarginSides(6, 0, 0, 0)
				})
				cursor := state.credentialsTable.Selected()
				canEditSelected := selectedCount == 1 && cursor >= 0 && cursor < len(state.credentials) && state.credentialSelection.checked.Has(cursor)
				state.declareButtonSized(hitCredentialEdit, m.Edit, editIcon, false, false, selectedCount == 1 && canEditSelected && selected >= 0, toolbarFont, condensed).Size(editWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
				state.declareButtonSized(hitCredentialDelete, m.Delete, removeIcon, false, false, selectedCount == 1 && canEditSelected && selected >= 0, toolbarFont, condensed).Size(removeWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
				state.declareButtonSized(hitCredentialAdd, m.Add, addIcon, true, false, len(state.credentials) < maxCredentials, toolbarFont, condensed).Size(addWidth, toolbarHeight).Shrink(0)
			})
		}
		state.credentialRows.state = state
		state.credentialRows.refresh()
		if len(state.credentials) == 0 {
			view.empty = state.reserveEmptyPage(bounds, m.Empty, "", m.Add, hitCredentialAdd, iconKey, true)
		} else {
			state.credentialColumns = [...]components.TableColumn{
				{Title: messages.KeyColumnName, Width: 240},
				{Title: m.User, Width: 200},
				{Title: m.ColumnUsage},
			}
			row := state.credentialSelection.sync(&state.credentialsTable, len(state.credentials), state.selectedCredentialID, func(index int) string {
				return state.credentials[index].ID
			})
			state.credentialsTable.Select(row)
			state.credentialsTable.Selection = &state.credentialSelection.checked
			ui.Table(&state.credentialsTable, ui.TableSpec{
				Rows: hitCredentialRowList, Columns: state.credentialColumns[:], FitHeadings: true, Source: &state.credentialRows,
				Checkboxes: true, SelectAllLabel: selection.SelectAll, SelectRowLabel: selection.SelectRowLabel,
			}).Grow(1).Shrink(1)
			// A click or an arrow key chose a row: the buttons follow it. Otherwise
			// the table shows the identity the application selected.
			if state.credentialsTable.Changed() && state.modal == modalNone {
				if row := state.credentialsTable.Selected(); row >= 0 && row < len(state.credentials) {
					state.selectedCredentialID = state.credentials[row].ID
					state.credentialSelection.active = state.credentials[row].ID
				}
			}
		}
		ui.Divider().Background(pal.line)
		ui.Row().Height(50).PadSides(8, 0, 0, 0).Gap(4).Items(ui.Start).Children(func() {
			ui.Text(state.credentialRows.count).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).LineHeight(22).Shrink(0)
		})
	})
	body.Clip().DrawOver(view.draw)
}

// clickCredentialPage handles the identities tab's buttons.
func (state *State) clickCredentialPage(id gfx.ID) bool {
	if state.modal != modalNone {
		return false
	}
	switch id {
	case hitCredentialAdd:
		state.openCredentialDialog("")
	case hitCredentialEdit:
		if index := state.selectedCredentialIndex(); index >= 0 && state.credentialSelection.checked.Len() == 1 && state.credentialSelection.checked.Has(state.credentialsTable.Selected()) {
			state.openCredentialDialog(state.credentials[index].ID)
		}
	case hitCredentialDelete:
		if index := state.selectedCredentialIndex(); index >= 0 && state.credentialSelection.checked.Len() == 1 && state.credentialSelection.checked.Has(state.credentialsTable.Selected()) {
			state.askDeleteCredential(index)
		}
	case hitCredentialClearSelection:
		state.credentialSelection.clear(&state.credentialsTable)
	case hitCredentialCopySelectedUser:
		m := state.messages.Credentials.Selection
		var users []string
		for _, id := range state.credentialSelection.selectedIDs() {
			if entry, ok := state.credentialByID(id); ok && entry.User != "" {
				users = append(users, entry.User)
			}
		}
		if len(users) > 0 {
			state.writeClipboardText(strings.Join(users, "\n"), func() {
				state.status = fmt.Sprintf(m.CopiedSelectedFmt, len(users))
			}, func(err error) {
				state.showActionFailure(m.CopySelected, err, state.messages.ActionFeedback.ClipboardFailed)
			})
		}
	case hitCredentialDeleteSelected:
		state.askDeleteSelectedCredentials()
	default:
		return false
	}
	return true
}

// openCredentialRowMenuOn selects the identity a secondary press landed on and
// opens the same edit and delete actions available in the toolbar.
func (state *State) openCredentialRowMenuOn(canvas *gfx.Canvas) {
	index, event, ok := canvas.PointerIn(hitCredentialRowList)
	if !ok || event.Kind != gfx.PointerDown || event.Button != gfx.PointerButtonSecondary ||
		state.modal != modalNone || state.activeSection != sectionKeys || state.keychainTab != keychainIdentities ||
		index < 0 || index >= len(state.credentials) {
		return
	}
	state.selectedCredentialID = state.credentials[index].ID
	state.credentialsTable.Select(index)
	state.credentialSelection.rightClick(&state.credentialsTable, index)
	state.credentialSelection.initialized = true
	state.keysMenu, state.keysMore, state.keysRowMenu = false, false, false
	state.credentialRowMenu, state.credentialRowMenuAt = true, gfx.Point{X: event.X, Y: event.Y}
	canvas.Consume()
}

// declareCredentialRowMenu declares the menu for the identity row that was
// right-clicked. Its actions use the selected identity just like the toolbar.
func (state *State) declareCredentialRowMenu() {
	if !state.credentialRowMenu {
		return
	}
	if state.activeSection != sectionKeys || state.keychainTab != keychainIdentities || state.modal != modalNone || state.selectedCredentialIndex() < 0 {
		state.credentialRowMenu = false
		return
	}
	m := state.messages.Credentials
	var rows menuRows
	rows.add(components.ContextMenuItem{ID: hitCredentialEdit, Label: m.Edit, Icon: lucideIcons[iconPencil]})
	rows.add(components.ContextMenuItem{ID: hitCredentialDelete, Label: m.Delete, Icon: lucideIcons[iconTrash], Variant: components.ContextMenuItemDestructive})
	state.declareRowsMenu(&state.credentialRowMenu, state.credentialRowMenuAt, hitCredentialRowMenuDismiss, &rows, state.chooseCredentialMenu)
}

func (state *State) chooseCredentialMenu(id gfx.ID) {
	if id == hitCredentialDelete {
		if state.credentialSelection.checked.Len() > 1 {
			state.askDeleteSelectedCredentials()
			return
		}
		state.credentialSelection.selectIDs([]string{state.selectedCredentialID})
		if index := state.selectedCredentialIndex(); index >= 0 {
			state.askDeleteCredential(index)
		}
		return
	}
	if id == hitCredentialEdit {
		if index := state.selectedCredentialIndex(); index >= 0 {
			state.openCredentialDialog(state.credentials[index].ID)
		}
		return
	}
	state.clickCredentialPage(id)
}
