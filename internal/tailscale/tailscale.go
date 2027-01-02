// Package tailscale reads the devices of the Tailscale network this computer
// is signed in to, through the tailscale command-line client installed beside
// it. It owns no UI and no host semantics: the workbench turns the peers it
// returns into hosts.
package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"
)

var (
	// ErrNotFound reports that no tailscale executable is installed.
	ErrNotFound = errors.New("tailscale executable not found")
	// ErrNotConnected reports that the local Tailscale daemon is not running
	// or this computer is not signed in to a tailnet.
	ErrNotConnected = errors.New("tailscale is not connected")
)

const (
	// statusTimeout bounds one status lookup: a wedged daemon must not leave
	// the user waiting for the host list.
	statusTimeout = 8 * time.Second
	// maxStatusOutput bounds the JSON status one lookup may return. A large
	// tailnet is still a few hundred kilobytes.
	maxStatusOutput = 8 << 20
	// maxStatusStderr bounds the error text kept for a failed lookup.
	maxStatusStderr = 4 << 10
)

// Peer is one other device on the tailnet.
type Peer struct {
	// HostName is the short device name Tailscale shows in its own UI.
	HostName string
	// DNSName is the MagicDNS fully qualified name, with its trailing root dot.
	DNSName string
	// OS is the operating system the device reports, such as "linux".
	OS string
	// Addresses are the device's Tailscale IP addresses, IPv4 first when it has one.
	Addresses []string
	// Online reports whether Tailscale can reach the device right now.
	Online bool
}

// Address returns the device's IPv4 Tailscale address when it has one, or its
// first IPv6 address otherwise. It returns "" when the device reported no
// usable address.
func (peer Peer) Address() string {
	var fallback string
	for _, value := range peer.Addresses {
		address, err := netip.ParseAddr(strings.TrimSpace(value))
		if err != nil || address.Zone() != "" {
			continue
		}
		if address.Is4() {
			return address.String()
		}
		if fallback == "" && address.Is6() {
			fallback = address.String()
		}
	}
	return fallback
}

// Name returns the label a host gets: the short host name, or the first label
// of the MagicDNS name, or the address.
func (peer Peer) Name() string {
	if name := strings.TrimSpace(peer.HostName); name != "" {
		return name
	}
	magic := peer.MagicDNS()
	if label, _, ok := strings.Cut(magic, "."); ok && label != "" {
		return label
	}
	if magic != "" {
		return magic
	}
	return peer.Address()
}

// MagicDNS returns the device's fully qualified MagicDNS name without the
// trailing root dot, or "" when Tailscale did not report one.
func (peer Peer) MagicDNS() string {
	return strings.TrimSuffix(strings.TrimSpace(peer.DNSName), ".")
}

// Status is the local Tailscale daemon's view of the tailnet.
type Status struct {
	// BackendState is the daemon's state, such as "Running", "Stopped" or
	// "NeedsLogin".
	BackendState string
	// Self is this computer, when the daemon reported it.
	Self Peer
	// Peers are the other devices, ordered online first and then by name.
	Peers []Peer
}

// Running reports whether the local daemon is connected to the tailnet.
func (status Status) Running() bool {
	return status.BackendState == "Running"
}

// statusJSON is the subset of `tailscale status --json` this package reads.
// Unknown fields are ignored, so a newer Tailscale client still works.
type statusJSON struct {
	BackendState string              `json:"BackendState"`
	Self         *peerJSON           `json:"Self"`
	Peer         map[string]peerJSON `json:"Peer"`
}

type peerJSON struct {
	HostName     string   `json:"HostName"`
	DNSName      string   `json:"DNSName"`
	OS           string   `json:"OS"`
	TailscaleIPs []string `json:"TailscaleIPs"`
	Online       bool     `json:"Online"`
}

func (raw peerJSON) peer() Peer {
	return Peer{
		HostName:  raw.HostName,
		DNSName:   raw.DNSName,
		OS:        raw.OS,
		Addresses: raw.TailscaleIPs,
		Online:    raw.Online,
	}
}

// ParseStatus reads the JSON `tailscale status --json` prints.
func ParseStatus(data []byte) (Status, error) {
	var raw statusJSON
	if err := json.Unmarshal(data, &raw); err != nil {
		return Status{}, fmt.Errorf("read tailscale status: %w", err)
	}
	status := Status{BackendState: raw.BackendState}
	if raw.Self != nil {
		status.Self = raw.Self.peer()
	}
	status.Peers = make([]Peer, 0, len(raw.Peer))
	for _, entry := range raw.Peer {
		peer := entry.peer()
		// A device without a Tailscale address cannot become a host.
		if peer.Address() == "" {
			continue
		}
		status.Peers = append(status.Peers, peer)
	}
	sort.SliceStable(status.Peers, func(i, j int) bool {
		left, right := status.Peers[i], status.Peers[j]
		if left.Online != right.Online {
			return left.Online
		}
		leftName, rightName := strings.ToLower(left.Name()), strings.ToLower(right.Name())
		if leftName != rightName {
			return leftName < rightName
		}
		return left.Address() < right.Address()
	})
	return status, nil
}

// Discover lists the other devices on the tailnet through the tailscale
// command installed on this computer.
func Discover(ctx context.Context) ([]Peer, error) {
	executable, err := Executable()
	if err != nil {
		return nil, err
	}
	output, err := runStatus(ctx, executable)
	if err != nil {
		return nil, err
	}
	status, err := ParseStatus(output)
	if err != nil {
		return nil, err
	}
	if !status.Running() {
		return nil, fmt.Errorf("%w: backend state is %q", ErrNotConnected, status.BackendState)
	}
	return status.Peers, nil
}

func runStatus(ctx context.Context, executable string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, statusTimeout)
	defer cancel()
	command := exec.CommandContext(ctx, executable, "status", "--json")
	configureCommand(command)
	stdout := &cappedBuffer{limit: maxStatusOutput}
	stderr := &cappedBuffer{limit: maxStatusStderr}
	command.Stdout = stdout
	command.Stderr = stderr
	if err := command.Run(); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, statusRunError(ctxErr, stderr.String())
		}
		return nil, statusRunError(err, stderr.String())
	}
	if stdout.overflow {
		return nil, errors.New("tailscale status output is too large")
	}
	return stdout.Bytes(), nil
}

// statusRunError explains a status command that failed. The daemon being
// stopped is the common case, and says so on stderr.
func statusRunError(err error, stderr string) error {
	detail := strings.TrimSpace(stderr)
	lowered := strings.ToLower(detail)
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("tailscale status: %w", err)
	case strings.Contains(lowered, "not running"),
		strings.Contains(lowered, "failed to connect to local tailscaled"),
		strings.Contains(lowered, "needs login"),
		strings.Contains(lowered, "not logged in"),
		strings.Contains(lowered, "connection refused"):
		if detail == "" {
			return ErrNotConnected
		}
		return fmt.Errorf("%w: %s", ErrNotConnected, detail)
	}
	if detail != "" {
		return fmt.Errorf("tailscale status: %w: %s", err, detail)
	}
	return fmt.Errorf("tailscale status: %w", err)
}

// cappedBuffer keeps the first limit bytes written to it and records that the
// rest were dropped, so a chatty command cannot grow without bound.
type cappedBuffer struct {
	bytes.Buffer
	limit    int
	overflow bool
}

func (buffer *cappedBuffer) Write(data []byte) (int, error) {
	room := buffer.limit - buffer.Len()
	if room <= 0 {
		buffer.overflow = buffer.overflow || len(data) > 0
		return len(data), nil
	}
	if len(data) > room {
		buffer.Buffer.Write(data[:room])
		buffer.overflow = true
		return len(data), nil
	}
	return buffer.Buffer.Write(data)
}

// Executable resolves the tailscale command-line client: tailscale on PATH,
// then the locations the Tailscale packages install it to.
func Executable() (string, error) {
	if executable, err := exec.LookPath("tailscale"); err == nil {
		return executable, nil
	}
	home, _ := os.UserHomeDir()
	for _, path := range fallbackPaths(runtime.GOOS, os.Getenv, home) {
		if isExecutable(path) {
			return path, nil
		}
	}
	return "", ErrNotFound
}

// fallbackPaths lists where Tailscale installs its command-line client on each
// platform, for a desktop application whose PATH may not include it.
func fallbackPaths(goos string, getenv func(string) string, home string) []string {
	var paths []string
	switch goos {
	case "darwin":
		paths = []string{
			"/Applications/Tailscale.app/Contents/MacOS/Tailscale",
			"/usr/local/bin/tailscale",
			"/opt/homebrew/bin/tailscale",
		}
		if home != "" {
			paths = append(paths, home+"/bin/tailscale")
		}
	case "windows":
		for _, variable := range []string{"ProgramFiles", "ProgramFiles(x86)", "LocalAppData"} {
			if dir := strings.TrimRight(getenv(variable), `\/`); dir != "" {
				paths = append(paths, dir+`\Tailscale\tailscale.exe`)
			}
		}
	default:
		paths = []string{
			"/usr/bin/tailscale",
			"/usr/local/bin/tailscale",
			"/snap/bin/tailscale",
		}
		if home != "" {
			paths = append(paths, home+"/.local/bin/tailscale")
		}
	}
	return paths
}

func isExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return runtime.GOOS == "windows" || info.Mode().Perm()&0o111 != 0
}
