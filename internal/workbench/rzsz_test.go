package workbench

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/serial"
	"motty/internal/zmodem"
)

// zrinit is the header lrzsz rz sends while it waits for a file.
const zrinit = "**\x18B0100000023be50\r\x8a\x11"

type collectBuffer struct {
	buf  *bytes.Buffer
	name *string
}

func (c *collectBuffer) Open(info zmodem.FileInfo) (io.WriteCloser, error) {
	*c.name = info.Name
	return nopBuf{c.buf}, nil
}

type nopBuf struct{ *bytes.Buffer }

func (nopBuf) Close() error { return nil }

func waitForRZSZReport(t *testing.T, mu *sync.Mutex, reports *[]gate.ProgressReport, match func(gate.ProgressReport) bool) gate.ProgressReport {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mu.Lock()
		for _, report := range *reports {
			if match(report) {
				mu.Unlock()
				return report
			}
		}
		mu.Unlock()
		time.Sleep(10 * time.Millisecond)
	}
	mu.Lock()
	defer mu.Unlock()
	t.Fatalf("progress reports: %+v", *reports)
	return gate.ProgressReport{}
}

func waitRZSZ(t *testing.T, state *State, run func() error) {
	t.Helper()
	errCh := make(chan error, 1)
	go func() { errCh <- run() }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		state.Wake()
		select {
		case err := <-errCh:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("timed out waiting for rz/sz")
}

// maxChunkTarget records the largest single Write delivered by a Receiver so
// tests can verify the sender's subpacket size through black-box behavior.
type maxChunkTarget struct {
	maxChunk int
}

func (c *maxChunkTarget) Open(info zmodem.FileInfo) (io.WriteCloser, error) {
	return &maxChunkWriter{target: c}, nil
}

type maxChunkWriter struct {
	target *maxChunkTarget
}

func (w *maxChunkWriter) Write(p []byte) (int, error) {
	if len(p) > w.target.maxChunk {
		w.target.maxChunk = len(p)
	}
	return len(p), nil
}

func (*maxChunkWriter) Close() error { return nil }

func TestRZSZShellCommandUsesLargeDownloadFrameAndQuiet(t *testing.T) {
	got, err := rzszShellCommand(false, "/tmp/my file.bin", false)
	if err != nil {
		t.Fatalf("download command error: %v", err)
	}
	if want := "sz -b -l 8192 -q -- '/tmp/my file.bin'"; got != want {
		t.Fatalf("download command = %q, want %q", got, want)
	}
	got, err = rzszShellCommand(true, "/tmp/dest", false)
	if err != nil || got != "cd -- '/tmp/dest' && rz -b -p" {
		t.Fatalf("upload command = %q, err = %v", got, err)
	}
	got, err = rzszShellCommand(true, "", true)
	if err != nil || got != "rz -b -y" {
		t.Fatalf("overwrite upload command = %q, err = %v", got, err)
	}
	if _, err := rzszShellCommand(false, "", false); err == nil {
		t.Fatal("expected error for empty download path")
	}
	if _, err := rzszShellCommand(false, "/tmp/bad\nname", false); err == nil {
		t.Fatal("expected error for control character in download path")
	}
}

func TestTerminalUploadCallersUseTransportWindow(t *testing.T) {
	t.Run("telnet", func(t *testing.T) {
		host := Host{Label: "Telnet", Address: "example.test", Protocol: protocolTelnet}
		checkTerminalUploadCallers(t, host, 512<<10)
	})
	t.Run("serial_9600_8N1", func(t *testing.T) {
		line := serial.Settings{Baud: 9600, DataBits: 8, StopBits: 1}
		host := Host{Label: "Console", Address: "/dev/ttyUSB0", Protocol: protocolSerial, Line: line}
		checkTerminalUploadCallers(t, host, 32<<10)
	})
}

func checkTerminalUploadCallers(t *testing.T, host Host, wantWindow int64) {
	t.Helper()
	const fileSize = 600 << 10
	const wantBlock = 1024
	local := filepath.Join(t.TempDir(), "payload.bin")
	if err := os.WriteFile(local, bytes.Repeat([]byte("a"), fileSize), 0o600); err != nil {
		t.Fatal(err)
	}
	// hexHeader builds a valid ZMODEM hex header for test fixtures.
	hexHeader := func(kind byte, args [4]byte) []byte {
		body := [5]byte{kind, args[0], args[1], args[2], args[3]}
		var crc uint16
		for _, b := range body {
			crc ^= uint16(b) << 8
			for range 8 {
				if crc&0x8000 != 0 {
					crc = crc<<1 ^ 0x1021
				} else {
					crc <<= 1
				}
			}
		}
		const hex = "0123456789abcdef"
		out := []byte{'*', '*', 0x18, 'B'}
		for _, b := range body {
			out = append(out, hex[b>>4], hex[b&15])
		}
		out = append(out, hex[crc>>12&15], hex[crc>>8&15], hex[crc>>4&15], hex[crc&15], '\r', '\n'|0x80, 0x11)
		return out
	}
	// ZRPOS(0).
	zrpos0 := hexHeader(9, [4]byte{})
	startStreaming := func(t *testing.T, engine zmodem.Engine) (int64, int) {
		t.Helper()
		engine.Feed([]byte(zrinit))
		target := &maxChunkTarget{}
		receiver := zmodem.NewReceiver(target)
		receiver.Feed(engine.TakeOutput(nil))
		receiver.TakeOutput(nil) // discard ZRPOS(0) header before feeding exact one
		engine.Feed(zrpos0)
		window := engine.TakeOutput(nil)
		sent := engine.Progress().Done
		if host.Protocol == protocolSerial {
			// Ten seconds on 9600 8N1 can carry this many bytes on the wire.
			// The 32 KiB window asks for an ACK within that budget; a 512 KiB
			// window cannot get a reply before the transfer times out.
			const firstAckCapacity = 10 * 9600 / (1 + 8 + 1)
			first := min(len(window), firstAckCapacity)
			receiver.Feed(window[:first])
			if reply := receiver.TakeOutput(nil); len(reply) == 0 {
				t.Fatal("the receiver did not acknowledge the upload within ten seconds at 9600 8N1")
			}
			window = window[first:]
		}
		receiver.Feed(window)
		receiver.Close()
		return sent, target.maxChunk
	}
	checkReceiverLimit := func(t *testing.T, engine zmodem.Engine) {
		t.Helper()
		// ZRINIT advertising a 1500-byte buffer limit (0x05dc little-endian) and CANFDX|CANOVIO|CANFC32.
		smallReady := hexHeader(1, [4]byte{0xdc, 0x05, 0, 0x23})
		engine.Feed(smallReady)
		engine.TakeOutput(nil)
		engine.Feed(zrpos0)
		engine.TakeOutput(nil)
		if got := engine.Progress().Done; got != 1500 {
			t.Fatalf("small receiver buffer allowed %d bytes in flight, want 1500", got)
		}
	}
	// checkZeroBufferOneKiBReceiver models older Omen rz: ZRINIT advertises
	// buffer=0, yet file data subpackets larger than 1024 bytes are rejected.
	checkZeroBufferOneKiBReceiver := func(t *testing.T, engine zmodem.Engine) {
		t.Helper()
		target := &maxChunkTarget{}
		receiver := zmodem.NewReceiver(target)
		engine.Feed([]byte(zrinit))
		receiver.Feed(engine.TakeOutput(nil))
		receiver.TakeOutput(nil)
		engine.Feed(zrpos0)
		window := engine.TakeOutput(nil)
		receiver.Feed(window)
		receiver.Close()
		if target.maxChunk > wantBlock {
			t.Fatalf("zero-buffer receiver saw %d-byte subpacket, exceeds 1 KiB limit", target.maxChunk)
		}
		if got := engine.Progress().Done; got != wantWindow {
			t.Fatalf("zero-buffer receiver sent %d bytes, want %d", got, wantWindow)
		}
	}

	t.Run("prepareRZSZ", func(t *testing.T) {
		state, session, _ := transferStateForHost(t, host)
		_, job, err := state.prepareRZSZ(session, tools.RZSZRequest{Upload: true, LocalPath: local})
		if err != nil {
			t.Fatal(err)
		}
		defer state.releaseRZSZ(nil, job)
		sent, maxChunk := startStreaming(t, job.engine)
		if sent != wantWindow || maxChunk != wantBlock {
			t.Fatalf("prepareRZSZ sent %d bytes with max chunk %d, want %d / %d", sent, maxChunk, wantWindow, wantBlock)
		}
		_, limitedJob, err := state.prepareRZSZ(session, tools.RZSZRequest{Upload: true, LocalPath: local})
		if err != nil {
			t.Fatal(err)
		}
		defer state.releaseRZSZ(nil, limitedJob)
		checkReceiverLimit(t, limitedJob.engine)

		_, legacyJob, err := state.prepareRZSZ(session, tools.RZSZRequest{Upload: true, LocalPath: local})
		if err != nil {
			t.Fatal(err)
		}
		defer state.releaseRZSZ(nil, legacyJob)
		checkZeroBufferOneKiBReceiver(t, legacyJob.engine)
	})

	t.Run("uploadToTerminalWithRZ", func(t *testing.T) {
		state, session, _ := transferStateForHost(t, host)
		if !state.uploadToTerminalWithRZ(terminalDrop{session: session.ID, rz: true}, []string{local}) {
			t.Fatal("uploadToTerminalWithRZ returned false")
		}
		job := session.rzsz
		if job == nil {
			t.Fatal("expected armed rz job")
		}
		defer state.abortRZSZ(job, io.EOF)
		sent, maxChunk := startStreaming(t, job.engine)
		if sent != wantWindow || maxChunk != wantBlock {
			t.Fatalf("uploadToTerminalWithRZ sent %d bytes with max chunk %d, want %d / %d", sent, maxChunk, wantWindow, wantBlock)
		}
	})

	t.Run("chooseFilesToSend", func(t *testing.T) {
		state, session, _ := transferStateForHost(t, host)
		state.options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return []string{local}, nil }
		session.transfer = fileTransfer{phase: transferOffered, sessionID: session.ID, sending: true}
		state.chooseFilesToSend(session)
		if session.transfer.engine == nil {
			t.Fatalf("chooseFilesToSend did not start transfer: %q", session.transfer.dialogError)
		}
		defer state.endTransfer(session)
		sent, maxChunk := startStreaming(t, session.transfer.engine)
		if sent != wantWindow || maxChunk != wantBlock {
			t.Fatalf("chooseFilesToSend sent %d bytes with max chunk %d, want %d / %d", sent, maxChunk, wantWindow, wantBlock)
		}
	})
}
