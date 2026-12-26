package workbench

import (
	"context"
	"math"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/kvm"
)

func TestKVMWindowFramePersistsInSavedState(t *testing.T) {
	state, _, _, _ := liveSession(t)
	frame := gfx.Rect{X: 120, Y: 80, Width: 1180, Height: 760}
	state.rememberKVMWindowFrame(frame)
	saved := state.snapshot()
	if saved.ModuleWindows == nil || saved.ModuleWindows.KVMWindow == nil {
		t.Fatalf("KVM window frame not saved: %+v", saved.ModuleWindows)
	}
	got := saved.ModuleWindows.KVMWindow
	if got.X != frame.X || got.Y != frame.Y || got.Width != frame.Width || got.Height != frame.Height {
		t.Fatalf("saved KVM frame %+v, want %+v", got, frame)
	}
	state.moduleWindows.kvmFrame = gfx.Rect{}
	state.moduleWindows.hasKVMFrame = false
	state.restore(saved)
	width, height, origin := state.kvmWindowBounds()
	if width != 1180 || height != 760 || origin == nil || origin.X != 120 || origin.Y != 80 {
		t.Fatalf("restored KVM bounds = %dx%d origin=%v", width, height, origin)
	}
	state.rememberKVMWindowFrame(gfx.Rect{X: 0, Y: 0, Width: 100, Height: 100})
	if state.moduleWindows.kvmFrame != frame || !state.moduleWindows.hasKVMFrame {
		t.Fatalf("invalid frame replaced saved frame: %+v", state.moduleWindows.kvmFrame)
	}
	state.rememberKVMWindowFrame(gfx.Rect{X: float32(math.NaN()), Y: 0, Width: 900, Height: 660})
	if state.moduleWindows.kvmFrame != frame {
		t.Fatalf("NaN frame replaced saved frame: %+v", state.moduleWindows.kvmFrame)
	}
}

func TestKVMWindowOpensWithSavedFrame(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		useTestApplication(state, application)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		const id = "11111111-2222-3333-4444-555555555555"
		fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
			switch {
			case strings.Contains(cmd, "command -v"):
				return []byte("virsh"), nil
			case strings.Contains(cmd, "list --all"):
				return []byte(" - test shut off " + id), nil
			case strings.Contains(cmd, "dumpxml"):
				return []byte(`<domain><name>test</name><uuid>` + id + `</uuid><memory unit="MiB">1024</memory><vcpu>2</vcpu></domain>`), nil
			}
			return nil, kvm.ErrUnsupported
		}
		saved := gfx.Rect{X: 140, Y: 90, Width: 1100, Height: 740}
		state.rememberKVMWindowFrame(saved)
		state.openKVMWindow(s)
		if len(host.windows) == 0 {
			t.Fatal("KVM window did not open")
		}
		window := host.windows[len(host.windows)-1]
		if window.config.Width != 1100 || window.config.Height != 740 ||
			window.config.Origin == nil || window.config.Origin.X != 140 || window.config.Origin.Y != 90 {
			t.Fatalf("KVM window config = %dx%d origin=%v, want %+v", window.config.Width, window.config.Height, window.config.Origin, saved)
		}
		moved := gfx.Rect{X: 220, Y: 130, Width: 1220, Height: 800}
		window.config.OnFrameChange(moved)
		if state.moduleWindows.kvmFrame != moved || !state.moduleWindows.hasKVMFrame {
			t.Fatalf("moved frame not remembered: %+v", state.moduleWindows.kvmFrame)
		}
	})
}
