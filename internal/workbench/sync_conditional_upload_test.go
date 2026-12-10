package workbench

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// weakTagStrongCompareDAV is a WebDAV server that names each version with a weak
// entity tag on GET but compares every conditional (If-Match and the WebDAV If
// header) strongly against the stored tag. A reverse proxy that compresses on
// the way out and hands the origin a strong comparison is one way this happens.
// Every conditional upload after the first is therefore refused with 412 even
// though the file did not change, which is the reported "another device changed
// the cloud backup" that never clears.
type weakTagStrongCompareDAV struct {
	mu      sync.Mutex
	files   map[string][]byte
	version int
	puts    int
}

func (dav *weakTagStrongCompareDAV) strong() string { return `"v` + strconv.Itoa(dav.version) + `"` }
func (dav *weakTagStrongCompareDAV) weak() string   { return `W/` + dav.strong() }

func newWeakTagStrongCompareDAV(t *testing.T) (*httptest.Server, *weakTagStrongCompareDAV) {
	t.Helper()
	dav := &weakTagStrongCompareDAV{files: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		dav.mu.Lock()
		defer dav.mu.Unlock()
		if user, pass, ok := r.BasicAuth(); !ok || user != "alice" || pass != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			if r.Header.Get("If-None-Match") == "*" && dav.files[r.URL.Path] != nil {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			// Strong comparison: the weak tag a GET handed out never equals the
			// strong tag the file is stored under.
			if match := r.Header.Get("If-Match"); match != "" && (dav.files[r.URL.Path] == nil || match != dav.strong()) {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			if condition := r.Header.Get("If"); condition != "" {
				inside := strings.TrimSuffix(strings.TrimPrefix(condition, "(["), "])")
				if dav.files[r.URL.Path] == nil || inside != dav.strong() {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			dav.files[r.URL.Path], _ = io.ReadAll(r.Body)
			dav.version++
			dav.puts++
			w.Header().Set("ETag", dav.weak())
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			body, ok := dav.files[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", dav.weak())
			w.Write(body)
		}
	}))
	t.Cleanup(server.Close)
	return server, dav
}

// A server that refuses every conditional upload even though the file it serves
// is the version Motty read must not make Motty give up: re-reading the same
// version proves the refusal is the server's, not another device's, and the
// upload goes through, so a change made after the first sync still reaches the
// server and a second computer.
func TestAnUploadGoesThroughWhenTheServerRefusesEveryCondition(t *testing.T) {
	server, dav := newWeakTagStrongCompareDAV(t)
	first, _, _ := backupTestState(t)
	configureSync(t, first, server)

	first.terminalScrollback = 10000
	first.save()
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	afterFirst, ok := dav.files["/dav/motty/backup.mottybak"]
	if !ok {
		t.Fatalf("the first sync wrote nothing: %v", dav.files)
	}

	// A change after the first upload. On this server the conditional upload is
	// refused; Motty must fall back and still store the change.
	first.terminalScrollback = 20000
	first.save()
	syncAndWait(t, first, hitSyncNow, first.messages.Tools.SyncDone)
	afterSecond, ok := dav.files["/dav/motty/backup.mottybak"]
	if !ok {
		t.Fatal("the backup is gone from the server")
	}
	if string(afterSecond) == string(afterFirst) {
		t.Fatal("the second sync left the server's file unchanged")
	}

	// A second computer takes the change in, so the fallback uploaded the union
	// and not something unreadable.
	second, _, _ := backupTestState(t)
	configureSync(t, second, server)
	syncAndWait(t, second, hitSyncNow, second.messages.Tools.SyncDone)
	if second.terminalScrollback != 20000 {
		t.Fatalf("the change did not arrive: %d", second.terminalScrollback)
	}
}
