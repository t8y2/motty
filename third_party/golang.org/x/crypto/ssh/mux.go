// Copyright 2013 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"sync"
	"sync/atomic"
	"time"
)

// debugMux, if set, causes messages in the connection protocol to be
// logged.
const debugMux = false

// chanList is a thread safe channel list.
// Bound the IDs held by canceled contextual channels when an unresponsive
// peer will not answer open or close. Ordinary SSH channels are unaffected.
const maxContextualChannels = 16

type chanList struct {
	// protects concurrent access to chans
	sync.Mutex

	// chans are indexed by the local id of the channel, which the
	// other side should send in the PeersId field.
	chans      []*channel
	contextual int

	// This is a debugging aid: it offsets all IDs by this
	// amount. This helps distinguish otherwise identical
	// server/client muxes
	offset uint32

	// closed is set by dropAll.
	closed bool

	// ended is closed when the next channel ends, and nil until someone asks.
	ended chan struct{}
}

// add stores the given channel and assigns its localId while holding the
// lock, so that getChan can never return a channel whose localId is not yet
// initialized. Once dropAll has been called, add leaves the channel
// unregistered and returns an error.
func (c *chanList) add(ch *channel) error {
	c.Lock()
	defer c.Unlock()
	if c.closed {
		return io.EOF
	}
	if ch.contextual {
		if c.contextual >= maxContextualChannels {
			return errors.New("ssh: too many contextual channels awaiting peer")
		}
		c.contextual++
	}
	for i := range c.chans {
		if c.chans[i] == nil {
			c.chans[i] = ch
			ch.localId = uint32(i) + c.offset
			return nil
		}
	}
	c.chans = append(c.chans, ch)
	ch.localId = uint32(len(c.chans)-1) + c.offset
	return nil
}

// getChan returns the channel for the given ID.
func (c *chanList) getChan(id uint32) *channel {
	id -= c.offset

	c.Lock()
	defer c.Unlock()
	if id < uint32(len(c.chans)) {
		return c.chans[id]
	}
	return nil
}

// confirm releases an established channel's contextual slot, so ordinary open
// channels do not count against the bound on abandoned open attempts.
func (c *chanList) confirm(id uint32) {
	id -= c.offset
	c.Lock()
	defer c.Unlock()
	if id < uint32(len(c.chans)) {
		if ch := c.chans[id]; ch != nil && ch.contextual {
			ch.contextual = false
			c.contextual--
		}
	}
}

// abandon counts a channel whose local ID stays allocated until the peer
// answers its close, even when the open itself had already been confirmed. The
// peer may have closed ch first, and another channel may have its ID by now.
func (c *chanList) abandon(ch *channel) {
	id := ch.localId - c.offset
	c.Lock()
	defer c.Unlock()
	if id < uint32(len(c.chans)) && c.chans[id] == ch && !ch.contextual {
		ch.contextual = true
		c.contextual++
		c.tellEnded()
	}
}

// inUse counts the channels the peer has confirmed and nobody has abandoned. What
// it returns with the count is closed when the next channel ends.
func (c *chanList) inUse() (int, <-chan struct{}) {
	c.Lock()
	defer c.Unlock()
	n := 0
	for _, ch := range c.chans {
		if ch != nil && !ch.contextual && ch.established.Load() {
			n++
		}
	}
	if c.ended == nil {
		c.ended = make(chan struct{})
	}
	return n, c.ended
}

// tellEnded is called with the lock held.
func (c *chanList) tellEnded() {
	if c.ended != nil {
		close(c.ended)
		c.ended = nil
	}
}

func (c *chanList) remove(id uint32) {
	id -= c.offset
	c.Lock()
	if id < uint32(len(c.chans)) {
		if ch := c.chans[id]; ch != nil && ch.contextual {
			c.contextual--
		}
		c.chans[id] = nil
		c.tellEnded()
	}
	c.Unlock()
}

// dropAll forgets all channels it knows, returning them in a slice. No
// channel can be added afterwards.
func (c *chanList) dropAll() []*channel {
	c.Lock()
	defer c.Unlock()
	var r []*channel

	for _, ch := range c.chans {
		if ch == nil {
			continue
		}
		r = append(r, ch)
	}
	c.chans = nil
	c.contextual = 0
	c.closed = true
	c.tellEnded()
	return r
}

// mux represents the state for the SSH connection protocol, which
// multiplexes many channels onto a single packet transport.
type mux struct {
	conn     packetConn
	chanList chanList

	incomingChannels chan NewChannel

	globalSentMu      sync.Mutex
	globalSentPending atomic.Bool
	globalResponses   chan interface{}
	incomingRequests  chan *Request

	errCond *sync.Cond
	err     error

	// heard is when the peer last sent data, or made room for ours, on any
	// channel, as the time since the connection started.
	started time.Time
	heard   atomic.Int64
}

// When debugging, each new chanList instantiation has a different
// offset.
var globalOff uint32

func (m *mux) Wait() error {
	m.errCond.L.Lock()
	defer m.errCond.L.Unlock()
	for m.err == nil {
		m.errCond.Wait()
	}
	return m.err
}

// newMux returns a mux that runs over the given connection.
func newMux(p packetConn) *mux {
	m := &mux{
		conn:             p,
		incomingChannels: make(chan NewChannel, chanSize),
		globalResponses:  make(chan interface{}, 1),
		incomingRequests: make(chan *Request, chanSize),
		errCond:          newCond(),
		started:          time.Now(),
	}
	if debugMux {
		m.chanList.offset = atomic.AddUint32(&globalOff, 1)
	}

	go m.loop()
	return m
}

func (m *mux) sendMessage(msg interface{}) error {
	p := Marshal(msg)
	if debugMux {
		log.Printf("send global(%d): %#v", m.chanList.offset, msg)
	}
	return m.conn.writePacket(p)
}

func (m *mux) SendRequest(name string, wantReply bool, payload []byte) (bool, []byte, error) {
	if wantReply {
		m.globalSentMu.Lock()
		defer m.globalSentMu.Unlock()

		// Open the gate so that responses arriving while this request is in
		// flight are allowed to reach globalResponses. Any response arriving
		// while no request is pending is dropped by handleGlobalPacket.
		m.globalSentPending.Store(true)
		defer m.globalSentPending.Store(false)

		// Drain any spurious responses that may have been buffered. This prevents
		// a previously buffered unexpected response from being consumed instead
		// of the actual response for this request.
	drain:
		for {
			select {
			case _, ok := <-m.globalResponses:
				if !ok {
					break drain
				}
			default:
				break drain
			}
		}
	}

	if err := m.sendMessage(globalRequestMsg{
		Type:      name,
		WantReply: wantReply,
		Data:      payload,
	}); err != nil {
		return false, nil, err
	}

	if !wantReply {
		return false, nil, nil
	}

	msg, ok := <-m.globalResponses
	if !ok {
		return false, nil, io.EOF
	}
	switch msg := msg.(type) {
	case *globalRequestFailureMsg:
		return false, msg.Data, nil
	case *globalRequestSuccessMsg:
		return true, msg.Data, nil
	default:
		return false, nil, fmt.Errorf("ssh: unexpected response to request: %#v", msg)
	}
}

// ackRequest must be called after processing a global request that
// has WantReply set.
func (m *mux) ackRequest(ok bool, data []byte) error {
	if ok {
		return m.sendMessage(globalRequestSuccessMsg{Data: data})
	}
	return m.sendMessage(globalRequestFailureMsg{Data: data})
}

func (m *mux) Close() error {
	return m.conn.Close()
}

// loop runs the connection machine. It will process packets until an
// error is encountered. To synchronize on loop exit, use mux.Wait.
func (m *mux) loop() {
	var err error
	for err == nil {
		err = m.onePacket()
	}

	for _, ch := range m.chanList.dropAll() {
		ch.close()
	}

	close(m.incomingChannels)
	close(m.incomingRequests)
	close(m.globalResponses)

	m.conn.Close()

	m.errCond.L.Lock()
	m.err = err
	m.errCond.Broadcast()
	m.errCond.L.Unlock()

	if debugMux {
		log.Println("loop exit", err)
	}
}

// onePacket reads and processes one packet.
func (m *mux) onePacket() error {
	packet, err := m.conn.readPacket()
	if err != nil {
		return err
	}

	if debugMux {
		if packet[0] == msgChannelData || packet[0] == msgChannelExtendedData {
			log.Printf("decoding(%d): data packet - %d bytes", m.chanList.offset, len(packet))
		} else {
			p, _ := decode(packet)
			log.Printf("decoding(%d): %d %#v - %d bytes", m.chanList.offset, packet[0], p, len(packet))
		}
	}

	switch packet[0] {
	case msgChannelOpen:
		return m.handleChannelOpen(packet)
	case msgGlobalRequest, msgRequestSuccess, msgRequestFailure:
		return m.handleGlobalPacket(packet)
	case msgUnimplemented:
		return m.handleUnimplemented(packet)
	case msgPing:
		var msg pingMsg
		if err := Unmarshal(packet, &msg); err != nil {
			return fmt.Errorf("failed to unmarshal ping@openssh.com message: %w", err)
		}
		return m.sendMessage(pongMsg(msg))
	}

	// assume a channel packet.
	if len(packet) < 5 {
		return parseError(packet[0])
	}
	id := binary.BigEndian.Uint32(packet[1:])
	ch := m.chanList.getChan(id)
	if ch == nil {
		return m.handleUnknownChannelPacket(id, packet)
	}
	switch packet[0] {
	case msgChannelData, msgChannelExtendedData, msgChannelWindowAdjust:
		m.heard.Store(int64(time.Since(m.started)))
	}

	return ch.handlePacket(packet)
}

func (m *mux) handleGlobalPacket(packet []byte) error {
	msg, err := decode(packet)
	if err != nil {
		return err
	}

	switch msg := msg.(type) {
	case *globalRequestMsg:
		m.incomingRequests <- &Request{
			Type:      msg.Type,
			WantReply: msg.WantReply,
			Payload:   msg.Data,
			mux:       m,
		}
	case *globalRequestSuccessMsg, *globalRequestFailureMsg:
		// Drop responses that arrive when no SendRequest is waiting, to
		// prevent a malicious peer from staging responses for a future
		// caller.
		if !m.globalSentPending.Load() {
			return nil
		}
		select {
		case m.globalResponses <- msg:
		default:
		}
	default:
		panic(fmt.Sprintf("not a global message %#v", msg))
	}

	return nil
}

func (m *mux) handleUnimplemented(packet []byte) error {
	var msg unimplementedMsg
	if err := Unmarshal(packet, &msg); err != nil {
		return err
	}
	// Some servers (such as restricted bastions) answer an unsupported
	// SSH_MSG_GLOBAL_REQUEST (for example keepalive@openssh.com) with
	// SSH_MSG_UNIMPLEMENTED instead of SSH_MSG_REQUEST_FAILURE. Unblock
	// a pending SendRequest as a failure rather than letting it hang until a
	// keepalive or caller timeout.
	if m.globalSentPending.Load() {
		if seqTracker, ok := m.conn.(interface{ lastGlobalRequestSeq() (uint32, bool) }); ok {
			seq, hasSeq := seqTracker.lastGlobalRequestSeq()
			if !hasSeq || msg.SeqNum != seq {
				return nil
			}
		}
		select {
		case m.globalResponses <- &globalRequestFailureMsg{}:
		default:
		}
	}
	return nil
}

// handleChannelOpen schedules a channel to be Accept()ed.
func (m *mux) handleChannelOpen(packet []byte) error {
	var msg channelOpenMsg
	if err := Unmarshal(packet, &msg); err != nil {
		return err
	}

	if msg.MaxPacketSize < minPacketLength || msg.MaxPacketSize > 1<<31 {
		failMsg := channelOpenFailureMsg{
			PeersID:  msg.PeersID,
			Reason:   ConnectionFailed,
			Message:  "invalid request",
			Language: "en_US.UTF-8",
		}
		return m.sendMessage(failMsg)
	}

	c, err := m.newChannel(msg.ChanType, channelInbound, msg.TypeSpecificData, false)
	if err != nil {
		return err
	}
	c.remoteId = msg.PeersID
	c.maxRemotePayload = msg.MaxPacketSize
	c.remoteWin.add(msg.PeersWindow)
	m.incomingChannels <- c
	return nil
}

func (m *mux) OpenChannel(chanType string, extra []byte) (Channel, <-chan *Request, error) {
	ch, err := m.openChannel(context.Background(), chanType, extra, false)
	if err != nil {
		return nil, nil, err
	}

	return ch, ch.incomingRequests, nil
}

func (m *mux) openChannel(ctx context.Context, chanType string, extra []byte, contextual bool) (*channel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ch, err := m.newChannel(chanType, channelOutbound, extra, contextual)
	if err != nil {
		return nil, err
	}

	open := channelOpenMsg{
		ChanType:         chanType,
		PeersWindow:      ch.myWindow,
		MaxPacketSize:    channelMaxPacket,
		TypeSpecificData: extra,
		PeersID:          ch.localId,
	}
	if err := m.sendMessage(open); err != nil {
		return nil, err
	}

	var msg interface{}
	var ok bool
	select {
	case msg, ok = <-ch.msg:
	case <-ctx.Done():
		// We cannot remove the ID until the peer replies: a late response
		// would be for an unknown (or even reused) channel. Let the mux
		// close any late confirmation without retaining a waiting goroutine.
		if !ch.openReply.CompareAndSwap(openWaiting, openAbandoned) {
			if msg := <-ch.msg; msg != nil {
				if _, confirmed := msg.(*channelOpenConfirmMsg); confirmed {
					ch.Abort()
				}
			}
		}
		return nil, ctx.Err()
	}
	if !ok {
		return nil, io.EOF
	}
	switch msg := msg.(type) {
	case *channelOpenConfirmMsg:
		return ch, nil
	case *channelOpenFailureMsg:
		return nil, &OpenChannelError{msg.Reason, msg.Message}
	default:
		return nil, fmt.Errorf("ssh: unexpected packet in response to channel open: %T", msg)
	}
}

func (m *mux) handleUnknownChannelPacket(id uint32, packet []byte) error {
	msg, err := decode(packet)
	if err != nil {
		return err
	}

	switch msg := msg.(type) {
	// RFC 4254 section 5.4 says unrecognized channel requests should
	// receive a failure response.
	case *channelRequestMsg:
		if msg.WantReply {
			return m.sendMessage(channelRequestFailureMsg{
				PeersID: msg.PeersID,
			})
		}
		return nil
	default:
		return fmt.Errorf("ssh: invalid channel %d", id)
	}
}
