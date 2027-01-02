package workbench

import (
	"fmt"
	"strings"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/markdown"
	"github.com/vivaui/viva/ui"
	"motty/internal/update"
)

const (
	// updateNotesMaxHeight is the most room the release notes take; longer notes
	// scroll inside it, so fifty entries do not fill the window.
	updateNotesMaxHeight float32 = 9 * updateNotesLine
	updateNotesLine      float32 = 20
	// updateNotesGutter keeps text clear of the scrollbar (6 wide) once there is one.
	updateNotesGutter float32 = 14
	// The notes sit in a bordered box; these are the room between its edge and
	// the text, and the right edge is nearer so the scrollbar hugs the border.
	updateNotesPadX     float32 = 12
	updateNotesPadY     float32 = 8
	updateNotesPadRight float32 = 4
	updateWhyLines              = 2
	// updateDialogWidth leaves the footer's single row room for the source
	// picker and the three actions in English, whose words are the widest the
	// dialog ships, with the wider interface fonts of Linux as well as macOS'.
	updateDialogWidth float32 = 660
	// updateSourceSelectWidth is the footer's source picker: the host the check
	// and the download use, in the corner the actions leave free. It is a
	// maximum: the select takes what the row leaves so it can shrink instead of
	// painting over the actions when a wording is longer.
	updateSourceSelectWidth float32 = 150
)

var (
	hitUpdateNotes          = tree.ID(launchHits, "update-notes")
	hitUpdateNotesScrollbar = tree.ID(launchHits, "update-notes-scrollbar")
	// Every link in the notes is one identity of its own, so a click can open it.
	hitUpdateNotesLinks = tree.Sub(launchHits, tree.Name("update-notes-links"))
)

// updateNotes is the release notes as the dialog shows them: the Markdown
// document laid out for the width it has, and where it is scrolled to.
type updateNotes struct {
	text string // the notes as published, in Markdown; empty when the release has none
	doc  markdown.Document
	view components.MarkdownView

	measuredText  string
	measuredWidth float32
	scrolls       bool

	scroll float32
	// viewHeight, contentHeight and max are as of the last paint, which the
	// wheel and the keys act on.
	viewHeight, contentHeight, max float32
	// bar is the last painted scrollbar geometry. dragging and grab keep the
	// thumb under the pointer while the primary button is held down.
	bar      components.MessageScrollerGeometry
	dragging bool
	grab     float32
	// box is the notes slot of the page dialog, and draw the painter kept so the
	// declaration makes no method value.
	box  ui.Box
	draw func(*ui.DrawContext)
}

// updateNotesStyle is the type the notes are laid out and painted in: the
// dialog's body size, in the terminal's fixed-pitch face for code.
func (state *State) updateNotesStyle() components.MarkdownStyle {
	return components.MarkdownStyle{
		Size: metrics.FontSizeS, LineHeight: updateNotesLine,
		MonoFace: state.terminalFontFace, Highlight: highlightCode,
	}
}

// updateNotesText is what the box shows: the release's notes, or a line saying
// there are none.
func (state *State) updateNotesText() string {
	if state.update.notes.text != "" {
		return state.update.notes.text
	}
	return state.messages.Tools.UpdateNotesEmpty
}

// wrappedLines is how many lines text takes in width, counting a blank line as one.
func wrappedLines(canvas *gfx.Canvas, text string, size, width float32) int {
	total := 0
	var scratch []string
	for _, line := range strings.Split(text, "\n") {
		scratch = scratch[:0]
		if line != "" {
			scratch = canvas.WrapLines(scratch, line, size, gfx.WeightRegular, width, 1<<12)
		}
		total += max(len(scratch), 1)
	}
	return total
}

// measureNotes lays the notes out in the width the dialog gives them and records
// their height, plus whether they are more than fit, in which case the scrollbar
// takes some of that width. Markdown shapes the height (headings and code blocks
// are taller than their lines), so it is measured rather than counted in lines.
func (state *State) measureNotes(canvas *gfx.Canvas, width float32) {
	notes := &state.update.notes
	text := state.updateNotesText()
	if notes.contentHeight > 0 && notes.measuredWidth == width && notes.measuredText == text {
		return
	}
	notes.measuredText, notes.measuredWidth = text, width
	notes.doc.Parse(text)
	style := state.updateNotesStyle()
	height := notes.view.Layout(canvas, style, &notes.doc, width)
	notes.scrolls = height > updateNotesMaxHeight
	if notes.scrolls {
		height = notes.view.Layout(canvas, style, &notes.doc, width-updateNotesGutter)
	}
	notes.contentHeight = height
}

func (state *State) declareUpdateDialog() {
	m := state.messages.Tools
	notes := &state.update.notes
	canvas := ui.Canvas()
	viewport := dialogViewport()
	contentWidth := min(updateDialogWidth, viewport.Width-32)
	bodyWidth := contentWidth - 2*(metrics.PadSurface+metrics.GapItem)

	if state.update.checking {
		title := m.UpdateChecking
		boxHeight := float32(100)
		height := dialogContentHeight(canvas, *ui.PageTheme(), viewport, contentWidth, "", boxHeight)
		dialog := ui.Dialog(ui.DialogSpec{
			Title: title, Width: contentWidth, Height: height, Layer: dialogLayer,
			Scope: dialogScope, DismissID: hitUpdateDismiss, CloseID: hitUpdateClose, InitialFocusID: hitUpdateLater,
		})
		notes.box = ui.Box{}
		dialog.Body(func() {
			ui.Column().Fill().Center().Gap(12).Height(boxHeight).Children(func() {
				ui.Spinner().Size(24, 24).Shrink(0)
				ui.Text(m.UpdateChecking).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18)
			})
		})
		dialog.Footer(func() {
			state.declareUpdateSourceFooter()
			state.dialogActionFooter(components.ButtonAction{ID: hitUpdateLater, Label: state.messages.Cancel, Variant: components.ButtonSecondary})
		})
		return
	}

	if !state.update.available {
		title := m.GeneralUpdate
		text := state.update.text
		if text == "" {
			text = fmt.Sprintf(m.UpdateLatestFmt, update.Current)
		}
		lines := max(wrappedLines(canvas, text, metrics.FontSizeM, bodyWidth), 1)
		boxHeight := float32(max(lines*20+32, 80))
		height := dialogContentHeight(canvas, *ui.PageTheme(), viewport, contentWidth, "", boxHeight)
		dialog := ui.Dialog(ui.DialogSpec{
			Title: title, Width: contentWidth, Height: height, Layer: dialogLayer,
			Scope: dialogScope, DismissID: hitUpdateDismiss, CloseID: hitUpdateClose, InitialFocusID: hitUpdateLater,
		})
		notes.box = ui.Box{}
		dialog.Body(func() {
			ui.Column().Fill().Center().Gap(8).Height(boxHeight).Children(func() {
				ui.Paragraph(text, lines).FontSize(metrics.FontSizeM).Color(state.pal.text).LineHeight(20)
			})
		})
		dialog.Footer(func() {
			state.declareUpdateSourceFooter()
			closeAction := components.ButtonAction{ID: hitUpdateLater, Label: state.messages.LabelWindowClose, Variant: components.ButtonSecondary}
			if state.update.proxyFailed {
				state.dialogActionFooter(components.ButtonAction{ID: hitSettingsUpdateDirectRetry, Label: m.GeneralUpdateDirectRetry}, closeAction)
			} else {
				state.dialogActionFooter(closeAction)
			}
		})
		return
	}

	version := state.update.release.Version
	install := state.canInstallUpdate()
	why := state.whyNoInstall()
	run := state.currentUpdateRun()
	active := run.matches(state.update.release)
	phase := updateIdle
	if active {
		phase = run.phase
	}
	primary := components.ButtonAction{ID: hitUpdateDownload, Label: m.GeneralUpdateDownload}
	description := fmt.Sprintf(m.UpdateDialogDescriptionFmt, update.Current)
	title := fmt.Sprintf(m.UpdateDialogTitleFmt, version)
	if state.canDownloadUpdate() {
		description = fmt.Sprintf(m.UpdateDownloadDescriptionFmt, update.Current)
	}
	switch {
	case active && (phase == updateDownloading || phase == updateVerifying):
		description = fmt.Sprintf(m.UpdateBackgroundProgressFmt, update.Current, state.updateProgressStatus(run, phase))
		primary = components.ButtonAction{ID: hitUpdateCancelDownload, Label: m.UpdateCancelDownload, Variant: components.ButtonSecondary}
	case active && phase == updateReady && install:
		title = fmt.Sprintf(m.UpdateDownloadedTitleFmt, version)
		primary = components.ButtonAction{ID: hitUpdateInstall, Label: m.UpdateInstall}
		description = fmt.Sprintf(m.UpdateInstallDescriptionFmt, update.Current)
		switch state.options.Updater.Package() {
		case update.PackageDeb:
			description = fmt.Sprintf(m.UpdateDebDescriptionFmt, update.Current)
		case update.PackageRPM:
			description = fmt.Sprintf(m.UpdateRPMDescriptionFmt, update.Current)
		}
	case active && phase == updateSaved:
		title = fmt.Sprintf(m.UpdateDownloadedTitleFmt, version)
		description = fmt.Sprintf(m.UpdateDownloadedBodyFmt, run.destination)
		primary = components.ButtonAction{ID: hitUpdateReveal, Label: m.ActionReveal}
	case install:
		description = fmt.Sprintf(m.UpdateBackgroundDescriptionFmt, update.Current)
	}

	// The body is as tall as what it holds, up to the cap, so a short note does
	// not leave a gap above the buttons. The dialog narrows with the window, and
	// the notes are laid out in the width it ends up with.
	viewWidth := bodyWidth - updateNotesPadX - updateNotesPadRight
	state.measureNotes(canvas, viewWidth)
	notes.viewHeight = min(notes.contentHeight, updateNotesMaxHeight)
	boxHeight := notes.viewHeight + 2*updateNotesPadY
	whyHeight := float32(0)
	if why != "" {
		whyLines := min(wrappedLines(canvas, why, metrics.FontSizeS, bodyWidth), updateWhyLines)
		whyHeight = 12 + float32(whyLines)*updateNotesLine
	}
	showPackage := state.offerUpdatePackageChoice()
	packageHeight := float32(0)
	if showPackage {
		packageHeight = 42
	}
	height := dialogContentHeight(canvas, *ui.PageTheme(), viewport, contentWidth, description, boxHeight+whyHeight+packageHeight)
	focus := primary.ID
	if phase == updateDownloading || phase == updateVerifying {
		// Enter closes the dialog and lets the download continue; cancelling is
		// one tab away and takes a deliberate press.
		focus = hitUpdateLater
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description,
		Width: contentWidth, Height: height, Layer: dialogLayer,
		Scope: dialogScope, DismissID: hitUpdateDismiss, CloseID: hitUpdateClose, InitialFocusID: focus,
	})
	notes.box = ui.Box{}
	dialog.Body(func() {
		column := ui.Column().Fill()
		column.Children(func() {
			if showPackage {
				ui.Row().Height(32).Shrink(0).FillWidth().Items(ui.Center).Gap(8).MarginSides(0, 0, 10, 0).Children(func() {
					ui.Text(m.GeneralUpdatePackage).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18).Shrink(0)
					pkg := state.selectedUpdatePackage()
					selector := ui.Select(&pkg, updatePackageChoices[:], state.updatePackageLabel).Width(160)
					if selector.Changed() {
						next := pkg
						ui.After(func() { state.changeUpdatePackage(next) })
					}
				})
			}
			notes.box = ui.Slot().Height(boxHeight).Shrink(0)
			if why != "" {
				ui.Paragraph(why, updateWhyLines).FontSize(metrics.FontSizeS).Color(state.pal.text).
					LineHeight(updateNotesLine).MarginSides(12, 0, 0, 0)
			}
		})
		if notes.draw == nil {
			notes.draw = state.drawUpdateNotes
		}
		column.DrawOver(notes.draw)
	})
	dialog.Footer(func() {
		state.declareUpdateSourceFooter()
		if active && phase == updateSaved {
			state.dialogActionFooter(
				components.ButtonAction{ID: hitUpdateLater, Label: state.messages.LabelWindowClose, Variant: components.ButtonSecondary},
				primary,
			)
			return
		}
		state.dialogActionFooter(components.ButtonAction{ID: hitUpdateSkip, Label: m.UpdateSkip, Variant: components.ButtonDefault},
			components.ButtonAction{ID: hitUpdateLater, Label: m.UpdateLater, Variant: components.ButtonSecondary},
			primary,
		)
	})
}

// declareUpdateSourceFooter is the footer's source picker, in the bottom-left
// corner the actions leave free. It grows to take that room, so the buttons
// after it stay against the right edge.
func (state *State) declareUpdateSourceFooter() {
	m := state.messages.Tools
	row := ui.Row().Grow(1).Shrink(1).Items(ui.Center).Gap(8)
	row.Children(func() {
		ui.Text(m.GeneralUpdateSource).FontSize(metrics.FontSizeS).Color(state.pal.muted).LineHeight(18).Shrink(0)
		selector := ui.Select(&state.update.source, settingsUpdateSourceChoices[:], state.settingsUpdateSourceLabel).
			FillWidth().MaxWidth(updateSourceSelectWidth).Disabled(state.update.checking)
		if selector.Changed() {
			ui.After(state.changeUpdateSource)
		}
		if state.update.checking {
			ui.Spinner().Size(16, 16).Shrink(0)
		}
	})
}

// drawUpdateNotes paints the release notes into the box the dialog's body
// declared: the border, the scrollbar and the Markdown.
func (state *State) drawUpdateNotes(d *ui.DrawContext) {
	canvas := d.Canvas
	m := state.messages.Tools
	notes := &state.update.notes
	box := notes.box.Rect()
	canvas.RoundedBorder(box, radius.control, 1, state.pal.line, state.pal.surface)
	view := gfx.Rect{X: box.X + updateNotesPadX, Y: box.Y + updateNotesPadY, Width: box.Width - updateNotesPadX - updateNotesPadRight, Height: notes.viewHeight}
	if notes.scrolls {
		canvas.HitWithOptions(hitUpdateNotes, view, m.UpdateNotesLabel, gfx.HitOptions{Role: gfx.RoleGroup})
	}
	scroller := components.BeginMessageScroller(canvas, *d.Theme, view, notes.contentHeight, notes.scroll).
		Scrollbar(hitUpdateNotesScrollbar, m.UpdateNotesLabel, "")
	geometry := scroller.BeginContent()
	look := components.MarkdownLookFor(*d.Theme)
	look.Text, look.Muted = state.pal.muted, state.pal.faint
	look.Line, look.CodeFill, look.InlineCodeFill = state.pal.line, state.pal.terminal, state.pal.surfaceSoft
	blue := state.pal.ansi[4] // the accent is nearly white; a link has to stand out from the text
	look.Link = gfx.RGB(blue[0], blue[1], blue[2])
	look.Selection = withAlpha(state.pal.text, 0.25)
	look.Code = state.panelCodeColors
	notes.view.Paint(canvas, components.MarkdownPaint{
		Look: look, X: geometry.Content.X, Y: geometry.Content.Y, Clip: view, Links: hitUpdateNotesLinks,
	})
	geometry = scroller.EndContent()
	notes.scroll, notes.max = geometry.Offset, geometry.MaxOffset
	notes.bar = geometry
}

// scrollUpdateNotes is the wheel over the update dialog: the notes move, and
// nothing behind the dialog does.
func (state *State) scrollUpdateNotes(event gfx.ScrollEvent) gfx.EventResult {
	notes := &state.update.notes
	step := event.StepY(updateNotesLine)
	if event.Pages != 0 {
		step = event.StepYIn(1, notes.viewHeight)
	}
	before := notes.scroll
	notes.scroll = min(max(before+step, 0), notes.max)
	return gfx.EventResult{Handled: true, Repaint: notes.scroll != before}
}

// updateDialogPointer drags the release-notes thumb. MessageScroller supplies
// the geometry and offset mapping; the runtime pointer session belongs here.
func (state *State) updateDialogPointer(event gfx.PointerEvent) (gfx.EventResult, bool) {
	if state.modal != modalUpdate {
		state.update.notes.dragging = false
		return gfx.EventResult{}, false
	}
	notes := &state.update.notes
	if event.Target != hitUpdateNotesScrollbar && !notes.dragging {
		return gfx.EventResult{}, false
	}

	switch event.Kind {
	case gfx.PointerDown:
		if event.Button != gfx.PointerButtonPrimary && event.Button != gfx.PointerButtonNone {
			return gfx.EventResult{}, false
		}
		thumb := notes.bar.Thumb
		notes.grab = thumb.Height / 2
		if event.Y >= thumb.Y && event.Y < thumb.Y+thumb.Height {
			notes.grab = event.Y - thumb.Y
		}
		notes.dragging = true
		notes.scroll = notes.bar.OffsetForThumb(event.Y - notes.grab)
		return gfx.EventResult{Handled: true, Repaint: true, Focus: event.Target}, true
	case gfx.PointerMove, gfx.PointerUp:
		if !notes.dragging || event.Kind == gfx.PointerMove && !event.Captured {
			return gfx.EventResult{}, false
		}
		before := notes.scroll
		notes.scroll = notes.bar.OffsetForThumb(event.Y - notes.grab)
		if event.Kind == gfx.PointerUp {
			notes.dragging = false
		}
		return gfx.EventResult{Handled: true, Repaint: notes.scroll != before}, true
	case gfx.PointerExit:
		if !notes.dragging {
			return gfx.EventResult{}, false
		}
		notes.dragging = false
		return gfx.EventResult{Handled: true}, true
	default:
		return gfx.EventResult{}, false
	}
}

func (state *State) updateKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.modal != modalUpdate || event.Repeat && event.Key == gfx.KeyEnter {
		return gfx.EventResult{}, false
	}
	notes := &state.update.notes
	if event.Target == hitUpdateNotes || event.Target == hitUpdateNotesScrollbar {
		if offset, ok := notes.offsetForKey(event.Key); ok {
			notes.scroll = offset
			return gfx.EventResult{Handled: true, Repaint: true}, true
		}
		return gfx.EventResult{}, false
	}
	if event.Key != gfx.KeyEnter {
		return gfx.EventResult{}, false
	}
	switch event.Target {
	case hitUpdateInstall, hitUpdateDownload, hitUpdateCancelDownload, hitUpdateReveal, hitUpdateSkip, hitUpdateLater, hitSettingsUpdateDirectRetry:
		state.clickUpdateDialog(event.Target)
		return gfx.EventResult{Handled: true, Repaint: true}, true
	}
	return gfx.EventResult{}, false
}

// offsetForKey is where the keyboard moves the notes to: a line or two for the
// arrows, a screen for the page keys, the ends for Home and End.
func (notes *updateNotes) offsetForKey(key gfx.Key) (float32, bool) {
	step := 2 * updateNotesLine
	page := max(gfx.ScrollPage(notes.viewHeight), step)
	offset := notes.scroll
	switch key {
	case gfx.KeyUp:
		offset -= step
	case gfx.KeyDown:
		offset += step
	case gfx.KeyPageUp:
		offset -= page
	case gfx.KeyPageDown:
		offset += page
	case gfx.KeyHome:
		offset = 0
	case gfx.KeyEnd:
		offset = notes.max
	default:
		return offset, false
	}
	return min(max(offset, 0), notes.max), true
}
