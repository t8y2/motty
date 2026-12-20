package x11

// Crossing event modes and details (X11 protocol, EnterNotify/LeaveNotify).
const (
	notifyNormal = 0
	notifyGrab   = 1
	notifyUngrab = 2
)

const (
	notifyAncestor         = 0
	notifyVirtual          = 1
	notifyInferior         = 2
	notifyNonlinear        = 3
	notifyNonlinearVirtual = 4
)

// Crossing event flags (Xproto.h ELFlagFocus, ELFlagSameScreen).
const (
	crossingFlagFocus      = 1 << 0
	crossingFlagSameScreen = 1 << 1
)

// windowIsAncestor reports whether a is a proper ancestor of b in the server's
// window tree. Frames are part of the tree; they have no client and select no
// events, so they take part in the walk without receiving anything.
func windowIsAncestor(a, b *window) bool {
	if a == nil || b == nil {
		return false
	}
	for cur := b.parent; cur != nil; cur = cur.parent {
		if cur == a {
			return true
		}
	}
	return false
}

// windowCommonAncestor returns the nearest proper ancestor of both a and b.
func windowCommonAncestor(a, b *window) *window {
	for cur := a.parent; cur != nil; cur = cur.parent {
		if cur == b || windowIsAncestor(cur, b) {
			return cur
		}
	}
	return nil
}

// pointerWindowNowLocked returns the deepest viewable window under the
// pointer, or the root window when the pointer is not inside a presented
// top-level window.
func (s *Server) pointerWindowNowLocked() *window {
	if s.pointerTop == 0 {
		return s.root
	}
	top, ok := s.windows[s.pointerTop]
	if !ok || s.topLevelLocked(top) != top || !s.viewableLocked(top) {
		return s.root
	}
	if s.pointerTopX < 0 || s.pointerTopY < 0 || s.pointerTopX >= top.width || s.pointerTopY >= top.height {
		return s.root
	}
	_, _, _, win := s.pointerHitLocked(top, s.pointerTopX, s.pointerTopY)
	if win != nil {
		return win
	}
	return top
}

// updatePointerCrossingLocked recomputes the window under the pointer and
// sends LeaveNotify/EnterNotify events when it changed. The pointer position
// and top-level fields must already describe the new position.
func (s *Server) updatePointerCrossingLocked(mode byte) {
	// Ungrab against the old hit window before reporting the normal
	// crossing to whatever the unmap uncovered.
	if s.pointerGrab != nil && !s.viewableLocked(s.pointerGrab.window) {
		s.releasePointerLocked()
	}
	from := s.pointerWin
	if from == nil {
		from = s.root
	}
	to := s.pointerWindowNowLocked()
	s.pointerWin = to
	s.emitCrossingLocked(from, to, mode)
}

// emitCrossingLocked sends the core protocol crossing events for the pointer
// moving from window from to window to, matching the algorithm used by Xorg
// (dix/enterleave.c): a LeaveNotify for every window the pointer stops being
// in and an EnterNotify for every window it starts being in, with the details
// and child fields the protocol prescribes.
func (s *Server) emitCrossingLocked(from, to *window, mode byte) {
	if from == nil {
		from = s.root
	}
	if to == nil {
		to = s.root
	}
	if from == to {
		return
	}
	if windowIsAncestor(from, to) {
		// Moving from a window into one of its descendants.
		s.sendCrossingLocked(from, evLeaveNotify, mode, notifyInferior, 0)
		s.sendEnterNotifiesLocked(from, to, mode, notifyVirtual)
		s.sendCrossingLocked(to, evEnterNotify, mode, notifyAncestor, 0)
		return
	}
	if windowIsAncestor(to, from) {
		// Moving from a descendant up into its ancestor.
		s.sendCrossingLocked(from, evLeaveNotify, mode, notifyAncestor, 0)
		s.sendLeaveNotifiesLocked(from, to, mode, notifyVirtual)
		s.sendCrossingLocked(to, evEnterNotify, mode, notifyInferior, 0)
		return
	}
	common := windowCommonAncestor(from, to)
	if common == nil {
		common = s.root
	}
	s.sendCrossingLocked(from, evLeaveNotify, mode, notifyNonlinear, 0)
	s.sendLeaveNotifiesLocked(from, common, mode, notifyNonlinearVirtual)
	s.sendEnterNotifiesLocked(common, to, mode, notifyNonlinearVirtual)
	s.sendCrossingLocked(to, evEnterNotify, mode, notifyNonlinear, 0)
}

// sendEnterNotifiesLocked sends EnterNotify to the windows strictly between
// ancestor and child, top-down. Their child field names the next window down
// toward child, as the Virtual details require.
func (s *Server) sendEnterNotifiesLocked(ancestor, child *window, mode, detail byte) {
	var chain []*window
	for cur := child.parent; cur != nil && cur != ancestor; cur = cur.parent {
		chain = append(chain, cur)
	}
	for i := len(chain) - 1; i >= 0; i-- {
		var sub uint32
		if i == 0 {
			sub = child.id
		} else {
			sub = chain[i-1].id
		}
		s.sendCrossingLocked(chain[i], evEnterNotify, mode, detail, sub)
	}
}

// sendLeaveNotifiesLocked sends LeaveNotify to the windows strictly between
// child and ancestor, bottom-up. Their child field names the window below
// that contained the pointer before the move.
func (s *Server) sendLeaveNotifiesLocked(child, ancestor *window, mode, detail byte) {
	for win, below := child.parent, child; win != nil && win != ancestor; below, win = win, win.parent {
		s.sendCrossingLocked(win, evLeaveNotify, mode, detail, below.id)
	}
}

// focusMatchesLocked reports whether the focus flag of a crossing event on w
// should be set: w is the focus window, PointerRoot is focused, or w is an
// inferior of the focus window.
func (s *Server) focusMatchesLocked(w *window) bool {
	if w == nil {
		return false
	}
	if s.focus == focusPointerRoot {
		return true
	}
	if s.focus == focusNone {
		return false
	}
	focusWin, ok := s.windows[s.focus]
	if !ok {
		return false
	}
	return focusWin == w || windowIsAncestor(focusWin, w)
}

// sendCrossingLocked delivers one EnterNotify or LeaveNotify event to every
// client selecting the corresponding mask on w. Crossing events do not
// propagate to ancestors.
func (s *Server) sendCrossingLocked(w *window, evType, mode, detail byte, child uint32) {
	if w == nil {
		return
	}
	mask := uint32(maskEnterWindow)
	if evType == evLeaveNotify {
		mask = maskLeaveWindow
	}
	g := s.pointerGrab
	if g != nil {
		// Crossings are never redirected to a different window.
		if !g.deliverNormally(w, mask) && (w != g.window || g.mask&mask == 0) {
			return
		}
	} else if !w.eventMaskAny(mask) {
		return
	}
	rootX, rootY := s.pointerX, s.pointerY
	ox, oy := s.windowOriginForPointerLocked(w)
	evX, evY := rootX-ox, rootY-oy
	state := s.pointerState | s.keyState | s.lockKeys
	var flags byte = crossingFlagSameScreen
	if s.focusMatchesLocked(w) {
		flags |= crossingFlagFocus
	}
	build := func(cl *client) []byte {
		ev := eventPacket(cl.order, evType, cl.seq)
		ev[1] = detail
		cl.order.PutUint32(ev[4:], s.nowLocked())
		cl.order.PutUint32(ev[8:], rootWindowID)
		cl.order.PutUint32(ev[12:], w.id)
		cl.order.PutUint32(ev[16:], child)
		cl.order.PutUint16(ev[20:], uint16(int16(rootX)))
		cl.order.PutUint16(ev[22:], uint16(int16(rootY)))
		cl.order.PutUint16(ev[24:], uint16(int16(evX)))
		cl.order.PutUint16(ev[26:], uint16(int16(evY)))
		cl.order.PutUint16(ev[28:], state)
		ev[30] = mode
		ev[31] = flags
		return ev
	}
	if g != nil {
		g.client.send(build(g.client))
	} else {
		s.sendToSelectedLocked(w, mask, build)
	}
}
