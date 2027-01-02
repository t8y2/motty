package x11

import (
	"encoding/binary"
	"time"
)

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
	if !ok || s.topLevelLocked(w) != w || w.class != 1 {
		return WindowInfo{}, false
	}
	return WindowInfo{
		ID: w.id, Title: w.title, Width: w.width, Height: w.height, Mapped: w.mapped,
		CanDelete: w.deleteProtocol, Maximized: w.maximizedHorz && w.maximizedVert,
		Undecorated: s.motifUndecoratedLocked(w),
	}, true
}

// PresentBuffer is reusable storage for PresentWindow. Keeping one per
// painting view lets a window present frames without allocating new pixel
// buffers on every repaint.
type PresentBuffer struct {
	words []uint32
	pix   []byte
}

// PresentWindow delivers the pixels committed since the previous call to dst.
// Allocated drawing is committed as a whole frame once the drawing client
// pauses (see commitLoop); it is never sampled halfway through a paint burst.
// buf is reused for the copy and returned for the next call; nil allocates
// one. It is safe to call from the painting goroutine.
func (s *Server) PresentWindow(id uint32, dst Presenter, buf *PresentBuffer) (*PresentBuffer, bool) {
	type part struct{ x, y, w, h, off int }
	if buf == nil {
		buf = &PresentBuffer{}
	}
	var resized bool
	var width, height int
	var partBuf [maxDirtyRects + 1]part
	parts := partBuf[:0]
	total := 0

	s.mu.Lock()
	top, ok := s.windows[id]
	if !ok || s.topLevelLocked(top) != top || !top.mapped || top.out == nil || len(top.presentDirty) == 0 {
		s.mu.Unlock()
		return buf, false
	}
	if top.presentW != top.out.w || top.presentH != top.out.h {
		resized = true
		width, height = top.out.w, top.out.h
		top.presentW, top.presentH = width, height
		top.presentDirty = []rect{{0, 0, width, height}}
	}
	rects := top.presentDirty
	top.presentDirty = top.presentDirty[:0]
	top.updateQueued = false
	bounds := rect{0, 0, top.out.w, top.out.h}
	for _, r := range rects {
		r = r.intersect(bounds)
		if r.empty() {
			continue
		}
		parts = append(parts, part{x: r.X, y: r.Y, w: r.W, h: r.H, off: total})
		total += r.W * r.H
	}
	if total == 0 {
		s.mu.Unlock()
		return buf, false
	}
	if len(buf.words) < total {
		buf.words = make([]uint32, total)
	}
	buf.words = buf.words[:total]
	for i := range parts {
		p := &parts[i]
		for row := 0; row < p.h; row++ {
			start := (p.y+row)*top.out.w + p.x
			copy(buf.words[p.off+row*p.w:p.off+(row+1)*p.w], top.out.pix[start:start+p.w])
		}
	}
	s.mu.Unlock()

	// Convert from premultiplied ARGB to opaque BGRA outside the server lock,
	// so presenting a large frame never stalls clients or input delivery.
	need := total * 4
	if len(buf.pix) < need {
		buf.pix = make([]byte, need)
	}
	buf.pix = buf.pix[:need]
	dstBytes := buf.pix
	for i, p := range buf.words {
		a := p >> 24
		var red, green, blue uint32
		switch a {
		case 255:
			red, green, blue = (p>>16)&0xff, (p>>8)&0xff, p&0xff
		case 0:
		default:
			red = ((p >> 16) & 0xff) * 255 / a
			green = ((p >> 8) & 0xff) * 255 / a
			blue = (p & 0xff) * 255 / a
		}
		at := i * 4
		dstBytes[at] = byte(blue)
		dstBytes[at+1] = byte(green)
		dstBytes[at+2] = byte(red)
		dstBytes[at+3] = 255
	}
	if resized {
		dst.Resize(width, height)
	}
	for _, p := range parts {
		segment := buf.pix[p.off*4 : (p.off+p.w*p.h)*4]
		dst.Update(p.x, p.y, p.w, p.h, segment, p.w*4)
	}
	return buf, resized || len(parts) > 0
}

func argbToBGRA(src *surface, r rect, dst []byte) {
	pos := 0
	for y := r.Y; y < r.Y+r.H; y++ {
		row := src.pix[y*src.w+r.X : y*src.w+r.X+r.W]
		for _, p := range row {
			a := p >> 24
			var red, green, blue uint32
			switch a {
			case 255:
				red, green, blue = (p>>16)&0xff, (p>>8)&0xff, p&0xff
			case 0:
			default:
				red = ((p >> 16) & 0xff) * 255 / a
				green = ((p >> 8) & 0xff) * 255 / a
				blue = (p & 0xff) * 255 / a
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
	top, found := s.windows[id]
	if !found || top.out == nil {
		s.mu.Unlock()
		return nil, 0, 0, false
	}
	live := newSurface(top.width, top.height, 0)
	s.flattenRectLocked(top, live, rect{0, 0, top.width, top.height})
	s.mu.Unlock()
	buf := make([]byte, live.w*live.h*4)
	argbToBGRA(live, rect{0, 0, live.w, live.h}, buf)
	return buf, live.w, live.h, true
}

// Frame commit pacing. A top-level window's pending damage is committed once
// the client drawing into it has been quiet for commitQuiet, so the separate
// requests of one toolkit repaint arrive at the presenter together. A client
// that streams without ever pausing is committed anyway after commitMaxDelay
// so it cannot starve the screen.
const (
	defaultCommitQuiet    = 4 * time.Millisecond
	defaultCommitMaxDelay = 33 * time.Millisecond
	maxDirtyRects         = 8
)

func (s *Server) wakeCommitterLocked() {
	select {
	case s.commitWake <- struct{}{}:
	default:
	}
}

// finishRequestLocked records when the request finished on every top-level
// window it drew into. Measuring from request completion keeps a long request
// from counting as client silence while the next request is already queued.
func (s *Server) finishRequestLocked() {
	if !s.inRequest {
		return
	}
	s.inRequest = false
	if len(s.requestTouched) == 0 {
		return
	}
	now := time.Now()
	for _, top := range s.requestTouched {
		top.dirtyLast = now
	}
	s.requestTouched = s.requestTouched[:0]
	s.wakeCommitterLocked()
}

// markPendingDirtyLocked adds r to top's uncommitted damage without exposing
// it to the presenter yet.
func (s *Server) markPendingDirtyLocked(top *window, r rect) {
	if top == nil || top.out == nil || r.empty() || !s.viewableLocked(top) {
		return
	}
	r = r.intersect(rect{0, 0, top.out.w, top.out.h})
	if r.empty() {
		return
	}
	if len(top.outDirty) == 0 {
		now := time.Now()
		top.dirtySince, top.dirtyLast = now, now
	}
	top.outDirty = appendDirtyRect(top.outDirty, r)
	s.dirtyTops[top] = struct{}{}
	if s.inRequest {
		seen := false
		for _, t := range s.requestTouched {
			if t == top {
				seen = true
				break
			}
		}
		if !seen {
			s.requestTouched = append(s.requestTouched, top)
		}
		return
	}
	top.dirtyLast = time.Now()
	s.wakeCommitterLocked()
}

func (s *Server) topPendingLocked(top *window) bool {
	return top != nil && top.class == 1 && top.out != nil && top.mapped && s.windows[top.id] == top &&
		s.viewableLocked(top) && len(top.outDirty) > 0
}

func (s *Server) commitDeadlineLocked(top *window) time.Time {
	quiet := top.dirtyLast.Add(s.commitQuiet)
	maxed := top.dirtySince.Add(s.commitMaxDelay)
	if maxed.Before(quiet) {
		return maxed
	}
	return quiet
}

// commitLoop commits pending frames once their clients pause. It sleeps until
// the earliest deadline and then commits every window that is due.
func (s *Server) commitLoop() {
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		s.mu.Lock()
		now := time.Now()
		var next time.Time
		for top := range s.dirtyTops {
			if !s.topPendingLocked(top) {
				delete(s.dirtyTops, top)
				continue
			}
			dl := s.commitDeadlineLocked(top)
			if !dl.After(now) {
				s.commitTopLocked(top)
				continue
			}
			if next.IsZero() || dl.Before(next) {
				next = dl
			}
		}
		s.mu.Unlock()

		if next.IsZero() {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			select {
			case <-s.closed:
				return
			case <-s.commitWake:
			}
			continue
		}
		wait := time.Until(next)
		if wait < time.Millisecond {
			wait = time.Millisecond
		}
		if !timer.Stop() {
			select {
			case <-timer.C:
			default:
			}
		}
		timer.Reset(wait)
		select {
		case <-s.closed:
			return
		case <-s.commitWake:
		case <-timer.C:
		}
	}
}

// flushTopLocked composites top's pending damage into its output surface and
// queues it for the next PresentWindow.
func (s *Server) flushTopLocked(top *window) {
	if top == nil || top.out == nil || len(top.outDirty) == 0 {
		return
	}
	bounds := rect{0, 0, top.out.w, top.out.h}
	rects := top.outDirty
	top.outDirty = top.outDirty[:0]
	for _, r := range rects {
		r = r.intersect(bounds)
		if r.empty() {
			continue
		}
		s.flattenRectLocked(top, top.out, r)
		top.presentDirty = appendDirtyRect(top.presentDirty, r)
	}
}

// commitTopLocked flushes top's pending damage and notifies the presenter.
// The first committed frame announces EventMapped so the content window opens
// with drawn content; later frames announce EventUpdated unless the presenter
// already has an undelivered frame.
func (s *Server) commitTopLocked(top *window) {
	if !s.topPendingLocked(top) {
		delete(s.dirtyTops, top)
		return
	}
	s.flushTopLocked(top)
	delete(s.dirtyTops, top)
	if !top.mappedEventSent {
		top.mappedEventSent = true
		s.emitLocked(Event{Kind: EventMapped, Window: top.id})
		return
	}
	if !top.updateQueued {
		top.updateQueued = true
		s.emitLocked(Event{Kind: EventUpdated, Window: top.id})
	}
}

// appendDirtyRect adds r to a coalesced damage list. Rectangles that touch
// merge, and a list longer than maxDirtyRects merges the pair with the least
// bounding-box waste until it fits, so a paint burst of hundreds of small
// glyph rectangles presents as a few large ones.
func appendDirtyRect(list []rect, r rect) []rect {
	if r.empty() {
		return list
	}
	for i := 0; i < len(list); {
		if rectsTouch(list[i], r) {
			r = list[i].union(r)
			list = append(list[:i], list[i+1:]...)
			i = 0
			continue
		}
		i++
	}
	list = append(list, r)
	for len(list) > maxDirtyRects {
		bestI, bestJ := 0, 1
		bestWaste := -1
		for i := 0; i < len(list); i++ {
			for j := i + 1; j < len(list); j++ {
				box := list[i].union(list[j])
				waste := box.W*box.H - list[i].W*list[i].H - list[j].W*list[j].H
				if bestWaste < 0 || waste < bestWaste {
					bestI, bestJ, bestWaste = i, j, waste
				}
			}
		}
		list[bestI] = list[bestI].union(list[bestJ])
		list = append(list[:bestJ], list[bestJ+1:]...)
	}
	return list
}

func rectsTouch(a, b rect) bool {
	const gap = 2
	return a.X <= b.X+b.W+gap && b.X <= a.X+a.W+gap &&
		a.Y <= b.Y+b.H+gap && b.Y <= a.Y+a.H+gap
}

// hasOverlaysLocked reports whether top has a visible child window or hosted
// popup that flattening must composite over its own surface.
func (s *Server) hasOverlaysLocked(top *window) bool {
	for _, child := range top.children {
		if child.mapped && child.class == 1 && s.viewableLocked(child) {
			return true
		}
	}
	for _, child := range s.root.children {
		p := s.rootTopForChildLocked(child)
		if p != nil && p != top && p.host == top &&
			p.mapped && s.viewableLocked(p) && p.class == 1 {
			return true
		}
	}
	return false
}

// flattenRectLocked renders rectangle r of top's presentation into dst.
func (s *Server) flattenRectLocked(top *window, dst *surface, r rect) {
	r = r.intersect(rect{0, 0, dst.w, dst.h})
	if r.empty() {
		return
	}
	if top.surf != nil {
		src := top.surf
		x0, y0 := max(r.X, 0), max(r.Y, 0)
		x1, y1 := min(r.X+r.W, src.w), min(r.Y+r.H, src.h)
		if x1 > x0 && y1 > y0 {
			for y := y0; y < y1; y++ {
				copy(dst.pix[y*dst.w+x0:y*dst.w+x1], src.pix[y*src.w+x0:y*src.w+x1])
			}
		}
	} else {
		color := 0xff000000 | (top.backgroundPixel & 0xffffff)
		for y := r.Y; y < r.Y+r.H; y++ {
			row := dst.pix[y*dst.w+r.X : y*dst.w+r.X+r.W]
			for i := range row {
				row[i] = color
			}
		}
	}
	if !s.hasOverlaysLocked(top) {
		return
	}
	for _, child := range top.children {
		if !child.mapped || child.class != 1 || !s.viewableLocked(child) {
			continue
		}
		ox := child.x + child.borderWidth
		oy := child.y + child.borderWidth
		s.paintWindowSubtreeLocked(dst, child, ox, oy, r, rect{0, 0, top.width, top.height})
	}
	// Hosted popups sit above the host's own windows in
	// root stacking order, clamped to the host's content bounds.
	for _, p := range s.hostedPopupsLocked(top) {
		dx, dy := s.popupDisplayOffsetLocked(p, top)
		s.paintWindowSubtreeLocked(dst, p, dx, dy, r, rect{0, 0, top.width, top.height})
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
	src := w.surf
	for _, c := range clips {
		for y := c.Y; y < c.Y+c.H; y++ {
			sy := y - oy
			if sy < 0 || sy >= src.h {
				continue
			}
			rowStart := y * dst.w
			for x := c.X; x < c.X+c.W; x++ {
				sx := x - ox
				if sx < 0 || sx >= src.w {
					continue
				}
				p := src.pix[sy*src.w+sx]
				di := rowStart + x
				if a := p >> 24; a == 255 {
					dst.pix[di] = p
				} else if a != 0 {
					dst.pix[di] = blendOver(p, dst.pix[di])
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

// CloseWindow asks the client to close a top-level window using
// WM_DELETE_WINDOW when supported, returning true while waiting for the client
// to unmap or destroy the window. Otherwise it destroys the window immediately
// and returns false.
func (s *Server) CloseWindow(id uint32) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.windows[id]
	if !ok || s.topLevelLocked(w) != w {
		return false
	}
	s.updateWindowTitleLocked(w)
	if w.deleteProtocol && w.client != nil && !w.client.closed && !w.client.isClosed() {
		protocols := s.atomNames["WM_PROTOCOLS"]
		deleteAtom := s.atomNames["WM_DELETE_WINDOW"]
		if protocols != 0 && deleteAtom != 0 {
			ts := s.nowLocked()
			if ts == 0 {
				ts = 1
			}
			cl := w.client
			ev := eventPacket(cl.order, evClientMessage, cl.seq)
			ev[1] = 32
			cl.order.PutUint32(ev[4:], w.id)
			cl.order.PutUint32(ev[8:], protocols)
			cl.order.PutUint32(ev[12:], deleteAtom)
			cl.order.PutUint32(ev[16:], ts)
			cl.send(ev)
			return true
		}
	}
	s.destroyWindowLocked(w.client, w, true)
	return false
}

// DestroyWindow forcefully destroys a top-level window without waiting for
// WM_DELETE_WINDOW.
func (s *Server) DestroyWindow(id uint32) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.windows[id]
	if !ok || s.topLevelLocked(w) != w {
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
