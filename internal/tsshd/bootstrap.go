package tsshd

import (
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// DefaultPortRange is the UDP port range tsshd listens on when no explicit
// port range is configured.
const DefaultPortRange = "61001-61999"

// ErrUnsupported is returned on platforms where direct tsshd connections are
// not supported (such as the WebAssembly browser build).
var ErrUnsupported = errors.New("tsshd: not supported on this platform")

// ErrClosed is returned when an operation is attempted on a closed client.
var ErrClosed = errors.New("tsshd: client closed")

// ErrCode is an enumeration for tsshd public protocol errors.
type ErrCode int

const (
	// ErrProhibited indicates an administratively prohibited request.
	ErrProhibited ErrCode = 101
	// ErrNotPty indicates the session does not support a PTY.
	ErrNotPty ErrCode = 102
)

func (c ErrCode) String() string {
	switch c {
	case ErrProhibited:
		return "ErrProhibited"
	case ErrNotPty:
		return "ErrNotPty"
	default:
		return fmt.Sprintf("ErrCode(%d)", c)
	}
}

// Error is a structured error returned by a remote tsshd server.
type Error struct {
	Code ErrCode
	Msg  string
}

func (e *Error) Error() string {
	if e.Code == 0 {
		return e.Msg
	}
	return fmt.Sprintf("%s: %s", e.Code.String(), e.Msg)
}

// ServerInfo is the JSON object tsshd prints to stdout when it starts.
type ServerInfo struct {
	ServerVer  string `json:",omitempty"`
	ProtoVer   int    `json:",omitempty"`
	Port       int    `json:",omitempty"`
	Mode       string `json:",omitempty"`
	Pass       string `json:",omitempty"`
	Salt       string `json:",omitempty"`
	ServerCert string `json:",omitempty"`
	ClientCert string `json:",omitempty"`
	ClientKey  string `json:",omitempty"`
	ProxyKey   string `json:",omitempty"`
	ClientID   uint64 `json:",omitempty"`
	ServerID   uint64 `json:",omitempty"`
	ProxyMode  string `json:",omitempty"`
	MTU        uint16 `json:",omitempty"`
}

// CommandOptions configures the remote tsshd bootstrap command line.
type CommandOptions struct {
	// Path is the remote tsshd executable; empty uses "tsshd".
	Path string
	// Port is an optional port or port range specification (e.g. "61001-61999").
	Port string
	// TCP asks tsshd to listen for UDP-over-TCP framing (used when dialing
	// through an outbound TCP proxy).
	TCP bool
	// ConnectTimeout overrides tsshd's initial client connection timeout when
	// positive and different from the 10s default.
	ConnectTimeout time.Duration
	// Windows omits the Unix PATH prefix when the remote host is Windows.
	Windows bool
}

// ParseServerInfo extracts and validates the ServerInfo JSON object from the
// stdout of a remote tsshd bootstrap invocation. Any surrounding login banner,
// BEL title sequence or ANSI escapes are ignored.
func ParseServerInfo(raw string) (*ServerInfo, error) {
	cleaned := strings.TrimSpace(stripANSI(raw))
	if cleaned == "" {
		return nil, errors.New("tsshd: empty server output")
	}
	if pos := strings.LastIndexByte(cleaned, '\a'); pos >= 0 {
		cleaned = cleaned[pos+1:]
	}
	start := strings.IndexByte(cleaned, '{')
	end := strings.LastIndexByte(cleaned, '}')
	if start < 0 || end <= start {
		return nil, fmt.Errorf("tsshd: unexpected server output: %s", strconv.QuoteToASCII(cleaned))
	}
	payload := cleaned[start : end+1]
	payload = strings.ReplaceAll(payload, "\r", "")
	payload = strings.ReplaceAll(payload, "\n", "")

	var info ServerInfo
	if err := json.Unmarshal([]byte(payload), &info); err != nil {
		return nil, fmt.Errorf("tsshd: invalid server info: %w", err)
	}
	if info.Port <= 0 || info.Port > 65535 {
		return nil, fmt.Errorf("tsshd: invalid server port %d", info.Port)
	}
	return &info, nil
}

// NormalizePortRanges validates and formats a tsshd port specification such as
// "61001", "61001-61999" or "61001, 61010-61020". An empty string is valid and
// returns "", true (meaning tsshd's default port range).
func NormalizePortRanges(spec string) (string, bool) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return "", true
	}
	var ranges [][2]uint16
	addRange := func(lowText string, highText *string) bool {
		low, err := strconv.ParseUint(lowText, 10, 16)
		if err != nil || low == 0 {
			return false
		}
		high := low
		if highText != nil {
			high, err = strconv.ParseUint(*highText, 10, 16)
			if err != nil || high == 0 {
				return false
			}
		}
		if low > high {
			return false
		}
		ranges = append(ranges, [2]uint16{uint16(low), uint16(high)})
		return true
	}

	for _, seg := range strings.Split(spec, ",") {
		tokens := strings.Fields(seg)
		if len(tokens) == 0 {
			return "", false
		}
		k := -1
		for i := 0; i < len(tokens); i++ {
			token := tokens[i]
			if strings.Contains(token, "-") && token != "-" {
				parts := strings.Split(token, "-")
				if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
					return "", false
				}
				if !addRange(parts[0], &parts[1]) {
					return "", false
				}
				continue
			}
			if token == "-" {
				if i == 0 || i+1 >= len(tokens) || i-1 <= k {
					return "", false
				}
				if !addRange(tokens[i-1], &tokens[i+1]) {
					return "", false
				}
				k = i + 1
				i++
				continue
			}
			if i+1 < len(tokens) && tokens[i+1] == "-" {
				continue
			}
			if i > 0 && tokens[i-1] == "-" {
				return "", false
			}
			if !addRange(token, nil) {
				return "", false
			}
		}
	}
	if len(ranges) == 0 {
		return "", false
	}
	var out strings.Builder
	for i, r := range ranges {
		if i > 0 {
			out.WriteByte(',')
		}
		if r[0] == r[1] {
			fmt.Fprintf(&out, "%d", r[0])
		} else {
			fmt.Fprintf(&out, "%d-%d", r[0], r[1])
		}
	}
	return out.String(), true
}

// ValidatePortRange reports whether spec is empty or a valid tsshd port range.
func ValidatePortRange(spec string) bool {
	_, ok := NormalizePortRanges(spec)
	return ok
}

// BuildCommand builds the shell command that starts tsshd on the remote host.
func BuildCommand(opts CommandOptions) string {
	var buf strings.Builder
	path := strings.TrimSpace(opts.Path)
	if path == "" {
		path = "tsshd"
		if !opts.Windows {
			buf.WriteString(`PATH="$PATH:/usr/local/bin:/opt/homebrew/bin:/usr/local/sbin"; export PATH; `)
		}
	}
	buf.WriteString(path)
	if opts.TCP {
		buf.WriteString(" --tcp")
	}
	if normalized, ok := NormalizePortRanges(opts.Port); ok && normalized != "" {
		buf.WriteString(" --port ")
		buf.WriteString(normalized)
	}
	if secs := int(opts.ConnectTimeout / time.Second); secs > 0 && secs != 10 {
		fmt.Fprintf(&buf, " --connect-timeout %d", secs)
	}
	return buf.String()
}

// stripANSI removes ANSI CSI/OSC escape sequences from console output.
func stripANSI(s string) string {
	if !strings.ContainsRune(s, '\x1b') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '\x1b' {
			out.WriteByte(s[i])
			i++
			continue
		}
		if i+1 >= len(s) {
			break
		}
		switch s[i+1] {
		case '[': // CSI
			i += 2
			for i < len(s) && (s[i] < 0x40 || s[i] > 0x7e) {
				i++
			}
			if i < len(s) {
				i++
			}
		case ']': // OSC
			i += 2
			for i < len(s) {
				if s[i] == '\a' {
					i++
					break
				}
				if s[i] == '\x1b' && i+1 < len(s) && s[i+1] == '\\' {
					i += 2
					break
				}
				i++
			}
		default:
			i += 2
		}
	}
	return out.String()
}
