//go:build js

package sftpsync

import "errors"

// ErrMergeQueueFull is returned when the pending merge queue is at capacity.
var ErrMergeQueueFull = errors.New("sftpsync: pending merge queue is full")

// PendingUpload is a stub on Web/WASM builds.
type PendingUpload struct {
	Path string
	Stat RemoteStat
}

// PendingSpool is a stub on Web/WASM builds.
type PendingSpool struct{}

func NewPendingSpool(string) *PendingSpool           { return nil }
func (*PendingSpool) Load() ([]PendingUpload, error) { return nil, nil }
func (*PendingSpool) Stage([]byte, RemoteStat) (PendingUpload, func(), error) {
	return PendingUpload{}, nil, nil
}
func (*PendingSpool) Read(PendingUpload) ([]byte, error) { return nil, nil }
func (*PendingSpool) Remove(PendingUpload) error         { return nil }
