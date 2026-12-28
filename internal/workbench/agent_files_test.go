package workbench

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
)

func TestAgentReadRangeUTF8Pages(t *testing.T) {
	world := newAgentWorld(t)
	_, call := testAgentDispatch(t, world)
	path := filepath.Join(world.server.root, "log.txt")
	for _, test := range []struct {
		name  string
		text  string
		limit int
	}{
		{"two bytes", "abcé", 4},
		{"three bytes", "ab中é", 4},
		{"four bytes", "a🌍b", 4},
		{"default limit", strings.Repeat("中", tools.MaxReadBytes/3+1), tools.MaxReadBytes},
	} {
		t.Run(test.name, func(t *testing.T) {
			if err := os.WriteFile(path, []byte(test.text), 0o600); err != nil {
				t.Fatal(err)
			}
			args := tools.FileReadArgs{Path: path, MaxBytes: test.limit, Encoding: "utf8"}
			for args.Offset < int64(len(test.text)) {
				raw, err := json.Marshal(args)
				if err != nil {
					t.Fatal(err)
				}
				reply := call(t.Context(), tools.NameSFTPRead, raw)
				if reply.IsError {
					t.Fatal(reply.Text)
				}
				var page gate.FileRange
				if err := json.Unmarshal(reply.Structured, &page); err != nil {
					t.Fatal(err)
				}
				if page.Offset != args.Offset || page.BytesRead < 1 || page.BytesRead > test.limit ||
					page.NextOffset != args.Offset+int64(page.BytesRead) || page.NextOffset > int64(len(test.text)) {
					t.Fatalf("invalid byte range at %d: read %d, next %d", args.Offset, page.BytesRead, page.NextOffset)
				}
				if page.Data != test.text[args.Offset:page.NextOffset] {
					t.Fatalf("UTF-8 changed in byte range [%d, %d)", args.Offset, page.NextOffset)
				}
				if page.EOF != (page.NextOffset == int64(len(test.text))) || page.Truncated == page.EOF {
					t.Fatalf("unexpected flags at %d: eof=%t truncated=%t", args.Offset, page.EOF, page.Truncated)
				}
				if page.Truncated && !strings.HasSuffix(reply.Text, fmt.Sprintf("next_offset=%d]", page.NextOffset)) {
					t.Fatalf("missing continuation offset %d in text result", page.NextOffset)
				}
				args.Offset = page.NextOffset
			}
		})
	}
}

func TestAgentReadRangeSmallLimit(t *testing.T) {
	world := newAgentWorld(t)
	backend := world.backend()
	path := filepath.Join(world.server.root, "log.txt")
	if err := os.WriteFile(path, []byte("中\xe4x"), 0o600); err != nil {
		t.Fatal(err)
	}
	args := tools.FileReadArgs{Path: path, MaxBytes: 1, Encoding: "utf8"}
	if _, err := backend.ReadRange(t.Context(), args); err == nil || !strings.Contains(err.Error(), "max_bytes") {
		t.Fatalf("expected a larger page size to be required, got %v", err)
	}
	args.Offset = 3
	page, err := backend.ReadRange(t.Context(), args)
	if err != nil || page.Data != "�" || page.NextOffset != 4 {
		t.Fatalf("malformed UTF-8: %+v, %v", page, err)
	}
	args.Offset, args.Encoding = 0, "base64"
	page, err = backend.ReadRange(t.Context(), args)
	if err != nil || page.Data != base64.StdEncoding.EncodeToString([]byte("中")[:1]) || page.NextOffset != 1 {
		t.Fatalf("base64 byte range: %+v, %v", page, err)
	}
}
