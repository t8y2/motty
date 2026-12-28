//go:build linux

package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func TestMainWindowBorderOnLinux(t *testing.T) {
	size := gfx.Size{Width: 1000, Height: 700}
	for _, look := range []struct {
		name string
		mode appearance
		want gfx.Color
	}{
		{name: "light", mode: appearanceLight, want: lightPalette.windowStroke},
		{name: "dark", mode: appearanceDark, want: darkPalette.windowStroke},
	} {
		t.Run(look.name, func(t *testing.T) {
			state := newTestState(t, Options{})
			state.setAppearance(look.mode)

			var windowed gfx.Canvas
			state.Paint(&windowed, size)
			rects := borderRects(&windowed)
			if len(rects) != 4 {
				t.Fatalf("windowed: got %d border rects, want 4", len(rects))
			}
			for i, r := range rects {
				if r.Color != look.want {
					t.Fatalf("windowed rect[%d].Color = %+v, want %+v", i, r.Color, look.want)
				}
			}

			state.SetWindowMaximized(true)
			var maximized gfx.Canvas
			state.Paint(&maximized, size)
			if got := borderRects(&maximized); len(got) != 0 {
				t.Fatalf("maximized: got %d border rects, want 0", len(got))
			}

			state.SetWindowMaximized(false)
			state.SetWindowFullscreen(true)
			var fullscreen gfx.Canvas
			state.Paint(&fullscreen, size)
			if got := borderRects(&fullscreen); len(got) != 0 {
				t.Fatalf("fullscreen: got %d border rects, want 0", len(got))
			}

			state.SetWindowFullscreen(false)
			state.appProtection = &applicationProtection{}
			state.appProtection.locked.Store(true)
			var locked gfx.Canvas
			state.Paint(&locked, size)
			lockedRects := borderRects(&locked)
			if len(lockedRects) != 4 {
				t.Fatalf("locked windowed: got %d border rects, want 4", len(lockedRects))
			}
			for i, r := range lockedRects {
				if r.Color != look.want {
					t.Fatalf("locked rect[%d].Color = %+v, want %+v", i, r.Color, look.want)
				}
			}

			state.SetWindowMaximized(true)
			var lockedMax gfx.Canvas
			state.Paint(&lockedMax, size)
			if got := borderRects(&lockedMax); len(got) != 0 {
				t.Fatalf("locked maximized: got %d border rects, want 0", len(got))
			}
		})
	}
}

func TestDetachedWindowsBorderOnLinux(t *testing.T) {
	size := gfx.Size{Width: 800, Height: 600}
	state := newTestState(t, Options{})
	state.setAppearance(appearanceLight)

	// Detached panel window.
	panel := &detachedPanelWindow{owner: state, panel: sidePanelMonitor, module: moduleMonitorPanel}
	cfg := panel.config(800, 600, nil)
	var c1 gfx.Canvas
	panel.paint(&c1, size)
	if got := len(borderRects(&c1)); got != 4 {
		t.Fatalf("detached panel windowed: got %d border rects, want 4", got)
	}
	cfg.OnMaximize(true)
	var c2 gfx.Canvas
	panel.paint(&c2, size)
	if got := len(borderRects(&c2)); got != 0 {
		t.Fatalf("detached panel maximized: got %d border rects, want 0", got)
	}
	cfg.OnMaximize(false)
	cfg.OnFullscreen(true)
	var c3 gfx.Canvas
	panel.paint(&c3, size)
	if got := len(borderRects(&c3)); got != 0 {
		t.Fatalf("detached panel fullscreen: got %d border rects, want 0", got)
	}

	// Detached SFTP window.
	sftp := &sftpWindow{owner: state, detached: true}
	sftpCfg := sftp.detachedConfig(800, 600, nil)
	var s1 gfx.Canvas
	sftp.paintDetachedWindow(&s1, size)
	if got := len(borderRects(&s1)); got != 4 {
		t.Fatalf("detached sftp windowed: got %d border rects, want 4", got)
	}
	sftpCfg.OnMaximize(true)
	var s2 gfx.Canvas
	sftp.paintDetachedWindow(&s2, size)
	if got := len(borderRects(&s2)); got != 0 {
		t.Fatalf("detached sftp maximized: got %d border rects, want 0", got)
	}

	// Standalone file window manager (empty document state).
	manager := &fileWindowManager{}
	fileCfg := manager.config()
	var f1 gfx.Canvas
	manager.paint(&f1, size)
	if got := len(borderRects(&f1)); got != 4 {
		t.Fatalf("file manager windowed: got %d border rects, want 4", got)
	}
	fileCfg.OnFullscreen(true)
	var f2 gfx.Canvas
	manager.paint(&f2, size)
	if got := len(borderRects(&f2)); got != 0 {
		t.Fatalf("file manager fullscreen: got %d border rects, want 0", got)
	}
}
