package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

// TestServeWasmNegotiatesPrecompressedCopies keeps the relay delivering the
// smallest copy the browser accepts and never the same ETag for two encodings.
func TestServeWasmNegotiatesPrecompressedCopies(t *testing.T) {
	root := t.TempDir()
	for name, content := range map[string]string{
		"motty-full.wasm":    "plain",
		"motty-full.wasm.gz": "gzipped",
		"motty-full.wasm.br": "brotli",
	} {
		if err := os.WriteFile(filepath.Join(root, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct {
		accept   string
		encoding string
		etagTail string
	}{
		{"br, gzip", "br", "-br"},
		{"gzip, br;q=0", "gzip", "-gzip"},
		{"identity", "", "-"},
	}
	etags := map[string]bool{}
	for _, tc := range cases {
		request := httptest.NewRequest(http.MethodGet, "/motty-full.wasm", nil)
		request.Header.Set("Accept-Encoding", tc.accept)
		response := httptest.NewRecorder()
		serveWasm(response, request, root)
		if response.Code != http.StatusOK {
			t.Fatalf("%s: status %d", tc.accept, response.Code)
		}
		if got := response.Header().Get("Content-Encoding"); got != tc.encoding {
			t.Fatalf("%s: Content-Encoding = %q, want %q", tc.accept, got, tc.encoding)
		}
		etag := response.Header().Get("ETag")
		if etag == "" || etags[etag] {
			t.Fatalf("%s: ETag = %q is empty or reused", tc.accept, etag)
		}
		etags[etag] = true

		headReq := httptest.NewRequest(http.MethodHead, "/motty-full.wasm", nil)
		headReq.Header.Set("Accept-Encoding", tc.accept)
		headResp := httptest.NewRecorder()
		serveWasm(headResp, headReq, root)
		if headResp.Code != http.StatusOK {
			t.Fatalf("%s HEAD: status %d", tc.accept, headResp.Code)
		}
		if headResp.Body.Len() != 0 {
			t.Fatalf("%s HEAD: body length = %d, want 0", tc.accept, headResp.Body.Len())
		}
		if got := headResp.Header().Get("ETag"); got != etag {
			t.Fatalf("%s HEAD: ETag = %q, want %q", tc.accept, got, etag)
		}
		if got := headResp.Header().Get("Content-Encoding"); got != tc.encoding {
			t.Fatalf("%s HEAD: Content-Encoding = %q, want %q", tc.accept, got, tc.encoding)
		}
	}
}
