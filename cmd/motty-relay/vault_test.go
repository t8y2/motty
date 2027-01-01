package main

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"motty/internal/storedkeys"
	"motty/internal/vault"
	"motty/internal/websession"
)

func TestSessionReadersFollowBrowserVaultChanges(t *testing.T) {
	mux := http.NewServeMux()
	service := &websession.Service{}
	registerVault(mux, service, t.TempDir(), "token")
	const ref = "sshkey:imported"
	if _, err := service.StoredKey(ref); err == nil {
		t.Fatal("unexpected key before sync")
	}
	dir := t.TempDir()
	keyPath, dataPath := filepath.Join(dir, "vault.key"), filepath.Join(dir, "vault.json")
	source, err := vault.Open(dataPath, vault.FileKeystore{Path: keyPath})
	if err != nil {
		t.Fatal(err)
	}
	publish := func(endpoint, file string) {
		t.Helper()
		method := http.MethodDelete
		var data []byte
		if file != "" {
			method = http.MethodPut
			var err error
			data, err = os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
		}
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(method, endpoint+"?token=token", bytes.NewReader(data)))
		if response.Code != http.StatusNoContent {
			t.Fatalf("%s %s: %d", method, endpoint, response.Code)
		}
	}
	check := func(want string) {
		t.Helper()
		key, err := service.StoredKey(ref)
		cert, certErr := service.StoredCertificate(ref)
		if want == "" {
			if err == nil || certErr == nil || len(key) != 0 || len(cert) != 0 {
				t.Fatal("removed identity is still usable")
			}
			return
		}
		if err != nil || certErr != nil || string(key) != want || string(cert) != want+"-cert" {
			t.Fatalf("session did not read the current key and certificate: %v, %v", err, certErr)
		}
	}
	for _, version := range []string{"first", "replacement"} {
		if err := source.Set(ref, storedkeys.Marshal(storedkeys.Key{Key: version, Certificate: version + "-cert"})); err != nil {
			t.Fatal(err)
		}
		if version == "first" {
			publish("/vault-key", keyPath)
		}
		publish("/vault", dataPath)
		check(version)
	}
	publish("/vault-key", "")
	check("")
	publish("/vault-key", keyPath)
	check("replacement")
	publish("/vault", "")
	check("")
}

func TestStoredFileConditionalPreconditionsRejectStaleWrites(t *testing.T) {
	mux := http.NewServeMux()
	service := &websession.Service{}
	registerVault(mux, service, t.TempDir(), "token")

	do := func(method, endpoint string, body []byte, headers map[string]string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, endpoint+"?token=token", bytes.NewReader(body))
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// Missing file returns empty 200 and no ETag.
	get0 := do(http.MethodGet, "/vault", nil, nil)
	if get0.Code != http.StatusOK || get0.Body.Len() != 0 || get0.Header().Get("ETag") != "" {
		t.Fatalf("initial GET /vault = code %d len %d etag %q", get0.Code, get0.Body.Len(), get0.Header().Get("ETag"))
	}

	// First conditional create with If-None-Match: * succeeds.
	v1 := []byte(`{"version":1,"records":[{"id":"YQ==","data":"MQ=="}]}` + "\n")
	put1 := do(http.MethodPut, "/vault", v1, map[string]string{"If-None-Match": "*"})
	if put1.Code != http.StatusNoContent {
		t.Fatalf("first PUT If-None-Match:* = %d, want 204", put1.Code)
	}
	etag1 := put1.Header().Get("ETag")
	if etag1 == "" {
		t.Fatal("first PUT missing ETag")
	}

	// Competing empty-tab create with If-None-Match: * must fail with 412.
	vStale := []byte(`{"version":1,"records":[]}` + "\n")
	putDup := do(http.MethodPut, "/vault", vStale, map[string]string{"If-None-Match": "*"})
	if putDup.Code != http.StatusPreconditionFailed {
		t.Fatalf("duplicate If-None-Match:* = %d, want 412", putDup.Code)
	}

	// Matching If-Match advances ETag.
	v2 := []byte(`{"version":1,"records":[{"id":"Yg==","data":"Mg=="}]}` + "\n")
	put2 := do(http.MethodPut, "/vault", v2, map[string]string{"If-Match": etag1})
	if put2.Code != http.StatusNoContent {
		t.Fatalf("matching If-Match PUT = %d, want 204", put2.Code)
	}
	etag2 := put2.Header().Get("ETag")
	if etag2 == "" || etag2 == etag1 {
		t.Fatalf("second PUT ETag = %q (prev %q)", etag2, etag1)
	}

	// Stale PUT and stale DELETE with etag1 must fail with 412 and leave v2 intact.
	if rec := do(http.MethodPut, "/vault", vStale, map[string]string{"If-Match": etag1}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match PUT = %d, want 412", rec.Code)
	}
	if rec := do(http.MethodDelete, "/vault", nil, map[string]string{"If-Match": etag1}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("stale If-Match DELETE = %d, want 412", rec.Code)
	}
	get2 := do(http.MethodGet, "/vault", nil, nil)
	if get2.Code != http.StatusOK || !bytes.Equal(get2.Body.Bytes(), v2) || get2.Header().Get("ETag") != etag2 {
		t.Fatalf("GET after rejected stale writes = code %d body %q etag %q", get2.Code, get2.Body.String(), get2.Header().Get("ETag"))
	}

	// /vault-key also rejects concurrent If-None-Match:* creation.
	key1 := []byte("0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef\n")
	key2 := []byte("fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210\n")
	key1Rec := do(http.MethodPut, "/vault-key", key1, map[string]string{"If-None-Match": "*"})
	if key1Rec.Code != http.StatusNoContent {
		t.Fatalf("first PUT /vault-key = %d, want 204", key1Rec.Code)
	}
	key1ETag := key1Rec.Header().Get("ETag")
	if rec := do(http.MethodPut, "/vault-key", key2, map[string]string{"If-None-Match": "*"}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("second PUT /vault-key If-None-Match:* = %d, want 412", rec.Code)
	}

	// Atomic clear (X-Motty-Clear-Key: 1) removes both /vault and /vault-key together,
	// and initial PUT /vault with X-Motty-Key-Match rejects with 412 once the key is gone.
	if rec := do(http.MethodDelete, "/vault", nil, map[string]string{"X-Motty-Clear-Key": "1"}); rec.Code != http.StatusNoContent {
		t.Fatalf("atomic DELETE /vault with X-Motty-Clear-Key = %d, want 204", rec.Code)
	}
	if rec := do(http.MethodGet, "/vault-key", nil, nil); rec.Code != http.StatusOK || rec.Body.Len() != 0 {
		t.Fatalf("GET /vault-key after atomic clear = code %d len %d, want empty", rec.Code, rec.Body.Len())
	}
	if rec := do(http.MethodPut, "/vault", v1, map[string]string{
		"If-None-Match":     "*",
		"X-Motty-Key-Match": key1ETag,
	}); rec.Code != http.StatusPreconditionFailed {
		t.Fatalf("PUT /vault with cleared X-Motty-Key-Match = %d, want 412", rec.Code)
	}

	// Unconditional PUT remains accepted for legacy/clear paths.
	if rec := do(http.MethodPut, "/vault", vStale, nil); rec.Code != http.StatusNoContent {
		t.Fatalf("unconditional PUT = %d, want 204", rec.Code)
	}
}

func TestTwoRelayHandlersSharingDirRejectConcurrentConditionalPuts(t *testing.T) {
	dir := t.TempDir()
	mux1 := http.NewServeMux()
	mux2 := http.NewServeMux()
	registerVault(mux1, &websession.Service{}, dir, "token")
	registerVault(mux2, &websession.Service{}, dir, "token")

	seed := []byte(`{"version":1,"records":[{"id":"YQ==","data":"MA=="}]}` + "\n")
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/vault?token=token", bytes.NewReader(seed))
	req.Header.Set("If-None-Match", "*")
	mux1.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("seed PUT = %d, want 204", rec.Code)
	}
	etag := rec.Header().Get("ETag")

	for round := range 8 {
		body1 := []byte(fmt.Sprintf(`{"version":1,"records":[{"id":"YQ==","data":"r%d-a"}]}`, round) + "\n")
		body2 := []byte(fmt.Sprintf(`{"version":1,"records":[{"id":"Yg==","data":"r%d-b"}]}`, round) + "\n")
		start := make(chan struct{})
		results := make(chan struct {
			code int
			etag string
		}, 2)
		runPut := func(mux *http.ServeMux, body []byte) {
			<-start
			r := httptest.NewRequest(http.MethodPut, "/vault?token=token", bytes.NewReader(body))
			r.Header.Set("If-Match", etag)
			w := httptest.NewRecorder()
			mux.ServeHTTP(w, r)
			results <- struct {
				code int
				etag string
			}{code: w.Code, etag: w.Header().Get("ETag")}
		}
		go runPut(mux1, body1)
		go runPut(mux2, body2)
		close(start)
		r1, r2 := <-results, <-results
		wins, conflicts := 0, 0
		for _, res := range []struct {
			code int
			etag string
		}{r1, r2} {
			switch res.code {
			case http.StatusNoContent:
				wins++
				etag = res.etag
			case http.StatusPreconditionFailed:
				conflicts++
			default:
				t.Fatalf("round %d: unexpected status %d", round, res.code)
			}
		}
		if wins != 1 || conflicts != 1 {
			t.Fatalf("round %d: wins=%d conflicts=%d (r1=%d r2=%d), want 1 and 1", round, wins, conflicts, r1.code, r2.code)
		}
	}
}
