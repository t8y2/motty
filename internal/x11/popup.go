package x11

import "encoding/binary"

// A managed transient can be a non-activating popup, e.g. a Swing
// completion list. Keep its X window and WM frame, but present it inside
// its explicit owner so showing it cannot take native focus. Input=False
// alone is insufficient: globally active clients use WM_TAKE_FOCUS.
func (s *Server) transientPopupHostLocked(p *window) *window {
	if p.class != 1 || !p.noInputHint || p.takeFocusProtocol || !s.motifUndecoratedLocked(p) {
		return nil
	}
	prop := p.props[s.atomNames["WM_TRANSIENT_FOR"]]
	if prop.typ != atomWindow || prop.format != 32 || len(prop.data) != 4 {
		return nil
	}
	owner := s.windows[binary.LittleEndian.Uint32(prop.data)]
	if !s.popupHostEligibleLocked(owner, p) || owner.client != p.client {
		return nil
	}
	return owner
}

// isOverridePopupLocked reports whether w is an override-redirect top-level
// window that should be composed into a host.
func (s *Server) isOverridePopupLocked(w *window) bool {
	return w != nil && w != s.root && w.id != wmCheckWindowID && w.parent == s.root &&
		w.overrideRedirect && w.class == 1 && !w.isFrame
}

// rootTopForChildLocked returns the top-level client window represented by a
// direct child of the root window, resolving window-manager frames.
func (s *Server) rootTopForChildLocked(c *window) *window {
	if c == nil {
		return nil
	}
	if c.isFrame {
		return c.frameClient
	}
	return c
}

// popupHostEligibleLocked reports whether h can host popup p.
func (s *Server) popupHostEligibleLocked(h, p *window) bool {
	if h == nil || h == s.root || h == p || h.overrideRedirect || h.isFrame || h.host != nil {
		return false
	}
	if h.class != 1 || !h.mapped || h.out == nil {
		return false
	}
	if s.topLevelLocked(h) != h || !s.viewableLocked(h) {
		return false
	}
	return true
}

// Only override-redirect popups use a heuristic to choose their host:
// the active window, otherwise the window overlapping the popup the most,
// otherwise the window under the pointer, otherwise the topmost window.
func (s *Server) popupHostForLocked(p *window) *window {
	if !s.isOverridePopupLocked(p) {
		return s.transientPopupHostLocked(p)
	}
	if h := s.windows[s.activeTop]; s.popupHostEligibleLocked(h, p) {
		return h
	}
	px := p.x
	py := p.y
	pw := p.width + 2*p.borderWidth
	ph := p.height + 2*p.borderWidth
	if s.topLevelLocked(p) == p {
		ox, oy := s.topLevelOriginLocked(p)
		px, py = ox-p.borderWidth, oy-p.borderWidth
	}
	popupRect := rect{px, py, pw, ph}
	bestArea := 0
	var best *window
	bestSameClient := false
	for _, child := range s.root.children {
		h := s.rootTopForChildLocked(child)
		if !s.popupHostEligibleLocked(h, p) {
			continue
		}
		hx, hy := s.topLevelOriginLocked(h)
		overlap := popupRect.intersect(rect{hx, hy, h.width, h.height})
		area := 0
		if !overlap.empty() {
			area = overlap.W * overlap.H
		}
		sameClient := h.client != nil && h.client == p.client
		if area > bestArea || (area == bestArea && area > 0 && sameClient && !bestSameClient) {
			bestArea = area
			best = h
			bestSameClient = sameClient
		}
	}
	if best != nil {
		return best
	}
	if h := s.windows[s.pointerTop]; s.popupHostEligibleLocked(h, p) {
		return h
	}
	for i := len(s.root.children) - 1; i >= 0; i-- {
		h := s.rootTopForChildLocked(s.root.children[i])
		if s.popupHostEligibleLocked(h, p) {
			return h
		}
	}
	return nil
}

// popupDisplayOffsetLocked returns the content origin of hosted popup p
// relative to host's content origin, clamped so the popup's outer rectangle
// stays inside the host when it fits.
func (s *Server) popupDisplayOffsetLocked(p, host *window) (int, int) {
	hx, hy := s.topLevelOriginLocked(host)
	px, py := s.topLevelOriginLocked(p)
	dx, dy := px-hx, py-hy
	bw := p.borderWidth
	outerW := p.width + 2*bw
	outerH := p.height + 2*bw
	clampAxis := func(pos, size, hostSize int) int {
		outerPos := pos - bw
		maxOuter := hostSize - size
		if maxOuter < 0 {
			maxOuter = 0
		}
		if outerPos < 0 {
			outerPos = 0
		} else if outerPos > maxOuter {
			outerPos = maxOuter
		}
		return outerPos + bw
	}
	dx = clampAxis(dx, outerW, host.width)
	dy = clampAxis(dy, outerH, host.height)
	return dx, dy
}

// hostedPopupsLocked returns the mapped popups hosted by host in root
// stacking order (bottom to top).
func (s *Server) hostedPopupsLocked(host *window) []*window {
	if host == nil {
		return nil
	}
	var out []*window
	for _, child := range s.root.children {
		p := s.rootTopForChildLocked(child)
		if p == nil || p == host || p.host != host {
			continue
		}
		if !p.mapped || !s.viewableLocked(p) || p.class != 1 || p.surf == nil {
			continue
		}
		out = append(out, p)
	}
	return out
}

// hostedPopupAtLocked returns the topmost hosted popup of host containing
// host-local content point (x, y), its content-local coordinates, and the
// deepest window inside it under the point.
func (s *Server) hostedPopupAtLocked(host *window, x, y int) (p *window, lx, ly int, win *window) {
	for i := len(s.root.children) - 1; i >= 0; i-- {
		child := s.root.children[i]
		cand := s.rootTopForChildLocked(child)
		if cand == nil || cand == host || cand.host != host {
			continue
		}
		if !cand.mapped || !s.viewableLocked(cand) || cand.class != 1 || cand.surf == nil {
			continue
		}
		dx, dy := s.popupDisplayOffsetLocked(cand, host)
		bw := cand.borderWidth
		outer := rect{dx - bw, dy - bw, cand.width + 2*bw, cand.height + 2*bw}
		if x < outer.X || y < outer.Y || x >= outer.X+outer.W || y >= outer.Y+outer.H {
			continue
		}
		cx, cy := x-dx, y-dy
		w := s.windowAtLocked(cand, cx, cy)
		if w == nil {
			w = cand
		}
		return cand, cx, cy, w
	}
	return nil, 0, 0, nil
}

// pointerHitLocked resolves host-local content point (x, y) to the top-level
// used for pointer coordinates (host or a hosted popup), the local
// coordinates, and the deepest window under the point.
func (s *Server) pointerHitLocked(host *window, x, y int) (top *window, lx, ly int, win *window) {
	if p, px, py, w := s.hostedPopupAtLocked(host, x, y); p != nil {
		return p, px, py, w
	}
	w := s.windowAtLocked(host, x, y)
	if w == nil {
		w = host
	}
	return host, x, y, w
}

// windowOriginForPointerLocked returns the root coordinates of w's content
// origin as used for pointer event coordinates. Hosted popups use their
// composed position in the host rather than their raw root coordinates.
func (s *Server) windowOriginForPointerLocked(w *window) (int, int) {
	if w == nil {
		return 0, 0
	}
	top := s.topLevelLocked(w)
	if top == nil {
		return s.topLevelOriginLocked(w)
	}
	if top.host != nil {
		hx, hy := s.topLevelOriginLocked(top.host)
		dx, dy := s.popupDisplayOffsetLocked(top, top.host)
		cx, cy := s.contentOffsetLocked(w, top)
		return hx + dx + cx, hy + dy + cy
	}
	return s.topLevelOriginLocked(w)
}

// invalidateHostLocked marks a host's whole presentation dirty. Popup changes
// compose into the host, so repainting the host is enough; the damage is
// committed as one frame once the drawing client pauses.
func (s *Server) invalidateHostLocked(host *window) {
	if host == nil || host.out == nil || !host.mapped {
		return
	}
	if _, ok := s.windows[host.id]; !ok {
		return
	}
	s.markPendingDirtyLocked(host, rect{0, 0, host.out.w, host.out.h})
}

// setPopupHostLocked binds mapped popup p to host, or
// releases it to fall back to an independent content window when host is nil.
func (s *Server) setPopupHostLocked(p, host *window) {
	old := p.host
	if old == host {
		if host != nil {
			s.invalidateHostLocked(host)
		}
		return
	}
	if old != nil {
		p.host = nil
		s.invalidateHostLocked(old)
	}
	if host != nil {
		if p.out != nil {
			// A former standalone window can no longer host other popups.
			s.releaseHostPopupsLocked(p)
			delete(s.dirtyTops, p)
			p.out = nil
			p.presentDirty = nil
			p.outDirty = nil
			p.presentW, p.presentH = 0, 0
			p.updateQueued = false
			if p.mappedEventSent {
				p.mappedEventSent = false
				s.emitLocked(Event{Kind: EventUnmapped, Window: p.id})
			}
		}
		p.host = host
		s.invalidateHostLocked(host)
		return
	}
	p.host = nil
	if p.mapped && s.viewableLocked(p) && p.out == nil {
		s.ensureTopSurfaceLocked(p)
	}
}

// releaseHostPopupsLocked promotes every popup hosted by host to an
// independent content window, as the host disappeared.
func (s *Server) releaseHostPopupsLocked(host *window) {
	if host == nil {
		return
	}
	for _, child := range s.root.children {
		p := s.rootTopForChildLocked(child)
		if p != nil && p.host == host {
			s.setPopupHostLocked(p, nil)
		}
	}
}

// adoptOrphanPopupsLocked composes already mapped independent fallback popups
// into a host once one becomes available.
func (s *Server) adoptOrphanPopupsLocked() {
	for _, child := range s.root.children {
		p := s.rootTopForChildLocked(child)
		if p == nil || p.host != nil || p.out == nil {
			continue
		}
		if !p.mapped || !s.viewableLocked(p) || p.surf == nil {
			continue
		}
		if h := s.popupHostForLocked(p); h != nil {
			s.setPopupHostLocked(p, h)
		}
	}
}

// rehostPopupsLocked recomputes the host of every mapped override-redirect
// popup, for example after the active window changed.
func (s *Server) rehostPopupsLocked() {
	for _, child := range s.root.children {
		p := s.rootTopForChildLocked(child)
		if p == nil || !s.isOverridePopupLocked(p) || !p.mapped || !s.viewableLocked(p) || p.class != 1 || p.surf == nil {
			continue
		}
		if p.host == nil && p.out == nil {
			continue
		}
		desired := s.popupHostForLocked(p)
		if p.host != desired {
			s.setPopupHostLocked(p, desired)
		}
	}
}
