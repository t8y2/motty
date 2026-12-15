//go:build windows

package sshconn

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

const (
	cygwinSocketPrefix  = "!<socket >"
	maxCygwinSocketSize = 256

	// pipeNamespacePrefix is the root of the named pipe namespace; a
	// FindFirstFile match returns the name below it without this prefix.
	pipeNamespacePrefix = `\\.\pipe\`

	// pageantPipePrefix begins the named pipe PuTTY Pageant listens on for
	// OpenSSH-style agents, \\.\pipe\pageant.<user>.<hash>. It sits beside the
	// OpenSSH service's pipe and the WM_COPYDATA IPC that older Pageant clients
	// use.
	pageantPipePrefix = pipeNamespacePrefix + "pageant."

	// cryptProtectMemoryBlockSize is Windows' CRYPTPROTECTMEMORY_BLOCK_SIZE,
	// the granularity CryptProtectMemory requires and PuTTY's
	// capi_obfuscate_string pads to. cryptProtectMemoryCrossProcess is
	// CRYPTPROTECTMEMORY_CROSS_PROCESS, the per-user key every process of the
	// user shares.
	cryptProtectMemoryBlockSize    = 16
	cryptProtectMemoryCrossProcess = 0x1
)

var (
	pageantSecur32      = windows.NewLazySystemDLL("secur32.dll")
	pageantAdvapi32     = windows.NewLazySystemDLL("advapi32.dll")
	pageantCrypt32      = windows.NewLazySystemDLL("crypt32.dll")
	getUserNameExW      = pageantSecur32.NewProc("GetUserNameExW")
	getUserNameW        = pageantAdvapi32.NewProc("GetUserNameW")
	cryptProtectMemoryW = pageantCrypt32.NewProc("CryptProtectMemory")
)

type cygwinSocket struct {
	port   uint16
	secret [16]byte
}

// dialAgentPipe opens the agent's named pipe with overlapped I/O, so that a
// pending read does not hold up the write of the next request.
func dialAgentPipe(address string, timeout time.Duration) (net.Conn, error) {
	return winio.DialPipe(address, &timeout)
}

// dialAgentSocket connects to a Unix socket on Windows: either a Cygwin/MSYS2
// emulated socket file (created by Git for Windows ssh-agent) or a native
// WinSock AF_UNIX socket.
func dialAgentSocket(address string, timeout time.Duration) (net.Conn, error) {
	if spec, ok, err := readCygwinSocket(address); err != nil {
		return nil, err
	} else if ok {
		return dialCygwinSocket(spec, timeout)
	}
	return net.DialTimeout("unix", address, timeout)
}

func readCygwinSocket(address string) (cygwinSocket, bool, error) {
	info, err := os.Stat(address)
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxCygwinSocketSize {
		return cygwinSocket{}, false, nil
	}
	file, err := os.Open(address)
	if err != nil {
		return cygwinSocket{}, false, nil
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxCygwinSocketSize+1))
	if err != nil || len(data) > maxCygwinSocketSize || !bytes.HasPrefix(data, []byte(cygwinSocketPrefix)) {
		return cygwinSocket{}, false, nil
	}
	spec, err := parseCygwinSocket(data)
	if err != nil {
		return cygwinSocket{}, false, err
	}
	return spec, true, nil
}

// parseCygwinSocket parses a Cygwin/MSYS2 AF_UNIX socket file of the form:
// "!<socket >PORT s AAAAAAAA-BBBBBBBB-CCCCCCCC-DDDDDDDD\x00".
func parseCygwinSocket(data []byte) (cygwinSocket, error) {
	text := strings.TrimRight(string(data), "\x00\r\n\t ")
	rest, ok := strings.CutPrefix(text, cygwinSocketPrefix)
	if !ok {
		return cygwinSocket{}, errors.New("not a Cygwin socket")
	}
	fields := strings.Fields(rest)
	if len(fields) != 3 {
		return cygwinSocket{}, errors.New("invalid Cygwin socket descriptor")
	}
	port, err := strconv.ParseUint(fields[0], 10, 16)
	if err != nil || port == 0 {
		return cygwinSocket{}, errors.New("invalid Cygwin socket port")
	}
	if fields[1] != "s" {
		return cygwinSocket{}, fmt.Errorf("unsupported Cygwin socket type %q", fields[1])
	}
	parts := strings.Split(fields[2], "-")
	if len(parts) != 4 {
		return cygwinSocket{}, errors.New("invalid Cygwin socket secret")
	}
	var spec cygwinSocket
	spec.port = uint16(port)
	for index, part := range parts {
		if len(part) == 0 || len(part) > 8 {
			return cygwinSocket{}, errors.New("invalid Cygwin socket secret")
		}
		word, err := strconv.ParseUint(part, 16, 32)
		if err != nil {
			return cygwinSocket{}, errors.New("invalid Cygwin socket secret")
		}
		binary.LittleEndian.PutUint32(spec.secret[index*4:(index+1)*4], uint32(word))
	}
	return spec, nil
}

// dialCygwinSocket connects to a Cygwin/MSYS2 local socket over loopback TCP and
// completes the 16-byte secret and 12-byte peer-credential handshake.
func dialCygwinSocket(spec cygwinSocket, timeout time.Duration) (net.Conn, error) {
	address := net.JoinHostPort("127.0.0.1", strconv.Itoa(int(spec.port)))
	conn, err := net.DialTimeout("tcp", address, timeout)
	if err != nil {
		return nil, err
	}
	if err := handshakeCygwinSocket(conn, spec.secret, timeout); err != nil {
		conn.Close()
		return nil, err
	}
	return conn, nil
}

func handshakeCygwinSocket(conn net.Conn, secret [16]byte, timeout time.Duration) error {
	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return err
	}
	if err := writeFull(conn, secret[:]); err != nil {
		return err
	}
	var peerSecret [16]byte
	if _, err := io.ReadFull(conn, peerSecret[:]); err != nil {
		return err
	}
	if !bytes.Equal(peerSecret[:], secret[:]) {
		return errors.New("Cygwin socket secret mismatch")
	}
	var cred [12]byte
	binary.LittleEndian.PutUint32(cred[0:4], uint32(os.Getpid()))
	if err := writeFull(conn, cred[:]); err != nil {
		return err
	}
	var peerCred [12]byte
	if _, err := io.ReadFull(conn, peerCred[:]); err != nil {
		return err
	}
	return conn.SetDeadline(time.Time{})
}

func writeFull(writer io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := writer.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

// defaultWindowsAgentAddress is the agent a Windows user has without
// configuring one. The OpenSSH Authentication Agent service, and the managers
// that stand in for it (1Password, Bitwarden), publish the well-known pipe; a
// user who runs PuTTY instead has only Pageant, whose pipe carries a name
// PuTTY derives from the user name. Reach whichever one is actually there, and
// fall back to the OpenSSH pipe so an absent agent is reported at a path the
// user recognises.
func defaultWindowsAgentAddress() string {
	if namedPipeExists(openSSHAgentPipe) {
		return openSSHAgentPipe
	}
	if pageant := pageantAgentAddress(); pageant != "" {
		return pageant
	}
	return openSSHAgentPipe
}

// pageantAgentAddress is the pipe PuTTY Pageant is listening on, or "" when it
// is not running. It computes the name Pageant itself uses, and, when that
// exact name is absent, accepts any of the current user's `pageant.<user>.*`
// pipes so a PuTTY build whose obfuscation differs is still reached.
func pageantAgentAddress() string {
	if name := pageantPipeName(); namedPipeExists(name) {
		return name
	}
	return findPageantPipe()
}

// pageantPipeName is \\.\pipe\pageant.<user>.<hash>, the name PuTTY's Pageant
// server listens on and its own client dials (windows/utils/agent_named_pipe_name.c).
func pageantPipeName() string {
	return pageantPipePrefix + pageantUsername() + "." + pageantPipeSuffix()
}

// pageantPipeSuffix is SHA-256, in lower-case hex, of the SSH string formed by
// PuTTY's CryptProtectMemory-obfuscated word "Pageant": the length prefix and
// the sixteen obscured bytes, exactly as capi_obfuscate_string hashes them.
func pageantPipeSuffix() string {
	block := make([]byte, cryptProtectMemoryBlockSize)
	copy(block, "Pageant") // the trailing NUL stays, and the rest is zeroed
	obscureMemory(block)
	var length [4]byte
	binary.BigEndian.PutUint32(length[:], uint32(len(block)))
	hash := sha256.New()
	hash.Write(length[:])
	hash.Write(block)
	return hex.EncodeToString(hash.Sum(nil))
}

// obscureMemory runs CryptProtectMemory's cross-process mode in place. PuTTY
// ignores a failure and hashes whatever the buffer still holds, so a machine
// that cannot obscure the word yields the same plaintext hash on both sides.
func obscureMemory(data []byte) {
	if len(data) == 0 || len(data)%cryptProtectMemoryBlockSize != 0 {
		return
	}
	if err := cryptProtectMemoryW.Find(); err != nil {
		return
	}
	cryptProtectMemoryW.Call(uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)), cryptProtectMemoryCrossProcess)
}

// pageantUsername is the user name Pageant puts in its pipe: the principal's
// local part when Windows offers one, else the plain login name, matching
// PuTTY's get_username.
func pageantUsername() string {
	if name, ok := principalUserName(); ok {
		if at := strings.IndexByte(name, '@'); at >= 0 {
			name = name[:at]
		}
		return name
	}
	return localUserName()
}

// principalUserName reads NameUserPrincipal (user@realm) through secur32.
func principalUserName() (string, bool) {
	const nameUserPrincipal = 8
	if err := getUserNameExW.Find(); err != nil {
		return "", false
	}
	var size uint32
	getUserNameExW.Call(nameUserPrincipal, 0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		return "", false
	}
	buf := make([]uint16, size)
	ok, _, _ := getUserNameExW.Call(nameUserPrincipal, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 {
		return "", false
	}
	return windows.UTF16ToString(buf[:size]), true
}

// localUserName reads the login name through advapi32's GetUserNameW.
func localUserName() string {
	if err := getUserNameW.Find(); err != nil {
		return ""
	}
	var size uint32
	getUserNameW.Call(0, uintptr(unsafe.Pointer(&size)))
	if size == 0 {
		size = 256 // pre-XP SP2 does not report the needed length
	}
	buf := make([]uint16, size)
	ok, _, _ := getUserNameW.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 || size == 0 {
		return ""
	}
	return windows.UTF16ToString(buf[:size])
}

// namedPipeExists reports whether a pipe with this exact name is present in the
// pipe namespace.
func namedPipeExists(name string) bool {
	path, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return false
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(path, &data)
	if err != nil {
		return false
	}
	windows.FindClose(handle)
	return true
}

// findPageantPipe returns the first pipe matching the current user's Pageant
// namespace, or "" when none exists.
func findPageantPipe() string {
	pattern := pageantPipePrefix + pageantUsername() + ".*"
	path, err := windows.UTF16PtrFromString(pattern)
	if err != nil {
		return ""
	}
	var data windows.Win32finddata
	handle, err := windows.FindFirstFile(path, &data)
	if err != nil {
		return ""
	}
	defer windows.FindClose(handle)
	return pipeNamespacePrefix + windows.UTF16ToString(data.FileName[:])
}
