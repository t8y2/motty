package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

const (
	commandPaletteVisibleRows = 10
	// commandPaletteRowPitch is a row and the gap below it.
	commandPaletteRowPitch = 34
	// commandPaletteBarGap is how far the scrollbar's strip sits beyond the
	// list: in the dialog's padding, so it never covers a row's text.
	commandPaletteBarGap = 8
	// commandPaletteBarWidth is the slim bar's strip, as the scroll area's
	// overlay style draws it; the thumb is a little narrower.
	commandPaletteBarWidth = 6
	// commandPaletteWidth is the dialog's content width, the palette's ever since
	// the new-tab picker shared it.
	commandPaletteWidth = 620
	// commandPaletteSortWidth is the default/workspaces/recent switch's width.
	commandPaletteSortWidth = 270
	// commandPaletteSortGap is the space between the switch and the close button.
	commandPaletteSortGap = 8
)

// declareCommandPalette declares the palette in the workbench page: the page's
// Dialog, with the search field, the sort switch and the list as page elements.
// The palette keeps its own keyboard and pointer gestures for the rows it names
// by hand, while the page routes the controls it declares.
func (state *State) declareCommandPalette() {
	if state.modal != modalCommandPalette {
		return
	}
	palette := &state.commandPalette
	if palette.connect {
		state.adoptWSLDistros()
	}
	state.refreshCommandPalette()
	title, placeholder, empty := state.commandPaletteTexts()
	palette.searchLabel, palette.searchPlace = title, placeholder
	palette.emptyText = empty
	if !palette.searchBound {
		palette.searchField.Bind(&palette.search)
		palette.searchBound = true
	}

	if palette.body == nil {
		palette.body = func() { state.declareCommandPaletteBody() }
		palette.listOver = state.paintCommandPaletteListOver
		palette.chromeOver = state.paintCommandPaletteChrome
	}
	height := state.commandPaletteHeight()
	// The dialog's own rhythm says where its title row sits and how wide its
	// body is: the same padding, gaps and title height components.Dialog uses,
	// so the sort switch keeps the place it had when the palette opened the
	// dialog by hand.
	metricsNow := ui.PageTheme().Metrics
	padding := metricsNow.PadSurface + metricsNow.GapItem
	contentWidth := max(min(float32(commandPaletteWidth), ui.PageBounds().Width-32), 0)
	headerHeight := metricsNow.FontSizeM + 2 + 1
	palette.bodyWidth = max(contentWidth-2*padding, 0)
	palette.sortLeft = contentWidth - metricsNow.PadSurface - metricsNow.ControlHeight - commandPaletteSortWidth - commandPaletteSortGap - padding
	palette.sortTop = -(headerHeight + 4*metricsNow.GapItem)
	palette.sortHeight = metricsNow.ControlHeight
	// The palette paints on its own band above the terminal's native view and
	// the page behind it, but unlike ui.Dialog its scrim covers only the area
	// outside the card: a scrim painted beneath a translucent card would compound
	// its alpha and prevent the palette matching the main window transparency.
	ui.PopupLayer(dialogLayer)
	pageBounds := ui.PageBounds()
	theme := state.Theme()
	layout := components.BeginDialog(ui.Canvas(), theme, pageBounds, components.DialogOptions{
		ContentSize: gfx.Size{Width: contentWidth}, FitBody: true,
	}).Layout("")
	cardRect := gfx.Rect{X: layout.Content.X, Y: layout.Content.Y, Width: contentWidth, Height: height}
	scrim := gfx.Color{Alpha: 0.5}
	if theme.Background.Red >= 0.5 {
		scrim.Alpha = 0.4
	}
	hitScrim := func(r gfx.Rect) {
		if r.Width <= 0 || r.Height <= 0 {
			return
		}
		ui.Column().Absolute().Left(r.X).Top(r.Y).Width(r.Width).Height(r.Height).
			Background(scrim).HitWith(hitCommandPaletteDismiss, "Dismiss dialog", gfx.HitOptions{
			Role: gfx.RoleButton, Disabled: false, SkipFocus: true, Backdrop: true,
		})
	}
	overlay := ui.Overlay(ui.OverlaySpec{Band: ui.Band(dialogLayer), Bounds: pageBounds})
	overlay.Children(func() {
		x1, y1 := cardRect.X, cardRect.Y
		x2, y2 := cardRect.X+cardRect.Width, cardRect.Y+cardRect.Height
		hitScrim(gfx.Rect{X: 0, Y: 0, Width: pageBounds.Width, Height: max(y1, 0)})
		hitScrim(gfx.Rect{X: 0, Y: y2, Width: pageBounds.Width, Height: max(pageBounds.Height-y2, 0)})
		hitScrim(gfx.Rect{X: 0, Y: y1, Width: max(x1, 0), Height: max(y2-y1, 0)})
		hitScrim(gfx.Rect{X: x2, Y: y1, Width: max(pageBounds.Width-x2, 0), Height: max(y2-y1, 0)})

		cardBg := state.interfaceGroundPassthrough(theme.Popover)
		card := ui.Column().Absolute().Left(cardRect.X).Top(cardRect.Y).Width(cardRect.Width).Height(cardRect.Height).
			Pad(padding).Radius(metricsNow.RadiusSurface).Background(cardBg).Border(1, theme.Border)
		card.Draw(func(d *ui.DrawContext) {
			d.Canvas.Block(cardRect)
			d.Canvas.PushFocusScope(dialogScope)
			if palette.focusSearch {
				palette.focusSearch = false
				d.Canvas.RequestFocusOnce(hitCommandPaletteSearch)
			}
		}).DrawOver(func(d *ui.DrawContext) {
			// Claim the focus trap while dialogScope is still pushed.
			d.Canvas.TrapFocus(dialogScope)
			d.Canvas.PopFocusScope()
		})
		card.Children(func() {
			headerRow := ui.Row().Height(layout.Header.Height).Shrink(0).Items(ui.Center)
			headerRow.Children(func() {
				ui.Text(title).FontSize(metricsNow.FontSizeM + 2).Weight(gfx.WeightMedium).
					Color(theme.PopoverForeground).Width(max(headerTextWidth(layout.Header.Width, palette.sortLeft), 0)).Ellipsis()
			})
			above := layout.Body.Y - (layout.Header.Y + layout.Header.Height)
			below := layout.Footer.Y - (layout.Body.Y + layout.Body.Height)
			ui.Column().Grow(1).Shrink(1).MarginTop(above).MarginBottom(below).Children(palette.body)
			ui.Row().Height(layout.Footer.Height).Shrink(0)
			// Close control declared as a real page node at the dialog layout's close
			// rectangle so click event passes and accessibility find it normally.
			cardLeft, cardTop := cardRect.X+padding, cardRect.Y+padding
			closeBox := ui.Row().Absolute().
				Left(layout.Close.X-cardLeft).Top(layout.Close.Y-cardTop).
				Width(layout.Close.Width).Height(layout.Close.Height).
				Radius(radius.item).Items(ui.Center).Justify(ui.Center).
				Background(gfx.Color{}).
				HitWith(hitCommandPaletteClose, "Close dialog", gfx.HitOptions{Role: gfx.RoleButton})
			closeBox.Children(func() {
				ui.Icon(lucideIcons[iconClose]).Size(16, 16).Color(theme.MutedForeground)
			})
		})
	})
	if ui.Canvas().Clicked(hitCommandPaletteClose) || ui.Canvas().Clicked(hitCommandPaletteDismiss) {
		state.dismissCommandPalette()
	}
}

func headerTextWidth(headerW, sortLeft float32) float32 {
	if sortLeft > 0 && sortLeft < headerW-32 {
		return sortLeft - 8
	}
	return headerW - 32
}

// commandPaletteTexts is the dialog's title and the search field's label and
// placeholder, by which list the palette is showing.
func (state *State) commandPaletteTexts() (title, placeholder, empty string) {
	m := state.messages
	title, placeholder, empty = m.CommandPaletteTitle, m.CommandPalettePlaceholder, m.CommandPaletteEmpty
	switch {
	case state.commandPalette.connect:
		title, placeholder, empty = m.LabelNewTab, m.NewTabPickerPlaceholder, m.NewTabPickerEmpty
		if state.commandPalette.switching() {
			title = m.SwitchConnection
		}
		if state.commandPalette.workspaces {
			placeholder, empty = m.NewTabWorkspacePlaceholder, m.WorkspaceLibraryEmpty
		} else if strings.ContainsAny(strings.TrimSpace(state.commandPalette.rawQuery), ".:@") {
			if _, err := parseConnection(strings.TrimSpace(state.commandPalette.rawQuery)); err != nil {
				empty = m.ActionFeedback.InvalidConnection
			}
		}
	case state.commandPalette.snippets:
		title, placeholder, empty = m.Tools.SnippetsTitle, m.Tools.SnippetPickerPlaceholder, m.Tools.SnippetPickerEmpty
		if state.snippetSend.target == sendChosen {
			placeholder, empty = m.Tools.SendTargetsPlaceholder, m.Tools.SendTargetsEmpty
		}
	}
	return title, placeholder, empty
}

// declareCommandPaletteBody declares the dialog body: the sort switch in the
// title row, the search field, the list's window (or the empty notice), and, for
// the snippet picker, the form that sends a typed command.
func (state *State) declareCommandPaletteBody() {
	palette := &state.commandPalette
	sending := palette.snippets
	palette.sendInputBox = ui.Box{}
	column := ui.Column().Fill()
	if sending {
		column = column.DrawOver(palette.chromeOver)
	}
	column.Children(func() {
		if palette.connect && !palette.switching() {
			state.declareConnectSort()
		}
		// The sort switch's change rebuilds the list as it is declared, so the
		// count is read after it, not before.
		count := len(palette.visible)
		if state.commandBarSwitchShown() {
			// Above the search field, outside the list: this checkbox is a
			// control of the dialog, never a result of the search below it.
			state.declareCommandPaletteBarToggle()
			ui.Spacer().Height(6).Shrink(0)
			if state.commands.shown {
				state.declareCommandPalettePlacement()
				ui.Spacer().Height(6).Shrink(0)
			}
		}
		if palette.snippets && state.snippetSend.target != sendChosen {
			ui.Row().Height(36).FillWidth().Shrink(0).Gap(8).Children(func() {
				ui.TextField(&palette.searchField, palette.searchLabel, palette.searchPlace, ui.WithID(hitCommandPaletteSearch)).
					Height(36).Grow(1).NavigationKeys()
				ui.Button(state.messages.Tools.SnippetAdd).Icon(lucideIcons[iconPlus]).
					HitWith(hitSnippetPickerAdd, state.messages.Tools.SnippetAdd, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true}).
					Height(36).Shrink(0)
			})
		} else if state.connectPickerAddHostVisible() {
			ui.Row().Height(36).FillWidth().Shrink(0).Gap(8).Children(func() {
				ui.TextField(&palette.searchField, palette.searchLabel, palette.searchPlace, ui.WithID(hitCommandPaletteSearch)).
					Height(36).Grow(1).NavigationKeys()
				ui.Button(state.messages.AddHost).Icon(lucideIcons[iconPlus]).
					HitWith(hitConnectPickAdd, state.messages.AddHost, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true}).
					Height(36).Shrink(0)
			})
		} else {
			ui.TextField(&palette.searchField, palette.searchLabel, palette.searchPlace, ui.WithID(hitCommandPaletteSearch)).
				Height(36).FillWidth().Shrink(0).NavigationKeys()
		}
		if count == 0 {
			palette.listRect = gfx.Rect{}
			palette.scrollState = nil
			ui.Text(palette.emptyText).FontSize(metrics.FontSizeM).Color(state.pal.muted).LineHeight(24).TextCenter().MarginSides(36, 0, 0, 0)
		} else if palette.usesSnippetTree() {
			state.declareSnippetPickerTree()
		} else {
			// The list is the page's scroll area: the rows are page controls, and
			// the bar beside them is the page's. The choice the keyboard made is
			// applied before the rows are declared.
			list := ui.Scroll().Width(palette.bodyWidth+commandPaletteBarGap+commandPaletteBarWidth).
				Height(commandPaletteListHeight).Shrink(0).MarginSides(12, 0, 0, 0).
				PadSides(0, commandPaletteBarGap+commandPaletteBarWidth, 0, 0).
				AlwaysScrollbars().ScrollbarSize(commandPaletteBarWidth)
			palette.scrollState = list.ScrollState()
			// The bar the page owns wrote the offset since the last paint; the
			// keyboard wrote palette.scroll through the same state.
			palette.scroll = palette.scrollState.Offset
			palette.scrollState.ScrollTo(palette.scroll)
			scroll := palette.scroll
			list.DrawOver(palette.listOver)
			list.Children(func() {
				first := max(0, int(scroll/commandPaletteRowStep))
				last := min(count, first+commandPaletteVisibleRows+1)
				inner := ui.Column().FillWidth().Gap(4)
				inner.Children(func() {
					if first > 0 {
						ui.Spacer().Height(float32(first)*commandPaletteRowStep - 4)
					}
					for visible := first; visible < last; visible++ {
						state.declareCommandPaletteRow(palette.entries[palette.visible[visible]], visible)
					}
					if last < count {
						ui.Spacer().Height(float32(count-last)*commandPaletteRowStep - 4)
					}
				})
			})
		}
		if !sending {
			return
		}
		// The send form sits under the list, whatever its length.
		ui.Spacer().Grow(1)
		ui.Row().Height(36).FillWidth().Shrink(0).Gap(8).MarginSides(12, 0, 0, 0).Children(func() {
			palette.sendInputBox = ui.Slot().Height(36).Grow(1)
			ui.Button(state.messages.Tools.SendCommandButton).Hit(hitSnippetSendButton, state.messages.Tools.SendCommandButton).
				MinWidth(84).Height(36).Shrink(0).Disabled(strings.TrimSpace(state.snippetSend.input.String()) == "")
		})
		ui.Row().Height(32).FillWidth().Shrink(0).Gap(12).Items(ui.Center).MarginSides(8, 0, 0, 0).Children(func() {
			ui.Row().Size(270, 32).Shrink(0).Children(func() {
				if ui.Choice(&state.snippetSend.target, sendTargetChoices[:], state.sendTargetLabel).Fill().Changed() {
					state.applySendTarget()
				}
			})
			if state.snippetSend.target == sendChosen {
				ui.Text(fmt.Sprintf(state.messages.Tools.SendChosenFmt, len(state.snippetSend.chosen))).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(20).Shrink(0)
			}
			ui.Spacer().Grow(1)
			state.declareDialogCheck(hitSendRun, state.messages.Tools.SendRun, state.snippetSend.runs(), 0, 0)
		})
	})
}

// declareCommandPaletteBarToggle paints the bar's checkbox above the search
// field. It is chrome of the dialog, not a choice in its list: never filtered,
// never a search result, never scrolls away. It stays deliberately quiet — a
// plain checkbox in the dialog's muted text, with only a hover wash — so the
// commands below keep the attention. The hidden state lives in the tooltip,
// where it is available without taking space in the row.
func (state *State) declareCommandPaletteBarToggle() {
	pal := state.pal
	checked := state.commands.shown
	label := state.messages.Tools.CommandsBarShow
	hovered := false
	if canvas := ui.Canvas(); canvas != nil && canvas.Hovered() == hitCommandsBarToggle {
		hovered = true
	}
	row := ui.Row().Height(26).FillWidth().PadX(8).Gap(8).Items(ui.Center).Shrink(0).Radius(radius.item)
	if hovered {
		row.Background(withAlpha(pal.surfaceHot, 0.7))
	}
	hint := ""
	if !checked {
		hint = state.messages.Tools.CommandsBarHidden
	}
	row.HitWith(hitCommandsBarToggle, label, gfx.HitOptions{
		Role: gfx.RoleCheckbox, Checked: checked, Hint: hint,
	}).Children(func() {
		side := float32(14)
		var fill gfx.Color
		boxBorder := withAlpha(pal.muted, 0.7)
		if checked {
			fill, boxBorder = pal.accent, pal.accent
		}
		// A Stack puts a sized child at its content's start, so the mark is
		// centred explicitly: left at the start it sits off-centre by half the
		// box's inset, which reads as a crooked tick.
		ui.Stack().Size(side, side).Shrink(0).Items(ui.Center).Radius(cornerPx(4)).Background(fill).Border(1, boxBorder).Children(func() {
			if checked {
				ui.Icon(lucideIcons[iconCheck]).Size(10, 10).Color(pal.onAccent)
			}
		})
		ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightRegular).Color(pal.muted).Ellipsis().Grow(1)
	})
}

// declareCommandPalettePlacement paints the dock control under the bar's
// checkbox: the bottom strip or the sidebar beside the panes. It appears only
// while the bar is shown, so a hidden bar keeps the dialog's height for the
// list; the saved dock is there again when the bar comes back.
func (state *State) declareCommandPalettePlacement() {
	pal := state.pal
	previous := state.commands.placement
	ui.Row().Height(26).FillWidth().PadX(8).Gap(8).Items(ui.Center).Shrink(0).Children(func() {
		ui.Text(state.messages.Tools.CommandsPlacement).FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
		ui.Spacer().Grow(1)
		choice := ui.Choice(&state.commands.placement, commandsPlacementChoices[:], state.commandsPlacementLabel).
			Width(140).Height(26).Shrink(0)
		if choice.Changed() {
			ui.After(func() { state.commandsPlacementChanged(previous) })
		}
	})
}

// declareCommandPaletteRow declares one choice of the list.
func (state *State) declareCommandPaletteRow(entry commandPaletteEntry, visible int) {
	palette := &state.commandPalette
	width := palette.bodyWidth
	if entry.folds() {
		state.declareFoldRow(entry, visible)
		return
	}
	if entry.header {
		ui.Row().Height(30).PadX(10).Gap(6).Items(ui.Center).Shrink(0).
			HitOutset(2, 0, 2, 0).
			HitWith(hitCommandPaletteHeaders.At(visible), entry.label, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true}).
			Children(func() {
				ui.Text(entry.label).FontSize(metrics.FontSizeS).Weight(gfx.WeightSemibold).Color(state.pal.faint).LineHeight(20).Ellipsis().Shrink(1)
				if entry.detail != "" {
					ui.Text(entry.detail).FontSize(metrics.FontSizeS).Color(state.pal.faint).LineHeight(20).Shrink(0)
				}
			})
		return
	}
	id := hitCommandPaletteItems.At(visible)
	state.openSnippetPickerMenuOn(ui.Canvas(), id, entry)
	selected := palette.selected == visible
	color, detailColor := state.pal.muted, state.pal.faint
	if selected {
		color, detailColor = state.pal.onAccent, state.pal.onAccent
	}
	padLeft := float32(10)
	if palette.query == "" && entry.depth > 0 {
		padLeft += float32(min(int(entry.depth), 8)) * 14
	}
	row := ui.Row().Height(30).PadSides(0, 10, 0, padLeft).Gap(12).Items(ui.Center).Shrink(0)
	if selected {
		row.Background(state.pal.accent).Radius(radius.item)
	}
	// The rows touch through the gap between them, so crossing it never takes
	// the pointer off the list and flashes the first row. Rows are not tab stops:
	// the pointer and the arrows are the one way the selection moves, so Tab
	// keeps its normal traversal.
	hint := entry.recencyHint
	if entry.hostHint != "" && !state.hostPrivacy.enabled && !state.hostSort.enabled {
		hint = entry.hostHint
	}
	accessibleName := entry.label
	if entry.accessibleName != "" {
		accessibleName = entry.accessibleName
	}
	row.HitOutset(2, 0, 2, 0).HitWith(id, accessibleName, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true, Hint: hint, Selected: entry.checked}).Children(func() {
		if accent := hostAccent(entry.hostColor); accent.Alpha > 0 {
			// Keep names aligned with uncolored siblings. Outline a mark that
			// would disappear against the dialog or the selection background.
			ground := state.pal.surface
			if selected {
				ground = state.pal.accent
			}
			if inkContrast(accent, ground) < 2 {
				ui.Row().Absolute().Left(padLeft - 8).Top(6).Bottom(6).Width(5).Radius(2.5).Background(color)
			}
			ui.Row().Absolute().Left(padLeft - 7).Top(7).Bottom(7).Width(3).Radius(1.5).Background(accent)
		}
		if entry.checkable {
			// The tick keeps its place when unticked, so the names line up.
			tick := ui.Stack().Size(14, 14).Shrink(0)
			if entry.checked {
				tick.Children(func() { ui.Icon(lucideIcons[iconCheck]).Size(14, 14).Color(color) })
			}
		}
		if entry.quickConnect != nil {
			ui.Icon(lucideIcons[iconArrowRight]).Size(14, 14).Color(color).Shrink(0)
		}
		if entry.hostGroup != "" && palette.query != "" {
			ui.Row().Grow(1).Shrink(1).Gap(8).Items(ui.Center).Children(func() {
				ui.Text(entry.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(color).Ellipsis().Shrink(1)
				ui.Text(entry.hostGroup).FontSize(metrics.FontSizeS).Color(detailColor).Ellipsis().MaxWidth(width * 0.25).Shrink(1)
			})
		} else if entry.recency == "" {
			ui.Text(entry.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(color).Ellipsis().Grow(1)
		} else {
			ui.Row().Grow(1).Shrink(1).Gap(8).Items(ui.Center).Children(func() {
				ui.Text(entry.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(color).Ellipsis().Shrink(1)
				ui.Text(entry.recency).FontSize(metrics.FontSizeS).Color(withAlpha(color, 0.65)).Shrink(0)
			})
		}
		if entry.detail != "" {
			ui.Text(entry.detail).FontSize(metrics.FontSizeS).Color(detailColor).Ellipsis().MaxWidth(width * 0.45).Shrink(0)
		}
		// The Local Terminal row keeps one plain choice and opens the shell list
		// from its arrow without leaving this dialog.
		if entry.target == hitConnectPickLocal && localShellSettingVisible() && state.visibleShellCount() > 1 {
			expanded := state.commandPalette.localShells
			glyph := iconChevronRight
			if expanded {
				glyph = iconChevronDown
			}
			var arrowWash gfx.Color
			if canvas := ui.Canvas(); canvas != nil && canvas.Hovered() == hitConnectPickShellPicker {
				arrowWash = state.pal.line
			}
			ui.Stack().Size(24, 24).Shrink(0).HitWith(hitConnectPickShellPicker, state.messages.LocalShellChoose, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true, SkipFocus: true, Hint: state.messages.LocalShellChoose, Expanded: expanded}).Children(func() {
				ui.Row().Fill().Radius(radius.item).Background(arrowWash)
				ui.Row().Fill().Items(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(lucideIcons[glyph]).Size(14, 14).Color(state.pal.muted).Shrink(0)
				})
			})
		}
		// A shell can be started with administrator rights from its own row: the
		// shield shows on the row the pointer or the selection is on, and keeps
		// its room otherwise so the row does not shift.
		if shield := state.connectPickElevated(entry.target); !shield.IsZero() && !palette.switching() && state.canStartElevated() {
			canvas := ui.Canvas()
			slot := ui.Stack().Size(24, 24).Shrink(0)
			if selected || canvas != nil && (canvas.Hovered() == id || canvas.Hovered() == shield) {
				var wash gfx.Color
				if canvas != nil && canvas.Hovered() == shield {
					wash = state.pal.line
					if selected {
						wash = withAlpha(state.pal.onAccent, 0.2)
					}
				}
				ink := state.pal.muted
				if selected {
					ink = state.pal.onAccent
				}
				slot.HitWith(shield, state.messages.LocalShellElevated, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true, SkipFocus: true, Hint: state.messages.LocalShellElevated}).Children(func() {
					ui.Row().Fill().Radius(radius.item).Background(wash)
					ui.Row().Fill().Items(ui.Center).Justify(ui.Center).Children(func() {
						ui.Icon(lucideIcons[iconShield]).Size(14, 14).Color(ink).Shrink(0)
					})
				})
			}
		}
		// A saved host can be opened for editing from its own row: the pencil
		// opens the host's dialog instead of connecting.
		if edit := connectPickEdit(entry.target); palette.connect && !palette.switching() && !edit.IsZero() {
			var editWash gfx.Color
			if canvas := ui.Canvas(); canvas != nil && canvas.Hovered() == edit {
				editWash = state.pal.line
			}
			ui.Stack().Size(24, 24).Shrink(0).HitWith(edit, state.messages.EditHost, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true, Hint: state.messages.EditHost}).Children(func() {
				ui.Row().Fill().Radius(radius.item).Background(editWash)
				ui.Row().Fill().Items(ui.Center).Justify(ui.Center).Children(func() {
					ui.Icon(lucideIcons[iconPencil]).Size(14, 14).Color(state.pal.muted).Shrink(0)
				})
			})
		}
	})
}

// paintCommandPaletteListOver records the list's rectangle, which the wheel
// resolves the row under the pointer with.
func (state *State) paintCommandPaletteListOver(d *ui.DrawContext) {
	palette := &state.commandPalette
	palette.listRect = d.Rect
	if palette.usesSnippetTree() {
		first, last := palette.snippetTree.state.Visible()
		for row := first; row <= last && row < len(palette.visible); row++ {
			d.Canvas.HintSince(gfx.Mark{}, palette.rowID(row), palette.entries[palette.visible[row]].recencyHint)
		}
	}
}

// paintCommandPaletteChrome paints the parts the dialog body left for the page's
// last pass: the snippet picker's send form.
func (state *State) paintCommandPaletteChrome(d *ui.DrawContext) {
	palette := &state.commandPalette
	if !palette.snippets {
		return
	}
	state.paintSnippetSend(d.Canvas, palette.sendInputBox)
}

// commandPaletteHeight is the dialog's height: the snippet picker adds the form
// that sends a typed command under its list, and the command bar's checkbox
// above its search field when that page has a bar to switch. A shown bar also
// adds its dock control under the checkbox.
func (state *State) commandPaletteHeight() float32 {
	if state.commandPalette.snippets {
		height := float32(474 + 12 + 36 + 8 + 32)
		if state.commandBarSwitchShown() {
			height += 26 + 6
			if state.commands.shown {
				height += 26 + 6
			}
		}
		return height
	}
	return 474
}

// declareFoldRow is the heading of a group the list can open and close: a choice
// like the rows under it, with a chevron for the way it will go.
func (state *State) declareFoldRow(entry commandPaletteEntry, visible int) {
	state.openSnippetPickerMenuOn(ui.Canvas(), hitCommandPaletteItems.At(visible), entry)
	selected := state.commandPalette.selected == visible
	color, detailColor := state.pal.muted, state.pal.faint
	padLeft := float32(10 + min(int(entry.depth), 8)*14)
	row := ui.Row().Height(30).PadSides(0, 10, 0, padLeft).Gap(8).Items(ui.Center).Shrink(0)
	if selected {
		color, detailColor = state.pal.onAccent, state.pal.onAccent
		row.Background(state.pal.accent).Radius(radius.item)
	}
	glyph := iconChevronRight
	if entry.expanded {
		glyph = iconChevronDown
	}
	row.HitOutset(2, 0, 2, 0).HitWith(hitCommandPaletteItems.At(visible), entry.label, gfx.HitOptions{Role: gfx.RoleButton, SkipTab: true, Expanded: entry.expanded}).Children(func() {
		ui.Icon(lucideIcons[glyph]).Size(14, 14).Color(color).Shrink(0)
		ui.Text(entry.label).FontSize(metrics.FontSizeM).Weight(gfx.WeightSemibold).Color(color).Ellipsis().Grow(1)
		if entry.detail != "" {
			ui.Text(entry.detail).FontSize(metrics.FontSizeS).Color(detailColor).Shrink(0)
		}
	})
}
