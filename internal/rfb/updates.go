package rfb

import (
	"encoding/binary"
	"slices"
)

const messageContinuousUpdates byte = 150

type updateMode uint8

const (
	updateIdle             updateMode = iota
	updatePull                        // waiting for one FramebufferUpdateRequest reply
	updatePush                        // the server is sending continuous updates
	updateStopping                    // waiting for EndOfContinuousUpdates
	updateStoppingWithPull            // the marker is followed by one requested update
)

// SetActive says whether anyone can see the desktop. Hidden clients stop
// requesting updates and disable continuous updates if they were enabled.
func (client *Client) SetActive(active bool) {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.active = active
	if err := client.advanceUpdatesLocked(false); err != nil {
		_ = client.Close()
	}
}

// RefreshFrame asks the server to resend all pixels of the current region.
// Legacy servers first finish their outstanding request. With continuous
// updates, the full request can go out immediately.
func (client *Client) RefreshFrame() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.refresh = true
	return client.advanceUpdatesLocked(false)
}

type qualityChange struct {
	format    PixelFormat
	encodings []int32
}

// SetQuality changes the pixel format and the encodings in order of preference
// of a connection that is running, with the same meaning as Config.PixelFormat
// and Config.Encodings (nil encodings are DefaultEncodings). The whole desktop
// is then sent again, in the new format.
//
// A server answers a FramebufferUpdateRequest in the format it has when it
// answers, so a client cannot tell in which format a reply to a request that is
// already outstanding comes. In pull mode the change waits for that reply.
// In continuous mode EndOfContinuousUpdates marks the boundary instead.
func (client *Client) SetQuality(format PixelFormat, encodings []int32) error {
	if encodings == nil {
		encodings = DefaultEncodings
	}
	change := qualityChange{format: format, encodings: encodings}
	client.mu.Lock()
	defer client.mu.Unlock()
	client.pending = &change
	return client.advanceUpdatesLocked(false)
}

// applyQualityLocked sends the change; no request is outstanding. client.mu is
// held, which keeps Run from making one meanwhile.
func (client *Client) applyQualityLocked(change qualityChange) error {
	message := make([]byte, 0, 20+4+4*len(change.encodings))
	message = append(message, change.format.message()...)
	message = append(message, encodingsMessage(change.encodings)...)
	client.requestedContinuous = client.tightContinuous || slices.Contains(change.encodings, encodingContinuousUpdates)
	client.wireFormat, client.formatChanged, client.refresh = change.format, true, true
	return client.write(message)
}

// SetRequestRegion limits the framebuffer updates the client asks the server
// for to the rectangle at (x, y) of width x height in framebuffer pixels; a
// zero width or height asks for the whole desktop again. The next request is
// for all of the area, as the client may have none of what lies in it yet.
// Updates the server sends outside the region are still decoded: a server is
// free to send more than was asked.
func (client *Client) SetRequestRegion(x, y, width, height int) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.regionX, client.regionY, client.regionWidth, client.regionHeight = x, y, width, height
	client.refresh = true
	return client.advanceUpdatesLocked(false)
}

// regionLocked is the rectangle the next request asks for: the region set by
// SetRequestRegion cut to the framebuffer, or the whole framebuffer when none
// was set or none of it is left. client.mu is held.
func (client *Client) regionLocked() (x, y, width, height int) {
	if client.regionWidth > 0 && client.regionHeight > 0 {
		left, top := max(client.regionX, 0), max(client.regionY, 0)
		right := min(client.regionX+client.regionWidth, client.width)
		bottom := min(client.regionY+client.regionHeight, client.height)
		if right > left && bottom > top {
			return left, top, right - left, bottom - top
		}
	}
	return 0, 0, client.width, client.height
}

// clampRegionLocked forgets a region the framebuffer of width x height no
// longer holds, so that requests ask for the whole new desktop. client.mu is
// held.
func (client *Client) clampRegionLocked(width, height int) {
	if client.regionWidth > 0 && client.regionHeight > 0 &&
		(client.regionX < 0 || client.regionY < 0 ||
			client.regionX+client.regionWidth > width || client.regionY+client.regionHeight > height) {
		client.regionX, client.regionY, client.regionWidth, client.regionHeight = 0, 0, 0, 0
	}
}

// advanceUpdatesLocked applies changes and sends requests in wire order.
// forceRefresh allows a legacy resize to finish even while hidden.
func (client *Client) advanceUpdatesLocked(forceRefresh bool) error {
	switch client.updates {
	case updatePull, updateStopping, updateStoppingWithPull:
		return nil
	case updatePush:
		if !client.active || client.pending != nil {
			if !client.active {
				client.refresh = true
			}
			client.updates = updateStopping
			message := [10]byte{messageContinuousUpdates}
			return client.write(message[:])
		}
		if client.refresh {
			// The server sends the stop marker before the reply to the full
			// request. Send both commands together so the refresh never waits
			// for another screen change or an extra network round trip.
			message := [20]byte{messageContinuousUpdates}
			request := client.updateMessageLocked(3, 0)
			copy(message[10:], request[:])
			client.refresh = false
			client.updates = updateStoppingWithPull
			return client.write(message[:])
		}
		return nil
	}

	if client.pending != nil {
		if err := client.applyQualityLocked(*client.pending); err != nil {
			return err
		}
		client.pending = nil
	}
	if !client.running || (!client.active && !forceRefresh) {
		return nil
	}
	if client.refresh || !client.supportsContinuous || !client.requestedContinuous {
		return client.requestUpdateLocked()
	}
	return client.enableContinuousLocked()
}

func (client *Client) firstUpdate() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.running, client.refresh = true, true
	return client.requestUpdateLocked()
}

func (client *Client) requestUpdateLocked() error {
	flag := byte(1)
	if client.refresh {
		flag, client.refresh = 0, false
	}
	message := client.updateMessageLocked(3, flag)
	client.updates = updatePull
	return client.write(message[:])
}

func (client *Client) enableContinuousLocked() error {
	message := client.updateMessageLocked(messageContinuousUpdates, 1)
	client.updates = updatePush
	return client.write(message[:])
}

func (client *Client) updateMessageLocked(kind, flag byte) [10]byte {
	x, y, width, height := client.regionLocked()
	message := [10]byte{kind, flag}
	binary.BigEndian.PutUint16(message[2:], uint16(x))
	binary.BigEndian.PutUint16(message[4:], uint16(y))
	binary.BigEndian.PutUint16(message[6:], uint16(width))
	binary.BigEndian.PutUint16(message[8:], uint16(height))
	return message
}

func (client *Client) endContinuousUpdates() error {
	client.mu.Lock()
	defer client.mu.Unlock()
	client.supportsContinuous = true
	switch client.updates {
	case updateStopping:
		client.updates = updateIdle
	case updateStoppingWithPull:
		client.updates = updatePull
	}
	return client.advanceUpdatesLocked(false)
}

func (client *Client) framebufferUpdated(resized, sizeChanged bool) error {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.updates == updatePull {
		client.updates = updateIdle
	}
	if resized {
		client.refresh = true
	}
	if sizeChanged && client.updates == updatePush && client.active && !client.refresh && client.pending == nil {
		// ExtendedDesktopSize already marks the new pixels as changed. Update
		// the subscription's bounds without forcing another layout response.
		return client.enableContinuousLocked()
	}
	return client.advanceUpdatesLocked(resized && (!client.supportsContinuous || !client.requestedContinuous))
}
