package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

// Synthetic shell output only. Each step includes the parser, terminal state
// and drawing commands. Network latency and platform presentation are excluded.
type terminalReplay struct {
	state    *State
	session  *Session
	canvas   gfx.Canvas
	geometry terminalGeometry
	frames   [2][]byte
	resize   bool
}

func newTerminalReplay(kind string) *terminalReplay {
	s, session, _ := selectionState()
	s.termPal = darkPalette
	s.terminalFontSize = 14
	r := &terminalReplay{state: s, session: session}
	r.canvas.SetClock(func() time.Duration { return time.Second })
	r.setSize(120, 40)
	if kind == "Editor" || kind == "Monitor" {
		session.term.write([]byte("\x1b[?1049h"))
	}
	for row := 1; row <= 40; row++ {
		session.term.write(fmt.Appendf(nil, "\x1b[%d;1H%03d  \x1b[32mready\x1b[0m  worker_%02d  终端 e\u0301  CPU 4%%", row, row, row))
	}
	for i := range r.frames {
		var b strings.Builder
		switch kind {
		case "Scroll":
			fmt.Fprintf(&b, "\r\n\x1b[36mINFO\x1b[0m  worker_%d  完成  128 KiB  abcdef0123456789", i)
		case "Editor":
			fmt.Fprintf(&b, "\x1b[12;7H\x1b[Kreturn value_%d // 编辑\x1b[12;20H", i)
		case "Monitor":
			for row := 1; row <= 40; row++ {
				fmt.Fprintf(&b, "\x1b[%d;1H\x1b[%dm%03d worker_%02d\x1b[0m  %d%%\x1b[K", row, 32+i, row, row, 10+i+row)
			}
		case "Echo":
			fmt.Fprintf(&b, "\r$ echo %d", i)
		case "Resize":
			r.resize = true
		default:
			panic("unknown replay")
		}
		r.frames[i] = []byte(b.String())
	}
	return r
}

func (r *terminalReplay) setSize(cols, rows int) {
	s := r.state
	s.viewport = gfx.Size{Width: 2*termPadX + float32(cols)*s.cellWidth, Height: windowBarHeight + termPadTop + float32(rows)*s.cellHeight + termPadBottom}
	chrome, _ := s.terminalChromeForSession(r.session.ID)
	r.geometry = terminalLayoutWithChrome(s.viewport, s.cellWidth, s.cellHeight, chrome, padNormal.padding())
	r.session.term.screen.Resize(r.geometry.cols, r.geometry.rows)
}

func (r *terminalReplay) step(i int) {
	if r.resize {
		r.setSize(100+20*i, 32+8*i)
	} else {
		r.session.term.writeRemote(r.frames[i], time.Second)
	}
	r.canvas.Reset()
	r.canvas.BeginFrame()
	r.state.paintGrid(&r.canvas, r.session, r.geometry)
	r.canvas.EndFrame()
}

func TestTerminalReplay(t *testing.T) {
	for _, tc := range []struct{ kind, marker string }{{"Scroll", "worker_1 "}, {"Editor", "value_1"}, {"Monitor", "51%"}, {"Echo", "echo 1"}, {"Resize", "worker_01"}} {
		t.Run(tc.kind, func(t *testing.T) {
			r := newTerminalReplay(tc.kind)
			for i := range 4 {
				r.step(i % 2)
			}
			if r.geometry.cols != 120 || r.geometry.rows != 40 {
				t.Fatalf("unexpected replay viewport %+v", r.geometry)
			}
			var labels strings.Builder
			for _, label := range r.canvas.Texts() {
				labels.WriteString(label.Value)
			}
			if !strings.Contains(labels.String(), tc.marker) {
				t.Errorf("missing final output %q, %d labels", tc.marker, len(r.canvas.Texts()))
			}
		})
	}
}

func BenchmarkTerminalReplay(b *testing.B) {
	for _, kind := range []string{"Scroll", "Editor", "Monitor", "Echo", "Resize"} {
		b.Run(kind, func(b *testing.B) {
			r := newTerminalReplay(kind)
			r.step(0)
			r.step(1)
			b.ReportAllocs()
			i := 0
			for b.Loop() {
				r.step(i)
				i ^= 1
			}
		})
	}
}
