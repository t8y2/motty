//go:build !windows

package trzsz

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The reference programs speak protocol 2 when the terminal offers it, and
// the transfer then streams its data instead of waiting for every chunk.

func TestInteropNegotiatesTheStreamingProtocol(t *testing.T) {
	remote := t.TempDir()
	writeFile(t, filepath.Join(remote, "a.bin"), randomBytes(t, 300<<10))
	local := t.TempDir()
	p := startPeer(t, remote, "tsz", "a.bin")
	trigger, rest := p.trigger(t)
	engine, err := NewReceive(local, trigger)
	if err != nil {
		t.Fatal(err)
	}
	p.pump(t, engine, rest)
	if engine.protocol != 2 {
		t.Fatalf("negotiated protocol %d, want 2", engine.protocol)
	}
	compareTree(t, remote, local)
}

func TestInteropReceivesALargeFileStreaming(t *testing.T) {
	remote := t.TempDir()
	data := randomBytes(t, 6<<20)
	writeFile(t, filepath.Join(remote, "big.bin"), data)
	writeFile(t, filepath.Join(remote, "text.txt"), bytes.Repeat([]byte("compressible line\n"), 200000))
	writeFile(t, filepath.Join(remote, "empty.txt"), nil)
	local := t.TempDir()
	p := startPeer(t, remote, "tsz", "big.bin", "text.txt", "empty.txt")
	trigger, rest := p.trigger(t)
	engine, err := NewReceive(local, trigger)
	if err != nil {
		t.Fatal(err)
	}
	p.pump(t, engine, rest)
	compareTree(t, remote, local)
}

func TestInteropSendsALargeFileStreaming(t *testing.T) {
	source := t.TempDir()
	writeFile(t, filepath.Join(source, "big.bin"), randomBytes(t, 6<<20))
	writeFile(t, filepath.Join(source, "text.txt"), bytes.Repeat([]byte("compressible line\n"), 200000))
	writeFile(t, filepath.Join(source, "empty.txt"), nil)
	remote := t.TempDir()
	p := startPeer(t, remote, "trz")
	trigger, rest := p.trigger(t)
	engine, err := NewSend(sendFiles(t, source, "big.bin", "text.txt", "empty.txt"), trigger)
	if err != nil {
		t.Fatal(err)
	}
	p.pump(t, engine, rest)
	if engine.protocol != 2 {
		t.Fatalf("negotiated protocol %d, want 2", engine.protocol)
	}
	compareTree(t, source, remote)
}

// latency is the one-way delay the slow-link tests and benchmarks put on every
// write, so a round trip costs twice this.
const latency = 20 * time.Millisecond

// Over a long link, protocol 1 sends a chunk and waits a round trip for its
// acknowledgement before the next one leaves. Protocol 2 keeps sending: by the
// time the first acknowledgement is back, many data lines are already out.
// Counting them checks the pipelining itself rather than a timing budget that
// a slow or race-enabled machine could miss.

func TestInteropSendsAheadOfAcknowledgementsOverASlowLink(t *testing.T) {
	source := t.TempDir()
	writeFile(t, filepath.Join(source, "big.bin"), randomBytes(t, 8<<20))
	remote := t.TempDir()
	p := startSlowPeer(t, latency, remote, "trz")
	trigger, rest := p.trigger(t)
	engine, err := NewSend(sendFiles(t, source, "big.bin"), trigger)
	if err != nil {
		t.Fatal(err)
	}
	p.pump(t, engine, rest)
	compareTree(t, source, remote)
	if engine.stats.mostInFlight < 4 {
		t.Fatalf("at most %d data lines were waiting for an acknowledgement, want several", engine.stats.mostInFlight)
	}
}

// A tsz that streams does not wait for an answer per chunk, so over the same
// slow link the file arrives in a fraction of the time protocol 1 takes. Both
// runs share the machine and the moment, so a slow or race-enabled build slows
// them alike and only the ratio is checked.
func TestInteropReceivesWithoutAskingPerChunkOverASlowLink(t *testing.T) {
	remote := t.TempDir()
	writeFile(t, filepath.Join(remote, "big.bin"), randomBytes(t, 8<<20))
	receive := func(protocol int) time.Duration {
		local := t.TempDir()
		p := startSlowPeer(t, latency, remote, "tsz", "big.bin")
		trigger, rest := p.trigger(t)
		engine, err := newReceive(local, trigger, protocol, false)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		p.pump(t, engine, rest)
		took := time.Since(start)
		compareTree(t, remote, local)
		return took
	}
	stopAndWait, streaming := receive(1), receive(streamProtocol)
	if streaming*3 > stopAndWait*2 {
		t.Fatalf("the file took %v under protocol 2 and %v under protocol 1; want streaming well ahead", streaming, stopAndWait)
	}
}

// BenchmarkSlowLink compares the two protocols moving the same file over the
// same delayed link. Run it with MOTTY_TRZSZ_TSZ and MOTTY_TRZSZ_TRZ set:
//
//	go test -run '^$' -bench SlowLink -benchtime 3x ./internal/trzsz
func BenchmarkSlowLink(b *testing.B) {
	const size = 8 << 20
	data := randomBytes(b, size)
	for _, protocol := range []int{1, streamProtocol} {
		for _, direction := range []string{"download", "upload"} {
			b.Run(fmt.Sprintf("protocol%d/%s", protocol, direction), func(b *testing.B) {
				b.SetBytes(size)
				for range b.N {
					b.StopTimer()
					source, target := b.TempDir(), b.TempDir()
					writeFile(b, filepath.Join(source, "big.bin"), data)
					var p *peer
					if direction == "download" {
						p = startSlowPeer(b, latency, source, "tsz", "big.bin")
					} else {
						p = startSlowPeer(b, latency, target, "trz")
					}
					trigger, rest := p.trigger(b)
					var engine *Transfer
					var err error
					if direction == "download" {
						engine, err = newReceive(target, trigger, protocol, false)
					} else {
						engine, err = newSend(sendFiles(b, source, "big.bin"), trigger, protocol, false)
					}
					if err != nil {
						b.Fatal(err)
					}
					b.StartTimer()
					p.pump(b, engine, rest)
				}
			})
		}
	}
}

func randomBytes(t testing.TB, size int) []byte {
	t.Helper()
	data := make([]byte, size)
	if _, err := rand.Read(data); err != nil {
		t.Fatal(err)
	}
	return data
}

func sendFiles(t testing.TB, dir string, names ...string) []SendFile {
	t.Helper()
	files := make([]SendFile, 0, len(names))
	for _, name := range names {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, SendFile{
			Path: filepath.Join(dir, name), Rel: []string{name}, Size: info.Size(),
			Mode: uint32(info.Mode().Perm()), ModTime: info.ModTime(),
		})
	}
	return files
}
