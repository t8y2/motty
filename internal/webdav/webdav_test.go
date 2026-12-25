package webdav

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"motty/internal/cloudsync"
)

func TestApprovedRemoteHTTPTransfersTheEncryptedFile(t *testing.T) {
	server, _ := newFakeServer(t)
	config := Config{URL: "http://backup.lan/dav", User: "alice", Password: "s3cret", Path: "motty/backup.mottybak"}
	if _, err := New(config, nil); !errors.Is(err, ErrInsecure) {
		t.Fatalf("unapproved remote HTTP: %v", err)
	}
	// Keep real HTTP/authentication on the wire, routed only to our local fixture.
	transport := &http.Transport{DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server.Listener.Addr().String())
	}}
	t.Cleanup(transport.CloseIdleConnections)
	config.AllowInsecureHTTP = true
	client, err := New(config, &http.Client{Transport: transport})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Put(context.Background(), []byte("encrypted backup"), ""); err != nil {
		t.Fatal(err)
	}
	data, _, err := client.Get(context.Background())
	if err != nil || string(data) != "encrypted backup" {
		t.Fatalf("download: %q, %v", data, err)
	}
}

// fakeServer is a WebDAV folder in memory: collections, one file store and
// basic auth, with an ETag that changes on every write.
type fakeServer struct {
	mu          sync.Mutex
	collections map[string]bool
	files       map[string][]byte
	version     int
	requests    []string
}

func newFakeServer(t *testing.T) (*httptest.Server, *fakeServer) {
	t.Helper()
	state := &fakeServer{collections: map[string]bool{"/dav": true}, files: map[string][]byte{}}
	server := httptest.NewServer(state.handler())
	t.Cleanup(server.Close)
	return server, state
}

func (state *fakeServer) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		state.requests = append(state.requests, r.Method+" "+r.URL.Path)
		if user, password, ok := r.BasicAuth(); !ok || user != "alice" || password != "s3cret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.Method {
		case "PROPFIND":
			collection := strings.TrimSuffix(r.URL.Path, "/")
			if !state.collections[collection] {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			if r.Header.Get("Depth") != "1" {
				return
			}
			folder := collection + "/"
			io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:">`)
			io.WriteString(w, `<d:response><d:href>`+folder+`</d:href></d:response>`)
			for path := range state.files {
				if rest, ok := strings.CutPrefix(path, folder); ok && !strings.Contains(rest, "/") {
					io.WriteString(w, `<d:response><d:href>`+path+`</d:href></d:response>`)
				}
			}
			io.WriteString(w, `</d:multistatus>`)
		case "MKCOL":
			if state.collections[r.URL.Path] {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			parent := r.URL.Path[:strings.LastIndex(r.URL.Path, "/")]
			if !state.collections[parent] {
				w.WriteHeader(http.StatusConflict)
				return
			}
			state.collections[r.URL.Path] = true
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			parent := r.URL.Path[:strings.LastIndex(r.URL.Path, "/")]
			if !state.collections[parent] {
				w.WriteHeader(http.StatusConflict)
				return
			}
			if r.Header.Get("If-None-Match") == "*" && state.files[r.URL.Path] != nil {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			current := `"v` + strconv.Itoa(state.version) + `"`
			if match := r.Header.Get("If-Match"); match != "" && (state.files[r.URL.Path] == nil || match != current) {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			body, _ := io.ReadAll(r.Body)
			state.files[r.URL.Path] = body
			state.version++
			w.Header().Set("ETag", `"v`+strconv.Itoa(state.version)+`"`)
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			body, ok := state.files[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", `"v`+strconv.Itoa(state.version)+`"`)
			w.Write(body)
		case http.MethodDelete:
			if _, ok := state.files[r.URL.Path]; !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			delete(state.files, r.URL.Path)
			state.version++
			w.WriteHeader(http.StatusNoContent)
		}
	})
}

func client(t *testing.T, server *httptest.Server, mutate func(*Config)) *Client {
	t.Helper()
	config := Config{URL: server.URL + "/dav", User: "alice", Password: "s3cret", Path: "motty/backup.mottybak"}
	if mutate != nil {
		mutate(&config)
	}
	created, err := New(config, nil)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestUploadMakesTheFoldersAndDownloadReturnsTheBytes(t *testing.T) {
	server, state := newFakeServer(t)
	c := client(t, server, nil)
	ctx := context.Background()
	if _, _, err := c.Get(ctx); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before any upload: %v", err)
	}
	tag, err := c.Put(ctx, []byte("sealed bytes"), "")
	if err != nil || tag == "" {
		t.Fatalf("put: %q, %v", tag, err)
	}
	if !state.collections["/dav/motty"] {
		t.Fatal("the folder was not created")
	}
	got, gotTag, err := c.Get(ctx)
	if err != nil || string(got) != "sealed bytes" || gotTag != tag {
		t.Fatalf("get: %q %q, %v", got, gotTag, err)
	}
}

func TestAnUploadDoesNotOverwriteWhatAnotherComputerStored(t *testing.T) {
	server, _ := newFakeServer(t)
	c := client(t, server, nil)
	ctx := context.Background()
	first, _ := c.Put(ctx, []byte("one"), "")
	if _, err := c.Put(ctx, []byte("two"), first); err != nil {
		t.Fatalf("replacing the version we hold: %v", err)
	}
	// first is no longer the current version.
	if _, err := c.Put(ctx, []byte("three"), first); !errors.Is(err, ErrChanged) {
		t.Fatalf("a stale upload gave %v", err)
	}
	if data, _, _ := c.Get(ctx); string(data) != "two" {
		t.Fatalf("the server holds %q", data)
	}
}

func TestTestAcceptsAMissingFolderAndRefusesBadCredentials(t *testing.T) {
	server, _ := newFakeServer(t)
	if err := client(t, server, nil).Test(context.Background()); err != nil {
		t.Fatal(err)
	}
	missing := client(t, server, func(c *Config) { c.URL = server.URL + "/dav/not-yet" })
	if err := missing.Test(context.Background()); err != nil {
		t.Fatalf("a folder the first upload makes: %v", err)
	}
	wrong := client(t, server, func(c *Config) { c.Password = "nope" })
	if err := wrong.Test(context.Background()); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("bad password: %v", err)
	}
	if _, err := wrong.Put(context.Background(), []byte("x"), ""); !errors.Is(err, ErrUnauthorized) {
		t.Fatalf("bad password on upload: %v", err)
	}
}

// A server like Jianguoyun only has the top-level folders its owner made in its
// own app; MKCOL below /dav/ answers 409 and so does a PUT into the missing one.
func TestAnUploadIntoATopLevelFolderTheServerWillNotMakeNamesIt(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/dav/existing/") && r.Method == http.MethodPut {
			w.WriteHeader(http.StatusCreated)
			return
		}
		w.WriteHeader(http.StatusConflict)
	}))
	t.Cleanup(server.Close)
	_, err := client(t, server, nil).Put(context.Background(), []byte("x"), "")
	if err == nil || !strings.Contains(err.Error(), `"motty"`) || !strings.Contains(err.Error(), "409") {
		t.Fatalf("the error does not name the missing folder: %v", err)
	}
	existing := client(t, server, func(c *Config) { c.Path = "existing/backup.mottybak" })
	if _, err := existing.Put(context.Background(), []byte("x"), ""); err != nil {
		t.Fatalf("a folder that is there: %v", err)
	}
}

// Test connection makes the folders but never uploads, and says which folder a
// server would not make when the folder is really not there.
func TestPrepareMakesTheFoldersWithoutUploading(t *testing.T) {
	server, state := newFakeServer(t)
	c := client(t, server, nil)
	if err := c.Prepare(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !state.collections["/dav/motty"] {
		t.Fatal("Prepare did not make the folder")
	}
	if _, _, err := c.Get(context.Background()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Prepare uploaded: %v", err)
	}
}

// refusingMKCOL builds a server whose MKCOL always says 409 and whose PROPFIND answers
// by folder, as Jianguoyun's top level does; propfind is the status for /dav/motty.
func refusingMKCOL(t *testing.T, propfind int) *Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "MKCOL":
			w.WriteHeader(http.StatusConflict)
		case r.Method == "PROPFIND" && r.URL.Path == "/dav/motty":
			w.WriteHeader(propfind)
		case r.Method == "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
		default:
			w.WriteHeader(http.StatusCreated)
		}
	}))
	t.Cleanup(server.Close)
	return client(t, server, nil)
}

func TestPrepareNamesAFolderTheServerWillNotMakeAndDoesNotHave(t *testing.T) {
	err := refusingMKCOL(t, http.StatusNotFound).Prepare(context.Background())
	if err == nil || !strings.Contains(err.Error(), `"motty"`) || !strings.Contains(err.Error(), "409") {
		t.Fatalf("the error does not name the missing folder: %v", err)
	}
}

// Prepare must not fail a setup that uploading would accept: a server that
// answers MKCOL with an error for a folder that is there, or that cannot be asked.
func TestPrepareDoesNotFailWhereAnUploadWouldGoThrough(t *testing.T) {
	for name, status := range map[string]int{"folder is there": http.StatusMultiStatus, "cannot be asked": http.StatusNotImplemented, "forbidden": http.StatusForbidden} {
		if err := refusingMKCOL(t, status).Prepare(context.Background()); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOnlySecureOrLoopbackAddressesAreAccepted(t *testing.T) {
	for address, ok := range map[string]bool{
		"https://dav.example.com/remote.php": true, "http://127.0.0.1:8080/dav": true, "http://localhost/dav": true, "http://[::1]/dav": true,
		"http://dav.example.com/dav": false, "ftp://dav.example.com": false, "dav.example.com": false, "https://user:pw@dav.example.com/": false, "": false,
	} {
		_, err := New(Config{URL: address, User: "u", Path: "a/b"}, nil)
		if (err == nil) != ok {
			t.Errorf("%q: %v", address, err)
		}
	}
	if _, err := New(Config{URL: "http://dav.example.com", Path: "a"}, nil); !errors.Is(err, ErrInsecure) {
		t.Fatalf("plain http to a remote host: %v", err)
	}
	for _, name := range []string{"", "/", "..", "a/../.."} {
		if c, err := New(Config{URL: "https://dav.example.com", Path: name}, nil); err == nil && c.config.Path != "" && strings.Contains(c.config.Path, "..") {
			t.Errorf("path %q kept a parent reference: %q", name, c.config.Path)
		}
	}
}

func TestADownloadLargerThanTheLimitIsRefused(t *testing.T) {
	server, _ := newFakeServer(t)
	c := client(t, server, nil)
	c.Put(context.Background(), []byte(strings.Repeat("x", 100)), "")
	c.MaxBytes = 50
	if _, _, err := c.Get(context.Background()); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
	if _, err := c.Put(context.Background(), []byte(strings.Repeat("x", 100)), ""); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("upload err = %v", err)
	}
}

func TestAFirstUploadDoesNotOverwriteAFileAnotherComputerCreatedFirst(t *testing.T) {
	server, _ := newFakeServer(t)
	c := client(t, server, nil)
	ctx := context.Background()
	if _, err := c.Put(ctx, []byte("mine"), ""); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Put(ctx, []byte("theirs, later"), ""); !errors.Is(err, ErrChanged) {
		t.Fatalf("creating over an existing file: %v", err)
	}
	if data, _, _ := c.Get(ctx); string(data) != "mine" {
		t.Fatalf("the server holds %q", data)
	}
}

// rawReply is what rawServer answers with: the status line, whether it reads
// the request body first, and whether it offers to keep the connection up.
type rawReply struct {
	status   string
	readBody bool
	keep     bool
}

// rawServer answers each request from its request line alone and then closes
// the connection, as a firewall or a server without the method does when it
// refuses: bytes it never read turn that close into a TCP reset. received
// reports the body length the PUT handler read, before it answers.
func rawServer(t *testing.T, replies map[string]rawReply) (*Client, <-chan int64) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	received := make(chan int64, 1)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				reader := bufio.NewReader(conn)
				method, length := "", int64(0)
				for {
					line, err := reader.ReadString('\n')
					if err != nil {
						return
					}
					if method == "" {
						method = strings.Fields(line)[0]
					}
					if strings.HasPrefix(strings.ToLower(line), "content-length:") {
						length, _ = strconv.ParseInt(strings.TrimSpace(line[len("content-length:"):]), 10, 64)
					}
					if line == "\r\n" {
						break
					}
				}
				reply := replies[method]
				if reply.status == "" {
					reply.status = "404 Not Found"
				}
				if reply.readBody {
					n, _ := io.CopyN(io.Discard, reader, length)
					if method == http.MethodPut {
						received <- n
					}
				}
				connection := "close"
				if reply.keep {
					connection = "keep-alive"
				}
				conn.Write([]byte("HTTP/1.1 " + reply.status + "\r\nConnection: " + connection + "\r\nContent-Length: 0\r\n\r\n"))
			}(conn)
		}
	}()
	c, err := New(Config{URL: "http://" + listener.Addr().String() + "/dav", Path: "motty/backup.mottybak"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return c, received
}

// A server without PUT, or one whose body limit refuses the file, answers from
// the headers and never reads the file. Sending the file anyway turned the
// refusal into "connection reset by peer"; the upload lets the server answer
// first, so the status that says why is what the user sees.
func TestAnUploadTheServerRefusesFromTheHeadersSaysWhy(t *testing.T) {
	hello := map[string]rawReply{"PROPFIND": {status: "207 Multi-Status"}, "MKCOL": {status: "201 Created"}}
	for name, refusal := range map[string]rawReply{
		"no PUT, connection closed":     {status: "405 Method Not Allowed"},
		"no PUT, connection offered":    {status: "405 Method Not Allowed", keep: true},
		"file too large for the server": {status: "413 Payload Too Large"},
	} {
		replies := map[string]rawReply{"PROPFIND": hello["PROPFIND"], "MKCOL": hello["MKCOL"], "PUT": refusal}
		c, _ := rawServer(t, replies)
		_, err := c.Put(context.Background(), []byte(strings.Repeat("x", 8<<20)), "")
		if err == nil || !strings.Contains(err.Error(), refusal.status) {
			t.Errorf("%s: the refusal was lost: %v", name, err)
		}
	}
}

// A server that ignores Expect gets the file after the wait for 100 Continue.
func TestAnUploadToAServerThatIgnoresExpectStillArrives(t *testing.T) {
	replies := map[string]rawReply{"PROPFIND": {status: "207 Multi-Status"}, "MKCOL": {status: "201 Created"}, "PUT": {status: "201 Created", readBody: true}}
	c, received := rawServer(t, replies)
	if _, err := c.Put(context.Background(), []byte(strings.Repeat("x", 1<<20)), ""); err != nil {
		t.Fatal(err)
	}
	if n := <-received; n != 1<<20 {
		t.Fatalf("the server read %d of %d bytes", n, 1<<20)
	}
}

// HTTPS is how a WebDAV server is reached, HTTP/2 how most of them answer.
func TestUploadAndDownloadRunOverHTTPSWithHTTP2(t *testing.T) {
	state := &fakeServer{collections: map[string]bool{"/dav": true}, files: map[string][]byte{}}
	server := httptest.NewUnstartedServer(state.handler())
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	c, err := New(Config{URL: server.URL + "/dav", User: "alice", Password: "s3cret", Path: "motty/backup.mottybak"}, server.Client())
	if err != nil {
		t.Fatal(err)
	}
	probe, err := server.Client().Get(server.URL + "/dav")
	if err != nil {
		t.Fatal(err)
	}
	probe.Body.Close()
	if probe.ProtoMajor != 2 {
		t.Fatalf("the fixture negotiated %s", probe.Proto)
	}
	ctx := context.Background()
	tag, err := c.Put(ctx, []byte("sealed bytes"), "")
	if err != nil || tag == "" {
		t.Fatalf("put: %q, %v", tag, err)
	}
	if got, gotTag, err := c.Get(ctx); err != nil || string(got) != "sealed bytes" || gotTag != tag {
		t.Fatalf("get: %q %q, %v", got, gotTag, err)
	}
}

// apacheDAV is Apache's mod_dav, which InfiniCLOUD's WebDAV is: it answers a
// strong ETag with the strong comparison of If-Match, a weak ETag with the weak
// comparison of the WebDAV If header, and hands out weak ETags for the files it
// has just written. The fixture keeps every tag weak so the case does not depend
// on how long the test takes.
func apacheDAV(t *testing.T) (*httptest.Server, *fakeServer) {
	t.Helper()
	state := &fakeServer{collections: map[string]bool{"/dav": true}, files: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(http.StatusMethodNotAllowed)
		case http.MethodPut:
			body, _ := io.ReadAll(r.Body)
			if r.Header.Get("If-None-Match") == "*" && state.files[r.URL.Path] != nil {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			if match := r.Header.Get("If-Match"); match != "" {
				// Strong comparison: a weak entity tag never equals a strong one.
				if state.files[r.URL.Path] == nil || match != strconv.Quote("v"+strconv.Itoa(state.version)) {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			if condition := r.Header.Get("If"); condition != "" {
				// (["W/"v1"]) compares the opaque tags, as RFC 4918 allows.
				inside := strings.TrimSuffix(strings.TrimPrefix(condition, "(["), "])")
				want := "W/" + strconv.Quote("v"+strconv.Itoa(state.version))
				if state.files[r.URL.Path] == nil || strings.TrimPrefix(inside, "W/") != strings.TrimPrefix(want, "W/") {
					w.WriteHeader(http.StatusPreconditionFailed)
					return
				}
			}
			state.files[r.URL.Path] = body
			state.version++
			w.Header().Set("ETag", "W/"+strconv.Quote("v"+strconv.Itoa(state.version)))
			w.WriteHeader(http.StatusCreated)
		case http.MethodGet:
			body, ok := state.files[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("ETag", "W/"+strconv.Quote("v"+strconv.Itoa(state.version)))
			w.Write(body)
		}
	}))
	t.Cleanup(server.Close)
	return server, state
}

// A weak ETag can never satisfy If-Match, which compares strongly, so every
// upload of a change failed with "another device changed the file" while the
// file on the server stayed where it was. The WebDAV If header compares it the
// way the server allows and lets the upload through.
func TestAWeakETagFromTheServerStillUploads(t *testing.T) {
	server, _ := apacheDAV(t)
	c := client(t, server, nil)
	ctx := context.Background()
	if _, err := c.Put(ctx, []byte("one"), ""); err != nil {
		t.Fatal(err)
	}
	data, tag, err := c.Get(ctx)
	if err != nil || string(data) != "one" {
		t.Fatalf("get: %q, %v", data, err)
	}
	if !strings.HasPrefix(tag, "W/") {
		t.Fatalf("the fixture's tag %q is not weak", tag)
	}
	if _, err := c.Put(ctx, []byte("two"), tag); err != nil {
		t.Fatalf("uploading a change over a weak ETag: %v", err)
	}
	if got, _, _ := c.Get(ctx); string(got) != "two" {
		t.Fatalf("the server holds %q", got)
	}
	if _, err := c.Put(ctx, []byte("three"), tag); !errors.Is(err, ErrChanged) {
		t.Fatalf("a stale weak upload gave %v", err)
	}
}

// A server that keeps the file but names no version for it (r2-webdav sends
// neither ETag nor Last-Modified) cannot be asked to create the file again. The
// empty tag used to mean "no file", so every upload of a change was refused and
// the file on the server never moved.
func TestAFileTheServerGivesNoVersionForIsReplacedRatherThanRecreated(t *testing.T) {
	state := &fakeServer{collections: map[string]bool{"/dav": true}, files: map[string][]byte{}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		state.mu.Lock()
		defer state.mu.Unlock()
		switch r.Method {
		case "MKCOL":
			w.WriteHeader(http.StatusCreated)
		case http.MethodPut:
			if r.Header.Get("If-None-Match") == "*" && state.files[r.URL.Path] != nil {
				w.WriteHeader(http.StatusPreconditionFailed)
				return
			}
			state.files[r.URL.Path], _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated) // no ETag
		case http.MethodGet:
			body, ok := state.files[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Write(body) // no ETag, no Last-Modified
		}
	}))
	t.Cleanup(server.Close)
	c := client(t, server, nil)
	ctx := context.Background()
	if _, err := c.Put(ctx, []byte("one"), ""); err != nil {
		t.Fatal(err)
	}
	_, tag, err := c.Get(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if tag != cloudsync.NoVersion {
		t.Fatalf("the tag of a file the server does not version: %q", tag)
	}
	if _, err := c.Put(ctx, []byte("two"), tag); err != nil {
		t.Fatalf("uploading a change to a file the server does not version: %v", err)
	}
	if got, _, _ := c.Get(ctx); string(got) != "two" {
		t.Fatalf("the server holds %q", got)
	}
}

// Every upload keeps the copy it replaces as a dated file beside the backup,
// and the restore picker finds those copies without showing other files.
func TestVersionCopiesLiveBesideTheBackup(t *testing.T) {
	server, state := newFakeServer(t)
	c := client(t, server, nil)
	ctx := context.Background()
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	if versions, err := c.Versions(ctx); err != nil || len(versions) != 0 {
		t.Fatalf("before the backup exists: %v, %v", versions, err)
	}
	if _, err := c.Put(ctx, []byte("one"), ""); err != nil {
		t.Fatal(err)
	}
	if err := c.PutVersion(ctx, when, []byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := c.PutVersion(ctx, when, []byte("one")); err != nil {
		t.Fatalf("storing the same copy again: %v", err)
	}
	state.files["/dav/motty/other.20261225-144605-deadbeef1234.mottybak"] = []byte("x")
	state.files["/dav/motty/notes.txt"] = []byte("x")
	versions, err := c.Versions(ctx)
	if err != nil || len(versions) != 1 {
		t.Fatalf("Versions = %+v, %v", versions, err)
	}
	if !versions[0].When.Equal(when) || versions[0].ID != cloudsync.VersionPath("motty/backup.mottybak", when, []byte("one")) {
		t.Fatalf("version = %+v", versions[0])
	}
	data, err := c.GetVersion(ctx, versions[0].ID)
	if err != nil || string(data) != "one" {
		t.Fatalf("GetVersion = %q, %v", data, err)
	}
	if _, err := c.GetVersion(ctx, "motty/backup.mottybak"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("the current backup read as a version: %v", err)
	}
}

// A nested backup folder is asked with the trailing slash a collection URL
// needs. Without it the server's redirect would turn PROPFIND into GET and the
// restore picker would silently lose its list.
func TestVersionListingUsesTheFolderTrailingSlash(t *testing.T) {
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	version := cloudsync.VersionPath("motty/backup.mottybak", when, []byte("one"))
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests = append(requests, r.Method+" "+r.URL.Path)
		if r.Method == "PROPFIND" && r.Header.Get("Depth") == "1" {
			if r.URL.Path != "/dav/motty/" {
				http.Redirect(w, r, "/dav/motty/", http.StatusMovedPermanently)
				return
			}
			w.WriteHeader(http.StatusMultiStatus)
			io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>/dav/`+version+`</d:href></d:response></d:multistatus>`)
			return
		}
		w.WriteHeader(http.StatusMultiStatus)
	}))
	t.Cleanup(server.Close)
	c := client(t, server, nil)
	versions, err := c.Versions(context.Background())
	if err != nil || len(versions) != 1 {
		t.Fatalf("Versions = %+v, %v; requests = %v", versions, err, requests)
	}
	if versions[0].ID != version {
		t.Fatalf("version id = %q, want %q", versions[0].ID, version)
	}
}

// A kept copy follows redirects to another origin, without handing the login
// to that origin, exactly as the current backup does.
func TestVersionDownloadFollowsACrossOriginRedirect(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("the login was sent to the redirect's destination")
		}
		io.WriteString(w, "old backup")
	}))
	t.Cleanup(destination.Close)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("ETag", `"version-1"`)
		http.Redirect(w, r, destination.URL+"/blob", http.StatusFound)
	}))
	t.Cleanup(source.Close)
	c := client(t, source, nil)
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	id := cloudsync.VersionPath("motty/backup.mottybak", when, []byte("old backup"))
	data, err := c.GetVersion(context.Background(), id)
	if err != nil || string(data) != "old backup" {
		t.Fatalf("GetVersion = %q, %v", data, err)
	}
}

// A cross-origin redirect without an ETag is retried with the version PROPFIND
// names, the same fallback the newest backup uses.
func TestVersionDownloadUsesMetadataETagWhenRedirectHasNone(t *testing.T) {
	destination := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, "old backup")
	}))
	t.Cleanup(destination.Close)
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			http.Redirect(w, r, destination.URL+"/blob", http.StatusFound)
		case "PROPFIND":
			w.WriteHeader(http.StatusMultiStatus)
			io.WriteString(w, `<?xml version="1.0"?><d:multistatus xmlns:d="DAV:"><d:response><d:href>`+r.URL.Path+`</d:href><d:propstat><d:prop><d:getetag>"version-1"</d:getetag></d:prop><d:status>HTTP/1.1 200 OK</d:status></d:propstat></d:response></d:multistatus>`)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(source.Close)
	c := client(t, source, nil)
	when := time.Date(2026, 12, 25, 14, 46, 5, 0, time.UTC)
	id := cloudsync.VersionPath("motty/backup.mottybak", when, []byte("old backup"))
	data, err := c.GetVersion(context.Background(), id)
	if err != nil || string(data) != "old backup" {
		t.Fatalf("GetVersion = %q, %v", data, err)
	}
}

// Keeping a bounded history removes only the older copies, never the backup.
func TestPruneVersionsKeepsNewestCopies(t *testing.T) {
	server, state := newFakeServer(t)
	c := client(t, server, nil)
	ctx := context.Background()
	if _, err := c.Put(ctx, []byte("main"), ""); err != nil {
		t.Fatal(err)
	}
	base := time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC)
	for index := range 3 {
		if err := c.PutVersion(ctx, base.Add(time.Duration(index)*time.Hour), []byte{byte('a' + index)}); err != nil {
			t.Fatal(err)
		}
	}
	if versions, err := c.Versions(ctx); err != nil || len(versions) != 3 {
		t.Fatalf("Versions = %+v, %v", versions, err)
	}
	if err := c.PruneVersions(ctx, 2); err != nil {
		t.Fatal(err)
	}
	versions, err := c.Versions(ctx)
	if err != nil || len(versions) != 2 {
		t.Fatalf("after prune = %+v, %v", versions, err)
	}
	if data, _, err := c.Get(ctx); err != nil || string(data) != "main" {
		t.Fatalf("the main backup after prune = %q, %v", data, err)
	}
	for _, version := range versions {
		if _, err := c.GetVersion(ctx, version.ID); err != nil {
			t.Fatalf("kept version %q: %v", version.ID, err)
		}
	}
	if err := c.PruneVersions(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if versions, err := c.Versions(ctx); err != nil || len(versions) != 1 {
		t.Fatalf("keep one = %+v, %v", versions, err)
	}
	if _, ok := state.files["/dav/motty/backup.mottybak"]; !ok {
		t.Fatal("prune removed the main backup")
	}
}
