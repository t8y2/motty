package workbench

import (
	"github.com/vivaui/viva/base"
	"github.com/vivaui/viva/field"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

// dialogRowGap is the air a dialog's form leaves under a field's control,
// between the control and the title of the row below it, and dialogCheckHeight
// is the room a checkbox row and its margins take. They are the dialog rhythm
// rather than a spacing token: every dialog shares it, so a form that sums its
// body's height can use the same numbers the rows are declared with.
const (
	dialogRowGap         = 10
	dialogCheckHeight    = 20
	dialogCheckGapAbove  = 4
	dialogCheckGapBelow  = 6
	dialogCheckRowHeight = dialogCheckHeight + dialogCheckGapAbove + dialogCheckGapBelow
)

// dialogRowHeight is the height of one labelled row of a dialog's form: the
// field's title, the space under it, the control, and the dialog's gap under the
// control.
func dialogRowHeight(theme *base.Theme) float32 {
	metrics := theme.Metrics
	return field.TitleHeight(metrics) + field.Gap(metrics) + metrics.ControlHeight + dialogRowGap
}

// dialogField is a labelled single-line field of a dialog the page declares: its
// row, its text bound to an editor the application owns, and, for a secret, whether
// the text shows.
type dialogField struct {
	row   ui.FormFieldState
	input ui.Field
	box   ui.Box
	bound bool
	shown bool
}

// dialogFieldSpec says what a dialogField shows: Description is the line under
// it, Error replaces that line and paints the field as wrong, and Invalid paints
// it as wrong with no line of its own. A Secret field has the button that shows
// its text.
type dialogFieldSpec struct {
	ID                                     gfx.ID
	Label, Description, Placeholder, Error string
	Secret, Invalid, Disabled, Multiline   bool
	Height                                 float32
	Trailing                               func()
	Anchor                                 *gfx.Rect
}

// declare declares the field over editor, the one the application reads, and
// returns the text's box.
func (f *dialogField) declare(c ui.C, state *State, editor *text.Editor, spec dialogFieldSpec) {
	if !f.bound {
		f.input.Bind(editor)
		f.bound = true
	}
	f.input.Secure = spec.Secret && !f.shown
	f.input.Invalid = spec.Invalid || spec.Error != ""
	f.input.Disabled = spec.Disabled
	f.row.For, f.row.Description, f.row.Error = spec.ID, spec.Description, spec.Error
	f.row.Invalid = spec.Invalid || spec.Error != ""
	if spec.Multiline {
		theme := c.Theme()
		metrics := theme.Metrics
		ui.Column(c).FillWidth().Height(spec.Height).Shrink(0).PadSides(0, 0, dialogRowGap, 0).Gap(metrics.GapItem / 2).Children(func() {
			ui.Text(c, spec.Label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis().LabelFor(spec.ID)
			f.box = ui.TextArea(c, &f.input, spec.Label, spec.Placeholder, ui.WithID(spec.ID)).FillWidth().Grow(1)
		})
		return
	}
	ui.FormField(c, &f.row, spec.Label).FillWidth().Height(spec.Height).Children(func() {
		declareField := func(grow bool) {
			box := ui.TextField(c, &f.input, spec.Label, spec.Placeholder, ui.WithID(spec.ID))
			if grow {
				box = box.Grow(1)
			}
			f.box = box
			if spec.Secret {
				icon, name := lucideIcons[iconEye], state.messages.ShowSecret
				if f.shown {
					icon, name = lucideIcons[iconEyeOff], state.messages.HideSecret
				}
				box.Action(icon, name)
				if box.ActionClicked() {
					f.shown = !f.shown
				}
			}
		}
		if spec.Trailing == nil {
			declareField(false)
			return
		}
		ctrlH := c.Theme().Metrics.ControlHeight
		controlRow := ui.Row(c).FillWidth().Height(ctrlH).Gap(6).Items(ui.Center).Children(func() {
			declareField(true)
			spec.Trailing()
		})
		if spec.Anchor != nil {
			controlRow.DrawOver(func(d *ui.DrawContext) {
				*spec.Anchor = d.Rect
			})
		}
	})
}

// pageFlags is the arena of values the page's checkboxes and switches are declared
// over: the application keeps the setting and the click is the central handler's, so
// the control only shows it. Each paint starts again at the first.
type pageFlags struct {
	values [256]bool
	used   int
	// stops are the checkboxes declared this paint, for the host form to keep in
	// its tab ring while they lie outside its clipped viewport.
	stops     [32]checkStop
	stopCount int
}

// checkStop is a checkbox row declared by a dialog: where its control is, once laid out.
type checkStop struct {
	id  gfx.ID
	row ui.Box
}

// flag returns a value the control is declared over, holding on.
func (state *State) pageFlag(on bool) *bool {
	flags := &state.chrome.flags
	if flags.used == len(flags.values) {
		spare := on
		return &spare
	}
	flag := &flags.values[flags.used]
	flags.used++
	*flag = on
	return flag
}

// declareDialogCheck declares a checkbox with its words inside a dialog's body, the
// given room above and below it. A press, or Space on it, is the central click
// handler's under id.
func (state *State) declareDialogCheck(c ui.C, id gfx.ID, label string, checked bool, above, below float32) ui.Box {
	row := ui.Row(c).Height(dialogCheckHeight).Items(ui.Center).MarginSides(above, 0, below, 2).Children(func() {
		ui.Checkbox(c, state.pageFlag(checked), label).Hit(id, label).Grow(1)
	})
	state.noteCheck(id, row)
	return row
}

// declareDialogCheckDisabled is declareDialogCheck dimmed and inert: it is not a tab
// stop, and its words do not toggle it or reach the click handler.
func (state *State) declareDialogCheckDisabled(c ui.C, id gfx.ID, label string, checked bool, above, below float32) ui.Box {
	return ui.Row(c).Height(dialogCheckHeight).Items(ui.Center).MarginSides(above, 0, below, 2).Children(func() {
		ui.Checkbox(c, state.pageFlag(checked), label).Hit(id, label).Disabled(true).Grow(1)
	})
}

// noteCheck records a checkbox row of this paint.
func (state *State) noteCheck(id gfx.ID, row ui.Box) {
	flags := &state.chrome.flags
	if flags.stopCount < len(flags.stops) {
		flags.stops[flags.stopCount] = checkStop{id, row}
		flags.stopCount++
	}
}

// rememberDialogChecks keeps the checkboxes this paint declared in the host form's tab
// ring, where they lie outside its clipped viewport. Call it once the page is laid out.
func (state *State) rememberDialogChecks() {
	flags := &state.chrome.flags
	for _, stop := range flags.stops[:flags.stopCount] {
		state.rememberHostControl(stop.id, stop.row.Rect())
	}
}

// declareDialogCheckHelp is declareDialogCheck with a help icon right after the label,
// which paintHelpIcon fills in.
func (state *State) declareDialogCheckHelp(c ui.C, id gfx.ID, label string, checked bool, above, below float32) (row, help ui.Box) {
	row = ui.Row(c).Height(dialogCheckHeight).Gap(8).Items(ui.Center).MarginSides(above, 0, below, 2).Children(func() {
		ui.Checkbox(c, state.pageFlag(checked), label).Hit(id, label).Shrink(0)
		help = ui.Slot(c).Size(16, 16).Shrink(0)
		ui.Spacer(c).Grow(1)
	})
	state.noteCheck(id, row)
	return row, help
}

// dialogArea is a labelled text area of a dialog the page declares: its title, and a
// page text area over an editor the application owns.
type dialogArea struct {
	input ui.Field
	bound bool
}

// secretWords names the button that shows a secret area's text and hides it
// again. The words say which secret it is, as "Show private key" does: each
// field knows what it holds. Zero words are an area whose text always shows.
type secretWords struct {
	show, hide string
}

// declare declares the area, height tall in all: the title over the rows. A
// secret one shows its text as bullets until its reveal button is pressed
// (secretReveal, as for a single-line field's), and the button stands at the end
// of the title, over the rows it shows.
func (a *dialogArea) declare(c ui.C, state *State, id gfx.ID, editor *text.Editor, label, placeholder string, height float32, secret secretWords) {
	if !a.bound {
		a.input.Bind(editor)
		a.bound = true
	}
	button := gfx.ID{}
	if secret.show != "" {
		button = revealButton(id)
	}
	revealed := false
	if !button.IsZero() {
		if index := state.reveal.index(button); index >= 0 {
			state.reveal.shown[index].seen = true
			revealed = true
		}
		if state.reveal.refocus == id {
			// The button was pressed with the pointer: the keyboard goes back to where the user was.
			state.reveal.refocus = gfx.ID{}
			c.Canvas().RequestFocus(id)
		}
	}
	a.input.Secure = secret.show != "" && !revealed
	theme := c.Theme()
	metrics := theme.Metrics
	ui.Column(c).FillWidth().Height(height).Shrink(0).Gap(metrics.GapItem / 2).Children(func() {
		title := func() {
			ui.Text(c, label).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(metrics.FontSizeM + 4).Ellipsis().LabelFor(id)
		}
		if button.IsZero() {
			title()
		} else {
			icon, hint := uint8(iconEye), secret.show
			if revealed {
				icon, hint = iconEyeOff, secret.hide
			}
			ui.Row(c).Items(ui.Center).Children(func() {
				ui.Column(c).Grow(1).Shrink(1).Children(title)
				state.declareIconButton(c, button, icon, hint, false, iconButtonQuiet).Size(24, 24)
			})
		}
		area := ui.TextArea(c, &a.input, label, placeholder, ui.WithID(id)).FillWidth().Grow(1)
		area.DrawOver(func(d *ui.DrawContext) { state.paintDialogAreaScrollbar(d, &a.input) })
	})
}

// paintDialogAreaScrollbar draws a thin bar over a multiline field so the reader
// knows where in a long text the visible rows sit. A TextArea scrolls itself
// without drawing a bar, so the dialog paints one over it.
func (state *State) paintDialogAreaScrollbar(d *ui.DrawContext, field *ui.Field) {
	layout := field.GetArea()
	if layout == nil || !layout.Painted || d.Rect.Height <= 0 {
		return
	}
	// Content is the visible box; the text's height is its rows together.
	viewport := layout.Content.Height
	if viewport <= 0 {
		viewport = d.Rect.Height
	}
	content := float32(len(layout.Rows)) * layout.LineHeight
	if layout.LineHeight <= 0 || content <= viewport+0.5 {
		return
	}
	const barWidth, inset = float32(4), float32(3)
	track := gfx.Rect{
		X:      d.Rect.X + d.Rect.Width - barWidth - inset,
		Y:      d.Rect.Y + inset,
		Width:  barWidth,
		Height: max(d.Rect.Height-2*inset, 1),
	}
	thumbHeight := max(float32(24), track.Height*viewport/content)
	if thumbHeight > track.Height {
		thumbHeight = track.Height
	}
	fraction := float32(0)
	if maxScroll := content - viewport; maxScroll > 0 {
		fraction = min(1, max(0, layout.Scroll/maxScroll))
	}
	thumb := gfx.Rect{
		X:      track.X,
		Y:      track.Y + fraction*(track.Height-thumbHeight),
		Width:  barWidth,
		Height: thumbHeight,
	}
	d.Canvas.Rounded(thumb, barWidth/2, state.pal.muted)
}
