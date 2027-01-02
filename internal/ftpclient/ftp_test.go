package ftpclient

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"motty/internal/charset"
)

// The session runs over in-memory pipes here, so the test needs no socket: the
// account's Dialer hands out a pipe for the control conversation and one for
// every transfer, which is also how a proxied host reaches its passive ports.

const fakeAddress = "ftp.test:21"

type fakeServer struct {
	t *testing.T

	mu        sync.Mutex
	files     map[string]string
	dirs      map[string]bool
	deleted   []string
	made      []string
	renamed   [][2]string
	quit      chan struct{}
	noMLSD    bool
	noTLS     bool // leave AUTH TLS out of FEAT
	refuseTLS bool // advertise it in FEAT, then answer AUTH TLS with 500
	rest      int64
	// greeting is the server's first reply; a test can make it the multiline
	// banner Pure-FTPd sends, whose continuation lines carry "220-".
	greeting string
	// dropFinalReply makes transfer commands close the control connection instead
	// of sending the final 226 reply, simulating a broken transfer confirmation.
	dropFinalReply bool
	// hangTransfer makes transfer data stall until the connection is closed.
	hangTransfer bool
	// passiveRefusal is the reply EPSV answers with, to exercise the PASV fallback.
	passiveRefusal string
	// dropDataAfterBytes writes this many bytes then closes data (RETR) without 226, to simulate interrupt.
	dropDataAfterBytes int
	// deny maps a path to a reply code (e.g. 553 permission denied) for SIZE/LIST/MLSD.
	deny map[string]int
	// sizeReply maps a path to a SIZE reply code (e.g. 502 not implemented).
	sizeReply map[string]int
	// opts records the arguments of OPTS commands the client sent at login.
	opts []string

	data chan net.Conn
}

func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()
	return &fakeServer{t: t, data: make(chan net.Conn, 4), greeting: "220 fake ftp ready",
		files: map[string]string{
			"/notes.txt":   "hello ftp",
			"/big.bin":     strings.Repeat("x", 5000),
			"/in/deep.txt": "deep",
		},
		dirs: map[string]bool{"/": true, "/in": true}}
}

func (server *fakeServer) dialer(context.Context, string) (net.Conn, error) {
	client, handler := net.Pipe()
	limit := time.Now().Add(60 * time.Second)
	client.SetDeadline(limit)
	handler.SetDeadline(limit)
	go server.handle(handler)
	return client, nil
}

func (server *fakeServer) dialData(context.Context, string) (net.Conn, error) {
	client, handler := net.Pipe()
	limit := time.Now().Add(10 * time.Second)
	client.SetDeadline(limit)
	handler.SetDeadline(limit)
	select {
	case server.data <- handler:
		return client, nil
	case <-time.After(5 * time.Second):
		client.Close()
		return nil, errors.New("no transfer was waiting for this connection")
	}
}

// drainData gives up the passive port a refused transfer had already opened, so
// the next transfer finds its own and not the one nobody is reading.
func (server *fakeServer) drainData() {
	for {
		select {
		case conn := <-server.data:
			_ = conn.Close()
		default:
			return
		}
	}
}

func (server *fakeServer) handle(conn net.Conn) {
	defer conn.Close()
	writer := bufio.NewWriter(conn)
	say := func(line string) {
		_, _ = writer.WriteString(line + "\r\n")
		_ = writer.Flush()
	}
	reader := bufio.NewReader(conn)
	cwd := "/"
	for _, line := range strings.Split(server.greeting, "\n") {
		say(line)
	}
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command, argument, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		command = strings.ToUpper(command)
		name := resolve(cwd, argument)
		switch command {
		case "FEAT":
			if server.noMLSD {
				say("211-Features:\nUTF8\nEPSV\nSIZE\nMDTM\n211 End")
				continue
			}
			features := []string{"MLSD", "UTF8", "EPSV", "SIZE", "MDTM", "REST STREAM"}
			if !server.noTLS {
				features = append(features, "AUTH TLS")
			}
			say("211-Features:\n" + strings.Join(features, "\n") + "\n211 End")
		case "AUTH":
			if server.noTLS || server.refuseTLS {
				say("500 This security scheme is not implemented")
				continue
			}
			say("234 switching to TLS")
		case "USER":
			if argument != "motty" && !strings.EqualFold(argument, "anonymous") {
				say("530 unknown user")
				continue
			}
			say("331 need a password")
		case "PASS":
			if argument != "secret" && argument != "anonymous@example.com" {
				say("530 login denied")
				continue
			}
			say("230 logged in")
		case "TYPE", "UTF8", "PBSZ", "PROT":
			say("200 ok")
		case "OPTS":
			server.mu.Lock()
			server.opts = append(server.opts, argument)
			server.mu.Unlock()
			say("200 ok")
		case "QUIT":
			if server.quit != nil {
				close(server.quit)
			}
			say("221 bye")
			return
		case "PWD":
			say(fmt.Sprintf("257 %q here is the place", cwd))
		case "CWD":
			if server.isDir(name) {
				cwd = name
				say("250 changed")
				continue
			}
			say("550 no such directory")
		case "MLST":
			if name == "/in" {
				say("250-Listing\n type=dir;modify=20250102123456; /in\n250 End")
			} else {
				say("550 No such file or directory.")
			}
		case "SIZE":
			server.mu.Lock()
			body, ok := server.files[name]
			deny := 0
			if server.deny != nil {
				deny = server.deny[name]
			}
			sizeReply := 0
			if server.sizeReply != nil {
				sizeReply = server.sizeReply[name]
			}
			server.mu.Unlock()
			if deny != 0 {
				say(fmt.Sprintf("%d permission denied", deny))
				continue
			}
			if sizeReply != 0 {
				say(fmt.Sprintf("%d SIZE not supported", sizeReply))
				continue
			}
			if ok {
				say("213 " + strconv.Itoa(len(body)))
				continue
			}
			say("550 no such file")
		case "MDTM":
			say("213 20240203040506")
		case "MKD":
			server.mu.Lock()
			server.dirs[name] = true
			server.made = append(server.made, name)
			server.mu.Unlock()
			say(fmt.Sprintf("257 %q created", name))
		case "DELE":
			server.mu.Lock()
			_, ok := server.files[name]
			delete(server.files, name)
			if ok {
				server.deleted = append(server.deleted, name)
			}
			server.mu.Unlock()
			if ok {
				say("250 deleted")
				continue
			}
			say("550 nothing to delete")
		case "RMD":
			server.mu.Lock()
			_, ok := server.dirs[name]
			delete(server.dirs, name)
			server.mu.Unlock()
			if ok {
				say("250 removed")
				continue
			}
			say("550 nothing to remove")
		case "REST":
			offset, err := strconv.ParseInt(argument, 10, 64)
			if err != nil {
				say("501 damaged offset")
				continue
			}
			server.mu.Lock()
			server.rest = offset
			server.mu.Unlock()
			say("350 restarting at " + argument)
		case "RNFR":
			if server.known(name) {
				say("350 ready to rename")
				continue
			}
			say("550 nothing to rename")
		case "RNTO":
			server.mu.Lock()
			server.renamed = append(server.renamed, [2]string{name, name})
			server.mu.Unlock()
			say("250 renamed")
		case "PASV":
			say("227 Entering Passive Mode (127,0,0,1,195,233)")
		case "EPSV":
			if server.passiveRefusal != "" {
				say(server.passiveRefusal)
				continue
			}
			say("229 Entering Extended Passive Mode (|||50153|)")
		case "LIST", "MLSD", "RETR", "STOR", "APPE":
			server.mu.Lock()
			deny := 0
			if server.deny != nil {
				deny = server.deny[name]
			}
			server.mu.Unlock()
			if deny != 0 && (command == "LIST" || command == "MLSD") {
				say(fmt.Sprintf("%d permission denied", deny))
				server.drainData()
				continue
			}
			if (command == "RETR" || command == "LIST" || command == "MLSD") && !server.known(name) {
				say("550 no such file")
				server.drainData()
				continue
			}
			server.mu.Lock()
			hang := server.hangTransfer
			server.mu.Unlock()
			data, err := server.acceptData()
			if err != nil {
				say("425 " + err.Error())
				server.drainData()
				continue
			}
			say("150 moving the bytes")
			server.mu.Lock()
			drop := server.dropFinalReply
			server.mu.Unlock()
			if hang {
				// Keep data open until client closes; never send final reply.
				go func(c net.Conn) {
					defer c.Close()
					buf := make([]byte, 1)
					for {
						if _, err := c.Read(buf); err != nil {
							return
						}
					}
				}(data)
				continue
			}
			if drop {
				_ = data.Close()
				return
			}
			switch command {
			case "LIST":
				_, _ = io.WriteString(data, server.listing(name, false))
			case "MLSD":
				_, _ = io.WriteString(data, server.listing(name, true))
			case "RETR":
				server.mu.Lock()
				body, offset := server.files[name], server.rest
				server.rest = 0
				dropN := server.dropDataAfterBytes
				server.mu.Unlock()
				if offset > 0 {
					if offset > int64(len(body)) {
						offset = int64(len(body))
					}
					body = body[offset:]
				}
				if dropN > 0 {
					if dropN > len(body) {
						dropN = len(body)
					}
					_, _ = data.Write([]byte(body[:dropN]))
					_ = data.Close()
					return
				}
				_, _ = io.WriteString(data, body)
			case "STOR", "APPE":
				body, _ := io.ReadAll(data)
				server.mu.Lock()
				if command == "APPE" {
					server.files[name] += string(body)
				} else {
					server.files[name] = string(body)
				}
				server.mu.Unlock()
			}
			_ = data.Close()
			say("226 transfer complete")
		default:
			say("502 not implemented")
		}
	}
}

func (server *fakeServer) acceptData() (net.Conn, error) {
	select {
	case conn := <-server.data:
		return conn, nil
	case <-time.After(5 * time.Second):
		return nil, errors.New("the client never dialed the passive port")
	}
}

func (server *fakeServer) isDir(name string) bool {
	server.mu.Lock()
	defer server.mu.Unlock()
	return server.dirs[name]
}

func (server *fakeServer) known(name string) bool {
	server.mu.Lock()
	defer server.mu.Unlock()
	if _, ok := server.files[name]; ok {
		return true
	}
	return server.dirs[name]
}

// listing renders one directory as MLSD facts, or as the ls-style text a server
// without MLSD gives. If the target is a file, it returns that file's own entry.
func (server *fakeServer) listing(directory string, facts bool) string {
	server.mu.Lock()
	defer server.mu.Unlock()
	if body, ok := server.files[directory]; ok && !server.dirs[directory] {
		base := path.Base(directory)
		if facts {
			return fmt.Sprintf("type=file;size=%d;modify=20240203040506; %s\r\n", len(body), base)
		}
		return fmt.Sprintf("-rw-r--r-- 1 user group %d Feb 03 04:05 %s\r\n", len(body), base)
	}
	var names []string
	for name := range server.files {
		if path.Dir(name) == directory {
			names = append(names, name)
		}
	}
	for name := range server.dirs {
		if name != "/" && path.Dir(name) == directory {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	builder := &strings.Builder{}
	if facts && server.dirs[directory] {
		// Real servers emit cdir/pdir; cdir identifies the directory itself (Stat),
		// and neither marker is a child entry (ReadDir).
		fmt.Fprintf(builder, "type=cdir;modify=20240203040506; .\r\n")
		fmt.Fprintf(builder, "type=pdir;modify=20240203040506; ..\r\n")
	}
	for _, name := range names {
		isDir := server.dirs[name]
		size := len(server.files[name])
		if facts {
			kind := "file"
			if isDir {
				kind = "dir"
			}
			fmt.Fprintf(builder, "type=%s;size=%d;modify=20240203040506; %s\r\n", kind, size, path.Base(name))
			continue
		}
		if isDir {
			fmt.Fprintf(builder, "drwxr-xr-x 2 user group 4096 Feb 03 04:05 %s\r\n", path.Base(name))
			continue
		}
		fmt.Fprintf(builder, "-rw-r--r-- 1 user group %d Feb 03 04:05 %s\r\n", size, path.Base(name))
	}
	return builder.String()
}

func resolve(cwd, name string) string {
	if name == "" {
		return cwd
	}
	if !strings.HasPrefix(name, "/") {
		name = path.Join(cwd, name)
	}
	if name != "/" {
		name = strings.TrimRight(name, "/")
	}
	return name
}

// dialFake opens an account against the in-memory server.
func (server *fakeServer) dial(t *testing.T, config Config) *Client {
	t.Helper()
	config.Address = fakeAddress
	config.Dialer = func(ctx context.Context, address string) (net.Conn, error) {
		if address == fakeAddress {
			return server.dialer(ctx, address)
		}
		return server.dialData(ctx, address)
	}
	if config.User == "" && config.TLS == TLSOff {
		config.User, config.Password = "motty", "secret"
	}
	client, err := Dial(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// TestClientAcceptsAMultilineGreeting is Pure-FTPd's banner: its codes are
// stripped from the joined text, so only the reply's code can say the greeting
// was a 2xx.
func TestClientAcceptsAMultilineGreeting(t *testing.T) {
	server := newFakeServer(t)
	server.greeting = "220---------- Welcome to Pure-FTPd [privsep] [TLS] ----------\n" +
		"220-You are user number 2 of 200 allowed.\n220 This is a private system"
	client := server.dial(t, Config{TLS: TLSOff})
	if cwd, err := client.Getwd(); err != nil || cwd != "/" {
		t.Fatalf("Getwd = %q, %v", cwd, err)
	}
}

// A server that advertises UTF8 is asked to use UTF-8 for the default
// filename encoding, and to leave its own names alone when a legacy charset is
// configured.
func TestFTPClientFilenameEncodingOption(t *testing.T) {
	for _, test := range []struct {
		encoding string
		want     string
	}{
		{"", "UTF8 ON"},
		{"UTF-8", "UTF8 ON"},
		{"GBK", "UTF8 OFF"},
	} {
		server := newFakeServer(t)
		server.dial(t, Config{TLS: TLSOff, Encoding: test.encoding})
		server.mu.Lock()
		opts := append([]string(nil), server.opts...)
		server.mu.Unlock()
		if len(opts) != 1 || opts[0] != test.want {
			t.Fatalf("encoding %q sent OPTS %v, want [%s]", test.encoding, opts, test.want)
		}
	}
}

// A server that advertises EPSV but refuses it at transfer time must still
// serve a download through PASV: a listing's FEAT is only a promise.
func TestClientFallsBackToPASVWhenEPSVIsRefused(t *testing.T) {
	server := newFakeServer(t)
	server.passiveRefusal = "522 EPSV not allowed"
	client := server.dial(t, Config{TLS: TLSOff})
	stream, err := client.OpenRead("/notes.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(stream)
	if closeErr := stream.Close(); closeErr != nil && err == nil {
		err = closeErr
	}
	if err != nil || string(body) != "hello ftp" {
		t.Fatalf("PASV fallback read = %q, %v", body, err)
	}
}

func TestClientListsReadsWritesAndEdits(t *testing.T) {
	server := newFakeServer(t)
	server.quit = make(chan struct{})
	client := server.dial(t, Config{TLS: TLSOff})

	if cwd, err := client.Getwd(); err != nil || cwd != "/" {
		t.Fatalf("Getwd = %q, %v", cwd, err)
	}
	entries, err := client.ReadDir("/")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, entry := range entries {
		got = append(got, fmt.Sprintf("%s:%v:%d:%d", entry.Name, entry.IsDir, entry.Size, entry.ModTime.Year()))
	}
	if strings.Join(got, ",") != "big.bin:false:5000:2024,in:true:0:2024,notes.txt:false:9:2024" {
		t.Fatalf("entries = %v", got)
	}

	stream, err := client.OpenRead("/notes.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	body, readErr := io.ReadAll(stream)
	if closeErr := stream.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if readErr != nil || string(body) != "hello ftp" {
		t.Fatalf("read = %q, %v", body, readErr)
	}

	// A resume places the transfer at an offset the server agrees to.
	resumed, err := client.OpenRead("/big.bin", 4990)
	if err != nil {
		t.Fatal(err)
	}
	tail, readErr := io.ReadAll(resumed)
	if closeErr := resumed.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if readErr != nil || string(tail) != strings.Repeat("x", 10) {
		t.Fatalf("resume gave %q, %v", tail, readErr)
	}

	writer, err := client.OpenWrite("/upload.txt", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(writer, "written over ftp"); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	kept := server.files["/upload.txt"]
	server.mu.Unlock()
	if kept != "written over ftp" {
		t.Fatalf("the server kept %q", kept)
	}

	appendStream, err := client.OpenWrite("/upload.txt", true)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(appendStream, " too"); err != nil {
		t.Fatal(err)
	}
	if err := appendStream.Close(); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	kept = server.files["/upload.txt"]
	server.mu.Unlock()
	if kept != "written over ftp too" {
		t.Fatalf("append left %q", kept)
	}

	if err := client.Mkdir("/made"); err != nil {
		t.Fatal(err)
	}
	if err := client.Chdir("/in"); err != nil {
		t.Fatal(err)
	}
	if name, err := client.Getwd(); err != nil || name != "/in" {
		t.Fatalf("CWD left %q, %v", name, err)
	}
	deep, err := client.ReadDir("deep.txt")
	if err == nil && len(deep) > 1 {
		t.Fatalf("a file listed as a directory: %+v", deep)
	}
	if err == nil && len(deep) == 1 && deep[0].Name != "deep.txt" {
		t.Fatalf("a file listed as a directory: %+v", deep)
	}
	if err := client.Remove("/notes.txt"); err != nil {
		t.Fatal(err)
	}
	if err := client.Remove("/notes.txt"); err == nil {
		t.Fatal("a name that was already gone deleted again")
	}
	if err := client.Rename("/big.bin", "/moved.bin"); err != nil {
		t.Fatal(err)
	}
	info, err := client.Stat("/big.bin")
	if err != nil || info.Size != 5000 || info.Name != "big.bin" {
		t.Fatalf("Stat = %+v, %v", info, err)
	}
	if _, err := client.Stat("/absent.txt"); err == nil {
		t.Fatal("a name that is not there read as if it were")
	}
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	if !client.Done() {
		t.Fatal("Close left the session open")
	}
	// Close writes QUIT without waiting for 221. The pipe can return from
	// Write before the server goroutine has handled the command.
	select {
	case <-server.quit:
	case <-time.After(2 * time.Second):
		t.Fatal("server did not receive QUIT on idle close")
	}
}

// TestClientListsWithoutMLSD reads a server that only speaks the older LIST,
// which is where the ls-style parsing earns its keep.
func TestClientListsWithoutMLSD(t *testing.T) {
	server := newFakeServer(t)
	server.noMLSD = true
	client := server.dial(t, Config{TLS: TLSOff})
	entries, err := client.ReadDir("/")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 3 || entries[0].Name != "big.bin" || !entries[1].IsDir || entries[2].Name != "notes.txt" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestClientRefusesAWrongPassword(t *testing.T) {
	server := newFakeServer(t)
	server.mu.Lock()
	server.files = map[string]string{}
	server.mu.Unlock()
	config := Config{Address: fakeAddress, User: "motty", Password: "wrong", TLS: TLSOff}
	config.Dialer = func(ctx context.Context, address string) (net.Conn, error) {
		if address == fakeAddress {
			return server.dialer(ctx, address)
		}
		return server.dialData(ctx, address)
	}
	if _, err := Dial(context.Background(), config); !errors.Is(err, ErrLogin) {
		t.Fatal("a refused password opened a session")
	}
}

func TestClientRequiresExplicitTLS(t *testing.T) {
	server := newFakeServer(t)
	server.noTLS = true
	if _, err := Dial(context.Background(), Config{
		Address: fakeAddress, TLS: TLSRequired, User: "motty", Password: "secret",
		Dialer: func(ctx context.Context, address string) (net.Conn, error) {
			if address == fakeAddress {
				return server.dialer(ctx, address)
			}
			return server.dialData(ctx, address)
		},
	}); !errors.Is(err, ErrNoTLS) {
		t.Fatalf("a server with no AUTH TLS was accepted as a secure one: %v", err)
	}
}

// TestClientRequiredRefusesAdvertisedTLSThatIsRefused keeps a site marked
// secure from sending its password over a connection that stayed in the clear.
func TestClientRequiredRefusesAdvertisedTLSThatIsRefused(t *testing.T) {
	server := newFakeServer(t)
	server.refuseTLS = true
	if _, err := Dial(context.Background(), Config{
		Address: fakeAddress, TLS: TLSRequired, User: "motty", Password: "secret",
		Dialer: func(ctx context.Context, address string) (net.Conn, error) {
			if address == fakeAddress {
				return server.dialer(ctx, address)
			}
			return server.dialData(ctx, address)
		},
	}); !errors.Is(err, ErrNoTLS) {
		t.Fatalf("a refused AUTH TLS was accepted as secure: %v", err)
	}
}

func TestRejectMultilineFileStatusReplies(t *testing.T) {
	for _, reply := range []string{"213-\r\n213 42", "213-ok\r\n213 42", "213-12\r\n213 42", "213-20240203040506\r\n213 20250101120000", "213-213 12\r\n213 42"} {
		t.Run(reply, func(t *testing.T) {
			addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
				switch cmd {
				case "NOOP":
					say("200 ok")
				case "SIZE", "MDTM":
					say(reply)
				default:
					say("502 unsupported")
				}
			})
			client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			client.mu.Lock()
			defer client.mu.Unlock()
			if size, err := client.sizeLocked("/file.bin"); err == nil {
				t.Errorf("size = %d, want an error", size)
			}
			if stamp, err := client.modTimeLocked("/file.bin"); err == nil {
				t.Errorf("time = %v, want an error", stamp)
			}
			if code, _, err := client.commandLocked("NOOP"); err != nil || code != 200 {
				t.Fatalf("next reply = %d, %v", code, err)
			}
		})
	}
}

func TestReadDirMultilineMDTMKeepsSessionUsable(t *testing.T) {
	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "MDTM":
			say("213-20240203040506\r\n213 20250101120000")
		case "LIST":
			sendScriptedListing(say, openData,
				"-rw-r--r-- 1 ftp ftp 10 Dec 28 06:03 a.txt\r\n"+
					"drwxr-xr-x 2 ftp ftp 4096 Dec 28 06:03 sub\r\n")
		case "NOOP":
			say("200 still aligned")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if client.feat["mlsd"] || !client.feat["mdtm"] {
		t.Fatalf("features: MLSD=%v MDTM=%v", client.feat["mlsd"], client.feat["mdtm"])
	}
	for range 2 {
		entries, err := client.ReadDir("/")
		if err != nil || len(entries) != 2 || entries[0].Name != "a.txt" || entries[1].Name != "sub" || !entries[1].IsDir {
			t.Fatalf("ReadDir = %+v, %v", entries, err)
		}
		if code, _, err := client.command("NOOP"); err != nil || code != 200 {
			t.Fatalf("NOOP = %d, %v", code, err)
		}
	}
	client.mu.Lock()
	_, code, err := client.modTimeRawLocked("/a.txt")
	client.mu.Unlock()
	if code != 213 || !errors.Is(err, ErrNoTime) {
		t.Fatalf("modTimeRawLocked = %d, %v, want 213, ErrNoTime", code, err)
	}
	if client.Done() || !client.feat["mdtm"] {
		t.Fatalf("session closed=%v MDTM=%v", client.Done(), client.feat["mdtm"])
	}
	if _, err := client.Getwd(); err != nil {
		t.Fatalf("Getwd after multiline MDTM = %v", err)
	}
}

func TestReadDirIncompleteMultilineMDTMRetiresConnection(t *testing.T) {
	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "MDTM":
			say("213-20240203040506")
		case "LIST":
			sendScriptedListing(say, openData,
				"-rw-r--r-- 1 ftp ftp 10 Dec 28 06:03 a.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff, Timeout: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.ReadDir("/"); err == nil || errors.Is(err, ErrNoTime) {
		t.Fatalf("ReadDir = %v, want a transport error", err)
	}
	if !client.Done() {
		t.Fatal("incomplete multiline MDTM left the control connection open")
	}
	if _, err := client.Getwd(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("Getwd = %v, want net.ErrClosed", err)
	}
}

func TestStatMLST(t *testing.T) {
	s := newFakeServer(t)
	c := s.dial(t, Config{TLS: TLSOff})
	c.feat["mlst"] = true
	d, err := c.Stat("/in")
	if err != nil || !d.IsDir || d.Name != "in" || d.ModTime.IsZero() {
		t.Fatalf("stat: %+v %v", d, err)
	}
	if _, err = c.Stat("/missing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing: %v", err)
	}
}

func TestStatDirectoryDoesNotReturnChild(t *testing.T) {
	server := newFakeServer(t)
	// MLSD on a directory returns its children; Stat must report the directory,
	// not one of the children.
	server.files["/adir/file.txt"] = "x"
	server.dirs["/adir"] = true
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/adir")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir {
		t.Fatalf("Stat(/adir) returned non-dir: %+v", entry)
	}
	if entry.Name != "adir" {
		t.Fatalf("Stat(/adir) name = %q", entry.Name)
	}
}

func TestCommandRejectsCRLFNUL(t *testing.T) {
	server := newFakeServer(t)
	client := server.dial(t, Config{TLS: TLSOff})
	for _, name := range []string{"bad\nname", "bad\rname", "bad\x00name"} {
		if err := client.Remove(name); err == nil {
			t.Fatalf("name %q was accepted", name)
		}
		if _, err := client.OpenRead(name, 0); err == nil {
			t.Fatalf("read %q was accepted", name)
		}
	}
}

func TestReadDirFiltersMLSDMarkers(t *testing.T) {
	server := newFakeServer(t)
	client := server.dial(t, Config{TLS: TLSOff})
	entries, err := client.ReadDir("/in")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "deep.txt" {
		t.Fatalf("entries = %+v", entries)
	}
	for _, e := range entries {
		if e.Name == "." || e.Name == ".." {
			t.Fatalf("marker leaked into ReadDir: %+v", e)
		}
	}
}

func TestStatEmptyDirLIST(t *testing.T) {
	server := newFakeServer(t)
	server.noMLSD = true
	server.dirs["/empty"] = true
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/empty")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir || entry.Name != "empty" {
		t.Fatalf("Stat(/empty) = %+v", entry)
	}
}

func TestStatFileSizeUnsupportedLIST(t *testing.T) {
	server := newFakeServer(t)
	server.noMLSD = true
	server.files["/notes.txt"] = "hello ftp"
	server.sizeReply = map[string]int{"/notes.txt": 502}
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/notes.txt")
	if err != nil {
		t.Fatal(err)
	}
	if entry.IsDir || entry.Name != "notes.txt" {
		t.Fatalf("Stat(/notes.txt) = %+v", entry)
	}
}

func TestStatEmptyDirMLSDCdir(t *testing.T) {
	server := newFakeServer(t)
	server.dirs["/empty"] = true
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/empty")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir || entry.Name != "empty" {
		t.Fatalf("Stat(/empty) = %+v", entry)
	}
	entries, err := client.ReadDir("/empty")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("empty dir ReadDir = %+v", entries)
	}
}

func TestStatRootMLSDCdir(t *testing.T) {
	server := newFakeServer(t)
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir {
		t.Fatalf("Stat(/) = %+v", entry)
	}
}

func TestStatDirWithCdirAndSameNamedChild(t *testing.T) {
	server := newFakeServer(t)
	// /adir contains a regular file named "adir" AND the listing includes cdir.
	// cdir must win (identifies the directory), child must not leak as Stat result.
	server.files["/adir/adir"] = "child"
	server.dirs["/adir"] = true
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/adir")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir || entry.Name != "adir" {
		t.Fatalf("Stat(/adir) = %+v", entry)
	}
	// The same-named child is a real entry in ReadDir.
	entries, err := client.ReadDir("/adir")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name != "adir" || entries[0].IsDir {
		t.Fatalf("ReadDir(/adir) = %+v", entries)
	}
}
func TestStatDirectorySameNamedChildMLSD(t *testing.T) {
	server := newFakeServer(t)
	// Directory /adir contains a file named "adir" (same basename as dir).
	server.files["/adir/adir"] = "child"
	server.dirs["/adir"] = true
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/adir")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir {
		t.Fatalf("Stat(/adir) returned child file: %+v", entry)
	}
	if entry.Name != "adir" {
		t.Fatalf("name = %q", entry.Name)
	}
}

func TestStatDirectorySingleChildLIST(t *testing.T) {
	server := newFakeServer(t)
	server.noMLSD = true
	server.files["/one/only.txt"] = "x"
	server.dirs["/one"] = true
	client := server.dial(t, Config{TLS: TLSOff})
	entry, err := client.Stat("/one")
	if err != nil {
		t.Fatal(err)
	}
	if !entry.IsDir {
		t.Fatalf("Stat(/one) returned non-dir (child leaked): %+v", entry)
	}
}

func TestMissingFinalReplyIsError(t *testing.T) {
	server := newFakeServer(t)
	server.dropFinalReply = true
	client := server.dial(t, Config{TLS: TLSOff})
	w, err := client.OpenWrite("/upload.txt", false)
	if err != nil {
		// Server dropped before transfer started; not a confirmed success.
		return
	}
	_, _ = io.WriteString(w, "data")
	// The server drops the control connection; either the write or the final
	// reply read may surface the break, but the transfer must not be reported as
	// a confirmed success.
	if err := w.Close(); err == nil {
		t.Fatal("missing final transfer reply was treated as success")
	}
}

func TestCloseUnblocksHangingTransfer(t *testing.T) {
	server := newFakeServer(t)
	server.hangTransfer = true
	client := server.dial(t, Config{TLS: TLSOff})
	r, err := client.OpenRead("/notes.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		buf := make([]byte, 16)
		_, err := r.Read(buf)
		done <- err
	}()
	// Give the read time to block.
	time.Sleep(100 * time.Millisecond)
	if err := client.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked read returned nil after close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not unblock hanging transfer")
	}
}

func testSelfSignedCert(t *testing.T, name string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: name},
		DNSNames:     []string{name},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	cert.Leaf = leaf
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	return cert, pool
}

type ftpsFake struct {
	t            *testing.T
	cert         tls.Certificate
	requireReuse bool
	data         chan net.Conn
	mu           sync.Mutex
	resumed      []bool
	tlsConf      *tls.Config
}

func newFTPSFake(t *testing.T, requireReuse bool) *ftpsFake {
	t.Helper()
	cert, _ := testSelfSignedCert(t, "127.0.0.1")
	return &ftpsFake{t: t, cert: cert, requireReuse: requireReuse, data: make(chan net.Conn, 8),
		tlsConf: &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}}
}

func (s *ftpsFake) dial(t *testing.T, config Config) *Client {
	t.Helper()
	addr := "127.0.0.1:21"
	config.Address = addr
	config.Dialer = func(ctx context.Context, address string) (net.Conn, error) {
		if address == addr {
			client, handler := net.Pipe()
			if config.TLS == TLSImplicit {
				handler = tls.Server(handler, s.tlsConf)
			}
			go s.handleControl(handler)
			return client, nil
		}
		return s.dialData(ctx, address)
	}
	if config.User == "" {
		config.User, config.Password = "u", "p"
	}
	client, err := Dial(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func (s *ftpsFake) dialData(_ context.Context, _ string) (net.Conn, error) {
	client, handler := net.Pipe()
	select {
	case s.data <- handler:
		return client, nil
	case <-time.After(5 * time.Second):
		_ = client.Close()
		_ = handler.Close()
		return nil, errors.New("no transfer was waiting for this connection")
	}
}

func (s *ftpsFake) acceptData() (net.Conn, error) {
	select {
	case c := <-s.data:
		return c, nil
	case <-time.After(5 * time.Second):
		return nil, errors.New("timeout waiting for data conn")
	}
}

func (s *ftpsFake) handleControl(conn net.Conn) {
	defer conn.Close()
	reader := bufio.NewReader(conn)
	writeLine := func(line string) { _, _ = conn.Write([]byte(line + "\r\n")) }
	writeLine("220 ready")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		cmd, arg, _ := strings.Cut(line, " ")
		cmd = strings.ToUpper(cmd)
		switch cmd {
		case "FEAT":
			writeLine("211-Features")
			writeLine(" AUTH TLS")
			writeLine(" UTF8")
			writeLine(" PBSZ")
			writeLine(" PROT")
			writeLine(" MLST type*;modify*;size*;")
			writeLine(" EPSV")
			writeLine("211 End")
		case "AUTH":
			if strings.ToUpper(arg) != "TLS" {
				writeLine("504 nope")
				continue
			}
			writeLine("234 go")
			tlsConn := tls.Server(conn, s.tlsConf)
			if err := tlsConn.Handshake(); err != nil {
				return
			}
			conn = net.Conn(tlsConn)
			reader = bufio.NewReader(conn)
		case "PBSZ":
			writeLine("200 ok")
		case "PROT":
			if strings.ToUpper(arg) == "P" {
				writeLine("200 ok")
			} else {
				writeLine("504 nope")
			}
		case "USER":
			writeLine("331 pass")
		case "PASS":
			writeLine("230 ok")
		case "TYPE", "OPTS":
			writeLine("200 ok")
		case "PWD":
			writeLine("257 \"/\"")
		case "EPSV":
			writeLine("229 Entering Extended Passive Mode (|||50000|)")
		case "PASV":
			writeLine("227 Entering Passive Mode (127,0,0,1,195,80)")
		case "MLSD", "LIST", "RETR":
			dc, err := s.acceptData()
			if err != nil {
				writeLine("425 no data")
				continue
			}
			writeLine("150 ok")
			// TLS handshake on data conn happens after 150 (client does this).
			dtls := tls.Server(dc, s.tlsConf)
			if err := dtls.Handshake(); err != nil {
				_ = dc.Close()
				writeLine("426 tls fail")
				continue
			}
			s.mu.Lock()
			s.resumed = append(s.resumed, dtls.ConnectionState().DidResume)
			requireReuse := s.requireReuse
			s.mu.Unlock()
			if requireReuse && !dtls.ConnectionState().DidResume {
				_ = dtls.Close()
				writeLine("426 session reuse required")
				continue
			}
			switch cmd {
			case "MLSD":
				_, _ = dtls.Write([]byte("type=file;size=5;modify=20240101000000; hello.txt\r\n"))
			case "LIST":
				_, _ = dtls.Write([]byte("-rw-r--r-- 1 u g 5 Jan 01 00:00 hello.txt\r\n"))
			case "RETR":
				_, _ = dtls.Write([]byte("hello"))
			}
			_ = dtls.Close()
			writeLine("226 done")
		case "QUIT":
			writeLine("221 bye")
			return
		default:
			writeLine("502 nope")
		}
	}
}

func TestFTPSImplicitTLS(t *testing.T) {
	s := newFTPSFake(t, true)
	pool := x509.NewCertPool()
	pool.AddCert(s.cert.Leaf)
	c := s.dial(t, Config{TLS: TLSImplicit, tlsRootCAs: pool})
	if !c.TLS() {
		t.Fatal("no TLS")
	}
	if entries, err := c.ReadDir("/"); err != nil || len(entries) != 1 {
		t.Fatalf("entries %v: %v", entries, err)
	}
}
func TestFTPSExplicitTLS_SuccessWithSessionReuse(t *testing.T) {
	s := newFTPSFake(t, true)
	pool := x509.NewCertPool()
	pool.AddCert(s.cert.Leaf)
	client := s.dial(t, Config{TLS: TLSRequired, tlsRootCAs: pool})
	if !client.TLS() {
		t.Fatal("expected TLS")
	}
	entries, err := client.ReadDir("/")
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 1 || entries[0].Name != "hello.txt" {
		t.Fatalf("entries = %+v", entries)
	}
	stream, err := client.OpenRead("/hello.txt", 0)
	if err != nil {
		t.Fatalf("OpenRead: %v", err)
	}
	body, _ := io.ReadAll(stream)
	if err := stream.Close(); err != nil {
		t.Fatalf("Close stream: %v", err)
	}
	if string(body) != "hello" {
		t.Fatalf("body = %q", body)
	}
	s.mu.Lock()
	resumed := append([]bool(nil), s.resumed...)
	s.mu.Unlock()
	if len(resumed) < 2 {
		t.Fatalf("expected at least 2 data connections, got %d", len(resumed))
	}
	for i, r := range resumed {
		if !r {
			t.Fatalf("data connection %d did not reuse TLS session", i)
		}
	}
}

func TestFTPSExplicitTLS_CertMismatchRejected(t *testing.T) {
	s := newFTPSFake(t, false)
	_, otherPool := testSelfSignedCert(t, "other")
	addr := "127.0.0.1:21"
	config := Config{Address: addr, User: "u", Password: "p", TLS: TLSRequired, tlsRootCAs: otherPool,
		Dialer: func(ctx context.Context, address string) (net.Conn, error) {
			if address == addr {
				client, handler := net.Pipe()
				go s.handleControl(handler)
				return client, nil
			}
			return s.dialData(ctx, address)
		},
	}
	_, err := Dial(context.Background(), config)
	if err == nil {
		t.Fatal("expected cert mismatch error")
	}
}

func TestServerNameUsesConfiguredHost(t *testing.T) {
	c := &Client{config: Config{Address: "ftp.example.com:21"}}
	if got := c.serverName(); got != "ftp.example.com" {
		t.Fatalf("serverName = %q", got)
	}
}

func TestListingParsers(t *testing.T) {
	host, port, ok := passiveAddress("227 Entering Passive Mode (127,0,0,1,195,233).")
	if !ok || host != "127.0.0.1" || port != 50153 {
		t.Fatalf("passive = %s:%d, %v", host, port, ok)
	}
	value, ok := extendedPort("229 Entering Extended Passive Mode (|||50000|)")
	if !ok || value != 50000 {
		t.Fatalf("extended = %d, %v", value, ok)
	}
	entry, ok := parseFactLine("type=dir;modify=20240203040506; in")
	if !ok || !entry.IsDir || entry.Name != "in" {
		t.Fatalf("fact line = %+v, %v", entry, ok)
	}
	if _, ok := parseFactLine("type=file;size=1; ."); ok {
		t.Fatal("MLSD's own directory was read as an entry")
	}
	link, ok := parseFactLine("type=link;unix.link=/etc/passwd; secret")
	if !ok || !link.Link || link.Target != "/etc/passwd" {
		t.Fatalf("link = %+v, %v", link, ok)
	}
	unix, ok := parseListLine("drwxr-xr-x 2 u g 4096 Feb 03 04:05 in")
	if !ok || !unix.IsDir || unix.Name != "in" {
		t.Fatalf("unix line = %+v, %v", unix, ok)
	}
	named, ok := parseListLine("-rw-r--r-- 1 u g 12 Feb 03 04:05 two words.txt")
	if !ok || named.Name != "two words.txt" || named.Size != 12 {
		t.Fatalf("name with spaces = %+v, %v", named, ok)
	}
	dos, ok := parseListLine("11-02-24  04:13PM  140000 readme.txt")
	if !ok || dos.Name != "readme.txt" || dos.Size != 140000 || dos.ModTime.Hour() != 16 {
		t.Fatalf("dos line = %+v, %v", dos, ok)
	}
	if _, ok := parseListLine("total 8"); ok {
		t.Fatal("a ls total line was read as a file")
	}
}

// TestListingKeepsExactNames covers names a server only answers to when every
// space is sent back as it was listed.
func TestListingKeepsExactNames(t *testing.T) {
	for _, tc := range []struct {
		line, name, target string
		link               bool
	}{
		{line: "-rw-r--r--    1 1000     1000            5 Feb 03 04:05 a  b.txt", name: "a  b.txt"},
		{line: "-rw-r--r--    1 1000     1000            5 Feb 03  2024 报告　终版.txt\r", name: "报告　终版.txt"},
		{line: "-rw-r--r--    1 1000     1000            5 Feb 03 04:05 tab\there ", name: "tab\there "},
		{line: "-rw-r--r--    1 1000     1000            5 Feb 03 04:05 a -> b", name: "a -> b"},
		{line: "lrwxrwxrwx    1 1000     1000            5 Feb 03 04:05 my  link -> a  b.txt", name: "my  link", target: "a  b.txt", link: true},
		{line: "11-02-24  04:13PM               140000 a  b.txt", name: "a  b.txt"},
		{line: "11-02-24  04:13PM       <DIR>          my  dir", name: "my  dir"},
	} {
		entry, ok := parseListLine(tc.line)
		if !ok || entry.Name != tc.name || entry.Target != tc.target || entry.Link != tc.link {
			t.Errorf("%q = %+v, %v", tc.line, entry, ok)
		}
	}
	if entry, ok := parseListLine("-rw-r--r-- 1 u g 5 Feb 03 04:05    "); ok {
		t.Errorf("a line without a name was read as %+v", entry)
	}
}

func TestTransferInterrupted_DataDroppedMidRead(t *testing.T) {
	server := newFakeServer(t)
	server.dropDataAfterBytes = 2
	client := server.dial(t, Config{TLS: TLSOff})
	r, err := client.OpenRead("/notes.txt", 0)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	n, readErr := io.ReadFull(r, buf)
	_ = n
	if readErr == nil || (readErr == io.EOF && n == len("hello ftp")) {
		t.Fatalf("expected error from interrupted transfer, got n=%d err=%v", n, readErr)
	}
	if err := r.Close(); err == nil {
		t.Fatalf("expected Close to report error on interrupted transfer")
	}
}

func TestListingVariantsPreserveClockMetadata(t *testing.T) {
	now := time.Date(2025, 2, 4, 0, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		line string
		dos  bool
	}{
		{"-rw-r-----+ 1 u g 12 Feb 03 15:04 a  -> b", false},
		{"02-03-2025  03:04PM  12 a  -> b", true},
	} {
		entry, meta, ok := parseListLineRaw(tc.line, now)
		if !ok || !meta.hasClock || meta.isDOS != tc.dos || entry.Name != "a  -> b" || !entry.ModTime.Equal(time.Date(2025, 2, 3, 15, 4, 0, 0, time.UTC)) {
			t.Errorf("%q: got %+v, %+v, %v", tc.line, entry, meta, ok)
		}
	}
}

// TestListingVariants covers lines whose files would be missing from the panel
// if they weren't read.
func TestListingVariants(t *testing.T) {
	for _, tc := range []struct {
		line string
		want Entry
	}{
		{"-rw-r-----+ 1 u g 12 Feb 03  2024 acl.txt", Entry{Name: "acl.txt", Size: 12, Mode: 0o640}},
		{"drwxr-x---. 2 u g 4096 Feb 03  2024 selinux", Entry{Name: "selinux", Size: 4096, Mode: 0o750, IsDir: true}},
		{"-rwxr-xr-x@ 1 u g 12 Feb 03  2024 mac", Entry{Name: "mac", Size: 12, Mode: 0o755}},
		{"02-03-2024  12:00AM  12 iis.txt", Entry{Name: "iis.txt", Size: 12, Mode: 0o644}},
		{"02-03-2024  12:00AM  <DIR>  iis", Entry{Name: "iis", Mode: 0o755, IsDir: true}},
	} {
		tc.want.ModTime = time.Date(2024, time.February, 3, 0, 0, 0, 0, time.UTC)
		if entry, ok := parseListLine(tc.line); !ok || entry != tc.want {
			t.Errorf("%q = %+v, %v, want %+v", tc.line, entry, ok, tc.want)
		}
	}
	for _, line := range []string{"-rw-r--r--? 1 u g 12 Feb 03 2024 a", "-rw-r--r--++ 1 u g 12 Feb 03 2024 a", "2024-02-03  12:00AM  12 a"} {
		if entry, ok := parseListLine(line); ok {
			t.Errorf("%q was read as %+v", line, entry)
		}
	}
}

func TestStatPermissionErrorIsNotNotExist(t *testing.T) {
	server := newFakeServer(t)
	client := server.dial(t, Config{TLS: TLSOff})
	// Inject a permission-denied response for SIZE/LIST on a specific path.
	server.mu.Lock()
	server.deny = map[string]int{"/secret.txt": 553}
	server.mu.Unlock()
	_, err := client.Stat("/secret.txt")
	if err == nil {
		t.Fatal("permission error was reported as success")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("permission error was collapsed to not-exist: %v", err)
	}
}

func TestStatNetworkErrorIsNotNotExist(t *testing.T) {
	server := newFakeServer(t)
	client := server.dial(t, Config{TLS: TLSOff})
	// Break the control connection so the next command fails with a network error.
	client.conn.Close()
	_, err := client.Stat("/notes.txt")
	if err == nil {
		t.Fatal("network error was reported as success")
	}
	if errors.Is(err, os.ErrNotExist) {
		t.Fatalf("network error was collapsed to not-exist: %v", err)
	}
}

func TestDialDataUsesClientContext(t *testing.T) {
	// A hanging data dial must unblock when the client is closed.
	blocked := make(chan struct{})
	released := make(chan struct{})
	d := func(ctx context.Context, address string) (net.Conn, error) {
		if address == fakeAddress {
			c1, c2 := net.Pipe()
			go func() {
				// Minimal greeting so Dial gets past login would be complex;
				// instead we test dialLocked directly via a constructed client.
				_ = c2
			}()
			return c1, nil
		}
		close(blocked)
		<-ctx.Done()
		close(released)
		return nil, ctx.Err()
	}
	ctx, cancel := context.WithCancel(context.Background())
	c := &Client{config: Config{Dialer: d, Address: fakeAddress}, timeout: 5 * time.Second, feat: map[string]bool{}, ctx: ctx, cancel: cancel}
	done := make(chan error, 1)
	go func() {
		_, err := c.dialLocked("ftp.test:9999")
		done <- err
	}()
	<-blocked
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("blocked dial returned nil")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("dialLocked did not unblock on context cancel")
	}
	<-released
}

func TestIsNotFoundFTP_PureFTPd(t *testing.T) {
	for _, tc := range []struct {
		code int
		text string
		want bool
	}{
		{550, "550 Can't check for file existence", true},
		{550, "550 Cannot check for file existence", true},
		{450, "450 Can't check for file existence", true},
		{550, "550 Permission denied", false},
		{500, "500 Can't check for file existence", false},
	} {
		got := isNotFoundFTP(&ftpError{code: tc.code, text: tc.text})
		if got != tc.want {
			t.Errorf("isNotFoundFTP(%d %q) = %v, want %v", tc.code, tc.text, got, tc.want)
		}
	}
}

func startScriptedFTPServer(t *testing.T, handler func(cmd, arg string, say func(string), openData func() net.Conn)) (string, *[]string, *sync.Mutex) {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	var mu sync.Mutex
	var cmds []string
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				br := bufio.NewReader(c)
				var dataLn net.Listener
				defer func() {
					if dataLn != nil {
						_ = dataLn.Close()
					}
				}()
				say := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
				listenData := func() int {
					if dataLn != nil {
						_ = dataLn.Close()
					}
					var lerr error
					dataLn, lerr = net.Listen("tcp4", "127.0.0.1:0")
					if lerr != nil {
						return 0
					}
					return dataLn.Addr().(*net.TCPAddr).Port
				}
				openData := func() net.Conn {
					if dataLn == nil {
						return nil
					}
					dc, lerr := dataLn.Accept()
					if lerr != nil {
						return nil
					}
					return dc
				}
				say("220 test")
				for {
					line, err := br.ReadString('\n')
					if err != nil {
						return
					}
					cmd, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
					cmd = strings.ToUpper(cmd)
					mu.Lock()
					cmds = append(cmds, cmd)
					mu.Unlock()
					switch cmd {
					case "USER":
						say("331 pass")
					case "PASS":
						say("230 ok")
					case "TYPE", "OPTS":
						say("200 ok")
					case "PWD":
						say(`257 "/"`)
					case "PASV":
						port := listenData()
						say(fmt.Sprintf("227 Entering Passive Mode (127,0,0,1,%d,%d)", port>>8, port&255))
					case "QUIT":
						say("221 bye")
						return
					default:
						if cmd == "EPSV" {
							port := listenData()
							arg = fmt.Sprintf("%d", port)
						}
						handler(cmd, arg, say, openData)
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), &cmds, &mu
}

func TestClientCachesMLSDAndEPSVFallback(t *testing.T) {
	addr, cmds, mu := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MLST type*;size*;modify*;\n UTF8\n EPSV\n211 End")
		case "EPSV":
			say("502 EPSV not implemented")
		case "MLSD":
			say("502 MLSD not implemented")
		case "LIST":
			dc := openData()
			if dc == nil {
				say("425 no data")
				return
			}
			say("150 Opening")
			_, _ = dc.Write([]byte("drwxr-xr-x 2 u g 4096 Jan 01 00:00 sub\r\n"))
			_ = dc.Close()
			say("226 Complete")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mu.Lock()
	*cmds = nil
	mu.Unlock()

	for i := 0; i < 3; i++ {
		entries, err := client.ReadDir(fmt.Sprintf("/dir%d", i))
		if err != nil || len(entries) != 1 || entries[0].Name != "sub" {
			t.Fatalf("ReadDir %d = %+v, %v", i, entries, err)
		}
	}
	mu.Lock()
	got := append([]string(nil), (*cmds)...)
	mu.Unlock()
	want := []string{"EPSV", "PASV", "MLSD", "PASV", "LIST", "PASV", "LIST", "PASV", "LIST"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

func TestClientDisablesEPSVOnBad229AndMLSD502Not550(t *testing.T) {
	mlsdCode := "550"
	var codeMu sync.Mutex
	addr, cmds, mu := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MLSD\n EPSV\n211 End")
		case "EPSV":
			say("229 bad reply without port")
		case "MLSD":
			codeMu.Lock()
			c := mlsdCode
			codeMu.Unlock()
			say(c + " rejected")
		case "LIST":
			sendScriptedListing(say, openData, "-rw-r--r-- 1 u g 5 Jan 01 00:00 a.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mu.Lock()
	*cmds = nil
	mu.Unlock()

	if _, err := client.ReadDir("/one"); err != nil {
		t.Fatal(err)
	}
	if !client.noEPSV {
		t.Fatal("expected malformed 229 EPSV reply to disable EPSV")
	}
	if !client.feat["mlsd"] {
		t.Fatal("expected per-directory 550 MLSD reply to keep MLSD enabled")
	}
	codeMu.Lock()
	mlsdCode = "502"
	codeMu.Unlock()
	if _, err := client.ReadDir("/two"); err != nil {
		t.Fatal(err)
	}
	if client.feat["mlsd"] {
		t.Fatal("expected 502 MLSD reply to disable MLSD")
	}
	if _, err := client.ReadDir("/three"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]string(nil), (*cmds)...)
	mu.Unlock()
	want := []string{
		"EPSV", "PASV", "MLSD", "PASV", "LIST",
		"PASV", "MLSD", "PASV", "LIST",
		"PASV", "LIST",
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

func sendScriptedListing(say func(string), openData func() net.Conn, listing string) {
	dc := openData()
	if dc == nil {
		say("425 no data")
		return
	}
	say("150 Opening")
	_, _ = dc.Write([]byte(listing))
	_ = dc.Close()
	say("226 Complete")
}

func TestClientRetriesEPSVAfterPASVDialFails(t *testing.T) {
	first := true
	addr, cmds, mu := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n EPSV\n211 End")
		case "EPSV":
			if first {
				first = false
				say("229 bad reply without port")
				return
			}
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "LIST":
			sendScriptedListing(say, openData, "-rw-r--r-- 1 u g 5 Jan 01 00:00 a.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	failData := true
	declined := errors.New("PASV port unreachable")
	var dialer net.Dialer
	client, err := Dial(context.Background(), Config{
		Address: addr, User: "u", Password: "p", TLS: TLSOff,
		Dialer: func(ctx context.Context, target string) (net.Conn, error) {
			if target != addr && failData {
				failData = false
				return nil, declined
			}
			return dialer.DialContext(ctx, "tcp4", target)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	mu.Lock()
	*cmds = nil
	mu.Unlock()
	if _, err := client.ReadDir("/one"); !errors.Is(err, declined) {
		t.Fatalf("first listing = %v, want PASV dial failure", err)
	}
	if entries, err := client.ReadDir("/two"); err != nil || len(entries) != 1 || entries[0].Name != "a.txt" {
		t.Fatalf("second listing = %+v, %v", entries, err)
	}
	mu.Lock()
	got := strings.Join(*cmds, ",")
	mu.Unlock()
	if got != "EPSV,PASV,EPSV,LIST" {
		t.Fatalf("commands = %s, want EPSV retry after failed PASV", got)
	}
}

func TestClientStatDisablesMLSDOn502(t *testing.T) {
	addr, cmds, mu := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MLSD\n EPSV\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "MLSD":
			say("502 MLSD not implemented")
		case "SIZE":
			say("550 not a file")
		case "LIST":
			sendScriptedListing(say, openData, "-rw-r--r-- 1 u g 5 Jan 01 00:00 a.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mu.Lock()
	*cmds = nil
	mu.Unlock()

	if _, err := client.Stat("/dir"); err != nil {
		t.Fatal(err)
	}
	if client.feat["mlsd"] {
		t.Fatal("expected Stat 502 MLSD reply to disable MLSD")
	}
	if _, err := client.ReadDir("/dir"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]string(nil), (*cmds)...)
	mu.Unlock()
	want := []string{"EPSV", "MLSD", "SIZE", "EPSV", "LIST", "EPSV", "LIST"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

func TestClientMLSDPdirOnlyEmptyDirDoesNotFallbackToList(t *testing.T) {
	addr, cmds, mu := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MLSD\n EPSV\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "MLSD":
			listing := "type=pdir;modify=20250101000000; ..\r\n"
			if arg == "/mixed" {
				// A tab instead of the separator space makes the child unparseable.
				listing += "type=file;size=5;\ta.txt\r\n"
			}
			sendScriptedListing(say, openData, listing)
		case "LIST":
			sendScriptedListing(say, openData, "-rw-r--r-- 1 u g 5 Jan 01 00:00 a.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	mu.Lock()
	*cmds = nil
	mu.Unlock()

	entries, err := client.ReadDir("/empty")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("entries = %+v, want empty", entries)
	}
	if entries, err := client.ReadDir("/mixed"); err != nil || len(entries) != 1 || entries[0].Name != "a.txt" {
		t.Fatalf("mixed listing = %+v, %v, want LIST child", entries, err)
	}
	mu.Lock()
	got := append([]string(nil), (*cmds)...)
	mu.Unlock()
	want := []string{"EPSV", "MLSD", "EPSV", "MLSD", "EPSV", "LIST"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("commands = %v, want %v", got, want)
	}
}

func TestClientDataHostReusesResolvedControlIP(t *testing.T) {
	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MLSD\n EPSV\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "MLSD":
			dc := openData()
			if dc == nil {
				say("425 no data")
				return
			}
			say("150 Opening")
			_, _ = dc.Write([]byte("type=file;size=1;modify=20250101000000; x\r\n"))
			_ = dc.Close()
			say("226 Complete")
		default:
			say("502 unsupported")
		}
	})
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatal(err)
	}
	hostAddr := net.JoinHostPort("localhost", port)

	direct, err := Dial(context.Background(), Config{Address: hostAddr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer direct.Close()
	if got := direct.dataHost(); got != "127.0.0.1" {
		t.Fatalf("direct dataHost() = %q, want %q", got, "127.0.0.1")
	}
	if _, err := direct.ReadDir("/"); err != nil {
		t.Fatal(err)
	}

	var dialedData string
	d := net.Dialer{Timeout: 5 * time.Second}
	proxied, err := Dial(context.Background(), Config{
		Address:  hostAddr,
		User:     "u",
		Password: "p",
		TLS:      TLSOff,
		Dialer: func(ctx context.Context, target string) (net.Conn, error) {
			if target != hostAddr {
				dialedData = target
			}
			return d.DialContext(ctx, "tcp4", target)
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer proxied.Close()
	if got := proxied.dataHost(); got != "localhost" {
		t.Fatalf("proxied dataHost() = %q, want %q", got, "localhost")
	}
	if _, err := proxied.ReadDir("/"); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(dialedData, "localhost:") {
		t.Fatalf("proxied data dial target = %q, want localhost:<port>", dialedData)
	}
}

func TestStatEmptyLISTConfirmsWithCWD(t *testing.T) {
	var stateMu sync.Mutex
	var lastSize, lastCWD string
	addr, cmds, mu := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n SIZE\n EPSV\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "SIZE":
			stateMu.Lock()
			rep := lastSize
			stateMu.Unlock()
			say(rep)
		case "LIST":
			sendScriptedListing(say, openData, "")
		case "CWD":
			stateMu.Lock()
			rep := lastCWD
			stateMu.Unlock()
			say(rep)
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	setReplies := func(sizeRep, cwdRep string) {
		stateMu.Lock()
		lastSize, lastCWD = sizeRep, cwdRep
		stateMu.Unlock()
		mu.Lock()
		*cmds = nil
		mu.Unlock()
	}

	// 1. vsftpd-style missing file: SIZE 550 Could not get file size, empty LIST 226, CWD 550 Failed.
	setReplies("550 Could not get file size.", "550 Failed to change directory.")
	if _, err := client.Stat("/empty/missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing file Stat = %v, want os.ErrNotExist", err)
	}
	mu.Lock()
	got := strings.Join(*cmds, ",")
	mu.Unlock()
	if got != "SIZE,EPSV,LIST,PWD,CWD" {
		t.Fatalf("missing file commands = %s, want SIZE,EPSV,LIST,PWD,CWD", got)
	}

	// 2. Existing empty directory: empty LIST 226, CWD 250 restores previous PWD.
	setReplies("550 Could not get file size.", "250 Directory successfully changed.")
	entry, err := client.Stat("/empty")
	if err != nil || !entry.IsDir || entry.Name != "empty" {
		t.Fatalf("empty dir Stat = %+v, %v, want dir empty", entry, err)
	}
	mu.Lock()
	got = strings.Join(*cmds, ",")
	mu.Unlock()
	if got != "SIZE,EPSV,LIST,PWD,CWD,CWD" {
		t.Fatalf("empty dir commands = %s, want SIZE,EPSV,LIST,PWD,CWD,CWD", got)
	}

	// 3. Server without SIZE (502), empty LIST 226, CWD 550 -> os.ErrNotExist.
	setReplies("502 Command not implemented.", "550 Failed to change directory.")
	if _, err := client.Stat("/empty/no-size.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("no-SIZE missing file Stat = %v, want os.ErrNotExist", err)
	}

	// Explicit absence and Pure-FTPd's missing-file reply still work.
	setReplies("550 Can't check for file existence", "550 No such directory")
	if _, err := client.Stat("/absent"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("explicit missing file Stat = %v, want os.ErrNotExist", err)
	}

	// Generic 550 replies alone are not evidence that a file can be created.
	for _, tc := range []struct {
		size, cwd, want string
	}{
		{"550 Could not get file size.", "550 Permission denied.", "Permission denied"},
		{"550 Could not get file size.", "550 Not allowed", "Not allowed"},
		{"550 Could not get file size.", "550 Policy restriction", "Policy restriction"},
		{"550 Could not get file size.", "550 Failed to change directory. Read-only", "Read-only"},
		{"550 Could not get file size.", "500 CWD broken", "CWD broken"},
		{"550 Read only", "550 Failed to change directory.", "Read only"},
		{"550 Not allowed", "550 No such directory", "Not allowed"},
		{"550 File unavailable", "550 Failed to change directory.", "File unavailable"},
		{"550 Permission denied or not found", "550 No such file", "Permission denied"},
		{"502 Not allowed", "550 No such file", "Not allowed"},
		{"553 forbidden", "550 Failed to change directory.", "553"},
	} {
		setReplies(tc.size, tc.cwd)
		if _, err := client.Stat("/restricted"); err == nil || errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("SIZE %q, CWD %q: Stat = %v, want refusal containing %q", tc.size, tc.cwd, err, tc.want)
		}
	}

	// Restoring a non-root session directory after CWD probe succeeds.
	fs := newFakeServer(t)
	fs.noMLSD = true
	fs.dirs["/work"] = true
	fs.dirs["/empty"] = true
	fc := fs.dial(t, Config{TLS: TLSOff})
	if err := fc.Chdir("/work"); err != nil {
		t.Fatal(err)
	}
	if entry, err := fc.Stat("/empty"); err != nil || !entry.IsDir || entry.Name != "empty" {
		t.Fatalf("fakeServer empty dir Stat = %+v, %v", entry, err)
	}
	if gotCWD, err := fc.Getwd(); err != nil || gotCWD != "/work" {
		t.Fatalf("CWD after Stat(/empty) = %q, %v, want /work", gotCWD, err)
	}

	// Failure to restore previous PWD after CWD 250 must be reported.
	var restoreAttempted atomic.Bool
	failCWD := func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n SIZE\n EPSV\n211 End")
		case "EPSV":
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "SIZE":
			say("550 Could not get file size.")
		case "LIST":
			sendScriptedListing(say, openData, "")
		case "CWD":
			if arg == "/" {
				restoreAttempted.Store(true)
				say("550 No such directory.")
				return
			}
			say("250 Directory successfully changed.")
		default:
			say("502 unsupported")
		}
	}
	failAddr, _, _ := startScriptedFTPServer(t, failCWD)
	rc, err := Dial(context.Background(), Config{Address: failAddr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	if _, err := rc.Stat("/empty"); !errors.Is(err, ErrDirectoryState) || errors.Is(err, os.ErrNotExist) || !restoreAttempted.Load() {
		t.Fatalf("restore failure Stat = %v (restoreAttempted=%v), want ErrDirectoryState", err, restoreAttempted.Load())
	}
	if !rc.Done() {
		t.Fatal("session with unknown working directory is still open")
	}
	if err := rc.Remove("relative.txt"); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("relative command after failed restore = %v, want net.ErrClosed", err)
	}
}

// resumeServer answers RETR from the offset REST gave. One that forgets drops
// the offset at any command between the two; the other keeps it for the next
// RETR, whenever that comes.
func resumeServer(t *testing.T, body string, forgets, refuseREST bool) string {
	t.Helper()
	offset := 0 // the one connection's goroutine is its only user
	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n REST STREAM\n EPSV\n211 End")
		case "EPSV":
			if forgets {
				offset = 0
			}
			say("229 Entering Extended Passive Mode (|||" + arg + "|)")
		case "REST":
			if refuseREST {
				say("502 no resume")
				return
			}
			offset, _ = strconv.Atoi(arg)
			say("350 restarting at " + arg)
		case "RETR":
			data := openData()
			if data == nil {
				say("425 no data")
				return
			}
			say("150 opening")
			_, _ = io.WriteString(data, body[offset:])
			offset = 0
			_ = data.Close()
			say("226 done")
		default:
			say("502 unsupported")
		}
	})
	return addr
}

func readFrom(t *testing.T, client *Client, offset int64) string {
	t.Helper()
	stream, err := client.OpenRead("/big.bin", offset)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(stream)
	if err != nil {
		t.Fatal(err)
	}
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}
	return string(got)
}

// RFC 959 4.1.3: REST is followed immediately by the command that starts the
// transfer, so the passive port is asked for before it.
func TestResumeSendsOffsetRightBeforeTransfer(t *testing.T) {
	client, err := Dial(context.Background(), Config{Address: resumeServer(t, "0123456789abcdef", true, false), User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if got := readFrom(t, client, 10); got != "abcdef" {
		t.Fatalf("resumed at 10 = %q, want %q", got, "abcdef")
	}
}

// A resume whose data connection fails must not leave its offset with the
// server, which would start the next download in the middle of the file.
func TestFailedResumeLeavesNoOffsetForNextDownload(t *testing.T) {
	dials := 0
	dialer := func(ctx context.Context, address string) (net.Conn, error) {
		if dials++; dials == 2 {
			return nil, errors.New("data port unreachable")
		}
		var d net.Dialer
		return d.DialContext(ctx, "tcp", address)
	}
	client, err := Dial(context.Background(), Config{Address: resumeServer(t, "0123456789abcdef", false, false), User: "u", Password: "p", TLS: TLSOff, Dialer: dialer})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.OpenRead("/big.bin", 10); err == nil {
		t.Fatal("resume succeeded without a data connection")
	}
	if got := readFrom(t, client, 0); got != "0123456789abcdef" {
		t.Fatalf("download after a failed resume = %q, want the whole file", got)
	}
}

func TestRefusedResumeLeavesSessionUsable(t *testing.T) {
	client, err := Dial(context.Background(), Config{Address: resumeServer(t, "0123456789abcdef", true, true), User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err := client.OpenRead("/big.bin", 10); err == nil || !strings.Contains(err.Error(), "resume") {
		t.Fatalf("error = %v, want the refused resume", err)
	}
	if got := readFrom(t, client, 0); got != "0123456789abcdef" {
		t.Fatalf("download after a refused resume = %q, want the whole file", got)
	}
}

func TestReadDirListTimezoneViaMDTM(t *testing.T) {
	now := time.Date(2026, time.December, 28, 0, 15, 0, 0, time.UTC)
	wantUTC := now.Add(-2 * time.Hour)
	serverZone := time.FixedZone("UTC+8", 8*3600)
	listLocal := wantUTC.In(serverZone)
	olderUTC := now.Add(-14 * time.Hour)
	olderLocal := olderUTC.In(serverZone)

	var mdtmCalls int
	var mdtmMu sync.Mutex
	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n UTF8\n EPSV\n SIZE\n MDTM\n211 End")
		case "MDTM":
			mdtmMu.Lock()
			mdtmCalls++
			mdtmMu.Unlock()
			switch arg {
			case "/recent.jpg":
				say("213 " + wantUTC.Format("20060102150405"))
			case "/older.jpg":
				say("213 " + olderUTC.Format("20060102150405"))
			default:
				say("550 not found")
			}
		case "LIST":
			sendScriptedListing(say, openData,
				"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" sub\r\n"+
					"-rw-r--r-- 1 ftp ftp 100 "+listLocal.Format("Jan 02 15:04")+" recent.jpg\r\n"+
					"-rw-r--r-- 1 ftp ftp 200 "+olderLocal.Format("Jan 02 15:04")+" older.jpg\r\n"+
					"-rw-r--r-- 1 ftp ftp 300 Feb 03 2024 archive.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.now = func() time.Time { return now }

	entries, err := client.ReadDir("/")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 4 {
		t.Fatalf("entries = %+v", entries)
	}
	if !entries[1].ModTime.Equal(wantUTC) {
		t.Fatalf("recent.jpg ModTime = %v, want %v", entries[1].ModTime, wantUTC)
	}
	if !entries[2].ModTime.Equal(olderUTC) {
		t.Fatalf("older.jpg ModTime = %v, want %v", entries[2].ModTime, olderUTC)
	}
	wantArchive := time.Date(2024, time.February, 2, 16, 0, 0, 0, time.UTC)
	if !entries[3].ModTime.Equal(wantArchive) {
		t.Fatalf("archive.txt ModTime = %v, want %v", entries[3].ModTime, wantArchive)
	}
	// Second listing reuses the cached offset without another MDTM probe.
	if _, err := client.ReadDir("/"); err != nil {
		t.Fatal(err)
	}
	mdtmMu.Lock()
	gotCalls := mdtmCalls
	mdtmMu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("MDTM calls = %d, want 1", gotCalls)
	}
}

func TestReadDirListTimezoneDOSAndUTC(t *testing.T) {
	// DOS LIST without MDTM falls back to client local timezone rather than UTC.
	addrDOS, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("502 not implemented")
		case "LIST":
			sendScriptedListing(say, openData,
				"12-28-26  06:03AM  419533 cam.jpg\r\n")
		default:
			say("502 unsupported")
		}
	})
	dosClient, err := Dial(context.Background(), Config{Address: addrDOS, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer dosClient.Close()
	dosEntries, err := dosClient.ReadDir("/")
	if err != nil || len(dosEntries) != 1 {
		t.Fatalf("dosEntries = %+v, %v", dosEntries, err)
	}
	if got := dosEntries[0].ModTime.Local().Format("2006/01/02 15:04"); got != "2026/12/28 06:03" {
		t.Fatalf("DOS LIST local time = %s, want 2026/12/28 06:03", got)
	}

	// DOS LIST with UTC MDTM keeps the server's exact offset (here UTC, offset 0).
	now := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Hour)
	addrDOSUTC, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "MDTM":
			say("213 " + now.Format("20060102150405"))
		case "LIST":
			sendScriptedListing(say, openData,
				now.Format("01-02-06  03:04PM")+"  100 utc.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	dosUTCClient, err := Dial(context.Background(), Config{Address: addrDOSUTC, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer dosUTCClient.Close()
	dosUTCEntries, err := dosUTCClient.ReadDir("/")
	if err != nil || len(dosUTCEntries) != 1 {
		t.Fatalf("dosUTCEntries = %+v, %v", dosUTCEntries, err)
	}
	if !dosUTCEntries[0].ModTime.Equal(now) {
		t.Fatalf("DOS UTC LIST ModTime = %v, want %v", dosUTCEntries[0].ModTime, now)
	}
}

func TestReadDirListOffsetDisablesUnsupportedMDTM(t *testing.T) {
	var mdtmCalls int
	var mdtmMu sync.Mutex
	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "MDTM":
			mdtmMu.Lock()
			mdtmCalls++
			mdtmMu.Unlock()
			say("502 MDTM disabled")
		case "LIST":
			sendScriptedListing(say, openData,
				"-rw-r--r-- 1 ftp ftp 10 Dec 28 06:03 a.txt\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for i := 0; i < 2; i++ {
		if _, err := client.ReadDir("/"); err != nil {
			t.Fatal(err)
		}
	}
	mdtmMu.Lock()
	gotCalls := mdtmCalls
	mdtmMu.Unlock()
	if gotCalls != 1 {
		t.Fatalf("MDTM calls = %d, want 1", gotCalls)
	}
}

func TestComputeListOffset(t *testing.T) {
	base := time.Date(2026, time.December, 27, 22, 3, 37, 0, time.UTC)
	cases := []struct {
		name     string
		listTime time.Time
		mdtm     time.Time
		want     time.Duration
		wantOK   bool
	}{
		{"utc+8", time.Date(2026, 12, 28, 6, 3, 0, 0, time.UTC), base, 8 * time.Hour, true},
		{"utc+0", time.Date(2026, 12, 27, 22, 3, 0, 0, time.UTC), base, 0, true},
		{"utc-5", time.Date(2026, 12, 27, 17, 3, 0, 0, time.UTC), base, -5 * time.Hour, true},
		{"utc+5:45", time.Date(2026, 12, 28, 3, 48, 0, 0, time.UTC), base, 5*time.Hour + 45*time.Minute, true},
		{"round-1m", time.Date(2026, 12, 28, 6, 4, 0, 0, time.UTC), base, 8 * time.Hour, true},
		{"skew-too-large", time.Date(2026, 12, 28, 6, 10, 0, 0, time.UTC), base, 0, false},
		{"out-of-range", time.Date(2026, 12, 28, 22, 3, 0, 0, time.UTC), base, 0, false},
	}
	for _, tc := range cases {
		got, ok := computeListOffset(tc.listTime, tc.mdtm)
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("%s: got (%v, %v), want (%v, %v)", tc.name, got, ok, tc.want, tc.wantOK)
		}
	}
}

func TestReadDirFolderOnlyProbesDirMDTM(t *testing.T) {
	now := time.Date(2026, time.December, 28, 0, 15, 0, 0, time.UTC)
	wantUTC := now.Add(-2 * time.Hour)
	listLocal := wantUTC.In(time.FixedZone("UTC+8", 8*3600))

	// Case 1: server supports MDTM on directories.
	var dirCalls int
	var mu sync.Mutex
	addrOK, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "MDTM":
			mu.Lock()
			dirCalls++
			mu.Unlock()
			say("213 " + wantUTC.Format("20060102150405"))
		case "LIST":
			sendScriptedListing(say, openData,
				"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" alpha\r\n"+
					"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" beta\r\n")
		default:
			say("502 unsupported")
		}
	})
	clientOK, err := Dial(context.Background(), Config{Address: addrOK, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer clientOK.Close()
	clientOK.now = func() time.Time { return now }

	entries, err := clientOK.ReadDir("/")
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if !entries[0].ModTime.Equal(wantUTC) || !entries[1].ModTime.Equal(wantUTC) {
		t.Fatalf("dir ModTimes = %v, %v; want %v", entries[0].ModTime, entries[1].ModTime, wantUTC)
	}
	if _, err := clientOK.ReadDir("/"); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotDirCalls := dirCalls
	mu.Unlock()
	if gotDirCalls != 1 {
		t.Fatalf("MDTM calls = %d, want 1", gotDirCalls)
	}

	// Case 2: server refuses MDTM on directories (550); skip repeat dir probes
	// but still probe a regular file once a later directory contains one.
	var mdtmArgs []string
	var argsMu sync.Mutex
	addrRefuse, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "MDTM":
			argsMu.Lock()
			mdtmArgs = append(mdtmArgs, arg)
			argsMu.Unlock()
			if arg == "/files/photo.jpg" {
				say("213 " + wantUTC.Format("20060102150405"))
			} else {
				say("550 not a plain file")
			}
		case "LIST":
			if arg == "/files" {
				sendScriptedListing(say, openData,
					"-rw-r--r-- 1 ftp ftp 100 "+listLocal.Format("Jan 02 15:04")+" photo.jpg\r\n")
			} else {
				sendScriptedListing(say, openData,
					"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" sub\r\n")
			}
		default:
			say("502 unsupported")
		}
	})
	clientRefuse, err := Dial(context.Background(), Config{Address: addrRefuse, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer clientRefuse.Close()
	clientRefuse.now = func() time.Time { return now }

	if _, err := clientRefuse.ReadDir("/"); err != nil {
		t.Fatal(err)
	}
	if _, err := clientRefuse.ReadDir("/other"); err != nil {
		t.Fatal(err)
	}
	fileEntries, err := clientRefuse.ReadDir("/files")
	if err != nil || len(fileEntries) != 1 || !fileEntries[0].ModTime.Equal(wantUTC) {
		t.Fatalf("fileEntries = %+v, %v, want %v", fileEntries, err, wantUTC)
	}
	argsMu.Lock()
	gotArgs := strings.Join(mdtmArgs, ",")
	argsMu.Unlock()
	if gotArgs != "/sub,/files/photo.jpg" {
		t.Fatalf("MDTM args = %q, want %q", gotArgs, "/sub,/files/photo.jpg")
	}
}

func TestStatDirectoryProbesMDTM(t *testing.T) {
	now := time.Date(2026, time.December, 28, 0, 15, 0, 0, time.UTC)
	wantUTC := now.Add(-2 * time.Hour)
	listLocal := wantUTC.In(time.FixedZone("UTC+8", 8*3600))

	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n SIZE\n211 End")
		case "SIZE":
			say("550 not a plain file")
		case "MDTM":
			if arg == "/sub" {
				say("213 " + wantUTC.Format("20060102150405"))
			} else {
				say("550 not found")
			}
		case "LIST":
			sendScriptedListing(say, openData,
				"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" sub\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.now = func() time.Time { return now }

	info, err := client.Stat("/sub")
	if err != nil {
		t.Fatal(err)
	}
	if !info.IsDir || !info.ModTime.Equal(wantUTC) {
		t.Fatalf("Stat(/sub) = %+v, want IsDir=true ModTime=%v", info, wantUTC)
	}
}

func TestReadDirListTimezoneNewYearRollover(t *testing.T) {
	now := time.Date(2026, time.December, 31, 18, 0, 0, 0, time.UTC)
	// Server in UTC+8 is already at 2027-01-01 02:00.
	newYearUTC := time.Date(2026, time.December, 31, 16, 0, 0, 0, time.UTC)
	prevEveUTC := time.Date(2026, time.December, 31, 15, 0, 0, 0, time.UTC)

	addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n MDTM\n211 End")
		case "MDTM":
			say("213 " + newYearUTC.Format("20060102150405"))
		case "LIST":
			sendScriptedListing(say, openData,
				"-rw-r--r-- 1 ftp ftp 100 Jan 01 00:00 newyear.jpg\r\n"+
					"-rw-r--r-- 1 ftp ftp 100 Dec 31 23:00 preveve.jpg\r\n")
		default:
			say("502 unsupported")
		}
	})
	client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	client.now = func() time.Time { return now }

	entries, err := client.ReadDir("/")
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v, %v", entries, err)
	}
	if !entries[0].ModTime.Equal(newYearUTC) {
		t.Fatalf("newyear.jpg ModTime = %v, want %v", entries[0].ModTime, newYearUTC)
	}
	if !entries[1].ModTime.Equal(prevEveUTC) {
		t.Fatalf("preveve.jpg ModTime = %v, want %v", entries[1].ModTime, prevEveUTC)
	}
}

func TestReadDirAndStatDelayedMDTMRetiresConnection(t *testing.T) {
	now := time.Date(2026, time.December, 28, 0, 15, 0, 0, time.UTC)
	wantUTC := now.Add(-2 * time.Hour)
	listLocal := wantUTC.In(time.FixedZone("UTC+8", 8*3600))

	cases := []struct {
		name string
		run  func(*Client) error
	}{
		{
			name: "ReadDir",
			run: func(c *Client) error {
				_, err := c.ReadDir("/")
				return err
			},
		},
		{
			name: "Stat-target",
			run: func(c *Client) error {
				_, err := c.Stat("/sub")
				return err
			},
		},
		{
			name: "Stat-child-check",
			run: func(c *Client) error {
				_, err := c.Stat("/slowchild")
				return err
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			released := make(chan struct{})
			addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
				switch cmd {
				case "FEAT":
					say("211-Features:\n MDTM\n SIZE\n211 End")
				case "SIZE":
					say("550 not a plain file")
				case "PWD":
					say("257 \"/\" is current")
				case "MDTM":
					switch arg {
					case "/sub/sub":
						say("550 not found")
					case "/slowchild/slowchild", "/sub", "/a.txt":
						time.Sleep(180 * time.Millisecond)
						say("213 " + wantUTC.Format("20060102150405"))
						close(released)
					default:
						say("550 not found")
					}
				case "LIST":
					switch arg {
					case "/sub":
						sendScriptedListing(say, openData,
							"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" sub\r\n")
					case "/slowchild":
						sendScriptedListing(say, openData,
							"drwxr-xr-x 2 ftp ftp 4096 "+listLocal.Format("Jan 02 15:04")+" slowchild\r\n")
					default:
						sendScriptedListing(say, openData,
							"-rw-r--r-- 1 ftp ftp 10 "+listLocal.Format("Jan 02 15:04")+" a.txt\r\n")
					}
				default:
					say("502 unsupported")
				}
			})
			client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff, Timeout: 80 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			client.now = func() time.Time { return now }

			if err := tc.run(client); err == nil {
				t.Fatal("expected timeout error from delayed MDTM reply")
			}
			if !client.Done() {
				t.Fatal("expected unsynchronized control connection to be closed after MDTM timeout")
			}
			// Wait until the server would have sent the late reply, then ensure the
			// retired client refuses follow-up commands instead of reading it.
			select {
			case <-released:
			case <-time.After(time.Second):
			}
			if _, err := client.Getwd(); !errors.Is(err, net.ErrClosed) {
				t.Fatalf("Getwd after MDTM timeout = %v, want net.ErrClosed", err)
			}
		})
	}
}

func TestStatAmbiguousSameNamedChildSkipsCalibration(t *testing.T) {
	now := time.Date(2026, time.December, 28, 0, 15, 0, 0, time.UTC)
	wantUTC := now.Add(-2 * time.Hour)
	parentUTC := wantUTC.Add(-3 * time.Hour)
	childLocal := wantUTC.In(time.FixedZone("UTC+8", 8*3600))

	cases := []struct {
		name      string
		sizeReply string
		listLine  string
	}{
		{
			name:      "same-named-dir-child",
			sizeReply: "550 not a plain file",
			listLine:  "drwxr-xr-x 2 ftp ftp 4096 " + childLocal.Format("Jan 02 15:04") + " adir\r\n",
		},
		{
			name:      "same-named-file-child-size-502",
			sizeReply: "502 SIZE unsupported",
			listLine:  "-rw-r--r-- 1 ftp ftp 12 " + childLocal.Format("Jan 02 15:04") + " adir\r\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			addr, _, _ := startScriptedFTPServer(t, func(cmd, arg string, say func(string), openData func() net.Conn) {
				switch cmd {
				case "FEAT":
					say("211-Features:\n MDTM\n SIZE\n211 End")
				case "SIZE":
					say(tc.sizeReply)
				case "MDTM":
					switch arg {
					case "/adir":
						say("213 " + parentUTC.Format("20060102150405"))
					case "/adir/adir", "/files/photo.jpg":
						say("213 " + wantUTC.Format("20060102150405"))
					default:
						say("550 not found")
					}
				case "LIST":
					if arg == "/adir" {
						sendScriptedListing(say, openData, tc.listLine)
					} else {
						sendScriptedListing(say, openData,
							"-rw-r--r-- 1 ftp ftp 100 "+childLocal.Format("Jan 02 15:04")+" photo.jpg\r\n")
					}
				default:
					say("502 unsupported")
				}
			})
			client, err := Dial(context.Background(), Config{Address: addr, User: "u", Password: "p", TLS: TLSOff})
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			client.now = func() time.Time { return now }

			if _, err := client.Stat("/adir"); err != nil {
				t.Fatal(err)
			}
			if client.listOffsetValid || client.listOffsetProbed {
				t.Fatalf("ambiguous Stat(/adir) cached offset: valid=%v probed=%v offset=%v",
					client.listOffsetValid, client.listOffsetProbed, client.listOffset)
			}

			entries, err := client.ReadDir("/files")
			if err != nil || len(entries) != 1 || !entries[0].ModTime.Equal(wantUTC) {
				t.Fatalf("ReadDir(/files) = %+v, %v, want ModTime=%v", entries, err, wantUTC)
			}
		})
	}
}

func TestFTPErrorDecodesGBKAndPrefixDoesNotSpoofClassification(t *testing.T) {
	gbkReply, err := charset.EncodeFilename(`550 找不到文件 "IMG_20251031_115331.jpg".`, "GBK")
	if err != nil {
		t.Fatalf("encode GBK: %v", err)
	}
	client := &Client{config: Config{Encoding: "GBK"}}
	fe := client.replyError("SIZE /IMG_20251031_115331.jpg", 550, gbkReply)
	if !strings.Contains(fe.Error(), `550 找不到文件 "IMG_20251031_115331.jpg".`) {
		t.Fatalf("decoded Error() = %q", fe.Error())
	}
	if !IsNotFoundError(fe) {
		t.Fatalf("expected IsNotFoundError(%q) = true", fe.Error())
	}

	// Display-only command prefix must never spoof permission or missing-file checks.
	spoof := client.replyError("LIST /permission denied/not found", 550, "550 Temporary failure")
	spoof.prefix = "LIST /permission denied/not found"
	if IsPermissionError(spoof) || IsNotFoundError(spoof) || IsExistError(spoof) {
		t.Fatalf("prefix spoofed classification for %q", spoof.Error())
	}
}

func TestFTPErrorQuotedAndUnquotedFilenameDoesNotSpoofClassification(t *testing.T) {
	cases := []struct {
		name           string
		code           int
		target         string
		text           string
		wantPermission bool
		wantNotFound   bool
		wantExist      bool
	}{
		{
			name:         "quoted permission word in missing reply",
			code:         550,
			target:       "/只读说明.txt",
			text:         `550 找不到文件 "只读说明.txt".`,
			wantNotFound: true,
		},
		{
			name:   "quoted missing word in ambiguous reply",
			code:   550,
			target: "/不存在说明.txt",
			text:   `550 无法打开 "不存在说明.txt".`,
		},
		{
			name:   "single-quoted missing phrase in ambiguous reply",
			code:   550,
			target: "/未找到文件说明.txt",
			text:   `550 无法打开 '未找到文件说明.txt'.`,
		},
		{
			name:   "unclosed single-quoted filename in ambiguous reply",
			code:   550,
			target: "/not found.txt",
			text:   `550 Failed to open 'not found.txt`,
		},
		{
			name:   "unclosed double-quoted filename in ambiguous reply",
			code:   550,
			target: "/not found.txt",
			text:   `550 Failed to open "not found.txt`,
		},
		{
			name:         "contraction and single-quoted permission word",
			code:         550,
			target:       "/read only.txt",
			text:         `550 Can't find 'read only.txt'.`,
			wantNotFound: true,
		},
		{
			name:         "Chinese missing reason with a single-quoted filename",
			code:         550,
			target:       "/只读说明.txt",
			text:         `550 未找到文件 '只读说明.txt'.`,
			wantNotFound: true,
		},
		{
			name:   "quoted nothing to in ambiguous reply",
			code:   550,
			target: "/nothing to.txt",
			text:   `550 无法打开 "nothing to.txt".`,
		},
		{
			name:   "quoted already exists in ambiguous reply",
			code:   550,
			target: "/already exists.txt",
			text:   `550 无法打开 "already exists.txt".`,
		},
		{
			name:         "doubled quotes inside quoted filename",
			code:         550,
			target:       `/a"拒绝访问".txt`,
			text:         `550 找不到文件 "a""拒绝访问"".txt".`,
			wantNotFound: true,
		},
		{
			name:   "replaced quote span does not merge adjacent runes",
			code:   550,
			target: "/file.txt",
			text:   `550 拒"x"绝访问 "file.txt"`,
		},
		{
			name:           "unclosed quote fails closed",
			code:           550,
			target:         "/file.txt",
			text:           `550 拒绝访问 "file.txt`,
			wantPermission: true,
		},
		{
			name:         "proftpd unquoted permission word in missing reply",
			code:         550,
			target:       "/只读说明.txt",
			text:         `550 /只读说明.txt: No such file or directory`,
			wantNotFound: true,
		},
		{
			name:         "proftpd unquoted basename prefix",
			code:         550,
			target:       "/dir/只读说明.txt",
			text:         `550 只读说明.txt: No such file or directory`,
			wantNotFound: true,
		},
		{
			name:         "proftpd unquoted chroot prefix",
			code:         550,
			target:       "/dir/只读说明.txt",
			text:         `550 /chroot/dir/只读说明.txt: No such file or directory`,
			wantNotFound: true,
		},
		{
			name:         "unquoted target containing colon",
			code:         550,
			target:       "/a: b/只读说明.txt",
			text:         `550 /a: b/只读说明.txt: No such file or directory`,
			wantNotFound: true,
		},
		{
			name:   "unquoted missing word in ambiguous reply",
			code:   550,
			target: "/不存在说明.txt",
			text:   `550 /不存在说明.txt: 无法打开`,
		},
		{
			name:           "permission wins over missing phrase after target",
			code:           550,
			target:         "/file.txt",
			text:           `550 /file.txt: 拒绝访问: 找不到文件`,
			wantPermission: true,
		},
		{
			name:           "real reason not stripped when target equals reason",
			code:           550,
			target:         "/Permission denied",
			text:           `550 Permission denied`,
			wantPermission: true,
		},
		{
			name:           "permission wins over real reason delimiter and echoed path",
			code:           550,
			target:         "/file.txt",
			text:           `550 拒绝访问: /file.txt: 找不到文件`,
			wantPermission: true,
		},
		{
			name:      "550 file exists classifies as exist",
			code:      550,
			target:    "/already-archived",
			text:      `550 /already-archived: File exists`,
			wantExist: true,
		},
		{
			name:   "550 quota error on already-named target does not classify as exist",
			code:   550,
			target: "/already-archived",
			text:   `550 /already-archived: Disk quota exceeded`,
		},
		{
			name:   "552 quota code never classifies as exist",
			code:   552,
			target: "/already-archived",
			text:   `552 /already-archived: Exceeded storage allocation (already exists)`,
		},
		{
			name:           "permission beats exists phrase",
			code:           550,
			target:         "/file.txt",
			text:           `550 Permission denied: file already exists`,
			wantPermission: true,
		},
		{
			name:         "553 missing file reply classifies as not found",
			code:         553,
			target:       "/missing.txt",
			text:         `553 Can't open that file: No such file or directory`,
			wantNotFound: true,
		},
		{
			name:   "550 no such host reply does not classify as not found",
			code:   550,
			target: "/file.txt",
			text:   `550 lookup example.invalid: no such host`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fe := &ftpError{code: tc.code, target: tc.target, text: tc.text}
			reason, _ := ftpErrorReason(fe)
			if got := IsPermissionError(fe); got != tc.wantPermission {
				t.Errorf("IsPermissionError = %v, want %v (reason=%q)", got, tc.wantPermission, reason)
			}
			if got := IsNotFoundError(fe); got != tc.wantNotFound {
				t.Errorf("IsNotFoundError = %v, want %v (reason=%q)", got, tc.wantNotFound, reason)
			}
			if got := IsExistError(fe); got != tc.wantExist {
				t.Errorf("IsExistError = %v, want %v (reason=%q)", got, tc.wantExist, reason)
			}
		})
	}

	// Non-FTP transport/DNS errors must never be classified as FTP replies.
	for _, err := range []error{
		errors.New("dial tcp: lookup example.invalid: no such host"),
		errors.New("connectex: permission denied"),
		errors.New("file already exists"),
	} {
		if IsPermissionError(err) || IsNotFoundError(err) || IsExistError(err) {
			t.Errorf("non-FTP error %q misclassified as FTP reply", err)
		}
	}
}

func TestStatGBKChineseAndUnquotedProFTPD(t *testing.T) {
	t.Run("GBK missing file allows Stat to return ErrNotExist", func(t *testing.T) {
		rawReply, err := charset.EncodeFilename(`550 找不到文件 "IMG_20251031_115331.jpg".`, "GBK")
		if err != nil {
			t.Fatal(err)
		}
		client := dialScriptedFTP(t, Config{TLS: TLSOff, Encoding: "GBK"}, func(cmd, arg string, say func(string), _ func() net.Conn) {
			switch cmd {
			case "FEAT":
				say("211-Features:\n SIZE\n EPSV\n211 End")
			case "EPSV":
				say("229 Entering Extended Passive Mode (|||0|)")
			case "SIZE", "LIST":
				say(rawReply)
			}
		})
		if _, err := client.Stat("/IMG_20251031_115331.jpg"); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("Stat GBK missing = %v, want os.ErrNotExist", err)
		}
	})

	t.Run("GBK permission refusal stays non-NotExist", func(t *testing.T) {
		rawReply, err := charset.EncodeFilename(`550 拒绝访问 "secret.jpg".`, "GBK")
		if err != nil {
			t.Fatal(err)
		}
		client := dialScriptedFTP(t, Config{TLS: TLSOff, Encoding: "GBK"}, func(cmd, arg string, say func(string), _ func() net.Conn) {
			switch cmd {
			case "FEAT":
				say("211-Features:\n SIZE\n EPSV\n211 End")
			case "EPSV":
				say("229 Entering Extended Passive Mode (|||0|)")
			case "SIZE", "LIST":
				say(rawReply)
			}
		})
		_, err = client.Stat("/secret.jpg")
		if err == nil || errors.Is(err, os.ErrNotExist) || !IsPermissionError(err) {
			t.Fatalf("Stat GBK denied = %v, want permission error", err)
		}
		if !strings.Contains(err.Error(), "拒绝访问") {
			t.Fatalf("Stat GBK denied error not decoded: %q", err.Error())
		}
	})

	for _, withMLST := range []bool{false, true} {
		name := "proftpd unquoted SIZE+LIST"
		feat := "211-Features:\n SIZE\n EPSV\n211 End"
		if withMLST {
			name = "proftpd unquoted MLST"
			feat = "211-Features:\n MLST type*;size*;\n SIZE\n EPSV\n211 End"
		}
		t.Run(name, func(t *testing.T) {
			rawReply, err := charset.EncodeFilename("550 /只读说明.txt: No such file or directory", "GBK")
			if err != nil {
				t.Fatal(err)
			}
			rawTarget, err := charset.EncodeFilename("/只读说明.txt", "GBK")
			if err != nil {
				t.Fatal(err)
			}
			client := dialScriptedFTP(t, Config{TLS: TLSOff, Encoding: "GBK"}, func(cmd, arg string, say func(string), _ func() net.Conn) {
				switch cmd {
				case "FEAT":
					say(feat)
				case "EPSV":
					say("229 Entering Extended Passive Mode (|||0|)")
				case "MLST", "SIZE", "LIST":
					say(rawReply)
				}
			})
			if _, err := client.Stat(rawTarget); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("Stat(%q) = %v, want os.ErrNotExist", rawTarget, err)
			}
		})
	}
}

func TestMKDQuotaErrorDoesNotClassifyAsExist(t *testing.T) {
	for _, tc := range []struct {
		name      string
		reply     string
		wantExist bool
	}{
		{"550 quota on already-named dir", "550 /already-archived: Disk quota exceeded", false},
		{"552 quota with already exists wording", "552 /already-archived: Exceeded storage allocation (already exists)", false},
		{"550 actual exists", "550 /already-archived: File exists", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := dialScriptedFTP(t, Config{TLS: TLSOff}, func(cmd, arg string, say func(string), _ func() net.Conn) {
				switch cmd {
				case "FEAT":
					say("211-Features:\n211 End")
				case "MKD":
					say(tc.reply)
				}
			})
			err := client.Mkdir("/already-archived")
			if err == nil {
				t.Fatal("Mkdir unexpectedly succeeded")
			}
			if got := IsExistError(err); got != tc.wantExist {
				t.Fatalf("IsExistError(%v) = %v, want %v", err, got, tc.wantExist)
			}
		})
	}
}

func TestExpectLockedAndFinishLockedRetainTarget(t *testing.T) {
	rawReadOnly, err := charset.EncodeFilename("/只读说明.txt", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	rawChmodReply, err := charset.EncodeFilename("550 /只读说明.txt: No such file or directory", "GBK")
	if err != nil {
		t.Fatal(err)
	}
	client := dialScriptedFTP(t, Config{TLS: TLSOff, Encoding: "GBK"}, func(cmd, arg string, say func(string), openData func() net.Conn) {
		switch cmd {
		case "FEAT":
			say("211-Features:\n211 End")
		case "RNFR":
			say("350 File or directory exists, ready for destination name")
		case "RNTO":
			say("550 /already-archived: Disk quota exceeded")
		case "SITE":
			say(rawChmodReply)
		case "STOR":
			data := openData()
			if data == nil {
				say("425 Can't open data connection")
				return
			}
			say("150 Ok to send data.")
			_, _ = io.Copy(io.Discard, data)
			_ = data.Close()
			say("550 /already-archived: Disk quota exceeded")
		}
	})

	if err := client.Rename("/src", "/already-archived"); err == nil || IsExistError(err) || IsPermissionError(err) {
		t.Fatalf("Rename quota error = %v, want unclassified refusal", err)
	}
	if err := client.Chmod(rawReadOnly, 0o644); err == nil || !IsNotFoundError(err) || IsPermissionError(err) {
		t.Fatalf("Chmod missing error = %v, want not-found without permission", err)
	}
	stream, err := client.OpenWrite("/already-archived", false)
	if err != nil {
		t.Fatalf("OpenWrite: %v", err)
	}
	if _, err := stream.Write([]byte("hi")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if err := stream.Close(); err == nil || IsExistError(err) || IsPermissionError(err) {
		t.Fatalf("STOR finish quota error = %v, want unclassified refusal", err)
	}
}

func dialScriptedFTP(t *testing.T, cfg Config, handle func(cmd, arg string, say func(string), openData func() net.Conn)) *Client {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var dataListener net.Listener
		defer func() {
			if dataListener != nil {
				_ = dataListener.Close()
			}
		}()
		say := func(line string) { _, _ = io.WriteString(conn, line+"\r\n") }
		openData := func() net.Conn {
			if dataListener == nil {
				return nil
			}
			c, err := dataListener.Accept()
			if err != nil {
				return nil
			}
			return c
		}
		say("220 scripted")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			line := scanner.Text()
			cmd, arg, _ := strings.Cut(line, " ")
			cmd = strings.ToUpper(cmd)
			switch cmd {
			case "USER":
				say("331 password")
			case "PASS":
				say("230 ok")
			case "TYPE":
				say("200 ok")
			case "PWD":
				say(`257 "/"`)
			case "OPTS":
				say("200 ok")
			case "QUIT":
				say("221 bye")
				return
			case "PASV":
				if dataListener != nil {
					_ = dataListener.Close()
				}
				var err error
				dataListener, err = net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					say("425 Can't open data connection")
					continue
				}
				port := dataListener.Addr().(*net.TCPAddr).Port
				say(fmt.Sprintf("227 Entering Passive Mode (127,0,0,1,%d,%d)", port>>8, port&0xff))
			case "EPSV":
				if dataListener != nil {
					_ = dataListener.Close()
				}
				var err error
				dataListener, err = net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					say("425 Can't open data connection")
					continue
				}
				port := dataListener.Addr().(*net.TCPAddr).Port
				say(fmt.Sprintf("229 Entering Extended Passive Mode (|||%d|)", port))
			default:
				handle(cmd, arg, say, openData)
			}
		}
	}()
	cfg.Address = listener.Addr().String()
	client, err := Dial(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}
