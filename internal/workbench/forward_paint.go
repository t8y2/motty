package workbench

import (
	"motty/internal/i18n"
	"motty/internal/portforward"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// forwardSectionUI is what the forwards page's declaration leaves for its paint.
type forwardSectionUI struct {
	add, empty ui.Box
	addWidth   float32
	addIcon    uint8
	condensed  bool
	// The release pass keeps the captured row for the list's after-paint
	// reorder. Keyboard reorders have no pointer source.
	dropSource gfx.ID
	// listScroll is the page list's scroll area, so a long list can be moved
	// from elsewhere.
	listScroll *ui.ScrollState
	// listBox is the list's header and rows together, so a test can compare its
	// edges with the other catalog pages.
	listBox ui.Box
	// draw is the page hook that paints the empty state. It is kept so a paint
	// does not build a closure for the hook.
	draw func(*ui.DrawContext)
}

// The forward list keeps the widths its rows read at: five data columns and the
// one its row actions take at the end.
const (
	forwardActionsWidth = float32(92)
	forwardStatusLeast  = float32(110)
	// forwardSidePad is the body's padding on each side, which the rows and
	// their headings sit inside.
	forwardSidePad = float32(18)
)

// declareForwardsWorkspace declares the forwards page in the workbench page:
// its header, its open/empty body and its footer. The button, the rows and the
// empty state's icon are painted into the slots it leaves.
func (state *State) declareForwardsWorkspace() {
	canvas := ui.Canvas()
	pal, messages := state.pal, state.messages
	state.syncForwardBrowsers()
	// A key can move the list selection between paints. Let the list
	// deliver that change before syncing from the previous selection.
	if !state.forwardList.Changed() {
		state.syncForwardList()
	}
	selected, hasSelection := state.forwardByID(state.selectedForwardID)
	// The title keeps a readable column beside the button; a card too narrow for
	// both shows the button as its icon, whose tooltip names it.
	const (
		titleLeast = float32(220)
		gap        = float32(10)
	)
	bounds := state.catalogSectionBounds()
	condensed := toolbarButtonWidth(canvas, messages.ForwardAdd, true)+gap+titleLeast > bounds.Width-36
	addWidth, addIcon := toolbarButtonLayout(canvas, messages.ForwardAdd, iconPlus, iconPlus, condensed)
	detailColor := pal.muted
	if selected.lastError != "" {
		detailColor = pal.danger
	}
	canAdd := state.sshHostCount() > 0 || state.adbHostCount() > 0
	view := &state.sectionBodies.forwards
	draw := view.draw
	*view = forwardSectionUI{addWidth: addWidth, addIcon: addIcon, condensed: condensed}
	if event, _, ok := canvas.PointerPass(); ok && event.Kind == gfx.PointerUp {
		view.dropSource = event.Target
	}
	if draw == nil {
		draw = func(d *ui.DrawContext) { state.paintForwardsWorkspace(d.Canvas) }
	}
	view.draw = draw
	body := ui.Column().Fill().PadSides(12, forwardSidePad, 0, forwardSidePad)
	body.Children(func() {
		ui.Row().MinHeight(58).Gap(gap).MarginSides(0, 0, 12, 0).Items(ui.Start).Children(func() {
			ui.Column().Grow(1).Gap(3).MarginSides(4, 0, 0, 0).Children(func() {
				ui.Text(messages.ForwardTitle).FontSize(18).Weight(gfx.WeightSemibold).Color(pal.text).Ellipsis()
			})
			view.add = state.declareButtonSized(hitForwardAdd, messages.ForwardAdd, addIcon, true, false, canAdd, toolbarFont, condensed).Size(addWidth, toolbarHeight)
		})
		// A running SSH browser is listed even when no forward is saved.
		if state.forwardListRows() == 0 {
			hint := ""
			if !canAdd {
				hint = messages.ForwardEmptySub
			}
			view.empty = state.reserveEmptyPage(bounds, messages.ForwardEmpty, hint, messages.ForwardAdd, hitForwardAdd, iconForward, canAdd)
		} else {
			state.declareForwardList(bounds)
		}
		ui.Divider().Background(pal.line)
		ui.Row().Height(50).PadSides(8, 0, 20, 0).Items(ui.Center).Children(func() {
			ui.Text(state.forwardCountText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).Width(124)
			if hasSelection && selected.detail != "" {
				ui.Text(selected.detail).FontSize(metrics.FontSizeS).Color(detailColor).Grow(1)
			}
		})
	})
	body.Clip().DrawOver(view.draw)
}

// declareForwardList declares the forwards page's headings and rows. The rows are
// the page's list, so each one can carry the buttons that act on it; the page
// declares the headings above them.
func (state *State) declareForwardList(bounds gfx.Rect) {
	canvas, messages := ui.Canvas(), state.messages
	state.forwardColumns = [...]components.TableColumn{
		{Width: 180}, {Width: 160}, {Width: 170}, {Width: 210}, {Width: 0}, {Width: forwardActionsWidth},
	}
	state.forwardHeadings = [...]string{
		messages.ForwardColumnName, messages.ForwardColumnHost, messages.ForwardColumnListener,
		messages.ForwardColumnDestination, messages.ForwardColumnStatus, "",
	}
	components.FitTableHeadings(canvas, state.Theme(), state.forwardColumns[:], state.forwardHeadings[:])
	state.fitForwardColumns(bounds.Width - 2*forwardSidePad)
	theme := state.Theme()
	headerHeight := components.TableHeaderHeight(theme)
	headerPad := theme.Metrics.GapItem
	listColumn := ui.Column().Grow(1).Shrink(1).MinHeight(0)
	listColumn.Children(func() {
		ui.Row().Height(headerHeight).Shrink(0).FillWidth().Gap(0).Items(ui.Center).Children(func() {
			for column := range 5 {
				width := state.forwardColumns[column].Width
				if width <= 0 {
					continue
				}
				ui.Text(state.forwardHeadings[column]).Weight(gfx.WeightMedium).PadX(headerPad).Width(width).Shrink(0).Ellipsis()
			}
			ui.Slot().Width(state.forwardColumns[5].Width).Height(headerHeight).Shrink(0)
			ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
		})
		list := ui.List(&state.forwardList, state.forwardListRows(), state.forwardRowDecl).Grow(1).Shrink(1).MinHeight(0).FillWidth().
			Scrollbars().ScrollbarIDs(hitForwardScrollThumb, gfx.ID{}).ScrollbarSize(catalogBarGutter).
			ScrollbarLabels(messages.ForwardListScroll, "").Label(messages.ForwardTitle)
		state.sectionBodies.forwards.listScroll = list.ScrollState()
		if state.forwardList.Changed() {
			state.takeForwardListSelection()
		}
		if row, ok := state.forwardList.Submitted(); ok && row >= 0 && row < len(state.forwards) {
			if click, ok := canvas.ClickInfo(); ok && click.DoubleClick() {
				id := state.forwards[row].ID
				ui.After(func() { state.toggleForwardByID(id) })
			}
		}
	})
	state.sectionBodies.forwards.listBox = listColumn
}

// fitForwardColumns fits the list's columns to the room its card has: the
// actions keep the width their buttons need at the end, the status keeps a
// readable column, and the four data columns before them share what is left in
// proportion to the widths they read well at, so a narrow card ellipsizes its
// cells instead of cutting the status and the actions off the row.
func (state *State) fitForwardColumns(width float32) {
	width = max(width, 0)
	actions := min(forwardActionsWidth, width)
	state.forwardColumns[5].Width = actions
	content := width - actions
	fixed := float32(0)
	for column := range 4 {
		fixed += state.forwardColumns[column].Width
	}
	status := content - fixed
	if status < forwardStatusLeast {
		status = min(forwardStatusLeast, content)
		if scale := min(1, (content-status)/max(fixed, 1)); scale < 1 {
			for column := range 4 {
				state.forwardColumns[column].Width *= scale
			}
		}
	}
	state.forwardColumns[4].Width = max(status, 0)
}

// declareForwardRow declares one row of the forwards page: its data cells at the
// list's column widths, and the buttons that edit it, start or stop it and
// remove it at its end. Each button acts on this row, whatever row the page has
// selected. The rows after the forwards are the running SSH browsers.
func (state *State) declareForwardRow(row ui.ListRow) {
	if browser, ok := state.forwardBrowserAt(row.Index); ok {
		state.declareForwardBrowserRow(row, browser)
		return
	}
	if row.Index < 0 || row.Index >= len(state.forwards) {
		return
	}
	forward := &state.forwards[row.Index]
	theme, messages := state.Theme(), state.messages
	height := components.TableRowHeight(theme)
	pad := theme.Metrics.GapItem
	element := row.Element.Height(height).Shrink(0).FillWidth().Gap(0).Items(ui.Center)
	if forward.ID == state.selectedForwardID {
		element = element.Background(theme.Muted)
	} else {
		element = element.Hover(ui.Look{}.Background(theme.Hover)).Pressed(ui.Look{}.Background(theme.Muted))
	}
	element.Children(func() {
		for column, label := range forward.cells {
			width := state.forwardColumns[column].Width
			if width <= 0 {
				continue
			}
			if column == 2 {
				if target := state.forwardListenerURL(forward); target != "" {
					ui.Button(label).Link().TextStart().PadX(pad).Width(width).Height(height).Shrink(0).
						HitWith(hitForwardListenerLinks.At(int(forward.ID)), label, gfx.HitOptions{Role: gfx.RoleLink, Cursor: gfx.PointerCursorHand}).
						Tooltip(target).Children(func() {
						ui.Text(label).Weight(gfx.WeightMedium).Ellipsis().Grow(1)
					})
					continue
				}
			}
			ui.Text(label).PadX(pad).Width(width).Shrink(0).Ellipsis()
		}
		label, color := forward.status.badge(messages, state.pal)
		state.declareForwardBadge(pad, label, color)
		running := state.forwardActive(forward)
		toggleIcon, toggleLabel := uint8(iconPlay), messages.ForwardStart
		if running {
			toggleIcon, toggleLabel = iconStop, messages.ForwardStop
		}
		// The actions keep clear of the hover scrollbar's lane at the row's end.
		ui.Row().Width(state.forwardColumns[5].Width).Height(height).Shrink(0).Justify(ui.End).Items(ui.Center).
			PadSides(0, 10, 0, 0).Gap(2).Children(func() {
			state.declareIconButton(hitForwardRowEditList.At(int(forward.ID)), iconPencil, messages.ForwardEdit, false, iconButtonQuiet).Size(24, 24)
			state.declareIconButton(hitForwardRowToggleList.At(int(forward.ID)), toggleIcon, toggleLabel, false, iconButtonQuiet).Size(24, 24)
			state.declareIconButton(hitForwardRowRemoveList.At(int(forward.ID)), iconTrash, messages.ForwardRemove, false, iconButtonQuiet).Size(24, 24)
		})
		ui.Slot().Absolute().Left(0).Right(0).Bottom(0).Height(1).Background(theme.Border)
	})
}

// declareForwardBadge declares a row's status column: its badge in color.
func (state *State) declareForwardBadge(pad float32, label string, color gfx.Color) {
	width := state.forwardColumns[4].Width
	if width <= 0 {
		return
	}
	ui.Row().Width(width).Shrink(0).PadX(pad).Items(ui.Center).Children(func() {
		ui.Badge(label).MaxWidthPercent(100).Height(22).PadX(7).PadY(0).Radius(11).
			Background(withAlpha(color, 0.14)).Children(func() {
			ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).Ellipsis().EllipsisTooltip(true)
		})
	})
}

func (status forwardStatus) badge(messages i18n.Messages, pal *palette) (string, gfx.Color) {
	switch status {
	case forwardHostUnavailable:
		return messages.ForwardHostUnavailable, pal.danger
	case forwardStoppedError:
		return messages.ForwardStoppedError, pal.danger
	case forwardRunningError:
		return messages.ForwardRunningError, pal.danger
	case forwardWaiting:
		return messages.ForwardWaiting, pal.warning
	case forwardStarting:
		return messages.ForwardStarting, pal.warning
	case forwardRunning:
		return messages.ForwardRunning, pal.success
	default:
		return messages.ForwardStopped, pal.muted
	}
}

// paintForwardsWorkspace paints the forwards page's empty state into the slot
// its declaration left. The rows are the page's list.
func (state *State) paintForwardsWorkspace(canvas *gfx.Canvas) {
	view := &state.sectionBodies.forwards
	if state.forwardListRows() == 0 {
		state.drawReservedEmptyPage(canvas, view.empty, iconForward)
	}
}

// declareForwardDialog declares the forward editor as a dialog of the workbench
// page.
func (state *State) declareForwardDialog() {
	messages := state.messages
	dialogTitle := messages.ForwardDialogTitle
	submitLabel := messages.ForwardCreate
	if state.forwardEditor.editing {
		dialogTitle = messages.ForwardEditDialogTitle
		submitLabel = messages.ForwardSave
	}
	// Four rows of fields, the shell-relay box for a forward that dials through
	// the server with its relay command when it is on, and the two boxes under
	// them.
	description := messages.ForwardDialogDescription
	bodyHeight := 4*dialogRowHeight(ui.PageTheme()) + 2*dialogCheckRowHeight
	if state.forwardEditor.sessionID != 0 {
		description = messages.ForwardSessionDescription
		bodyHeight = 3 * dialogRowHeight(ui.PageTheme())
	} else if state.forwardEditor.mode.IsADB() {
		bodyHeight = 4*dialogRowHeight(ui.PageTheme()) + dialogCheckRowHeight + 38
	}
	bodyHeight = withError(bodyHeight, state.forwardDialogError)
	if !state.forwardEditor.mode.IsADB() {
		if modeUsesServerDestination(state.forwardEditor.mode) {
			bodyHeight += dialogCheckRowHeight
			if state.forwardEditor.viaShell {
				bodyHeight += dialogRowHeight(ui.PageTheme())
			}
		}
		if state.forwardEditor.bindExposed() {
			bodyHeight += 38
		}
	}
	viewport := dialogViewport()
	width := state.forwardDialogWidth()
	height := dialogContentHeight(ui.Canvas(), *ui.PageTheme(), viewport, width, description, bodyHeight)
	// No scrim dismiss: a press beside the form must not discard its input.
	dialog := ui.Dialog(ui.DialogSpec{
		Title: dialogTitle, Description: description,
		Width: width, Height: height, Layer: dialogLayer,
		Scope: dialogScope, CloseID: hitForwardDialogClose, InitialFocusID: hitForwardDialogLabel,
	})
	dialog.Body(func() { state.declareForwardDialogBody() })
	dialog.Footer(func() {
		if dialogButton(messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickForwardDialog(hitForwardDialogCancel) })
		}
		if dialogButton(submitLabel, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickForwardDialog(hitForwardDialogSubmit) })
		}
	})
}

// declareForwardDialogBody lays out the forward editor: four rows of fields, the
// resume box and the error line, and paints the fields into their slots.
func (state *State) declareForwardDialogBody() {
	editor, messages := &state.forwardEditor, state.messages
	mode := editor.mode
	b := &editor.dialogBody
	*b = forwardDialogBody{}
	hint := messages.ForwardSOCKS5Hint
	switch mode {
	case portforward.ModeHTTPConnect:
		hint = messages.ForwardHTTPConnectHint
	case portforward.ModeRemoteSOCKS5:
		hint = messages.ForwardRemoteSOCKS5Hint
	}
	rowHeight := dialogRowHeight(ui.PageTheme())
	column := ui.Column().Fill().PadSides(2, 4, 0, 4)
	column.Children(func() {
		state.declareForwardDialogField(hitForwardDialogLabel, forwardFieldLabel, messages.ForwardFieldName, "").FillWidth()
		if editor.sessionID == 0 {
			ui.FormField(&editor.hostRow, messages.ForwardFieldHost).Height(rowHeight).Children(func() {
				choices := state.forwardHostChoices()
				ui.Combobox(&editor.hostChoice, choices, state.hostPickerName, messages.ForwardFieldHost).
					Describe(func(i int) ui.ComboboxOption { return state.hostPickerOption(choices[i]) }).
					Placeholder(messages.HostPickerSearch).Empty(messages.HostPickerNoMatches).FillWidth()
			})
			if editor.hostChoice != editor.hostID {
				state.applyForwardHostChoice(editor.hostChoice)
				editor.hostChoice = editor.hostID
			}
		}
		ui.Column().Height(rowHeight).Children(func() { state.declareForwardMode() })
		if mode.IsADB() {
			listenTitle := messages.ForwardFieldADBComputerListen
			targetTitle := messages.ForwardFieldADBDevicePort
			adbHint := messages.ForwardADBForwardHint
			if mode == portforward.ModeADBReverse {
				listenTitle = messages.ForwardFieldADBDeviceListen
				targetTitle = messages.ForwardFieldADBComputerPort
				adbHint = messages.ForwardADBReverseHint
			}
			ui.Row().Height(rowHeight).Children(func() {
				state.declareForwardDialogField(hitForwardDialogLocalPort, forwardFieldLocalPort, listenTitle, "").Grow(1)
				ui.Spacer().Width(12)
				state.declareForwardDialogField(hitForwardDialogDestinationPort, forwardFieldDestinationPort, targetTitle, "").Grow(1)
			})
			ui.Wrap(adbHint).Height(38).FontSize(ui.PageTheme().Metrics.FontSizeS).
				Color(state.pal.muted).MarginSides(6, 0, 0, 0)
		} else {
			ui.Row().Height(rowHeight).Children(func() {
				portTitle := messages.ForwardFieldLocalPort
				if portforward.ListensRemotely(mode) {
					portTitle = messages.ForwardFieldRemotePort
				}
				state.declareForwardDialogField(hitForwardDialogBindAddress, forwardFieldBindAddress, messages.ForwardFieldBindAddress, messages.ForwardBindPlaceholder).Grow(30)
				ui.Spacer().Grow(3)
				state.declareForwardDialogField(hitForwardDialogLocalPort, forwardFieldLocalPort, portTitle, "").Grow(20)
				ui.Spacer().Grow(4)
				if !modeUsesClientDestination(mode) {
					placeholder := messages.ForwardDestinationPlaceholder
					if mode == portforward.ModeRemote {
						placeholder = messages.ForwardLocalDestinationHint
					}
					state.declareForwardDialogField(hitForwardDialogDestination, forwardFieldDestinationHost, messages.ForwardFieldDestination, placeholder).Grow(44)
					ui.Spacer().Grow(4)
					state.declareForwardDialogField(hitForwardDialogDestinationPort, forwardFieldDestinationPort, messages.ForwardFieldDestinationPort, "").Grow(24)
				} else {
					ui.Column().Grow(72).Basis(0).PadSides(22, 0, 0, 0).Children(func() {
						ui.Text(hint).FontSize(metrics.FontSizeS).Color(state.pal.muted)
					})
				}
			})
			if editor.bindExposed() {
				ui.Wrap(messages.ForwardBindWarning).Height(38).FontSize(ui.PageTheme().Metrics.FontSizeS).
					Weight(gfx.WeightMedium).Color(state.pal.danger).MarginSides(6, 0, 0, 0)
			}
			if modeUsesServerDestination(mode) {
				_, b.viaShellHelp = state.declareDialogCheckHelp(hitForwardDialogViaShell, messages.ForwardFieldViaShell, state.forwardEditor.viaShell, dialogCheckGapAbove, dialogCheckGapBelow)
				if editor.viaShell {
					state.declareForwardDialogField(hitForwardDialogRelay, forwardFieldRelay, messages.ForwardFieldRelay, messages.ForwardRelayPlaceholder).FillWidth()
				}
			}
		}
		if editor.sessionID == 0 {
			_, b.autoStartHelp = state.declareDialogCheckHelp(hitForwardDialogAutoStart, messages.ForwardFieldAutoStart, editor.autoStart, dialogCheckGapAbove, dialogCheckGapBelow)
			if !mode.IsADB() {
				_, b.resumeHelp = state.declareDialogCheckHelp(hitForwardDialogResume, messages.ForwardFieldResume, editor.resume, dialogCheckGapAbove, dialogCheckGapBelow)
			}
		}
		if state.forwardDialogError != "" {
			ui.Text(state.forwardDialogError).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(state.pal.danger).MarginSides(6, 0, 0, 0)
		}
	})
	column.DrawOver(func(d *ui.DrawContext) { state.paintForwardDialogFields(d.Canvas, mode) })
}

// paintForwardDialogFields paints the forward editor's help icons into the
// slots the body laid out.
func (state *State) paintForwardDialogFields(canvas *gfx.Canvas, mode portforward.Mode) {
	messages := state.messages
	b := &state.forwardEditor.dialogBody
	if !mode.IsADB() && modeUsesServerDestination(mode) {
		state.paintHelpIcon(canvas, hitForwardDialogViaShellHelp, messages.ForwardViaShellHelp, b.viaShellHelp.Rect())
	}
	if state.forwardEditor.sessionID == 0 {
		state.paintHelpIcon(canvas, hitForwardDialogAutoStartHelp, messages.ForwardAutoStartHelp, b.autoStartHelp.Rect())
		if !mode.IsADB() {
			state.paintHelpIcon(canvas, hitForwardDialogResumeHelp, messages.ForwardResumeHelp, b.resumeHelp.Rect())
		}
	}
}

// forwardModeChoices are the kinds of SSH forward the dialog offers.
var forwardModeChoices = [...]portforward.Mode{
	portforward.ModeLocal, portforward.ModeRemote, portforward.ModeSOCKS5, portforward.ModeHTTPConnect, portforward.ModeRemoteSOCKS5,
}

// adbForwardModeChoices are the two directions an ADB forward offers.
var adbForwardModeChoices = [...]portforward.Mode{
	portforward.ModeADBForward, portforward.ModeADBReverse,
}

func (state *State) forwardModeLabel(mode portforward.Mode) string {
	m := state.messages
	switch mode {
	case portforward.ModeRemote:
		return m.ForwardModeRemote
	case portforward.ModeSOCKS5:
		return m.ForwardModeSOCKS5
	case portforward.ModeHTTPConnect:
		return m.ForwardModeHTTPConnect
	case portforward.ModeRemoteSOCKS5:
		return m.ForwardModeRemoteSOCKS5
	case portforward.ModeADBForward:
		return m.ForwardModeADBForward
	case portforward.ModeADBReverse:
		return m.ForwardModeADBReverse
	}
	return m.ForwardModeLocal
}

// forwardDialogWidth is the editor's width: the narrowest the type switch's
// labels are whole at, inside the dialog's padding and the body's field inset,
// and never narrower than the dialog the editor has always opened at.
func (state *State) forwardDialogWidth() float32 {
	metrics := ui.PageTheme().Metrics
	var options [len(forwardModeChoices)]components.SegmentOption
	for index, mode := range forwardModeChoices {
		options[index] = components.SegmentOption{Label: state.forwardModeLabel(mode)}
	}
	// The body is inset by the dialog's surface and item padding on both sides,
	// and its field column by four pixels on each side.
	const fieldInset = 8
	width := components.SegmentedControlWidth(ui.Canvas(), *ui.PageTheme(), options[:]) + fieldInset + 2*(metrics.PadSurface+metrics.GapItem)
	return max(float32(560), width)
}

// declareForwardMode declares the forward type switch in the dialog body. It is
// a page Choice, so its arrows move between the options.
func (state *State) declareForwardMode() {
	metrics := ui.PageTheme().Metrics
	gap := metrics.GapItem / 2
	ui.Text(state.messages.ForwardFieldType).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(state.pal.text).LineHeight(metrics.FontSizeM + 4).Ellipsis()
	choices := forwardModeChoices[:]
	if state.forwardEditor.mode.IsADB() {
		choices = adbForwardModeChoices[:]
	}
	choice := ui.Choice(&state.forwardEditor.mode, choices, state.forwardModeLabel).Height(metrics.ControlHeight).MarginSides(gap, 0, 0, 0)
	// Any press on the switch clears a validation error, including a press on the
	// mode that is already chosen.
	if _, clicked := choice.ChosenIndex(); clicked {
		state.forwardDialogError = ""
	}
}

// declareForwardDialogField declares one of the editor's text fields: a labelled row around a page text
// bound to the field's editor. The caller sizes the row.
func (state *State) declareForwardDialogField(id gfx.ID, field forwardField, title, placeholder string) ui.Box {
	editor := &state.forwardEditor
	if !editor.bound {
		for index := range editor.texts {
			editor.texts[index].Bind(editor.field(forwardField(index)))
		}
		editor.bound = true
	}
	return ui.FormField(&editor.rows[field], title).Height(dialogRowHeight(ui.PageTheme())).Children(func() {
		ui.TextField(&editor.texts[field], title, placeholder, ui.WithID(id))
	})
}
