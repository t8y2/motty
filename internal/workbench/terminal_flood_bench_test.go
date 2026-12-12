//go:build darwin || windows || linux

package workbench

import (
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

// What a shell flooding the terminal costs, as `cat` of a large file or a build
// log does. A frame's worth of output is parsed and the window painted; the
// numbers say how many megabytes a second the window thread can take in and
// what the steady frame costs while it does.
const floodFrameBytes = 64 << 10

type floodBench struct {
	state   *State
	session *Session
	shell   *floodShell
	driver  *app.Driver
	inval   *app.Invalidator
}

func newFloodBench(b *testing.B) *floodBench {
	b.Helper()
	state, _, _, inner := liveSession(b)
	session := &state.sessions[0]
	shell := newFloodShell(inner)
	session.term.shell = shell
	b.Cleanup(func() { shell.Close() })
	state.Resize(gfx.Size{Width: 1400, Height: 900})
	var invalidator app.Invalidator
	state.options.Invalidate = invalidator.Invalidate
	var canvas gfx.Canvas
	driver, err := app.NewDriver(app.Config{
		Title: "flood", Width: 1400, Height: 900, Tree: Tree(),
		Invalidator: &invalidator,
		OnWake:      state.Wake,
		Paint:       state.Paint, OnPointer: state.Pointer, OnKey: state.Key,
		OnShortcut: state.Shortcut, OnResize: state.Resize,
	}, &canvas)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { driver.Close() })
	return &floodBench{state: state, session: session, shell: shell, driver: driver, inval: &invalidator}
}

// Parsing alone: the cost of taking a frame's output into the screen, with the
// pump's time budget out of the way.
func BenchmarkTerminalFloodParse(b *testing.B) {
	bench := newFloodBench(b)
	chunk := floodChunk(floodFrameBytes)
	b.SetBytes(int64(len(chunk)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !bench.shell.say(chunk) {
			b.Fatal("the flood stopped")
		}
		bench.state.pumpFor(bench.session, time.Hour)
	}
}

// A whole frame: the output that arrived wakes the window, which parses it and
// paints once, as a window does on its next loop turn.
func BenchmarkTerminalFloodFrame(b *testing.B) {
	bench := newFloodBench(b)
	chunk := floodChunk(floodFrameBytes)
	b.SetBytes(int64(len(chunk)))
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if !bench.shell.say(chunk) {
			b.Fatal("the flood stopped")
		}
		bench.inval.Invalidate()
		if err := bench.driver.Pump(); err != nil {
			b.Fatal(err)
		}
	}
}
