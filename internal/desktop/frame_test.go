package desktop

import (
	"bytes"
	"testing"
)

// mirror is a Presenter that keeps the picture it was given.
type mirror struct {
	width, height int
	pix           []byte
	updates       []Rect
}

func (m *mirror) Resize(width, height int) {
	m.width, m.height, m.pix = width, height, make([]byte, width*height*4)
}

func (m *mirror) Update(x, y, width, height int, pix []byte, stride int) {
	m.updates = append(m.updates, Rect{x, y, width, height})
	for row := 0; row < height; row++ {
		copy(m.pix[((y+row)*m.width+x)*4:], pix[row*stride:][:width*4])
	}
}

func TestPresentSendsOnlyWhatChangedAndEqualsTheFrame(t *testing.T) {
	frame := NewFrame(nil)
	frame.Resize(100, 80)
	var shown mirror
	if !frame.Present(&shown) || shown.width != 100 || shown.height != 80 {
		t.Fatal("the first Present must resize the presenter")
	}
	if frame.Present(&shown) {
		t.Fatal("Present reported a change when nothing changed")
	}
	shown.updates = nil
	frame.Fill(10, 10, 5, 5, 1, 2, 3)
	patch := bytes.Repeat([]byte{9, 8, 7, 0}, 6)
	frame.Update(50, 60, 3, 2, patch, 12)
	frame.Update(90, 70, 40, 40, bytes.Repeat([]byte{4, 4, 4, 0}, 1600), 160) // hangs over the corner
	frame.Copy(20, 20, 5, 5, 10, 10)
	if !frame.Present(&shown) {
		t.Fatal("no change reported")
	}
	if len(shown.updates) != 4 {
		t.Fatalf("updates = %v, want the four rectangles and nothing else", shown.updates)
	}
	if shown.updates[2] != (Rect{90, 70, 10, 10}) {
		t.Fatalf("a rectangle hanging over the edge was %v, want it clipped", shown.updates[2])
	}
	frame.mu.Lock()
	same := bytes.Equal(frame.pix, shown.pix)
	frame.mu.Unlock()
	if !same {
		t.Fatal("what the presenter holds differs from the frame")
	}
	if got := shown.pix[(22*100+22)*4:][:3]; !bytes.Equal(got, []byte{1, 2, 3}) {
		t.Fatalf("copied pixel = %v", got)
	}
}

func TestCopyHandlesOverlapInBothDirections(t *testing.T) {
	for _, shift := range []int{3, -3} {
		frame := NewFrame(nil)
		frame.Resize(20, 20)
		for row := 0; row < 20; row++ {
			frame.Fill(0, row, 20, 1, byte(row), 0, 0)
		}
		frame.Copy(0, 5+shift, 20, 10, 0, 5)
		for row := 5; row < 15; row++ {
			if got := frame.pix[((row+shift)*20)*4]; got != byte(row) {
				t.Fatalf("shift %d: row %d landed as %d", shift, row+shift, got)
			}
		}
	}
}

func TestManySmallUpdatesCollapseIntoOneBoundingRectangle(t *testing.T) {
	frame := NewFrame(nil)
	frame.Resize(200, 200)
	var shown mirror
	frame.Present(&shown)
	shown.updates = nil
	for index := range 100 {
		frame.Fill(index, index, 1, 1, 1, 1, 1)
	}
	frame.Present(&shown)
	if len(shown.updates) > maxDirty {
		t.Fatalf("%d rectangles for 100 updates", len(shown.updates))
	}
	covered := Rect{}
	for _, rect := range shown.updates {
		covered = covered.Union(rect)
	}
	if covered != (Rect{0, 0, 100, 100}) {
		t.Fatalf("covered = %v", covered)
	}
}

func TestResizeNotifiesAndKeepsNothingOfTheOldPicture(t *testing.T) {
	notified := 0
	frame := NewFrame(func() { notified++ })
	frame.Resize(10, 10)
	frame.Fill(0, 0, 10, 10, 5, 5, 5)
	frame.Resize(4, 4)
	var shown mirror
	frame.Present(&shown)
	if notified != 3 || shown.width != 4 || !bytes.Equal(shown.pix, make([]byte, 64)) {
		t.Fatalf("notified %d times, shown %dx%d, content %v", notified, shown.width, shown.height, shown.pix)
	}
}

// A view shows one region of the picture as if it were the whole of it:
// present, snapshot and size are the view's, and updates outside it are not
// shown.
func TestViewShowsOnlyItsRegionOfThePicture(t *testing.T) {
	frame := NewFrame(nil)
	frame.Resize(20, 10)
	for x := 0; x < 20; x++ {
		frame.Fill(x, 0, 1, 10, byte(x), 0, 0)
	}
	var shown mirror
	frame.Present(&shown)
	view := Rect{8, 2, 6, 4}
	frame.SetView(view)
	if w, h := frame.Size(); w != view.Width || h != view.Height || frame.View() != view {
		t.Fatalf("size %dx%d view %v", w, h, frame.View())
	}
	shown.updates = nil
	if !frame.Present(&shown) || shown.width != view.Width || shown.height != view.Height {
		t.Fatalf("presented %dx%d", shown.width, shown.height)
	}
	if len(shown.updates) != 1 || shown.updates[0] != (Rect{0, 0, view.Width, view.Height}) {
		t.Fatalf("updates = %v", shown.updates)
	}
	for row := 0; row < view.Height; row++ {
		for column := 0; column < view.Width; column++ {
			if got := shown.pix[(row*view.Width+column)*4]; got != byte(view.X+column) {
				t.Fatalf("view pixel %d,%d = %d, want %d", column, row, got, view.X+column)
			}
		}
	}
	// Updates outside the view are kept in the picture and not shown.
	frame.Fill(0, 0, 2, 2, 99, 0, 0)
	frame.Fill(9, 3, 1, 1, 77, 0, 0)
	shown.updates = nil
	if !frame.Present(&shown) {
		t.Fatal("no change reported")
	}
	if len(shown.updates) != 1 || shown.updates[0] != (Rect{1, 1, 1, 1}) {
		t.Fatalf("updates = %v, want only the part inside the view", shown.updates)
	}
	if got := shown.pix[(1*view.Width+1)*4]; got != 77 {
		t.Fatalf("view pixel = %d, want 77", got)
	}
	pix, width, height := frame.Snapshot(nil)
	if width != view.Width || height != view.Height || len(pix) != view.Width*view.Height*4 || pix[(1*view.Width+1)*4] != 77 {
		t.Fatalf("snapshot = %dx%d %v", width, height, pix[:4])
	}
	// A picture that grows keeps the view; one that no longer holds it forgets it.
	frame.Resize(30, 10)
	if frame.View() != view {
		t.Fatalf("view after growing = %v", frame.View())
	}
	frame.Resize(4, 4)
	if w, h := frame.Size(); w != 4 || h != 4 || frame.View() != (Rect{0, 0, 4, 4}) {
		t.Fatalf("view after shrinking = %v, size %dx%d", frame.View(), w, h)
	}
}

func BenchmarkFrameUpdateAndPresent(b *testing.B) {
	frame := NewFrame(nil)
	frame.Resize(1920, 1080)
	var shown mirror
	frame.Present(&shown)
	patch := make([]byte, 64*64*4)
	b.ReportAllocs()
	for b.Loop() {
		frame.Update(100, 100, 64, 64, patch, 64*4)
		shown.updates = shown.updates[:0]
		frame.Present(&shown)
	}
}

// A burst of tiles alternating between two distant regions should not
// require uploading the unchanged screen between them.
func BenchmarkFrameSparseBurst(b *testing.B) {
	frame := NewFrame(nil)
	frame.Resize(1920, 1080)
	var shown mirror
	frame.Present(&shown)
	patch := make([]byte, 64*64*4)
	b.ReportAllocs()
	for b.Loop() {
		for i := range 32 {
			frame.Update((i%2)*1800, (i/2)*64, 64, 64, patch, 64*4)
		}
		shown.updates = shown.updates[:0]
		frame.Present(&shown)
	}
}

func TestSparseTileBurstsLeaveUnchangedMiddleAlone(t *testing.T) {
	frame := NewFrame(nil)
	frame.Resize(100, 40)
	var shown mirror
	frame.Present(&shown)
	shown.updates = nil
	for y := range 40 {
		frame.Fill(0, y, 5, 1, byte(y+1), 0, 0)
		frame.Fill(95, y, 5, 1, 0, byte(y+1), 0)
	}
	frame.Present(&shown)
	for _, r := range shown.updates {
		if r.X < 95 && r.X+r.Width > 5 {
			t.Fatalf("uploaded the unchanged area between the strips: %v", shown.updates)
		}
	}
	if !bytes.Equal(shown.pix, frame.pix) {
		t.Fatal("coalescing lost pixels")
	}
}
