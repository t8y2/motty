package x11

import (
	"encoding/binary"
	"strings"
	"time"
)

// maxSurfacePixels bounds a single software surface (128 MiB at 4 bytes per
// pixel) so a malformed or hostile request cannot exhaust memory.
const maxSurfacePixels = 1 << 25

func surfaceSizeOK(w, h int) bool {
	return w > 0 && h > 0 && w <= 32767 && h <= 32767 && w*h <= maxSurfacePixels
}

type rect struct{ X, Y, W, H int }

func (r rect) empty() bool { return r.W <= 0 || r.H <= 0 }

func (r rect) intersect(o rect) rect {
	left, top := max(r.X, o.X), max(r.Y, o.Y)
	right, bottom := min(r.X+r.W, o.X+o.W), min(r.Y+r.H, o.Y+o.H)
	if right <= left || bottom <= top {
		return rect{}
	}
	return rect{X: left, Y: top, W: right - left, H: bottom - top}
}

func (r rect) union(o rect) rect {
	if r.empty() {
		return o
	}
	if o.empty() {
		return r
	}
	left, top := min(r.X, o.X), min(r.Y, o.Y)
	right, bottom := max(r.X+r.W, o.X+o.W), max(r.Y+r.H, o.Y+o.H)
	return rect{X: left, Y: top, W: right - left, H: bottom - top}
}

// surface is a software image in premultiplied ARGB (0xAARRGGBB).
type surface struct {
	w, h int
	pix  []uint32
}

func newSurface(w, h int, fill uint32) *surface {
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	pix := make([]uint32, w*h)
	if fill != 0 {
		for i := range pix {
			pix[i] = fill
		}
	}
	return &surface{w: w, h: h, pix: pix}
}

func (s *surface) inside(x, y int) bool { return s != nil && x >= 0 && y >= 0 && x < s.w && y < s.h }

func (s *surface) at(x, y int) uint32 {
	if !s.inside(x, y) {
		return 0
	}
	return s.pix[y*s.w+x]
}

func (s *surface) set(x, y int, c uint32) {
	if s.inside(x, y) {
		s.pix[y*s.w+x] = c
	}
}

type property struct {
	typ    uint32
	format byte
	data   []byte // format 8 raw; 16/32 little-endian canonical words
}

type window struct {
	id     uint32
	client *client
	parent *window
	// children are kept bottom-to-top; later entries stack above earlier ones.
	children []*window

	x, y             int // outer corner relative to the parent's content origin
	width, height    int
	borderWidth      int
	depth            byte
	class            byte // 1 InputOutput, 2 InputOnly
	visual           uint32
	mapped           bool
	overrideRedirect bool
	// Visibility state delivered through VisibilityNotify: visSent records
	// whether a state was reported for the current viewable period.
	visState byte
	visSent  bool

	hasBackground    bool
	backgroundPixmap uint32
	backgroundPixel  uint32
	borderPixmap     uint32
	borderPixel      uint32
	bitGravity       byte
	winGravity       byte
	backingStore     byte
	backingPlanes    uint32
	backingPixel     uint32
	saveUnder        bool
	eventMasks       map[*client]uint32
	doNotPropagate   uint32
	colormap         uint32
	cursor           uint32

	surf *surface // window content, InputOutput only
	// Top-level presentation.
	out *surface
	// host is set on a mapped top-level popup that is
	// composed into another top-level window's presentation instead of
	// getting a content window of its own.
	host         *window
	outDirty     []rect
	presentDirty []rect
	presentW     int
	presentH     int
	updateQueued bool
	// mappedEventSent records whether EventMapped was emitted for the current
	// viewable period. It is sent with the first committed frame so the
	// presenter opens the content window with the initial content rather than
	// a blank background.
	mappedEventSent bool
	dirtySince      time.Time
	dirtyLast       time.Time

	shape *region // clip shape in window coordinates; nil means the whole window
	props map[uint32]property

	title             string
	className         string
	deleteProtocol    bool
	takeFocusProtocol bool
	noInputHint       bool
	maximizedHorz     bool
	maximizedVert     bool
	restoreX          int
	restoreY          int
	restoreW          int
	restoreH          int
	hasRestore        bool

	// Window-manager frame state. A managed top-level client window is
	// reparented into a server-owned frame under the root; the frame carries no
	// decoration or surface, it only gives clients the reparenting lifecycle
	// that EWMH toolkits (notably Java's XToolkit) expect.
	isFrame     bool
	frame       *window // frame of a managed top-level window
	frameClient *window // client window hosted by a frame
}

// region is a set of disjoint rectangles.
type region struct {
	rects []rect
}

type pixmap struct {
	id     uint32
	client *client
	depth  byte
	surf   *surface
}

func (s *Server) newRootWindow() *window {
	root := &window{
		id: rootWindowID, width: s.width, height: s.height, depth: defaultDepth,
		class: 1, visual: rootVisualID, mapped: true, colormap: defaultColormapID,
		props: make(map[uint32]property), eventMasks: make(map[*client]uint32),
	}
	root.surf = newSurface(s.width, s.height, 0xff000000)
	s.windows[rootWindowID] = root
	return root
}

func (s *Server) windowDepthLocked(depth byte, parent *window) byte {
	if depth == 0 {
		return parent.depth
	}
	return depth
}

func (s *Server) createWindow(c *client, seq uint16, r *requestReader) {
	depth := c.dataByte
	wid := r.u32()
	parentID := r.u32()
	x, y := int(r.i16()), int(r.i16())
	width, height := int(r.u16()), int(r.u16())
	borderWidth := int(r.u16())
	class := r.u8()
	r.u8() // unused
	visual := r.u32()
	valueMask := r.u32()

	parent, ok := s.windows[parentID]
	if !ok || parent.class == 2 || parent.depth == 0 && class == 1 {
		s.sendErrorLocked(c, seq, errBadWindow, parentID, 0, 0)
		return
	}
	if wid == 0 || wid == rootWindowID || !c.owns(wid) {
		s.sendErrorLocked(c, seq, errBadIDChoice, wid, 0, 0)
		return
	}
	if _, exists := s.windows[wid]; exists {
		s.sendErrorLocked(c, seq, errBadIDChoice, wid, 0, 0)
		return
	}
	if width <= 0 || height <= 0 || borderWidth > 32767 || (class == 1 || class == 0) && !surfaceSizeOK(width, height) {
		s.sendErrorLocked(c, seq, errBadValue, 0, 0, 0)
		return
	}
	if class == 0 {
		class = 1
	}
	if class != 1 && class != 2 {
		s.sendErrorLocked(c, seq, errBadValue, uint32(class), 0, 0)
		return
	}
	if class == 2 { // InputOnly
		depth = 0
		borderWidth = 0
	} else {
		depth = s.windowDepthLocked(depth, parent)
	}
	if visual == 0 {
		visual = rootVisualID
	}
	w := &window{
		id: wid, client: c, parent: parent, x: x, y: y, width: width, height: height,
		borderWidth: borderWidth, depth: depth, class: class, visual: visual,
		props: make(map[uint32]property), eventMasks: make(map[*client]uint32),
	}
	s.applyWindowAttributesLocked(c, seq, w, valueMask, r)
	if class == 1 {
		w.surf = newSurface(width, height, 0)
		s.fillWindowBackgroundLocked(w, rect{0, 0, width, height})
	}
	parent.children = append(parent.children, w) // on top
	s.windows[wid] = w
	if parent == s.root {
		s.setFrameExtentsLocked(w, false)
	}
	s.sendCreateNotifyLocked(w)
	s.markWindowDirtyLocked(w, rect{0, 0, width, height})
}

// resolveWindowBackgroundLocked walks ParentRelative windows up the ancestor
// chain and returns the effective background (pixmap surface aligned to w's
// origin via ox/oy, or solid color). It returns ok=false when the effective
// background resolves to None.
func (s *Server) resolveWindowBackgroundLocked(w *window) (pix *surface, color uint32, ox, oy int, ok bool) {
	for cur := w; cur != nil; cur = cur.parent {
		if cur.backgroundPixmap == 1 { // ParentRelative
			ox += cur.x + cur.borderWidth
			oy += cur.y + cur.borderWidth
			continue
		}
		if !cur.hasBackground {
			return nil, 0, 0, 0, false
		}
		if cur.backgroundPixmap > 1 {
			if p, found := s.pixmaps[cur.backgroundPixmap]; found && p.surf != nil && p.surf.w > 0 && p.surf.h > 0 {
				return p.surf, 0, ox, oy, true
			}
			return nil, 0, 0, 0, false
		}
		return nil, gcColor(cur.backgroundPixel, cur.depth), 0, 0, true
	}
	return nil, 0, 0, 0, false
}

// fillWindowBackgroundLocked paints a rectangle of w with its effective background.
func (s *Server) fillWindowBackgroundLocked(w *window, r rect) {
	if w.surf == nil {
		return
	}
	r = r.intersect(rect{0, 0, w.width, w.height})
	if r.empty() {
		return
	}
	pix, color, ox, oy, ok := s.resolveWindowBackgroundLocked(w)
	if !ok {
		return
	}
	if pix != nil {
		for y := r.Y; y < r.Y+r.H; y++ {
			py := mod(y+oy, pix.h)
			for x := r.X; x < r.X+r.W; x++ {
				px := mod(x+ox, pix.w)
				c := pix.pix[py*pix.w+px]
				w.surf.pix[y*w.surf.w+x] = 0xff000000 | (c & 0xffffff)
			}
		}
		return
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		row := w.surf.pix[y*w.surf.w+r.X : y*w.surf.w+r.X+r.W]
		for i := range row {
			row[i] = color
		}
	}
}

// applyWindowAttributesLocked reads a value list and sets attributes on w.
func (s *Server) applyWindowAttributesLocked(c *client, seq uint16, w *window, mask uint32, r *requestReader) {
	for bit := uint32(1); mask != 0; bit <<= 1 {
		if mask&bit == 0 {
			continue
		}
		mask &^= bit
		value := r.u32()
		switch bit {
		case cwBackPixmap:
			w.backgroundPixmap = value
			w.hasBackground = value != 0
		case cwBackPixel:
			w.backgroundPixel = value
			w.backgroundPixmap = 0
			w.hasBackground = true
		case cwBorderPixmap:
			w.borderPixmap = value
		case cwBorderPixel:
			w.borderPixel = value
		case cwBitGravity:
			w.bitGravity = byte(value)
		case cwWinGravity:
			w.winGravity = byte(value)
		case cwBackingStore:
			w.backingStore = byte(value)
		case cwBackingPlanes:
			w.backingPlanes = value
		case cwBackingPixel:
			w.backingPixel = value
		case cwOverrideRedirect:
			w.overrideRedirect = value != 0
		case cwSaveUnder:
			w.saveUnder = value != 0
		case cwEventMask:
			w.setEventMask(c, value)
		case cwDontPropagate:
			w.doNotPropagate = value
		case cwColormap:
			w.colormap = value
		case cwCursor:
			w.cursor = value
		}
	}
}

func (s *Server) changeWindowAttributes(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	mask := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	oldMask := w.eventMaskFor(c)
	oldBackPixmap, oldBackPixel := w.backgroundPixmap, w.backgroundPixel
	s.applyWindowAttributesLocked(c, seq, w, mask, r)
	if oldMask != w.eventMaskFor(c) {
		if s.focus == w.id || s.windowInSubtreeLocked(s.focus, w) {
			s.sendFocusChangeLocked(w, evFocusIn, 0, 0)
		}
	}
	if w.class == 1 && w.surf != nil && (oldBackPixmap != w.backgroundPixmap || oldBackPixel != w.backgroundPixel) {
		s.fillWindowBackgroundLocked(w, rect{0, 0, w.width, w.height})
		s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
		s.sendExposeLocked(w, rect{0, 0, w.width, w.height})
	}
}

func (s *Server) getWindowAttributes(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	rep := newReply(c.order, 12)
	rep.setType(1)
	rep.setData(w.backingStore)
	rep.setU32(8, w.visual)
	rep.setU16(12, uint16(w.class))
	rep.setU8(14, w.bitGravity)
	rep.setU8(15, w.winGravity)
	rep.setU32(16, w.backingPlanes)
	rep.setU32(20, w.backingPixel)
	if w.saveUnder {
		rep.setU8(24, 1)
	}
	if w.mapped {
		rep.setU8(25, 1)
	}
	state := byte(0)
	if w.mapped {
		if s.viewableLocked(w) {
			state = 2
		} else {
			state = 1
		}
	}
	rep.setU8(26, state)
	if w.overrideRedirect {
		rep.setU8(27, 1)
	}
	rep.setU32(28, w.colormap)
	extra := rep.extra()
	var allMask uint32
	for _, m := range w.eventMasks {
		allMask |= m
	}
	c.order.PutUint32(extra[0:], allMask)
	c.order.PutUint32(extra[4:], w.eventMaskFor(c))
	c.order.PutUint32(extra[8:], w.doNotPropagate)
	rep.setU32(4, 3)
	s.reply(c, seq, rep)
}

func (s *Server) viewableLocked(w *window) bool {
	for cur := w; cur != nil; cur = cur.parent {
		if !cur.mapped {
			return false
		}
	}
	return true
}

// topLevelLocked returns the top-level client ancestor of w, or nil. A
// window-manager frame is transparent here: the managed client window is the
// top-level window from the application's and presenter's point of view.
func (s *Server) topLevelLocked(w *window) *window {
	if w == nil || w == s.root {
		return nil
	}
	for cur := w; cur != nil; cur = cur.parent {
		if cur.parent == s.root {
			if cur.isFrame {
				return cur.frameClient
			}
			return cur
		}
	}
	return nil
}

// topLevelOriginLocked returns the root-window coordinates of w's content
// origin, accounting for any window-manager frames in the ancestor chain.
func (s *Server) topLevelOriginLocked(w *window) (int, int) {
	x, y := 0, 0
	for cur := w; cur != nil && cur != s.root; cur = cur.parent {
		x += cur.x + cur.borderWidth
		y += cur.y + cur.borderWidth
	}
	return x, y
}

// contentOffsetLocked returns the offset of w's content origin relative to the
// top-level window's content origin.
func (s *Server) contentOffsetLocked(w, top *window) (dx, dy int) {
	for cur := w; cur != nil && cur != top; cur = cur.parent {
		dx += cur.x + cur.borderWidth
		dy += cur.y + cur.borderWidth
	}
	return dx, dy
}

// markWindowDirtyLocked records a change in w's content rectangle r (window
// coordinates) as pending damage of the top-level window that presents it.
// commitLoop exposes the accumulated damage to the presenter once the drawing
// client pauses, so the UI never samples half of a toolkit's repaint.
func (s *Server) markWindowDirtyLocked(w *window, r rect) {
	top := s.topLevelLocked(w)
	if top == nil || r.empty() {
		return
	}
	dx, dy := s.contentOffsetLocked(w, top)
	tr := rect{r.X + dx, r.Y + dy, r.W, r.H}
	if top.host != nil {
		host := top.host
		ox, oy := s.popupDisplayOffsetLocked(top, host)
		s.markPendingDirtyLocked(host, rect{tr.X + ox, tr.Y + oy, tr.W, tr.H})
		return
	}
	if top.out == nil {
		return
	}
	s.markPendingDirtyLocked(top, tr)
}

func (s *Server) resizeWindowSurfaceLocked(w *window, width, height int, fillAll bool) {
	if w.class != 1 {
		w.width, w.height = width, height
		return
	}
	oldW, oldH := w.width, w.height
	w.width, w.height = width, height
	next := newSurface(width, height, 0)
	s.fillWindowBackgroundLockedRect(w, next, rect{0, 0, width, height})
	if w.surf != nil && !fillAll {
		copyW, copyH := min(oldW, width), min(oldH, height)
		for y := 0; y < copyH; y++ {
			copy(next.pix[y*width:], w.surf.pix[y*oldW:y*oldW+copyW])
		}
	}
	w.surf = next
}

// fillWindowBackgroundLockedRect fills dst with w's effective background rather
// than w.surf, used while replacing w.surf during a resize.
func (s *Server) fillWindowBackgroundLockedRect(w *window, dst *surface, r rect) {
	pix, color, ox, oy, ok := s.resolveWindowBackgroundLocked(w)
	if !ok {
		return
	}
	if pix != nil {
		for y := r.Y; y < r.Y+r.H; y++ {
			py := mod(y+oy, pix.h)
			for x := r.X; x < r.X+r.W; x++ {
				px := mod(x+ox, pix.w)
				dst.set(x, y, 0xff000000|(pix.pix[py*pix.w+px]&0xffffff))
			}
		}
		return
	}
	for y := r.Y; y < r.Y+r.H; y++ {
		for x := r.X; x < r.X+r.W; x++ {
			dst.set(x, y, color)
		}
	}
}

func (s *Server) destroyWindow(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	if wid == rootWindowID {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	s.destroyWindowLocked(c, w, true)
}

func (s *Server) destroySubwindows(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	for len(w.children) > 0 {
		s.destroyWindowLocked(c, w.children[0], true)
	}
}

func (s *Server) destroyWindowLocked(c *client, w *window, notify bool) {
	if w == nil || w == s.root {
		return
	}
	// A frame has no client of its own: destroying it tears down the managed
	// client window, which removes the frame with it.
	if w.isFrame {
		if w.frameClient != nil {
			s.destroyWindowLocked(c, w.frameClient, notify)
			return
		}
		if w.parent != nil {
			w.parent.children = removeWindow(w.parent.children, w)
		}
		delete(s.windows, w.id)
		return
	}
	for len(w.children) > 0 {
		s.destroyWindowLocked(c, w.children[0], notify)
	}
	parent := w.parent
	top := s.topLevelLocked(w)
	wasTop := top == w
	popupHost := w.host
	if wasTop && w.out != nil {
		delete(s.dirtyTops, w)
		w.outDirty, w.presentDirty = nil, nil
		w.updateQueued = false
		if w.mappedEventSent {
			w.mappedEventSent = false
			s.emitLocked(Event{Kind: EventDestroyed, Window: w.id})
		}
	}
	if parent != nil {
		parent.children = removeWindow(parent.children, w)
	}
	pointerTopGone := wasTop && s.pointerTop == w.id
	w.mapped = false
	if pointerTopGone {
		// The content window is closing; the pointer returns to the root.
		s.pointerTop = 0
		s.pointerTopX, s.pointerTopY = 0, 0
	}
	s.updatePointerCrossingLocked(notifyNormal)
	if pointerTopGone {
		s.pointerX, s.pointerY = 0, 0
		s.pointerButtons = 0
		s.pointerState = 0
	}
	if parent != nil && parent != s.root && s.viewableLocked(parent) {
		// Destroying a window can uncover siblings below it.
		s.updateVisibilityTreeLocked(parent)
	}
	if notify {
		s.sendDestroyNotifyLocked(w)
	}
	delete(s.windows, w.id)
	if w.frame != nil {
		frame := w.frame
		frame.frameClient = nil
		w.frame = nil
		if frame.parent != nil {
			frame.parent.children = removeWindow(frame.parent.children, frame)
		}
		delete(s.windows, frame.id)
		parent = nil
	}
	for atom, owner := range s.selectionOwner {
		if owner.client == w.client && owner.window == w.id {
			delete(s.selectionOwner, atom)
			s.sendSelectionClearLocked(atom, owner)
		}
	}
	if s.focus == w.id || s.windowInSubtreeLocked(s.focus, w) {
		s.focus = focusPointerRoot
	}
	if wasTop {
		if s.activeTop == w.id {
			s.activeTop = 0
		}
	}
	if popupHost != nil {
		w.host = nil
		s.invalidateHostLocked(popupHost)
	}
	if wasTop {
		s.releaseHostPopupsLocked(w)
	}
	if parent != nil && parent.class == 1 {
		oldRect := s.windowTopRectLocked(w)
		parentRect := s.windowTopRectLocked(parent)
		// Repaint the parent area the window covered.
		s.markWindowDirtyLocked(parent, rect{oldRect.X - parentRect.X, oldRect.Y - parentRect.Y, oldRect.W, oldRect.H})
		if notify && s.viewableLocked(parent) {
			s.sendExposeLocked(parent, rect{0, 0, parent.width, parent.height})
		}
	}
}

func removeWindow(list []*window, target *window) []*window {
	for i, child := range list {
		if child == target {
			return append(list[:i], list[i+1:]...)
		}
	}
	return list
}

func (s *Server) windowInSubtreeLocked(id uint32, root *window) bool {
	w := s.windows[id]
	if w == nil {
		return false
	}
	for cur := w; cur != nil; cur = cur.parent {
		if cur == root {
			return true
		}
	}
	return false
}

func (s *Server) reparentWindow(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	newParentID := r.u32()
	x, y := int(r.i16()), int(r.i16())
	w, ok := s.windows[wid]
	if !ok || wid == rootWindowID {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	newParent, ok := s.windows[newParentID]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, newParentID, 0, 0)
		return
	}
	if newParent == w || s.windowInSubtreeLocked(newParentID, w) {
		s.sendErrorLocked(c, seq, errBadMatch, 0, 0, 0)
		return
	}
	// Reparenting a mapped window removes it from its old place before adding
	// it back: a pointer inside it leaves to its old parent, and re-enters at
	// the new position after the move. Frames are transparent to clients, so
	// leaving a framed top-level returns the pointer to the root.
	if s.pointerWin != nil && (s.pointerWin == w || windowIsAncestor(w, s.pointerWin)) {
		target := w.parent
		if target == nil || target.isFrame {
			target = s.root
		}
		s.emitCrossingLocked(s.pointerWin, target, notifyNormal)
		s.pointerWin = target
	}
	if w.frame != nil {
		frame := w.frame
		frame.frameClient = nil
		w.frame = nil
		frame.children = removeWindow(frame.children, w)
		if frame.parent != nil {
			frame.parent.children = removeWindow(frame.parent.children, frame)
		}
		delete(s.windows, frame.id)
		w.parent = nil
	}
	oldParent := w.parent
	oldTop := s.topLevelLocked(w)
	oldHost := w.host
	if oldHost != nil {
		w.host = nil
	}
	if oldParent != nil {
		oldParent.children = removeWindow(oldParent.children, w)
	}
	w.parent, w.x, w.y = newParent, x, y
	newParent.children = append(newParent.children, w)
	s.sendReparentNotifyLocked(w, oldParent, newParent, x, y)
	s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
	if oldParent != nil {
		s.markWindowDirtyLocked(oldParent, rect{0, 0, oldParent.width, oldParent.height})
	}
	newTop := s.topLevelLocked(w)
	if oldHost != nil {
		s.invalidateHostLocked(oldHost)
	}
	if oldTop == w && newTop != w {
		if s.pointerTop == w.id {
			s.pointerTop = 0
			s.pointerTopX, s.pointerTopY = 0, 0
		}
		if w.out != nil {
			delete(s.dirtyTops, w)
			w.outDirty, w.presentDirty = nil, nil
			w.updateQueued = false
			if w.mappedEventSent {
				w.mappedEventSent = false
				// The window stopped being a top-level window.
				s.emitLocked(Event{Kind: EventUnmapped, Window: w.id})
			}
		}
		s.releaseHostPopupsLocked(w)
	}
	if oldParent != nil && oldParent != s.root {
		s.updateVisibilityTreeLocked(oldParent)
	}
	if newParent != s.root {
		s.updateVisibilityTreeLocked(newParent)
	}
	if s.viewableLocked(w) {
		s.updateVisibilityTreeLocked(w)
	} else {
		s.clearVisibilityLocked(w)
	}
	if s.viewableLocked(w) {
		s.syncTopLevelPresentationLocked(w, oldParent)
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

// syncTopLevelPresentationLocked reconciles a window's top-level presentation
// after it was reparented.
func (s *Server) syncTopLevelPresentationLocked(w *window, oldParent *window) {
	if oldParent != nil && !oldParent.isFrame && oldParent.parent == s.root && oldParent.mapped {
		s.markWindowDirtyLocked(oldParent, rect{0, 0, oldParent.width, oldParent.height})
	}
	if top := s.topLevelLocked(w); top != nil {
		if top.mapped {
			s.ensureTopSurfaceLocked(top)
		}
	}
}

// shouldFrameLocked reports whether mapping w must go through a window-manager
// frame. Override-redirect windows stay direct root children, like popups and
// menus managed by the client itself.
func (s *Server) shouldFrameLocked(w *window) bool {
	return w != nil && w != s.root && w.parent == s.root && !w.isFrame &&
		w.id != wmCheckWindowID && w.class == 1 && w.client != nil && !w.overrideRedirect
}

// frameTopLevelLocked reparents a client top-level window into a decorative
// frame under the root. The frame has no borders or surface: the Motty content
// window provides the title bar outside the X screen.
func (s *Server) frameTopLevelLocked(w *window) {
	if w.frame != nil || !s.shouldFrameLocked(w) {
		return
	}
	id := s.nextFrameID
	s.nextFrameID++
	frame := &window{
		id: id, parent: s.root, x: w.x, y: w.y,
		width: w.width + 2*w.borderWidth, height: w.height + 2*w.borderWidth,
		depth: w.depth, class: 1, visual: w.visual, colormap: w.colormap,
		props: make(map[uint32]property), eventMasks: make(map[*client]uint32),
		isFrame: true, frameClient: w,
	}
	replaced := false
	for i, child := range s.root.children {
		if child == w {
			s.root.children[i] = frame
			replaced = true
			break
		}
	}
	if !replaced {
		s.root.children = append(s.root.children, frame)
	}
	s.windows[id] = frame
	w.parent = frame
	w.x, w.y = 0, 0
	w.frame = frame
	frame.children = []*window{w}
	s.sendReparentNotifyLocked(w, s.root, frame, 0, 0)
}

func (s *Server) mapWindow(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	if w == s.root {
		return
	}
	if w.mapped {
		return
	}
	if s.shouldFrameLocked(w) {
		s.frameTopLevelLocked(w)
	}
	w.mapped = true
	if w.frame != nil {
		w.frame.mapped = true
		s.sendMapNotifyLocked(w.frame)
	}
	s.sendMapNotifyLocked(w)
	if s.viewableLocked(w) {
		s.updateVisibilityTreeLocked(w)
		if p := w.parent; p != nil && p != s.root && s.viewableLocked(p) {
			s.updateVisibilityTreeLocked(p)
		}
	}
	if s.topLevelLocked(w) == w {
		s.applyInitialNetWMStateLocked(w)
	}
	if s.viewableLocked(w) {
		top := s.topLevelLocked(w)
		if top == w {
			s.mapTopLevelLocked(w)
		} else if top != nil {
			s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
		}
		s.sendExposeTreeLocked(w)
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

// Decide presentation before queuing the first frame. Both MapWindow and
// MapSubwindows must avoid opening a native window for a hosted popup or an
// InputOnly window.
func (s *Server) mapTopLevelLocked(w *window) {
	if w == nil || w.class != 1 {
		return
	}
	if host := s.popupHostForLocked(w); host != nil {
		s.setPopupHostLocked(w, host)
		return
	}
	// A remapped content window has a new presenter even at the old size.
	w.presentW, w.presentH = 0, 0
	s.ensureTopSurfaceLocked(w)
	if !s.isOverridePopupLocked(w) {
		s.adoptOrphanPopupsLocked()
	}
}

func (s *Server) ensureTopSurfaceLocked(w *window) {
	if w == nil || w.class != 1 {
		return
	}
	if w.host != nil {
		s.invalidateHostLocked(w.host)
		return
	}
	if w.out == nil || w.out.w != w.width || w.out.h != w.height {
		w.out = newSurface(w.width, w.height, 0)
		w.presentW, w.presentH = 0, 0
		w.presentDirty = w.presentDirty[:0]
	}
	w.updateQueued = false
	s.markPendingDirtyLocked(w, rect{0, 0, w.width, w.height})
}

func (s *Server) mapSubwindows(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	for _, child := range append([]*window(nil), w.children...) {
		if !child.mapped {
			child.mapped = true
			s.sendMapNotifyLocked(child)
			if s.viewableLocked(child) {
				s.updateVisibilityTreeLocked(child)
			}
			if s.topLevelLocked(child) == child {
				s.applyInitialNetWMStateLocked(child)
			}
			if s.viewableLocked(child) {
				top := s.topLevelLocked(child)
				if top == child {
					s.mapTopLevelLocked(child)
				} else if top != nil {
					s.markWindowDirtyLocked(child, rect{0, 0, child.width, child.height})
				}
				s.sendExposeTreeLocked(child)
			}
		}
	}
	if s.viewableLocked(w) {
		s.updateVisibilityTreeLocked(w)
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

func (s *Server) unmapWindow(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	if w == s.root || !w.mapped {
		return
	}
	w.mapped = false
	if w.frame != nil {
		w.frame.mapped = false
	}
	if w.host != nil {
		s.setPopupHostLocked(w, nil)
	}
	if s.topLevelLocked(w) == w && s.pointerTop == w.id {
		s.pointerTop = 0
		s.pointerTopX, s.pointerTopY = 0, 0
	}
	s.updatePointerCrossingLocked(notifyNormal)
	s.clearVisibilityLocked(w)
	s.sendUnmapNotifyLocked(w)
	if p := w.parent; p != nil && p != s.root {
		s.updateVisibilityTreeLocked(p)
	}
	top := s.topLevelLocked(w)
	if top == w {
		if w.out != nil {
			delete(s.dirtyTops, w)
			w.outDirty, w.presentDirty = nil, nil
			w.updateQueued = false
			if w.mappedEventSent {
				w.mappedEventSent = false
				s.emitLocked(Event{Kind: EventUnmapped, Window: w.id})
			}
		}
		s.releaseHostPopupsLocked(w)
	} else if top != nil {
		s.markWindowDirtyLocked(top, rect{0, 0, top.width, top.height})
	}
	if w.parent != nil && !w.parent.isFrame && w.parent.class == 1 && s.viewableLocked(w.parent) {
		wr := s.windowTopRectLocked(w)
		pr := s.windowTopRectLocked(w.parent)
		s.sendExposeLocked(w.parent, rect{wr.X - pr.X, wr.Y - pr.Y, wr.W, wr.H})
	}
}

func (s *Server) unmapSubwindows(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	for _, child := range append([]*window(nil), w.children...) {
		if child.mapped {
			child.mapped = false
			if child.frame != nil {
				child.frame.mapped = false
			}
			if child.host != nil {
				s.setPopupHostLocked(child, nil)
			}
			if s.pointerTop == child.id {
				s.pointerTop = 0
				s.pointerTopX, s.pointerTopY = 0, 0
			}
			s.clearVisibilityLocked(child)
			s.sendUnmapNotifyLocked(child)
			top := s.topLevelLocked(child)
			if top == child && child.out != nil {
				delete(s.dirtyTops, child)
				child.outDirty, child.presentDirty = nil, nil
				child.updateQueued = false
				if child.mappedEventSent {
					child.mappedEventSent = false
					s.emitLocked(Event{Kind: EventUnmapped, Window: child.id})
				}
			} else if top != nil {
				s.markWindowDirtyLocked(top, rect{0, 0, top.width, top.height})
			}
			if top == child {
				s.releaseHostPopupsLocked(child)
			}
		}
	}
	if s.viewableLocked(w) {
		s.updateVisibilityTreeLocked(w)
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

// ResizeWindow resizes a top-level window on behalf of the presenter, as a
// window manager would when the user resizes the Motty window. The client
// receives ConfigureNotify and Exposure like any other configure.
func (s *Server) ResizeWindow(id uint32, width, height int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, ok := s.windows[id]
	if !ok || s.topLevelLocked(w) != w || !surfaceSizeOK(width, height) {
		return
	}
	if w.width == width && w.height == height {
		return
	}
	s.resizeWindowSurfaceLocked(w, width, height, false)
	if w.frame != nil {
		w.frame.width, w.frame.height = width+2*w.borderWidth, height+2*w.borderWidth
	}
	s.sendConfigureNotifyLocked(w, w.x, w.y, width, height, w.borderWidth)
	if w.mapped {
		s.ensureTopSurfaceLocked(w)
		s.markWindowDirtyLocked(w, rect{0, 0, width, height})
		s.commitTopLocked(w)
		s.sendExposeLocked(w, rect{0, 0, width, height})
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

func (s *Server) configureWindow(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	mask := r.u16()
	r.u16()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	if w == s.root {
		s.sendErrorLocked(c, seq, errBadMatch, 0, 0, 0)
		return
	}
	oldX, oldY, oldW, oldH := w.x, w.y, w.width, w.height
	newX, newY, newW, newH := oldX, oldY, oldW, oldH
	newBorder := w.borderWidth
	var sibling uint32
	var stackMode uint32
	hasStack := false
	var values []uint32
	order := []uint16{configX, configY, configWidth, configHeight, configBorderWidth, configSibling, configStackMode}
	valueCount := 0
	for _, bit := range order {
		if mask&bit != 0 {
			valueCount++
		}
	}
	for i := 0; i < valueCount; i++ {
		values = append(values, r.u32())
	}
	idx := 0
	if mask&configX != 0 {
		newX = int(int32(values[idx]))
		idx++
	}
	if mask&configY != 0 {
		newY = int(int32(values[idx]))
		idx++
	}
	if mask&configWidth != 0 {
		newW = int(values[idx])
		idx++
	}
	if mask&configHeight != 0 {
		newH = int(values[idx])
		idx++
	}
	if mask&configBorderWidth != 0 {
		newBorder = int(values[idx])
		idx++
	}
	if mask&configSibling != 0 {
		sibling = values[idx]
		idx++
	}
	if mask&configStackMode != 0 {
		stackMode = values[idx]
		hasStack = true
		idx++
	}
	if newW <= 0 || newH <= 0 || newBorder < 0 || newBorder > 32767 || w.class == 1 && !surfaceSizeOK(newW, newH) {
		s.sendErrorLocked(c, seq, errBadValue, 0, 0, 0)
		return
	}
	if w.frame != nil {
		s.configureFramedWindowLocked(w, mask, newX, newY, newW, newH, newBorder, sibling, stackMode, hasStack)
		return
	}
	oldRectInTop := s.windowTopRectLocked(w)
	w.x, w.y = newX, newY
	if newW != oldW || newH != oldH {
		s.resizeWindowSurfaceLocked(w, newW, newH, false)
		if w.out != nil {
			s.ensureTopSurfaceLocked(w)
		}
	}
	w.borderWidth = newBorder
	siblingParent := w.parent
	if hasStack && siblingParent != nil {
		siblingParent.children = removeWindow(siblingParent.children, w)
		insert := -1
		if sibling != 0 {
			for i, child := range siblingParent.children {
				if child.id == sibling {
					insert = i
					break
				}
			}
		}
		if sibling == 0 || insert < 0 {
			if sibling == 0 {
				insert = 0
			} else {
				insert = len(siblingParent.children)
			}
		}
		switch stackMode {
		case 1: // Above
			if sibling == 0 {
				siblingParent.children = append(siblingParent.children, w)
			} else {
				insert++
				if insert > len(siblingParent.children) {
					insert = len(siblingParent.children)
				}
				siblingParent.children = append(siblingParent.children, nil)
				copy(siblingParent.children[insert+1:], siblingParent.children[insert:])
				siblingParent.children[insert] = w
			}
		case 2: // Below
			siblingParent.children = append(siblingParent.children, nil)
			copy(siblingParent.children[insert+1:], siblingParent.children[insert:])
			siblingParent.children[insert] = w
		case 3: // TopIf
			siblingParent.children = append(siblingParent.children, w)
		case 4: // BottomIf
			siblingParent.children = append([]*window{w}, siblingParent.children...)
		case 5: // Opposite
			siblingParent.children = append(siblingParent.children, w)
		default:
			siblingParent.children = append(siblingParent.children, w)
		}
	}
	s.sendConfigureNotifyLocked(w, newX, newY, newW, newH, newBorder)
	top := s.topLevelLocked(w)
	if top != nil && top.host != nil && s.viewableLocked(top) {
		// A hosted popup moved or resized: both its old and new place in the
		// host need recompositing.
		s.invalidateHostLocked(top.host)
	} else if top != nil {
		if top == w && w.mapped && w.out != nil {
			s.ensureTopSurfaceLocked(w)
		}
		newRect := s.windowTopRectLocked(w)
		if oldRectInTop != newRect && s.viewableLocked(top) {
			// Old and new positions both need recompositing.
			s.markWindowDirtyLocked(top, rect{0, 0, top.width, top.height})
		} else if s.viewableLocked(w) {
			s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
		}
	}
	if top != nil && (newW != oldW || newH != oldH) {
		s.sendExposeLocked(w, rect{0, 0, newW, newH})
	}
	if p := w.parent; p != nil && p != s.root && s.viewableLocked(p) {
		// Restacking or resizing w can uncover or cover its siblings.
		s.updateVisibilityTreeLocked(p)
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

// configureFramedWindowLocked applies a client configure request to a managed
// top-level window. Position requests address the frame in root coordinates,
// while the client window always sits at the frame origin (zero decorations).
func (s *Server) configureFramedWindowLocked(w *window, mask uint16, newX, newY, newW, newH, newBorder int, sibling uint32, stackMode uint32, hasStack bool) {
	f := w.frame
	oldW, oldH := w.width, w.height
	if mask&configX != 0 {
		f.x = newX
	}
	if mask&configY != 0 {
		f.y = newY
	}
	w.x, w.y = 0, 0
	w.borderWidth = newBorder
	f.width = newW + 2*newBorder
	f.height = newH + 2*newBorder
	if newW != oldW || newH != oldH {
		s.resizeWindowSurfaceLocked(w, newW, newH, false)
		if w.out != nil {
			s.ensureTopSurfaceLocked(w)
		}
	}
	if hasStack && f.parent != nil {
		s.stackWindowLocked(f, sibling, stackMode)
	}
	s.sendConfigureNotifyLocked(w, 0, 0, newW, newH, newBorder)
	if w.mapped && (w.out != nil || w.host != nil) {
		// A hosted frame move, resize or restack can expose the old position.
		s.ensureTopSurfaceLocked(w)
		if newW != oldW || newH != oldH {
			s.sendExposeLocked(w, rect{0, 0, newW, newH})
		}
	}
	s.updatePointerCrossingLocked(notifyNormal)
}

func (s *Server) stackWindowLocked(w *window, sibling uint32, stackMode uint32) {
	parent := w.parent
	if parent == nil {
		return
	}
	if sibling != 0 {
		if sw, ok := s.windows[sibling]; ok {
			if sw.frame != nil {
				sibling = sw.frame.id
			} else if sw.isFrame {
				sibling = sw.id
			}
		}
	}
	parent.children = removeWindow(parent.children, w)
	insert := -1
	if sibling != 0 && sibling != w.id {
		for i, child := range parent.children {
			if child.id == sibling {
				insert = i
				break
			}
		}
	}
	if insert < 0 {
		if sibling == 0 {
			insert = 0
		} else {
			insert = len(parent.children)
		}
	}
	switch stackMode {
	case 1: // Above
		if sibling == 0 {
			parent.children = append(parent.children, w)
		} else {
			insert++
			if insert > len(parent.children) {
				insert = len(parent.children)
			}
			parent.children = append(parent.children, nil)
			copy(parent.children[insert+1:], parent.children[insert:])
			parent.children[insert] = w
		}
	case 2: // Below
		parent.children = append(parent.children, nil)
		copy(parent.children[insert+1:], parent.children[insert:])
		parent.children[insert] = w
	case 3: // TopIf
		parent.children = append(parent.children, w)
	case 4: // BottomIf
		parent.children = append([]*window{w}, parent.children...)
	case 5: // Opposite
		parent.children = append(parent.children, w)
	default:
		parent.children = append(parent.children, w)
	}
}

func (s *Server) circulateWindow(c *client, seq uint16, r *requestReader) {
	// Accept and ignore stacking requests.
	_ = r.u32()
	r.u8()
}

// windowTopRectLocked returns a window's outer rectangle relative to the
// top-level window's content origin (including the window's border).
func (s *Server) windowTopRectLocked(w *window) rect {
	if w == s.root {
		return rect{0, 0, s.width, s.height}
	}
	top := s.topLevelLocked(w)
	if top == nil {
		return rect{}
	}
	dx, dy := s.contentOffsetLocked(w, top)
	return rect{dx - w.borderWidth, dy - w.borderWidth, w.width + 2*w.borderWidth, w.height + 2*w.borderWidth}
}

func (s *Server) getGeometry(c *client, seq uint16, r *requestReader) {
	id := r.u32()
	if w, ok := s.windows[id]; ok {
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setData(w.depth)
		rep.setU32(8, rootWindowID)
		rep.setU16(12, uint16(int16(w.x)))
		rep.setU16(14, uint16(int16(w.y)))
		rep.setU16(16, uint16(w.width))
		rep.setU16(18, uint16(w.height))
		rep.setU16(20, uint16(w.borderWidth))
		s.reply(c, seq, rep)
		return
	}
	if p, ok := s.pixmaps[id]; ok {
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setData(p.depth)
		rep.setU32(8, rootWindowID)
		rep.setU16(16, uint16(p.surf.w))
		rep.setU16(18, uint16(p.surf.h))
		s.reply(c, seq, rep)
		return
	}
	s.sendErrorLocked(c, seq, errBadDrawable, id, 0, 0)
}

func (s *Server) queryTree(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	extra := 4 * len(w.children)
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setU32(8, rootWindowID)
	parent := uint32(0)
	if w.parent != nil {
		parent = w.parent.id
	}
	rep.setU32(12, parent)
	rep.setU16(16, uint16(len(w.children)))
	rep.setU32(4, uint32(extra/4))
	data := rep.extra()
	for i, child := range w.children {
		c.order.PutUint32(data[i*4:], child.id)
	}
	s.reply(c, seq, rep)
}

func (s *Server) internAtom(c *client, seq uint16, r *requestReader) {
	onlyIfExists := c.dataByte != 0
	length := int(r.u16())
	r.u16()
	nameBytes := r.take(length)
	if len(nameBytes) != length {
		s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
		return
	}
	name := string(nameBytes)
	atom, ok := s.atomNames[name]
	if !ok && !onlyIfExists {
		atom = s.internLocked(name)
		ok = true
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	if ok {
		rep.setU32(8, atom)
	}
	s.reply(c, seq, rep)
}

func (s *Server) internLocked(name string) uint32 {
	if atom, ok := s.atomNames[name]; ok {
		return atom
	}
	atom := uint32(len(s.atoms) + 1)
	s.atoms = append(s.atoms, name)
	s.atomNames[name] = atom
	return atom
}

func (s *Server) atomName(atom uint32) string {
	if atom == 0 || int(atom) > len(s.atoms) {
		return ""
	}
	return s.atoms[atom-1]
}

func (s *Server) getAtomName(c *client, seq uint16, r *requestReader) {
	atom := r.u32()
	if atom == 0 || int(atom) > len(s.atoms) {
		s.sendErrorLocked(c, seq, errBadAtom, atom, 0, 0)
		return
	}
	name := s.atoms[atom-1]
	extra := pad4(len(name))
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setU16(8, uint16(len(name)))
	rep.setU32(4, uint32(len(name)/4))
	if extra > 0 {
		rep.setU32(4, uint32(extra/4))
	}
	copy(rep.extra(), name)
	s.reply(c, seq, rep)
}

// canonicalPropertyData converts a property value to little-endian canonical
// form for formats 16 and 32.
func canonicalPropertyData(data []byte, format byte, order binary.ByteOrder) []byte {
	if format == 8 {
		return append([]byte(nil), data...)
	}
	out := make([]byte, len(data))
	if format == 16 {
		for i := 0; i+2 <= len(data); i += 2 {
			binary.LittleEndian.PutUint16(out[i:], order.Uint16(data[i:]))
		}
		return out
	}
	for i := 0; i+4 <= len(data); i += 4 {
		binary.LittleEndian.PutUint32(out[i:], order.Uint32(data[i:]))
	}
	return out
}

func externalPropertyData(data []byte, format byte, order binary.ByteOrder) []byte {
	if format == 8 || order == binary.LittleEndian {
		return data
	}
	out := make([]byte, len(data))
	if format == 16 {
		for i := 0; i+2 <= len(data); i += 2 {
			order.PutUint16(out[i:], binary.LittleEndian.Uint16(data[i:]))
		}
		return out
	}
	for i := 0; i+4 <= len(data); i += 4 {
		order.PutUint32(out[i:], binary.LittleEndian.Uint32(data[i:]))
	}
	return out
}

func (s *Server) changeProperty(c *client, seq uint16, r *requestReader) {
	mode := c.dataByte
	wid := r.u32()
	propertyAtom := r.u32()
	typeAtom := r.u32()
	format := r.u8()
	r.take(3)
	length := int(r.u32())
	if format != 8 && format != 16 && format != 32 {
		s.sendErrorLocked(c, seq, errBadValue, uint32(format), 0, 0)
		return
	}
	if typeAtom == 0 {
		s.sendErrorLocked(c, seq, errBadAtom, 0, 0, 0)
		return
	}
	if propertyAtom == 0 {
		s.sendErrorLocked(c, seq, errBadAtom, 0, 0, 0)
		return
	}
	if length < 0 || uint64(length)*uint64(format/8) > uint64(r.remaining()) {
		s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
		return
	}
	units := length * int(format/8)
	data := r.take(pad4(units))
	if len(data) < units {
		s.sendErrorLocked(c, seq, errBadLength, 0, 0, 0)
		return
	}
	data = canonicalPropertyData(data[:units], format, c.order)
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	existing, exists := w.props[propertyAtom]
	switch mode {
	case 0: // Replace
		w.props[propertyAtom] = property{typ: typeAtom, format: format, data: data}
	case 1: // Prepend
		if exists && existing.format == format {
			merged := append(append([]byte(nil), data...), existing.data...)
			w.props[propertyAtom] = property{typ: typeAtom, format: format, data: merged}
		} else {
			w.props[propertyAtom] = property{typ: typeAtom, format: format, data: data}
		}
	case 2: // Append
		if exists && existing.format == format {
			merged := append(append([]byte(nil), existing.data...), data...)
			w.props[propertyAtom] = property{typ: typeAtom, format: format, data: merged}
		} else {
			w.props[propertyAtom] = property{typ: typeAtom, format: format, data: data}
		}
	default:
		s.sendErrorLocked(c, seq, errBadValue, uint32(mode), 0, 0)
		return
	}
	s.propertyChangedLocked(w, propertyAtom, false)
}

func (s *Server) propertyChangedLocked(w *window, atom uint32, deleted bool) {
	now := s.nowLocked()
	state := byte(0)
	if deleted {
		state = 1
	}
	s.sendPropertyNotifyLocked(w, atom, state, now)
	if s.topLevelLocked(w) == w {
		s.updateWindowTitleLocked(w)
		if !w.mapped || w.overrideRedirect {
			return
		}
		switch atom {
		case atomWMHints, s.atomMotifWMHints, s.atomNames["WM_TRANSIENT_FOR"], s.atomNames["WM_PROTOCOLS"]:
			if host := s.transientPopupHostLocked(w); host != w.host {
				s.setPopupHostLocked(w, host)
				s.updatePointerCrossingLocked(notifyNormal)
			}
		}
	}
}

func (s *Server) deleteProperty(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	atom := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	if _, exists := w.props[atom]; exists {
		delete(w.props, atom)
		s.propertyChangedLocked(w, atom, true)
	}
}

func (s *Server) getProperty(c *client, seq uint16, r *requestReader) {
	deleteProp := c.dataByte != 0
	wid := r.u32()
	propertyAtom := r.u32()
	typeAtom := r.u32()
	longOffset := int(r.u32()) * 4
	longLength := int(r.u32())
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	prop, exists := w.props[propertyAtom]
	if !exists {
		rep := newReply(c.order, 0)
		rep.setType(1)
		s.reply(c, seq, rep)
		return
	}
	if typeAtom != 0 && typeAtom != prop.typ {
		rep := newReply(c.order, 0)
		rep.setType(1)
		rep.setData(prop.format)
		rep.setU32(8, prop.typ)
		s.reply(c, seq, rep)
		return
	}
	data := prop.data
	if deleteProp {
		delete(w.props, propertyAtom)
		s.propertyChangedLocked(w, propertyAtom, true)
	}
	bytesAfter := 0
	if longOffset >= len(data) {
		data = nil
	} else {
		data = data[longOffset:]
	}
	unit := int(prop.format) / 8
	if longLength != 0 {
		// long-length is in 32-bit units, independent of the property's
		// format (X11 protocol, GetProperty).
		byteLength := longLength * 4
		if byteLength < len(data) {
			bytesAfter = len(data) - byteLength
			data = data[:byteLength]
		}
	}
	data = data[:len(data)/unit*unit]
	extra := pad4(len(data))
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setData(prop.format)
	rep.setU32(8, prop.typ)
	rep.setU32(12, uint32(bytesAfter))
	rep.setU32(16, uint32(len(data)/unit))
	copy(rep.extra(), externalPropertyData(data, prop.format, c.order))
	s.reply(c, seq, rep)
}

func (s *Server) listProperties(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	extra := 4 * len(w.props)
	rep := newReply(c.order, extra)
	rep.setType(1)
	rep.setU16(8, uint16(len(w.props)))
	rep.setU32(4, uint32(extra/4))
	data := rep.extra()
	i := 0
	for atom := range w.props {
		c.order.PutUint32(data[i*4:], atom)
		i++
	}
	s.reply(c, seq, rep)
}

func (s *Server) rotateProperties(c *client, seq uint16, r *requestReader) {
	wid := r.u32()
	count := int(r.u16())
	delta := int(r.i16())
	atoms := make([]uint32, count)
	for i := range atoms {
		atoms[i] = r.u32()
	}
	w, ok := s.windows[wid]
	if !ok {
		s.sendErrorLocked(c, seq, errBadWindow, wid, 0, 0)
		return
	}
	present := make([]uint32, 0, count)
	for _, atom := range atoms {
		if _, ok := w.props[atom]; ok {
			present = append(present, atom)
		}
	}
	if len(present) == 0 {
		return
	}
	values := make([]property, len(present))
	for i, atom := range present {
		values[i] = w.props[atom]
	}
	delta = ((delta % len(present)) + len(present)) % len(present)
	for i, atom := range present {
		w.props[atom] = values[(i-delta+len(values))%len(values)]
	}
	for _, atom := range present {
		s.propertyChangedLocked(w, atom, false)
	}
}

// updateWindowTitleLocked refreshes a top-level window's title and close
// protocol state from its properties.
func (s *Server) updateWindowTitleLocked(w *window) {
	title := ""
	netName := s.atomNames["_NET_WM_NAME"]
	utf8Atom := s.atomNames["UTF8_STRING"]
	if prop, ok := w.props[netName]; ok && prop.format == 8 && (utf8Atom == 0 || prop.typ == utf8Atom) {
		title = strings.TrimRight(string(prop.data), "\x00")
	}
	if title == "" {
		if prop, ok := w.props[atomWMName]; ok && prop.format == 8 {
			title = strings.TrimRight(string(prop.data), "\x00")
		}
	}
	protocols := s.atomNames["WM_PROTOCOLS"]
	deleteAtom := s.atomNames["WM_DELETE_WINDOW"]
	takeFocusAtom := s.atomNames["WM_TAKE_FOCUS"]
	canDelete := false
	takeFocus := false
	if prop, ok := w.props[protocols]; ok && prop.format == 32 {
		for i := 0; i+4 <= len(prop.data); i += 4 {
			atom := binary.LittleEndian.Uint32(prop.data[i:])
			if deleteAtom != 0 && atom == deleteAtom {
				canDelete = true
			}
			if takeFocusAtom != 0 && atom == takeFocusAtom {
				takeFocus = true
			}
		}
	}
	noInput := false
	if prop, ok := w.props[atomWMHints]; ok && prop.format == 32 && len(prop.data) >= 8 {
		flags := binary.LittleEndian.Uint32(prop.data[0:])
		input := binary.LittleEndian.Uint32(prop.data[4:])
		if flags&1 != 0 && input == 0 {
			noInput = true
		}
	}
	changed := title != w.title || canDelete != w.deleteProtocol
	w.title, w.deleteProtocol = title, canDelete
	w.takeFocusProtocol, w.noInputHint = takeFocus, noInput
	if changed && s.topLevelLocked(w) == w && w.out != nil {
		s.emitLocked(Event{Kind: EventUpdated, Window: w.id})
	}
}

// Event helpers. They are defined here because window operations generate most
// structure events.

func (w *window) eventMaskFor(c *client) uint32 {
	if w == nil || c == nil {
		return 0
	}
	return w.eventMasks[c]
}

func (w *window) setEventMask(c *client, mask uint32) {
	if w == nil || c == nil {
		return
	}
	if w.eventMasks == nil {
		w.eventMasks = make(map[*client]uint32)
	}
	if mask == 0 {
		delete(w.eventMasks, c)
	} else {
		w.eventMasks[c] = mask
	}
}

func (w *window) eventMaskAny(mask uint32) bool {
	if w == nil {
		return false
	}
	for _, m := range w.eventMasks {
		if m&mask != 0 {
			return true
		}
	}
	return false
}

// sendToSelectedLocked sends an event built by build to every client that
// selected mask on w.
func (s *Server) sendToSelectedLocked(w *window, mask uint32, build func(*client) []byte) {
	if w == nil {
		return
	}
	for c := range s.clients {
		if w.eventMaskFor(c)&mask != 0 {
			if pkt := build(c); pkt != nil {
				c.send(pkt)
			}
		}
	}
}

func (s *Server) sendCreateNotifyLocked(w *window) {
	parent := w.parent
	if parent == nil {
		return
	}
	s.sendToSelectedLocked(parent, maskSubstructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evCreateNotify, c.seq)
		c.order.PutUint32(ev[4:], parent.id)
		c.order.PutUint32(ev[8:], w.id)
		c.order.PutUint16(ev[12:], uint16(int16(w.x)))
		c.order.PutUint16(ev[14:], uint16(int16(w.y)))
		c.order.PutUint16(ev[16:], uint16(w.width))
		c.order.PutUint16(ev[18:], uint16(w.height))
		c.order.PutUint16(ev[20:], uint16(w.borderWidth))
		if w.overrideRedirect {
			ev[22] = 1
		}
		return ev
	})
}

func (s *Server) sendDestroyNotifyLocked(w *window) {
	s.sendToSelectedLocked(w, maskStructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evDestroyNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		return ev
	})
	s.sendToSelectedLocked(w.parent, maskSubstructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evDestroyNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		return ev
	})
}

func (s *Server) sendMapNotifyLocked(w *window) {
	s.sendToSelectedLocked(w, maskStructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evMapNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		if w.overrideRedirect {
			ev[12] = 1
		}
		return ev
	})
	s.sendToSelectedLocked(w.parent, maskSubstructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evMapNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		if w.overrideRedirect {
			ev[12] = 1
		}
		return ev
	})
}

func (s *Server) sendUnmapNotifyLocked(w *window) {
	s.sendToSelectedLocked(w, maskStructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evUnmapNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		return ev
	})
	s.sendToSelectedLocked(w.parent, maskSubstructureNotify, func(c *client) []byte {
		ev := eventPacket(c.order, evUnmapNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		return ev
	})
}

func (s *Server) sendReparentNotifyLocked(w, oldParent, newParent *window, x, y int) {
	build := func(c *client) []byte {
		ev := eventPacket(c.order, evReparentNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		if newParent != nil {
			c.order.PutUint32(ev[12:], newParent.id)
		}
		c.order.PutUint16(ev[16:], uint16(int16(x)))
		c.order.PutUint16(ev[18:], uint16(int16(y)))
		if w.overrideRedirect {
			ev[20] = 1
		}
		return ev
	}
	s.sendToSelectedLocked(w, maskStructureNotify, build)
	s.sendToSelectedLocked(oldParent, maskSubstructureNotify, build)
	if newParent != oldParent {
		s.sendToSelectedLocked(newParent, maskSubstructureNotify, build)
	}
}

func (s *Server) sendConfigureNotifyLocked(w *window, x, y, width, height, borderWidth int) {
	var above uint32
	if w.parent != nil {
		for i, child := range w.parent.children {
			if child == w {
				if i+1 < len(w.parent.children) {
					above = w.parent.children[i+1].id
				}
				break
			}
		}
	}
	build := func(c *client) []byte {
		ev := eventPacket(c.order, evConfigureNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], w.id)
		c.order.PutUint32(ev[12:], above)
		c.order.PutUint16(ev[16:], uint16(int16(x)))
		c.order.PutUint16(ev[18:], uint16(int16(y)))
		c.order.PutUint16(ev[20:], uint16(width))
		c.order.PutUint16(ev[22:], uint16(height))
		c.order.PutUint16(ev[24:], uint16(borderWidth))
		if w.overrideRedirect {
			ev[26] = 1
		}
		return ev
	}
	s.sendToSelectedLocked(w, maskStructureNotify, build)
	s.sendToSelectedLocked(w.parent, maskSubstructureNotify, build)
}

func (s *Server) sendPropertyNotifyLocked(w *window, atom uint32, state byte, tm uint32) {
	s.sendToSelectedLocked(w, maskPropertyChange, func(c *client) []byte {
		ev := eventPacket(c.order, evPropertyNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint32(ev[8:], atom)
		c.order.PutUint32(ev[12:], tm)
		ev[16] = state
		return ev
	})
}

// sendExposeLocked sends an Expose event for rectangle r (window coordinates).
func (s *Server) sendExposeLocked(w *window, r rect) {
	if w == nil || r.empty() {
		return
	}
	s.sendToSelectedLocked(w, maskExposure, func(c *client) []byte {
		ev := eventPacket(c.order, evExpose, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		c.order.PutUint16(ev[8:], uint16(r.X))
		c.order.PutUint16(ev[10:], uint16(r.Y))
		c.order.PutUint16(ev[12:], uint16(r.W))
		c.order.PutUint16(ev[14:], uint16(r.H))
		c.order.PutUint16(ev[16:], 0) // count
		return ev
	})
}

func (s *Server) sendExposeTreeLocked(w *window) {
	if w.class == 1 {
		s.sendExposeLocked(w, rect{0, 0, w.width, w.height})
	}
	for _, child := range w.children {
		if child.mapped && s.viewableLocked(child) {
			s.sendExposeTreeLocked(child)
		}
	}
}
