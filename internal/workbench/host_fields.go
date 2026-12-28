package workbench

import (
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var (
	hostFieldsHits = tree.Feature("host-fields")
	hitHostFields  = tree.ID(hostFieldsHits, "trigger")
)

// hostField keys name the list's optional columns in the saved state. They are
// stored as the hidden ones, so a state written before the fields existed shows
// every column.
const (
	hostFieldUser     = "user"
	hostFieldAddress  = "address"
	hostFieldProtocol = "protocol"
	hostFieldTags     = "tags"
	hostFieldNotes    = "notes"
	hostFieldStatus   = "status"
)

// hostListFields is which optional columns the host list shows. The zero value
// shows all of them.
type hostListFields struct {
	hideUser     bool
	hideAddress  bool
	hideProtocol bool
	hideTags     bool
	hideNotes    bool
	hideStatus   bool
}

func (fields hostListFields) userVisible() bool     { return !fields.hideUser }
func (fields hostListFields) addressVisible() bool  { return !fields.hideAddress }
func (fields hostListFields) protocolVisible() bool { return !fields.hideProtocol }
func (fields hostListFields) tagsVisible() bool     { return !fields.hideTags }
func (fields hostListFields) notesVisible() bool    { return !fields.hideNotes }
func (fields hostListFields) statusVisible() bool   { return !fields.hideStatus }
func (fields hostListFields) allVisible() bool      { return fields == hostListFields{} }

// hidden is the list's fields as the saved state keeps them: only those the
// user turned off, so an empty list means every column.
func (fields hostListFields) hidden() []string {
	var hidden []string
	if fields.hideAddress {
		hidden = append(hidden, hostFieldAddress)
	}
	if fields.hideUser {
		hidden = append(hidden, hostFieldUser)
	}
	if fields.hideProtocol {
		hidden = append(hidden, hostFieldProtocol)
	}
	if fields.hideTags {
		hidden = append(hidden, hostFieldTags)
	}
	if fields.hideNotes {
		hidden = append(hidden, hostFieldNotes)
	}
	if fields.hideStatus {
		hidden = append(hidden, hostFieldStatus)
	}
	return hidden
}

// hostListFieldsFromHidden restores the fields a state saved.
func hostListFieldsFromHidden(hidden []string) hostListFields {
	fields := hostListFields{}
	for _, key := range hidden {
		switch key {
		case hostFieldAddress:
			fields.hideAddress = true
		case hostFieldUser:
			fields.hideUser = true
		case hostFieldProtocol:
			fields.hideProtocol = true
		case hostFieldTags:
			fields.hideTags = true
		case hostFieldNotes:
			fields.hideNotes = true
		case hostFieldStatus:
			fields.hideStatus = true
		}
	}
	return fields
}

// declareHostFieldsMenu declares the list's fields menu under its trigger: one
// checked row per optional column.
func (state *State) declareHostFieldsMenu(anchor ui.Box) {
	if !state.hostFieldsMenu {
		return
	}
	m := state.messages.Tools
	fields := &state.hostFields
	ui.Menu(anchor, &state.hostFieldsMenu, func(menu *ui.MenuItems) {
		menu.WidthRange(200, 200)
		item := func(label string, hidden *bool) {
			if menu.Item(label).Checked(!*hidden).Clicked() {
				ui.After(func() {
					*hidden = !*hidden
					state.save()
				})
			}
		}
		item(m.HostFieldAddress, &fields.hideAddress)
		item(state.messages.FieldUser, &fields.hideUser)
		item(m.HostFieldProtocol, &fields.hideProtocol)
		item(m.HostFieldTags, &fields.hideTags)
		item(m.HostFieldNotes, &fields.hideNotes)
		item(m.HostFieldStatus, &fields.hideStatus)
		menu.Separator()
		if menu.Item(m.HostResetWidths).Clicked() {
			ui.After(state.resetHostColumnWidths)
		}
	})
}

func (state *State) clickHostFields(id gfx.ID) bool {
	if id != hitHostFields {
		return false
	}
	state.hostFieldsMenu = !state.hostFieldsMenu
	if !state.hostFieldsMenu {
		return true
	}
	state.hostPrivacy.menu = false
	state.hostOrderMenu = false
	state.importMenu = false
	state.hostFilterMenu = false
	state.hostGroupMenu = false
	return true
}
