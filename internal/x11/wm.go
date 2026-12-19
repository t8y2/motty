package x11

import "encoding/binary"

// wmCheckWindowID names the unmapped window EWMH clients inspect through
// _NET_SUPPORTING_WM_CHECK. It sits below the root window and outside every
// client's resource range.
const wmCheckWindowID = rootWindowID + 1

// initWindowManagerLocked advertises the built-in server as an EWMH window
// manager for the one state it implements: maximized windows fill the virtual
// screen. Without this, toolkits that rely on a window manager (notably Java's
// XToolkit) treat every window as undecorated and ignore maximize requests.
func (s *Server) initWindowManagerLocked() {
	s.atomWMS0 = s.internLocked("WM_S0")
	s.atomNetSupported = s.internLocked("_NET_SUPPORTED")
	s.atomNetSupportingWMCheck = s.internLocked("_NET_SUPPORTING_WM_CHECK")
	s.atomNetWMName = s.internLocked("_NET_WM_NAME")
	s.atomNetWMState = s.internLocked("_NET_WM_STATE")
	s.atomNetWMStateMaxHorz = s.internLocked("_NET_WM_STATE_MAXIMIZED_HORZ")
	s.atomNetWMStateMaxVert = s.internLocked("_NET_WM_STATE_MAXIMIZED_VERT")
	s.atomNetFrameExtents = s.internLocked("_NET_FRAME_EXTENTS")
	s.atomNetRequestFrameExtents = s.internLocked("_NET_REQUEST_FRAME_EXTENTS")
	s.atomNetWMMoveResize = s.internLocked("_NET_WM_MOVERESIZE")
	s.atomMotifWMHints = s.internLocked("_MOTIF_WM_HINTS")
	utf8Atom := s.internLocked("UTF8_STRING")

	// An ICCCM WM owns WM_Sn on the root window.
	s.selectionOwner[s.atomWMS0] = selectionOwner{}

	check := &window{
		id: wmCheckWindowID, parent: s.root, width: 1, height: 1, class: 2,
		props:      make(map[uint32]property),
		eventMasks: make(map[*client]uint32),
	}
	checkID := littleEndianWords(wmCheckWindowID)
	check.props[s.atomNetSupportingWMCheck] = property{typ: atomWindow, format: 32, data: checkID}
	check.props[s.atomNetWMName] = property{typ: utf8Atom, format: 8, data: []byte("Motty")}
	s.windows[wmCheckWindowID] = check

	s.root.props[s.atomNetSupportingWMCheck] = property{typ: atomWindow, format: 32, data: append([]byte(nil), checkID...)}
	s.root.props[s.atomNetSupported] = property{
		typ: atomAtom, format: 32,
		data: littleEndianWords(s.atomNetWMState, s.atomNetWMStateMaxHorz, s.atomNetWMStateMaxVert,
			s.atomNetFrameExtents, s.atomNetRequestFrameExtents, s.atomNetWMMoveResize),
	}
}

// motifUndecoratedLocked reports whether the client asked the window manager
// to draw no window decorations, as toolkits with client-side decorations do:
// _MOTIF_WM_HINTS with MWM_HINTS_DECORATIONS set and no decoration bits.
func (s *Server) motifUndecoratedLocked(w *window) bool {
	const mwmHintsDecorations = 1 << 1
	prop, ok := w.props[s.atomMotifWMHints]
	if !ok || prop.format != 32 || len(prop.data) < 12 {
		return false
	}
	flags := binary.LittleEndian.Uint32(prop.data[0:])
	decorations := binary.LittleEndian.Uint32(prop.data[8:])
	return flags&mwmHintsDecorations != 0 && decorations == 0
}

// setFrameExtentsLocked reports zero decorations around a top-level window.
// The Motty content window supplies its own title bar outside the X screen, so
// clients must lay their content out edge to edge. Without this property,
// toolkits such as XToolkit guess that a window manager adds a frame and shift
// client content by the guessed insets.
func (s *Server) setFrameExtentsLocked(w *window, notify bool) {
	if w == nil || w.props == nil || w.id == rootWindowID || w.id == wmCheckWindowID || w.isFrame {
		return
	}
	atom := s.atomNetFrameExtents
	if atom == 0 {
		return
	}
	old, existed := w.props[atom]
	if existed && old.typ == atomCardinal && old.format == 32 && len(old.data) == 16 && bytesEqual(old.data, zeroFrameExtents) {
		if notify {
			s.propertyChangedLocked(w, atom, false)
		}
		return
	}
	w.props[atom] = property{typ: atomCardinal, format: 32, data: append([]byte(nil), zeroFrameExtents...)}
	if notify {
		s.propertyChangedLocked(w, atom, false)
	}
}

var zeroFrameExtents = make([]byte, 16)

func littleEndianWords(values ...uint32) []byte {
	data := make([]byte, len(values)*4)
	for i, value := range values {
		binary.LittleEndian.PutUint32(data[i*4:], value)
	}
	return data
}

// initialNetWMStateLocked reads the maximized bits a client set before mapping.
func (s *Server) initialNetWMStateLocked(w *window) (horz, vert bool) {
	prop, ok := w.props[s.atomNetWMState]
	if !ok || prop.format != 32 {
		return false, false
	}
	for i := 0; i+4 <= len(prop.data); i += 4 {
		switch binary.LittleEndian.Uint32(prop.data[i:]) {
		case s.atomNetWMStateMaxHorz:
			horz = true
		case s.atomNetWMStateMaxVert:
			vert = true
		}
	}
	return horz, vert
}

func (s *Server) applyInitialNetWMStateLocked(w *window) {
	horz, vert := s.initialNetWMStateLocked(w)
	if !horz && !vert {
		return
	}
	w.maximizedHorz, w.maximizedVert = horz, vert
	s.applyMaximizedGeometryLocked(w, false, false)
}

func (s *Server) updateNetWMStatePropertyLocked(w *window) {
	states := make([]uint32, 0, 2)
	if w.maximizedVert {
		states = append(states, s.atomNetWMStateMaxVert)
	}
	if w.maximizedHorz {
		states = append(states, s.atomNetWMStateMaxHorz)
	}
	atom := s.atomNetWMState
	if len(states) == 0 {
		if _, ok := w.props[atom]; ok {
			delete(w.props, atom)
			s.propertyChangedLocked(w, atom, true)
		}
		return
	}
	data := littleEndianWords(states...)
	if old, ok := w.props[atom]; ok && old.format == 32 && bytesEqual(old.data, data) {
		return
	}
	w.props[atom] = property{typ: atomAtom, format: 32, data: data}
	s.propertyChangedLocked(w, atom, false)
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// changeNetWMStateLocked applies a _NET_WM_STATE client message. action is
// remove (0), add (1) or toggle (2).
func (s *Server) changeNetWMStateLocked(w *window, action uint32, atoms ...uint32) {
	oldHorz, oldVert := w.maximizedHorz, w.maximizedVert
	seen := make(map[uint32]bool, len(atoms))
	for _, atom := range atoms {
		if atom == 0 || seen[atom] {
			continue
		}
		seen[atom] = true
		var target *bool
		switch atom {
		case s.atomNetWMStateMaxHorz:
			target = &w.maximizedHorz
		case s.atomNetWMStateMaxVert:
			target = &w.maximizedVert
		default:
			continue
		}
		switch action {
		case 0:
			*target = false
		case 1:
			*target = true
		case 2:
			*target = !*target
		}
	}
	if oldHorz == w.maximizedHorz && oldVert == w.maximizedVert {
		return
	}
	s.updateNetWMStatePropertyLocked(w)
	s.applyMaximizedGeometryLocked(w, oldHorz, oldVert)
}

// applyMaximizedGeometryLocked resizes a top-level window to fill the virtual
// screen on maximized axes and restores its saved geometry when both are
// cleared.
func (s *Server) applyMaximizedGeometryLocked(w *window, wasHorz, wasVert bool) {
	nowMax := w.maximizedHorz || w.maximizedVert
	wasMax := wasHorz || wasVert
	rx, ry := s.topLevelOriginLocked(w)
	if nowMax && !wasMax {
		w.restoreX, w.restoreY = rx, ry
		w.restoreW, w.restoreH = w.width, w.height
		w.hasRestore = true
	}
	x, y, width, height := rx, ry, w.width, w.height
	if w.maximizedHorz {
		x, width = 0, s.width
	} else if w.hasRestore {
		x, width = w.restoreX, w.restoreW
	}
	if w.maximizedVert {
		y, height = 0, s.height
	} else if w.hasRestore {
		y, height = w.restoreY, w.restoreH
	}
	if !nowMax {
		w.hasRestore = false
	}
	s.applyTopLevelGeometryLocked(w, x, y, width, height)
}

func (s *Server) applyTopLevelGeometryLocked(w *window, x, y, width, height int) {
	if width <= 0 || height <= 0 || !surfaceSizeOK(width, height) {
		return
	}
	var frameOldX, frameOldY, frameOldW, frameOldH int
	if w.frame != nil {
		f := w.frame
		frameOldX, frameOldY, frameOldW, frameOldH = f.x, f.y, f.width, f.height
		if frameOldX == x && frameOldY == y && frameOldW == width+2*w.borderWidth && frameOldH == height+2*w.borderWidth &&
			w.width == width && w.height == height {
			return
		}
		f.x, f.y = x, y
		f.width, f.height = width+2*w.borderWidth, height+2*w.borderWidth
		w.x, w.y = 0, 0
		if w.width != width || w.height != height {
			s.resizeWindowSurfaceLocked(w, width, height, false)
		}
		if w.out != nil {
			s.ensureTopSurfaceLocked(w)
		}
		s.sendConfigureNotifyLocked(w, 0, 0, w.width, w.height, w.borderWidth)
		if w.mapped && w.out != nil {
			s.ensureTopSurfaceLocked(w)
			s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
			s.sendExposeLocked(w, rect{0, 0, w.width, w.height})
		}
		return
	}
	if w.x == x && w.y == y && w.width == width && w.height == height {
		return
	}
	w.x, w.y = x, y
	if w.width != width || w.height != height {
		s.resizeWindowSurfaceLocked(w, width, height, false)
	}
	if w.out != nil {
		s.ensureTopSurfaceLocked(w)
	}
	s.sendConfigureNotifyLocked(w, x, y, w.width, w.height, w.borderWidth)
	if w.parent == s.root && w.mapped && w.out != nil {
		s.ensureTopSurfaceLocked(w)
		s.markWindowDirtyLocked(w, rect{0, 0, w.width, w.height})
		s.sendExposeLocked(w, rect{0, 0, w.width, w.height})
	}
}

// handleWMClientMessageLocked consumes EWMH requests sent to the root window.
func (s *Server) handleWMClientMessageLocked(c *client, event []byte) bool {
	if len(event) < 32 || event[1] != 32 {
		return false
	}
	windowID := c.order.Uint32(event[4:])
	messageType := c.order.Uint32(event[8:])
	w, ok := s.windows[windowID]
	managed := ok && s.topLevelLocked(w) == w && !w.isFrame && w.id != wmCheckWindowID
	if messageType == s.atomNetRequestFrameExtents {
		if managed {
			s.setFrameExtentsLocked(w, true)
		}
		return true
	}
	if messageType == s.atomNetWMMoveResize {
		// data.l[2] is the direction; 0 through 7 resize from the edges, 8
		// moves the window. Later values request other drags (for example a
		// keyboard move) that the built-in server does not offer.
		if managed && w.mapped {
			if direction := c.order.Uint32(event[20:]); direction <= uint32(MoveResizeMove) {
				s.emitLocked(Event{Kind: EventMoveResize, Window: windowID, Direction: uint8(direction)})
			}
		}
		return true
	}
	if messageType != s.atomNetWMState {
		return false
	}
	action := c.order.Uint32(event[12:])
	atom1 := c.order.Uint32(event[16:])
	atom2 := c.order.Uint32(event[20:])
	if managed {
		s.changeNetWMStateLocked(w, action, atom1, atom2)
	}
	return true
}
