// Copyright 2026 The Go Authors. All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package ssh

import "testing"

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

	list.abandon(confirmed[0].localId)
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
