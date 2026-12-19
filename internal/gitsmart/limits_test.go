package gitsmart

import "testing"

func TestApplyDeltaRejectsHugeTarget(t *testing.T) {
	// source size 0, target size 2^40
	delta := []byte{0x00, 0x80, 0x80, 0x80, 0x80, 0x80, 0x20}
	if _, err := applyDelta(nil, delta); err == nil {
		t.Fatal("expected error for oversized target")
	}
}

func TestApplyDeltaRejectsCopyBeyondTarget(t *testing.T) {
	base := make([]byte, 100)
	// source 100, target 1, copy 100 bytes (offset 0, length 100)
	delta := []byte{100, 1, 0x90, 100}
	if _, err := applyDelta(base, delta); err == nil {
		t.Fatal("expected error when copy exceeds declared target")
	}
}
