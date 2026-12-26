// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import (
	"testing"
	"testing/synctest"
	"time"
)

func TestChanListBoundsOnlyUnconfirmedOrAbandonedContextualChannels(t *testing.T) {
	var list chanList
	confirmed := make([]*channel, 0, maxContextualChannels+1)
	for i := 0; i < maxContextualChannels+1; i++ {
		ch := &channel{contextual: true}
		if err := list.add(ch); err != nil {
			t.Fatalf("confirmed channel %d: %v", i, err)
		}
		list.confirm(ch.localId)
		confirmed = append(confirmed, ch)
	}

	pending := make([]*channel, 0, maxContextualChannels)
	for i := 0; i < maxContextualChannels; i++ {
		ch := &channel{contextual: true}
		if err := list.add(ch); err != nil {
			t.Fatalf("pending channel %d: %v", i, err)
		}
		pending = append(pending, ch)
	}
	extra := &channel{contextual: true}
	if err := list.add(extra); err == nil {
		t.Fatal("expected unconfirmed contextual channels to be bounded")
	}

	list.abandon(confirmed[0])
	if err := list.add(extra); err == nil {
		t.Fatal("expected an abandoned confirmed channel to count again")
	}
	list.remove(confirmed[0].localId)
	if err := list.add(extra); err == nil {
		t.Fatal("the remaining pending channels should still reach the bound")
	}
	list.remove(pending[0].localId)
	if err := list.add(extra); err != nil {
		t.Fatalf("removing a pending channel should free its slot: %v", err)
	}
	for _, ch := range pending[1:] {
		list.remove(ch.localId)
	}
	extra2 := &channel{contextual: true}
	if err := list.add(extra2); err != nil {
		t.Fatalf("removing pending channels should free their slots: %v", err)
	}
}

func TestChanListCountsChannelsInUse(t *testing.T) {
	var list chanList
	open := func(contextual, answered bool) *channel {
		t.Helper()
		ch := &channel{contextual: contextual}
		if err := list.add(ch); err != nil {
			t.Fatal(err)
		}
		if answered {
			ch.established.Store(true)
			list.confirm(ch.localId)
		}
		return ch
	}
	want := func(n int, when string) (ended <-chan struct{}) {
		t.Helper()
		got, ended := list.inUse()
		if got != n {
			t.Fatalf("%s: %d channels in use, want %d", when, got, n)
		}
		return ended
	}
	told := func(ended <-chan struct{}) bool {
		select {
		case <-ended:
			return true
		default:
			return false
		}
	}
	open(true, false)
	open(false, false)
	want(0, "nothing confirmed")
	ended := open(true, true)
	open(false, true)
	signal := want(2, "two confirmed")
	if told(signal) {
		t.Fatal("told that a channel ended while all were open")
	}

	// The peer closed the channel before it was aborted here, and its ID went to
	// the next one opened.
	list.remove(ended.localId)
	if !told(signal) {
		t.Fatal("not told that the peer closed a channel")
	}
	next := open(true, true)
	if next.localId != ended.localId {
		t.Fatalf("the freed ID %d was not reused", ended.localId)
	}
	list.abandon(ended)
	signal = want(2, "after aborting a channel that had already ended")
	list.abandon(next)
	if !told(signal) {
		t.Fatal("not told that a channel was aborted")
	}
	signal = want(1, "after aborting a live channel")
	list.dropAll()
	if !told(signal) {
		t.Fatal("not told that the connection ended")
	}
}

// What moves on one channel is heard on all of them, and what only answers or
// asks something is not heard at all.
func TestHeardFollowsTheDataOfEveryChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var conn *muxPipeConn
		conn = newMuxPipeConn(func(_ uint32, packet []byte) {
			var open channelOpenMsg
			if packet[0] == msgChannelOpen && Unmarshal(packet, &open) == nil {
				conn.push(Marshal(&channelOpenConfirmMsg{PeersID: open.PeersID, MyWindow: 1, MaxPacketSize: channelMaxPacket}))
			}
		})
		client := newMux(conn)
		defer client.Wait()
		defer conn.Close()
		var quiet AbortableChannel
		var busy *channel
		for range 2 {
			ch, err := client.openChannel(t.Context(), "session", nil, true)
			if err != nil {
				t.Fatal(err)
			}
			quiet, busy = busy, ch
		}
		type channelExtendedDataMsg struct {
			PeersID uint32 `sshtype:"95"`
			Code    uint32
			Data    []byte
		}
		for _, arrives := range []struct {
			what   string
			packet any
			heard  bool
		}{
			{"the answer to a keepalive", &globalRequestSuccessMsg{}, false},
			{"a keepalive on the channel", &channelRequestMsg{PeersID: busy.localId, Request: "keepalive@openssh.com"}, false},
			{"output", &channelDataMsg{PeersID: busy.localId, Length: 1, Rest: []byte("x")}, true},
			{"error output", &channelExtendedDataMsg{PeersID: busy.localId, Code: 1, Data: []byte("x")}, true},
			{"room for more input", &windowAdjustMsg{PeersID: busy.localId, AdditionalBytes: 1}, true},
			{"the end of the output", &channelEOFMsg{PeersID: busy.localId}, false},
		} {
			time.Sleep(time.Second)
			conn.push(Marshal(arrives.packet))
			synctest.Wait()
			if heard := time.Since(quiet.Heard()) == 0; heard != arrives.heard {
				t.Errorf("%s: heard = %v, want %v", arrives.what, heard, arrives.heard)
			}
		}
	})
}
