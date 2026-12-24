package rdp

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"time"
	"unicode/utf16"

	"motty/internal/rdpcore/protocol/egfx"
)

// LevelTrace is a custom slog level for per-tile/pixel diagnostic dumps.
const LevelTrace = slog.LevelDebug - 4

// KeyboardMode controls how keyboard input is sent to the server.
type KeyboardMode int

const (
	KeyboardScancode KeyboardMode = iota // Send physical scancodes (remote layout determines characters)
	KeyboardUnicode                      // Send unicode codepoints for printable chars (local layout)
)

// SecurityMode chooses the security protocols the connection may negotiate.
type SecurityMode int

const (
	// SecurityNegotiate asks for Enhanced RDP Security: TLS with NLA
	// (CredSSP) first, then TLS alone. A server that offers only Standard RDP
	// Security is refused: that layer derives its keys from a server key that
	// is never authenticated, so anyone on the path can read the credentials
	// and the session.
	SecurityNegotiate SecurityMode = iota
	// SecurityStandard asks for Standard RDP Security only, with no TLS and no
	// NLA. Older servers, and servers whose administrator configured the RDP
	// security layer, require it. The traffic is RC4-encrypted, but from an
	// unauthenticated server key, so it is not protection against an attacker
	// on the path.
	SecurityStandard
	// SecurityTLSOnly uses TLS without CredSSP. The server must allow sign-in
	// over TLS after the RDP connection is established.
	SecurityTLSOnly
)

// Options configures the RDP client connection.
//
// Motty divergence from upstream: Dial and VerifyCertificate replace the
// hard-coded net.DialTimeout and tls.Config{InsecureSkipVerify: true}; the
// drive, printer, serial, parallel, smartcard, USB and camera options are gone
// with their packages. Audio output (Sound) and microphone input (AudioInput)
// are the redirections Motty exposes. See ../../docs/remote-desktop.md.
type Options struct {
	// Connection
	Host string // Target hostname or IP (TLS server name, NLA target)
	Port int    // Target port (default: 3389)

	// Dial opens the byte stream to Host:Port. Nil dials TCP directly. The
	// client calls it again if the server needs a second connection (TLS
	// version fallback).
	Dial func(ctx context.Context, network, address string) (net.Conn, error)
	// VerifyCertificate is called with the DER of the server's certificate
	// after every TLS handshake, before any credential is sent. Returning an
	// error aborts the connection. Nil accepts any certificate: callers must
	// set it.
	VerifyCertificate func(der []byte) error

	// Security selects the protocol the client may negotiate. The zero value
	// refuses Standard RDP Security, whose keys are not authenticated.
	Security SecurityMode

	// LegacyTLS offers the TLS 1.0-1.2 cipher suites that use RSA key exchange,
	// including AES-CBC, to a server that offers nothing else. Go leaves those
	// suites out by default: RSA key exchange has no forward secrecy and CBC
	// has known weaknesses. Only an old server needs it; modern servers keep
	// negotiating ECDHE, because the modern suites stay in the offer.
	LegacyTLS bool

	// StandardSecurityFallback lets a SecurityNegotiate connection accept
	// Standard RDP Security from a server that offers nothing else. TLS and
	// NLA are still asked for first, so a server that offers them is not
	// downgraded. As there is no TLS certificate then, VerifyCertificate is
	// given the server's RSA public key instead (PKIX DER) before any
	// credential is sent, so a caller that pins it notices an attacker on the
	// path who answers for the server. Off refuses such a server with
	// ErrStandardSecurityOnly.
	StandardSecurityFallback bool

	// RawNTLM starts CredSSP with unwrapped NTLM tokens instead of SPNEGO
	// tokens. TLS, NTLMv2 MIC/channel binding and CredSSP public-key
	// verification stay in force. It is for a server whose SPNEGO support is
	// broken, such as one built on an old IronRDP/sspi-rs, and is off by
	// default: a server that requires SPNEGO rejects it.
	RawNTLM bool

	// Authentication
	Username string // Login username
	Password string // Login password
	Domain   string // Windows domain (optional)

	// AskRedirectPassword is called when the server redirects the connection
	// to an account other than Username and Domain and sends no password for
	// it (Motty addition): the user's own password is never offered to another
	// account, and asking beats a logon bound to fail with an empty one. It is
	// called before the password's first use (under TLS and NLA after the
	// target's certificate was checked; Standard RDP Security has none to
	// check), at most once per account for the life of the
	// Client: reconnections reuse the answer. An error ends the attempt, and
	// later ones to that account, as a refused logon. Nil sends no password,
	// as upstream did.
	AskRedirectPassword func(domain, username string) (string, error)

	// AlternateShell is the program the server starts instead of its default
	// desktop shell. Bastion hosts that carry one-time single sign-on
	// credentials in this field (ActiveX StartProgram, FreeRDP /shell) need it.
	// Empty asks for the normal desktop. Motty: upstream never sent it.
	AlternateShell string

	// Display
	Width              uint16 // Desktop width in pixels
	Height             uint16 // Desktop height in pixels
	Depth              uint16 // Color depth (8, 15, 16, 24, or 32)
	DesktopScaleFactor uint32 // DPI scale percent (100–500, 0 = don't send)
	DeviceScaleFactor  uint32 // Device scale (100, 140, or 180, 0 = don't send)
	GFX                bool   // Enable RDPGFX graphics pipeline (EGFX)
	NoAVC              bool   // Disable H.264/AVC codec (force RemoteFX/ClearCodec)
	// H264DecoderFactory, when set, enables H.264/AVC in the graphics
	// pipeline: the factory is called once per AVC surface to create that
	// surface's decoder, the decoded picture is blitted into the surface, and
	// AVC444/AVC444v2 pictures have their two YUV 4:2:0 views combined. Nil,
	// or NoAVC, leaves H.264 out of the advertised capabilities so the server
	// sends RemoteFX or ClearCodec.
	H264DecoderFactory egfx.H264DecoderFactory
	// H264TextureDecoderFactory, when set, enables AVC420 with a GPU decoder
	// that draws each surface into a shared texture the window renderer
	// samples directly, instead of reading the picture back through memory.
	// It takes precedence over H264DecoderFactory for AVC420; a surface whose
	// GPU decoder cannot be created falls back to H264DecoderFactory when one
	// is set, and an AVC444 picture moves the surface to that CPU path. Nil
	// leaves the CPU path.
	H264TextureDecoderFactory egfx.H264TextureDecoderFactory

	// Experience (visual effects)
	Wallpaper          bool // Show desktop wallpaper
	FullWindowDrag     bool // Show window contents while dragging
	MenuAnimations     bool // Enable menu animations
	Theming            bool // Enable visual themes (Aero/Luna)
	CursorShadow       bool // Show cursor shadow
	CursorSettings     bool // Apply cursor blink settings
	FontSmoothing      bool // Enable ClearType font smoothing
	DesktopComposition bool // Enable Desktop Window Manager (Aero Glass)

	// Redirect
	Clipboard bool // Redirect clipboard (default: true)
	// Sound, when set, plays the server's audio over the "rdpsnd" static
	// channel or the AUDIO_PLAYBACK_DVC dynamic channel (Windows 11 uses the
	// latter). It is called during channel negotiation with the PCM format the
	// client will accept (16-bit signed little-endian, one or two channels);
	// the client closes the returned writer when the audio channel or the
	// connection ends. Nil asks the server for no audio. The server may still
	// send compressed formats, which are not offered and therefore not used.
	Sound func(sampleRate uint32, channels uint16) (io.WriteCloser, error)
	// AudioInput, when set, redirects the local microphone to the server over
	// the AUDIO_INPUT dynamic virtual channel (MS-RDPEAI). It is called when
	// the server opens a recording stream with the negotiated 16-bit signed
	// little-endian PCM format and the desired frames per packet; the client
	// reads whole captured frames from the returned reader and closes it when
	// recording stops or the connection ends. Nil asks the server for no
	// microphone redirection.
	AudioInput func(sampleRate uint32, channels uint16, framesPerPacket uint32) (io.ReadCloser, error)
	// Drives shares local directories with the server as network drives over
	// the "rdpdr" static channel (MS-RDPEFS). Motty: restored from upstream
	// with the drive device only.
	Drives []DriveRedirect

	// Session
	ConsoleSession bool // Connect to the console (admin) session
	// TimeZone returns the zone the Client Info PDU reports, asked at each
	// connection; nil reports time.Local, which Go reads once at start.
	// Motty: upstream reported UTC.
	TimeZone func() *time.Location

	// Auto-reconnect
	AutoReconnect        bool // Reconnect automatically on connection loss
	MaxReconnectAttempts int  // Max reconnect attempts (0 = unlimited)

	// Multi-monitor
	// When set, defines the pre-connect monitor topology sent via TS_UD_CS_MONITOR.
	// Exactly one monitor must be marked Primary and must be at position (0,0).
	// When nil, single-monitor behavior is used (Width x Height).
	Monitors []MonitorConfig

	// Logging
	Logger *slog.Logger // nil = silent (discard handler)

	// Input
	KeyboardMode KeyboardMode // Keyboard input mode (default: KeyboardScancode)

	// Advanced
	Cookie string // Routing cookie (optional)
}

// MonitorConfig describes a single monitor in a multi-monitor topology.
type MonitorConfig struct {
	X, Y          int  // Position in virtual desktop (pixels)
	Width, Height int  // Resolution (pixels)
	Primary       bool // Primary monitor (exactly one required)
}

// DefaultOptions returns Options with sensible defaults.
func DefaultOptions() *Options {
	return &Options{
		Logger:         slog.New(slog.DiscardHandler),
		Port:           3389,
		Width:          1600,
		Height:         900,
		Depth:          32,
		Clipboard:      true,
		Theming:        true,
		CursorShadow:   true,
		CursorSettings: true,
		FontSmoothing:  true,
	}
}

// Validate checks that required options are set
func (o *Options) Validate() error {
	if o.Host == "" {
		return ErrNoHost
	}
	if o.Port <= 0 || o.Port > 65535 {
		o.Port = 3389
	}
	if o.Width == 0 {
		o.Width = 1024
	}
	if o.Height == 0 {
		o.Height = 768
	}
	if o.Depth == 0 {
		o.Depth = 32
	}
	// Validate DPI scale: only Windows-supported levels are accepted.
	if o.DesktopScaleFactor != 0 {
		switch o.DesktopScaleFactor {
		case 100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500:
			// valid
		default:
			return fmt.Errorf("desktop-scale %d is not supported; use 100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, or 500", o.DesktopScaleFactor)
		}
	}
	if o.DeviceScaleFactor != 0 && o.DeviceScaleFactor != 100 && o.DeviceScaleFactor != 140 && o.DeviceScaleFactor != 180 {
		o.DeviceScaleFactor = 0
	}
	// Validate multi-monitor topology
	if len(o.Monitors) > 0 {
		primaryCount := 0
		for i := range o.Monitors {
			m := &o.Monitors[i]
			if m.Primary {
				primaryCount++
				if m.X != 0 || m.Y != 0 {
					return ErrMonitorPrimaryPosition
				}
			}
			// Force even width
			m.Width &^= 1
		}
		if primaryCount != 1 {
			return ErrMonitorPrimaryCount
		}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if !ValidAlternateShell(o.AlternateShell) {
		return ErrInvalidAlternateShell
	}
	return nil
}

// MaxAlternateShellBytes is the largest alternate shell the Client Info PDU
// can carry: cbAlternateShell is a uint16 byte count and the terminator takes
// two of those bytes.
const MaxAlternateShellBytes = 0xfffe

// ValidAlternateShell reports whether s fits the Client Info PDU alternate
// shell field. It must be one line and at most MaxAlternateShellBytes in UTF-16.
func ValidAlternateShell(s string) bool {
	if s == "" {
		return true
	}
	for i := 0; i < len(s); i++ {
		if s[i] == 0 || s[i] == '\r' || s[i] == '\n' {
			return false
		}
	}
	return len(utf16.Encode([]rune(s)))*2 <= MaxAlternateShellBytes
}

// DriveRedirect configures a local directory to be shared as a network drive.
type DriveRedirect struct {
	Name      string // Drive name visible to the server (truncated to 8 chars)
	LocalPath string // Local directory path to share
	ReadOnly  bool   // If true, the server cannot modify files
}
