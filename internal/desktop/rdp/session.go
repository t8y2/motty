// Package rdp implements desktop.Session over the RDP client of package
// rdpcore (a trimmed copy of an MIT-licensed library, see
// docs/remote-desktop.md).
package rdp

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/vivaui/viva/audio"

	"motty/internal/desktop"
	rdpcore "motty/internal/rdpcore"
	"motty/internal/rdpcore/protocol/disp"
	"motty/internal/rdpcore/protocol/pdu"
)

// ErrAuthFailed is returned by Open when the server refused the account or the
// password: the caller asks the user and opens again.
var ErrAuthFailed = errors.New("rdp: the server refused the account or password")

// RedirectedAccountError is the refusal of the password AskAccountPassword
// gave, naming the account: it is ErrAuthFailed as well.
type RedirectedAccountError = rdpcore.RedirectedAccountError

// ErrRedirectPasswordRefused is the refusal of a password the server's
// redirection sent, not the user's: it is ErrAuthFailed as well, and asking the
// user again would not change it.
var ErrRedirectPasswordRefused = rdpcore.ErrRedirectPasswordRefused

// RedirectAccountKey returns the key for the account an RDP redirection names:
// its domain and user name without regard to case, as the session keeps its
// answer and retry count.
func RedirectAccountKey(domain, username string) string {
	return rdpcore.RedirectAccountKey(domain, username)
}

// ErrAuthRequired is returned by Open when there is no password and no way to
// ask for one.
var ErrAuthRequired = errors.New("rdp: a password is required")

// ErrTLSFailed is returned by Open when the TLS handshake failed. It is the
// library's error, kept here so a caller can tell a handshake a legacy server
// may accept from other failures without importing the client package.
var ErrTLSFailed = rdpcore.ErrTLSFailed

// ErrStandardSecurityOnly is returned by Open when the server offers only
// Standard RDP Security and the options do not allow it, so a caller can
// offer to allow it (Options.AllowStandardSecurity).
var ErrStandardSecurityOnly = rdpcore.ErrStandardSecurityOnly

// ErrSessionEnded is why a session ended when the server ended it on purpose
// (logoff, another connection taking the session, shutdown), as opposed to
// the network failing. Background reconnect must not redial such a session:
// it would take the session back from whoever the server gave it to.
var ErrSessionEnded = rdpcore.ErrSessionEnded

// Defaults of the picture a session asks for when the caller gives no size:
// the client chooses the size when it connects. The workbench gives the size of
// its pane and follows it through Resize; this is only for a caller that does
// not.
const (
	DefaultWidth  = 1600
	DefaultHeight = 900
	// minSize is the smallest side the server's display channel accepts.
	minSize = 200
	// maxSize bounds what a caller may ask for, and what a server may hand
	// back: the largest desktop the frame buffer is built for.
	maxSize = rdpcore.MaxDesktopSize
	// handshakeTimeout bounds everything up to the first picture: dialing, the
	// security negotiation, authentication and the capability exchange.
	handshakeTimeout = 45 * time.Second
	// maxTyped bounds a SendText, which types a character at a time.
	maxTyped = 16 << 10
)

// Session is a desktop.Session on an RDP connection.
type Session struct {
	client    *rdpcore.Client
	transport *sessionTransport
	opts      desktop.Options
	info      desktop.Info

	done chan struct{}

	mu          sync.Mutex
	err         error
	closed      bool
	remote      string
	hasText     bool
	sharing     bool
	remoteImage []byte
	hasImage    bool
	remoteFiles desktop.ReceivedFiles
	hasFiles    bool
	// remoteFileList is the server's file list when the caller reads it on
	// demand instead of downloading it, and hasFileList says one arrived.
	remoteFileList desktop.ClipboardFileList
	hasFileList    bool
	// receiving is the download of the server's files under way, when
	// isReceiving; receivingStep is how far it had come when the window was
	// last woken for it.
	receiving     desktop.FileProgress
	isReceiving   bool
	receivingStep int64
	// pointerKind is what the server last said about its pointer,
	// pointerShape its pixels when the kind is PointerBitmap, and
	// pointerVersion how many statements it has made. Guarded by mu.
	pointerKind    desktop.PointerKind
	pointerShape   desktop.PointerShape
	pointerVersion int
	// buttons are the pointer buttons the server believes are down, so a change
	// is sent as the press or release it is; shift says whether Shift is held, so
	// a character that needs it on a US keyboard can add it by itself.
	buttons desktop.Buttons
	shift   bool
	// buffer is the painting goroutine's scratch for the rows of a rectangle
	// read out of the library's framebuffer.
	buffer []byte
	// picture is the size the server last made the desktop and the rectangles
	// changed since the last Present. No pixels are kept here: Present reads
	// them from the library's framebuffer, which is the session's one copy of
	// the picture. Guarded by pictureMu.
	pictureMu     sync.Mutex
	width, height int
	sized         bool
	dirty         []desktop.Rect
	// presentRects is the painting goroutine's copy of dirty for the Present in
	// progress; it may keep its capacity between calls.
	presentRects []desktop.Rect
	// textures are the GPU layers of AVC surfaces, by surface id, and
	// textureOrder their paint order (top last). Guarded by pictureMu.
	textures     map[uint16]*textureLayer
	textureOrder []uint16
}

var _ desktop.Session = (*Session)(nil)
var _ desktop.FileReceiver = (*Session)(nil)
var _ desktop.FileImageClipboard = (*Session)(nil)
var _ desktop.FileLister = (*Session)(nil)
var _ desktop.ClipboardSharer = (*Session)(nil)
var _ desktop.ImageReceiver = (*Session)(nil)
var _ desktop.TextureSource = (*Session)(nil)

func (session *Session) NetworkRTT() (time.Duration, time.Time) {
	rtt, sampled := session.client.NetworkRTT()
	if !sampled.IsZero() || !session.opts.DirectTCP {
		return rtt, sampled
	}
	return session.transport.tcpRTT(time.Now())
}

// applySecurity sets the protocol and the compatibility switches an RDP host
// chose. They are independent of each other, as the host's switches are: a
// server that needs raw NTLM may also be an old one that needs legacy TLS.
func applySecurity(config *rdpcore.Options, opts desktop.Options) {
	if opts.TLSOnly {
		config.Security = rdpcore.SecurityTLSOnly
	} else if opts.StandardSecurity {
		config.Security = rdpcore.SecurityStandard
	}
	config.LegacyTLS = opts.LegacyTLS
	config.RawNTLM = opts.RawNTLM
}

// applyQuality sets the picture quality a host asked for: the session's color
// depth and the visual effects the server may render.
func applyQuality(config *rdpcore.Options, opts desktop.Options) {
	// ClearCodec may still carry lossy NSCodec rectangles when AVC is off.
	// Bitmap updates keep the requested 32-bit depth without offering either.
	config.GFX = opts.Encoding != desktop.EncodingBitmap
	switch opts.ColorDepth {
	case 16, 24:
		config.Depth = uint16(opts.ColorDepth)
		// The graphics pipeline draws in 32 bits per pixel whatever the session
		// says, so a lower depth is only honoured by the plain bitmap updates the
		// server falls back to without it, as Windows' own client does.
		config.GFX = false
	}
	effects := desktop.DefaultEffects()
	if opts.Effects != nil {
		effects = *opts.Effects
	}
	config.Wallpaper = effects.Wallpaper
	config.FontSmoothing = effects.FontSmoothing
	config.DesktopComposition = effects.Composition
	config.FullWindowDrag = effects.WindowDrag
	config.MenuAnimations = effects.Animations
	config.Theming = effects.Themes
	config.CursorShadow = effects.CursorShadow
}

// applyAudio sets the audio output and microphone redirection callbacks a host
// asked for.
func applyAudio(config *rdpcore.Options, opts desktop.Options) {
	if opts.Audio {
		// The server picks one of the PCM formats the player accepts; opening
		// happens then, not at connect, so a session that never plays sound
		// never touches the output device.
		config.Sound = func(sampleRate uint32, channels uint16) (io.WriteCloser, error) {
			return audio.Open(audio.Format{SampleRate: int(sampleRate), Channels: int(channels)})
		}
	}
	if opts.Microphone {
		config.AudioInput = func(sampleRate uint32, channels uint16, _ uint32) (io.ReadCloser, error) {
			return audio.OpenInput(audio.Format{SampleRate: int(sampleRate), Channels: int(channels)})
		}
	}
}

// Open connects to address through dial and starts reading the server. It
// returns ErrAuthFailed when the server refused the account, and
// ErrAuthRequired when there is no password to try.
func Open(ctx context.Context, dial desktop.Dialer, address string, opts desktop.Options) (*Session, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, fmt.Errorf("rdp: address %q: %w", address, err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, fmt.Errorf("rdp: address %q: bad port", address)
	}
	if opts.Password == "" && opts.AskPassword == nil {
		return nil, ErrAuthRequired
	}
	width, height := opts.Width, opts.Height
	if width <= 0 || height <= 0 {
		width, height = DefaultWidth, DefaultHeight
	}
	width, height = clampSize(width, height)

	session := &Session{opts: opts, done: make(chan struct{}), width: width, height: height, sized: true, sharing: opts.Clipboard}
	session.dirty = append(session.dirty, desktop.Rect{X: 0, Y: 0, Width: width, Height: height})

	transport := newSessionTransport(dial, address)
	config := rdpcore.DefaultOptions()
	config.Host, config.Port = host, port
	config.Username, config.Domain, config.Password = opts.Username, opts.Domain, opts.Password
	config.Width, config.Height = uint16(width), uint16(height)
	config.DesktopScaleFactor = scalePercent(opts.Scale)
	// The channel is there whether sharing starts on or off, so the status line
	// can turn it on without connecting again; the handler is set to the host's
	// choice once the channel exists. Data only crosses while sharing is on.
	config.Clipboard = true
	config.ConsoleSession = opts.Console
	config.AlternateShell = opts.AlternateShell
	config.TimeZone = opts.TimeZone
	applySecurity(config, opts)
	applyQuality(config, opts)
	applyAudio(config, opts)
	for _, folder := range opts.SharedFolders {
		config.Drives = append(config.Drives, rdpcore.DriveRedirect{Name: folder.Name, LocalPath: folder.Path})
	}
	// H.264 is offered only where this machine has a decoder for it. Without
	// one the capability is not advertised, and default automatic encoding
	// falls back to lossless 32-bit bitmap instead of lossy ClearCodec/NSCodec.
	if config.GFX && !opts.NoH264 {
		hasCPU := h264Supported()
		if gpuH264Supported() {
			config.H264TextureDecoderFactory = newH264TextureDecoder
			if hasCPU {
				config.H264DecoderFactory = newH264Decoder
			}
		} else if hasCPU {
			config.H264DecoderFactory = newH264Decoder
		} else if opts.Encoding == desktop.EncodingAuto {
			config.GFX = false
		}
	}
	config.Dial = transport.dialConn
	// The user is asked while the handshake waits, so its timeout is suspended
	// for the question. The certificate comes first and the password after it,
	// as with an SSH host key: nothing secret is sent to a server that was not
	// accepted, and the library reads the password only when it authenticates.
	asking := func(ask func() error) error {
		resume := transport.suspend()
		err := ask()
		resume()
		return err
	}
	config.VerifyCertificate = func(der []byte) error {
		if opts.VerifyCertificate != nil {
			if err := asking(func() error { return opts.VerifyCertificate(address, der) }); err != nil {
				return err
			}
		}
		if config.Password != "" {
			return nil
		}
		return asking(func() error {
			password, err := opts.AskPassword()
			config.Password = password
			return err
		})
	}
	if opts.AskAccountPassword != nil {
		config.AskRedirectPassword = func(domain, username string) (password string, err error) {
			err = asking(func() error {
				password, err = opts.AskAccountPassword(domain, username)
				return err
			})
			return password, err
		}
	}
	// A server reached by falling back to Standard RDP Security presents its
	// RSA key where a TLS server presents its certificate: VerifyCertificate
	// above pins it, and asks for the password after it, the same way.
	config.StandardSecurityFallback = opts.AllowStandardSecurity && config.Security == rdpcore.SecurityNegotiate
	// Standard RDP security sends the account in the first client information
	// PDU, with no certificate to check first and therefore no handshake step
	// to ask at. Ask before connecting; the switch has already said that this
	// layer does not authenticate the server.
	if config.Security == rdpcore.SecurityStandard && config.Password == "" {
		if err := asking(func() error {
			password, err := opts.AskPassword()
			config.Password = password
			return err
		}); err != nil {
			return nil, err
		}
	}

	client, err := rdpcore.NewClient(config)
	if err != nil {
		return nil, err
	}
	// The server applies the lock keys the client reports at the end of the
	// handshake, so it is told this keyboard's before it connects: a session
	// opened with Caps Lock on types capitals on both sides from the first key.
	client.SetToggleFlags(toggleFlags(opts.LockKeys))
	session.client = client
	session.transport = transport
	client.OnBitmap(session.onBitmap)
	client.OnStridedBitmap(session.onStrided)
	client.OnH264Texture(session.onH264Texture)
	client.OnH264Drop(session.onH264TextureDrop)
	// The server has already resized the framebuffer and repaints it itself
	// (a Deactivation-Reactivation Sequence or EGFX ResetGraphics). Asking for
	// a Refresh Rect here would race the server's own refresh: Windows servers
	// fail the graphics subsystem (0x112F) when a legacy Refresh Rect arrives
	// before that sequence has finished.
	client.OnResize(func(width, height int) {
		session.syncSize()
	})
	client.OnPointer(session.onPointer)
	client.OnNetworkRTTChanged(session.wake)
	client.OnClipboardOfferChanged(session.wake)
	client.OnDisconnect(func(err error) { session.finish(endedReason(err)) })
	// The clipboard channel is always joined, with the handler disabled when the
	// host does not share. These callbacks are gated as well: the channel starts
	// enabled until Connect returns and the handler is set to the host's choice.
	client.OnClipboardUpdate(func(hasText, hasImage, hasFiles bool) {
		session.requestRemoteClipboard(client, hasText, hasImage, hasFiles)
	})
	client.OnClipboardText(func(text string) {
		session.mu.Lock()
		if !session.sharing {
			session.mu.Unlock()
			return
		}
		session.remote, session.hasText = text, true
		session.mu.Unlock()
		session.wake()
	})
	client.OnClipboardImage(session.onRemoteImage)
	client.OnClipboardFiles(func(files rdpcore.ClipboardFiles, err error) {
		session.mu.Lock()
		if !session.sharing {
			session.mu.Unlock()
			return
		}
		session.remoteFiles = desktop.ReceivedFiles{
			Paths: files.Paths, Files: files.Files, Folders: files.Folders,
			Bytes: files.Bytes, Skipped: files.Skipped, Err: err,
		}
		session.hasFiles = true
		session.mu.Unlock()
		session.wake()
	})
	client.OnClipboardFilesProgress(func(progress rdpcore.ClipboardFilesProgress) {
		if !session.clipboardShared() {
			return
		}
		session.onFilesProgress(progress)
	})
	client.OnClipboardFileList(func(files []rdpcore.ClipboardFile, version uint64, err error) {
		if !session.clipboardShared() {
			return
		}
		session.onFileList(files, version, err)
	})

	// A reconnection, and a server redirection (GNOME Remote Desktop's remote
	// login hands the session to the user session's daemon), connects again
	// without Open: the window ends there too, the library's heartbeat
	// watches the open connection.
	client.OnReconnected(func() {
		transport.connected()
		// A reconnection makes the library a fresh clipboard handler, which
		// starts enabled; put the host's choice back before it can exchange
		// anything.
		client.SetClipboardEnabled(session.clipboardShared())
	})

	// Cancelling the context must end a handshake that is waiting on the network.
	stop := context.AfterFunc(ctx, func() { client.Close() })
	err = client.Connect()
	cancelled := !stop()
	if err == nil {
		transport.connected()
	}
	if err == nil && cancelled {
		err = ctx.Err()
	}
	if err != nil {
		client.Close()
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, translate(err)
	}
	// The handler was created enabled; the host's choice starts now that the
	// channel exists. Turning it off also releases a clipboard lock the server
	// may have taken.
	client.SetClipboardEnabled(session.clipboardShared())
	session.info = desktop.Info{Protocol: "RDP", Name: host, Encrypted: config.Security != rdpcore.SecurityStandard}
	return session, nil
}

// sessionTransport opens the connections of a session and bounds each of
// its handshakes. The first shares one window with the password prompt. A
// connection the library makes later on its own (a reconnection, a server
// redirection) gets a window of its own, by which time the first one would
// be running out. Once a session is up its deadline is lifted: from then on
// the library's heartbeat watches the link.
type sessionTransport struct {
	dial    desktop.Dialer
	address string

	mu       sync.Mutex
	current  net.Conn
	rtt      time.Duration
	measured time.Time
	deadline time.Time // when the handshake in flight must be done; zero once the window ended
	opened   bool      // the first handshake is over
}

func newSessionTransport(dial desktop.Dialer, address string) *sessionTransport {
	return &sessionTransport{dial: dial, address: address, deadline: time.Now().Add(handshakeTimeout)}
}

func (t *sessionTransport) dialConn(ctx context.Context, network, _ string) (net.Conn, error) {
	// The address the library asks for is the host's own name; the caller says
	// where the bytes really go (the SSH server's loopback, a proxy).
	conn, err := t.dial(ctx, network, t.address)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	deadline := t.deadline
	if t.opened {
		deadline = time.Now().Add(handshakeTimeout)
	}
	conn.SetDeadline(deadline)
	t.current, t.deadline = conn, deadline
	t.rtt, t.measured = 0, time.Time{}
	return conn, nil
}

// suspend lifts the window while the user answers a question; the returned
// function restarts the window from then.
func (t *sessionTransport) suspend() (resume func()) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current != nil {
		t.current.SetDeadline(time.Time{})
	}
	return func() {
		t.mu.Lock()
		defer t.mu.Unlock()
		t.deadline = time.Now().Add(handshakeTimeout)
		if t.current != nil {
			t.current.SetDeadline(t.deadline)
		}
	}
}

// connected ends the window of the handshake in flight.
func (t *sessionTransport) connected() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.opened = true
	if t.current != nil {
		t.current.SetDeadline(time.Time{})
	}
}

// close shuts the connection the library dialed last: when the library ends
// a connection on its own account it leaves the socket open.
func (t *sessionTransport) close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.current != nil {
		t.current.Close()
	}
}

// clampSize holds a requested desktop to what the server's display channel
// accepts: an even width, and sides between minSize and maxSize.
func clampSize(width, height int) (int, int) {
	return min(max(width, minSize), maxSize) &^ 1, min(max(height, minSize), maxSize)
}

// ValidSize reports whether a width x height desktop is one a caller may ask
// for: each side within what the display channel accepts. Session rounds an
// odd width down.
// ValidAlternateShell reports whether shell can be sent as an RDP client's
// alternate shell: one line of at most 32767 UTF-16 code units.
func ValidAlternateShell(shell string) bool {
	return rdpcore.ValidAlternateShell(shell)
}

func ValidSize(width, height int) bool {
	return width >= minSize && width <= maxSize && height >= minSize && height <= maxSize
}

// scaleLevels are the interface scales Windows offers, in percent.
var scaleLevels = [...]uint32{100, 125, 150, 175, 200, 225, 250, 300, 350, 400, 450, 500}

// scalePercent is the Windows scale level nearest to scale (a device pixel per
// logical pixel), 100 for zero or a scale below it.
func scalePercent(scale float32) uint32 {
	wanted := float64(scale) * 100
	nearest := scaleLevels[0]
	for _, level := range scaleLevels[1:] {
		if math.Abs(float64(level)-wanted) < math.Abs(float64(nearest)-wanted) {
			nearest = level
		}
	}
	return nearest
}

var _ desktop.Resizer = (*Session)(nil)
var _ desktop.Refresher = (*Session)(nil)

// CanResize reports whether the server has opened its display control channel.
func (session *Session) CanResize() bool { return session.client.CanResize() }

// Resize asks the server for a width x height desktop drawn at scale, keeping
// the session. The frame follows when the server has made the new desktop.
func (session *Session) Resize(width, height int, scale float32) error {
	width, height = clampSize(width, height)
	return session.client.ResizeDisplay(width, height, scalePercent(scale))
}

var _ desktop.MonitorResizer = (*Session)(nil)

// MaxMonitors is how many monitors the server's display channel accepts, zero
// until it is open.
func (session *Session) MaxMonitors() int { return session.client.MaxMonitors() }

// ResizeMonitors asks the server for a desktop of several monitors, keeping the
// session. A monitor's sides are held to what the display channel accepts and
// its width made even, as Resize does a single desktop's; the monitors keep
// the places they were given.
func (session *Session) ResizeMonitors(monitors []desktop.Monitor) error {
	if len(monitors) == 0 {
		return errors.New("rdp: no monitors")
	}
	layout := make([]disp.MonitorLayout, len(monitors))
	for index, monitor := range monitors {
		width, height := clampSize(monitor.Width, monitor.Height)
		layout[index] = disp.MonitorLayout{
			Left: int32(monitor.X), Top: int32(monitor.Y),
			Width: uint32(width), Height: uint32(height),
			DesktopScaleFactor: scalePercent(monitor.Scale),
		}
		if monitor.Primary {
			layout[index].Flags = disp.MonitorLayoutPrimary
		}
	}
	return session.client.ResizeMulti(layout)
}

// translate turns the library's authentication failure into this package's.
// endedReason is why a running session ended, as Open would say it of a
// refusal: a redirection partway through can end the session on the refusal
// of the password the user gave the account it names, which is ErrAuthFailed,
// so a caller does not redial into the same refusal. Any other refusal, of the
// user's own password (which may carry a one-time code since expired), a
// cookie or a password the redirection sent, a redial may well get past.
func endedReason(err error) error {
	if _, ok := errors.AsType[*rdpcore.RedirectedAccountError](err); ok {
		return fmt.Errorf("%w: %w", ErrAuthFailed, err)
	}
	return err
}

func translate(err error) error {
	if refused, ok := errors.AsType[*rdpcore.RedirectedAccountError](err); ok {
		return fmt.Errorf("%w: %w", ErrAuthFailed, refused)
	}
	if errors.Is(err, rdpcore.ErrRedirectPasswordRefused) {
		return fmt.Errorf("%w: %w", ErrAuthFailed, err)
	}
	if errors.Is(err, rdpcore.ErrAuthFailed) {
		return fmt.Errorf("%w: %v", ErrAuthFailed, err)
	}
	return err
}

func (session *Session) wake() {
	if session.opts.Notify != nil {
		session.opts.Notify()
	}
}

// finish records why the connection ended, once, and closes Done.
func (session *Session) finish(err error) {
	session.mu.Lock()
	select {
	case <-session.done:
		session.mu.Unlock()
		return
	default:
	}
	if session.closed {
		err = nil
	}
	session.err = err
	session.pointerKind = desktop.PointerSystem
	session.pointerShape = desktop.PointerShape{}
	session.pointerVersion++
	close(session.done)
	session.mu.Unlock()
	session.transport.close()
	session.wake()
}

// maxDirty is how many changed rectangles are kept before they collapse into
// their bounding box, as desktop.Frame does.
const maxDirty = 16

// rectBandRows is how many rows Present reads out of the framebuffer at a time.
// It is the size of the scratch buffer, not of the picture.
const rectBandRows = 64

// syncSize follows the library's screen size: a resize marks the whole picture
// changed, because the remote repaints it.
func (session *Session) syncSize() {
	w, h := session.client.FramebufferDims()
	if w <= 0 || h <= 0 {
		return
	}
	session.pictureMu.Lock()
	if session.width == w && session.height == h {
		session.pictureMu.Unlock()
		return
	}
	session.width, session.height = w, h
	session.sized = true
	session.dirty = append(session.dirty[:0], desktop.Rect{X: 0, Y: 0, Width: w, Height: h})
	session.clearTextureLayersLocked()
	session.pictureMu.Unlock()
	session.wake()
}

// markDirty records a changed rectangle. Beyond maxDirty of them they collapse
// into their bounding box, so a flood of small updates costs one larger read.
func (session *Session) markDirty(x, y, width, height int) {
	if width <= 0 || height <= 0 {
		return
	}
	rect := desktop.Rect{X: x, Y: y, Width: width, Height: height}
	session.pictureMu.Lock()
	// A rectangle already covered adds nothing, and one that covers others
	// replaces them: repeated full-screen updates stay a single read.
	for _, other := range session.dirty {
		if other.Contains(rect) {
			session.carveTextureLayersLocked(rect)
			session.pictureMu.Unlock()
			session.wake()
			return
		}
	}
	kept := session.dirty[:0]
	for _, other := range session.dirty {
		if !rect.Contains(other) {
			kept = append(kept, other)
		}
	}
	session.dirty = kept
	if len(session.dirty) >= maxDirty {
		union := rect
		for _, other := range session.dirty {
			union = union.Union(other)
		}
		session.dirty = append(session.dirty[:0], union)
	} else {
		session.dirty = append(session.dirty, rect)
	}
	session.carveTextureLayersLocked(rect)
	session.pictureMu.Unlock()
	session.wake()
}

// onBitmap is called on the receive goroutine after the library drew into its
// framebuffer: only the changed rectangle is recorded, and Present reads it.
func (session *Session) onBitmap(update *rdpcore.BitmapUpdate) {
	session.syncSize()
	session.markDirty(update.X, update.Y, update.Width, update.Height)
}

// onStrided is a picture update of the graphics pipeline. The library has
// already drawn it into its framebuffer (WriteRectStridedTopDown), so the data
// handed here is not converted again.
func (session *Session) onStrided(x, y, width, height int, data []byte, stride int) {
	session.syncSize()
	session.markDirty(x, y, width, height)
}

// Info describes the session. A connection on Standard RDP Security, asked for
// or fallen back to, has only RC4 under a server key no authority vouches for,
// and a reconnection may land on either layer, so that is read each time.
func (session *Session) Info() desktop.Info {
	info := session.info
	if info.Encrypted && session.client != nil && session.client.StandardSecurity() {
		info.Encrypted = false
	}
	return info
}
func (session *Session) Size() (width, height int) {
	session.pictureMu.Lock()
	defer session.pictureMu.Unlock()
	return session.width, session.height
}

// Present brings dst up to date from the library's framebuffer: the changed
// rectangles are read once, in rows, and no second full-screen copy is kept.
func (session *Session) Present(dst desktop.Presenter) bool {
	session.pictureMu.Lock()
	if session.width <= 0 || session.height <= 0 || (!session.sized && len(session.dirty) == 0) {
		session.pictureMu.Unlock()
		return false
	}
	width, height, sized := session.width, session.height, session.sized
	session.presentRects = append(session.presentRects[:0], session.dirty...)
	session.dirty = session.dirty[:0]
	session.sized = false
	session.pictureMu.Unlock()

	if sized {
		dst.Resize(width, height)
	}
	for _, rect := range session.presentRects {
		need := rect.Width * rectBandRows * 4
		if cap(session.buffer) < need {
			session.buffer = make([]byte, need)
		}
		session.client.ReadRectBGRA(session.buffer[:need], rect.X, rect.Y, rect.Width, rect.Height, rectBandRows, dst.Update)
	}
	return true
}

// Snapshot reads the whole picture from the library's framebuffer, which is
// held still while it is read, into dst. The bands go through a scratch of
// their own: Present may be using the session's buffer at the same time, and
// a framebuffer caught mid-resize clips the bands to its own size.
func (session *Session) Snapshot(dst []byte) ([]byte, int, int) {
	width, height := session.Size()
	if width <= 0 || height <= 0 {
		return dst[:0], 0, 0
	}
	need := width * height * 4
	if cap(dst) < need {
		dst = make([]byte, need)
	}
	dst = dst[:need]
	clear(dst)
	scratch := make([]byte, width*rectBandRows*4)
	session.client.ReadRectBGRA(scratch, 0, 0, width, height, rectBandRows, func(x, y, w, h int, pix []byte, stride int) {
		for row := 0; row < h; row++ {
			copy(dst[((y+row)*width+x)*4:][:w*4], pix[row*stride:][:w*4])
		}
	})
	return dst, width, height
}

func (session *Session) Done() <-chan struct{} { return session.done }

func (session *Session) Err() error {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.err
}

func (session *Session) Close() error {
	session.mu.Lock()
	session.closed = true
	session.pointerKind = desktop.PointerSystem
	session.pointerShape = desktop.PointerShape{}
	session.pointerVersion++
	session.mu.Unlock()
	err := session.client.Close()
	// The library reports an ending it did not cause through OnDisconnect;
	// closing is the caller's own ending and has no report.
	session.finish(nil)
	return err
}

// SetActive suppresses the server's picture while nobody sees it, and asks for a
// full repaint when someone does.
func (session *Session) SetActive(active bool) {
	_ = session.client.SetOutputSuppressed(!active)
}

func (session *Session) Refresh(rect desktop.Rect) error {
	return session.client.RefreshRect(rect.X, rect.Y, rect.Width, rect.Height)
}

// clipboardRequester is the part of the RDP client a remote clipboard
// announcement asks for data from. *rdpcore.Client implements it.
type clipboardRequester interface {
	RequestClipboard() error
	RequestClipboardImage() error
	RequestClipboardFiles() error
	RequestClipboardFileList() error
}

// requestRemoteClipboard asks the server for the data of the formats its
// clipboard announced: files win over text, and text over a picture, so a copy
// that offers several formats arrives once.
func (session *Session) requestRemoteClipboard(client clipboardRequester, hasText, hasImage, hasFiles bool) {
	if !session.clipboardShared() {
		return
	}
	switch {
	case hasFiles && session.opts.DeferClipboardFiles:
		_ = client.RequestClipboardFileList()
	case hasFiles:
		_ = client.RequestClipboardFiles()
	case hasText:
		_ = client.RequestClipboard()
	case hasImage:
		_ = client.RequestClipboardImage()
	}
}

// requestSharedClipboard asks the server for the format of its last clipboard
// announcement once sharing is on again, choosing at most one as a new
// announcement does.
func (session *Session) requestSharedClipboard(client clipboardRequester, announced func() (hasText, hasImage, hasFiles bool)) {
	hasText, hasImage, hasFiles := announced()
	session.requestRemoteClipboard(client, hasText, hasImage, hasFiles)
}

// onRemoteImage records the PNG picture the server's clipboard delivered. It
// runs on the connection's read goroutine.
func (session *Session) onRemoteImage(png []byte) {
	session.mu.Lock()
	if !session.sharing {
		session.mu.Unlock()
		return
	}
	session.remoteImage, session.hasImage = png, true
	session.mu.Unlock()
	session.wake()
}

func (session *Session) RemoteClipboard() (string, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	text, ok := session.remote, session.hasText
	session.remote, session.hasText = "", false
	return text, ok
}

// RemoteClipboardImage returns the PNG picture the server's clipboard
// delivered since the previous call (see desktop.ImageReceiver).
func (session *Session) RemoteClipboardImage() ([]byte, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	png, ok := session.remoteImage, session.hasImage
	session.remoteImage, session.hasImage = nil, false
	return png, ok
}

// RemoteFiles returns the files the server's clipboard delivered since the
// previous call (see desktop.FileReceiver).
func (session *Session) RemoteFiles() (desktop.ReceivedFiles, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	files, ok := session.remoteFiles, session.hasFiles
	session.remoteFiles, session.hasFiles = desktop.ReceivedFiles{}, false
	return files, ok
}

// onFileList records the server's file list read on demand, or why none
// arrived, for the workbench to promise it to the local clipboard.
func (session *Session) onFileList(files []rdpcore.ClipboardFile, version uint64, err error) {
	list := desktop.ClipboardFileList{Version: version, Err: err}
	for _, file := range files {
		size := int64(-1)
		if file.HasSize {
			size = int64(min(file.Size, math.MaxInt64))
		}
		list.Files = append(list.Files, desktop.FileListing{Name: file.Name, Size: size, Dir: file.Dir})
	}
	session.mu.Lock()
	session.remoteFileList, session.hasFileList = list, true
	session.mu.Unlock()
	session.wake()
}

// RemoteFileList returns the server's file list delivered since the previous
// call (see desktop.FileLister).
func (session *Session) RemoteFileList() (desktop.ClipboardFileList, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	list, ok := session.remoteFileList, session.hasFileList
	session.remoteFileList, session.hasFileList = desktop.ClipboardFileList{}, false
	return list, ok
}

// ReadRemoteFile reads part of a file of that list from the server (see
// desktop.FileLister).
func (session *Session) ReadRemoteFile(version uint64, index int, offset int64, length int) ([]byte, error) {
	return session.client.ReadClipboardFile(version, index, offset, length)
}

// ReleaseRemoteFileList lets the server's clipboard data go once the local
// clipboard no longer holds the promises made from it.
func (session *Session) ReleaseRemoteFileList(version uint64) {
	session.client.ReleaseClipboardFileList(version)
}

// DownloadRemoteFileList reads the list delivered on demand into a staging
// directory instead, for a caller that cannot promise it.
func (session *Session) DownloadRemoteFileList(version uint64) error {
	return session.client.DownloadClipboardFiles(version)
}

// ReceivingFiles reports the server's files being saved now (see
// desktop.FileReceiver).
func (session *Session) ReceivingFiles() (desktop.FileProgress, bool) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.receiving, session.isReceiving
}

// CancelReceivingFiles stops saving the server's files.
func (session *Session) CancelReceivingFiles() { session.client.CancelClipboardFiles() }

// onFilesProgress records how far the server's files have been read. It runs
// on the download's goroutine once per chunk, and wakes the window only when
// what the progress card draws moves: a new file, or another hundredth of the
// whole (another MiB when the whole is not known).
func (session *Session) onFilesProgress(progress rdpcore.ClipboardFilesProgress) {
	next := desktop.FileProgress{Name: strings.ReplaceAll(progress.Name, `\`, "/"), Done: int64(min(progress.Done, math.MaxInt64)), Size: -1}
	step := next.Done >> 20
	if progress.HasTotal {
		next.Size = int64(min(progress.Total, math.MaxInt64))
		step = 0
		if next.Size > 0 {
			step = int64(float64(next.Done) / float64(next.Size) * 100)
		}
	}
	session.mu.Lock()
	changed := progress.Active != session.isReceiving || next.Name != session.receiving.Name || step != session.receivingStep
	session.receiving, session.isReceiving, session.receivingStep = next, progress.Active, step
	if !progress.Active {
		session.receiving = desktop.FileProgress{}
	}
	session.mu.Unlock()
	if changed {
		session.wake()
	}
}

// Bells: RDP has no bell the client hears.
func (session *Session) Bells() int { return 0 }

func (session *Session) SetClipboard(text string) error {
	if !session.clipboardShared() {
		return nil
	}
	return translateClipboardError(session.client.SetClipboard(text))
}

// SetClipboardImage offers a picture from this computer's clipboard as what the
// remote clipboard holds, replacing its text (see desktop.ImageClipboard).
func (session *Session) SetClipboardImage(png []byte) error {
	if !session.clipboardShared() {
		return nil
	}
	return translateClipboardError(session.client.SetClipboardImage(png))
}

// SetClipboardFiles offers files of this computer to the server's clipboard, as a
// clipboard file transfer (see desktop.FileClipboard).
func (session *Session) SetClipboardFiles(paths []string) (desktop.FileOffer, error) {
	if !session.clipboardShared() {
		return desktop.FileOffer{}, desktop.ErrClipboardOff
	}
	offer, err := session.client.SetClipboardFiles(paths)
	result := desktop.FileOffer{Files: offer.Files, Folders: offer.Folders, Bytes: offer.Bytes, Skipped: offer.Skipped, FirstSkipped: offer.FirstSkipped}
	return result, translateClipboardError(err)
}

// SetClipboardFilesWithImage offers files of this computer alongside a PNG
// picture in the same remote clipboard update (see desktop.FileImageClipboard).
func (session *Session) SetClipboardFilesWithImage(paths []string, png []byte) (desktop.FileOffer, error) {
	if !session.clipboardShared() {
		return desktop.FileOffer{}, desktop.ErrClipboardOff
	}
	offer, err := session.client.SetClipboardFilesWithImage(paths, png)
	result := desktop.FileOffer{Files: offer.Files, Folders: offer.Folders, Bytes: offer.Bytes, Skipped: offer.Skipped, FirstSkipped: offer.FirstSkipped}
	return result, translateClipboardError(err)
}

// SetClipboardFileSources offers files whose bytes come from elsewhere to the
// server's clipboard (see desktop.FileClipboard): the server reads each one
// through its Open only when its user pastes it.
func (session *Session) SetClipboardFileSources(files []desktop.FileSource) (desktop.FileOffer, error) {
	if !session.clipboardShared() {
		return desktop.FileOffer{}, desktop.ErrClipboardOff
	}
	sources := make([]rdpcore.ClipboardFileSource, len(files))
	for index, file := range files {
		sources[index] = rdpcore.ClipboardFileSource{Name: file.Name, Size: file.Size, Dir: file.Dir, Open: file.Open}
	}
	offer, err := session.client.SetClipboardFileSources(sources)
	result := desktop.FileOffer{Files: offer.Files, Folders: offer.Folders, Bytes: offer.Bytes, Skipped: offer.Skipped, FirstSkipped: offer.FirstSkipped}
	return result, translateClipboardError(err)
}

// SetClipboardSharing turns the clipboard exchange on or off while the session
// runs. The channel is always joined; the handler stops exchanging data and
// drops what it held, so what the remote copied before is not delivered
// afterwards.
func (session *Session) SetClipboardSharing(shared bool) {
	session.mu.Lock()
	session.sharing = shared
	session.mu.Unlock()
	if !shared {
		// Take the text this side last offered off the server's view before
		// the channel stops, so a paste there cannot fetch it afterwards. When
		// the remote copied since, the clipboard is its own and stays.
		if status := session.client.ClipboardOfferStatus(); status.Accepted || status.Pending {
			_ = session.client.SetClipboard("")
		}
	}
	session.client.SetClipboardEnabled(shared)
	if shared {
		// What the remote copied while the exchange was off is still on its
		// clipboard; ask for the format it last announced now instead of
		// waiting for the next copy.
		session.requestSharedClipboard(session.client, session.client.RemoteClipboardFormats)
		return
	}
	session.mu.Lock()
	session.remote, session.hasText = "", false
	session.remoteImage, session.hasImage = nil, false
	session.remoteFiles, session.hasFiles = desktop.ReceivedFiles{}, false
	session.remoteFileList, session.hasFileList = desktop.ClipboardFileList{}, false
	session.receiving, session.isReceiving = desktop.FileProgress{}, false
	session.mu.Unlock()
}

func (session *Session) clipboardShared() bool {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.sharing
}

func translateClipboardError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, rdpcore.ErrClipboardFilesUnsupported):
		return desktop.ErrFilesUnsupported
	case errors.Is(err, rdpcore.ErrClipboardOff):
		return desktop.ErrClipboardOff
	case errors.Is(err, rdpcore.ErrClipboardNotReady):
		return desktop.ErrClipboardNotReady
	case errors.Is(err, rdpcore.ErrNothingToOffer):
		return desktop.ErrNothingToOffer
	case errors.Is(err, rdpcore.ErrTooManyFiles):
		return desktop.ErrTooManyFiles
	case errors.Is(err, rdpcore.ErrFileNameTooLong):
		return desktop.ErrPathTooLong
	}
	return err
}

// onPointer records what the server last said about its pointer. It runs on
// the connection's read goroutine.
func (session *Session) onPointer(update *rdpcore.PointerUpdate) {
	var kind desktop.PointerKind
	var shape desktop.PointerShape
	switch update.Type {
	case rdpcore.PointerNull:
		kind = desktop.PointerHidden
	case rdpcore.PointerDefault:
		kind = desktop.PointerSystem
	case rdpcore.PointerShape:
		if cached := session.shapeFrom(update); cached.Width > 0 {
			kind = desktop.PointerBitmap
			shape = cached
		} else {
			kind = desktop.PointerHidden // a shape that failed to decode hides
		}
	case rdpcore.PointerCached:
		// The client hands a cached shape on as a PointerShape; a cached index it has
		// no shape for names nothing, and the pointer stays as it was.
		return
	default:
		return
	}
	session.mu.Lock()
	session.pointerKind, session.pointerShape = kind, shape
	session.pointerVersion++
	session.mu.Unlock()
	session.wake()
}

// shapeFrom copies an update into a desktop shape, RGBA to BGRA as the
// presenter takes it, keeping the pixels the remote's pointer inverts.
func (session *Session) shapeFrom(update *rdpcore.PointerUpdate) desktop.PointerShape {
	shape := desktop.PointerShape{
		Width:  int(update.Width),
		Height: int(update.Height),
		HotX:   int(update.HotSpotX),
		HotY:   int(update.HotSpotY),
		BGRA:   make([]byte, len(update.Data)),
	}
	for index := 0; index+3 < len(update.Data); index += 4 {
		shape.BGRA[index] = update.Data[index+2]
		shape.BGRA[index+1] = update.Data[index+1]
		shape.BGRA[index+2] = update.Data[index]
		shape.BGRA[index+3] = update.Data[index+3]
	}
	if len(update.Invert) > 0 {
		shape.Invert = make([]bool, len(update.Invert))
		copy(shape.Invert, update.Invert)
	}
	return shape
}

// PointerShape implements desktop.PointerSource.
func (session *Session) PointerShape() (desktop.PointerKind, desktop.PointerShape, int) {
	session.mu.Lock()
	defer session.mu.Unlock()
	return session.pointerKind, session.pointerShape, session.pointerVersion
}

// The mouse buttons RDP carries: the three main buttons in a TS_POINTER_EVENT,
// and the X1/X2 side buttons in a TS_POINTERX_EVENT, which is how a server that
// was told the client sends them reads buttons 4 and 5 (MS-RDPBCGR 2.2.8.1.1.3.1.1.4).
var buttonFlags = [...]struct {
	button   desktop.Buttons
	flag     uint16
	extended bool
}{
	{desktop.ButtonLeft, pdu.PtrFlagsButton1, false},
	{desktop.ButtonRight, pdu.PtrFlagsButton2, false},
	{desktop.ButtonMiddle, pdu.PtrFlagsButton3, false},
	{desktop.ButtonBack, pdu.PtrXFlagsButton1, true},
	{desktop.ButtonForward, pdu.PtrXFlagsButton2, true},
}

// SendPointer sends a move, and a press or release for each button whose state
// changed since the last event.
// toggleFlags is the RDP toggle flags of the lock keys that are on.
func toggleFlags(keys desktop.LockKeys) uint32 {
	var flags uint32
	if keys.CapsLock {
		flags |= pdu.SyncCapsLock
	}
	if keys.NumLock {
		flags |= pdu.SyncNumLock
	}
	if keys.ScrollLock {
		flags |= pdu.SyncScrollLock
	}
	return flags
}

var _ desktop.LockKeySynchronizer = (*Session)(nil)

// SyncLockKeys tells the server which of this computer's lock keys are on now,
// for a keyboard that changed while the server could not see it: the window
// regained focus after another application toggled a key.
func (session *Session) SyncLockKeys(keys desktop.LockKeys) error {
	session.client.SetToggleFlags(toggleFlags(keys))
	return session.client.SynchronizeInput()
}

func (session *Session) SendPointer(x, y int, buttons desktop.Buttons) error {
	x, y = clampCoordinate(x), clampCoordinate(y)
	session.mu.Lock()
	changed := session.buttons ^ buttons
	session.buttons = buttons
	session.mu.Unlock()
	if changed == 0 {
		return session.client.SendMouse(x, y, pdu.PtrFlagsMove)
	}
	for _, entry := range buttonFlags {
		if changed&entry.button == 0 {
			continue
		}
		flags := entry.flag
		if buttons&entry.button != 0 {
			if entry.extended {
				flags |= pdu.PtrXFlagsDown
			} else {
				flags |= pdu.PtrFlagsDown
			}
		}
		var err error
		if entry.extended {
			err = session.client.SendMouseX(x, y, flags)
		} else {
			err = session.client.SendMouse(x, y, flags)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func clampCoordinate(value int) int { return max(0, min(value, 0xFFFF)) }

// maxNotches bounds what one wheel gesture sends.
const maxNotches = 10

func (session *Session) SendWheel(x, y int, wheel desktop.Wheel, _ desktop.Buttons) error {
	x, y = clampCoordinate(x), clampCoordinate(y)
	if wheel.Y != 0 {
		// A positive RDP rotation is away from the user, up; Wheel.Y is down.
		if err := session.client.SendMouseWheel(x, y, -max(-maxNotches, min(wheel.Y, maxNotches)), false); err != nil {
			return err
		}
	}
	if wheel.X != 0 {
		return session.client.SendMouseWheel(x, y, max(-maxNotches, min(wheel.X, maxNotches)), true)
	}
	return nil
}

// SendKey sends a key as a scancode, or a character that has no key on a US
// keyboard as a Unicode event, carrying the character as it was typed
// (routeKey). The server does not repeat a key it sees held, so a repeat of a
// key that is still down is sent again as such.
func (session *Session) SendKey(event desktop.KeyEvent) error {
	session.mu.Lock()
	if event.Rune == 0 && event.Key == desktop.KeyShift {
		session.shift = event.Down
	}
	route := routeKey(event, session.shift)
	session.mu.Unlock()
	if route.unicode {
		return session.typeRune(route.char, event.Down, event.Repeat)
	}
	if route.code == 0 {
		return nil
	}
	// "!" arrives with Shift held when typed on a US keyboard; typed any other
	// way (a layout where it is unshifted) Shift is not, and is added.
	if route.shift && event.Down {
		if err := session.client.SendKeyboard(0x2A, true, event.Repeat); err != nil {
			return err
		}
	}
	err := session.client.SendKeyboard(route.code, event.Down, event.Repeat)
	if route.shift && !event.Down {
		if releaseErr := session.client.SendKeyboard(0x2A, false, false); err == nil {
			err = releaseErr
		}
	}
	return err
}

// typeRune sends one character as Unicode events (a surrogate pair above the
// Basic Multilingual Plane), a press or a release.
func (session *Session) typeRune(r rune, down, repeat bool) error {
	if r < 0x20 || r == 0x7f || r > 0x10ffff {
		return nil
	}
	high, low := utf16.EncodeRune(r)
	if high == 0xFFFD && low == 0xFFFD { // in the BMP
		return session.client.SendUnicode(uint16(r), down, repeat)
	}
	if err := session.client.SendUnicode(uint16(high), down, repeat); err != nil {
		return err
	}
	return session.client.SendUnicode(uint16(low), down, repeat)
}

func (session *Session) SendText(text string) error {
	typed := 0
	runes := []rune(text)
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		if typed++; typed > maxTyped {
			return errors.New("rdp: text too long to type")
		}
		if r == '\r' {
			if i+1 < len(runes) && runes[i+1] == '\n' {
				continue
			}
			r = '\n'
		}
		if r == '\n' || r == '\t' {
			key := desktop.KeyEnter
			if r == '\t' {
				key = desktop.KeyTab
			}
			if err := session.client.SendKeyboard(keyCode(key), true, false); err != nil {
				return err
			}
			if err := session.client.SendKeyboard(keyCode(key), false, false); err != nil {
				return err
			}
			continue
		}
		if err := session.typeRune(r, true, false); err != nil {
			return err
		}
		if err := session.typeRune(r, false, false); err != nil {
			return err
		}
	}
	return nil
}

func (session *Session) ClipboardOfferStatus() desktop.ClipboardOfferStatus {
	status := session.client.ClipboardOfferStatus()
	return desktop.ClipboardOfferStatus{Version: status.Version, Ready: status.Ready, Pending: status.Pending, Accepted: status.Accepted, Rejected: status.Rejected}
}

func (session *Session) InvalidateClipboardReads() { session.client.InvalidateClipboardReads() }
