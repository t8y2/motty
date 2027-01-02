package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

var hostFormHits = tree.Feature("host-form")
var hitHostFormViewport = tree.ID(hostFormHits, "viewport")
var hitHostFormScrollbar = tree.ID(hostFormHits, "scrollbar")

type hostFormScroll struct {
	fullscreenDisplays []fullscreenDisplayChoice
	offset, grab       float32
	// pageScroll is the body's page scroll area as of this paint: the form reads
	// and moves its offset instead of keeping a scroll of its own. viewport is
	// where the body lies, for the pickers' clip and the tab ring's reveal.
	pageScroll *ui.ScrollState
	// scroller is the body's page scroll area, read after layout for the
	// viewport the pickers clip to and the tab ring reveals inside.
	scroller ui.Box
	viewport gfx.Rect
	// sidebarScroll, sidebarBox and sidebarViewport track the split dialog's
	// left connection-type navigation scroll area and its keyboard stops.
	sidebarScroll    *ui.ScrollState
	sidebarBox       ui.Box
	sidebarViewport  gfx.Rect
	sidebarSearchBox ui.Box
	sidebarItemBoxes [len(hostTypeCatalog)]ui.Box
	sidebarItemKinds [len(hostTypeCatalog)]hostConnectionType
	sidebarItemCount int
	// chooserScroll, chooserBox and chooserViewport track the narrow-window
	// grouped chooser scroll area so arrow navigation keeps focused cards visible.
	chooserScroll    *ui.ScrollState
	chooserBox       ui.Box
	chooserViewport  gfx.Rect
	chooserItemBoxes [len(hostTypeCatalog)]ui.Box
	chooserItemKinds [len(hostTypeCatalog)]hostConnectionType
	chooserItemCount int
	typeCache        hostTypeFilterCache
	// layoutBody tracks the destination, not the intermediate animation frames.
	dialogViewport    gfx.Rect
	sections          hostSections
	layoutBody        gfx.Rect
	maxOffset         float32
	dragging, clipped bool
	lastFocus         gfx.ID
	lastError         string
	stops             [128]hostFormStop
	count             int
	// body is the slots the page laid out for the controls painted by hand.
	body hostFormBody
	// fieldLabel, fieldAddress, fieldUser, fieldPassphrase and fieldPort are the
	// endpoint text fields the page declares; fieldIdleInterval and
	// fieldIdleCustomInput are the probe's custom values.
	fieldLabel, fieldAddress, fieldUser, fieldPassphrase, fieldPort  dialogField
	fieldETPort                                                      dialogField
	fieldTsshdPort                                                   dialogField
	fieldIdleInterval, fieldIdleCustomInput                          dialogField
	fieldSetEnv                                                      dialogField
	fieldAlgoCustom, fieldLoginCommand, fieldLoginPassword, fieldOTP dialogField
	fieldLoginPrompt                                                 dialogField
	fieldResolution, fieldNotes                                      dialogField
	localStartField, remoteStartField                                dialogField
	sharedFolderField                                                dialogField
	alternateShellField                                              dialogField
	wslUserField, startupDirectoryField, startupCommandField         dialogField
	wslDistroField                                                   ui.FormFieldState
	wslDistroBox                                                     ui.Box
	wslDistroChoices                                                 []string
	localShellField                                                  ui.FormFieldState
	localShellBox                                                    ui.Box
	localShellChoices                                                []string
	// authField and portsField are the page form fields of the authentication
	// choice and the detected serial ports; authBox is the choice itself, kept
	// for the form's tab ring.
	authField, portsField ui.FormFieldState
	authBox, portsBox     ui.Box
	adbField              ui.FormFieldState
	adbBox                ui.Box
	adbChoice             string
	adbChoices            []string
	// baudField and baudBox are the serial line's common-rate select, baudChoice
	// the rate it shows, and baudChoices the options, rebuilt each paint.
	baudField   ui.FormFieldState
	baudBox     ui.Box
	baudChoice  string
	baudChoices []string
	// encodingField is the remote-encoding combobox's form field, encodingBox
	// the combobox itself and encodingChoice the value it shows.
	encodingField  ui.FormFieldState
	encodingBox    ui.Box
	encodingChoice string
	// snippetField is the login snippet combobox's form field and snippetBox the
	// combobox itself.
	snippetField ui.FormFieldState
	snippetBox   ui.Box
	// iconField, iconBox and iconChoice are the icon select, and
	// iconChoices/iconIcons the options and their art, rebuilt each paint.
	iconField   ui.FormFieldState
	iconBox     ui.Box
	iconChoice  hostIcon
	iconChoices []hostIcon
	iconIcons   []gfx.Icon
	portChoice  string
	portChoices []string
	// idleInputChoice is the value the input select shows: the editor's own
	// choice, or the protocol's default while none was made.
	idleInputChoice    idleInputMode
	idleIntervalChoice idleKeepAlivePreset
	idleUnitChoice     idleIntervalUnit
	idleIntervalBox    ui.Box
	idleUnitBox        ui.Box
	idleInputBox       ui.Box
	idleIntervalField  ui.FormFieldState
	idleUnitField      ui.FormFieldState
	idleInputField     ui.FormFieldState
	// proxyField and jumpField are the Outbound proxy and Jump route rows the
	// page declares as form fields; each keeps its own measured layout between
	// paints.
	proxyField, jumpField ui.FormFieldState
	// colorField is the colour row's page form field and colorControl the slot
	// its swatches and picker are painted in.
	colorField   ui.FormFieldState
	colorControl ui.Box
	// passwordField is the shared-password field's form row; passwordControl is
	// where its hand-painted addons and text are painted.
	passwordField   ui.FormFieldState
	passwordControl ui.Box
	// colorValue is the picker's staged colour, colorState its open panel, and
	// colorSwatchBoxes/colorPickerBox/randomColorBox the page controls for the tab ring.
	colorValue       gfx.Color
	colorState       ui.ColorPickerState
	colorSwatchBoxes [len(hostColors)]ui.Box
	colorPickerBox   ui.Box
	randomColorBox   ui.Box
	// algoLayout is the algorithm mode this frame's advanced rows were laid out
	// for, before the page's choice writes the mode a click chose.
	algoLayout algoMode
	algoPicker hostAlgorithmPicker
	// loginPasswordLayout is whether this frame's rows include the login command
	// password, decided before this frame's typing can change the login command.
	loginPasswordLayout bool
	// loginPromptLayout is the same for the login command's prompt pattern.
	loginPromptLayout bool
	// layoutProtocol is the protocol this frame's body was laid out for.
	layoutProtocol hostProtocol
	// layoutAdvancedOpen is whether the advanced rows were laid out this frame,
	// before a page control can change the open state.
	layoutAdvancedOpen bool
	// algoBootTerminal and algoAuthAutomatic are the conditions the advanced
	// rows were laid out under, captured before a page control can change
	// the protocol or authentication mid-frame.
	algoBootTerminal  bool
	algoAuthAutomatic bool
	// choiceIDs are the last painted option of each page Choice, kept so the
	// form's tab ring can reach a choice while it lies outside the viewport.
	choiceIDs hostFormChoiceIDs
	// vncBody, algoBody and idleBody are the slots the sections painted inside
	// the form laid out.
	vncBody  hostVNCRowsBody
	algoBody hostAlgoRowsBody
	idleBody hostIdleKeepAliveRowsBody
	// qualityBody is the quality section of a desktop host.
	qualityBody hostQualityBody
	// resolutionBody is the resolution rows of an RDP host.
	resolutionBody hostResolutionBody
	// scaleBody is the remote scale row of an RDP host.
	scaleBody hostScaleBody
	// idleLayout and idleInputLayout are the probe values this frame's rows were
	// laid out for, before a click writes the values the next frame shows.
	idleLayout      idleKeepAlivePreset
	idleInputLayout idleInputMode
}

// hostFormChoiceIDs is the chosen option hit of each Choice of the host form.
type hostFormChoiceIDs struct {
	flow, backspace, deleteKey, enterKey, receiveNewline, algo, transfer, loginPolicy gfx.ID
}

// hostFormBody is where the host form's body put each control: the slots it
// paints by hand and the Box each page Choice was declared in.
type hostFormBody struct {
	protocol, label, endpoint, group, tags, notes, encoding ui.Box
	iconField, colorField, transfer, proxy, jump, advanced  ui.Box
	vncRows                                                 ui.Box
	flow, algo                                              ui.Box
	backspace, deleteKey, enterKey, receiveNewline          ui.Box
	// proxyRow and jumpRow are the controls the proxy and jump fields place,
	// and proxyAction and jumpAction the slots their buttons are painted in.
	proxyRow, jumpRow       ui.Box
	proxyAction, jumpAction ui.Box
	// endpointSlots are the rows the endpoint block declared for its fields.
	endpointSlots              hostEndpointSlots
	otp                        hostOTPRowsBody
	detailsHeader, detailsIcon ui.Box
	// advancedHeader and advancedHeaderIcon are the row that opens the Advanced
	// section and the chevron it paints, both declared by the page.
	advancedHeader, advancedHeaderIcon, advancedRows ui.Box
	startHeader, startIcon, startBrowse              ui.Box
	// fields are the page's text fields of this frame, for the tab ring: a control
	// outside the clipped viewport is still reachable from the keyboard.
	fields     [20 + 3*maxExpectSteps]hostFormFieldRef
	fieldCount int
}

// hostFormFieldRef ties a page field's identity to the field declared for it.
type hostFormFieldRef struct {
	id    gfx.ID
	field *dialogField
}

// addField remembers a page field declared by this frame's body.
func (b *hostFormBody) addField(id gfx.ID, field *dialogField) {
	if b.fieldCount == len(b.fields) {
		return
	}
	b.fields[b.fieldCount] = hostFormFieldRef{id: id, field: field}
	b.fieldCount++
}

// hostEndpointSlots is the endpoint block's declared geometry, by the role the
// painter gives each slot. A role the current protocol does not use aliases a
// slot that exists, so the event pass of a protocol change can still paint the
// protocol now in effect without a box of its own.
type hostEndpointSlots struct {
	address, picker, second, password, third, authentication, identity, passphrase, etPort, tsshdPort ui.Box
}

type hostFormStopArea uint8

const (
	hostStopSidebar hostFormStopArea = iota
	hostStopBody
	hostStopFooter
)

type hostFormStop struct {
	id gfx.ID
	// focus is the identity the stop's control paints, when it paints one of
	// its own: a page Select's trigger. The ring keeps the application's id for
	// the handler and moves the keyboard to this one.
	focus  gfx.ID
	bounds gfx.Rect
	area   hostFormStopArea
}

func (f *hostFormScroll) addStop(id gfx.ID, bounds gfx.Rect, body bool) {
	area := hostStopFooter
	if body {
		area = hostStopBody
	}
	f.addStopInArea(id, bounds, area)
}

func (f *hostFormScroll) addSidebarStop(id gfx.ID, bounds gfx.Rect) {
	f.addStopInArea(id, bounds, hostStopSidebar)
}

func (f *hostFormScroll) addStopInArea(id gfx.ID, bounds gfx.Rect, area hostFormStopArea) {
	if id.IsZero() || f.count == len(f.stops) {
		return
	}
	for i := 0; i < f.count; i++ {
		if f.stops[i].id == id {
			return
		}
	}
	at := f.count
	for at > 0 {
		p := f.stops[at-1]
		if p.area < area {
			break
		}
		if p.area == area {
			if area != hostStopBody {
				break
			}
			if p.bounds.Y < bounds.Y || p.bounds.Y == bounds.Y && p.bounds.X <= bounds.X {
				break
			}
		}
		f.stops[at] = p
		at--
	}
	f.stops[at] = hostFormStop{id: id, focus: id, bounds: bounds, area: area}
	f.count++
}

// Keep logical tab order even when a control lies outside the clipped viewport.
func (state *State) rememberHostControl(id gfx.ID, bounds gfx.Rect) {
	if state.editor.form.clipped {
		state.editor.form.addStop(id, bounds, true)
	}
}

// rememberHostChoice keeps a page Choice in the form's tab ring. The choice
// paints its options with identities of its own, so take the hit of the chosen
// option from the paint; its identity is kept while the choice lies outside the
// clipped viewport, where the paint no longer reports it.
func (state *State) rememberHostChoice(canvas *gfx.Canvas, bounds gfx.Rect, chosen *gfx.ID, label string) {
	for _, hit := range canvas.Hits() {
		if hit.Label != label || hit.Role != gfx.RoleRadio {
			continue
		}
		if hit.Bounds.X >= bounds.X && hit.Bounds.Y >= bounds.Y &&
			hit.Bounds.X < bounds.X+bounds.Width && hit.Bounds.Y < bounds.Y+bounds.Height {
			*chosen = hit.ID
			break
		}
	}
	if !chosen.IsZero() {
		state.rememberHostControl(*chosen, bounds)
	}
}

func (state *State) hostFormPopupOpen() bool {
	e := &state.editor
	return e.identityOpen || e.credentialOpen ||
		e.groupPicker.control.Open || e.tagPicker.control.Open
}

// scrollHostForm gives the wheel to the body's page scroll area, whose offset the
// page keeps, or to an open page select over it. The dialog owns the wheel over
// its backdrop: a wheel the body cannot use goes nowhere else, and the page's
// own routing keeps the same event from falling back to the window's handler.
func (state *State) scrollHostForm(event gfx.ScrollEvent) gfx.EventResult {
	if state.editor.choosingType {
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	inSidebar := hostFormContains(state.editor.form.sidebarViewport, event.X, event.Y)
	contained := hostFormContains(state.editor.form.viewport, event.X, event.Y)
	listOpen := state.hostFormPageListOpen() || state.hostFormOwnPickerOpen()
	if inSidebar && !listOpen {
		result := state.windowPage().RouteWheel(event)
		result.Handled = true
		return result
	}
	if !listOpen && !contained {
		return gfx.EventResult{Handled: true}
	}
	// The form's own open list owns the wheel over its popup and keeps it from
	// the page behind the dialog elsewhere: a wheel off the form goes nowhere.
	if state.hostFormOwnPickerOpen() && !contained {
		return gfx.EventResult{Handled: true}
	}
	result := state.windowPage().RouteWheel(event)
	if !result.Repaint && contained && state.hostFormOwnPickerOpen() && state.hostFormOwnPickerAt(event.X, event.Y) == hostFormPickerNone {
		// An open list traps the focus for the keyboard, and the focus trap keeps
		// the wheel from the form's scroll area. The form owns its wheel: outside
		// the list the wheel still scrolls the form, carrying the field and its
		// list until the field is out of sight and the list closes.
		if scroll := state.editor.form.pageScroll; scroll != nil {
			result = scroll.Wheel(event)
		}
	}
	result.Handled = true
	return result
}

type hostFormPicker uint8

const (
	hostFormPickerNone hostFormPicker = iota
	hostFormPickerGroup
	hostFormPickerTag
)

// hostFormOwnPickerAt reports which of the host form's own pickers has its open
// list under the point.
func (state *State) hostFormOwnPickerAt(x, y float32) hostFormPicker {
	if p := &state.editor.groupPicker; p.control.Open && pointInRect(x, y, p.popup) {
		return hostFormPickerGroup
	}
	if p := &state.editor.tagPicker; p.control.Open && pointInRect(x, y, p.popup) {
		return hostFormPickerTag
	}
	return hostFormPickerNone
}

// scrollHostFormPicker gives the wheel to the open list of the host form's own
// tag or group picker when the pointer is over it. A wheel over the list scrolls
// the list and nowhere else; one off the list is the form's, handled by
// scrollHostForm.
func (state *State) scrollHostFormPicker(event gfx.ScrollEvent) (gfx.EventResult, bool) {
	if state.modal != modalNewHost {
		return gfx.EventResult{}, false
	}
	switch state.hostFormOwnPickerAt(event.X, event.Y) {
	case hostFormPickerGroup:
		return gfx.EventResult{Handled: true, Repaint: state.editor.groupPicker.control.Wheel(event)}, true
	case hostFormPickerTag:
		return gfx.EventResult{Handled: true, Repaint: state.editor.tagPicker.control.Wheel(event)}, true
	}
	return gfx.EventResult{}, false
}

// hostFormOwnPickerOpen reports whether the host form's own tag or group picker
// has its list open.
func (state *State) hostFormOwnPickerOpen() bool {
	return state.editor.groupPicker.control.Open || state.editor.tagPicker.control.Open
}

// hostFormPageListOpen reports whether a page select or combobox of the form has
// its list open: the open list owns the wheel wherever the pointer is.
func (state *State) hostFormPageListOpen() bool {
	f := &state.editor.form
	for _, box := range [...]ui.Box{f.iconBox, f.authBox, f.portsBox, f.adbBox, f.idleIntervalBox, f.idleUnitBox, f.idleInputBox, f.qualityBody.depthBox, f.qualityBody.encodingBox, f.resolutionBody.box, f.scaleBody.box} {
		if !box.Valid() {
			continue
		}
		if _, open := box.Popup(); open {
			return true
		}
	}
	for _, box := range [...]ui.Box{f.encodingBox, f.snippetBox} {
		if !box.Valid() {
			continue
		}
		if combo := box.ComboState(); combo != nil && combo.GetList().Open {
			return true
		}
	}
	return false
}

func hostFormContains(b gfx.Rect, x, y float32) bool {
	return x >= b.X && y >= b.Y && x < b.X+b.Width && y < b.Y+b.Height
}

func (state *State) hostFormKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalNewHost || state.editor.choosingType || state.hostFormPopupOpen() || event.Release {
		return gfx.EventResult{}
	}
	f := &state.editor.form
	old := f.offset
	if event.Key == gfx.KeyTab && event.Modifiers & ^gfx.ModifierShift == 0 && f.count > 0 {
		at := -1
		for i := 0; i < f.count; i++ {
			if f.stops[i].id == event.Target || f.stops[i].focus == event.Target {
				at = i
				break
			}
		}
		if at < 0 && event.Target != hitHostFormViewport {
			return gfx.EventResult{}
		}
		if event.Modifiers&gfx.ModifierShift != 0 {
			if at < 0 {
				at = 0
			}
			at = (at - 1 + f.count) % f.count
		} else {
			at = (at + 1) % f.count
		}
		next := f.stops[at]
		switch next.area {
		case hostStopBody:
			f.reveal(next.bounds)
		case hostStopSidebar:
			f.revealSidebar(next.bounds)
		}
		focus := next.focus
		if focus.IsZero() {
			focus = next.id
		}
		return gfx.EventResult{Handled: true, Repaint: true, Focus: focus, FocusVisible: true}
	}
	if event.Modifiers != 0 {
		return gfx.EventResult{}
	}
	switch event.Key {
	case gfx.KeyPageDown:
		f.scrollBy(f.viewportHeight() * .9)
	case gfx.KeyPageUp:
		f.scrollBy(-f.viewportHeight() * .9)
	case gfx.KeyHome:
		if event.Target != hitHostFormViewport {
			return gfx.EventResult{}
		}
		f.scrollTo(0)
	case gfx.KeyEnd:
		if event.Target != hitHostFormViewport {
			return gfx.EventResult{}
		}
		f.scrollTo(f.maxOffset)
	default:
		return gfx.EventResult{}
	}
	return gfx.EventResult{Handled: true, Repaint: f.offset != old}
}

// viewportHeight is the height of the body's scroll area this paint.
func (f *hostFormScroll) viewportHeight() float32 {
	if f.pageScroll != nil {
		return f.pageScroll.Viewport
	}
	return f.viewport.Height
}

// scrollTo moves the body to offset, clamped to its content.
func (f *hostFormScroll) scrollTo(offset float32) {
	offset = max(0, min(f.maxOffset, offset))
	f.offset = offset
	if f.pageScroll != nil {
		f.pageScroll.ScrollTo(offset)
	}
}

func (f *hostFormScroll) scrollBy(delta float32) { f.scrollTo(f.offset + delta) }

// rememberHostPageSelect keeps a page Select or Combobox in the form's tab ring
// by the identity the application gave it. Once the row has been scrolled into
// view the component has painted its own trigger, and the focus moves there so
// the keyboard opens it the way the page's own routing expects.
func (state *State) rememberHostPageSelect(canvas *gfx.Canvas, box ui.Box, id gfx.ID) {
	if !box.Valid() {
		return
	}
	rect := box.Rect()
	state.rememberHostControl(id, rect)
	for _, hit := range canvas.Hits() {
		if hit.Role != gfx.RoleCombobox {
			continue
		}
		if hit.Bounds.X >= rect.X && hit.Bounds.Y >= rect.Y &&
			hit.Bounds.X < rect.X+rect.Width && hit.Bounds.Y < rect.Y+rect.Height {
			f := &state.editor.form
			for i := 0; i < f.count; i++ {
				if f.stops[i].id == id {
					f.stops[i].focus = hit.ID
					break
				}
			}
			if canvas.Focused() == id {
				canvas.RequestFocus(hit.ID)
			}
			return
		}
	}
}

func (state *State) revealHostField(canvas *gfx.Canvas, id gfx.ID, bounds gfx.Rect) {
	f := &state.editor.form
	state.rememberHostControl(id, bounds)
	if !f.clipped || canvas.Focused() != id || f.lastFocus == id {
		return
	}
	f.lastFocus = id
	old := f.offset
	f.reveal(bounds)
	if f.offset != old {
		canvas.RequestFrameIn(time.Nanosecond)
	}
}

func (f *hostFormScroll) reveal(bounds gfx.Rect) {
	// Include the label above the control, not only the caret's line.
	view := f.viewport
	top := bounds.Y - (metrics.FontSizeM + 4) - metrics.GapItem/2
	offset := f.offset
	if top < view.Y {
		offset += top - view.Y
	} else if bottom := bounds.Y + bounds.Height; bottom > view.Y+view.Height {
		offset += bottom - view.Y - view.Height
	}
	f.scrollTo(offset)
}

func (f *hostFormScroll) revealSidebar(bounds gfx.Rect) bool {
	return revealScrollRect(f.sidebarScroll, f.sidebarViewport, bounds)
}

func (f *hostFormScroll) revealSidebarKind(kind hostConnectionType) bool {
	for i := 0; i < f.sidebarItemCount; i++ {
		if f.sidebarItemKinds[i] == kind && f.sidebarItemBoxes[i].Valid() {
			return f.revealSidebar(f.sidebarItemBoxes[i].Rect())
		}
	}
	return false
}

func (f *hostFormScroll) revealChooser(bounds gfx.Rect) bool {
	return revealScrollRect(f.chooserScroll, f.chooserViewport, bounds)
}

func (f *hostFormScroll) revealChooserKind(kind hostConnectionType) bool {
	for i := 0; i < f.chooserItemCount; i++ {
		if f.chooserItemKinds[i] == kind && f.chooserItemBoxes[i].Valid() {
			return f.revealChooser(f.chooserItemBoxes[i].Rect())
		}
	}
	return false
}

func revealScrollRect(scroll *ui.ScrollState, view, bounds gfx.Rect) bool {
	if scroll == nil || bounds.Height <= 0 || view.Height <= 0 {
		return false
	}
	before := scroll.Offset
	offset := before
	if bounds.Y < view.Y {
		offset += bounds.Y - view.Y
	} else if bottom := bounds.Y + bounds.Height; bottom > view.Y+view.Height {
		offset += bottom - (view.Y + view.Height)
	}
	scroll.ScrollTo(max(0, min(scroll.Max(), offset)))
	return scroll.Offset != before
}

// Host selectors paint while the body clip is open. Their popups belong to the
// window; release only the clip owned by this form, then restore it afterwards.
func (state *State) beginHostFormPopup(canvas *gfx.Canvas, open bool) bool {
	if open && state.editor.form.clipped {
		canvas.Unclip()
		return true
	}
	return false
}
func (state *State) endHostFormPopup(canvas *gfx.Canvas, portal bool) {
	if portal {
		canvas.Clip(state.editor.form.viewport)
	}
}
