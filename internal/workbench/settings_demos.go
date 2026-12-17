package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// A setting whose effect shows only at some moment, such as a right click or
// a dropped connection, has a small ▶ beside its name in place of a
// description. Pressing it opens a panel over the rows under it with a moment
// of Motty playing what the setting does with the value it has now, on a
// loop, and one line saying it. One panel is open at a time. A press
// elsewhere or Escape closes it; a press on the row itself, its control
// included, keeps it, so flipping the switch plays the new value beside the
// old one's memory. The pointer over the scene holds it still, and with
// animations off the scene shows its last frame only.

var settingsDemoHits = tree.Feature("settings-demo")

var (
	hitSettingsDemos       = tree.Sub(settingsDemoHits, tree.Name("open")) // + settingsDemo
	hitSettingsDemoScene   = tree.ID(settingsDemoHits, "scene")
	hitSettingsDemoDismiss = tree.ID(settingsDemoHits, "dismiss")
)

// settingsDemo names a row's demo.
type settingsDemo uint8

const (
	settingsDemoNone settingsDemo = iota
	settingsDemoOutputAlerts
	settingsDemoLigatures
	settingsDemoClickMove
	settingsDemoRightPaste
	settingsDemoLinkClick
	settingsDemoCopyOnSelect
	settingsDemoClipboard
	settingsDemoPasteConfirm
	settingsDemoPasteImage
	settingsDemoCompletion
	settingsDemoTabCycle
	settingsDemoPasswordHint
	settingsDemoShare
	settingsDemoFollow
	settingsDemoTerminalFollow
	settingsDemoCloseOnEnd
	settingsDemoRestore
	settingsDemoReconnect
)

const (
	settingsDemoWidth  = float32(280)
	settingsDemoHeight = float32(112)
	settingsDemoLoop   = 4 * time.Second
	// settingsDemoStill is the moment shown with animations off: every step
	// of the scene has happened and nothing has begun to fade out.
	settingsDemoStill = float32(0.9)
	// settingsDemoKeep is how soon after the press that closed a panel the
	// press must reach the panel's row to keep it: Escape has no press of its
	// own, and the reader's next one is not the same press.
	settingsDemoKeep = 500 * time.Millisecond
)

// settingsDemoUI is the demo panel that is open and where its loop is: the
// time it has played, and the paint it last played at, which the pointer
// over the scene holds it still from.
type settingsDemoUI struct {
	open    settingsDemo
	started bool
	elapsed time.Duration
	last    time.Duration
	// closing is the demo a press outside its panel just closed. The press
	// goes on to what lies under it, and when that is the demo's own row, its
	// switch say, the panel comes back to play the new value.
	closing   settingsDemo
	closingAt time.Duration
}

// settingsDemoButton declares the ▶ beside a row's name. Its hit is
// settingsDemoHit's.
func (page *settingsPage) settingsDemoButton(demo settingsDemo) ui.Box {
	state := page.state
	pal := state.pal
	view := &state.settings.demo
	id := hitSettingsDemos.At(int(demo))
	canvas := page.canvas()
	if canvas != nil && canvas.Clicked(id) {
		switch {
		case view.open == demo:
			state.closeSettingsDemo()
		case view.closing == demo:
			// The press closed the panel on its way here: the ▶ toggles it
			// shut, and its own row does not bring it back.
			view.closing = settingsDemoNone
		default:
			state.openSettingsDemo(demo)
		}
	}
	open := view.open == demo
	hovered := canvas != nil && canvas.Hovered() == id
	ringed := canvas != nil && canvas.FocusVisible() == id
	button := ui.Slot().Size(18, 18).Shrink(0).MarginSides(0, 0, 0, 6)
	button.Draw(func(d *ui.DrawContext) {
		r := d.Rect
		border, ink, fill := pal.line, pal.muted, pal.surface
		if open || hovered {
			border, ink, fill = pal.accent, pal.accent, pal.accentSoft
		}
		d.Canvas.RoundedBorder(r, 9, 1, border, fill)
		if ringed {
			d.Canvas.RoundedOutline(gfx.Rect{X: r.X - 2, Y: r.Y - 2, Width: r.Width + 4, Height: r.Height + 4}, 11, 2, pal.focus)
		}
		mark := gfx.NewPath(8, 9, gfx.MoveTo(0, 0), gfx.LineTo(8, 4.5), gfx.LineTo(0, 9), gfx.ClosePath())
		d.Canvas.DrawPath(mark, gfx.Rect{X: r.X + 6, Y: r.Y + 4.5, Width: 8, Height: 9}, gfx.PathStyle{Fill: ink})
	})
	return button
}

// settingsDemoHit makes the ▶ a button. The hit is the page's, painted once
// the page is laid out, and after the words that label the row's control, so
// it lies over them.
func (page *settingsPage) settingsDemoHit(demo settingsDemo, label string, button ui.Box) {
	page.hitOn(button, hitSettingsDemos.At(int(demo)), label+" · "+page.state.messages.SettingsDemos.Show, gfx.HitOptions{
		Role: gfx.RoleButton, Expandable: true, Expanded: page.state.settings.demo.open == demo, Cursor: gfx.PointerCursorHand,
	})
}

// settingsDemoPanel declares the open demo's panel under its row. The row is
// the panel's anchor and a press on it goes through to it.
func (page *settingsPage) settingsDemoPanel(demo settingsDemo, row ui.Box) {
	state := page.state
	if state.settings.demo.open != demo {
		return
	}
	shown := true
	spec := ui.PopoverSpec{
		Align: ui.Start, AlignOffset: 12, Offset: 2, Width: settingsDemoWidth + 16, Padding: 8,
		DismissID: hitSettingsDemoDismiss, KeepOpenOnAnchor: true, Instant: state.animationsOff,
	}
	if ui.Popover(row, &shown, spec, func() { state.declareSettingsDemo(demo) }) {
		// A press goes on to what lies under it, in the next pass; Escape
		// has none, and the next press is then the reader's own.
		state.closeSettingsDemo()
		state.settings.demo.closing = demo
		if canvas := page.canvas(); canvas != nil {
			state.settings.demo.closingAt = canvas.Now()
		}
	}
}

// keepSettingsDemo opens the panel again when the press that closed it went
// on to a control of the demo's own row. It runs once the page is laid out
// and painted, when that control's place is known.
func (state *State) keepSettingsDemo(canvas *gfx.Canvas, page *settingsPage) {
	view := &state.settings.demo
	if view.closing == settingsDemoNone {
		return
	}
	id, ok := canvas.ClickTarget()
	if !ok || id == hitSettingsDemoDismiss {
		return // the paint of the press that closed it, or one with no press
	}
	demo := view.closing
	view.closing = settingsDemoNone
	if canvas.Now()-view.closingAt > settingsDemoKeep || !page.demoRow.Valid() {
		return
	}
	hit, found := canvas.HitBounds(id)
	row := page.demoRow.Rect()
	if found && hit.X >= row.X && hit.X+hit.Width <= row.X+row.Width+0.5 && hit.Y >= row.Y && hit.Y+hit.Height <= row.Y+row.Height+0.5 {
		state.openSettingsDemo(demo)
		canvas.RequestFrame()
	}
}

func (state *State) openSettingsDemo(demo settingsDemo) {
	state.settings.demo = settingsDemoUI{open: demo}
}

func (state *State) closeSettingsDemo() {
	state.settings.demo = settingsDemoUI{}
}

// declareSettingsDemo declares the panel's body: the scene and its caption.
func (state *State) declareSettingsDemo(demo settingsDemo) {
	caption := state.settingsDemoCaption(demo)
	ui.Column().Width(settingsDemoWidth).Gap(7).Children(func() {
		ui.Slot().Size(settingsDemoWidth, settingsDemoHeight).Shrink(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.HitWithOptions(hitSettingsDemoScene, d.Rect, caption, gfx.HitOptions{Role: gfx.RoleGroup, SkipFocus: true})
			scene := newDemoScene(state, d.Canvas, d.Rect, state.settingsDemoTime(d.Canvas))
			d.Canvas.ClipRounded(d.Rect, 8)
			state.paintSettingsDemo(demo, &scene)
			d.Canvas.Unclip()
		})
		ui.Paragraph(caption, 0).FontSize(metrics.FontSizeS).Color(state.pal.text).LineHeight(16).MarginSides(0, 4, 1, 4)
	})
}

// settingsDemoTime is how far into its loop the demo is, from 0 to 1. The
// pointer over the scene holds it where it is; with animations off it is the
// still moment.
func (state *State) settingsDemoTime(canvas *gfx.Canvas) float32 {
	if state.animationsOff || canvas.ReduceMotion() {
		return settingsDemoStill
	}
	view := &state.settings.demo
	now := canvas.Now()
	if view.started && canvas.Hovered() != hitSettingsDemoScene {
		view.elapsed += now - view.last
	}
	view.started, view.last = true, now
	canvas.RequestFrameIn(time.Second / 30)
	return float32(view.elapsed%settingsDemoLoop) / float32(settingsDemoLoop)
}

// settingsDemoFor is the demo of a row, by the row's name.
func (state *State) settingsDemoFor(label string) settingsDemo {
	m := state.messages
	switch label {
	case "":
		return settingsDemoNone
	case m.SettingsOutputAlerts:
		return settingsDemoOutputAlerts
	case m.SettingsTerminalLigatures:
		return settingsDemoLigatures
	case m.Tools.InputClickRow:
		return settingsDemoClickMove
	case m.Tools.RightClickPasteRow:
		return settingsDemoRightPaste
	case m.Tools.LinkPlainClickRow:
		return settingsDemoLinkClick
	case m.Tools.CopyOnSelectRow:
		return settingsDemoCopyOnSelect
	case m.SettingsTerminalClipboard:
		return settingsDemoClipboard
	case m.Tools.PasteConfirmRow:
		return settingsDemoPasteConfirm
	case m.Tools.PasteImageRow:
		return settingsDemoPasteImage
	case m.History.SuggestRow:
		return settingsDemoCompletion
	case m.Completion.TabCycleRow:
		return settingsDemoTabCycle
	case m.Tools.PasswordHintRow:
		return settingsDemoPasswordHint
	case m.SettingsShare:
		return settingsDemoShare
	case m.Tools.FilesFollow:
		return settingsDemoFollow
	case m.Tools.FilesTerminalFollow:
		return settingsDemoTerminalFollow
	case m.SettingsCloseOnEnd:
		return settingsDemoCloseOnEnd
	case m.SettingsRestore:
		return settingsDemoRestore
	case m.SettingsConnectionReconnect:
		return settingsDemoReconnect
	}
	return settingsDemoNone
}
