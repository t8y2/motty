package rfb

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strconv"
	"sync"
	"time"
)

// Limits on what a server may make the client allocate or wait for.
const (
	// MaxDimension is the largest width or height accepted, in pixels.
	MaxDimension = 16384
	// MaxPixels is the largest framebuffer accepted: 512 MiB of BGRA, enough
	// for multi-monitor 4K/8K desktops while still bounding server allocations.
	MaxPixels = 128 << 20

	maxNameLength   = 4096
	maxReasonLength = 4096
	// MaxClipboard is the longest clipboard text taken from a server or sent to one.
	MaxClipboard = 256 << 10
	// maxCutText is the longest cut-text message the client reads and throws away
	// rather than closing the connection.
	maxCutText = 16 << 20
	// maxFencePayload is the Fence extension's own limit on a fence's data.
	maxFencePayload = 64
	// keepAliveInterval is how long a VNC connection may stay silent before it
	// sends the server's own keepalive. RealVNC Viewer uses 30 seconds; 15 also
	// covers the shorter idle timeouts a server may be configured with.
	keepAliveInterval = 15 * time.Second
	// maxZRLE bounds the compressed bytes of one ZRLE rectangle beyond what the
	// rectangle's own size explains.
	maxZRLEExtra = 1 << 20
)

// Errors a caller may want to tell apart.
var (
	// ErrAuthRequired means the server asks for a password and none was given.
	ErrAuthRequired = errors.New("rfb: the server asks for a password")
	// ErrAuthFailed means the server refused the password.
	ErrAuthFailed = errors.New("rfb: authentication failed")
	// ErrServerKeyRequired means RSA-AES was offered without a way to verify
	// the server's identity. Credentials must not be sent to an unverified key.
	ErrServerKeyRequired = errors.New("rfb: the server's RSA key must be verified")
	// ErrUnsupported means the server offers nothing this client can speak.
	ErrUnsupported = errors.New("rfb: no supported security type")
	// ErrProtocol means the server broke the protocol or exceeded a limit.
	ErrProtocol = errors.New("rfb: protocol error")
)

// ServerError is a refusal the server explained in words.
type ServerError struct{ Reason string }

func (err *ServerError) Error() string {
	return "rfb: the server refused the connection: " + err.Reason
}

// Encoding numbers of RFC 6143 and the pseudo-encodings used here.
const (
	EncodingRaw         int32 = 0
	EncodingCopyRect    int32 = 1
	EncodingRRE         int32 = 2
	EncodingHextile     int32 = 5
	EncodingZRLE        int32 = 16
	encodingCursor      int32 = -239
	encodingLastRect    int32 = -224
	encodingDesktopSize int32 = -223
	// encodingExtendedDesktopSize carries the desktop's size together with the
	// screens it is made of (the ExtendedDesktopSize pseudo-encoding). A server
	// that supports it answers a client asking for both with it and never with
	// encodingDesktopSize.
	encodingExtendedDesktopSize int32 = -308
	// encodingFence and encodingUltraVNCKeepAlive are the pseudo-encodings of
	// the two idle keepalives a server may offer (see keepAlive). Fence is the
	// RFB extension RealVNC and TigerVNC speak; the other is UltraVNC's.
	encodingFence             int32 = -312
	encodingUltraVNCKeepAlive int32 = -32767 // 0xFFFF8001
	// encodingDisplayInfo2 is macOS Screen Sharing's DisplayInfo2 pseudo-encoding:
	// the displays the Mac has, where each sits in the framebuffer when all are
	// shown together, and the one it shows.
	encodingDisplayInfo2 int32 = 1105
	// messageSelectDisplay is macOS Screen Sharing's SetDisplay client message:
	// it asks for one display alone, or every display together.
	messageSelectDisplay byte = 0x0d
	// messageDisplayInfo2 is macOS Screen Sharing's DisplayInfo2 server message,
	// carrying the same payload as the pseudo-encoding outside a
	// FramebufferUpdate.
	messageDisplayInfo2 byte = 0x51
)

// AllDisplays is the display id macOS Screen Sharing reports in DisplayInfo2
// when it draws every display together, and takes in SelectDisplay for that
// picture.
const AllDisplays uint32 = 0xFFFFFFFF

// DefaultEncodings is the preference order sent to the server: the most
// compact first, Raw last as what every server must support.
var DefaultEncodings = []int32{EncodingZRLE, EncodingHextile, EncodingRRE, EncodingCopyRect, EncodingRaw, encodingExtendedDesktopSize, encodingDesktopSize, encodingDisplayInfo2, encodingExtendedClipboard, encodingCursor, encodingFence, encodingUltraVNCKeepAlive}

// PreferEncoding is DefaultEncodings with encoding moved to the front, which is
// how a client tells the server which one to use when it supports several. The
// others stay behind it, because a server may not offer the one preferred and
// every server must handle Raw. CopyRect, DesktopSize and the rest are not
// alternatives to a pixel encoding, so a preference for one of them is
// ignored and DefaultEncodings is returned.
func PreferEncoding(encoding int32) []int32 {
	switch encoding {
	case EncodingZRLE, EncodingHextile, EncodingRRE, EncodingRaw:
	default:
		return DefaultEncodings
	}
	order := make([]int32, 0, len(DefaultEncodings))
	order = append(order, encoding)
	for _, other := range DefaultEncodings {
		if other != encoding {
			order = append(order, other)
		}
	}
	return order
}

// Screen is one display of a desktop the server describes, covering the given
// rectangle of the framebuffer. ID stays the same for the life of the screen.
type Screen struct {
	ID            uint32
	X, Y          int
	Width, Height int
}

// Display is one display macOS Screen Sharing describes in DisplayInfo2: its
// id, the rectangle it covers in the framebuffer when every display is shown
// together, and whether it is the main display.
type Display struct {
	ID            uint32
	X, Y          int
	Width, Height int
	Main          bool
}

// DisplayInfo is the display layout macOS Screen Sharing sends in DisplayInfo2:
// the displays it has and the one it shows, AllDisplays when it draws every
// display together. The framebuffer's size arrives through Sink.Resize.
type DisplayInfo struct {
	Shown    uint32
	Displays []Display
}

// Sink receives what the server draws. Calls come from the goroutine that runs
// Client.Run, in the order of the protocol. Pixels are blue, green, red and one
// unused byte, rows Stride bytes apart; pix is only valid during the call.
type Sink interface {
	// Resize is the framebuffer's size at the start and whenever the server
	// changes it. The content after it is undefined until updates arrive.
	Resize(width, height int)
	// Screens is the screen layout the server describes (the
	// ExtendedDesktopSize pseudo-encoding), in the order it sent it: the
	// rectangle of the framebuffer each display covers. A server that does not
	// describe its screens never calls it; one that does calls it whenever the
	// layout changes, and after Resize when the size changed with it. screens is
	// only valid during the call.
	Screens(screens []Screen)
	// DisplayInfo is the display layout macOS Screen Sharing describes
	// (DisplayInfo2): the displays, the rectangle of each in the picture of all
	// of them together, and the one shown. A server that does not speak the
	// pseudo-encoding never calls it. Displays is only valid during the call.
	DisplayInfo(info DisplayInfo)
	Update(x, y, width, height int, pix []byte, stride int)
	// Copy moves a rectangle already on the framebuffer; source and destination
	// may overlap.
	Copy(x, y, width, height, fromX, fromY int)
	Fill(x, y, width, height int, blue, green, red byte)
	Bell()
	// ServerText is the server's clipboard, as UTF-8, at most MaxClipboard bytes.
	ServerText(text string)
	// Flush marks the end of a FramebufferUpdate, waking the presenter once
	// rather than for each decoded rectangle.
	Flush()
	// Cursor informs the sink of a pointer shape and its hotspot, or an empty
	// shape when width or height is zero.
	Cursor(hotX, hotY, width, height int, bgra []byte)
}

// Config describes how to connect.
type Config struct {
	// Username is the system account for RSA-AES UserPass, Apple Remote
	// Desktop (ARD), and UltraVNC MS-Logon II authentication. Traditional VNC
	// Authentication ignores it.
	Username string
	// Password is the VNC password. Empty means none: a server that asks for one
	// then fails the connection with ErrAuthRequired.
	Password string
	// AskPassword, when set, is called during the handshake, on the connecting
	// goroutine, if the server wants a password and Password is empty: it may block
	// while the user types it (the handshake's timeout is paused meanwhile) and the
	// same connection goes on with the answer, as a viewer's password dialog does.
	// Returning an error ends the connection with it.
	AskPassword func() (string, error)
	// AskCredentials supplies the system account and password after RSA-AES
	// has authenticated the server key. When present, it takes precedence over
	// Username/Password for UserPass, keeping system and VNC passwords separate.
	// The handshake timeout is paused while the callback waits for the user.
	AskCredentials func() (username, password string, err error)
	// VerifyServerKey decides whether the RSA-AES server's canonical PKIX DER
	// public key belongs to the intended host, before any credentials are sent.
	// Nil rejects RSA-AES; a callback error ends the connection without falling
	// back to a weaker security type. The user may take time to answer.
	VerifyServerKey func(publicKeyDER []byte) error
	// Exclusive asks the server to disconnect other clients. The default is a
	// shared session, so connecting does not throw out whoever is already there.
	Exclusive bool
	// Encodings overrides DefaultEncodings, in order of preference.
	Encodings []int32
	// PixelFormat is the pixel size the server is asked to send. The zero value
	// is Pixel32, which needs no conversion; Pixel16 and Pixel8 trade colours
	// for bandwidth.
	PixelFormat PixelFormat
	// Timeout bounds the handshake. Zero means 20 seconds.
	Timeout time.Duration
	// Clipboard starts the server's clipboard exchange during the handshake
	// for servers that need one: macOS Screen Sharing's pasteboard protocol
	// uses ViewerInfo, SetMode and AutoPasteboard before it sends anything.
	// Servers whose clipboard is driven by ServerCutText ignore it.
	Clipboard bool
}

// Client is one connection to a server. Methods other than Run may be called from
// any goroutine once Connect has returned.
type Client struct {
	conn net.Conn
	r    *bufio.Reader

	// Name is the desktop's name the server reported, with control characters
	// removed.
	Name string
	// Version is the protocol minor version used: 3, 7 or 8.
	Version int
	// Security is the security type used: 1 (None), 2 (VNC Authentication),
	// 5 (RSA-AES, with authentication and session encryption), 30 (Apple
	// Remote Desktop authentication), or 113 (UltraVNC MS-Logon II). Both 30
	// and 113 encrypt only the credentials.
	Security int
	// Encrypted reports protocol encryption; it does not describe an external
	// SSH tunnel used by the caller. RSA-AES keeps all subsequent RFB encrypted.
	// Apple Remote Desktop authentication encrypts the credentials only, so a
	// session that used it is not reported as encrypted.
	Encrypted bool
	// Apple reports that the server announced Apple's vendor protocol version
	// 003.889, as macOS Screen Sharing does. It speaks RFB 3.8 after that.
	Apple bool

	width, height int
	timeout       time.Duration

	// region is the part of the framebuffer the client asks the server to send
	// updates of; a zero width or height asks for all of it. It is set by
	// SetRequestRegion and reset when a resize leaves it outside the desktop.
	regionX, regionY, regionWidth, regionHeight int

	writeMu sync.Mutex

	mu      sync.Mutex
	active  bool // the user can see the desktop: ask for updates
	waiting bool // an update arrived while inactive, so none is asked for yet
	running bool

	// format is the pixel format the updates being decoded are in, which every
	// decoder reads and only the goroutine that runs Run touches. wireFormat is
	// the one most recently asked for; format becomes it at the first update
	// after formatChanged, which is the first one sent in answer to a request
	// made after the change (see SetQuality).
	format        PixelFormat
	wireFormat    PixelFormat
	formatChanged bool
	// pending is a quality change waiting for the reply to the request that is
	// outstanding, and refresh makes the next request ask for the whole desktop
	// so that the picture is redrawn in the new format.
	pending *qualityChange
	refresh bool

	// extClipboard is set when the server has agreed to the extended clipboard,
	// and clip is the text SendClipboard last sent, in the form the server asks
	// for (nil before any).
	extClipboard bool
	clip         []byte

	// Tight framing and its clipboard capabilities are set during Connect.
	tight, tightClipboardSend, tightClipboardReceive bool

	// clipSettled is set once it is known whether the server speaks the extended
	// clipboard; until then SendClipboard holds the text in clipPending.
	clipSettled bool
	clipPending string
	clipWaiting bool
	// clipWantNotify is set when the server's capabilities say it accepts a
	// Notify and answers it with a Request, so text follows the request. A
	// server that does not (libvncserver advertises text|request|peek|provide
	// without notify) is handed the text as an unsolicited Provide instead.
	clipWantNotify bool
	// clipMax is the largest unsolicited text the server said it takes; zero
	// means every change it wants announced with a Notify.
	clipMax int

	// appleStarted, appleMonitoring and the fetch state belong to macOS
	// Screen Sharing's pasteboard protocol (see apple_clipboard.go).
	appleStarted       bool
	appleMonitoring    bool
	appleLocal         string
	appleNextID        uint32
	appleFetch         *appleFetch
	appleBaseline      string
	appleBaselineReady bool
	appleChangeWaiting bool

	// ultraKeepAlive reports the idle keepalive the server offered. Fences are
	// answered passively in serverFence, never sent on a client timer.
	// keepAliveEvery is how often the UltraVNC keepalive is sent (zero means
	// keepAliveInterval; tests shorten it); keepAliveOnce starts that timer only
	// once, if at all, and keepAliveDone ends it with Run.
	ultraKeepAlive bool
	keepAliveEvery time.Duration
	keepAliveOnce  sync.Once
	keepAliveDone  chan struct{}

	// decoder state
	rowBuf  []byte
	tileBuf []byte
	// convBuf holds Raw and Hextile pixels widened from a smaller format.
	convBuf  []byte
	zrle     zrleState
	pixelBuf [4]byte
}

// Connect speaks the handshake over conn and returns a client ready to Run. On
// error the caller closes conn. The connection stays the caller's to close in
// all cases; Close also does.
func Connect(conn net.Conn, config Config) (*Client, error) {
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	_ = conn.SetDeadline(time.Now().Add(timeout))
	defer conn.SetDeadline(time.Time{})
	client := &Client{conn: conn, r: bufio.NewReaderSize(conn, 64<<10), active: true, timeout: timeout}
	if err := client.handshake(config); err != nil {
		return nil, err
	}
	if err := client.init(config); err != nil {
		return nil, err
	}
	return client, nil
}

// Size is the framebuffer's size: the handshake's until a server changes it.
func (client *Client) Size() (width, height int) {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.width, client.height
}

func (client *Client) handshake(config Config) error {
	var banner [12]byte
	if _, err := io.ReadFull(client.r, banner[:]); err != nil {
		return fmt.Errorf("rfb: reading the server's version: %w", err)
	}
	major, minor, ok := parseVersion(banner[:])
	if !ok {
		return fmt.Errorf("%w: not an RFB server (%q)", ErrProtocol, printable(banner[:]))
	}
	client.Apple = major == 3 && minor == 889
	switch {
	case major == 4 && (minor == 0 || minor == 1), major == 5 && minor == 0:
		// RealVNC (4.1, 5.0) and Intel AMT KVM / RealVNC 4.0 announce higher
		// protocol versions, but accept client 3.8. Only these known banners
		// are downgraded; other major versions are refused.
		client.Version = 8
	case major != 3:
		return fmt.Errorf("%w: protocol version %d.%d", ErrUnsupported, major, minor)
	case minor >= 8:
		client.Version = 8
	case minor == 7:
		client.Version = 7
	default:
		client.Version = 3
	}
	if _, err := fmt.Fprintf(client.conn, "RFB 003.%03d\n", client.Version); err != nil {
		return err
	}
	var security uint8
	var requireTightVNC bool
	switch client.Version {
	case 3:
		var value uint32
		if err := binary.Read(client.r, binary.BigEndian, &value); err != nil {
			return err
		}
		switch value {
		case 0:
			return client.failure()
		case 1, 2:
			security = uint8(value)
		default:
			return fmt.Errorf("%w: security type %d", ErrUnsupported, value)
		}
	default:
		count, err := client.r.ReadByte()
		if err != nil {
			return err
		}
		if count == 0 {
			return client.failure()
		}
		types := make([]byte, count)
		if _, err := io.ReadFull(client.r, types); err != nil {
			return err
		}
		security = chooseSecurity(types, config.Password != "" || config.AskPassword != nil, accountCredentials(config))
		if (security == 0 || security == 1 || security == 2) && slices.Contains(types, securityTight) {
			requireTightVNC = security == 2
			security = securityTight
		}
		if security == 0 {
			return fmt.Errorf("%w: the server offers %v", ErrUnsupported, types)
		}
		if _, err := client.conn.Write([]byte{security}); err != nil {
			return err
		}
	}
	if security == securityTight {
		var err error
		security, err = client.tightAuthentication(config, requireTightVNC)
		if err != nil {
			return err
		}
		client.tight = true
	}
	client.Security = int(security)
	switch security {
	case 30:
		return client.authenticateARD(config)
	case securityMSLogonII:
		return client.authenticateMSLogonII(config)
	case 5:
		return client.authenticateRA2(config)
	case 1:
		if client.Version == 8 {
			return client.securityResult()
		}
		return nil
	case 2:
		if config.Password == "" && config.AskPassword == nil {
			return ErrAuthRequired
		}
		var challenge [16]byte
		if _, err := io.ReadFull(client.r, challenge[:]); err != nil {
			return err
		}
		password := config.Password
		if password == "" {
			_ = client.conn.SetDeadline(time.Time{}) // the user's time is not the network's
			asked, err := config.AskPassword()
			if err != nil {
				return err
			}
			if asked == "" {
				return ErrAuthRequired
			}
			password = asked
			_ = client.conn.SetDeadline(time.Now().Add(client.timeout))
		}
		response := vncResponse(challenge, password)
		if _, err := client.conn.Write(response[:]); err != nil {
			return err
		}
		return client.securityResult()
	}
	return fmt.Errorf("%w: security type %d", ErrUnsupported, security)
}

// accountCredentials reports whether Apple Remote Desktop authentication can
// name an account: one is stored, or the caller can ask for both fields.
func accountCredentials(config Config) bool {
	return config.Username != "" || config.AskCredentials != nil
}

// chooseSecurity prefers RSA-AES, then Apple Remote Desktop when an account
// can be named, then VNC Authentication when a password is available, then
// None, then VNC Authentication to ask for the password. ARD comes before
// legacy VNC Authentication because it encrypts the credentials and needs no
// server-side legacy password; when the caller has only a VNC password, a
// server that offers both still gets VNC Authentication.
func chooseSecurity(offered []byte, havePassword, haveAccount bool) uint8 {
	has := func(want byte) bool {
		for _, value := range offered {
			if value == want {
				return true
			}
		}
		return false
	}
	switch {
	case has(5):
		// Choose authenticated encryption before any unencrypted scheme. A
		// rejected RSA key never causes a fallback on this or a new connection.
		return 5
	case haveAccount && has(30):
		return 30
	case haveAccount && has(securityMSLogonII):
		return securityMSLogonII
	case havePassword && has(2):
		return 2
	case has(1):
		return 1
	case has(2):
		return 2
	case has(30):
		// Select it even without a stored account so the caller hears
		// ErrAuthRequired and can ask, as it does for VNC Authentication.
		return 30
	case has(securityMSLogonII):
		return securityMSLogonII
	}
	return 0
}

func (client *Client) securityResult() error {
	var result uint32
	if err := binary.Read(client.r, binary.BigEndian, &result); err != nil {
		return err
	}
	if result == 0 {
		return nil
	}
	if client.Version == 8 {
		if err := client.failure(); err != nil {
			var refusal *ServerError
			if errors.As(err, &refusal) {
				return fmt.Errorf("%w: %s", ErrAuthFailed, refusal.Reason)
			}
			return err
		}
	}
	return ErrAuthFailed
}

// failure reads a reason string the server sends with a refusal.
func (client *Client) failure() error {
	var length uint32
	if err := binary.Read(client.r, binary.BigEndian, &length); err != nil {
		return err
	}
	if length > maxReasonLength {
		return fmt.Errorf("%w: the refusal's reason is %d bytes", ErrProtocol, length)
	}
	reason := make([]byte, length)
	if _, err := io.ReadFull(client.r, reason); err != nil {
		return err
	}
	return &ServerError{Reason: printable(reason)}
}

// init sends ClientInit, reads ServerInit and tells the server the pixel format
// and encodings wanted.
func (client *Client) init(config Config) error {
	shared := byte(1)
	if config.Exclusive {
		shared = 0
	}
	if _, err := client.conn.Write([]byte{shared}); err != nil {
		return err
	}
	var header [24]byte
	if _, err := io.ReadFull(client.r, header[:]); err != nil {
		return fmt.Errorf("rfb: reading the server's description: %w", err)
	}
	width, height := int(binary.BigEndian.Uint16(header[0:])), int(binary.BigEndian.Uint16(header[2:]))
	if err := checkSize(width, height); err != nil {
		return err
	}
	client.width, client.height = width, height
	nameLength := binary.BigEndian.Uint32(header[20:])
	if nameLength > maxNameLength {
		return fmt.Errorf("%w: the desktop's name is %d bytes", ErrProtocol, nameLength)
	}
	name := make([]byte, nameLength)
	if _, err := io.ReadFull(client.r, name); err != nil {
		return err
	}
	client.Name = printable(name)
	if client.tight {
		if err := client.initTightClipboard(); err != nil {
			return fmt.Errorf("rfb: reading Tight interaction capabilities: %w", err)
		}
	}

	encodings := config.Encodings
	if encodings == nil {
		encodings = DefaultEncodings
	}
	client.format, client.wireFormat = config.PixelFormat, config.PixelFormat
	message := append(make([]byte, 0, 20+4+4*len(encodings)+4), client.format.message()...)
	message = append(message, encodingsMessage(encodings)...)
	if client.tightClipboardReceive {
		message = binary.BigEndian.AppendUint32(message, tightClipboardEnable)
	}
	if err := client.write(message); err != nil {
		return err
	}
	if config.Clipboard {
		return client.startAppleClipboard()
	}
	return nil
}

// encodingsMessage is the SetEncodings message that lists encodings.
func encodingsMessage(encodings []int32) []byte {
	message := make([]byte, 0, 4+4*len(encodings))
	message = append(message, 2, 0)
	message = binary.BigEndian.AppendUint16(message, uint16(len(encodings)))
	for _, encoding := range encodings {
		message = binary.BigEndian.AppendUint32(message, uint32(encoding))
	}
	return message
}

func checkSize(width, height int) error {
	if width > MaxDimension || height > MaxDimension || width*height > MaxPixels {
		return fmt.Errorf("%w: a %dx%d desktop is larger than the %d pixels accepted", ErrProtocol, width, height, MaxPixels)
	}
	return nil
}

// parseVersion reads "RFB xxx.yyy\n".
func parseVersion(banner []byte) (major, minor int, ok bool) {
	if string(banner[:4]) != "RFB " || banner[7] != '.' || banner[11] != '\n' {
		return 0, 0, false
	}
	major, err1 := strconv.Atoi(string(banner[4:7]))
	minor, err2 := strconv.Atoi(string(banner[8:11]))
	return major, minor, err1 == nil && err2 == nil
}

// printable keeps what is safe to show: control characters and invalid UTF-8
// become nothing.
func printable(data []byte) string {
	out := make([]rune, 0, len(data))
	for _, r := range string(data) {
		if r >= ' ' && r != 0x7f && r != 0xfffd {
			out = append(out, r)
		}
	}
	return string(out)
}

func (client *Client) write(message []byte) error {
	client.writeMu.Lock()
	defer client.writeMu.Unlock()
	_, err := client.conn.Write(message)
	return err
}

// Close closes the connection, which ends Run.
func (client *Client) Close() error { return client.conn.Close() }

// SetActive says whether anyone can see the desktop. While it is false the
// client asks for no more updates, so a hidden tab costs the server and the
// network nothing; when it becomes true the next request goes out at once.
func (client *Client) SetActive(active bool) {
	client.mu.Lock()
	client.active = active
	resume := active && client.waiting && client.running
	client.waiting = false
	client.mu.Unlock()
	if resume {
		_ = client.request(true)
	}
}

type qualityChange struct {
	format    PixelFormat
	encodings []int32
}

// SetQuality changes the pixel format and the encodings in order of preference
// of a connection that is running, with the same meaning as Config.PixelFormat
// and Config.Encodings (nil encodings are DefaultEncodings). The whole desktop
// is then sent again, in the new format.
//
// A server answers a FramebufferUpdateRequest in the format it has when it
// answers, so a client cannot tell in which format a reply to a request that is
// already outstanding comes. SetQuality therefore never overlaps one: this
// client keeps at most one request outstanding, and the change is sent when
// its reply has been read (or at once, if none is outstanding because the
// desktop is hidden), before the next request is made. Every update after
// that is in the new format and none before it is.
func (client *Client) SetQuality(format PixelFormat, encodings []int32) error {
	if encodings == nil {
		encodings = DefaultEncodings
	}
	change := qualityChange{format: format, encodings: encodings}
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.running && !client.waiting {
		client.pending = &change
		return nil
	}
	return client.applyQualityLocked(change)
}

// applyQualityLocked sends the change; no request is outstanding. client.mu is
// held, which keeps Run from making one meanwhile.
func (client *Client) applyQualityLocked(change qualityChange) error {
	message := make([]byte, 0, 20+4+4*len(change.encodings))
	message = append(message, change.format.message()...)
	message = append(message, encodingsMessage(change.encodings)...)
	client.wireFormat, client.formatChanged, client.refresh = change.format, true, true
	return client.write(message)
}

// SetRequestRegion limits the framebuffer updates the client asks the server
// for to the rectangle at (x, y) of width x height in framebuffer pixels; a
// zero width or height asks for the whole desktop again. The next request is
// for all of the area, as the client may have none of what lies in it yet.
// Updates the server sends outside the region are still decoded: a server is
// free to send more than was asked.
func (client *Client) SetRequestRegion(x, y, width, height int) {
	client.mu.Lock()
	client.regionX, client.regionY, client.regionWidth, client.regionHeight = x, y, width, height
	client.refresh = true
	client.mu.Unlock()
}

// regionLocked is the rectangle the next request asks for: the region set by
// SetRequestRegion cut to the framebuffer, or the whole framebuffer when none
// was set or none of it is left. client.mu is held.
func (client *Client) regionLocked() (x, y, width, height int) {
	if client.regionWidth > 0 && client.regionHeight > 0 {
		left, top := max(client.regionX, 0), max(client.regionY, 0)
		right := min(client.regionX+client.regionWidth, client.width)
		bottom := min(client.regionY+client.regionHeight, client.height)
		if right > left && bottom > top {
			return left, top, right - left, bottom - top
		}
	}
	return 0, 0, client.width, client.height
}

// clampRegionLocked forgets a region the framebuffer of width x height no
// longer holds, so that requests ask for the whole new desktop. client.mu is
// held.
func (client *Client) clampRegionLocked(width, height int) {
	if client.regionWidth > 0 && client.regionHeight > 0 &&
		(client.regionX < 0 || client.regionY < 0 ||
			client.regionX+client.regionWidth > width || client.regionY+client.regionHeight > height) {
		client.regionX, client.regionY, client.regionWidth, client.regionHeight = 0, 0, 0, 0
	}
}

// request asks for the desktop to be sent: only what changed when incremental,
// and all of it right after a change of quality or of the region asked for.
func (client *Client) request(incremental bool) error {
	client.mu.Lock()
	x, y, width, height := client.regionLocked()
	if client.refresh {
		incremental, client.refresh = false, false
	}
	client.mu.Unlock()
	var flag byte
	if incremental {
		flag = 1
	}
	message := [10]byte{3, flag}
	binary.BigEndian.PutUint16(message[2:], uint16(x))
	binary.BigEndian.PutUint16(message[4:], uint16(y))
	binary.BigEndian.PutUint16(message[6:], uint16(width))
	binary.BigEndian.PutUint16(message[8:], uint16(height))
	return client.write(message[:])
}

// SelectDisplay asks a macOS Screen Sharing server to show one of its displays
// alone (an id from DisplayInfo), or every display together when id is
// AllDisplays. The server answers with a DisplayInfo of the new picture, whose
// size arrives through Resize.
func (client *Client) SelectDisplay(id uint32) error {
	var message [8]byte
	message[0] = messageSelectDisplay
	if id == AllDisplays {
		message[1] = 1
		id = 0
	}
	binary.BigEndian.PutUint32(message[4:], id)
	return client.write(message[:])
}

// SendPointer reports the pointer at (x, y) of the framebuffer with the buttons
// held: bit 0 left, 1 middle, 2 right, 3 and 4 wheel up and down, 5 and 6 wheel
// left and right.
func (client *Client) SendPointer(x, y int, buttons uint8) error {
	var message [6]byte
	message[0] = 5
	message[1] = buttons
	binary.BigEndian.PutUint16(message[2:], uint16(clamp(x, 0, 65535)))
	binary.BigEndian.PutUint16(message[4:], uint16(clamp(y, 0, 65535)))
	return client.write(message[:])
}

// SendWheel reports clicks wheel clicks of the button at (x, y), with the
// buttons in held still down, in one write: each click is the wheel button
// pressed and released. wheel is a wheel button bit (3 and 4 up and down, 5 and
// 6 left and right) and held the buttons held (bits 0-2).
func (client *Client) SendWheel(x, y int, held, wheel uint8, clicks int) error {
	if clicks <= 0 {
		return nil
	}
	x, y = clamp(x, 0, 65535), clamp(y, 0, 65535)
	message := make([]byte, 0, clicks*12)
	for range clicks {
		message = append(message, 5, held|wheel, byte(x>>8), byte(x), byte(y>>8), byte(y))
		message = append(message, 5, held, byte(x>>8), byte(x), byte(y>>8), byte(y))
	}
	return client.write(message)
}

// SendKey presses or releases the key with this X11 keysym.
func (client *Client) SendKey(keysym uint32, down bool) error {
	var message [8]byte
	message[0] = 4
	if down {
		message[1] = 1
	}
	binary.BigEndian.PutUint32(message[4:], keysym)
	return client.write(message[:])
}

// RequestClipboard asks a server for what its clipboard holds now. For
// macOS Screen Sharing it starts the pasteboard exchange if needed and fetches
// the pasteboard; for an extended-clipboard server it sends a Peek, whose
// Notify the client turns into a Request. A server that did not agree to the
// extension is left alone: the older cut text has no way to ask.
func (client *Client) RequestClipboard() error {
	if client.appleCapable() {
		return client.requestAppleClipboard()
	}
	client.mu.Lock()
	extended := client.extClipboard
	client.mu.Unlock()
	if !extended {
		return nil
	}
	return client.write(extendedMessage(clipPeek, nil))
}

// ResumeClipboard starts a stopped clipboard exchange again without taking the
// text the server holds now, for a macOS Screen Sharing pasteboard. Only
// copies made from now on are delivered. Other servers need nothing here: they
// send their clipboard when they choose to.
func (client *Client) ResumeClipboard() error {
	if client.appleCapable() {
		return client.resumeAppleClipboard()
	}
	return nil
}

// ClearClipboard forgets the text last given to the server, so a server that
// asks for it afterwards (an extended clipboard Request or Peek) finds nothing.
// A macOS Screen Sharing pasteboard monitor is stopped too.
func (client *Client) ClearClipboard() {
	client.mu.Lock()
	client.clip = nil
	client.clipPending, client.clipWaiting = "", false
	client.mu.Unlock()
	if client.appleCapable() {
		client.clearAppleClipboard()
	}
}

// SendClipboard shares UTF-8 through Extended Clipboard or through TightVNC's
// clipboard extension. The RFC 6143 fallback substitutes '?' for characters
// outside Latin-1. Text beyond MaxClipboard bytes is cut.
//
// The initial send waits for the server's Extended Clipboard capabilities or
// its first framebuffer update, whichever arrives first. Only the latest
// text given before that point is sent.
func (client *Client) SendClipboard(text string) error {
	if client.appleCapable() {
		return client.sendAppleClipboard(text)
	}
	client.mu.Lock()
	if !client.clipSettled {
		client.clipPending, client.clipWaiting = text, true
		client.mu.Unlock()
		return nil
	}
	extended := client.extClipboard
	client.mu.Unlock()
	if extended {
		return client.sendExtendedClipboard(text)
	}
	if client.tightClipboardSend {
		return client.sendTightClipboard(text)
	}
	data := make([]byte, 0, min(len(text), MaxClipboard))
	for _, r := range text {
		if len(data) >= MaxClipboard {
			break
		}
		switch {
		case r == '\r':
			continue
		case r < 256:
			data = append(data, byte(r))
		default:
			data = append(data, '?')
		}
	}
	message := make([]byte, 8, 8+len(data))
	message[0] = 6
	binary.BigEndian.PutUint32(message[4:], uint32(len(data)))
	return client.write(append(message, data...))
}

func clamp(value, low, high int) int { return max(low, min(value, high)) }

// Run reads server messages and delivers them to sink until the connection ends
// or the server breaks the protocol, and returns why. It asks for the first
// update, and for the next as each is applied, never in a loop of its own.
func (client *Client) Run(sink Sink) error {
	sink.Resize(client.width, client.height)
	client.mu.Lock()
	client.running = true
	client.mu.Unlock()
	done := make(chan struct{})
	client.keepAliveDone = done
	defer close(done)
	if err := client.request(false); err != nil {
		return err
	}
	for {
		kind, err := client.r.ReadByte()
		if err != nil {
			return err
		}
		switch kind {
		case 0:
			err = client.update(sink)
		case 1: // SetColourMapEntries: the format is true colour, so there is no map
			var header [5]byte
			if _, err = io.ReadFull(client.r, header[:]); err == nil {
				_, err = io.CopyN(io.Discard, client.r, 6*int64(binary.BigEndian.Uint16(header[3:])))
			}
		case 2:
			sink.Bell()
		case 3:
			err = client.cutText(sink)
		case 13:
			err = client.offerUltraVNCKeepAlive()
		case messageAppleMiscStatus:
			if client.appleCapable() {
				err = client.appleMiscStatus()
			} else {
				err = fmt.Errorf("%w: message type %d", ErrProtocol, kind)
			}
		case messageAppleClipboardSend:
			if client.appleCapable() {
				err = client.appleClipboardMessage(sink)
			} else {
				err = fmt.Errorf("%w: message type %d", ErrProtocol, kind)
			}
		case messageDisplayInfo2:
			err = client.decodeDisplayInfo(sink)
			client.mu.Lock()
			// The picture of the new display or size is asked for in full with
			// the next request, once the one outstanding is answered.
			client.refresh = true
			client.mu.Unlock()
		case tightClipboardMessage >> 24:
			err = client.tightCutText(sink, kind)
		case 248:
			err = client.serverFence()
		default:
			err = fmt.Errorf("%w: message type %d", ErrProtocol, kind)
		}
		if err != nil {
			return err
		}
	}
}

// Fence flags of the RFB Fence extension (RealVNC, TigerVNC).
const (
	fenceBlockBefore = 1 << 0
	fenceBlockAfter  = 1 << 1
	fenceSyncNext    = 1 << 2
	fenceRequest     = 1 << 31
)

// startKeepAlive begins the idle keepalive once a server has offered one, and
// does nothing at all otherwise: a server that offers neither extension is left
// alone, and a connection that will never send a keepalive wakes no timer.
func (client *Client) startKeepAlive() {
	client.keepAliveOnce.Do(func() {
		go client.keepAlive(client.keepAliveDone)
	})
}

// keepAlive sends the server's own keepalive while the connection is otherwise
// silent, so a server or a middlebox that expires idle clients does not drop a
// desktop nobody is touching. RFB itself has no keepalive every server
// understands: the only universal client message that could act as one, a
// second FramebufferUpdateRequest, would make the pixel format of a late reply
// unknowable and so break SetQuality. The extensions avoid that.
func (client *Client) keepAlive(done <-chan struct{}) {
	interval := client.keepAliveEvery
	if interval <= 0 {
		interval = keepAliveInterval
	}
	ticker := time.NewTicker(interval) //appaudit:allow VNC keepalive while the session is connected
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
		}
		if err := client.sendKeepAlive(); err != nil {
			return
		}
	}
}

// sendKeepAlive writes UltraVNC's one-byte keepalive when the server offered it.
// Active Fence keepalives are not sent: libneatvnc (used by wayvnc) deadlocks on
// client-initiated fence requests while a framebuffer update is outstanding.
func (client *Client) sendKeepAlive() error {
	client.mu.Lock()
	ultra := client.ultraKeepAlive
	client.mu.Unlock()
	if ultra {
		return client.write([]byte{13})
	}
	return nil
}

// fenceMessage is a ClientFence: message type 248, three padding bytes, flags,
// a length and the payload.
func fenceMessage(flags uint32, payload []byte) []byte {
	message := make([]byte, 0, 9+len(payload))
	message = append(message, 248, 0, 0, 0)
	message = binary.BigEndian.AppendUint32(message, flags)
	message = append(message, byte(len(payload)))
	return append(message, payload...)
}

// serverFence reads a ServerFence and answers a request passively.
// The extension limits a payload to maxFencePayload bytes.
func (client *Client) serverFence() error {
	var header [7]byte // three padding bytes and the flags
	if _, err := io.ReadFull(client.r, header[:]); err != nil {
		return err
	}
	flags := binary.BigEndian.Uint32(header[3:])
	length, err := client.r.ReadByte()
	if err != nil {
		return err
	}
	if length > maxFencePayload {
		return fmt.Errorf("%w: a %d byte fence", ErrProtocol, length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(client.r, payload); err != nil {
		return err
	}
	if flags&fenceRequest != 0 {
		// Return the parts of the request this client understands, as the
		// extension asks, so a server using a fence for synchronisation is not
		// left waiting. Answer before confirming support, so a keepalive never
		// overtakes the answer.
		if err := client.write(fenceMessage(flags&(fenceBlockBefore|fenceBlockAfter|fenceSyncNext), payload)); err != nil {
			return err
		}
	}
	return nil
}

// offerUltraVNCKeepAlive records that an UltraVNC server offered its one-byte
// keepalive, which it does once the client lists the pseudo-encoding. Further
// keepalives are sent by keepAlive; echoing this one would only make the two
// ends answer each other.
func (client *Client) offerUltraVNCKeepAlive() error {
	client.mu.Lock()
	client.ultraKeepAlive = true
	client.mu.Unlock()
	client.startKeepAlive()
	return nil
}

func (client *Client) cutText(sink Sink) error {
	var header [7]byte
	if _, err := io.ReadFull(client.r, header[:]); err != nil {
		return err
	}
	length := binary.BigEndian.Uint32(header[3:])
	if int32(length) < 0 {
		// A negative length marks an extended clipboard message of -length bytes.
		return client.extendedCutText(sink, -length)
	}
	data, err := client.readCutText(length)
	if err != nil || data == nil {
		return err
	}
	text := make([]rune, 0, len(data))
	for _, value := range data {
		if value != '\r' {
			text = append(text, rune(value))
		}
	}
	sink.ServerText(string(text))
	return nil
}

// readCutText reads a bounded legacy or TightVNC cut-text payload. A nil
// result with no error means oversized text was skipped.
func (client *Client) readCutText(length uint32) ([]byte, error) {
	if length > maxCutText {
		return nil, fmt.Errorf("%w: a %d byte clipboard", ErrProtocol, length)
	}
	if length > MaxClipboard {
		_, err := io.CopyN(io.Discard, client.r, int64(length))
		return nil, err
	}
	data := make([]byte, length)
	_, err := io.ReadFull(client.r, data)
	return data, err
}

// update reads one FramebufferUpdate and then, if anyone is looking, asks for the
// next.
func (client *Client) update(sink Sink) error {
	if err := client.settleClipboard(); err != nil {
		return err
	}
	var header [3]byte
	if _, err := io.ReadFull(client.r, header[:]); err != nil {
		return err
	}
	count := int(binary.BigEndian.Uint16(header[1:]))
	client.mu.Lock()
	if client.formatChanged {
		client.format, client.formatChanged = client.wireFormat, false
	}
	client.mu.Unlock()
	resized := false
	for index := 0; index < count; index++ {
		var rect [12]byte
		if _, err := io.ReadFull(client.r, rect[:]); err != nil {
			return err
		}
		x, y := int(binary.BigEndian.Uint16(rect[0:])), int(binary.BigEndian.Uint16(rect[2:]))
		width, height := int(binary.BigEndian.Uint16(rect[4:])), int(binary.BigEndian.Uint16(rect[6:]))
		encoding := int32(binary.BigEndian.Uint32(rect[8:]))
		switch encoding {
		case encodingLastRect:
			index = count
			continue
		case encodingDesktopSize:
			if err := checkSize(width, height); err != nil {
				return err
			}
			client.mu.Lock()
			client.width, client.height = width, height
			client.clampRegionLocked(width, height)
			client.mu.Unlock()
			sink.Resize(width, height)
			resized = true
			continue
		case encodingExtendedDesktopSize:
			if err := client.decodeScreens(sink, width, height); err != nil {
				return err
			}
			continue
		case encodingDisplayInfo2:
			if err := client.decodeDisplayInfo(sink); err != nil {
				return err
			}
			// Apple's server may stop pushing until the whole new picture is
			// asked for, whichever display or size it described.
			resized = true
			continue
		case encodingCursor:
			if err := client.decodeCursor(sink, x, y, width, height); err != nil {
				return err
			}
			continue
		}
		if x+width > client.width || y+height > client.height {
			return fmt.Errorf("%w: a %dx%d rectangle at %d,%d outside the %dx%d desktop", ErrProtocol, width, height, x, y, client.width, client.height)
		}
		var err error
		switch encoding {
		case EncodingRaw:
			err = client.decodeRaw(sink, x, y, width, height)
		case EncodingCopyRect:
			err = client.decodeCopyRect(sink, x, y, width, height)
		case EncodingRRE:
			err = client.decodeRRE(sink, x, y, width, height)
		case EncodingHextile:
			err = client.decodeHextile(sink, x, y, width, height)
		case EncodingZRLE:
			err = client.decodeZRLE(sink, x, y, width, height)
		default:
			err = fmt.Errorf("%w: encoding %d", ErrProtocol, encoding)
		}
		if err != nil {
			return err
		}
	}
	sink.Flush()
	client.mu.Lock()
	active := client.active
	client.waiting = !active
	var qualityErr error
	if client.pending != nil {
		qualityErr = client.applyQualityLocked(*client.pending)
		client.pending = nil
	}
	client.mu.Unlock()
	if qualityErr != nil {
		return qualityErr
	}
	if resized {
		return client.request(false)
	}
	if active {
		return client.request(true)
	}
	return nil
}
