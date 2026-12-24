package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestTerminalMenuLocksApplicationWhenEnabled(t *testing.T) {
	state, _, _, _ := liveSession(t)
	state.appProtection = &applicationProtection{}
	session := &state.sessions[0]
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1400, Height: 1400}
	open := func() (gfx.Hit, bool) {
		state.openTerminalMenu(session)
		canvas.Reset()
		state.Paint(&canvas, size)
		return hitByLabelRole(&canvas, state.messages.AppLock.Lock, gfx.RoleMenuItem)
	}
	if _, ok := open(); ok {
		t.Fatal("terminal menu offers to lock an unprotected profile")
	}
	state.terminalMenu.open = false
	state.appProtection.record.Version = 1
	hit, ok := open()
	if !ok {
		t.Fatal("terminal menu has no lock action for a protected profile")
	}
	canvas.Reset()
	canvas.BeginEventPass(hit.ID, gfx.ClickInfo{})
	state.Paint(&canvas, size)
	canvas.EndEventPass()
	canvas.RunAfterPaint()
	if !state.appLocked() || state.terminalMenu.open {
		t.Fatalf("locked = %v, menu open = %v", state.appLocked(), state.terminalMenu.open)
	}
}
