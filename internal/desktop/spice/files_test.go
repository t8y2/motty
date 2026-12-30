package spice

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/spice/spicetest"
)

func agentPacket(t *testing.T, server *spicetest.Server, typ uint32) []byte {
	t.Helper()
	select {
	case msg := <-server.AgentMessages():
		if msg.Type != typ {
			t.Fatalf("agent message %d, want %d", msg.Type, typ)
		}
		return msg.Data
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for agent %d", typ)
	}
	return nil
}

func enableGuestFiles(t *testing.T, server *spicetest.Server) {
	t.Helper()
	agentPacket(t, server, 6)
	// Request the client's capabilities as a barrier for processing ours.
	if err := server.SendAgent(6, []byte{1, 0, 0, 0, 0x60, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	agentPacket(t, server, 6)
}

func TestSPICEDropWithoutWebDAV(t *testing.T) {
	session, server := openTest(t, spicetest.Config{Agent: true, AgentTokens: 3}, desktop.Options{})
	enableGuestFiles(t, server)
	main, err := server.WaitChannel(1, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "测试.txt")
	contents := bytes.Repeat([]byte("abc"), 3000)
	if err := os.WriteFile(path, contents, 0600); err != nil {
		t.Fatal(err)
	}
	paths := []string{path}
	if err := session.OfferPasteFiles(t.Context(), paths); !errors.Is(err, desktop.ErrFilesUnsupported) {
		t.Fatalf("without port: %v", err)
	}
	start := func(ctx context.Context) <-chan error {
		done := make(chan error, 1)
		go func() { _, err := session.SendDroppedFiles(ctx, paths, nil); done <- err }()
		return done
	}
	done := start(t.Context())
	meta := agentPacket(t, server, 10)
	if !strings.Contains(string(meta[4:]), "name=测试.txt\nsize=9000\n") || meta[len(meta)-1] != 0 {
		t.Fatalf("metadata %q", meta)
	}
	status := func(id []byte, code uint32) {
		t.Helper()
		if err := server.SendAgent(11, binary.LittleEndian.AppendUint32(bytes.Clone(id), code)); err != nil {
			t.Fatal(err)
		}
	}
	credit := func() {
		t.Helper()
		if err := main.Send(110, []byte{1, 0, 0, 0}); err != nil {
			t.Fatal(err)
		}
	}
	status(meta[:4], 0)
	var got []byte
	for len(got) < len(contents) {
		credit()
		p := agentPacket(t, server, 12)
		if !bytes.Equal(p[:4], meta[:4]) || int(binary.LittleEndian.Uint64(p[4:])) != len(p)-12 {
			t.Fatal("bad file chunk")
		}
		got = append(got, p[12:]...)
	}
	if !bytes.Equal(got, contents) {
		t.Fatal("corrupted transfer")
	}
	select {
	case err := <-done:
		t.Fatalf("completed before final status: %v", err)
	default:
	}
	status(meta[:4], 3)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	credit()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done = start(ctx)
	next := agentPacket(t, server, 10)
	status(meta[:4], 3) // a late acknowledgement from the first drop
	status(next[:4], 0)
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
	credit()
	if p := agentPacket(t, server, 11); !bytes.Equal(p[:4], next[:4]) || binary.LittleEndian.Uint32(p[4:]) != 1 {
		t.Fatalf("cancel packet %x", p)
	}
}

func TestSPICEClipboardFileScope(t *testing.T) {
	session, server := openTest(t, spicetest.Config{WebDAV: true, Agent: true, MiniHeader: true}, desktop.Options{})
	enableGuestFiles(t, server)
	ch, err := server.WaitChannel(11, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// Exercise both SPICE fragmentation and HTTP keep-alive independent of
	// the size of client writes. Every request uses the same multiplexed ID.
	const id = 1<<40 + 7
	request := func(method, target, headers string, want int) string {
		t.Helper()
		wire := fmt.Sprintf("%s %s HTTP/1.1\r\nHost: localhost\r\n%s\r\n", method, target, headers)
		frame := binary.LittleEndian.AppendUint64(nil, id)
		frame = binary.LittleEndian.AppendUint16(frame, uint16(len(wire)))
		frame = append(frame, wire...)
		for _, part := range [][]byte{frame[:3], frame[3:9], frame[9:15], frame[15:]} {
			if err := ch.Send(101, part); err != nil {
				t.Fatal(err)
			}
		}
		var data bytes.Buffer
		for {
			packet := nextChannelMessage(t, ch)
			p := packet.Data
			if packet.Type != 101 || len(p) <= 10 || binary.LittleEndian.Uint64(p) != id || int(binary.LittleEndian.Uint16(p[8:])) != len(p)-10 {
				t.Fatalf("bad mux frame %x", p)
			}
			data.Write(p[10:])
			resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(data.Bytes())), nil)
			if err != nil {
				continue
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil {
				continue
			}
			if resp.StatusCode != want {
				t.Fatalf("%s %s: %s %s", method, target, resp.Status, body)
			}
			return string(body)
		}
	}
	request("GET", "/folder/file", "", 404)
	dir := t.TempDir()
	folder := filepath.Join(dir, "folder")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte("contents"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("folder/file")
	write("sibling")
	offer := func(ctx context.Context) {
		t.Helper()
		if err := session.OfferPasteFiles(ctx, []string{folder}); err != nil {
			t.Fatal(err)
		}
		grab := agentPacket(t, server, 7)
		if !bytes.Equal(grab, []byte{0, 0, 0, 0, 6, 0, 0, 0}) {
			t.Fatalf("clipboard grab: %x", grab)
		}
		request("GET", "/folder/file", "", 404)
		if err := server.SendAgent(8, grab); err != nil {
			t.Fatal(err)
		}
		if got := agentPacket(t, server, 4); !bytes.Equal(got, append(grab, "copy\x00/folder\x00"...)) {
			t.Fatalf("clipboard: %q", got)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	offer(ctx)
	write("folder/new")
	if got := request("PROPFIND", "/folder/", "Depth: 1\r\n", 207); !strings.Contains(got, "/folder/file") || strings.Contains(got, "/folder/new") {
		t.Fatalf("listing %s", got)
	}
	if got := request("GET", "/folder/file", "Range: bytes=1-3\r\n", 206); got != "ont" {
		t.Fatalf("range: %q", got)
	}
	request("PUT", "/folder/file", "", 405)
	request("GET", "/sibling", "", 404)
	request("GET", "/folder/%2e%2e/sibling", "", 404)
	request("GET", "/folder/new", "", 404)
	cancel()
	request("GET", "/folder/file", "", 404)
	offer(t.Context())
	if err := os.Rename(filepath.Join(folder, "file"), filepath.Join(dir, "original")); err != nil {
		t.Fatal(err)
	}
	write("folder/file")
	request("GET", "/folder/file", "", 404)
	session.SetClipboardSharing(false)
	request("GET", "/folder/new", "", 404)
	session.SetClipboardSharing(true)
	agentPacket(t, server, 8)
	offer(t.Context())
	if err := ch.Send(202, []byte{1}); err != nil {
		t.Fatal(err)
	}
	if err := ch.Send(202, []byte{0}); err != nil {
		t.Fatal(err)
	}
	request("GET", "/folder/new", "", 404)
	if err := session.SetClipboard("still connected"); err != nil {
		t.Fatal(err)
	}
	if grab := agentPacket(t, server, 7); binary.LittleEndian.Uint32(grab[4:]) != 1 {
		t.Fatal("text clipboard did not recover")
	}
}
