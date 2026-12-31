package sftpclient

import (
	"archive/tar"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// attrServer is an SFTP server in memory that keeps owners and permission bits,
// and enforces the bits that guard a folder. It shows what a transfer leaves
// behind on every platform and without root. Remotes reach it through Open, over
// SSH, as they do a real one.
type attrServer struct {
	mu    sync.Mutex
	nodes map[string]*attrNode
	// uid and gid are the session account, which owns whatever it creates.
	uid, gid uint32
	// made is the mode it gives to a new folder.
	made os.FileMode
	// ownerless picks the replies that leave the owner out.
	ownerless func(name string, listing bool) bool
	// before sees every request that changes something first, and can refuse it or
	// hold it up. With errIgnored the server answers that it did what it did not do.
	// The name is the one that something is put at or changed.
	before func(method, name string) error
	// cut gives the error that ends a listing in place of the rest of the folder.
	cut      func() error
	chowns   []string
	listings int
	sockets  []net.Conn
}

var errIgnored = errors.New("ignored")

type attrNode struct {
	mode     os.FileMode
	uid, gid uint32
	data     string
}

func newAttrServer(uid, gid uint32) *attrServer {
	server := &attrServer{uid: uid, gid: gid, made: 0o755, nodes: map[string]*attrNode{}}
	server.ownerless = func(string, bool) bool { return false }
	server.before = func(string, string) error { return nil }
	server.folder("/", 0o755)
	return server
}

func (s *attrServer) folder(name string, mode os.FileMode) {
	s.nodes[name] = &attrNode{mode: os.ModeDir | mode, uid: s.uid, gid: s.gid}
}

func (s *attrServer) file(name, data string, mode os.FileMode, uid, gid uint32) {
	s.nodes[name] = &attrNode{mode: mode, uid: uid, gid: gid, data: data}
}

// node is what the server holds at name, zero when there is nothing.
func (s *attrServer) node(name string) attrNode {
	s.mu.Lock()
	defer s.mu.Unlock()
	if node := s.nodes[name]; node != nil {
		return *node
	}
	return attrNode{}
}

func (s *attrServer) children(folder string) map[string]*attrNode {
	children := map[string]*attrNode{}
	for name, node := range s.nodes {
		if name != "/" && path.Dir(name) == folder {
			children[path.Base(name)] = node
		}
	}
	return children
}

func (s *attrServer) worker(t *testing.T) *Worker {
	t.Helper()
	worker := NewWorker(s.open, nil)
	t.Cleanup(func() {
		worker.Close()
		s.disconnect()
		waitSignal(t, "the worker to close", worker.Done())
	})
	return worker
}

func (s *attrServer) open() (Remote, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	defer listener.Close()
	go func() {
		if socket, err := listener.Accept(); err == nil {
			s.serve(socket, signer)
		}
	}()
	client, err := ssh.Dial("tcp", listener.Addr().String(), &ssh.ClientConfig{HostKeyCallback: ssh.FixedHostKey(signer.PublicKey())})
	if err != nil {
		return nil, err
	}
	return Open(client)
}

func (s *attrServer) serve(socket net.Conn, signer ssh.Signer) {
	defer socket.Close()
	s.mu.Lock()
	s.sockets = append(s.sockets, socket)
	s.mu.Unlock()
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(signer)
	_, channels, globals, err := ssh.NewServerConn(socket, config)
	if err != nil {
		return
	}
	go ssh.DiscardRequests(globals)
	for incoming := range channels {
		channel, requests, err := incoming.Accept()
		if err != nil {
			return
		}
		go func() {
			for request := range requests {
				_ = request.Reply(request.Type == "subsystem", nil)
			}
		}()
		go func() {
			_ = sftp.NewRequestServer(channel, sftp.Handlers{FileGet: s, FilePut: s, FileCmd: s, FileList: s}).Serve()
			_ = channel.Close()
		}()
	}
}

func (s *attrServer) disconnect() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, socket := range s.sockets {
		_ = socket.Close()
	}
}

// find needs the search bit of every folder above name.
func (s *attrServer) find(name string) (*attrNode, error) {
	for above := name; above != "/"; {
		above = path.Dir(above)
		if folder := s.nodes[above]; folder == nil {
			return nil, os.ErrNotExist
		} else if folder.mode&0o100 == 0 {
			return nil, sftp.ErrSSHFxPermissionDenied
		}
	}
	if node := s.nodes[name]; node != nil {
		return node, nil
	}
	return nil, os.ErrNotExist
}

// link puts node at name, or takes away what is there when node is nil. Both
// need the write and search bits of the folder.
func (s *attrServer) link(name string, node *attrNode) error {
	folder, err := s.find(path.Dir(name))
	if err != nil {
		return err
	}
	if folder.mode&0o300 != 0o300 {
		return sftp.ErrSSHFxPermissionDenied
	}
	if s.nodes[name] = node; node == nil {
		delete(s.nodes, name)
	}
	return nil
}

func (s *attrServer) Filecmd(r *sftp.Request) error {
	method, flags, attrs := r.Method, r.AttrFlags(), r.Attributes()
	if method == "Setstat" && flags.UidGid {
		method = "Chown"
	} else if method == "Setstat" && flags.Permissions {
		method = "Chmod"
	}
	changed := r.Filepath
	if method == "Rename" {
		changed = r.Target
	}
	refusal := s.before(method, changed)
	s.mu.Lock()
	defer s.mu.Unlock()
	if method == "Chown" {
		s.chowns = append(s.chowns, fmt.Sprintf("%d:%d", attrs.UID, attrs.GID))
	}
	if refusal == errIgnored {
		return nil
	} else if refusal != nil {
		return refusal
	}
	node, err := s.find(r.Filepath)
	if method == "Mkdir" {
		if err == nil {
			return os.ErrExist
		}
		return s.link(r.Filepath, &attrNode{mode: os.ModeDir | s.made, uid: s.uid, gid: s.gid})
	}
	if err != nil {
		return err
	}
	switch method {
	case "Remove", "Rmdir":
		if node.mode.IsDir() != (method == "Rmdir") || len(s.children(r.Filepath)) > 0 {
			return sftp.ErrSSHFxFailure
		}
		return s.link(r.Filepath, nil)
	case "Rename": // and posix-rename, so it replaces
		return cmp.Or(s.link(r.Target, node), s.link(r.Filepath, nil))
	case "Chown":
		node.uid, node.gid = attrs.UID, attrs.GID
	case "Chmod":
		node.mode = node.mode&os.ModeDir | attrs.FileMode()&^os.ModeType
	}
	return nil
}

func (s *attrServer) Filewrite(r *sftp.Request) (io.WriterAt, error) {
	if err := s.before("Open", r.Filepath); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	node, err := s.find(r.Filepath)
	if err != nil {
		node = &attrNode{mode: 0o644, uid: s.uid, gid: s.gid}
		if err := s.link(r.Filepath, node); err != nil {
			return nil, err
		}
	} else if r.Pflags().Trunc {
		node.data = ""
	}
	return attrWriter{s, r.Filepath, node}, nil
}

func (s *attrServer) Fileread(r *sftp.Request) (io.ReaderAt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, err := s.find(r.Filepath)
	if err != nil {
		return nil, err
	}
	return strings.NewReader(node.data), nil
}

func (s *attrServer) Filelist(r *sftp.Request) (sftp.ListerAt, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	node, err := s.find(r.Filepath)
	if err != nil {
		return nil, err
	}
	describe := func(name string, node *attrNode) os.FileInfo {
		info := attrInfo{path.Base(name), *node}
		if s.ownerless(name, r.Method == "List") {
			return info
		}
		return ownedAttrInfo{info}
	}
	if r.Method != "List" {
		return attrList{describe(r.Filepath, node)}, nil
	}
	s.listings++
	var list attrList
	for name, child := range s.children(r.Filepath) {
		list = append(list, describe(path.Join(r.Filepath, name), child))
	}
	slices.SortFunc(list, func(a, b os.FileInfo) int { return cmp.Compare(a.Name(), b.Name()) })
	if s.cut != nil {
		return cutList{list, s.cut}, nil
	}
	return list, nil
}

// shell is where a compressed upload runs its commands, on the files of the server.
// The staging folder is the only word in quotes.
func (s *attrServer) shell(_ context.Context, command string, _ int) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	words := strings.Split(command, "'")
	switch {
	case strings.HasPrefix(command, "mkdir "):
		s.folder(words[1], 0o700)
	case strings.HasPrefix(command, "chmod "): // and rm
		maps.DeleteFunc(s.nodes, func(name string, _ *attrNode) bool { return strings.HasPrefix(name+"/", words[1]+"/") })
	case strings.HasPrefix(command, "cd "): // and tar
		unzipped, err := gzip.NewReader(strings.NewReader(s.nodes[words[1]+"/upload.tar.gz"].data))
		if err != nil {
			return nil, err
		}
		for archive := tar.NewReader(unzipped); ; {
			header, err := archive.Next()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			data, err := io.ReadAll(archive)
			if err != nil {
				return nil, err
			}
			s.nodes[path.Join(words[1], header.Name)] = &attrNode{header.FileInfo().Mode(), s.uid, s.gid, string(data)}
		}
	}
	return nil, nil
}

type attrInfo struct {
	name string
	attrNode
}

func (info attrInfo) Name() string       { return info.name }
func (info attrInfo) Size() int64        { return int64(len(info.data)) }
func (info attrInfo) Mode() os.FileMode  { return info.mode }
func (info attrInfo) ModTime() time.Time { return time.Unix(1, 0) }
func (info attrInfo) IsDir() bool        { return info.mode.IsDir() }
func (info attrInfo) Sys() any           { return nil }

// ownedAttrInfo is what makes the server put an owner into its reply.
type ownedAttrInfo struct{ attrInfo }

func (info ownedAttrInfo) Uid() uint32 { return info.uid }
func (info ownedAttrInfo) Gid() uint32 { return info.gid }

type attrList []os.FileInfo

func (list attrList) ListAt(out []os.FileInfo, offset int64) (int, error) {
	n := copy(out, list[min(offset, int64(len(list))):])
	if n < len(out) {
		return n, io.EOF
	}
	return n, nil
}

// cutList has every file of the folder, but nobody can tell that it does.
type cutList struct {
	attrList
	end func() error
}

func (list cutList) ListAt(out []os.FileInfo, offset int64) (int, error) {
	if n, _ := list.attrList.ListAt(out, offset); n > 0 {
		return n, nil
	}
	return 0, list.end()
}

type attrWriter struct {
	server *attrServer
	name   string
	node   *attrNode
}

// WriteAt takes the small files of these tests, which come in one write.
func (writer attrWriter) WriteAt(data []byte, _ int64) (int, error) {
	if err := writer.server.before("Write", writer.name); err != nil {
		return 0, err
	}
	writer.server.mu.Lock()
	defer writer.server.mu.Unlock()
	writer.node.data = string(data)
	return len(data), nil
}
