package workbench

import (
	"time"

	"motty/internal/zmodem"
)

// terminalTransferRate measures the current file from the UI's latest protocol
// progress. A starting offset, file switch or protocol rewind is not new
// throughput. The card samples on the window thread, never the protocol thread.
type terminalTransferRate struct {
	name     string
	files    int
	done     int64
	rewinds  uint64
	at       time.Duration
	rate     float64
	measured bool
}

func (r *terminalTransferRate) sample(now time.Duration, p zmodem.Progress) (bytesPerSecond int64, measured bool) {
	if p.Name == "" || p.Name != r.name || p.Files != r.files || p.Done < r.done || p.Rewinds != r.rewinds || now < r.at {
		*r = terminalTransferRate{name: p.Name, files: p.Files, done: p.Done, rewinds: p.Rewinds, at: now}
		return 0, false
	}
	if elapsed := now - r.at; elapsed >= time.Second {
		instant := float64(p.Done-r.done) / elapsed.Seconds()
		if instant == 0 || r.rate == 0 {
			r.rate = instant
		} else {
			r.rate = 0.6*r.rate + 0.4*instant
		}
		r.done, r.at, r.measured = p.Done, now, true
	}
	return int64(r.rate), r.measured
}
