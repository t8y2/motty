// Package desktopremote defines the messages between the browser workbench and
// the relay's remote-desktop service: the relay runs the VNC/RDP/SPICE client
// and sends framebuffer updates, while the page sends input and paints them.
package desktopremote

import (
	"encoding/binary"
	"errors"
	"time"

	"motty/internal/desktop"
	"motty/internal/rfb"
)

// Request opens one remote desktop on the relay. It carries the same choices
// desktop.Options describes, without the local-only audio and drive features.
type Request struct {
	Protocol              string           `json:"protocol"`
	Address               string           `json:"address"`
	Port                  int              `json:"port"`
	Timeout               time.Duration    `json:"timeout,omitempty"`
	KeepAlive             time.Duration    `json:"keep_alive,omitempty"`
	Username              string           `json:"username,omitempty"`
	Domain                string           `json:"domain,omitempty"`
	ViaSSH                bool             `json:"via_ssh,omitempty"`
	TunnelID              string           `json:"tunnel_id,omitempty"`
	TunnelRelay           string           `json:"tunnel_relay,omitempty"`
	Encrypted             bool             `json:"encrypted,omitempty"`
	Clipboard             bool             `json:"clipboard,omitempty"`
	ShowLocalPointer      bool             `json:"show_local_pointer,omitempty"`
	ColorDepth            int              `json:"color_depth,omitempty"`
	Encoding              desktop.Encoding `json:"encoding,omitempty"`
	Width                 int              `json:"width,omitempty"`
	Height                int              `json:"height,omitempty"`
	Scale                 float32          `json:"scale,omitempty"`
	Console               bool             `json:"console,omitempty"`
	AlternateShell        string           `json:"alternate_shell,omitempty"`
	StandardSecurity      bool             `json:"standard_security,omitempty"`
	AllowStandardSecurity bool             `json:"allow_standard_security,omitempty"`
	TLSOnly               bool             `json:"tls_only,omitempty"`
	LegacyTLS             bool             `json:"legacy_tls,omitempty"`
	RawNTLM               bool             `json:"raw_ntlm,omitempty"`
	NoH264                bool             `json:"no_h264,omitempty"`
	VNCAuthOnly           bool             `json:"vnc_auth_only,omitempty"`
	VNCServerName         string           `json:"vnc_server_name,omitempty"`
	SpiceTLS              bool             `json:"spice_tls,omitempty"`
	Effects               *desktop.Effects `json:"effects,omitempty"`
	LockKeys              desktop.LockKeys `json:"lock_keys,omitempty"`
	// TimeZone is the browser's IANA time zone, as Intl reports it, which an
	// RDP session reports to the server in place of the relay's own.
	TimeZone string `json:"time_zone,omitempty"`
}

// AskFuncs are the browser-side callbacks the relay calls when a desktop
// handshake needs a person: credentials, or trust decisions for a server key.
type AskFuncs struct {
	AskPassword       func() (string, error)
	AskCredentials    func() (username, password string, err error)
	VerifyCertificate func(address string, der []byte) error
	VerifyServerKey   func(address string, der []byte) error
}

// Ask is a question the relay-side protocol client needs answered by the
// browser's desktop dialog.
type Ask struct {
	Kind    string `json:"kind"`
	Address string `json:"address,omitempty"`
	DER     []byte `json:"der,omitempty"`
}

// Answer is the browser's reply to Ask.
type Answer struct {
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	Accept   bool   `json:"accept,omitempty"`
	Save     bool   `json:"save,omitempty"`
	Error    string `json:"error,omitempty"`
}

// Ask kinds.
const (
	AskPassword    = "password"
	AskCredentials = "credentials"
	AskCertificate = "certificate"
	AskServerKey   = "server_key"
)

// Message is one JSON control message in either direction.
type Message struct {
	Op         string            `json:"op"`
	ID         uint64            `json:"id,omitempty"`
	Request    *Request          `json:"request,omitempty"`
	Error      string            `json:"error,omitempty"`
	Info       *desktop.Info     `json:"info,omitempty"`
	Ask        *Ask              `json:"ask,omitempty"`
	Answer     *Answer           `json:"answer,omitempty"`
	X          int               `json:"x,omitempty"`
	Y          int               `json:"y,omitempty"`
	Width      int               `json:"width,omitempty"`
	Height     int               `json:"height,omitempty"`
	Buttons    desktop.Buttons   `json:"buttons,omitempty"`
	Wheel      desktop.Wheel     `json:"wheel,omitempty"`
	Key        *desktop.KeyEvent `json:"key,omitempty"`
	Text       string            `json:"text,omitempty"`
	Active     bool              `json:"active,omitempty"`
	Shared     bool              `json:"shared,omitempty"`
	KeepLocal  bool              `json:"keep_local,omitempty"`
	ColorDepth int               `json:"color_depth,omitempty"`
	Encoding   desktop.Encoding  `json:"encoding,omitempty"`
	LockKeys   desktop.LockKeys  `json:"lock_keys,omitempty"`
	Bells      int               `json:"bells,omitempty"`

	CanRefreshFrame bool                          `json:"can_refresh_frame,omitempty"`
	VNCUnsupported  bool                          `json:"vnc_unsupported,omitempty"`
	VNCSecurity     *rfb.UnsupportedSecurityError `json:"vnc_security,omitempty"`
}

// OpenFailure keeps the original text for older browsers while allowing the
// workbench to distinguish unsupported VNC modes from transient failures.
func OpenFailure(err error) Message {
	m := Message{Op: OpFailed, Error: err.Error()}
	if errors.Is(err, rfb.ErrUnsupported) {
		m.VNCUnsupported = true
		errors.As(err, &m.VNCSecurity)
	}
	return m
}

type unsupportedVNC struct {
	error
	cause error
}

func (e unsupportedVNC) Unwrap() error { return e.cause }

func (m Message) OpenError() error {
	if m.Error == "" {
		return errors.New("web desktop: failed to open")
	}
	err := errors.New(m.Error)
	if !m.VNCUnsupported {
		return err
	}
	cause := rfb.ErrUnsupported
	if m.VNCSecurity != nil {
		cause = m.VNCSecurity
	}
	return unsupportedVNC{err, cause}
}

// Control operations.
const (
	OpOpen         = "open"
	OpReady        = "ready"
	OpFailed       = "failed"
	OpAsk          = "ask"
	OpAnswer       = "ask_answer"
	OpPointer      = "pointer"
	OpWheel        = "wheel"
	OpKey          = "key"
	OpText         = "text"
	OpClipboard    = "clipboard"
	OpSetClipboard = "set_clipboard"
	OpActive       = "active"
	OpQuality      = "quality"
	OpRefreshFrame = "refresh_frame"
	OpLockKeys     = "lock_keys"
	OpShared       = "shared"
	OpBell         = "bell"
	OpEnded        = "ended"
	OpClose        = "close"
)

// Binary framebuffer frame kinds.
const (
	FrameResize byte = 1
	FrameUpdate byte = 2
)

// ResizeFrame encodes a picture size change.
func ResizeFrame(width, height int) []byte {
	frame := make([]byte, 1+8)
	frame[0] = FrameResize
	binary.BigEndian.PutUint32(frame[1:5], uint32(width))
	binary.BigEndian.PutUint32(frame[5:9], uint32(height))
	return frame
}

// UpdateFrame encodes a dense BGRA rectangle.
func UpdateFrame(x, y, width, height int, pix []byte) []byte {
	frame := make([]byte, 1+16+len(pix))
	frame[0] = FrameUpdate
	binary.BigEndian.PutUint32(frame[1:5], uint32(x))
	binary.BigEndian.PutUint32(frame[5:9], uint32(y))
	binary.BigEndian.PutUint32(frame[9:13], uint32(width))
	binary.BigEndian.PutUint32(frame[13:17], uint32(height))
	copy(frame[17:], pix)
	return frame
}

// FrameHeader is the fixed part of a binary frame.
type FrameHeader struct {
	Kind          byte
	X, Y          int
	Width, Height int
	PixelsOffset  int
}

// DecodeFrameHeader parses a binary framebuffer frame's header.
func DecodeFrameHeader(frame []byte) (FrameHeader, bool) {
	if len(frame) < 1 {
		return FrameHeader{}, false
	}
	switch frame[0] {
	case FrameResize:
		if len(frame) < 9 {
			return FrameHeader{}, false
		}
		return FrameHeader{
			Kind:   FrameResize,
			Width:  int(binary.BigEndian.Uint32(frame[1:5])),
			Height: int(binary.BigEndian.Uint32(frame[5:9])),
		}, true
	case FrameUpdate:
		if len(frame) < 17 {
			return FrameHeader{}, false
		}
		return FrameHeader{
			Kind:         FrameUpdate,
			X:            int(binary.BigEndian.Uint32(frame[1:5])),
			Y:            int(binary.BigEndian.Uint32(frame[5:9])),
			Width:        int(binary.BigEndian.Uint32(frame[9:13])),
			Height:       int(binary.BigEndian.Uint32(frame[13:17])),
			PixelsOffset: 17,
		}, true
	}
	return FrameHeader{}, false
}
