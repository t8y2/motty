package workbench

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
)

func TestRecordingBlockBoundariesPreserveTimingAndText(t *testing.T) {
	r := terminalRecording{active: true, cols: 80, rows: 24}
	src := []byte(strings.Repeat("x", terminalRecordingMaxChunk-1) + "中")
	r.append(time.Second, terminalRecordingOutput, src)
	r.append(2*time.Second, terminalRecordingInput, []byte("a"))
	r.append(3*time.Second, terminalRecordingOutput, []byte("b"))
	want := string(src) + "b"
	clear(src)
	got, err := decodeRecordingFile(encodeAsciicast(&r, "test"))
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	found := false
	for _, e := range got.events {
		if e.direction == terminalRecordingInput {
			found = e.at == 2*time.Second && string(e.data) == "a"
		} else {
			output.Write(e.data)
		}
	}
	if !found || output.String() != want || got.events[len(got.events)-1].at != 3*time.Second {
		t.Fatal("export lost a character, direction or event time")
	}
}

func BenchmarkRecordingKeystrokes(b *testing.B) {
	b.ReportAllocs()
	for b.Loop() {
		var r terminalRecording
		r.start(0)
		for i := range terminalRecordingMaxEvents {
			r.append(time.Duration(i), terminalRecordingInput, []byte("a"))
		}
	}
}

func TestMermaidPruneAndCloseReleaseRemovedPictures(t *testing.T) {
	d := &mermaidDiagram{key: "old", bitmap: gfx.Bitmap{Pix: make([]byte, 64), Stride: 16, Height: 4}}
	m := &mermaidDiagrams{count: 1, shown: []*mermaidDiagram{nil, d}, sources: []string{"a", "b"}, diagrams: map[string]*mermaidDiagram{"old": d}, bytes: 64}
	m.prune()
	if m.bytes != 0 || m.shown[:2][1] != nil || m.sources[:2][1] != "" {
		t.Fatal("a deleted slot kept its picture or document")
	}
	m.show(0, d, "c")
	m.close()
	if cap(m.shown) != 0 || cap(m.sources) != 0 {
		t.Fatal("closed preview kept a slot backing array")
	}
}

func TestBackgroundBlurUsesNewestRequest(t *testing.T) {
	s := newTestState(t, Options{})
	s.bg.pix = bytes.Repeat([]byte{20, 75, 120, 255}, 800*500)
	s.bg.width, s.bg.height = 800, 500
	s.bg.serial++
	for _, sigma := range []float32{1, 8, 15, 20} {
		s.bg.blur.Value = sigma
		s.reblurBackground(s.bg.serial)
	}
	waitFor(t, s, func() bool { return !s.backgroundBlurring })
	if len(s.bg.blurredBitmap.Pix) == 0 {
		t.Fatal("the last blur request was lost")
	}
	s.reblurBackground(s.bg.serial)
	s.bg.blur.Value = 0
	s.reblurBackground(s.bg.serial)
	waitFor(t, s, func() bool { return !s.backgroundBlurring })
	if s.bg.blurredBitmap.Pix != nil {
		t.Fatal("old blur appeared after switching off")
	}
}
