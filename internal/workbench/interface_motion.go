package workbench

import (
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/ui"
)

// IDs name the session, tab or transfer. Keep scalar transitions independent
// of its layout glide, hover and keyboard focus.
const (
	tabFillSlot uint8 = 81 + iota
	paneTitleSlot
	findEnterSlot
	dockEnterSlot
	transferProgressSlot
)

func interfaceMotion(c *gfx.Canvas, d time.Duration) gfx.Motion {
	if !c.WindowActive() || c.ReduceMotion() {
		return gfx.Motion{}
	}
	return gfx.Motion{Duration: d, Easing: gfx.EaseOut}
}

// Selection, label and border switch immediately. Only the wash interpolates.
func tabBase(pal *palette, id gfx.ID, active, hovered bool) gfx.Color {
	c := ui.Canvas()
	rest := pal.tab
	if hovered {
		rest = pal.tabHover
	}
	target := float32(0)
	if active {
		target = 1
	}
	t := c.Animate(id, tabFillSlot, target, interfaceMotion(c, 105*time.Millisecond))
	// Keep the selected tab unmistakable even in the first frame.
	if active {
		t = 0.6 + 0.4*t
	} else {
		t *= 0.4
	}
	return rest.Mix(pal.tabActive, t)
}

func paneTitleColor(session *Session, pal *palette, active bool) gfx.Color {
	c := ui.Canvas()
	target := float32(0)
	motion := interfaceMotion(c, 90*time.Millisecond)
	if active {
		target = 1
		motion = gfx.Motion{}
	}
	return pal.muted.Mix(pal.text, c.Animate(hitPaneBarCloseList.At(int(session.ID)), paneTitleSlot, target, motion))
}

// The dock plan (and thus the PTY) already has its final size. Move the
// panel inside that fixed clip. Never replay an old conversation on exit.
func (state *State) dockPanelBody(panel sidePanel, b gfx.Rect) ui.Box {
	c := ui.Canvas()
	d := interfaceMotion(c, 155*time.Millisecond).Duration
	if !c.Pressed().IsZero() {
		d = 0
	}
	progress, _ := c.PlayOnce(panelDockHandles[panel], dockEnterSlot, true, d)
	p := gfx.EaseOut.At(progress)
	delta := 10 * (1 - p)
	var x, y float32
	switch state.panelDrawerSide(panel) {
	case ui.DrawerLeft:
		x = -delta
	case ui.DrawerRight:
		x = delta
	default:
		y = delta
	}
	var body ui.Box
	ui.Stack().Absolute().Left(b.X).Top(b.Y).Size(b.Width, b.Height).Clip().Children(func() {
		body = ui.Column().Absolute().Left(x).Top(y).Size(b.Width, b.Height).Opacity(0.8 + 0.2*p)
	})
	return body
}

type transferMotion struct {
	seen    bool
	changed time.Duration
	target  float32
}

func (m *transferMotion) value(c *gfx.Canvas, id gfx.ID, fraction float32, running bool) float32 {
	now := c.Now()
	motion := interfaceMotion(c, 100*time.Millisecond)
	// When the next sample arrives before the previous interpolation
	// can settle, follow the actual measurement. A retry or a changed
	// denominator must never leave the bar ahead of the bytes received.
	if m.target != fraction || !m.seen {
		if m.seen && (fraction < m.target || now-m.changed < motion.Duration) {
			motion = gfx.Motion{}
		}
		m.target, m.changed, m.seen = fraction, now, true
	}
	if !running || fraction <= 0 || fraction >= 1 {
		motion = gfx.Motion{}
	}
	return c.Animate(id, transferProgressSlot, fraction, motion)
}
