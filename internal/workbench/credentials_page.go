package workbench

import (
	"fmt"
	"slices"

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

var (
	hitCredentialAdd     = tree.ID(credentialHits, "credential-add")
	hitCredentialEdit    = tree.ID(credentialHits, "credential-edit")
	hitCredentialDelete  = tree.ID(credentialHits, "credential-delete")
	hitCredentialRowList = tree.Sub(credentialHits, tree.Name("credential-row"))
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
func (state *State) declareKeychainTabs(c ui.C) {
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
	ui.Tabs(c, &state.keychainChoice, keychainTabs[:], state.keychainTabLabel).Size(min(float32(260), state.catalogSectionBounds().Width*0.45), 34)
	if state.keychainChoice != state.keychainTab {
		state.keychainTab = state.keychainChoice
		state.keysMenu, state.keysMore, state.keysRowMenu = false, false, false
	}
}

func (state *State) selectedCredentialIndex() int {
	return slices.IndexFunc(state.credentials, func(entry credential) bool { return entry.ID == state.selectedCredentialID })
}

// declareCredentialsWorkspace declares the Keychain page's identities tab: its
// header, its table or empty state, and its footer.
func (state *State) declareCredentialsWorkspace(c ui.C) {
	canvas := c.Canvas()
	pal, messages := state.pal, state.messages
	m := messages.Credentials
	bounds := state.catalogSectionBounds()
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
	selected := state.selectedCredentialIndex()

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
	body := ui.Column(c).Fill().PadSides(12, 18, 0, 18)
	body.Children(func() {
		ui.Row(c).Children(func() {
			ui.Column(c).Grow(1).PadSides(3, 0, 0, 0).Children(func() {
				state.declareKeychainTabs(c)
				ui.Paragraph(c, m.Description, 3).FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(22).Width(min(bounds.Width*0.62, titleRoom)).MarginSides(6, 0, 0, 0)
			})
			state.declareButtonSized(c, hitCredentialEdit, m.Edit, editIcon, false, false, selected >= 0, toolbarFont, condensed).Size(editWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
			state.declareButtonSized(c, hitCredentialDelete, m.Delete, removeIcon, false, false, selected >= 0, toolbarFont, condensed).Size(removeWidth, toolbarHeight).MarginSides(0, gap, 0, 0).Shrink(0)
			state.declareButtonSized(c, hitCredentialAdd, m.Add, addIcon, true, false, len(state.credentials) < maxCredentials, toolbarFont, condensed).Size(addWidth, toolbarHeight).Shrink(0)
		})
		state.credentialRows.state = state
		state.credentialRows.refresh()
		if len(state.credentials) == 0 {
			view.empty = state.reserveEmptyPage(c, bounds, m.Empty, "", m.Add, hitCredentialAdd, iconKey, true)
		} else {
			state.credentialColumns = [...]components.TableColumn{
				{Title: messages.KeyColumnName, Width: 240},
				{Title: m.User, Width: 200},
				{Title: m.ColumnUsage},
			}
			ui.Table(c, &state.credentialsTable, ui.TableSpec{
				Rows: hitCredentialRowList, Columns: state.credentialColumns[:], FitHeadings: true, Source: &state.credentialRows,
			}).Grow(1).Shrink(1)
			// A click or an arrow key chose a row: the buttons follow it. Otherwise
			// the table shows the identity the application selected.
			if state.credentialsTable.Changed() && state.modal == modalNone {
				if row := state.credentialsTable.Selected(); row >= 0 && row < len(state.credentials) {
					state.selectedCredentialID = state.credentials[row].ID
				}
			} else {
				state.credentialsTable.Select(state.selectedCredentialIndex())
			}
		}
		ui.Divider(c).Background(pal.line)
		ui.Row(c).Height(50).PadSides(8, 0, 0, 0).Gap(4).Items(ui.Start).Children(func() {
			ui.Text(c, state.credentialRows.count).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).LineHeight(22).Shrink(0)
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
		if index := state.selectedCredentialIndex(); index >= 0 {
			state.openCredentialDialog(state.credentials[index].ID)
		}
	case hitCredentialDelete:
		if index := state.selectedCredentialIndex(); index >= 0 {
			state.askDeleteCredential(index)
		}
	default:
		return false
	}
	return true
}
