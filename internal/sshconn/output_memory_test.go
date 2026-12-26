package sshconn

import (
	"bytes"
	"testing"
)

func TestOutputBurstReleasesStorageWithoutReordering(t *testing.T) {
	var b outputBuffer
	b.init(func() {})
	flood := bytes.Repeat([]byte("log\n"), maxPendingOutput/4)
	b.put(flood)
	got := b.drain([]byte("start"))
	if !bytes.Equal(got[5:], flood) || string(got[:5]) != "start" {
		t.Fatal("drain overwrote a pending prefix or lost the burst")
	}
	b.put([]byte("prompt"))
	got = b.drain(got[len(got)-4:])
	if string(got) != "log\nprompt" || cap(b.data) >= len(flood) {
		t.Fatal("small drain lost the suffix or retained the flood buffer")
	}
}
