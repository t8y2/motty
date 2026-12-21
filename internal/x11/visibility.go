package x11

// Visibility states of the core VisibilityNotify event.
const (
	visibilityUnobscured        = 0
	visibilityPartiallyObscured = 1
	visibilityFullyObscured     = 2
)

// updateVisibilityTreeLocked recomputes the visibility of w and its
// descendants and sends VisibilityNotify to each client that selected
// VisibilityChangeMask whenever a window's state changes. Toolkits wait on
// this event to learn that a mapped window is actually on screen; Tk's
// `tkwait visibility .` blocks startup until it arrives.
func (s *Server) updateVisibilityTreeLocked(w *window) {
	if w == nil || w == s.root {
		return
	}
	if !s.viewableLocked(w) {
		s.clearVisibilityLocked(w)
		return
	}
	state := s.visibilityStateLocked(w)
	if !w.visSent || w.visState != state {
		w.visSent = true
		w.visState = state
		s.sendVisibilityNotifyLocked(w, state)
	}
	for _, child := range w.children {
		s.updateVisibilityTreeLocked(child)
	}
}

// clearVisibilityLocked forgets the visibility of a subtree that is no longer
// viewable. X sends no event when a window stops being visible, so a later map
// reports its state again.
func (s *Server) clearVisibilityLocked(w *window) {
	w.visSent = false
	for _, child := range w.children {
		s.clearVisibilityLocked(child)
	}
}

// visibilityStateLocked reports how much of w is unobscured. Top-level windows
// are each shown in their own Motty content window, so root children never
// obscure one another; obscuration comes from siblings stacked above w inside
// a client window and from ancestors' siblings.
func (s *Server) visibilityStateLocked(w *window) byte {
	if w.width <= 0 || w.height <= 0 {
		return visibilityUnobscured
	}
	visible := []rect{{0, 0, w.width, w.height}}
	child := w
	for parent := w.parent; parent != nil && parent != s.root; parent = parent.parent {
		ox, oy := child.x+child.borderWidth, child.y+child.borderWidth
		for i := range visible {
			visible[i].X += ox
			visible[i].Y += oy
		}
		above := false
		for _, sibling := range parent.children {
			if sibling == child {
				above = true
				continue
			}
			if !above || !sibling.mapped || !s.viewableLocked(sibling) || sibling.class != 1 {
				continue
			}
			cut := rect{sibling.x, sibling.y, sibling.width + 2*sibling.borderWidth, sibling.height + 2*sibling.borderWidth}
			visible = subtractRect(visible, cut)
		}
		if len(visible) == 0 {
			return visibilityFullyObscured
		}
		child = parent
	}
	area := 0
	for _, r := range visible {
		area += r.W * r.H
	}
	switch {
	case area <= 0:
		return visibilityFullyObscured
	case area < w.width*w.height:
		return visibilityPartiallyObscured
	default:
		return visibilityUnobscured
	}
}

func (s *Server) sendVisibilityNotifyLocked(w *window, state byte) {
	s.sendToSelectedLocked(w, maskVisibilityChange, func(c *client) []byte {
		ev := eventPacket(c.order, evVisibilityNotify, c.seq)
		c.order.PutUint32(ev[4:], w.id)
		ev[8] = state
		return ev
	})
}
