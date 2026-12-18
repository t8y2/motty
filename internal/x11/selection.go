package x11

import "encoding/binary"

// selectionAtomsLocked initialises the atom ids used by selection handling.
func (s *Server) selectionAtomsLocked() {
	if s.atomClipboard != 0 {
		return
	}
	s.atomClipboard = s.internLocked("CLIPBOARD")
	s.atomUTF8 = s.internLocked("UTF8_STRING")
	s.atomTargets = s.internLocked("TARGETS")
	s.atomText = s.internLocked("TEXT")
	s.atomMottySel = s.internLocked("_MOTTY_CLIPBOARD")
	s.atomDelete = s.internLocked("DELETE")
}

func (s *Server) setSelectionOwner(c *client, seq uint16, r *requestReader) {
	s.selectionAtomsLocked()
	windowID := r.u32()
	selection := r.u32()
	time := r.u32()
	var newOwner selectionOwner
	if windowID != 0 {
		if _, ok := s.windows[windowID]; !ok {
			s.sendErrorLocked(c, seq, errBadWindow, windowID, 0, 0)
			return
		}
		newOwner = selectionOwner{client: c, window: windowID, time: time}
	}
	old, had := s.selectionOwner[selection]
	// Local clipboard ownership is represented by a nil client with window 0.
	localOwned := had && old.client == nil
	if windowID == 0 {
		delete(s.selectionOwner, selection)
	} else {
		s.selectionOwner[selection] = newOwner
	}
	if had && !localOwned && old.client != nil && (old.client != c || old.window != windowID) {
		s.sendSelectionClearLocked(selection, old)
	}
	if selection == s.atomClipboard && newOwner.client != nil {
		s.requestRemoteClipboardLocked(newOwner)
	}
	_ = localOwned
}

func (s *Server) sendSelectionClearLocked(selection uint32, owner selectionOwner) {
	if owner.client == nil {
		return
	}
	cl := owner.client
	ev := eventPacket(cl.order, evSelectionClear, cl.seq)
	cl.order.PutUint32(ev[4:], owner.time)
	cl.order.PutUint32(ev[8:], owner.window)
	cl.order.PutUint32(ev[12:], selection)
	cl.send(ev)
}

func (s *Server) getSelectionOwner(c *client, seq uint16, r *requestReader) {
	selection := r.u32()
	var owner uint32
	if entry, ok := s.selectionOwner[selection]; ok && entry.client != nil {
		owner = entry.window
	}
	if entry, ok := s.selectionOwner[selection]; ok && entry.client == nil {
		owner = rootWindowID
	}
	rep := newReply(c.order, 0)
	rep.setType(1)
	rep.setU32(8, owner)
	s.reply(c, seq, rep)
}

func (s *Server) convertSelection(c *client, seq uint16, r *requestReader) {
	s.selectionAtomsLocked()
	requestor := r.u32()
	selection := r.u32()
	target := r.u32()
	property := r.u32()
	time := r.u32()
	if _, ok := s.windows[requestor]; !ok {
		s.sendErrorLocked(c, seq, errBadWindow, requestor, 0, 0)
		return
	}
	owner, ok := s.selectionOwner[selection]
	if !ok {
		s.sendSelectionNotifyLocked(c, requestor, selection, target, 0, time)
		return
	}
	if owner.client == nil {
		// Local clipboard.
		text := s.localClipboard
		if property == 0 {
			s.sendSelectionNotifyLocked(c, requestor, selection, target, 0, time)
			return
		}
		if target == s.atomTargets {
			atoms := []uint32{s.atomTargets, s.atomUTF8, atomString, s.atomText}
			if len(text) == 0 {
				atoms = atoms[:1]
			}
			data := make([]byte, len(atoms)*4)
			for i, atom := range atoms {
				binary.LittleEndian.PutUint32(data[i*4:], atom)
			}
			s.setPropertyLocked(requestor, property, atomAtom, 32, data)
		} else if target == s.atomUTF8 || target == atomString || target == s.atomText {
			typ := s.atomUTF8
			if target == atomString {
				typ = atomString
			}
			s.setPropertyLocked(requestor, property, typ, 8, []byte(text))
		} else {
			s.sendSelectionNotifyLocked(c, requestor, selection, target, 0, time)
			return
		}
		s.sendSelectionNotifyLocked(c, requestor, selection, target, property, time)
		return
	}
	if owner.window == 0 {
		s.sendSelectionNotifyLocked(c, requestor, selection, target, 0, time)
		return
	}
	// Forward the request to the owning X client.
	ownerClient := owner.client
	ev := eventPacket(ownerClient.order, evSelectionRequest, ownerClient.seq)
	ownerClient.order.PutUint32(ev[4:], time)
	ownerClient.order.PutUint32(ev[8:], owner.window)
	ownerClient.order.PutUint32(ev[12:], requestor)
	ownerClient.order.PutUint32(ev[16:], selection)
	ownerClient.order.PutUint32(ev[20:], target)
	ownerClient.order.PutUint32(ev[24:], property)
	ownerClient.send(ev)
}

// setPropertyLocked stores a property on windowID as if written by its owner in
// canonical little-endian form.
func (s *Server) setPropertyLocked(windowID, property, typ uint32, format byte, data []byte) {
	w, ok := s.windows[windowID]
	if !ok {
		return
	}
	w.props[property] = propertyValue(typ, format, data)
}

// propertyValue wraps property data for direct storage.
func propertyValue(typ uint32, format byte, data []byte) property {
	return property{typ: typ, format: format, data: append([]byte(nil), data...)}
}

func (s *Server) sendSelectionNotifyLocked(requestor *client, window, selection, target, property, time uint32) {
	if requestor == nil {
		return
	}
	ev := eventPacket(requestor.order, evSelectionNotify, requestor.seq)
	requestor.order.PutUint32(ev[4:], time)
	requestor.order.PutUint32(ev[8:], window)
	requestor.order.PutUint32(ev[12:], selection)
	requestor.order.PutUint32(ev[16:], target)
	requestor.order.PutUint32(ev[20:], property)
	requestor.send(ev)
}

// requestRemoteClipboardLocked asks an X client that owns CLIPBOARD for its
// text, so that the next RemoteClipboard call can deliver it.
func (s *Server) requestRemoteClipboardLocked(owner selectionOwner) {
	if owner.client == nil || owner.window == 0 {
		return
	}
	s.selectionAtomsLocked()
	delete(s.root.props, s.atomMottySel)
	cl := owner.client
	ev := eventPacket(cl.order, evSelectionRequest, cl.seq)
	cl.order.PutUint32(ev[4:], s.nowLocked())
	cl.order.PutUint32(ev[8:], owner.window)
	cl.order.PutUint32(ev[12:], rootWindowID)
	cl.order.PutUint32(ev[16:], s.atomClipboard)
	cl.order.PutUint32(ev[20:], s.atomUTF8)
	cl.order.PutUint32(ev[24:], s.atomMottySel)
	cl.send(ev)
}

// handleInternalSelectionNotifyLocked completes a clipboard fetch when the
// owner answered our internal request.
func (s *Server) handleInternalSelectionNotifyLocked(cl *client, event []byte) bool {
	s.selectionAtomsLocked()
	order := cl.order
	requestor := order.Uint32(event[8:])
	if requestor != rootWindowID {
		return false
	}
	target := order.Uint32(event[16:])
	prop := order.Uint32(event[20:])
	selection := order.Uint32(event[12:])
	if selection != s.atomClipboard {
		return false
	}
	if prop == 0 && target == s.atomUTF8 {
		// The owner does not support UTF8_STRING; try STRING.
		if owner, ok := s.selectionOwner[selection]; ok && owner.client != nil {
			ev := eventPacket(owner.client.order, evSelectionRequest, owner.client.seq)
			owner.client.order.PutUint32(ev[4:], s.nowLocked())
			owner.client.order.PutUint32(ev[8:], owner.window)
			owner.client.order.PutUint32(ev[12:], rootWindowID)
			owner.client.order.PutUint32(ev[16:], selection)
			owner.client.order.PutUint32(ev[20:], atomString)
			owner.client.order.PutUint32(ev[24:], s.atomMottySel)
			owner.client.send(ev)
		}
		return true
	}
	if prop == 0 {
		return true
	}
	if propVal, ok := s.root.props[prop]; ok && propVal.format == 8 {
		text := string(propVal.data)
		if text != "" {
			s.remoteClipboard = text
			s.hasRemoteClipboard = true
			s.emitLocked(Event{Kind: EventClipboard})
		}
		delete(s.root.props, prop)
	}
	return true
}

// SetClipboard makes text the X clipboard's contents on behalf of this
// computer, taking CLIPBOARD ownership away from any X client.
func (s *Server) SetClipboard(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.selectionAtomsLocked()
	s.localClipboard = text
	old, had := s.selectionOwner[s.atomClipboard]
	if had && old.client != nil {
		s.sendSelectionClearLocked(s.atomClipboard, old)
	}
	s.selectionOwner[s.atomClipboard] = selectionOwner{client: nil, window: 0, time: s.nowLocked()}
}

// RemoteClipboard returns text an X client put on CLIPBOARD since the previous
// call.
func (s *Server) RemoteClipboard() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.hasRemoteClipboard {
		return "", false
	}
	s.hasRemoteClipboard = false
	text := s.remoteClipboard
	s.remoteClipboard = ""
	return text, true
}
