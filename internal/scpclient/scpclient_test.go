package scpclient

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeChannel is a command whose far end is a script running in the test.
type fakeChannel struct {
	toClient   *io.PipeWriter // what the peer sends
	fromClient *io.PipeReader // what the client sent
	clientIn   *io.PipeReader
	clientOut  *io.PipeWriter
	stderr     string
	waitErr    error
	closed     chan struct{}
}

func (c *fakeChannel) Read(p []byte) (int, error)  { return c.clientIn.Read(p) }
func (c *fakeChannel) Write(p []byte) (int, error) { return c.clientOut.Write(p) }
func (c *fakeChannel) CloseWrite() error           { return c.clientOut.Close() }
func (c *fakeChannel) Wait() error                 { return c.waitErr }
func (c *fakeChannel) Stderr() string              { return c.stderr }
func (c *fakeChannel) Close() error {
	select {
	case <-c.closed:
	default:
		close(c.closed)
	}
	c.clientOut.CloseWithError(io.ErrClosedPipe)
	c.clientIn.CloseWithError(io.ErrClosedPipe)
	return nil
}

// peer is the script's side of a fakeChannel.
type scriptPeer struct {
	out *io.PipeWriter
	in  *bufio.Reader
	ch  *fakeChannel
}

func (p *scriptPeer) send(text string) { io.WriteString(p.out, text) }
func (p *scriptPeer) ack() byte {
	b, err := p.in.ReadByte()
	if err != nil {
		return 0xff
	}
	return b
}
func (p *scriptPeer) line() string {
	text, _ := p.in.ReadString('\n')
	return strings.TrimSuffix(text, "\n")
}
func (p *scriptPeer) end() { p.out.Close() }

// newClient returns a client whose commands are answered by script. The
// command line the client started is reported on commands.
func newClient(script func(command string, p *scriptPeer)) (*Client, *[]string) {
	var commands []string
	return New(func(command string) (Channel, error) {
		commands = append(commands, command)
		toClientR, toClientW := io.Pipe()
		fromClientR, fromClientW := io.Pipe()
		ch := &fakeChannel{toClient: toClientW, fromClient: fromClientR, clientIn: toClientR, clientOut: fromClientW, closed: make(chan struct{})}
		peer := &scriptPeer{out: toClientW, in: bufio.NewReader(fromClientR), ch: ch}
		go func() {
			script(command, peer)
		}()
		return ch, nil
	}), &commands
}

type memHandler struct {
	dirs  []string
	files map[string]string
	times map[string]time.Time
	modes map[string]fs.FileMode
	order []string
}

type memFile struct {
	h    *memHandler
	name string
	buf  bytes.Buffer
}

func (f *memFile) Write(p []byte) (int, error) { return f.buf.Write(p) }
func (f *memFile) Commit() error {
	f.h.files[f.name] = f.buf.String()
	return nil
}
func (f *memFile) Abort() {}

func newMem() *memHandler {
	return &memHandler{files: map[string]string{}, times: map[string]time.Time{}, modes: map[string]fs.FileMode{}}
}
func (h *memHandler) Dir(rel string, mode fs.FileMode, mtime time.Time) error {
	h.dirs = append(h.dirs, rel)
	h.order = append(h.order, "D:"+rel)
	h.modes[rel] = mode
	return nil
}
func (h *memHandler) File(rel string, mode fs.FileMode, mtime time.Time, size int64) (FileWriter, error) {
	h.order = append(h.order, "F:"+rel)
	h.times[rel], h.modes[rel] = mtime, mode
	return &memFile{h: h, name: rel}, nil
}

func TestDownloadTree(t *testing.T) {
	client, commands := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.ack() // ready
		p.send("T1700000000 0 1700000001 0\n")
		p.ack()
		p.send("D0755 0 root\n")
		p.ack()
		p.send("T1700000100 0 1700000100 0\n")
		p.ack()
		p.send("C0644 5 a.txt\n")
		p.ack()
		p.send("hello\x00")
		p.ack()
		p.send("D0700 0 sub dir\n")
		p.ack()
		p.send("C0600 3 b\n")
		p.ack()
		p.send("xyz\x00")
		p.ack()
		p.send("E\n")
		p.ack()
		p.send("E\n")
		p.ack()
	})
	handler := newMem()
	stats, err := client.Download("/srv/it's here", true, handler)
	if err != nil {
		t.Fatal(err)
	}
	if want := `scp -f -r -p -- '/srv/it'\''s here'`; (*commands)[0] != want {
		t.Fatalf("command = %q, want %q", (*commands)[0], want)
	}
	if stats.Files != 2 || stats.Bytes != 8 {
		t.Fatalf("stats = %+v", stats)
	}
	if handler.files["a.txt"] != "hello" || handler.files["sub dir/b"] != "xyz" {
		t.Fatalf("files = %v order = %v", handler.files, handler.order)
	}
	if handler.dirs[0] != "." || handler.dirs[1] != "sub dir" {
		t.Fatalf("dirs = %v, want the root as \".\" and its children by their path from it", handler.dirs)
	}
	if got := handler.times["a.txt"]; got.Unix() != 1700000100 {
		t.Fatalf("mtime = %v", got)
	}
}

func TestDownloadSingleFile(t *testing.T) {
	client, _ := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.ack()
		p.send("C0640 4 whatever\n")
		p.ack()
		p.send("data\x00")
		p.ack()
	})
	handler := newMem()
	if _, err := client.Download("/etc/motd", false, handler); err != nil {
		t.Fatal(err)
	}
	if handler.files["."] != "data" {
		t.Fatalf("files = %v", handler.files)
	}
}

// A malicious server must not be able to name anything but a plain file.
func TestDownloadRefusesUnsafeNames(t *testing.T) {
	for _, name := range []string{"../x", "a/b", "..", ".", "/etc/passwd", "x/../../y"} {
		t.Run(name, func(t *testing.T) {
			client, _ := newClient(func(_ string, p *scriptPeer) {
				defer p.end()
				p.ack()
				p.send("D0755 0 root\n")
				p.ack()
				p.send("C0644 1 " + name + "\n")
				p.ack()
			})
			handler := newMem()
			_, err := client.Download("/srv", true, handler)
			if !errors.Is(err, ErrUnsafeName) {
				t.Fatalf("err = %v, want unsafe name", err)
			}
			if len(handler.files) != 0 {
				t.Fatalf("a file was created: %v", handler.files)
			}
		})
	}
	// The same names as directories.
	client, _ := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.ack()
		p.send("D0755 0 ..\n")
		p.ack()
	})
	if _, err := client.Download("/srv", true, newMem()); !errors.Is(err, ErrUnsafeName) {
		t.Fatalf("directory: err = %v", err)
	}
}

func TestDownloadRefusesBadSizes(t *testing.T) {
	cases := map[string]struct {
		message string
		want    error
	}{
		"huge":       {"C0644 4611686018427387904 f\n", ErrTooLarge},
		"overflow":   {"C0644 99999999999999999999 f\n", ErrProtocol},
		"negative":   {"C0644 -1 f\n", ErrProtocol},
		"over limit": {"C0644 2000000 f\n", ErrTooLarge},
		"bad mode":   {"C0888 1 f\n", ErrProtocol},
		"no name":    {"C0644 1\n", ErrProtocol},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			client, _ := newClient(func(_ string, p *scriptPeer) {
				defer p.end()
				p.ack()
				p.send(tc.message)
				p.ack()
			})
			client.SetLimits(Limits{MaxFileSize: 1 << 20})
			handler := newMem()
			if _, err := client.Download("/f", false, handler); !errors.Is(err, tc.want) {
				t.Fatalf("err = %v, want %v", err, tc.want)
			}
			if len(handler.order) != 0 {
				t.Fatalf("the handler was reached: %v", handler.order)
			}
		})
	}
}

func TestDownloadDetectsWrongLength(t *testing.T) {
	t.Run("truncated", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("C0644 10 f\n")
			p.ack()
			p.send("four")
		})
		if _, err := client.Download("/f", false, newMem()); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("longer than announced", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("C0644 3 f\n")
			p.ack()
			p.send("abcdef\x00")
			p.ack()
		})
		handler := newMem()
		_, err := client.Download("/f", false, handler)
		if err == nil || handler.files["."] == "abcdef" {
			t.Fatalf("err = %v files = %v", err, handler.files)
		}
	})
	t.Run("no final status", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("C0644 3 f\n")
			p.ack()
			p.send("abc")
		})
		if _, err := client.Download("/f", false, newMem()); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("truncated directory", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("D0755 0 d\n")
			p.ack()
		})
		if _, err := client.Download("/d", true, newMem()); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestDownloadRefusesMoreThanRequested(t *testing.T) {
	t.Run("second file", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("C0644 1 a\n")
			p.ack()
			p.send("x\x00")
			p.ack()
			p.send("C0644 1 b\n")
			p.ack()
			p.send("y\x00")
			p.ack()
		})
		handler := newMem()
		if _, err := client.Download("/a", false, handler); !errors.Is(err, ErrProtocol) {
			t.Fatalf("err = %v", err)
		}
		if _, second := handler.files["b"]; second {
			t.Fatal("the unrequested file was written")
		}
	})
	t.Run("directory for a file", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("D0755 0 d\n")
			p.ack()
		})
		if _, err := client.Download("/d", false, newMem()); !errors.Is(err, ErrProtocol) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("E without D", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("E\n")
			p.ack()
		})
		if _, err := client.Download("/d", true, newMem()); !errors.Is(err, ErrProtocol) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("too many entries", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			p.send("D0755 0 d\n")
			p.ack()
			for index := 0; index < 5; index++ {
				p.send(fmt.Sprintf("C0644 0 f%d\n", index))
				p.ack()
				p.send("\x00")
				p.ack()
			}
		})
		client.SetLimits(Limits{MaxEntries: 3})
		if _, err := client.Download("/d", true, newMem()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("too deep", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.ack()
			for index := 0; index < 10; index++ {
				p.send("D0755 0 d\n")
				p.ack()
			}
		})
		client.SetLimits(Limits{MaxDepth: 4})
		if _, err := client.Download("/d", true, newMem()); !errors.Is(err, ErrTooLarge) {
			t.Fatalf("err = %v", err)
		}
	})
}

func TestDownloadReportsRemoteMessages(t *testing.T) {
	client, _ := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.ack()
		p.send("\x01scp: /nope: No such file or directory\x1b[31m\n")
	})
	_, err := client.Download("/nope", false, newMem())
	var remote *RemoteError
	if !errors.As(err, &remote) || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
	if strings.ContainsRune(remote.Message, 0x1b) {
		t.Fatalf("control character reached the message: %q", remote.Message)
	}
}

func TestDownloadStopsWhenHandlerFails(t *testing.T) {
	client, _ := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.ack()
		p.send("C0644 1 a\n")
		p.ack()
	})
	boom := errors.New("disk full")
	_, err := client.Download("/a", false, failingHandler{boom})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

type failingHandler struct{ err error }

func (h failingHandler) Dir(string, fs.FileMode, time.Time) error { return h.err }
func (h failingHandler) File(string, fs.FileMode, time.Time, int64) (FileWriter, error) {
	return nil, h.err
}

// runSink plays a well-behaved `scp -t`: it acknowledges every message and file.
func runSink(p *scriptPeer, received *[]string, data *string) {
	defer p.end()
	p.out.Write([]byte{0}) // ready
	for {
		text, err := p.in.ReadString('\n')
		if err != nil {
			return
		}
		text = strings.TrimSuffix(text, "\n")
		if received != nil {
			*received = append(*received, text)
		}
		if strings.HasPrefix(text, "C") {
			var size int
			fmt.Sscanf(text[6:], "%d", &size)
			p.out.Write([]byte{0})
			buf := make([]byte, size+1)
			if _, err := io.ReadFull(p.in, buf); err != nil {
				return
			}
			if data != nil {
				*data += string(buf[:size])
			}
		}
		p.out.Write([]byte{0})
	}
}

func TestUpload(t *testing.T) {
	var received []string
	var data string
	client, commands := newClient(func(_ string, p *scriptPeer) { runSink(p, &received, &data) })
	mtime := time.Unix(1700000000, 0)
	err := client.Upload("/srv/in", true, func(s *Sender) error {
		if err := s.EnterDir("tree", 0o755, mtime); err != nil {
			return err
		}
		if err := s.File("a b.txt", 0o640, mtime, 5, strings.NewReader("hello")); err != nil {
			return err
		}
		return nil // the open directory is closed for us
	})
	if err != nil {
		t.Fatal(err)
	}
	if (*commands)[0] != "scp -t -r -p -- '/srv/in'" {
		t.Fatalf("command = %q", (*commands)[0])
	}
	want := []string{"T1700000000 0 1700000000 0", "D0755 0 tree", "T1700000000 0 1700000000 0", "C0640 5 a b.txt", "E"}
	if strings.Join(received, "|") != strings.Join(want, "|") || data != "hello" {
		t.Fatalf("received %q data %q", received, data)
	}
}

// A source with synthetic mode bits must not make the sink change the
// destination's permissions, so the upload runs without -p.
func TestUploadWithoutAttributesLeavesModesToTheSink(t *testing.T) {
	client, commands := newClient(func(_ string, p *scriptPeer) { runSink(p, nil, nil) })
	err := client.UploadWithoutAttributes("/srv/in", true, func(s *Sender) error {
		return s.File("a.txt", 0o666, time.Time{}, 5, strings.NewReader("hello"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if (*commands)[0] != "scp -t -r -- '/srv/in'" {
		t.Fatalf("command = %q", (*commands)[0])
	}
}

func TestUploadRefusesUnsafeNamesAndShortSources(t *testing.T) {
	ready := func(_ string, p *scriptPeer) { runSink(p, nil, nil) }
	client, _ := newClient(ready)
	err := client.Upload("/d", false, func(s *Sender) error {
		return s.File("../escape", 0o644, time.Time{}, 1, strings.NewReader("x"))
	})
	if !errors.Is(err, ErrUnsafeName) {
		t.Fatalf("err = %v", err)
	}
	client, _ = newClient(ready)
	err = client.Upload("/d", false, func(s *Sender) error {
		return s.File("f", 0o644, time.Time{}, 10, strings.NewReader("short"))
	})
	if !errors.Is(err, ErrSourceChanged) {
		t.Fatalf("err = %v", err)
	}
}

func TestUploadReportsSinkRefusal(t *testing.T) {
	client, _ := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.out.Write([]byte{0})
		p.line()
		p.out.Write([]byte("\x01scp: /d/f: Permission denied\n"))
	})
	err := client.Upload("/d", false, func(s *Sender) error {
		return s.File("f", 0o644, time.Time{}, 1, strings.NewReader("x"))
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("err = %v", err)
	}
}

func TestQuote(t *testing.T) {
	cases := map[string]string{
		"/plain":      `'/plain'`,
		"a b":         `'a b'`,
		"it's":        `'it'\''s'`,
		"$(rm -rf /)": `'$(rm -rf /)'`,
		"-rf":         `'-rf'`,
		"`x`;y":       "'`x`;y'",
	}
	for in, want := range cases {
		got, err := Quote(in)
		if err != nil || got != want {
			t.Errorf("Quote(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "a\nb", "a\x00b", "a\rb"} {
		if _, err := Quote(bad); err == nil {
			t.Errorf("Quote(%q) accepted", bad)
		}
	}
	if _, err := Command("rm -- {}", "a\nb"); err == nil {
		t.Error("Command accepted a newline")
	}
}

func TestParseListing(t *testing.T) {
	now := time.Date(2026, 10, 20, 12, 0, 0, 0, time.UTC)
	gnu := `total 12
drwxr-xr-x 2 1000 1000 4096 1700000000 sub dir
-rw-r--r-- 1 0 0 1234 1700000001 file with  spaces.txt
lrwxrwxrwx 1 0 0 4 1700000002 link -> target dir
-rwsr-xr-x 1 0 0 10 1700000003 su
crw-rw-rw- 1 0 0 1, 3 1700000004 null
-rw-r--r-- 1 0 0 1 1700000005 ..
-rw-r--r-- 1 0 0 1 1700000005 a/b
garbage
`
	items, err := ParseListing([]byte(gnu), now)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, item := range items {
		names = append(names, item.Name)
	}
	if got := strings.Join(names, "|"); got != "sub dir|file with  spaces.txt|link|su|null" {
		t.Fatalf("names = %q", got)
	}
	if !items[0].Mode.IsDir() || items[1].Size != 1234 || items[2].LinkTarget != "target dir" || items[2].Mode&os.ModeSymlink == 0 {
		t.Fatalf("items = %+v", items)
	}
	if items[3].Mode&os.ModeSetuid == 0 || items[0].UID != 1000 {
		t.Fatalf("items = %+v", items)
	}
	busybox := "-rw-r--r--    1 0        0              123 Oct  3 08:15 recent\n-rw-r--r--    1 0        0              123 Dec 25  2019 old\n-rw-r--r-- 1 0 0 5 Dec 30 10:00 future-month\n"
	items, _ = ParseListing([]byte(busybox), now)
	if len(items) != 3 || items[0].ModTime.Month() != 10 || items[1].ModTime.Year() != 2019 || items[2].ModTime.Year() != 2025 {
		t.Fatalf("items = %+v", items)
	}
}

// The command runs under a real sh and ls: what `ls` prints for a symbolic link
// is what is being tested.
func TestListFollowsLinkedDirectory(t *testing.T) {
	for _, program := range []string{"sh", "ls"} {
		if _, err := exec.LookPath(program); err != nil {
			t.Skipf("%s is not installed", program)
		}
	}
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "real dir", "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "real dir", "file.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	for link, target := range map[string]string{
		filepath.Join(root, "link"):              "real dir",
		filepath.Join(root, "real dir", "child"): "sub",
	} {
		if err := os.Symlink(target, link); err != nil {
			t.Skipf("symbolic links are not available: %v", err)
		}
	}
	client, _ := newClient(func(command string, p *scriptPeer) {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command("sh", "-c", command)
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		p.ch.waitErr = cmd.Run()
		p.ch.stderr = stderr.String()
		p.send(stdout.String())
		p.end()
	})
	slashed := filepath.ToSlash(root)
	for _, directory := range []string{slashed + "/real dir", slashed + "/link", slashed + "/link/"} {
		items, err := client.List(directory)
		if err != nil {
			t.Fatalf("List(%q): %v", directory, err)
		}
		found := map[string]Item{}
		for _, item := range items {
			found[item.Name] = item
		}
		if len(found) != 3 || !found["sub"].Mode.IsDir() || found["file.txt"].Size != 5 {
			t.Fatalf("List(%q) = %+v, want sub, file.txt and child", directory, items)
		}
		// Only the listed folder is resolved, not the links inside it.
		if child := found["child"]; child.Mode&os.ModeSymlink == 0 || child.LinkTarget != "sub" {
			t.Fatalf("List(%q): child = %+v, want a link to sub", directory, child)
		}
	}
}

type exitStatus int

func (status exitStatus) Error() string   { return fmt.Sprintf("exit status %d", int(status)) }
func (status exitStatus) ExitStatus() int { return int(status) }

// `ls` exits non-zero when one entry could not be read, and the fallback for an
// `ls` without --time-style then lists the folder a second time.
func TestListKeepsWhatLsCouldRead(t *testing.T) {
	const (
		epoch  = "total 8\nd????????? ? ? ? ? ? gvfs\n-rw-r--r-- 1 0 0 5 1700000042 a\ndrwxr-xr-x 2 0 0 4096 1700000000 b\n"
		plain  = "total 8\nd????????? ? ? ? ? ? gvfs\n-rw-r--r-- 1 0 0 5 Nov 14 2023 a\ndrwxr-xr-x 2 0 0 4096 Nov 14 2023 b\n"
		denied = "ls: cannot access '/run/user/1000/gvfs': Permission denied"
	)
	for _, tc := range []struct {
		name, out, stderr string
		wait              error
		want              string
		wantErr           error
	}{
		{"one entry denied", epoch + plain, denied, exitStatus(1), "a b", nil},
		{"an entry vanished during the first ls", epoch + plain, "", nil, "a b", nil},
		{"folder denied", "total 0\n", "ls: cannot open directory '/root/': Permission denied", exitStatus(2), "", os.ErrPermission},
		{"folder missing", "", "ls: cannot access '/x/': No such file or directory", exitStatus(2), "", os.ErrNotExist},
		{"reading the folder failed", epoch + plain, "ls: reading directory '/x/': Input/output error", exitStatus(2), "", errAny},
		{"ls killed", epoch + plain, "Killed", exitStatus(137), "", errAny},
		{"connection dropped", epoch, "", io.ErrUnexpectedEOF, "", errAny},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, _ := newClient(func(_ string, p *scriptPeer) {
				p.ch.waitErr, p.ch.stderr = tc.wait, tc.stderr
				p.send(tc.out)
				p.end()
			})
			items, err := client.List("/x")
			if tc.wantErr != nil {
				if err == nil || tc.wantErr != errAny && !errors.Is(err, tc.wantErr) {
					t.Fatalf("List = %+v, %v, want error %v", items, err, tc.wantErr)
				}
				return
			}
			var names []string
			for _, item := range items {
				names = append(names, item.Name)
			}
			if got := strings.Join(names, " "); err != nil || got != tc.want {
				t.Fatalf("List = %q, %v, want %q", got, err, tc.want)
			}
			if got := items[0].ModTime.Unix(); got != 1700000042 {
				t.Errorf("time of a = %d, want the one with seconds", got)
			}
		})
	}
}

var errAny = errors.New("any error")

// The fake ls behaves like the BusyBox one: no --time-style, "?" for anything
// outside ASCII unless the locale is UTF-8, and dates in the zone of TZ.
func TestListWithoutTimeStyleKeepsNamesAndTimes(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh is not installed")
	}
	bin := t.TempDir()
	script := `#!/bin/sh
case "$*" in *--time-style*) echo "ls: unrecognized option: time-style=+%s" >&2; exit 1;; esac
case "$LC_ALL" in *UTF-8*) name='报告.txt';; *) name='??????.txt';; esac
case "$TZ" in UTC0) clock=00:15;; *) clock=08:15;; esac
echo "-rw-r--r--    1 0        0                5 Mar  2 $clock $name"
`
	if err := os.WriteFile(filepath.Join(bin, "ls"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	client, _ := newClient(func(command string, p *scriptPeer) {
		var stdout, stderr bytes.Buffer
		cmd := exec.Command("sh", "-c", command)
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "TZ=CST-8")
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		p.ch.waitErr = cmd.Run()
		p.ch.stderr = stderr.String()
		p.send(stdout.String())
		p.end()
	})
	items, err := client.List("/data")
	if err != nil || len(items) != 1 {
		t.Fatalf("List = %+v, %v", items, err)
	}
	stat, err := client.Stat("/data/报告.txt", true)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	for _, item := range []Item{items[0], stat} {
		if item.Name != "报告.txt" {
			t.Errorf("name = %q, want 报告.txt", item.Name)
		}
		if got := item.ModTime.UTC().Format("Jan _2 15:04"); got != "Mar  2 00:15" {
			t.Errorf("time = %s, want Mar  2 00:15 UTC", got)
		}
	}
}

// The dates are UTC, so the year they leave out is the one in UTC as well.
func TestParseListingTakesTheYearInUTC(t *testing.T) {
	now := time.Date(2025, 12, 31, 20, 0, 0, 0, time.FixedZone("", -5*3600))
	items, _ := ParseListing([]byte("-rw-r--r-- 1 0 0 5 Jan  1 00:30 new\n"), now)
	if len(items) != 1 || !items[0].ModTime.Equal(time.Date(2026, 1, 1, 0, 30, 0, 0, time.UTC)) {
		t.Fatalf("items = %+v", items)
	}
}

func TestStatRootAndTrailingSlash(t *testing.T) {
	cases := []struct {
		path string
		line string
		want string
	}{
		{"/", "drwxr-xr-x 20 0 0 4096 1700000000 /\n", "/"},
		{"///", "drwxr-xr-x 20 0 0 4096 1700000000 ///\n", "/"},
		{"/srv/", "drwxr-xr-x 2 0 0 4096 1700000000 /srv/\n", "srv"},
		{"/srv///", "drwxr-xr-x 2 0 0 4096 1700000000 /srv///\n", "srv"},
		{"srv/", "drwxr-xr-x 2 0 0 4096 1700000000 srv/\n", "srv"},
	}
	for _, tc := range cases {
		t.Run(tc.path, func(t *testing.T) {
			client, _ := newClient(func(_ string, p *scriptPeer) {
				defer p.end()
				p.send(tc.line)
			})
			item, err := client.Stat(tc.path, false)
			if err != nil {
				t.Fatalf("Stat(%q) failed: %v", tc.path, err)
			}
			if item.Name != tc.want || !item.Mode.IsDir() || item.Size != 4096 {
				t.Fatalf("Stat(%q) = %+v, want dir named %q size 4096", tc.path, item, tc.want)
			}
		})
	}
	t.Run("empty name rejected", func(t *testing.T) {
		client, _ := newClient(func(_ string, p *scriptPeer) {
			defer p.end()
			p.send("drwxr-xr-x 2 0 0 4096 1700000000 \n")
		})
		if _, err := client.Stat("/srv", false); err == nil {
			t.Fatal("Stat accepted a listing line with an empty name")
		}
	})
}

func TestRunBoundsOutput(t *testing.T) {
	client, _ := newClient(func(_ string, p *scriptPeer) {
		defer p.end()
		p.send(strings.Repeat("x", 100))
	})
	if _, err := client.Run("yes", 10); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("err = %v", err)
	}
}

func FuzzParseControl(f *testing.F) {
	for _, seed := range []string{"C0644 5 a", "D0755 0 d", "E", "T1 0 2 0", "C0644 -1 x", "C9 9 ..", "D0755 0 a/b", "Cxxxx 1 f"} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, line []byte) {
		message, err := parseControl(line)
		if err != nil {
			return
		}
		switch message.kind {
		case 'C', 'D':
			if checkName(message.name) != nil || message.size < 0 || message.mode&^(fs.ModeDir|0o777) != 0 {
				t.Fatalf("accepted %q as %+v", line, message)
			}
		}
	})
}

func FuzzParseListing(f *testing.F) {
	f.Add([]byte("-rw-r--r-- 1 0 0 5 1700000000 name\n"))
	f.Add([]byte("crw-rw-rw- 1 0 0 1, 3 Jan  1 00:00 null"))
	f.Fuzz(func(t *testing.T, out []byte) {
		items, _ := ParseListing(out, time.Unix(1700000000, 0))
		for _, item := range items {
			if checkName(item.Name) != nil || item.Size < 0 {
				t.Fatalf("accepted %+v", item)
			}
		}
	})
}
