package sftpclient

import (
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// scriptedPeer is the server end of an SSH connection that a test can silence at
// any point. The x/crypto server answers every channel close by itself, which is
// just what a broken gateway does not do, so this one handles the packets on its
// own. They travel in the clear, as to an OpenSSH ControlMaster in proxy mode.
type scriptedPeer struct {
	// The script, set before the client connects.
	//
	// hold returns the signal to wait for before the peer answers a request, or
	// nil to answer at once: "open N" for the client's Nth channel, "exec",
	// "lstat PATH", "opendir PATH", "readdir", "openfile PATH" or "read OFFSET".
	// The SFTP requests behind it on the channel wait as well, as with a server
	// that works on one at a time.
	hold func(request string) <-chan struct{}
	// atOnce lets the SFTP requests behind a held one pass it instead.
	atOnce bool
	// refuse, when set, names the reads that fail at once with SSH_FX_FAILURE, as
	// on a server that takes only so many at a time.
	refuse func(channel *peerChannel, request string) bool
	// maxChannels is how many channels the client may have at a time, 0 for any
	// number. The peer refuses the others.
	maxChannels int
	// ignoreClose leaves the client's channel closes unanswered.
	ignoreClose bool

	root    string
	conn    net.Conn
	reading sync.Mutex // held by a test to take nothing more from the client
	out     *byteQueue // whole packets for the client
	gone    chan struct{}

	mu                      sync.Mutex
	channels                []*peerChannel // the nth has the peer's id n
	opened, refused, closed int
}

// heldRequest is a request the peer keeps to itself until answer is closed.
type heldRequest struct {
	reached, answer chan struct{}
	first           sync.Once
}

// holdFirst adds the first request of that name to those the peer holds.
func (peer *scriptedPeer) holdFirst(name string) *heldRequest {
	held := &heldRequest{reached: make(chan struct{}), answer: make(chan struct{})}
	others := peer.hold
	peer.hold = func(request string) (signal <-chan struct{}) {
		if request == name {
			held.first.Do(func() {
				close(held.reached)
				signal = held.answer
			})
		}
		if signal == nil && others != nil {
			signal = others(request)
		}
		return signal
	}
	return held
}

// peerChannel is one channel of the peer: what it writes goes to the client.
type peerChannel struct {
	peer   *scriptedPeer
	client uint32 // the client's id of the channel
	in     *byteQueue

	mu     sync.Mutex
	change *sync.Cond
	window uint32
	closed bool
}

type (
	peerGlobal struct {
		Name      string `sshtype:"80"`
		WantReply bool
		Rest      []byte `ssh:"rest"`
	}
	peerGlobalDone struct {
		Rest []byte `sshtype:"81" ssh:"rest"`
	}
	peerOpen struct {
		Type   string `sshtype:"90"`
		Sender uint32
		Window uint32
		Packet uint32
		Rest   []byte `ssh:"rest"`
	}
	peerConfirm struct {
		Recipient uint32 `sshtype:"91"`
		Sender    uint32
		Window    uint32
		Packet    uint32
	}
	peerRefuse struct {
		Recipient uint32 `sshtype:"92"`
		Reason    uint32
		Message   string
		Language  string
	}
	peerAdjust struct {
		Recipient uint32 `sshtype:"93"`
		Bytes     uint32
	}
	peerData struct {
		Recipient uint32 `sshtype:"94"`
		Data      []byte
	}
	peerExtended struct {
		Recipient uint32 `sshtype:"95"`
		Code      uint32
		Data      []byte
	}
	peerEOF struct {
		Recipient uint32 `sshtype:"96"`
	}
	peerClose struct {
		Recipient uint32 `sshtype:"97"`
	}
	peerRequest struct {
		Recipient uint32 `sshtype:"98"`
		Name      string
		WantReply bool
		Rest      []byte `ssh:"rest"`
	}
	peerSuccess struct {
		Recipient uint32 `sshtype:"99"`
	}
)

// newScriptedPeer connects a client to a peer whose session channels echo a
// shell, serve root over SFTP, directly or under sudo, and list it with ls.
func newScriptedPeer(t testing.TB, root string, script func(*scriptedPeer)) (*scriptedPeer, *ssh.Client) {
	t.Helper()
	clientSide, peerSide := net.Pipe()
	peer := &scriptedPeer{root: root, conn: peerSide, out: newByteQueue(), gone: make(chan struct{})}
	script(peer)
	go func() { _, _ = io.Copy(peerSide, peer.out) }()
	go peer.serve()
	conn, channels, requests, err := ssh.NewControlClientConn(clientSide)
	if err != nil {
		t.Fatal(err)
	}
	client := ssh.NewClient(conn, channels, requests)
	t.Cleanup(func() {
		close(peer.gone)
		_ = client.Close()
		_ = peerSide.Close()
		_ = peer.out.Close()
	})
	return peer, client
}

// counts reports how many channels the client has asked for and closed.
func (peer *scriptedPeer) counts() (opened, closed int) {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	return peer.opened, peer.closed
}

// proceed waits as the script says and reports whether to answer after it.
func (peer *scriptedPeer) proceed(request string) bool {
	if peer.hold == nil {
		return true
	}
	signal := peer.hold(request)
	if signal == nil {
		return true
	}
	select {
	case <-signal:
		return true
	case <-peer.gone:
		return false
	}
}

func framed(packet []byte) []byte {
	return append(binary.BigEndian.AppendUint32(nil, uint32(len(packet))), packet...)
}

func readFramed(from io.Reader) ([]byte, error) {
	var size uint32
	if err := binary.Read(from, binary.BigEndian, &size); err != nil {
		return nil, err
	}
	packet := make([]byte, size)
	_, err := io.ReadFull(from, packet)
	return packet, err
}

func (peer *scriptedPeer) send(message any) {
	const padding = 0
	_, _ = peer.out.Write(framed(append([]byte{padding}, ssh.Marshal(message)...)))
}

func (peer *scriptedPeer) serve() {
	// The client says hello and asks for proxy mode; both are answered in kind.
	hello, _ := readFramed(peer.conn)
	request, err := readFramed(peer.conn)
	if err != nil {
		return
	}
	const proxying = 0x8000000f
	binary.BigEndian.PutUint32(request, proxying)
	_, _ = peer.out.Write(append(framed(hello), framed(request)...))
	for {
		packet, err := readFramed(peer.conn)
		if err != nil {
			break
		}
		peer.handle(packet[1:])
		peer.reading.Lock()
		peer.reading.Unlock()
	}
	peer.mu.Lock()
	defer peer.mu.Unlock()
	for _, channel := range peer.channels {
		channel.close()
	}
}

func (peer *scriptedPeer) handle(packet []byte) {
	var (
		global   peerGlobal
		open     peerOpen
		adjust   peerAdjust
		data     peerData
		eof      peerEOF
		closing  peerClose
		request  peerRequest
		messages = map[byte]any{80: &global, 90: &open, 93: &adjust, 94: &data, 96: &eof, 97: &closing, 98: &request}
	)
	message := messages[packet[0]]
	if message == nil || ssh.Unmarshal(packet, message) != nil {
		return
	}
	switch packet[0] {
	case 80:
		if global.WantReply {
			peer.send(peerGlobalDone{})
		}
	case 90:
		peer.open(open)
	case 93:
		peer.channel(adjust.Recipient).adjust(adjust.Bytes)
	case 94:
		channel := peer.channel(data.Recipient)
		_, _ = channel.in.Write(data.Data)
		channel.send(peerAdjust{Recipient: channel.client, Bytes: uint32(len(data.Data))})
	case 96:
		_ = peer.channel(eof.Recipient).in.Close()
	case 97:
		peer.mu.Lock()
		peer.closed++
		peer.mu.Unlock()
		if !peer.ignoreClose {
			peer.channel(closing.Recipient).close()
		}
	case 98:
		go peer.channel(request.Recipient).serve(request)
	}
}

func (peer *scriptedPeer) channel(id uint32) *peerChannel {
	peer.mu.Lock()
	defer peer.mu.Unlock()
	return peer.channels[id-1]
}

func (peer *scriptedPeer) open(message peerOpen) {
	channel := &peerChannel{peer: peer, client: message.Sender, in: newByteQueue(), window: message.Window}
	channel.change = sync.NewCond(&channel.mu)
	peer.mu.Lock()
	peer.opened++
	peer.channels = append(peer.channels, channel)
	n := peer.opened
	refuse := peer.maxChannels > 0 && n-peer.refused-peer.closed > peer.maxChannels
	if refuse {
		peer.refused++
	}
	peer.mu.Unlock()
	if refuse {
		peer.send(peerRefuse{Recipient: message.Sender, Reason: uint32(ssh.ConnectionFailed), Message: "open failed"})
		return
	}
	go func() {
		if peer.proceed(fmt.Sprint("open ", n)) {
			peer.send(peerConfirm{Recipient: message.Sender, Sender: uint32(n), Window: 2 << 20, Packet: 32 << 10})
		}
	}()
}

func (channel *peerChannel) serve(request peerRequest) {
	if !channel.peer.proceed(request.Name) {
		return
	}
	if request.WantReply {
		channel.send(peerSuccess{Recipient: channel.client})
	}
	switch request.Name {
	case "shell":
		_, _ = io.Copy(channel, channel.in)
	case "subsystem":
		channel.serveSFTP()
	case "exec":
		var command struct{ Line string }
		_ = ssh.Unmarshal(request.Rest, &command)
		if strings.HasPrefix(command.Line, "sudo ") {
			channel.send(peerExtended{Recipient: channel.client, Code: 1, Data: []byte("motty-sudo-ready:")})
			channel.serveSFTP()
			return
		}
		channel.listFolder(command.Line)
	}
}

// listFolder answers the ls that SCP browses with. Every other command fails.
func (channel *peerChannel) listFolder(command string) {
	_, quoted, _ := strings.Cut(command, " -- '")
	folder, _, _ := strings.Cut(quoted, "'")
	entries, err := os.ReadDir(filepath.Join(channel.peer.root, folder))
	for _, entry := range entries {
		_, _ = fmt.Fprintf(channel, "-rw-r--r-- 1 0 0 5 0 %s\n", entry.Name())
	}
	status := []byte{0, 0, 0, 0}
	if err != nil {
		status[3] = 1
	}
	channel.send(peerRequest{Recipient: channel.client, Name: "exit-status", Rest: status})
	channel.close()
}

// serveSFTP puts a real SFTP server behind the requests the script holds back. The
// peer's root is the root of it, so /etc is a folder in there.
func (channel *peerChannel) serveSFTP() {
	passed := newByteQueue()
	go func() {
		defer passed.Close()
		for {
			packet, err := readFramed(channel.in)
			if err != nil {
				return
			}
			pass := func() bool {
				request := describeSFTP(packet)
				if refuse := channel.peer.refuse; refuse != nil && refuse(channel, request) {
					const handle = 1 + 4 + 4 // behind the type, the id and its length
					packet[handle] = '?'     // which the server never gave out
				} else if !channel.peer.proceed(request) {
					return false
				}
				_, _ = passed.Write(framed(packet))
				return true
			}
			if channel.peer.atOnce {
				go pass()
			} else if !pass() {
				return
			}
		}
	}()
	files := ownedFiles(channel.peer.root)
	server := sftp.NewRequestServer(struct {
		io.Reader
		io.Writer
		io.Closer
	}{passed, channel, passed}, sftp.Handlers{FileGet: files, FileList: files})
	_ = server.Serve()
	_ = server.Close()
}

// ownedFiles serves the files of a folder and says that user 0 and group 0 own
// them. The server that pkg/sftp has for the disk states no owner on Windows.
type ownedFiles string

func (root ownedFiles) Fileread(request *sftp.Request) (io.ReaderAt, error) {
	return os.Open(filepath.Join(string(root), request.Filepath))
}

func (root ownedFiles) Filelist(request *sftp.Request) (sftp.ListerAt, error) {
	name := filepath.Join(string(root), request.Filepath)
	if request.Method != "List" {
		info, err := os.Stat(name)
		return ownedInfos{info}, err
	}
	folder, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer folder.Close()
	infos, err := folder.Readdir(-1)
	return ownedInfos(infos), err
}

type ownedInfos []os.FileInfo

func (infos ownedInfos) ListAt(into []os.FileInfo, offset int64) (n int, err error) {
	for _, info := range infos[min(offset, int64(len(infos))):] {
		if n == len(into) {
			return n, nil
		}
		into[n] = ownedInfo{info}
		n++
	}
	return n, io.EOF
}

type ownedInfo struct{ os.FileInfo }

func (ownedInfo) Uid() uint32 { return 0 }
func (ownedInfo) Gid() uint32 { return 0 }

func describeSFTP(packet []byte) string {
	var open struct {
		ID   uint32 `sshtype:"3"`
		Path string
		Rest []byte `ssh:"rest"`
	}
	var read struct {
		ID     uint32 `sshtype:"5"`
		Handle string
		Offset uint64
		Length uint32
	}
	var lstat struct {
		ID   uint32 `sshtype:"7"`
		Path string
	}
	var opendir struct {
		ID   uint32 `sshtype:"11"`
		Path string
	}
	switch {
	case ssh.Unmarshal(packet, &open) == nil:
		return "openfile " + open.Path
	case ssh.Unmarshal(packet, &read) == nil:
		return fmt.Sprint("read ", read.Offset)
	case ssh.Unmarshal(packet, &lstat) == nil:
		return "lstat " + lstat.Path
	case ssh.Unmarshal(packet, &opendir) == nil:
		return "opendir " + opendir.Path
	case packet[0] == 12:
		return "readdir"
	}
	return ""
}

func (channel *peerChannel) adjust(bytes uint32) {
	channel.mu.Lock()
	channel.window += bytes
	channel.change.Broadcast()
	channel.mu.Unlock()
}

// send passes a message on unless this side has closed the channel. The client
// ends the whole connection over anything that comes after that.
func (channel *peerChannel) send(message any) {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	if !channel.closed {
		channel.peer.send(message)
	}
}

func (channel *peerChannel) close() {
	channel.mu.Lock()
	defer channel.mu.Unlock()
	if channel.closed {
		return
	}
	channel.closed = true
	channel.peer.send(peerClose{Recipient: channel.client})
	channel.change.Broadcast()
	_ = channel.in.Close()
}

func (channel *peerChannel) Write(data []byte) (int, error) {
	written := 0
	for written < len(data) {
		channel.mu.Lock()
		for channel.window == 0 && !channel.closed {
			channel.change.Wait()
		}
		size := min(len(data)-written, int(channel.window), 32<<10)
		channel.window -= uint32(size)
		closed := channel.closed
		channel.mu.Unlock()
		if closed {
			return written, io.ErrClosedPipe
		}
		channel.send(peerData{Recipient: channel.client, Data: data[written : written+size]})
		written += size
	}
	return written, nil
}

// byteQueue is a pipe whose writer never waits.
type byteQueue struct {
	mu     sync.Mutex
	change *sync.Cond
	data   []byte
	ended  bool
}

func newByteQueue() *byteQueue {
	queue := &byteQueue{}
	queue.change = sync.NewCond(&queue.mu)
	return queue
}

func (queue *byteQueue) Write(data []byte) (int, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	if queue.ended {
		return 0, io.ErrClosedPipe
	}
	queue.data = append(queue.data, data...)
	queue.change.Broadcast()
	return len(data), nil
}

func (queue *byteQueue) Read(into []byte) (int, error) {
	queue.mu.Lock()
	defer queue.mu.Unlock()
	for len(queue.data) == 0 && !queue.ended {
		queue.change.Wait()
	}
	if len(queue.data) == 0 {
		return 0, io.EOF
	}
	n := copy(into, queue.data)
	queue.data = queue.data[n:]
	return n, nil
}

func (queue *byteQueue) Close() error {
	queue.mu.Lock()
	queue.ended = true
	queue.change.Broadcast()
	queue.mu.Unlock()
	return nil
}
