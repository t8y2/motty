package desktop

import "sync"

// Frame is the picture of a remote desktop as a backend builds it: BGRA pixels
// that the network goroutine draws into and the UI goroutine reads out of, with
// a record of what changed in between. A backend whose decoders have no
// framebuffer of their own embeds it (VNC does) and implements the drawing half
// of its protocol's decoders on it (Update, Fill, Copy); Present is the other
// half of Session. A backend that already owns the picture (RDP keeps it in the
// client's framebuffer) keeps only the changed-rectangle list.
//
// The changed rectangles are kept as a short list. Beyond maxDirty of them they
// collapse into their bounding box, so a flood of small updates costs one larger
// copy and not an unbounded list.
type Frame struct {
	mu            sync.Mutex
	width, height int
	pix           []byte // width*height*4, rows tight
	sized         bool   // dst must be resized before the next update
	dirty         []Rect
	notify        func()
	// view, when set, is the part of the picture the frame shows (a display of
	// a multi-screen desktop, or a region of one); nil shows all of it. Updates
	// are still drawn over the whole picture, and only what falls inside the
	// view is presented and copied out.
	view *Rect
}

const maxDirty = 16

// NewFrame returns a frame that calls notify, without holding any lock, when
// something in it changed. notify may be nil.
func NewFrame(notify func()) *Frame { return &Frame{notify: notify} }

// Size is the current size of the picture: the view's, when one is set.
func (frame *Frame) Size() (width, height int) {
	frame.mu.Lock()
	defer frame.mu.Unlock()
	view := frame.viewLocked()
	return view.Width, view.Height
}

// viewLocked is the part of the picture shown, in picture pixels. frame.mu is
// held.
func (frame *Frame) viewLocked() Rect {
	if frame.view != nil {
		return *frame.view
	}
	return Rect{0, 0, frame.width, frame.height}
}

// View is the part of the picture the frame shows, in picture pixels: all of
// it unless SetView chose a region.
func (frame *Frame) View() Rect {
	frame.mu.Lock()
	defer frame.mu.Unlock()
	return frame.viewLocked()
}

// SetView makes the frame show only rect of its picture, in picture pixels; the
// zero Rect shows all of it again. The view is forgotten when a resize leaves
// it outside the new picture.
func (frame *Frame) SetView(rect Rect) {
	frame.mu.Lock()
	picture := Rect{0, 0, frame.width, frame.height}
	if rect.Empty() || rect == picture || !picture.Contains(rect) {
		frame.view = nil
	} else {
		frame.view = &rect
	}
	frame.sized = true
	frame.dirty = append(frame.dirty[:0], frame.viewLocked())
	frame.mu.Unlock()
	frame.wake()
}

// Snapshot implements Session.Snapshot: the view's pixels, rows view.Width*4
// bytes apart.
func (frame *Frame) Snapshot(dst []byte) ([]byte, int, int) {
	frame.mu.Lock()
	defer frame.mu.Unlock()
	view := frame.viewLocked()
	need := view.Width * view.Height * 4
	if need <= 0 {
		return dst[:0], 0, 0
	}
	if cap(dst) < need {
		dst = make([]byte, need)
	} else {
		dst = dst[:need]
	}
	for row := 0; row < view.Height; row++ {
		copy(dst[row*view.Width*4:], frame.pix[((view.Y+row)*frame.width+view.X)*4:][:view.Width*4])
	}
	return dst, view.Width, view.Height
}

// Resize makes the picture width x height, black, and marks all of it changed.
// A view outside the new picture is forgotten.
func (frame *Frame) Resize(width, height int) {
	frame.mu.Lock()
	frame.width, frame.height = width, height
	frame.pix = make([]byte, width*height*4)
	frame.sized = true
	if frame.view != nil && !(Rect{0, 0, width, height}.Contains(*frame.view)) {
		frame.view = nil
	}
	frame.dirty = append(frame.dirty[:0], frame.viewLocked())
	frame.mu.Unlock()
	frame.wake()
}

func (frame *Frame) wake() {
	if frame.notify != nil {
		frame.notify()
	}
}

// mark records a changed rectangle. The caller holds the lock.
func (frame *Frame) mark(rect Rect) {
	if rect.Empty() {
		return
	}
	// Consecutive tiles and scan bands often form strips. Merge only
	// when the union adds no unchanged pixels, before the bounded list
	// would collapse distant updates into a single large upload.
	for i := len(frame.dirty) - 1; i >= 0; i-- {
		prev := frame.dirty[i]
		if prev.Contains(rect) {
			return
		}
		vertical := prev.X == rect.X && prev.Width == rect.Width &&
			prev.Y <= rect.Y+rect.Height && rect.Y <= prev.Y+prev.Height
		horizontal := prev.Y == rect.Y && prev.Height == rect.Height &&
			prev.X <= rect.X+rect.Width && rect.X <= prev.X+prev.Width
		if vertical || horizontal || rect.Contains(prev) {
			frame.dirty[i] = prev.Union(rect)
			return
		}
	}
	if len(frame.dirty) >= maxDirty {
		union := rect
		for _, other := range frame.dirty {
			union = union.Union(other)
		}
		frame.dirty = append(frame.dirty[:0], union)
		return
	}
	frame.dirty = append(frame.dirty, rect)
}

// clip returns rect cut to the picture, false if nothing is left.
func (frame *Frame) clip(x, y, width, height int) (Rect, bool) {
	left, top := max(x, 0), max(y, 0)
	right, bottom := min(x+width, frame.width), min(y+height, frame.height)
	if right <= left || bottom <= top {
		return Rect{}, false
	}
	return Rect{left, top, right - left, bottom - top}, true
}

// Update draws BGRA pixels, rows stride bytes apart, at (x, y).
func (frame *Frame) Update(x, y, width, height int, pix []byte, stride int) {
	frame.mu.Lock()
	rect, ok := frame.clip(x, y, width, height)
	if ok && stride >= width*4 && height > 0 && len(pix) >= (height-1)*stride+width*4 {
		for row := rect.Y; row < rect.Y+rect.Height; row++ {
			source := pix[(row-y)*stride+(rect.X-x)*4:][:rect.Width*4]
			copy(frame.pix[(row*frame.width+rect.X)*4:], source)
		}
		frame.mark(rect)
	} else {
		ok = false
	}
	frame.mu.Unlock()
	if ok {
		frame.wake()
	}
}

// Fill paints a rectangle one color.
func (frame *Frame) Fill(x, y, width, height int, blue, green, red byte) {
	frame.mu.Lock()
	rect, ok := frame.clip(x, y, width, height)
	if ok {
		for row := rect.Y; row < rect.Y+rect.Height; row++ {
			line := frame.pix[(row*frame.width+rect.X)*4:][:rect.Width*4]
			for offset := 0; offset < len(line); offset += 4 {
				line[offset], line[offset+1], line[offset+2], line[offset+3] = blue, green, red, 0
			}
		}
		frame.mark(rect)
	}
	frame.mu.Unlock()
	if ok {
		frame.wake()
	}
}

// Copy moves a rectangle within the picture; the two may overlap.
func (frame *Frame) Copy(x, y, width, height, fromX, fromY int) {
	frame.mu.Lock()
	destination, ok := frame.clip(x, y, width, height)
	source, sourceOK := frame.clip(fromX, fromY, width, height)
	if ok && sourceOK && destination.Width == width && destination.Height == height && source.Width == width && source.Height == height {
		rows := func(first, last, step int) {
			for row := first; row != last; row += step {
				from := frame.pix[((fromY+row)*frame.width+fromX)*4:][:width*4]
				copy(frame.pix[((y+row)*frame.width+x)*4:], from)
			}
		}
		// Copy rows in the order that does not overwrite what is yet to be read.
		if y > fromY {
			rows(height-1, -1, -1)
		} else {
			rows(0, height, 1)
		}
		frame.mark(destination)
	} else {
		ok = false
	}
	frame.mu.Unlock()
	if ok {
		frame.wake()
	}
}

// Present implements Session.Present: the view's pixels, at the view's origin.
func (frame *Frame) Present(dst Presenter) bool {
	frame.mu.Lock()
	defer frame.mu.Unlock()
	if !frame.sized && len(frame.dirty) == 0 {
		return false
	}
	view := frame.viewLocked()
	if frame.sized {
		dst.Resize(view.Width, view.Height)
		frame.sized = false
	}
	for _, rect := range frame.dirty {
		left, top := max(rect.X, view.X), max(rect.Y, view.Y)
		right, bottom := min(rect.X+rect.Width, view.X+view.Width), min(rect.Y+rect.Height, view.Y+view.Height)
		if right <= left || bottom <= top {
			continue
		}
		dst.Update(left-view.X, top-view.Y, right-left, bottom-top, frame.pix[(top*frame.width+left)*4:], frame.width*4)
	}
	frame.dirty = frame.dirty[:0]
	return true
}
