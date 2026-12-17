package workbench

import (
	"fmt"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// A list of the user's own records in Settings (proxy profiles, host tags) is
// one row on its page that says how many there are; Manage opens the list in
// a dialog, with the same buttons the page held. A dialog a row opens (edit,
// rename, delete) comes back to the list when it closes.

var settingsManageHits = tree.Feature("settings-manage")

var (
	hitSettingsProxyProfilesManage = tree.ID(settingsHits, "proxy-profiles-manage")
	hitSettingsShellProfilesManage = tree.ID(settingsHits, "shell-profiles-manage")
	hitSettingsHostTagsManage      = tree.ID(settingsHits, "host-tags-manage")
	hitSettingsManageClose         = tree.ID(settingsManageHits, "close")
	hitSettingsManageDone          = tree.ID(settingsManageHits, "done")
)

// settingsManageList is which list the manage dialog shows.
type settingsManageList int

const (
	settingsManageNone settingsManageList = iota
	settingsManageProxyProfiles
	settingsManageShellProfiles
	settingsManageHostTags
)

// settingsManageUI is the state of the manage dialog. returning says a dialog
// one of its rows opened is over it, and closing that one shows the list
// again.
type settingsManageUI struct {
	list      settingsManageList
	returning bool
	// bounds is where the list lies, for the wheel.
	bounds gfx.Rect
	// offset is how far the list was scrolled when it was last shown: the list
	// is not declared while a row's dialog is over it, so it would lose its
	// place, and restore says it starts there again.
	offset  float32
	restore bool
}

// openSettingsManage shows a list of records in the manage dialog.
func (state *State) openSettingsManage(list settingsManageList) {
	state.settingsManage = settingsManageUI{list: list}
	state.modal = modalSettingsManage
}

// settingsManageReturn is called as a modal closes: a dialog one of the list's
// rows opened goes back to the list.
func (state *State) settingsManageReturn() bool {
	manage := &state.settingsManage
	if !manage.returning || manage.list == settingsManageNone {
		return false
	}
	manage.returning = false
	manage.restore = true
	state.modal = modalSettingsManage
	return true
}

// clickSettingsManage handles the dialog's own buttons and passes a row's to
// the feature that owns it, marking that the dialog it opens comes back here.
func (state *State) clickSettingsManage(id gfx.ID) {
	manage := &state.settingsManage
	switch id {
	case hitSettingsManageClose, hitSettingsManageDone:
		state.settingsManage = settingsManageUI{}
		state.closeModal()
		return
	}
	manage.returning = true
	handled := false
	switch manage.list {
	case settingsManageProxyProfiles:
		handled = state.clickProxyProfileSettings(id)
	case settingsManageShellProfiles:
		handled = state.clickShellProfileSettings(id)
	case settingsManageHostTags:
		handled = state.clickHostTagSettings(id)
	}
	if !handled || state.modal == modalSettingsManage {
		// Nothing opened over the list.
		manage.returning = false
	}
}

// settingsManageKey closes the dialog on Escape.
func (state *State) settingsManageKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalSettingsManage {
		return gfx.EventResult{}
	}
	if event.Key == gfx.KeyEscape && !event.Release && !event.Repeat {
		state.settingsManage = settingsManageUI{}
		state.closeModal()
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

// declareSettingsManage declares the manage dialog of the list shown: its
// rows with their buttons, and the add row at the foot.
func (state *State) declareSettingsManage() {
	manage := &state.settingsManage
	var title string
	var count int
	switch manage.list {
	case settingsManageProxyProfiles:
		title, count = state.messages.ProxyProfiles.Group, len(state.proxyProfiles)
	case settingsManageShellProfiles:
		title, count = state.messages.ShellProfiles.Group, len(state.shellProfiles)
	case settingsManageHostTags:
		title, count = state.messages.HostTags.Group, len(state.hostTagInventory())
	default:
		return
	}
	viewport := dialogViewport()
	height := min(float32(600), dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, 640, "", 64+float32(max(1, min(count+1, 7)))*settingsRowHeight))
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Width: 640, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitSettingsManageClose, InitialFocusID: hitSettingsManageDone,
	})
	dialog.Body(func() {
		// The list scrolls on its own: the wheel reaches it through the page
		// (scrollSettingsManage), and its bar and the keyboard's reveal are its
		// own. Where it lies is read from the area around it.
		area := ui.Column().Fill()
		area.Children(func() {
			list := ui.Scroll().Fill().Scrollbars().ScrollbarSize(catalogBarGutter).ScrollbarLabels(title, "")
			scroll := list.ScrollState()
			if manage.restore {
				scroll.ScrollTo(manage.offset)
				manage.restore = false
			}
			manage.offset = scroll.Offset
			list.Children(func() {
				// The rows are the user's names: a page of its own, not the
				// settings page, so none takes a search's place there.
				page := settingsPage{state: state, width: 600, rowHeight: settingsRowHeight}
				ui.Column().FillWidth().Children(func() {
					switch manage.list {
					case settingsManageProxyProfiles:
						state.declareProxyProfileRows(&page)
					case settingsManageShellProfiles:
						state.declareShellProfileRows(&page)
					case settingsManageHostTags:
						state.declareHostTagRows(&page)
					}
				})
			})
		})
		area.DrawOver(func(d *ui.DrawContext) { manage.bounds = d.Rect })
	})
	dialog.Footer(func() {
		state.dialogActionFooter(components.ButtonAction{ID: hitSettingsManageDone, Label: state.messages.SettingsManageDone, Variant: components.ButtonSecondary})
	})
}

// settingsManageSummary is the row on the page that stands for a list: how many
// records it holds.
func (state *State) settingsManageSummary(count int) string {
	if count == 0 {
		return state.messages.SettingsManageNone
	}
	return fmt.Sprintf(state.messages.SettingsManageCountFmt, count)
}

// scrollSettingsManage gives the wheel over the list to the list; anywhere
// else in the dialog it moves nothing.
func (state *State) scrollSettingsManage(event gfx.ScrollEvent) gfx.EventResult {
	result := gfx.EventResult{Handled: true}
	if pointInRect(event.X, event.Y, state.settingsManage.bounds) {
		result = state.windowPage().RouteWheel(event)
		result.Handled = true
	}
	return result
}

// manageRow is the page's row for a list of records: what it is, how many it
// holds, and Manage. The button is named with the list for assistive
// technology, since every such row's button reads Manage.
func (page *settingsPage) manageRow(label, description string, id gfx.ID) {
	manage := page.state.messages.SettingsManage
	page.line(label, description, page.actionWidth()).Children(func() {
		ui.Row().Items(ui.Center).Children(func() {
			// Hit renames the button, so its visible word is given as its content.
			ui.Button(manage).Small().Hit(id, manage+" "+label).Variant(components.ButtonDefault).Children(func() {
				ui.Text(manage)
			})
		})
	})
}
