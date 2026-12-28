package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// A setting whose effect shows only at some moment, such as a right click or
// a dropped connection, has a small ▶ beside its name in place of a
// description. Pressing it, or resting the mouse on it for half a second,
// opens a panel over the rows under it with a moment of Motty playing what
// the setting does with the value it has now, on a loop, and one line saying
// it. One panel is open at a time. Escape or a press on empty space closes
// it. The row's controls keep it open so flipping a switch plays the new
// value. A hover preview closes shortly after leaving the controls and
// panel, unless a press on its ▶ has pinned it.
// The pointer over the scene holds it still, and with animations off the
// scene shows its last frame only.

var settingsDemoHits = tree.Feature("settings-demo")

var (
	hitSettingsDemos     = tree.Sub(settingsDemoHits, tree.Name("open")) // + settingsDemo
	hitSettingsDemoScene = tree.ID(settingsDemoHits, "scene")
)

// settingsDemo names a row's demo.
type settingsDemo uint8

const (
	settingsDemoNone settingsDemo = iota
	settingsDemoOutputAlerts
	settingsDemoLigatures
	settingsDemoClickMove
	settingsDemoRightPaste
	settingsDemoMiddlePaste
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
	// settingsDemoHoverOpen is how long the mouse rests on a ▶ before its
	// demo opens, so a pointer passing over it opens nothing.
	settingsDemoHoverOpen = 500 * time.Millisecond
	// settingsDemoHoverClose is how long a demo the mouse opened stays after
	// the pointer leaves the controls and panel, to allow crossing the gap.
	settingsDemoHoverClose = 200 * time.Millisecond
)

// The ▶'s mark, made once.
var settingsDemoMark = gfx.NewPath(8, 9, gfx.MoveTo(0, 0), gfx.LineTo(8, 4.5), gfx.LineTo(0, 9), gfx.ClosePath())

// settingsDemoUI is the demo panel that is open and where its loop is: the
// time it has played, and the paint it last played at, which the pointer
// over the scene holds it still from. row and panel are where the open
// demo's row and panel were laid out, for the press that closes it.
type settingsDemoUI struct {
	open settingsDemo
	// hover says the mouse opened it by resting on its ▶, so the pointer
	// leaving its controls and panel closes it.
	hover   bool
	started bool
	paused  bool
	elapsed time.Duration
	last    time.Duration
	row     gfx.Rect
	panel   gfx.Rect
	// focus is the control the keyboard was on when the demo opened from
	// somewhere other than its row, until the keyboard moves.
	focus gfx.ID
}

// settingsDemoHover is where the mouse is for the ▶s: the ▶ it is resting on
// and when that demo opens, when a demo the mouse opened closes, and the ▶
// that opens nothing by hover until the pointer has left it: the one last
// pressed, the one whose demo just closed, or the one a key was pressed on.
type settingsDemoHover struct {
	pending settingsDemo
	due     time.Duration
	leave   time.Duration
	at      gfx.Point
	// present is the pointer being over the window; mouse is its last event
	// coming from a mouse, not a touch or a drag.
	present, mouse bool
	held           gfx.ID
}

// settingsDemoButton declares the ▶ beside a row's name, a button of its
// own in the row's place in the Tab order.
func (page *settingsPage) settingsDemoButton(demo settingsDemo, label string) {
	state := page.state
	pal := state.pal
	view := &state.settings.demo
	open := view.open == demo
	id := hitSettingsDemos.At(int(demo))
	options := gfx.HitOptions{Role: gfx.RoleButton, Expandable: true, Expanded: open, Cursor: gfx.PointerCursorHand}
	if open {
		options.Description = state.settingsDemoCaption(demo)
	}
	button := ui.Slot().Size(18, 18).Shrink(0).MarginSides(0, 0, 0, 6).
		HitWith(id, state.messages.SettingsDemos.Show+" ("+label+")", options)
	button.Draw(func(d *ui.DrawContext) {
		r := d.Rect
		border, ink, fill := pal.line, pal.muted, pal.surface
		if open || d.State.Hovered {
			border, ink, fill = pal.accent, pal.accent, pal.accentSoft
		}
		d.Canvas.RoundedBorder(r, 9, 1, border, fill)
		if d.State.FocusVisible {
			d.Canvas.RoundedOutline(gfx.Rect{X: r.X - 2, Y: r.Y - 2, Width: r.Width + 4, Height: r.Height + 4}, 11, 2, pal.focus)
		}
		d.Canvas.DrawPath(settingsDemoMark, gfx.Rect{X: r.X + 6, Y: r.Y + 4.5, Width: 8, Height: 9}, gfx.PathStyle{Fill: ink})
	})
	// No tooltip: the ▶ is a play mark and resting on it plays the demo.
	if button.Clicked() {
		state.settings.demoHover.held = id
		switch {
		case open && view.hover:
			view.hover = false
		case open:
			state.closeSettingsDemo()
		default:
			state.openSettingsDemo(demo)
		}
	}
}

// settingsDemoPanel declares the open demo's panel under its row. It is a
// panel without a dismiss target of its own: a press outside it and its controls
// closes it (settingsDemoPointer), so a press on the row's control reaches
// that control and the panel plays the new value; Escape closes it
// (settingsDemoKey).
func (page *settingsPage) settingsDemoPanel(demo settingsDemo, row ui.Box) {
	state := page.state
	if state.settings.demo.open != demo {
		return
	}
	page.demoRow = row
	shown := true
	spec := ui.PopoverSpec{
		Align: ui.Start, AlignOffset: 12, Offset: 2, Width: settingsDemoWidth + 16, Padding: 8,
		NoDismiss: true, KeepOpenOnAnchor: true, Instant: state.animationsOff,
	}
	ui.Popover(row, &shown, spec, func() { page.demoBody = state.declareSettingsDemo(demo) })
}

// settingsDemoPlaced notes where the open demo's row and panel were laid
// out, and closes the panel once its row has left the page's view (a wheel
// or the page keys moved it away) or the keyboard has moved to a control
// outside the row, which the panel may lie over.
func (state *State) settingsDemoPlaced(canvas *gfx.Canvas, page *settingsPage) {
	view := &state.settings.demo
	if view.open == settingsDemoNone {
		return
	}
	if !page.demoRow.Valid() {
		state.closeSettingsDemo()
		return
	}
	view.row = demoClip(page.demoRow.Rect(), page.scroll.Rect())
	// The panel is its body and the padding around it, as laid out.
	if page.demoBody.Valid() {
		body := page.demoBody.Rect()
		view.panel = gfx.Rect{X: body.X - 9, Y: body.Y - 9, Width: body.Width + 18, Height: body.Height + 18}
	}
	// A search result's row is measured in this paint and shown in the next.
	if page.anchored || state.settings.jump != "" {
		return
	}
	if area := page.scroll.Rect(); view.row.Y+view.row.Height <= area.Y || view.row.Y >= area.Y+area.Height {
		state.closeSettingsDemo()
		canvas.RequestFrame()
		return
	}
	// The keyboard leaving the row closes it; where it was when the demo
	// opened, the search box say, is not a move.
	if focused := canvas.FocusVisible(); !focused.IsZero() && focused != view.focus {
		view.focus = gfx.ID{}
		if bounds, ok := canvas.HitBounds(focused); ok && !demoInside(bounds, view.row) {
			state.closeSettingsDemo()
			canvas.RequestFrame()
		}
	}
}

// containsPointer keeps the whole panel, including its caption and padding,
// interactive. In the anchor row only actual controls count. The viewport
// receives presses on empty space, including the gap before the switch.
func (view *settingsDemoUI) containsPointer(at gfx.Point, target gfx.ID) bool {
	point := gfx.Rect{X: at.X, Y: at.Y}
	return demoInside(point, view.panel) ||
		(!target.IsZero() && target != hitSettingsViewport && demoInside(point, view.row))
}

// settingsDemoPointer tracks the pointer for hover timers and dismisses the
// demo on an outside press. Request a paint without consuming the press.
func (state *State) settingsDemoPointer(event gfx.PointerEvent) bool {
	hover := &state.settings.demoHover
	switch event.Kind {
	case gfx.PointerMove, gfx.PointerDown:
		hover.at, hover.present = gfx.Point{X: event.X, Y: event.Y}, true
		// A pen hovers as a mouse does; a finger hovers only while it touches.
		hover.mouse = event.Device != gfx.PointerTouch && !event.Captured
	case gfx.PointerExit:
		hover.present = false
	}
	view := &state.settings.demo
	if event.Kind != gfx.PointerDown {
		return view.hover || hover.pending != settingsDemoNone || event.Target.Scope() == hitSettingsDemos
	}
	if view.open == settingsDemoNone || view.containsPointer(hover.at, event.Target) {
		return false
	}
	state.closeSettingsDemo()
	return true
}

// settingsDemoHovered opens the demo of the ▶ the mouse has rested on for
// settingsDemoHoverOpen, and closes a demo the mouse opened once the pointer
// has been off its controls and panel for settingsDemoHoverClose. A demo opened
// by a press, the keyboard or search is not replaced by hovering another ▶.
// It runs after the page is laid out, on the clock the scenes play on.
func (state *State) settingsDemoHovered(canvas *gfx.Canvas) {
	hover := &state.settings.demoHover
	view := &state.settings.demo
	if !canvas.HasClock() {
		hover.pending = settingsDemoNone
		return
	}
	now := canvas.Now()
	hovered := canvas.Hovered()
	if hovered != hover.held {
		hover.held = gfx.ID{}
	}
	demo := settingsDemoNone
	if hover.mouse && hover.present && hovered.Scope() == hitSettingsDemos && hovered != hover.held &&
		canvas.Pressed().IsZero() && canvas.WindowActive() {
		demo = settingsDemo(item(hovered))
	}
	// A ▶ the page scrolled under a still pointer was not rested on: it waits
	// for the pointer to move, and one already counting goes on counting.
	if canvas.HoverFromLayout() && demo != hover.pending {
		demo = settingsDemoNone
	}
	switch {
	case demo == settingsDemoNone || demo == view.open || (view.open != settingsDemoNone && !view.hover):
		hover.pending = settingsDemoNone
	case hover.pending != demo:
		hover.pending, hover.due = demo, now+settingsDemoHoverOpen
		canvas.RequestFrameIn(settingsDemoHoverOpen)
	case now >= hover.due:
		hover.pending, hover.leave = settingsDemoNone, 0
		state.openSettingsDemo(demo)
		view.hover = true
		// The keyboard stays where it was, outside the row maybe; only moving
		// it from there closes the demo.
		view.focus = canvas.FocusVisible()
		canvas.RequestFrame()
		return
	default:
		canvas.RequestFrameIn(hover.due - now)
	}
	if !view.hover {
		hover.leave = 0
		return
	}
	if demo == view.open || (hover.present && view.containsPointer(hover.at, hovered)) {
		hover.leave = 0
		return
	}
	if hover.leave == 0 {
		hover.leave = now + settingsDemoHoverClose
	}
	if now >= hover.leave {
		// The pointer may be resting on another ▶ by now: its hover goes on.
		pending, due := hover.pending, hover.due
		state.closeSettingsDemo()
		hover.pending, hover.due = pending, due
		canvas.RequestFrame()
		return
	}
	canvas.RequestFrameIn(hover.leave - now)
}

// settingsDemoKey closes the open demo on Escape.
func (state *State) settingsDemoKey(event gfx.KeyEvent) (gfx.EventResult, bool) {
	if state.settings.demo.open == settingsDemoNone || event.Release || event.Key != gfx.KeyEscape {
		return gfx.EventResult{}, false
	}
	state.closeSettingsDemo()
	return gfx.EventResult{Handled: true, Repaint: true}, true
}

// demoClip is the part of rect inside area.
func demoClip(rect, area gfx.Rect) gfx.Rect {
	x, y := max(rect.X, area.X), max(rect.Y, area.Y)
	right, bottom := min(rect.X+rect.Width, area.X+area.Width), min(rect.Y+rect.Height, area.Y+area.Height)
	if right <= x || bottom <= y {
		return gfx.Rect{}
	}
	return gfx.Rect{X: x, Y: y, Width: right - x, Height: bottom - y}
}

// demoInside reports whether rect lies within area.
func demoInside(rect, area gfx.Rect) bool {
	return area.Width > 0 && rect.X >= area.X && rect.Y >= area.Y &&
		rect.X+rect.Width <= area.X+area.Width+0.5 && rect.Y+rect.Height <= area.Y+area.Height+0.5
}

func (state *State) openSettingsDemo(demo settingsDemo) {
	state.settings.demo = settingsDemoUI{open: demo}
}

// closeSettingsDemo closes the open demo. A hover that has not opened its
// demo yet ends too, and the closed demo's ▶ opens nothing by hover until the
// pointer leaves it, so Escape or another page is not undone by a timer.
func (state *State) closeSettingsDemo() {
	hover := &state.settings.demoHover
	// A key press may have held the ▶ under the pointer already.
	if open := state.settings.demo.open; open != settingsDemoNone && hover.held.IsZero() {
		hover.held = hitSettingsDemos.At(int(open))
	}
	hover.pending, hover.leave = settingsDemoNone, 0
	state.settings.demo = settingsDemoUI{}
}

// cancelSettingsDemoHover ends a hover that has not opened its demo yet, on a
// key press: the key belongs to what the keyboard is on, not to the ▶ under
// the pointer.
func (state *State) cancelSettingsDemoHover() {
	hover := &state.settings.demoHover
	if hover.pending != settingsDemoNone {
		hover.held = hitSettingsDemos.At(int(hover.pending))
		hover.pending = settingsDemoNone
	}
}

// declareSettingsDemo declares the panel's body, the scene and its caption,
// and returns it. The scene is a status that says the caption again when the
// value changes.
func (state *State) declareSettingsDemo(demo settingsDemo) ui.Box {
	caption := state.settingsDemoCaption(demo)
	return ui.Column().Width(settingsDemoWidth).Gap(7).Children(func() {
		ui.Slot().Size(settingsDemoWidth, settingsDemoHeight).Shrink(0).Draw(func(d *ui.DrawContext) {
			d.Canvas.HitWithOptions(hitSettingsDemoScene, d.Rect, caption, gfx.HitOptions{Role: gfx.RoleStatus, Live: gfx.LivePolite, SkipFocus: true})
			scene := newDemoScene(state, d.Canvas, d.Rect, state.settingsDemoTime(d.Canvas))
			d.Canvas.ClipRounded(d.Rect, 8)
			state.paintSettingsDemo(demo, &scene)
			d.Canvas.Unclip()
		})
		ui.Paragraph(caption, 0).FontSize(metrics.FontSizeS).Color(state.pal.text).LineHeight(16).MarginSides(0, 4, 1, 4)
	})
}

// settingsDemoTime is how far into its loop the demo is, from 0 to 1. The
// pointer over the scene holds it where it is and asks for no frames until
// it leaves; with animations off it is the still moment.
func (state *State) settingsDemoTime(canvas *gfx.Canvas) float32 {
	// Without a clock there is no time to play; the still moment is shown.
	if state.animationsOff || canvas.ReduceMotion() || !canvas.HasClock() {
		return settingsDemoStill
	}
	view := &state.settings.demo
	now := canvas.Now()
	// The pointer over the scene, or the window going to the background,
	// holds it; the time held does not count.
	switch {
	case canvas.Hovered() == hitSettingsDemoScene || !canvas.WindowActive():
		view.paused = true
	case view.started && !view.paused:
		view.elapsed += now - view.last
		fallthrough
	default:
		view.paused = false
		canvas.RequestFrameIn(time.Second / 30)
	}
	view.started, view.last = true, now
	return float32(view.elapsed%settingsDemoLoop) / float32(settingsDemoLoop)
}

// settingsDemoFor is the demo of a search result, by its row's name: the
// search's entries are the application's own rows.
func (state *State) settingsDemoFor(label string) settingsDemo {
	m := &state.messages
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
	case m.Tools.MiddleClickPasteRow:
		return settingsDemoMiddlePaste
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
