package x11

import "encoding/binary"

// WindowInfo describes a top-level X window for the Motty presenter.
type WindowInfo struct {
	ID        uint32
	Title     string
	Width     int
	Height    int
	Mapped    bool
	CanDelete bool
	// Maximized is true when the window asked to fill the virtual screen.
	Maximized bool
	// Undecorated is true when the client asked for no window frame with
	// _MOTIF_WM_HINTS: it draws its own title bar and controls.
	Undecorated bool
}

// WindowInfo returns the current state of a top-level window.
func (s *Server) WindowInfo(id uint32) (WindowInfo, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.windows[id]
	if !ok || s.topLevelLocked(w) != w {
		return WindowInfo{}, false
	}
	return WindowInfo{
		ID: w.id, Title: w.title, Width: w.width, Height: w.height, Mapped: w.mapped,
		CanDelete: w.deleteProtocol, Maximized: w.maximizedHorz && w.maximizedVert,
		Undecorated: s.motifUndecoratedLocked(w),
	}, true
}

// PresentWindow delivers changed pixels to dst and returns whether anything
// was delivered. It is safe to call from the painting goroutine.
func (s *Server) PresentWindow(id uint32, dst Presenter) bool {
	type update struct {
		x, y, w, h int
		pix        []byte
	}
	var resized bool
	var width, height int
	var updates []update

	s.mu.Lock()
	top, ok := s.windows[id]
	if !ok || s.topLevelLocked(top) != top || !top.mapped || top.out == nil {
		s.mu.Unlock()
		return false
	}
	s.flushTopLocked(top)
	if top.presentW != top.out.w || top.presentH != top.out.h {
		resized = true
		width, height = top.out.w, top.out.h
		top.presentW, top.presentH = width, height
		top.presentDirty = []rect{{0, 0, width, height}}
	}
	rects := append([]rect(nil), top.presentDirty...)
	top.presentDirty = top.presentDirty[:0]
	top.updateQueued = false
	// Check if there are pending outDirty rects which arrived while we ran;
	// the UI will get another EventUpdated from the next markDirty.
	for _, r := range rects {
		r = r.intersect(rect{0, 0, top.out.w, top.out.h})
		if r.empty() {
			continue
		}
		buf := make([]byte, r.W*r.H*4)
		argbToBGRA(top.out, r, buf)
		updates = append(updates, update{r.X, r.Y, r.W, r.H, buf})
	}
	s.mu.Unlock()

	if resized {
		dst.Resize(width, height)
	}
	for _, u := range updates {
		dst.Update(u.x, u.y, u.w, u.h, u.pix, u.w*4)
	}
	return resized || len(updates) > 0
}

func argbToBGRA(src *surface, r rect, dst []byte) {
	pos := 0
	for y := r.Y; y < r.Y+r.H; y++ {
		row := src.pix[y*src.w+r.X : y*src.w+r.X+r.W]
		for _, p := range row {
			a := (p >> 24) & 0xff
			red := (p >> 16) & 0xff
			green := (p >> 8) & 0xff
			blue := p & 0xff
			if a == 0 {
				red, green, blue = 0, 0, 0
			} else if a != 255 {
				red = red * 255 / a
				green = green * 255 / a
				blue = blue * 255 / a
			}
			dst[pos] = byte(blue)
			dst[pos+1] = byte(green)
			dst[pos+2] = byte(red)
			dst[pos+3] = 255
			pos += 4
		}
	}
}

// Snapshot returns a copy of the window's current picture as BGRA bytes.
func (s *Server) Snapshot(id uint32) (pix []byte, width, height int, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	top, found := s.windows[id]
	if !found || top.out == nil {
		return nil, 0, 0, false
	}
	s.flushTopLocked(top)
	buf := make([]byte, top.out.w*top.out.h*4)
	argbToBGRA(top.out, rect{0, 0, top.out.w, top.out.h}, buf)
	return buf, top.out.w, top.out.h, true
}

// flushTopLocked recomposites dirty regions of a top-level window.
func (s *Server) flushTopLocked(top *window) {
	if top.out == nil || len(top.outDirty) == 0 {
		return
	}
	bounds := rect{0, 0, top.out.w, top.out.h}
	for _, r := range top.outDirty {
		r = r.intersect(bounds)
		if r.empty() {
			continue
		}
		s.flattenRectLocked(top, r)
		top.presentDirty = append(top.presentDirty, r)
	}
	top.outDirty = top.outDirty[:0]
}

func (s *Server) flattenRectLocked(top *window, r rect) {
	// Top's own content first.
	if top.surf != nil {
		for y := r.Y; y < r.Y+r.H; y++ {
			copy(top.out.pix[y*top.out.w+r.X:y*top.out.w+r.X+r.W],
				top.surf.pix[y*top.surf.w+r.X:y*top.surf.w+r.X+r.W])
		}
	} else {
		color := 0xff000000 | (top.backgroundPixel & 0xffffff)
		for y := r.Y; y < r.Y+r.H; y++ {
			row := top.out.pix[y*top.out.w+r.X : y*top.out.w+r.X+r.W]
			for i := range row {
				row[i] = color
			}
		}
	}
	for _, child := range top.children {
		if !child.mapped || child.class != 1 || !s.viewableLocked(child) {
			continue
		}
		ox := child.x + child.borderWidth
		oy := child.y + child.borderWidth
		s.paintWindowSubtreeLocked(top.out, child, ox, oy, r, rect{0, 0, top.width, top.height})
	}
	// Hosted override-redirect popups sit above the host's own windows in
	// root stacking order, clamped to the host's content bounds.
	for _, p := range s.hostedPopupsLocked(top) {
		dx, dy := s.popupDisplayOffsetLocked(p, top)
		s.paintWindowSubtreeLocked(top.out, p, dx, dy, r, rect{0, 0, top.width, top.height})
	}
}

func (s *Server) paintWindowSubtreeLocked(dst *surface, w *window, ox, oy int, clip rect, parentClip rect) {
	if w.class != 1 || w.surf == nil {
		return
	}
	ownClip := clip.intersect(rect{ox, oy, w.width, w.height}).intersect(parentClip)
	if ownClip.empty() {
		return
	}
	var clips []rect
	if w.shape != nil {
		shapeRects := make([]rect, 0, len(w.shape.rects))
		for _, rr := range w.shape.rects {
			shapeRects = append(shapeRects, rect{rr.X + ox, rr.Y + oy, rr.W, rr.H})
		}
		clips = intersectRectLists([]rect{ownClip}, shapeRects)
	} else {
		clips = []rect{ownClip}
	}
	for _, c := range clips {
		for y := c.Y; y < c.Y+c.H; y++ {
			sy := y - oy
			for x := c.X; x < c.X+c.W; x++ {
				sx := x - ox
				if sx < 0 || sy < 0 || sx >= w.surf.w || sy >= w.surf.h {
					continue
				}
				src := w.surf.pix[sy*w.surf.w+sx]
				di := y*dst.w + x
				if a := (src >> 24) & 0xff; a == 255 {
					dst.pix[di] = src
				} else if a != 0 {
					dst.pix[di] = blendOver(src, dst.pix[di])
				}
			}
		}
	}
	// Draw the window's border inside its parent.
	if w.borderWidth > 0 {
		bx, by := ox-w.borderWidth, oy-w.borderWidth
		bw := w.width + 2*w.borderWidth
		borderColor := 0xff000000 | (w.borderPixel & 0xffffff)
		drawBordered := func(rr rect) {
			rr = rr.intersect(clip).intersect(parentClip)
			if rr.empty() {
				return
			}
			for y := rr.Y; y < rr.Y+rr.H; y++ {
				for x := rr.X; x < rr.X+rr.W; x++ {
					dst.pix[y*dst.w+x] = borderColor
				}
			}
		}
		drawBordered(rect{bx, by, bw, w.borderWidth})
		drawBordered(rect{bx, by + w.borderWidth + w.height, bw, w.borderWidth})
		drawBordered(rect{bx, by + w.borderWidth, w.borderWidth, w.height})
		drawBordered(rect{bx + w.borderWidth + w.width, by + w.borderWidth, w.borderWidth, w.height})
	}
	// Children, bottom to top.
	for _, child := range w.children {
		if !child.mapped || child.class != 1 || !s.viewableLocked(child) {
			continue
		}
		cox := ox + child.x + child.borderWidth
		coy := oy + child.y + child.borderWidth
		s.paintWindowSubtreeLocked(dst, child, cox, coy, clip, ownClip)
	}
}

func blendOver(src, dst uint32) uint32 {
	sa := uint32((src >> 24) & 0xff)
	inv := 255 - sa
	channel := func(shift uint) uint32 {
		s := (src >> shift) & 0xff
		d := (dst >> shift) & 0xff
		return s + d*inv/255
	}
	return 0xff000000 | channel(16)<<16 | channel(8)<<8 | channel(0)
}

// CloseWindow asks the client to close a top-level window, using
// WM_DELETE_WINDOW when supported, and otherwise destroys it.
func (s *Server) CloseWindow(id uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.windows[id]
	if !ok || s.topLevelLocked(w) != w {
		return
	}
	s.updateWindowTitleLocked(w)
	if w.deleteProtocol {
		protocols := s.atomNames["WM_PROTOCOLS"]
		deleteAtom := s.atomNames["WM_DELETE_WINDOW"]
		cl := w.client
		if cl != nil {
			ev := eventPacket(cl.order, evClientMessage, cl.seq)
			ev[1] = 32
			cl.order.PutUint32(ev[4:], w.id)
			cl.order.PutUint32(ev[8:], protocols)
			cl.order.PutUint32(ev[12:], deleteAtom)
			cl.order.PutUint32(ev[16:], 0)
			cl.send(ev)
		}
		return
	}
	s.destroyWindowLocked(w.client, w, true)
}

// SetWindowTitleFallback sets a title for a top-level window that has not
// named itself, for example the remote client's address.
func (s *Server) titleForWindowLocked(w *window) string {
	if w.title != "" {
		return w.title
	}
	return "X11"
}

var _ = binary.LittleEndian
