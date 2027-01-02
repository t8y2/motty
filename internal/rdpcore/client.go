// Package rdp provides a pure Go implementation of the Microsoft Remote Desktop Protocol client.
//
// This package implements MS-RDPBCGR (Remote Desktop Protocol: Basic Connectivity and Graphics Remoting)
// and related specifications to enable connecting to Windows Remote Desktop servers.
//
// Basic usage:
//
//	client, err := rdp.NewClient(&rdp.Options{
//	    Host:     "192.168.1.100",
//	    Username: "admin",
//	    Password: "secret",
//	})
//	if err != nil {
//	    log.Fatal(err)
//	}
//	defer client.Close()
//
//	client.OnBitmap(func(update *rdp.BitmapUpdate) {
//	    // Handle bitmap
//	})
//
//	if err := client.Connect(); err != nil {
//	    log.Fatal(err)
//	}
package rdp

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"math/big"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf16"

	utls "github.com/refraction-networking/utls"

	"motty/internal/rdpcore/protocol/audin"
	"motty/internal/rdpcore/protocol/ber"
	"motty/internal/rdpcore/protocol/caps"
	"motty/internal/rdpcore/protocol/clearcodec"
	"motty/internal/rdpcore/protocol/cliprdr"
	"motty/internal/rdpcore/protocol/disp"
	"motty/internal/rdpcore/protocol/dvc"
	"motty/internal/rdpcore/protocol/egfx"
	"motty/internal/rdpcore/protocol/fastpath"
	"motty/internal/rdpcore/protocol/lic"
	"motty/internal/rdpcore/protocol/mcs"
	"motty/internal/rdpcore/protocol/mppc"
	"motty/internal/rdpcore/protocol/nla"
	"motty/internal/rdpcore/protocol/nscodec"
	"motty/internal/rdpcore/protocol/orders"
	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/pointer"
	"motty/internal/rdpcore/protocol/rdpdr"
	"motty/internal/rdpcore/protocol/rdpsnd"
	"motty/internal/rdpcore/protocol/rdstls"
	"motty/internal/rdpcore/protocol/rle"
	"motty/internal/rdpcore/protocol/sec"
	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
	"motty/internal/rdpcore/util"
)

// ConnectionState represents the current state of the RDP connection
type ConnectionState int

const (
	StateDisconnected ConnectionState = iota
	StateConnecting
	StateX224Negotiation
	StateTLSHandshake
	StateAuthentication // CredSSP, or RDSTLS for a redirected session
	StateMCSConnect
	StateSecurityExchange
	StateLicensing
	StateCapabilities
	StateFinalization
	StateConnected
)

// String returns a human-readable state name
func (s ConnectionState) String() string {
	names := []string{
		"Disconnected",
		"Connecting",
		"X.224 Negotiation",
		"TLS Handshake",
		"Authentication",
		"MCS Connect",
		"Security Exchange",
		"Licensing",
		"Capabilities",
		"Finalization",
		"Connected",
	}
	if int(s) < len(names) {
		return names[s]
	}
	return fmt.Sprintf("Unknown(%d)", s)
}

// BitmapUpdate represents a screen update from the server
type BitmapUpdate struct {
	X            int    // X position
	Y            int    // Y position
	Width        int    // Bitmap width
	Height       int    // Bitmap height
	BitsPerPixel int    // Color depth
	IsCompressed bool   // Whether Data is RLE-compressed
	TopDown      bool   // True for EGFX (top-down); false for legacy (bottom-up)
	Data         []byte // Raw pixel data (may be RLE-compressed)
}

// H264TextureUpdate is the GPU surface update passed to OnH264Texture.
type H264TextureUpdate = egfx.H264TextureUpdate

// Pointer update types for PointerUpdate.Type
const (
	PointerNull    byte = 0 // Hide cursor
	PointerDefault byte = 1 // Restore default OS cursor
	PointerShape   byte = 2 // New cursor shape (Data contains RGBA)
	PointerCached  byte = 3 // Use cached cursor by CacheIndex
)

// PointerUpdate represents a cursor shape change from the server.
type PointerUpdate struct {
	Type       byte   // PointerNull, PointerDefault, PointerShape, or PointerCached
	CacheIndex uint16 // Cache slot index
	HotSpotX   uint16 // Hotspot X offset
	HotSpotY   uint16 // Hotspot Y offset
	Width      uint16 // Cursor width
	Height     uint16 // Cursor height
	Data       []byte // Top-down RGBA pixel data (only for PointerShape)
	Invert     []bool // Pixels that show the inverse of the screen, if any
}

// Client is an RDP client connection
type Client struct {
	opts    *Options
	log     *slog.Logger
	logTpkt *slog.Logger
	logNla  *slog.Logger
	logX224 *slog.Logger
	logMcs  *slog.Logger
	logSec  *slog.Logger
	logLic  *slog.Logger
	logPdu  *slog.Logger
	logFp   *slog.Logger
	logPtr  *slog.Logger
	state   ConnectionState
	stateMu sync.RWMutex

	// Network
	conn     net.Conn
	tpktConn *tpkt.Conn
	tlsConn  net.Conn          // a *tls.Conn, or a *utls.UConn for helloSchannel
	tlsCert  *x509.Certificate // the certificate the server presented in tlsConn
	writeMu  sync.Mutex        // serializes all outgoing writes

	// Negotiated parameters
	selectedProtocol uint32
	tlsMinVersion    uint16 // override for TLS version probing; 0 = default
	tlsMaxVersion    uint16 // override for TLS version probing; 0 = default
	tlsHello         tlsHello
	credsspVersion   int  // CredSSP version to advertise; 0 = use MaxCredSSPVersion
	rawNTLM          bool // raw NTLM fallback for the current CredSSP attempt

	// extendedClientData is whether the server's RDP_NEG_RSP set
	// EXTENDED_CLIENT_DATA_SUPPORTED. A server that sends no RDP_NEG_RSP, as
	// Windows Server 2003 does, has not set it.
	extendedClientData bool

	// MCS/GCC parameters
	userChannelID    uint16
	ioChannelID      uint16
	messageChannelID uint16
	autodetect       networkAutodetect
	channelIDs       []uint16
	channelNames     []string                        // ordered, matching channelIDs indices
	channelMap       map[uint16]string               // channelID → name (built after MCS Connect)
	channelOpts      map[uint16]uint32               // channelID → channel options
	channelHandlers  map[string]func(uint16, []byte) // name → handler
	serverCore       *mcs.ServerCoreData
	serverSec        *mcs.ServerSecurityData

	// Standard RDP Security (nil when using TLS)
	crypto *sec.RDPCrypto

	// Auto-reconnect cookie (MS-RDPBCGR 5.5)
	arcCookie    *sec.AutoReconnectCookie // set when server sends ARC_SC_PRIVATE_PACKET
	clientRandom [32]byte                 // preserved for HMAC verifier on reconnect

	// serverErrorInfo is the Set Error Info code the server reported in a
	// running session, zero until one arrives. The server sends it right
	// before ending the connection, so it names why the connection ends
	// instead of reporting the close that follows as a transport failure.
	serverErrorInfo atomic.Uint32

	// Dynamic virtual channels (DRDYNVC)
	dvc          *dvc.Handler
	onDynChannel func(name string, ch *dvc.DynChannel)

	// Clipboard (MS-RDPECLIP)
	clipHandler *cliprdr.Handler

	// Audio output (MS-RDPEA). The static rdpsnd channel and the
	// AUDIO_PLAYBACK_DVC dynamic channel carry the same PDUs; Windows 11 uses
	// the dynamic one.
	soundHandler *rdpsnd.Handler
	rdpdrHandler *rdpdr.Handler // nil unless drives are shared
	soundDVC     *dvc.DynChannel

	// Audio input (MS-RDPEAI) over the AUDIO_INPUT dynamic virtual channel.
	audinHandler atomic.Pointer[audin.Handler]

	// RDPGFX graphics pipeline (MS-RDPEGFX)
	egfxHandler *egfx.Handler

	// Display control (MS-RDPEDISP)
	dispHandler *disp.Handler
	// dispReady is set once the server's display control capabilities have
	// arrived: from then on Resize changes the desktop without reconnecting.
	dispReady atomic.Bool
	// dispMaxMonitors is how many monitors the server's display control
	// capabilities allow, zero until they arrive.
	dispMaxMonitors atomic.Uint32
	// displayMu guards the desktop size and scale in opts and the queued resize
	// against the receive goroutine, which reads and writes them when the server
	// resets its graphics or reactivates the session.
	displayMu       sync.Mutex
	pendingResizeW  uint16               // queued resize width (0 = none)
	pendingResizeH  uint16               // queued resize height
	pendingMonitors []disp.MonitorLayout // queued multi-monitor resize (nil = none)

	// Share session
	shareID          atomic.Uint32
	serverCaps       uint32        // bitfield of cap types advertised by server (bit N = type N)
	serverInputFlags atomic.Uint32 // TS_INPUT_CAPABILITYSET; updated on each activation
	serverBpp        int           // server's advertised color depth (15, 16, 24, 32)
	// toggleFlags is which of the client's lock keys are on (pdu.SyncCapsLock and
	// its kind), reported by every INPUT_SYNCHRONIZE the client sends.
	toggleFlags atomic.Uint32

	// certErr is why Options.VerifyCertificate refused the server (Motty addition).
	certErr error
	// standardSecurity says the last negotiation selected Standard RDP
	// Security; it is read from other goroutines (StandardSecurity).
	standardSecurity atomic.Bool

	// redirection is the Server Redirection PDU the connection being
	// established follows (MS-RDPBCGR 2.2.13.1): read while dialing,
	// authenticating and naming the session, and nil once connected.
	// redirections counts how many redirections the current chain followed.
	redirection  *pdu.RedirectInfo
	redirections int
	// redirectAnswers is what Options.AskRedirectPassword answered for each
	// account, and redirectRefusals the error it ended with, both keyed by
	// RedirectAccountKey so an account is asked about once however often its
	// credentials are read and however the server spells it: by every NLA
	// probe, the TLS-only fallback, and the reconnections of a session that a
	// redirection keeps sending there (Motty addition).
	redirectAnswers  map[string]redirectAnswer
	redirectRefusals map[string]error
	// chainDomain and chainUser, when chained, are the account the connection
	// a redirection came from logged on as: what a redirection leaves out
	// comes from it, not from Options, as FreeRDP keeps the account an
	// earlier hop set (Motty addition).
	// chainPassword, when chainHasPassword, is the password a redirection
	// sent for that account, which a later one that sends none goes on with.
	chainDomain, chainUser string
	chained                bool
	chainPassword          string
	chainHasPassword       bool
	// askedPassword says the last credentials() gave a password the user was
	// asked for a redirected account, so its refusal names that account:
	// askedDomain\askedUser, spelled as it was asked.
	askedPassword          bool
	askedDomain, askedUser string
	// sentPassword says the last credentials() gave a password a redirection
	// sent that is neither the user's own nor an answer the user gave, so its
	// refusal is not the user's (see ownerOfSent).
	sentPassword bool

	// Reusable send buffer (zero allocs in steady state)
	sendBuf []byte

	// MPPC bulk data decompression (MS-RDPBCGR 3.1.8.4.1/3.1.8.4.2)
	mppcDecomp mppc.Decompressor

	// Reusable decompression buffer for RLE bitmap data
	decompBuf []byte

	// Reusable BitmapUpdate for EGFX callbacks (avoids per-call allocation)
	egfxBitmapUpdate BitmapUpdate

	// Reusable planes buffer for NSCodec decompression
	nscodecBuf []byte

	// GDI drawing orders
	orderState     orders.DecoderState // value — avoid alloc
	glyphCache     orders.GlyphCache   // value — avoid alloc
	glyphRenderBuf []byte              // reusable pixel buffer
	polyDeltaBuf   []int               // reusable delta buffer for Polyline
	clipActive     bool                // true when order has bounds → clip to clipRect
	clipLeft       int                 // clip rectangle (inclusive bounds)
	clipTop        int
	clipRight      int
	clipBottom     int

	// Framebuffer and bitmap cache
	framebufMu     sync.RWMutex             // protects framebuf during resize vs external reads
	frameMu        sync.RWMutex             // a packet's framebuffer writes against ReadRectBGRA
	framebuf       *Framebuffer             // client-side screen buffer (bottom-up BGRX)
	scrBltBuf      []byte                   // reusable scratch for ScrBlt overlap
	clipBuf        []byte                   // reusable buffer for sub-rect extraction during clipping
	bitmapCache    orders.BitmapCache       // bitmap cache (3 caches, value type)
	brushCache     orders.BrushCache        // brush cache (64 entries, value type)
	desktopSaveBuf *orders.DesktopSaveCache // desktop save cache for SaveBitmap orders

	// Pointer (cursor) cache and conversion buffer
	pointerCache [128]*PointerUpdate // matches advertised cache size
	pointerBuf   []byte              // reusable RGBA conversion buffer

	// Virtual channel reassembly (chunked VC data from server)
	vcReassembly      map[uint16][]byte // channelID → accumulated payload
	vcReassemblyTotal int               // total bytes across all reassembly buffers

	// Fast-path fragment reassembly
	fragBuf  []byte // reusable reassembly buffer (grows, reset via fragBuf[:0])
	fragCode byte   // update Code of the in-progress fragment sequence

	// Callbacks (protected by cbMu — use load*/On* methods, not direct access)
	cbMu                     sync.RWMutex
	onNetworkRTT             func()
	onBitmap                 func(*BitmapUpdate)
	onStridedBitmap          func(x, y, w, h int, data []byte, stride int)
	onH264Frame              func(*egfx.H264Frame) // H.264 pass-through callback
	onH264Texture            func(egfx.H264TextureUpdate)
	onH264Drop               func(surfaceID uint16)
	onBeginPaint             func() // called before batch of display updates
	onEndPaint               func() // called after batch of display updates
	painting                 bool   // true while inside beginPaint/endPaint (reentrant guard)
	onPointer                func(*PointerUpdate)
	onResize                 func(width, height int)
	onDisconnect             func(error)
	onReconnecting           func()
	onReconnected            func()
	onClipboardOfferChanged  func()
	onClipboardUpdate        func(hasText, hasImage, hasFiles bool)
	onClipboardText          func(text string)
	onClipboardImage         func(pngData []byte)
	onClipboardFiles         func(files cliprdr.RemoteFiles, err error)
	onClipboardFilesProgress func(cliprdr.RemoteFilesProgress)
	onClipboardFileList      func(files []cliprdr.RemoteFile, version uint64, err error)

	// outputSuppressed says the server was told to stop sending picture
	// updates because nobody is looking at the desktop.
	outputSuppressed atomic.Bool
	// outputWanted is the owner's latest request; it is applied once the
	// connection is active and not reactivating.
	outputWanted atomic.Bool
	outputSyncMu sync.Mutex

	// The server's Demand Active General Capability Set declares whether it
	// accepts Refresh Rect and Suppress Output PDUs (MS-RDPBCGR 2.2.7.1.1).
	// Both default to supported until a Demand Active says otherwise.
	refreshRectUnsupported    atomic.Bool
	suppressOutputUnsupported atomic.Bool
	// reactivating is set from Deactivate All until the new activation's
	// capabilities and finalization complete (MS-RDPBCGR 1.3.1.3).
	reactivating atomic.Bool

	// Control
	done            chan struct{}
	receiveLoopDone chan struct{} // closed when receiveLoop exits
	closeMu         sync.Mutex
	closed          bool
	// Motty: while connecting or reconnecting, the attempt owns the TLS
	// wrapper and channel handlers. Close can cancel the dial or interrupt
	// the raw socket, but leaves cleanup to that attempt.
	connecting   bool
	reconnecting bool
	cancelDial   context.CancelFunc
}

// NewClient creates a new RDP client with the given options
func NewClient(opts *Options) (*Client, error) {
	if opts == nil {
		opts = DefaultOptions()
	}

	if err := opts.Validate(); err != nil {
		return nil, err
	}

	return &Client{
		opts:      opts,
		log:       opts.Logger.With("component", "RDP"),
		logTpkt:   opts.Logger.With("component", "TPKT"),
		logNla:    opts.Logger.With("component", "NLA"),
		logX224:   opts.Logger.With("component", "X224"),
		logMcs:    opts.Logger.With("component", "MCS"),
		logSec:    opts.Logger.With("component", "SEC"),
		logLic:    opts.Logger.With("component", "LIC"),
		logPdu:    opts.Logger.With("component", "PDU"),
		logFp:     opts.Logger.With("component", "FASTPATH"),
		logPtr:    opts.Logger.With("component", "POINTER"),
		done:      make(chan struct{}),
		serverBpp: int(opts.Depth), // default to requested depth, updated by server bitmap cap
		rawNTLM:   opts.RawNTLM,
	}, nil
}

// Motty: TLS closes its underlying socket after writing close_notify. A
// concurrent cancellation must still be able to interrupt that write, even
// over a forwarded connection that does not support write deadlines.
type clientTransport struct {
	net.Conn
	closed atomic.Bool
}

func (t *clientTransport) Close() error {
	if t.closed.Swap(true) {
		return nil
	}
	return t.Conn.Close()
}

// dialConn opens and adopts one transport (Motty divergence). Close and
// adoption must agree on who shuts the socket, even when Dial ignores ctx.
func (c *Client) dialConn(addr string) error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return ErrClosed
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	c.cancelDial = cancel
	c.closeMu.Unlock()
	defer cancel()

	dial := c.opts.Dial
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	conn, err := dial(ctx, "tcp", addr)
	c.closeMu.Lock()
	c.cancelDial = nil
	if c.closed {
		c.closeMu.Unlock()
		if err == nil {
			conn.Close()
		}
		return ErrClosed
	}
	if err == nil {
		conn = &clientTransport{Conn: conn}
		c.conn = conn
	}
	c.closeMu.Unlock()
	if err != nil {
		return err
	}
	c.tlsConn, c.tlsCert = nil, nil
	c.tpktConn = tpkt.NewConn(conn, c.logTpkt)
	return nil
}

// maxRedirections bounds how many Server Redirection PDUs one connection
// follows: a server that keeps redirecting must not keep the client forever.
const maxRedirections = 8

// maxRoutingToken is the longest routingToken an X.224 Connection Request
// carries: its length indicator is one byte, and the RDP Negotiation Request
// and the token's CRLF take the rest of the variable part.
const maxRoutingToken = 239

// Connect establishes the RDP connection. A Server Redirection PDU is followed:
// reference clients reconnect as told and the session continues on the server
// named, which is how GNOME Remote Desktop's remote login hands a client from
// the system daemon to the user's session (MS-RDPBCGR 2.2.13.1, 3.2.5.2.2).
func (c *Client) Connect() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return ErrClosed
	}
	if c.connecting || c.reconnecting || c.State() == StateConnected {
		c.closeMu.Unlock()
		return fmt.Errorf("%w: already connecting or connected", ErrConnectionFailed)
	}
	c.connecting = true
	c.closeMu.Unlock()

	if err := c.connectFresh(); err != nil {
		if c.endAttempt() {
			return ErrClosed
		}
		return err
	}
	return nil
}

func (c *Client) connectFresh() error {
	c.redirections = 0
	c.chained, c.chainHasPassword, c.chainPassword = false, false, ""
	return c.connectFollowing()
}

// connectFollowing establishes the connection for the redirection in
// c.redirection, or for Options when there is none, and follows the
// redirection the server answers with.
func (c *Client) connectFollowing() error {
	for {
		err := c.connect()
		var redirect *RedirectError
		if !errors.As(err, &redirect) {
			if err != nil {
				// A connection that did not come up has no receive loop, so
				// nothing runs beside: say which redirection it was to serve.
				inFlight := c.redirection
				c.redirection = nil
				if inFlight != nil {
					err = fmt.Errorf("%v: %w", &RedirectError{Info: inFlight}, err)
				}
			}
			return err
		}
		if c.redirections++; c.redirections > maxRedirections {
			c.redirection = nil // no connection came of it
			return fmt.Errorf("%w: the server redirected %d times in a row", ErrServerRedirect, c.redirections)
		}
		c.logRedirection(redirect.Info)
		c.resetForReconnect()
		c.chainFrom()
		c.redirection = redirect.Info
	}
}

// targetHost is the server the connection in flight goes to: the one the
// redirection names, else Options.Host.
func (c *Client) targetHost() string {
	if c.redirection != nil {
		return c.redirection.Server
	}
	return c.opts.Host
}

// targetAddr is targetHost on the session's port. A redirection names no port
// (MS-RDPBCGR 2.2.13.1), so the redirected session keeps the port it reached
// the redirecting server on.
func (c *Client) targetAddr() string {
	return net.JoinHostPort(c.targetHost(), strconv.Itoa(c.opts.Port))
}

// chainFrom records the account of the connection in flight, and the password
// a redirection sent for it, for the redirection that connection is left for.
func (c *Client) chainFrom() {
	domain, username := c.account()
	switch {
	case c.redirection != nil && c.redirection.Flags&pdu.LBPassword != 0:
		c.chainPassword = redirectPassword(c.redirection)
		c.chainHasPassword = c.chainPassword != ""
	case c.chained && c.chainHasPassword && c.chainAccount(domain, username):
		// The account goes on, and the password sent for it with it.
	default:
		c.chainHasPassword, c.chainPassword = false, ""
	}
	c.chainDomain, c.chainUser, c.chained = domain, username, true
}

// account is the account the connection in flight authenticates as: the
// domain and user name the redirection supplies, and for those it leaves out
// the account of the connection it came from, at first the user's own
// (Motty: upstream sent no user name then).
func (c *Client) account() (domain, username string) {
	domain, username = c.opts.Domain, c.opts.Username
	if c.redirection == nil {
		return domain, username
	}
	if c.chained {
		domain, username = c.chainDomain, c.chainUser
	}
	if c.redirection.Flags&pdu.LBDomain != 0 {
		domain = c.redirection.Domain
	}
	if c.redirection.Flags&pdu.LBUsername != 0 {
		username = c.redirection.Username
	}
	return domain, username
}

// credentials are account() and its password: the redirection's when it
// sends one; the user's own while the account is still the user's, as a broker
// that sends the client on after NLA usually names no password; and for an
// account the redirection names instead, the one Options.AskRedirectPassword
// gives, never the user's (Motty: upstream sent an empty password whenever the
// redirection named none). Another spelling of the user's account (CORP\alice
// for alice, a UPN for a NetBIOS name) counts as another account: whether it
// is the same one cannot be told from the names, so the user is asked.
// ownerOfSent records whose password a redirection sent for domain\username,
// so that its refusal is put to the right one: the user's own password sent
// back is the user's, an answer the user gave for the account sent back is
// that answer, and anything else is the redirection's, which asking the user
// again cannot fix.
type redirectAnswer struct {
	domain, username, password string
}

// RedirectAccountKey returns the key under which answers, refusals and
// retries for an account a redirection names are kept: its domain and user
// name without regard to case, since the server may spell them differently on
// each hop. It is for maps, not display.
func RedirectAccountKey(domain, username string) string {
	return strings.ToLower(domain) + `\` + strings.ToLower(username)
}

func (c *Client) ownerOfSent(domain, username, password string) {
	// An answer first: the user may have typed the same password for another
	// account, and its refusal is that account's, not the user's own.
	if asked, ok := c.answeredFor(domain, username, password); ok {
		c.askedPassword = true
		c.askedDomain, c.askedUser = asked.domain, asked.username
		return
	}
	// The user's own password sent back is theirs only for their own
	// account: another account that happens to use the same password is
	// still the redirection's, and its refusal must not be put to the user.
	if password != "" && password == c.opts.Password && c.ownAccount(domain, username) {
		return
	}
	c.sentPassword = true
}

// answeredFor finds the answer the user gave for domain\username, as it was
// asked, when that answer is password,.
func (c *Client) answeredFor(domain, username, password string) (redirectAnswer, bool) {
	answer, ok := c.redirectAnswers[RedirectAccountKey(domain, username)]
	return answer, ok && answer.password == password
}

// chainAccount reports whether domain\username is the account an earlier
// redirection sent a password for, spelled in any case.
func (c *Client) chainAccount(domain, username string) bool {
	return strings.EqualFold(domain, c.chainDomain) && strings.EqualFold(username, c.chainUser)
}

// ownAccount reports whether domain\username is the user's own account, as
// Options names it.
func (c *Client) ownAccount(domain, username string) bool {
	return strings.EqualFold(domain, c.opts.Domain) && strings.EqualFold(username, c.opts.Username)
}

func (c *Client) credentials() (domain, username, password string, err error) {
	domain, username = c.account()
	c.askedPassword, c.sentPassword = false, false
	switch {
	case c.redirection == nil:
		return domain, username, c.opts.Password, nil
	case c.redirection.Flags&pdu.LBPassword != 0 && redirectPassword(c.redirection) != "":
		// A field that is no password as text (a cookie for RDSTLS) counts as
		// none, as chainFrom counts it.
		password = redirectPassword(c.redirection)
		c.ownerOfSent(domain, username, password)
		return domain, username, password, nil
	case c.chained && c.chainHasPassword && c.chainAccount(domain, username):
		// An earlier redirection sent this account's password.
		c.ownerOfSent(domain, username, c.chainPassword)
		return domain, username, c.chainPassword, nil
	case c.ownAccount(domain, username):
		return domain, username, c.opts.Password, nil
	case c.selectedProtocol == x224.ProtocolRDSTLS:
		// The redirection's cookie has authenticated the session: there is
		// no password left to ask the user for.
		return domain, username, "", nil
	case c.opts.AskRedirectPassword == nil:
		return domain, username, "", nil
	}
	key := RedirectAccountKey(domain, username)
	if err := c.redirectRefusals[key]; err != nil {
		return domain, username, "", err
	}
	answer, ok := c.redirectAnswers[key]
	if !ok {
		var err error
		if answer.password, err = c.opts.AskRedirectPassword(domain, username); err != nil {
			// Fatal: no NLA probe or TLS-only fallback runs, each of which
			// would read the credentials, and so ask, again.
			err = fmt.Errorf("%w: password for the redirected account: %w: %w", ErrAuthFailed, nla.ErrCredentialsFatal, err)
			if c.redirectRefusals == nil {
				c.redirectRefusals = map[string]error{}
			}
			c.redirectRefusals[key] = err
			return domain, username, "", err
		}
		answer.domain, answer.username = domain, username
		if c.redirectAnswers == nil {
			c.redirectAnswers = map[string]redirectAnswer{}
		}
		c.redirectAnswers[key] = answer
	}
	c.askedPassword, c.askedDomain, c.askedUser = true, answer.domain, answer.username
	return domain, username, answer.password, nil
}

// redirectionHoldsCookie reports whether the redirection in flight carries its
// password as the cookie MS-RDSTLS presents back (MS-RDPBCGR 2.2.13.1).
func (c *Client) redirectionHoldsCookie() bool {
	const flags = pdu.LBPassword | pdu.LBPasswordIsPKEncrypted
	return c.redirection != nil && c.redirection.Flags&flags == flags && len(c.redirection.Password) > 0
}

// rdstlsAuth authenticates the redirected session over RDSTLS, as the
// reference clients do for a redirection that holds its password as a cookie.
func (c *Client) rdstlsAuth() error {
	c.logNla.LogAttrs(context.Background(), slog.LevelInfo, "RDSTLS authentication")
	domain, username := c.account()
	err := rdstls.Authenticate(c.tlsConn, c.logNla, rdstls.Credentials{
		RedirectionGUID: c.redirection.RedirectionGUID,
		Username:        username,
		Domain:          domain,
		Password:        c.redirection.Password,
	})
	if err == nil {
		c.logNla.LogAttrs(context.Background(), slog.LevelInfo, "RDSTLS authentication successful")
		return nil
	}
	if errors.Is(err, rdstls.ErrRefused) {
		// The cookie is the redirection's, never the user's password.
		return fmt.Errorf("%w: %w: RDSTLS: %w", ErrAuthFailed, ErrRedirectPasswordRefused, err)
	}
	return fmt.Errorf("%w: RDSTLS: %w", ErrNegotiationFailed, err)
}

// redirectPassword is the password of a redirection as text, or empty when the
// field is not one. With LB_PASSWORD_IS_PK_ENCRYPTED the field is a cookie
// for MS-RDSTLS, which rdstlsAuth presents as it is; GNOME Remote Desktop sets
// that flag anyway and puts the session's cleartext password there, so the
// text is also what a fallback to NLA authenticates with, and an unreadable
// blob gives no password.
func redirectPassword(ri *pdu.RedirectInfo) string {
	if len(ri.Password) < 4 || len(ri.Password)%2 != 0 {
		return ""
	}
	units := make([]uint16, len(ri.Password)/2)
	for i := range units {
		units[i] = binary.LittleEndian.Uint16(ri.Password[i*2:])
	}
	// The cleartext password is Unicode with a null terminator.
	if units[len(units)-1] != 0 {
		return ""
	}
	units = units[:len(units)-1]
	for _, unit := range units {
		if unit == 0 {
			return ""
		}
	}
	return string(utf16.Decode(units))
}

// logRedirection records where the server sends the client.
func (c *Client) logRedirection(ri *pdu.RedirectInfo) {
	target := ri.Server
	if target == "" {
		target = "the redirecting server"
	}
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "following server redirection",
		slog.String("target", target),
		slog.Bool("routingToken", len(ri.LoadBalanceInfo) > 0),
		slog.String("username", ri.Username),
		slog.Bool("hasPassword", len(ri.Password) > 0),
		slog.Bool("hasTargetCertificate", len(ri.TargetCertificate) > 0),
		slog.Uint64("sessionID", uint64(ri.SessionID)))
}

// connect establishes the connection; see Connect for the redirections.
func (c *Client) connect() error {
	c.setState(StateConnecting)
	c.serverErrorInfo.Store(0)

	// Step 1: TCP connection
	addr := c.targetAddr()
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "connecting", slog.String("addr", addr))

	if err := c.dialConn(addr); err != nil {
		return fmt.Errorf("%w: %v", ErrConnectionFailed, err)
	}

	// Step 2: X.224 Connection Request with RDP negotiation.
	c.setState(StateX224Negotiation)
	if err := c.negotiateX224WithFallback(); err != nil {
		return err
	}
	if c.selectedProtocol == x224.ProtocolRDP && c.opts.Security != SecurityStandard {
		if c.opts.Security != SecurityNegotiate || !c.opts.StandardSecurityFallback {
			return fmt.Errorf("%w: %w", ErrNegotiationFailed, ErrStandardSecurityOnly)
		}
	}
	if c.selectedProtocol != x224.ProtocolRDP && c.opts.Security == SecurityStandard {
		return fmt.Errorf("%w: standard RDP security was requested, but the server selected %s", ErrNegotiationFailed, x224.ProtocolName(c.selectedProtocol))
	}

	// Step 3: TLS handshake (if TLS/CredSSP selected)
	var initialTLSErr error
	if c.selectedProtocol != x224.ProtocolRDP {
		c.setState(StateTLSHandshake)
		if err := c.upgradeTLS(); err != nil {
			if errors.Is(err, ErrCertificateRejected) {
				return err
			}
			if c.selectedProtocol == x224.ProtocolHybrid {
				// CredSSP path — initial TLS failed, will probe below.
				initialTLSErr = err
			} else if c.opts.LegacyTLS && c.selectedProtocol == x224.ProtocolSSL {
				// ProtocolSSL: probe pinned TLS versions (1.2 -> 1.1 -> 1.0) only when LegacyTLS is enabled.
				tlsFallbackOK := false
				tlsVersions := []uint16{tls.VersionTLS12, tls.VersionTLS11, tls.VersionTLS10}
				tlsNames := []string{"TLS 1.2", "TLS 1.1", "TLS 1.0"}
				for i, tlsVer := range tlsVersions {
					c.log.LogAttrs(context.Background(), slog.LevelInfo, "retrying TLS-only",
						slog.String("tls", tlsNames[i]))
					if reconnErr := c.reconnectWithTLS(x224.ProtocolSSL, helloGo, tlsVer, tlsVer); reconnErr == nil {
						tlsFallbackOK = true
						break
					} else if errors.Is(reconnErr, ErrCertificateRejected) {
						return reconnErr
					}
				}
				if !tlsFallbackOK {
					return err
				}
			} else {
				return err
			}
		}
	}

	// Step 3a: RDSTLS authentication (a redirected session whose password is
	// the redirecting server's cookie).
	if c.selectedProtocol == x224.ProtocolRDSTLS {
		c.setState(StateAuthentication)
		if err := c.rdstlsAuth(); err != nil {
			return err
		}
	}

	// Step 3b: CredSSP/NLA authentication (if Hybrid selected).
	// Some servers fail CredSSP at certain TLS or CredSSP versions, or under
	// crypto/tls's ClientHello.
	// Probe: first try the natural TLS + max CredSSP version, then iterate
	// TLS legs (Windows' own ClientHello, then crypto/tls pinned at 1.3→1.0)
	// × CredSSP versions (6→2).
	// If all NLA attempts fail, fall back to TLS-only.
	if c.selectedProtocol == x224.ProtocolHybrid {
		tlsVersions := []uint16{tls.VersionTLS13, tls.VersionTLS12, tls.VersionTLS11, tls.VersionTLS10}
		tlsNames := []string{"TLS 1.3", "TLS 1.2", "TLS 1.1", "TLS 1.0"}
		type tlsLeg struct {
			hello          tlsHello
			minVer, maxVer uint16
			name           string
		}
		// Windows' ClientHello goes first: it is what Windows servers are
		// built against, and the probe only runs once crypto/tls's failed.
		legs := []tlsLeg{{helloSchannel, tls.VersionTLS10, tls.VersionTLS12, "Schannel ClientHello"}}
		for i, v := range tlsVersions {
			legs = append(legs, tlsLeg{helloGo, v, v, tlsNames[i]})
		}
		var credsspErr error
		if initialTLSErr != nil {
			credsspErr = initialTLSErr
		} else {
			credsspErr = c.tryCredSSP()
		}
		if canRetryCredSSP(credsspErr) {
			credsspVersions := []int{6, 3, 2}
		probeLoop:
			for _, leg := range legs {
				for _, csvVer := range credsspVersions {
					c.log.LogAttrs(context.Background(), slog.LevelInfo, "retrying CredSSP",
						slog.String("tls", leg.name), slog.Int("credsspVersion", csvVer))
					if reconnErr := c.reconnectWithTLS(x224.ProtocolSSL|x224.ProtocolHybrid, leg.hello, leg.minVer, leg.maxVer); reconnErr != nil {
						if errors.Is(reconnErr, ErrCertificateRejected) {
							return reconnErr
						}
						c.log.LogAttrs(context.Background(), slog.LevelDebug, "TLS handshake failed",
							slog.String("tls", leg.name), slog.Any("error", reconnErr))
						break // this TLS leg not supported, try next
					}
					c.credsspVersion = csvVer
					c.rawNTLM = c.opts.RawNTLM
					credsspErr = c.tryCredSSP()
					if credsspErr == nil {
						break probeLoop
					}
					if !canRetryCredSSP(credsspErr) {
						break probeLoop
					}
				}
			}
			c.credsspVersion = 0 // reset
			c.rawNTLM = c.opts.RawNTLM
		}
		if credsspErr != nil && !canRetryCredSSP(credsspErr) {
			// Do not repeat a logon attempt, bypass NLA after submitting
			// credentials, or retry a certificate the user rejected.
			return credsspErr
		}
		if credsspErr != nil {
			// All NLA attempts failed. Try TLS-only fallback, probing versions.
			c.log.LogAttrs(context.Background(), slog.LevelWarn, "all CredSSP attempts failed, falling back to TLS-only",
				slog.Any("lastError", credsspErr))
			tlsFallbackOK := false
			// First try with default range (Go negotiates best version).
			if reconnErr := c.reconnectWithTLS(x224.ProtocolSSL, helloGo, 0, 0); reconnErr == nil {
				tlsFallbackOK = true
			} else if errors.Is(reconnErr, ErrCertificateRejected) {
				return reconnErr
			} else {
				// Probe pinned versions.
				for i, tlsVer := range tlsVersions {
					c.log.LogAttrs(context.Background(), slog.LevelInfo, "retrying TLS-only",
						slog.String("tls", tlsNames[i]))
					if reconnErr := c.reconnectWithTLS(x224.ProtocolSSL, helloGo, tlsVer, tlsVer); reconnErr == nil {
						tlsFallbackOK = true
						break
					}
				}
			}
			if !tlsFallbackOK {
				// Server requires NLA — report the original CredSSP error.
				return credsspErr
			}
		}
	}

	// Step 4: MCS Connect Initial and Response
	c.setState(StateMCSConnect)
	if err := c.mcsConnect(); err != nil {
		return err
	}

	// Step 5: MCS Erect Domain, Attach User, Join Channels
	if err := c.mcsErectDomain(); err != nil {
		return err
	}
	if err := c.mcsAttachUser(); err != nil {
		return err
	}
	if err := c.mcsJoinChannels(); err != nil {
		return err
	}

	// Step 6: Security Exchange
	c.setState(StateSecurityExchange)
	if err := c.securityExchange(); err != nil {
		return err
	}

	// Step 6b: Client Info PDU (required for Standard RDP Security)
	if err := c.sendClientInfo(); err != nil {
		return err
	}

	// Step 7: Licensing
	c.setState(StateLicensing)
	if err := c.handleLicensing(); err != nil {
		return err
	}

	// Step 8: Capabilities Exchange
	c.setState(StateCapabilities)
	if err := c.handleCapabilitiesExchange(); err != nil {
		return err
	}

	// Step 9: Connection Finalization
	c.setState(StateFinalization)
	if err := c.handleFinalization(); err != nil {
		return err
	}

	// Initialize framebuffer and bitmap cache
	c.framebuf = NewFramebuffer(int(c.opts.Width), int(c.opts.Height))
	c.bitmapCache.Init([orders.NumBitmapCaches]int{600, 600, 2048, 4096, 2048})
	c.desktopSaveBuf = new(orders.DesktopSaveCache)

	c.log.LogAttrs(context.Background(), slog.LevelInfo, "connection established", slog.String("state", c.State().String()))

	// From here on the receive loop reports through handleDisconnect, which
	// the reconnection paths hold off while they are still connecting. A
	// redirection this connection followed is spent; under the lock, because
	// the receive loop may hand over the next one from its own goroutine.
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return ErrClosed
	}
	// A redirection during the session starts from the account it logged on as.
	if c.redirection != nil {
		c.chainFrom()
	} else {
		c.chained, c.chainHasPassword, c.chainPassword = false, false, ""
	}
	c.redirection = nil
	c.connecting, c.reconnecting = false, false
	c.receiveLoopDone = make(chan struct{})
	c.setState(StateConnected)
	c.closeMu.Unlock()
	go c.receiveLoop()

	return nil
}

// negotiateX224WithFallback negotiates the security protocol. The default asks
// for TLS+NLA, then TLS alone; a server that offers neither is refused. Standard
// RDP Security is asked for only when Options.Security selects it: its keys come
// from an unauthenticated server key, so anyone on the path can read the session.
// Each downgrade requires a fresh TCP connection because the server closes the
// socket on negotiation failure.
func (c *Client) negotiateX224WithFallback() error {
	type attempt struct {
		protos uint32
		label  string
		// require is the protocol the server must select for the attempt to
		// stand; zero accepts what it selects.
		require uint32
	}
	// Protocol sets to try, in order of preference.
	var attempts []attempt
	switch c.opts.Security {
	case SecurityStandard:
		attempts = []attempt{{x224.ProtocolRDP, "RDP Security", 0}}
	case SecurityTLSOnly:
		attempts = []attempt{{x224.ProtocolSSL, "TLS", 0}}
	default:
		if c.redirectionHoldsCookie() {
			// The reference clients answer such a redirection with RDSTLS, and
			// a server that sets the password aside for it (GNOME Remote
			// Desktop does for a client it takes to be mstsc) takes no other
			// account. RDSTLS is asked for together with TLS, as they do.
			attempts = append(attempts, attempt{x224.ProtocolRDSTLS | x224.ProtocolSSL, "RDSTLS", x224.ProtocolRDSTLS})
		}
		attempts = append(attempts,
			attempt{x224.ProtocolSSL | x224.ProtocolHybrid, "TLS+NLA", 0},
			attempt{x224.ProtocolSSL, "TLS", 0},
		)
		// A server set to Standard RDP Security alone may refuse a request for
		// TLS outright (SSL_NOT_ALLOWED_BY_SERVER) instead of selecting it. A
		// connection allowed to fall back asks it once more for that layer.
		if c.opts.StandardSecurityFallback {
			attempts = append(attempts, attempt{x224.ProtocolRDP, "RDP Security", 0})
		}
	}

	var lastErr error
	for i, a := range attempts {
		if a.protos == x224.ProtocolRDP && c.opts.Security != SecurityStandard && !errors.Is(lastErr, ErrStandardSecurityOnly) {
			break // the TLS attempts failed for another reason: report it
		}
		if i > 0 {
			// Reconnect TCP for the retry — server closed the previous socket.
			c.closeTransport(false)
			if err := c.dialConn(c.targetAddr()); err != nil {
				return fmt.Errorf("%w: reconnect for %s: %v", ErrConnectionFailed, a.label, err)
			}
		}

		err := c.negotiateX224(a.protos)
		if err == nil && a.require != 0 && c.selectedProtocol != a.require {
			err = fmt.Errorf("%w: the server did not select %s", ErrNegotiationFailed, x224.ProtocolName(a.require))
		}
		if err == nil {
			return nil
		}
		lastErr = err

		// Only retry on negotiation failure; other errors (I/O, parse) are fatal.
		if !errors.Is(err, ErrNegotiationFailed) {
			return err
		}
		c.logX224.LogAttrs(context.Background(), slog.LevelInfo, "protocol rejected, trying fallback",
			slog.String("tried", a.label), slog.Any("err", err))
	}
	return lastErr
}

// StandardSecurity reports whether the last connection negotiated Standard
// RDP Security, whose keys come from a server key no certificate authority
// vouches for. It is safe to call while the client runs.
func (c *Client) StandardSecurity() bool {
	return c.standardSecurity.Load()
}

// clientEncryptionMethods are the encryption methods offered in the client
// security data. Under TLS or NLA they are what mstsc offers, FIPS included: a
// server whose encryption level is FIPS Compliant refuses a client without it,
// though TLS then encrypts and none of them is used. Under Standard RDP
// Security the method chosen encrypts the session, and FIPS (3DES with a
// 16-byte security header) is not implemented, so it is not offered.
func clientEncryptionMethods(selectedProtocol uint32) uint32 {
	methods := sec.Method40Bit | sec.Method56Bit | sec.Method128Bit
	if selectedProtocol != x224.ProtocolRDP {
		methods |= sec.MethodFIPS
	}
	return methods
}

// verifyStandardSecurityKey hands the RSA key of a server reached by falling
// back to Standard RDP Security to Options.VerifyCertificate, as PKIX DER, so
// the caller can pin it as it pins a TLS certificate. A connection that asked
// for Standard RDP Security itself is not asked about it.
func (c *Client) verifyStandardSecurityKey(key sec.RSAPublicKey) error {
	if c.opts.Security == SecurityStandard || c.opts.VerifyCertificate == nil {
		return nil
	}
	// A redirection's target is asked about too: unlike a TLS target, whose
	// certificate the redirection may name, nothing vouches for its key.
	der, err := standardSecurityKeyDER(key)
	if err != nil {
		return fmt.Errorf("%w: server key: %v", ErrSecurityExchangeFailed, err)
	}
	if err := c.opts.VerifyCertificate(der); err != nil {
		c.certErr = err
		return fmt.Errorf("%w: %w", ErrCertificateRejected, err)
	}
	return nil
}

// standardSecurityKeyDER encodes a Standard RDP Security server key, whose
// modulus is little-endian, as a PKIX public key.
func standardSecurityKeyDER(key sec.RSAPublicKey) ([]byte, error) {
	modulus := make([]byte, len(key.Modulus))
	for i, b := range key.Modulus {
		modulus[len(modulus)-1-i] = b
	}
	public := &rsa.PublicKey{N: new(big.Int).SetBytes(modulus), E: int(key.PubExp)}
	if public.N.Sign() == 0 || public.E == 0 {
		return nil, errors.New("empty RSA key")
	}
	return x509.MarshalPKIXPublicKey(public)
}

// peerClosed reports whether err is the peer closing or resetting the
// connection itself, as opposed to a timeout, a local close, or bad data.
func peerClosed(err error) bool {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.ECONNABORTED) ||
		errors.Is(err, syscall.EPIPE) {
		return true
	}
	for _, target := range platformPeerClosed {
		if errors.Is(err, target) {
			return true
		}
	}
	return false
}

// negotiateX224 performs a single X.224 connection negotiation attempt with
// the given requested protocols bitmask.
func (c *Client) negotiateX224(requestedProtos uint32) error {
	c.logX224.LogAttrs(context.Background(), slog.LevelDebug, "sending X.224 connection request",
		slog.String("protocols", x224.ProtocolName(requestedProtos)))

	// Build Connection Request with RDP negotiation.
	// Always send Cookie: mstshash= routing token (MS-RDPBCGR 2.2.1.1).
	cookie := c.opts.Cookie
	if cookie == "" {
		cookie = c.opts.Username
	}
	cr := &x224.ConnectionRequest{
		DestRef:         0,
		SrcRef:          0,
		Class:           0,
		Cookie:          cookie,
		SendCookie:      true,
		RequestedProtos: requestedProtos,
	}
	if c.redirection != nil {
		// The redirection's LoadBalanceInfo is the routingToken of the
		// reconnection, as the server spelled it (MS-RDPBCGR 3.2.5.3.1).
		token := c.redirection.LoadBalanceInfo
		if len(token) > maxRoutingToken {
			return fmt.Errorf("%w: the server's routing token is %d bytes, more than a connection request carries", ErrNegotiationFailed, len(token))
		}
		cr.RoutingToken = string(token)
	}

	crBytes := cr.Encode()
	if err := c.tpktConn.Write(crBytes); err != nil {
		if c.redirection == nil && peerClosed(err) {
			return fmt.Errorf("%w: failed to send X.224 CR: %w", ErrNegotiationFailed, err)
		}
		return fmt.Errorf("failed to send X.224 CR: %w", err)
	}

	resp, err := c.tpktConn.Read()
	if err != nil {
		if c.redirection == nil && peerClosed(err) {
			// Some old servers reset the connection when the request offers a
			// protocol they cannot speak (NLA on a TLS-only server, for one)
			// instead of answering with a negotiation failure. Reporting it as
			// a negotiation failure lets the caller retry with the next
			// protocol set, which is how it learns what the server accepts.
			// A redirected session does not retry: the server that redirected
			// it already negotiated TLS, so a target that closes the request
			// is refusing the session, and its cause is the failure to report.
			return fmt.Errorf("%w: failed to read X.224 CC: %w", ErrNegotiationFailed, err)
		}
		return fmt.Errorf("failed to read X.224 CC: %w", err)
	}

	cc, err := x224.DecodeConnectionConfirm(c.logX224, resp)
	if err != nil {
		return fmt.Errorf("failed to parse X.224 CC: %w", err)
	}

	if cc.Type == x224.TypeRDPNegFail {
		// Both say TLS cannot be had from this server: its administrator chose
		// the RDP security layer, or it has no certificate to offer.
		if cc.FailureCode == x224.FailSSLNotAllowedByServer || cc.FailureCode == x224.FailSSLCertNotOnServer {
			return fmt.Errorf("%w: %s: %w", ErrNegotiationFailed, x224.FailureReason(cc.FailureCode), ErrStandardSecurityOnly)
		}
		return fmt.Errorf("%w: %s", ErrNegotiationFailed, x224.FailureReason(cc.FailureCode))
	}
	if c.opts.Security == SecurityTLSOnly && cc.SelectedProto != x224.ProtocolSSL {
		return fmt.Errorf("%w: TLS without NLA was requested, but the server selected %s", ErrNegotiationFailed, x224.ProtocolName(cc.SelectedProto))
	}

	c.selectedProtocol = cc.SelectedProto
	c.standardSecurity.Store(cc.SelectedProto == x224.ProtocolRDP)
	c.extendedClientData = cc.Type == x224.TypeRDPNegRsp && cc.Flags&x224.ExtendedClientDataSupported != 0
	c.logX224.LogAttrs(context.Background(), slog.LevelDebug, "server selected protocol",
		slog.String("protocol", x224.ProtocolName(c.selectedProtocol)))

	return nil
}

// legacyTLSCipherSuites is what CipherSuites is set to when LegacyTLS is on:
// the TLS 1.0-1.2 suites of the default offer plus the RSA key exchange ones a
// server that predates ECDHE may require. Go leaves the RSA key exchange suites
// out of its defaults (GODEBUG tlsrsakex) and the CBC-SHA256 one out of every
// list it builds, so naming them in CipherSuites is what re-enables them.
func legacyTLSCipherSuites() []uint16 {
	suites := make([]uint16, 0, 16)
	for _, suite := range tls.CipherSuites() {
		for _, version := range suite.SupportedVersions {
			if version == tls.VersionTLS12 {
				suites = append(suites, suite.ID)
				break
			}
		}
	}
	return append(suites,
		tls.TLS_RSA_WITH_AES_128_GCM_SHA256,
		tls.TLS_RSA_WITH_AES_256_GCM_SHA384,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA,
		tls.TLS_RSA_WITH_AES_256_CBC_SHA,
		tls.TLS_RSA_WITH_AES_128_CBC_SHA256,
		tls.TLS_RSA_WITH_3DES_EDE_CBC_SHA,
	)
}

// upgradeTLS upgrades the connection to TLS, with the ClientHello c.tlsHello
// names.
func (c *Client) upgradeTLS() error {
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "upgrading to TLS")

	minVersion := uint16(tls.VersionTLS10) // Some RDP servers only support TLS 1.0
	maxVersion := uint16(0)
	// Apply version overrides from TLS probing, or cap at 1.2 for RDP.
	if c.tlsMinVersion != 0 {
		minVersion = c.tlsMinVersion
	}
	if c.tlsMaxVersion != 0 {
		maxVersion = c.tlsMaxVersion
	} else if c.selectedProtocol == x224.ProtocolHybrid {
		// Cap TLS at 1.2 when CredSSP/NLA is selected (MS-CSSP was designed for 1.2;
		// some Windows servers fail over 1.3).
		maxVersion = tls.VersionTLS12
	}

	var (
		conn  net.Conn
		state tls.ConnectionState
		err   error
	)
	switch c.tlsHello {
	case helloSchannel:
		conn, state, err = c.handshakeSchannel(minVersion, maxVersion)
	default:
		tlsConfig := &tls.Config{
			// RDP servers use self-signed certificates, so the chain is not checked;
			// the caller pins the certificate itself through Options.VerifyCertificate
			// (Motty divergence: upstream accepted anything).
			InsecureSkipVerify: true,
			ServerName:         c.targetHost(),
			MinVersion:         minVersion,
			MaxVersion:         maxVersion,
			VerifyConnection: func(cs tls.ConnectionState) error {
				return c.verifyServerCertificate(cs.PeerCertificates)
			},
		}
		if c.opts.LegacyTLS {
			tlsConfig.CipherSuites = legacyTLSCipherSuites()
		}
		tlsConn := tls.Client(c.conn, tlsConfig)
		err = tlsConn.Handshake()
		conn, state = tlsConn, tlsConn.ConnectionState()
	}
	if err != nil {
		if c.certErr != nil {
			// Motty divergence: a certificate the caller refused ends the attempt;
			// it is not a reason to try another protocol version.
			return fmt.Errorf("%w: %w", ErrCertificateRejected, c.certErr)
		}
		return fmt.Errorf("%w: %v", ErrTLSFailed, err)
	}
	if len(state.PeerCertificates) == 0 {
		c.closeTransport(false)
		return fmt.Errorf("%w: server presented no certificate", ErrTLSFailed)
	}

	c.tlsConn = conn
	c.tlsCert = state.PeerCertificates[0]
	c.tpktConn.SetTCPConn(conn)

	c.log.LogAttrs(context.Background(), slog.LevelInfo, "TLS handshake complete", util.Hex4("version", state.Version), util.Hex4("cipher", state.CipherSuite), slog.Bool("schannelHello", c.tlsHello == helloSchannel))
	return nil
}

// handshakeSchannel runs the TLS handshake with schannelClientHello and
// returns the connection state in crypto/tls terms.
func (c *Client) handshakeSchannel(minVersion, maxVersion uint16) (net.Conn, tls.ConnectionState, error) {
	if maxVersion == 0 || maxVersion > tls.VersionTLS12 {
		maxVersion = tls.VersionTLS12
	}
	host := c.targetHost()
	uconn := utls.UClient(c.conn, &utls.Config{
		InsecureSkipVerify: true, // pinned by verifyServerCertificate, as for crypto/tls
		ServerName:         host,
		MinVersion:         minVersion,
		MaxVersion:         maxVersion,
		// Windows does not split the first record of a TLS 1.0 CBC connection,
		// and a Windows Server 2008 R2 left at TLS 1.0 drops one that is split.
		DisableCBCRecordSplitting: true,
		VerifyConnection: func(cs utls.ConnectionState) error {
			return c.verifyServerCertificate(cs.PeerCertificates)
		},
	}, utls.HelloCustom)
	if err := uconn.ApplyPreset(schannelClientHello(host, c.opts.LegacyTLS)); err != nil {
		return nil, tls.ConnectionState{}, err
	}
	if err := uconn.Handshake(); err != nil {
		return nil, tls.ConnectionState{}, err
	}
	us := uconn.ConnectionState()
	return uconn, tls.ConnectionState{
		Version:          us.Version,
		CipherSuite:      us.CipherSuite,
		PeerCertificates: us.PeerCertificates,
	}, nil
}

// verifyServerCertificate hands the server's certificate to
// Options.VerifyCertificate, recording a refusal in c.certErr.
func (c *Client) verifyServerCertificate(certs []*x509.Certificate) error {
	if c.opts.VerifyCertificate == nil {
		return nil
	}
	if len(certs) == 0 {
		return errors.New("server presented no certificate")
	}
	// A redirection names the certificate its target presents inside a
	// connection the caller already accepted (LB_TARGET_CERTIFICATE):
	// it is the server the redirection leads to, not one to ask about.
	if c.redirection != nil && len(c.redirection.TargetCertificate) > 0 &&
		bytes.Equal(certs[0].Raw, c.redirection.TargetCertificate) {
		c.log.LogAttrs(context.Background(), slog.LevelInfo, "server certificate is the target of the redirection")
		return nil
	}
	if err := c.opts.VerifyCertificate(certs[0].Raw); err != nil {
		c.certErr = err
		return err
	}
	return nil
}

// tryCredSSP attempts CredSSP authentication on the current TLS connection.
func (c *Client) tryCredSSP() error {
	c.setState(StateAuthentication)
	err := c.credsspAuth()
	if c.rawNTLM || !errors.Is(err, nla.ErrNegotiateToken) {
		return err
	}
	// Motty compatibility: WinPR 2.x treats SPNEGO as an NTLM header. Retry
	// with raw NTLM on a fresh NLA/TLS connection, only before credentials
	// were sent.
	c.rawNTLM = true
	c.logNla.LogAttrs(context.Background(), slog.LevelInfo, "retrying CredSSP with raw NTLM tokens")
	if err := c.reconnectWithTLS(x224.ProtocolSSL|x224.ProtocolHybrid, c.tlsHello, c.tlsMinVersion, c.tlsMaxVersion); err != nil {
		return err
	}
	if c.selectedProtocol != x224.ProtocolHybrid {
		return fmt.Errorf("%w: the server did not select NLA for raw NTLM", ErrNegotiationFailed)
	}
	c.setState(StateAuthentication)
	return c.credsspAuth()
}

func canRetryCredSSP(err error) bool {
	return err != nil && !errors.Is(err, nla.ErrCredentialsFatal) &&
		!errors.Is(err, nla.ErrCredentialsSent) && !errors.Is(err, ErrCertificateRejected)
}

// reconnectWithTLS tears down the current connection and establishes a new
// TCP → X.224 → TLS connection with the given protocol request, ClientHello
// and TLS version constraints. Pass minVer=0,maxVer=0 to use defaults.
func (c *Client) reconnectWithTLS(x224Protos uint32, hello tlsHello, minVer, maxVer uint16) error {
	c.closeTransport(false)
	if err := c.dialConn(c.targetAddr()); err != nil {
		return fmt.Errorf("%w: reconnect: %v", ErrConnectionFailed, err)
	}

	c.setState(StateX224Negotiation)
	if err := c.negotiateX224(x224Protos); err != nil {
		return err
	}

	c.setState(StateTLSHandshake)
	c.tlsHello = hello
	c.tlsMinVersion = minVer
	c.tlsMaxVersion = maxVer
	if err := c.upgradeTLS(); err != nil {
		return err
	}
	return nil
}

func (c *Client) credsspAuth() error {
	ver := c.credsspVersion
	if ver == 0 {
		ver = nla.MaxCredSSPVersion
	}
	c.logNla.LogAttrs(context.Background(), slog.LevelInfo, "CredSSP/NLA authentication", slog.Int("advertiseVersion", ver))
	authenticate := nla.Authenticate
	if c.rawNTLM {
		authenticate = nla.AuthenticateRawNTLM
	}
	domain, username, password, err := c.credentials()
	if err != nil {
		return err
	}
	if err := authenticate(c.tlsConn, c.tlsCert, c.logNla, c.targetHost(), domain, username, password, ver); err != nil {
		// Motty divergence: %w, so that nla.ErrCredentialsFatal survives and the
		// caller stops at the first refusal. Upstream wrapped with %v, which hid it
		// and made one wrong password into 14 logon attempts (an account lockout
		// threshold of 10 is common).
		if errors.Is(err, nla.ErrCredentialsFatal) {
			if c.askedPassword {
				// Named as it was asked, which the answer is kept under.
				return &RedirectedAccountError{Domain: c.askedDomain, Username: c.askedUser, Err: err}
			}
			if c.sentPassword {
				return fmt.Errorf("%w: %w: %s\\%s: %w", ErrAuthFailed, ErrRedirectPasswordRefused, domain, username, err)
			}
			return fmt.Errorf("%w: %w", ErrAuthFailed, err)
		}
		return fmt.Errorf("%w: CredSSP: %w", ErrNegotiationFailed, err)
	}
	c.logNla.LogAttrs(context.Background(), slog.LevelInfo, "CredSSP authentication successful")
	return nil
}

func staticChannels(opts *Options) []mcs.ChannelDef {
	var channelDefs []mcs.ChannelDef
	if opts.Clipboard {
		channelDefs = append(channelDefs, mcs.ChannelDef{Name: "cliprdr", Options: mcs.ChannelOptionInitialized | mcs.ChannelOptionEncryptRDP | mcs.ChannelOptionCompressRDP | mcs.ChannelOptionShowProtocol})
	}
	if opts.Sound != nil || opts.AudioInput != nil || len(opts.Drives) > 0 {
		// Windows needs rdpdr for audio too. Its device redirector expects
		// the DR_CORE header first, without CHANNEL_FLAG_SHOW_PROTOCOL.
		channelDefs = append(channelDefs, mcs.ChannelDef{Name: "rdpdr", Options: mcs.ChannelOptionInitialized | mcs.ChannelOptionEncryptRDP | mcs.ChannelOptionCompressRDP})
	}
	// Windows 11 does not initiate device redirection without rdpsnd.
	// Joining the channel does not opt in to playback: the Client Info PDU
	// and audio handlers still follow the user's sound setting.
	if opts.Sound != nil || len(opts.Drives) > 0 {
		channelDefs = append(channelDefs, mcs.ChannelDef{Name: "rdpsnd", Options: mcs.ChannelOptionInitialized | mcs.ChannelOptionEncryptRDP | mcs.ChannelOptionCompressRDP | mcs.ChannelOptionShowProtocol})
	}
	// drdynvc must be the last static channel (matches MS reference client ordering).
	channelDefs = append(channelDefs, mcs.ChannelDef{Name: "drdynvc", Options: mcs.ChannelOptionInitialized | mcs.ChannelOptionCompress})
	return channelDefs
}

// mcsConnect performs the MCS Connect Initial/Response exchange
func (c *Client) mcsConnect() error {
	c.logMcs.LogAttrs(context.Background(), slog.LevelInfo, "MCS Connect Initial")

	// Build GCC client data blocks
	coreData := mcs.DefaultClientCoreData(c.opts.Width, c.opts.Height, c.opts.Depth, c.selectedProtocol)

	// RDP 10.0+ and monitor layout support are required for the server to
	// open the RDPEDISP dynamic channel, enabling mid-session resize.
	coreData.Version = mcs.VersionRDP10
	coreData.EarlyCapabilityFlags |= mcs.EarlyCapSupportMonitorLayout
	coreData.EarlyCapabilityFlags |= mcs.EarlyCapSupportNetCharAutodetect | mcs.EarlyCapValidConnectionType
	coreData.ConnectionType = mcs.ConnectionTypeAutoDetect
	if c.opts.GFX {
		coreData.EarlyCapabilityFlags |= mcs.EarlyCapSupportDynvcGfxProtocol
	}

	// DPI scale factors (RDP 10.0+)
	if c.opts.DesktopScaleFactor > 0 {
		coreData.DesktopScaleFactor = c.opts.DesktopScaleFactor
		coreData.DeviceScaleFactor = c.opts.DeviceScaleFactor
		if coreData.DeviceScaleFactor == 0 {
			coreData.DeviceScaleFactor = 100
		}
		// Compute physical dimensions: width_px * 25.4 / (96 * scaleFactor/100)
		dpi := float64(96) * float64(c.opts.DesktopScaleFactor) / 100.0
		coreData.DesktopPhysicalWidth = uint32(math.Round(float64(c.opts.Width) * 25.4 / dpi))
		coreData.DesktopPhysicalHeight = uint32(math.Round(float64(c.opts.Height) * 25.4 / dpi))
	}

	// Per MS-RDPBCGR 2.2.1.3.3: when RDP_NEG_REQ was sent in the X.224 CR,
	// encryptionMethods SHOULD be set to 0 and extEncryptionMethods contains
	// the supported methods. If RDP_NEG_REQ was NOT sent (French locale only),
	// encryptionMethods contains the methods and extEncryptionMethods is 0.
	secData := &mcs.ClientSecurityData{
		EncryptionMethods:    0,
		ExtEncryptionMethods: clientEncryptionMethods(c.selectedProtocol),
	}
	clusterFlags := mcs.RedirectionSupported | (mcs.RedirectionVersion5 << 2)
	if c.opts.ConsoleSession {
		clusterFlags |= mcs.RedirectedSessionIDFieldValid
	}
	clusterData := &mcs.ClientClusterData{
		Flags: clusterFlags,
	}
	if c.redirection != nil && c.redirection.SessionID != 0 {
		// A redirection reconnects to the session the server named.
		clusterData.Flags |= mcs.RedirectedSessionIDFieldValid
		clusterData.RedirectedSessionID = c.redirection.SessionID
	}
	channelDefs := staticChannels(c.opts)
	// Audio output travels over the rdpsnd static channel above or the
	// AUDIO_PLAYBACK_DVC dynamic channel (Windows 11 uses it); audio input
	// travels over the AUDIO_INPUT dynamic channel when AudioInput is set.
	netData := &mcs.ClientNetworkData{
		Channels: channelDefs,
	}
	// Store channel names and options in order for mapping after server responds
	c.channelNames = make([]string, len(channelDefs))
	channelDefOpts := make([]uint32, len(channelDefs))
	for i, ch := range channelDefs {
		c.channelNames[i] = ch.Name
		channelDefOpts[i] = ch.Options
	}

	// TS_UD_CS_MONITOR (0xC005) — multi-monitor topology. It is an extended
	// client data block, sent only to a server that announced support for them.
	var monitorBlock []byte
	if len(c.opts.Monitors) > 1 {
		n := len(c.opts.Monitors)
		defs := make([]mcs.MonitorDef, n)
		var minLeft, minTop int
		var maxRight, maxBottom int
		for i, m := range c.opts.Monitors {
			defs[i] = mcs.MonitorDef{
				Left:   int32(m.X),
				Top:    int32(m.Y),
				Right:  int32(m.X + m.Width - 1),
				Bottom: int32(m.Y + m.Height - 1),
			}
			if m.Primary {
				defs[i].Flags = mcs.MonitorPrimary
			}
			if m.X < minLeft {
				minLeft = m.X
			}
			if m.Y < minTop {
				minTop = m.Y
			}
			if r := m.X + m.Width; r > maxRight {
				maxRight = r
			}
			if b := m.Y + m.Height; b > maxBottom {
				maxBottom = b
			}
		}
		monitorBlock = (&mcs.ClientMonitorData{Monitors: defs}).EncodeBlock()
		c.opts.Width = uint16(maxRight - minLeft)
		c.opts.Height = uint16(maxBottom - minTop)
		coreData.DesktopWidth = c.opts.Width
		coreData.DesktopHeight = c.opts.Height
		// Recompute physical dimensions with updated desktop size.
		if c.opts.DesktopScaleFactor > 0 {
			dpi := float64(96) * float64(c.opts.DesktopScaleFactor) / 100.0
			coreData.DesktopPhysicalWidth = uint32(math.Round(float64(c.opts.Width) * 25.4 / dpi))
			coreData.DesktopPhysicalHeight = uint32(math.Round(float64(c.opts.Height) * 25.4 / dpi))
		}
	}

	// Assemble client data
	var clientData []byte
	clientData = append(clientData, coreData.EncodeBlock()...)
	clientData = append(clientData, clusterData.EncodeBlock()...)
	clientData = append(clientData, secData.EncodeBlock()...)
	clientData = append(clientData, netData.EncodeBlock()...)
	if monitorBlock != nil && c.extendedClientData {
		clientData = append(clientData, monitorBlock...)
	}
	if c.extendedClientData {
		// TS_UD_CS_MCS_MSGCHANNEL: flags are reserved and must be zero. A server
		// that did not set EXTENDED_CLIENT_DATA_SUPPORTED, Windows Server 2003
		// among them, resets the connection on seeing it.
		clientData = append(clientData, 0x06, 0xC0, 0x08, 0x00, 0, 0, 0, 0)
	}

	// Build GCC Conference Create Request
	gccRequest := mcs.EncodeGCCConferenceCreateRequest(clientData)

	// Build MCS Connect Initial
	ci := &mcs.ConnectInitial{
		CallingDomainSelector: []byte{1},
		CalledDomainSelector:  []byte{1},
		UpwardFlag:            true,
		TargetParameters: ber.DomainParameters{
			MaxChannelIDs:   34,
			MaxUserIDs:      2,
			MaxTokenIDs:     0,
			NumPriorities:   1,
			MinThroughput:   0,
			MaxHeight:       1,
			MaxMCSPDUSize:   65535,
			ProtocolVersion: 2,
		},
		MinimumParameters: ber.DomainParameters{
			MaxChannelIDs:   1,
			MaxUserIDs:      1,
			MaxTokenIDs:     1,
			NumPriorities:   1,
			MinThroughput:   0,
			MaxHeight:       1,
			MaxMCSPDUSize:   1056,
			ProtocolVersion: 2,
		},
		MaximumParameters: ber.DomainParameters{
			MaxChannelIDs:   65535,
			MaxUserIDs:      64535,
			MaxTokenIDs:     65535,
			NumPriorities:   1,
			MinThroughput:   0,
			MaxHeight:       1,
			MaxMCSPDUSize:   65535,
			ProtocolVersion: 2,
		},
		UserData: gccRequest,
	}

	// Wrap in X.224 Data TPDU and send via TPKT
	mcsData := ci.Encode()
	fullPkt := x224.EncodeDataTPDU(mcsData)
	if err := c.tpktConn.Write(fullPkt); err != nil {
		return fmt.Errorf("%w: failed to send MCS Connect Initial: %v", ErrMCSConnectFailed, err)
	}

	// Read MCS Connect Response
	resp, err := c.tpktConn.Read()
	if err != nil {
		return fmt.Errorf("%w: failed to read MCS Connect Response: %v", ErrMCSConnectFailed, err)
	}

	// Strip X.224 Data TPDU header
	mcsPayload, err := x224.DecodeDataTPDU(resp)
	if err != nil {
		return fmt.Errorf("%w: failed to parse X.224 DT: %v", ErrMCSConnectFailed, err)
	}

	// Parse MCS Connect Response (BER)
	cr, err := mcs.DecodeConnectResponse(c.logMcs, mcsPayload)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSConnectFailed, err)
	}

	if cr.Result != 0 {
		return fmt.Errorf("%w: server returned result %d", ErrMCSConnectFailed, cr.Result)
	}

	// Extract GCC Conference Create Response user data
	gccUserData, err := mcs.DecodeGCCConferenceCreateResponse(cr.UserData)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSConnectFailed, err)
	}

	// Parse server data blocks
	serverCore, serverSec, serverNet, err := mcs.DecodeServerData(c.logMcs, gccUserData)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSConnectFailed, err)
	}

	c.serverCore = serverCore
	c.serverSec = serverSec
	c.ioChannelID = serverNet.IOChannelID
	c.messageChannelID = serverNet.MessageChannelID
	c.channelIDs = serverNet.ChannelIDs

	// Build channel ID → name map and channel ID → options map
	c.channelMap = make(map[uint16]string, len(c.channelIDs))
	c.channelOpts = make(map[uint16]uint32, len(c.channelIDs))
	c.vcReassembly = make(map[uint16][]byte)
	for i, id := range c.channelIDs {
		if i < len(c.channelNames) {
			c.channelMap[id] = c.channelNames[i]
			c.channelOpts[id] = channelDefOpts[i]
			c.logMcs.LogAttrs(context.Background(), slog.LevelDebug, "channel mapped", slog.String("name", c.channelNames[i]), slog.Int("id", int(id)), util.Hex8("opts", uint32(channelDefOpts[i])))
		}
	}

	// Initialize DRDYNVC handler on the "drdynvc" static channel
	c.initDVC(vcChunkSize, func(data []byte) error {
		return c.sendChannelData("drdynvc", data)
	})
	c.registerChannelHandler("drdynvc", func(_ uint16, data []byte) {
		if len(data) < 1 {
			c.log.LogAttrs(context.Background(), slog.LevelWarn, "drdynvc empty PDU")
			return
		}
		c.log.LogAttrs(context.Background(), slog.LevelDebug, "drdynvc static channel data", slog.Int("len", len(data)), util.Hex2("hdr", data[0]), util.Hex2("cmd", (data[0]>>4)&0x0F))
		c.dvc.ProcessPDU(data)
	})

	// Initialize cliprdr handler on the "cliprdr" static channel
	if c.opts.Clipboard {
		c.clipHandler = cliprdr.NewHandler(func(data []byte) error {
			return c.sendChannelData("cliprdr", data)
		}, c.log.With("component", "CLIPRDR"))
		c.clipHandler.OnOfferChanged(func() {
			c.cbMu.RLock()
			fn := c.onClipboardOfferChanged
			c.cbMu.RUnlock()
			if fn != nil {
				fn()
			}
		})
		c.clipHandler.OnRemoteCopy(func(hasText, hasImage, hasFiles bool) {
			if fn := c.loadOnClipboardUpdate(); fn != nil {
				fn(hasText, hasImage, hasFiles)
			}
		})
		c.clipHandler.OnTextData(func(text string) {
			if fn := c.loadOnClipboardText(); fn != nil {
				fn(text)
			}
		})
		c.clipHandler.OnImageData(func(pngData []byte) {
			if fn := c.loadOnClipboardImage(); fn != nil {
				fn(pngData)
			}
		})
		c.clipHandler.OnRemoteFiles(func(files cliprdr.RemoteFiles, err error) {
			if fn := c.loadOnClipboardFiles(); fn != nil {
				fn(files, err)
			}
		})
		c.clipHandler.OnRemoteFilesProgress(func(progress cliprdr.RemoteFilesProgress) {
			c.cbMu.RLock()
			fn := c.onClipboardFilesProgress
			c.cbMu.RUnlock()
			if fn != nil {
				fn(progress)
			}
		})
		c.clipHandler.OnRemoteFileList(func(files []cliprdr.RemoteFile, version uint64, err error) {
			c.cbMu.RLock()
			fn := c.onClipboardFileList
			c.cbMu.RUnlock()
			if fn != nil {
				fn(files, version, err)
			}
		})
		c.registerChannelHandler("cliprdr", func(_ uint16, data []byte) {
			if c.clipHandler == nil {
				return
			}
			c.clipHandler.ProcessPDU(data)
		})
	}

	// Without shared drives the rdpdr channel is present for the audio
	// endpoints only, and its PDUs are read and ignored. With drives it
	// carries the device redirection handshake and the drives' I/O.
	if len(c.opts.Drives) > 0 {
		computerName, _ := os.Hostname()
		if computerName == "" {
			computerName = "motty"
		}
		rdpdrLog := c.log.With("component", "RDPDR")
		c.rdpdrHandler = rdpdr.NewHandler(func(data []byte) error {
			return c.sendChannelData("rdpdr", data)
		}, rdpdrLog, computerName)
		for i, d := range c.opts.Drives {
			c.rdpdrHandler.AddDrive(uint32(i+1), d.Name, d.LocalPath, d.ReadOnly)
		}
		c.registerChannelHandler("rdpdr", func(_ uint16, data []byte) {
			if c.rdpdrHandler != nil {
				c.rdpdrHandler.ProcessPDU(data)
			}
		})
	} else if c.opts.Sound != nil || c.opts.AudioInput != nil {
		c.registerChannelHandler("rdpdr", func(_ uint16, data []byte) {
			c.log.LogAttrs(context.Background(), slog.LevelDebug, "rdpdr data ignored", slog.Int("bytes", len(data)))
		})
	}

	if c.opts.AudioInput != nil {
		c.audinHandler.Store(audin.NewHandler(nil, c.opts.AudioInput, c.log.With("component", "AUDIN")))
	} else {
		c.audinHandler.Store(nil)
	}

	// Initialize the rdpsnd handler on the "rdpsnd" static channel.
	if c.opts.Sound != nil {
		c.soundHandler = rdpsnd.NewHandler(func(data []byte) error {
			return c.sendChannelData("rdpsnd", data)
		}, c.opts.Sound, c.log.With("component", "RDPSND"))
		c.registerChannelHandler("rdpsnd", func(_ uint16, data []byte) {
			if c.soundHandler == nil {
				return
			}
			c.soundHandler.SetSendFn(func(pdu []byte) error { return c.sendChannelData("rdpsnd", pdu) })
			c.soundHandler.ProcessPDU(data)
		})
	} else if len(c.opts.Drives) > 0 {
		// The channel is present only for device redirection.
		c.registerChannelHandler("rdpsnd", func(uint16, []byte) {})
	}

	c.logMcs.LogAttrs(context.Background(), slog.LevelInfo, "MCS Connect Response", slog.Int("ioChannel", int(c.ioChannelID)), slog.Int("virtualChannels", len(c.channelIDs)))

	return nil
}

// initDVC sets up the DRDYNVC handler and dispatches server-initiated dynamic
// virtual channels. Any channel without a built-in handler (or an OnDynChannel
// callback) is rejected per MS-RDPEDYC 3.2.5.1.2: accepting unimplemented
// channels such as MS-RDPEI ("Microsoft::Windows::RDS::Input") makes Windows
// Server briefly pop up the touch/virtual keyboard before tearing it down.
func (c *Client) initDVC(maxPDUPayload int, sendFn func([]byte) error) {
	c.dvc = dvc.NewHandler(sendFn, c.opts.Logger.With("component", "DVC"), maxPDUPayload)
	c.dvc.OnChannel(func(name string, ch *dvc.DynChannel) {
		// Reject MS-RDPEVOR (Video Optimized Remoting) channels.
		// The server uses these to attempt H.264 video offloading; if the
		// client accepts but doesn't respond, the server pauses EGFX frame
		// delivery for ~5-7s waiting for a codec response, causing video
		// freezes. Rejecting tells the server to stay on EGFX encoding.
		if name == "Microsoft::Windows::RDS::Video::Control::v08.01" ||
			name == "Microsoft::Windows::RDS::Video::Data::v08.01" {
			ch.Reject()
			return
		}
		handled := false
		// ECHO channel: echo received data back to server (round-trip keepalive)
		if name == "ECHO" {
			handled = true
			echoID := ch.ID
			ch.SetHandler(func(data []byte) {
				_ = c.dvc.SendData(echoID, data)
			})
		}
		// Auto-register RDPEDISP handler
		if name == disp.ChannelName {
			handled = true
			c.dispHandler = disp.NewHandler(func(data []byte) error {
				return c.dvc.SendData(ch.ID, data)
			}, c.opts.Logger.With("component", "DISP"))
			ch.SetHandler(func(data []byte) {
				if c.dispHandler == nil {
					return
				}
				c.dispHandler.ProcessPDU(data)
			})
			// Flush any pending resize once the server sends caps
			c.dispHandler.OnReady(func() {
				if c.dispHandler == nil {
					return
				}
				if caps := c.dispHandler.Caps(); caps != nil {
					c.dispMaxMonitors.Store(caps.MaxNumMonitors)
				}
				c.dispReady.Store(true)
				c.displayMu.Lock()
				defer c.displayMu.Unlock()
				if c.pendingMonitors != nil {
					monitors := c.pendingMonitors
					c.pendingMonitors = nil
					c.log.LogAttrs(context.Background(), slog.LevelDebug, "flushing queued multi-monitor resize", slog.Int("monitors", len(monitors)))
					if err := c.dispHandler.ResizeMulti(monitors); err != nil {
						c.log.LogAttrs(context.Background(), slog.LevelError, "queued multi-monitor resize failed", slog.Any("err", err))
					}
				} else if c.pendingResizeW > 0 && c.pendingResizeH > 0 {
					w, h := c.pendingResizeW, c.pendingResizeH
					c.pendingResizeW = 0
					c.pendingResizeH = 0
					c.log.LogAttrs(context.Background(), slog.LevelDebug, "flushing queued resize", slog.Int("width", int(w)), slog.Int("height", int(h)))
					var resizeErr error
					if c.opts.DesktopScaleFactor > 0 {
						resizeErr = c.dispHandler.ResizeWithDPI(uint32(w), uint32(h), c.opts.DesktopScaleFactor, c.opts.DeviceScaleFactor)
					} else {
						resizeErr = c.dispHandler.Resize(uint32(w), uint32(h))
					}
					if resizeErr != nil {
						c.log.LogAttrs(context.Background(), slog.LevelError, "queued resize failed", slog.Any("err", resizeErr))
					}
				}
			})
			c.log.LogAttrs(context.Background(), slog.LevelInfo, "display control channel opened", slog.Int("id", int(ch.ID)))
		}
		// RDPGFX graphics pipeline (MS-RDPEGFX)
		if name == egfx.ChannelName {
			if !c.opts.GFX {
				ch.Reject()
				return
			}
			handled = true
			// Motty: the graphics channel can open after Connect has returned.
			// Publish a fully configured handler, or stop it if Close won.
			h := egfx.NewHandler(ch.SendData, c.opts.Logger.With("component", "EGFX"))
			h.SetClearCodecDecoder(clearcodec.New(c.opts.Logger.With("component", "CLEARCODEC")))
			if !c.opts.NoAVC && (c.opts.H264TextureDecoderFactory != nil || c.opts.H264DecoderFactory != nil) {
				if c.opts.H264DecoderFactory != nil {
					h.SetH264DecoderFactory(c.opts.H264DecoderFactory)
				}
				if c.opts.H264TextureDecoderFactory != nil {
					h.SetH264TextureDecoderFactory(c.opts.H264TextureDecoderFactory)
				}
				h.SetAVCEnabled(true)
				h.OnH264Texture(func(update egfx.H264TextureUpdate) {
					if fn := c.loadOnH264Texture(); fn != nil {
						fn(update)
					}
				})
				h.OnH264Drop(func(surfaceID uint16) {
					if fn := c.loadOnH264Drop(); fn != nil {
						fn(surfaceID)
					}
				})
			} else if c.loadOnH264Frame() != nil && !c.opts.NoAVC {
				h.SetAVCEnabled(true)
				h.OnH264Frame(func(f *egfx.H264Frame) {
					c.loadOnH264Frame()(f)
				})
			}
			h.OnStridedBitmap(func(surfID uint16, x, y, w, h int, data []byte, stride int) {
				if c.framebuf != nil {
					c.framebuf.WriteRectStridedTopDown(x, y, w, h, data, stride)
				}
				if fn := c.loadOnStridedBitmap(); fn != nil {
					fn(x, y, w, h, data, stride)
				}
			})
			if c.loadOnBitmap() != nil && c.loadOnStridedBitmap() == nil {
				h.OnBitmap(func(surfID uint16, x, y, w, h int, data []byte) {
					c.egfxBitmapUpdate = BitmapUpdate{
						X: x, Y: y, Width: w, Height: h,
						BitsPerPixel: 32, TopDown: true, Data: data,
					}
					if fn := c.loadOnBitmap(); fn != nil {
						fn(&c.egfxBitmapUpdate)
					}
				})
			}
			h.OnBeginPaint(func() {
				c.beginPaint()
			})
			h.OnEndPaint(func() {
				c.endPaint()
			})
			h.OnResetGraphics(func(w, h int) {
				// The server picks this size, so hold it to what a display can
				// show rather than letting one PDU allocate the frame buffer.
				if w <= 0 || h <= 0 {
					c.log.LogAttrs(context.Background(), slog.LevelWarn, "ResetGraphics with an empty desktop, ignoring",
						slog.Int("width", w), slog.Int("height", h))
					return
				}
				if w > MaxDesktopSize || h > MaxDesktopSize {
					c.log.LogAttrs(context.Background(), slog.LevelWarn, "ResetGraphics desktop larger than the client can show, clamping",
						slog.Int("width", w), slog.Int("height", h), slog.Int("limit", MaxDesktopSize))
					w, h = min(w, MaxDesktopSize), min(h, MaxDesktopSize)
				}
				c.log.LogAttrs(context.Background(), slog.LevelDebug, "EGFX ResetGraphics callback", slog.Int("width", w), slog.Int("height", h), slog.Bool("hasFramebuf", c.framebuf != nil))
				c.displayMu.Lock()
				c.opts.Width = uint16(w)
				c.opts.Height = uint16(h)
				c.displayMu.Unlock()
				c.framebufMu.Lock()
				if c.framebuf != nil {
					c.framebuf.Resize(w, h)
				}
				c.framebufMu.Unlock()
				if fn := c.loadOnResize(); fn != nil {
					fn(w, h)
				}
			})
			c.closeMu.Lock()
			if c.closed || c.egfxHandler != nil {
				c.closeMu.Unlock()
				h.Close()
				ch.Reject()
				return
			}
			c.egfxHandler = h
			c.closeMu.Unlock()
			ch.OnClose(func() {
				c.closeMu.Lock()
				if c.closed {
					c.closeMu.Unlock()
					return // releaseConnection owns the handler
				}
				c.egfxHandler = nil
				c.closeMu.Unlock()
				h.Close()
			})
			ch.SetHandler(func(data []byte) {
				c.log.LogAttrs(context.Background(), slog.LevelDebug, "RDPGFX DVC data received", slog.Int("len", len(data)))
				h.ProcessPDU(data)
			})
			// Send CAPS_ADVERTISE AFTER create response via OnOpen callback
			ch.OnOpen(func() {
				c.log.LogAttrs(context.Background(), slog.LevelDebug, "RDPGFX channel sending CAPS_ADVERTISE")
				if err := h.SendCapsAdvertise(); err != nil {
					c.log.LogAttrs(context.Background(), slog.LevelError, "failed to send EGFX caps advertise", slog.Any("err", err))
				} else {
					c.log.LogAttrs(context.Background(), slog.LevelDebug, "RDPGFX CAPS_ADVERTISE sent successfully")
				}
			})
			c.log.LogAttrs(context.Background(), slog.LevelInfo, "RDPGFX channel opened", slog.Int("id", int(ch.ID)))
		}
		if name == "AUDIO_PLAYBACK_DVC" {
			if c.opts.Sound == nil || c.soundHandler == nil {
				ch.Reject()
				return
			}
			c.soundDVC = ch
			ch.SetHandler(func(data []byte) {
				if c.soundHandler == nil || c.dvc == nil {
					return
				}
				// The player goroutine confirms through this function after the
				// receive goroutine may have replaced c.dvc, so it holds the handler.
				channels := c.dvc
				c.soundHandler.SetSendFn(func(pdu []byte) error { return channels.SendData(ch.ID, pdu) })
				c.soundHandler.ProcessPDU(data)
			})
			ch.OnClose(func() {
				if c.soundDVC == ch {
					c.soundDVC = nil
					if c.soundHandler != nil {
						c.soundHandler.Reset()
					}
				}
			})
			return
		}
		if name == "AUDIO_PLAYBACK_LOSSY_DVC" {
			// Lossy codecs are not offered; the server falls back to PCM on
			// AUDIO_PLAYBACK_DVC or the static rdpsnd channel.
			ch.Reject()
			return
		}
		if name == audin.ChannelName {
			h := c.audinHandler.Load()
			if c.opts.AudioInput == nil || h == nil {
				ch.Reject()
				return
			}
			channels := c.dvc
			h.SetSendFn(func(pdu []byte) error {
				if channels == nil {
					return fmt.Errorf("dvc closed")
				}
				return channels.SendData(ch.ID, pdu)
			})
			ch.SetHandler(func(data []byte) {
				h.ProcessPDU(data)
			})
			ch.OnClose(func() {
				h.Reset()
			})
			return
		}
		if fn := c.loadOnDynChannel(); fn != nil {
			fn(name, ch)
			return
		}
		if !handled {
			ch.Reject()
		}
	})
}

// mcsErectDomain sends the MCS Erect Domain Request
func (c *Client) mcsErectDomain() error {
	c.logMcs.LogAttrs(context.Background(), slog.LevelDebug, "MCS Erect Domain Request")
	data := mcs.EncodeErectDomainRequest()
	return c.tpktConn.Write(x224.EncodeDataTPDU(data))
}

// mcsAttachUser sends the MCS Attach User Request and reads the Confirm
func (c *Client) mcsAttachUser() error {
	c.logMcs.LogAttrs(context.Background(), slog.LevelDebug, "MCS Attach User Request")

	data := mcs.EncodeAttachUserRequest()
	if err := c.tpktConn.Write(x224.EncodeDataTPDU(data)); err != nil {
		return fmt.Errorf("%w: failed to send Attach User Request: %v", ErrMCSConnectFailed, err)
	}

	resp, err := c.tpktConn.Read()
	if err != nil {
		return fmt.Errorf("%w: failed to read Attach User Confirm: %v", ErrMCSConnectFailed, err)
	}

	mcsPayload, err := x224.DecodeDataTPDU(resp)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSConnectFailed, err)
	}

	userID, err := mcs.DecodeAttachUserConfirm(c.logMcs, mcsPayload)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSConnectFailed, err)
	}

	c.userChannelID = userID
	c.logMcs.LogAttrs(context.Background(), slog.LevelDebug, "MCS Attach User Confirm", slog.Int("userChannel", int(c.userChannelID)))

	return nil
}

// mcsJoinChannels joins the user channel, I/O channel, and all virtual channels
func (c *Client) mcsJoinChannels() error {
	// Build the list of channels to join
	channels := []uint16{c.userChannelID, c.ioChannelID}
	channels = append(channels, c.channelIDs...)
	if c.messageChannelID != 0 {
		channels = append(channels, c.messageChannelID)
	}

	for _, chID := range channels {
		if err := c.mcsJoinChannel(chID); err != nil {
			return err
		}
	}
	return nil
}

// mcsJoinChannel joins a single MCS channel
func (c *Client) mcsJoinChannel(channelID uint16) error {
	c.logMcs.LogAttrs(context.Background(), slog.LevelDebug, "MCS Channel Join Request", slog.Int("channel", int(channelID)))

	data := mcs.EncodeChannelJoinRequest(c.userChannelID, channelID)
	if err := c.tpktConn.Write(x224.EncodeDataTPDU(data)); err != nil {
		return fmt.Errorf("%w: failed to send Channel Join Request for %d: %v",
			ErrMCSChannelJoinFailed, channelID, err)
	}

	resp, err := c.tpktConn.Read()
	if err != nil {
		return fmt.Errorf("%w: failed to read Channel Join Confirm for %d: %v",
			ErrMCSChannelJoinFailed, channelID, err)
	}

	mcsPayload, err := x224.DecodeDataTPDU(resp)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSChannelJoinFailed, err)
	}

	confirmedID, err := mcs.DecodeChannelJoinConfirm(c.logMcs, mcsPayload)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrMCSChannelJoinFailed, err)
	}

	c.logMcs.LogAttrs(context.Background(), slog.LevelDebug, "MCS Channel Join Confirm", slog.Int("channel", int(confirmedID)))
	return nil
}

// readDataPDU reads a TPKT packet, strips the X.224 Data TPDU header,
// and decodes the MCS Send Data Indication, returning the channel ID and user data.
func (c *Client) readDataPDU() (channelID uint16, userData []byte, err error) {
	resp, err := c.tpktConn.Read()
	if err != nil {
		return 0, nil, fmt.Errorf("reading TPKT: %w", err)
	}

	mcsPayload, err := x224.DecodeDataTPDU(resp)
	if err != nil {
		return 0, nil, fmt.Errorf("decoding X.224 DT: %w", err)
	}

	return mcs.DecodeSendDataIndication(c.logMcs, mcsPayload)
}

// securityExchange handles the Security Exchange phase.
// With TLS (ProtocolSSL or ProtocolHybrid), this is a no-op since the
// TLS layer already provides encryption. With Standard RDP Security
// (ProtocolRDP), it parses the server certificate, RSA-encrypts a client
// random, sends the Security Exchange PDU, and derives session keys.
func (c *Client) securityExchange() error {
	if c.selectedProtocol != x224.ProtocolRDP {
		// Enhanced RDP Security (TLS/NLA): client random is 32 zero bytes
		// for auto-reconnect HMAC calculation (MS-RDPBCGR 5.5).
		c.clientRandom = [32]byte{}
		c.logSec.LogAttrs(context.Background(), slog.LevelInfo, "Security Exchange (no-op with TLS)")
		return nil
	}

	c.logSec.LogAttrs(context.Background(), slog.LevelInfo, "Security Exchange (Standard RDP Security)")

	// Generate 32-byte client random for Security Exchange + auto-reconnect.
	if _, err := rand.Read(c.clientRandom[:]); err != nil {
		return fmt.Errorf("%w: generating client random: %v", ErrSecurityExchangeFailed, err)
	}

	if c.serverSec == nil || len(c.serverSec.RawData) == 0 {
		return fmt.Errorf("%w: no server security data", ErrSecurityExchangeFailed)
	}

	// Parse server certificate and extract RSA public key
	blob, err := sec.DecodeServerSecurityBlob(c.serverSec.RawData)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrSecurityExchangeFailed, err)
	}

	// A connection that fell back to this layer has the server's key as its
	// only identity: it is checked before the client random, and the
	// credentials after it, are sent.
	if err := c.verifyStandardSecurityKey(blob.Certificate.PublicKey); err != nil {
		return err
	}

	// RSA encrypt the client random with the server's public key
	encryptedRandom := sec.RSAEncrypt(c.clientRandom[:], &blob.Certificate.PublicKey)

	// Build and send Security Exchange PDU
	exchangeData := sec.EncodeSecurityExchange(encryptedRandom)
	mcsData := mcs.EncodeSendDataRequest(c.userChannelID, c.ioChannelID, exchangeData)
	if err := c.tpktConn.Write(x224.EncodeDataTPDU(mcsData)); err != nil {
		return fmt.Errorf("%w: sending security exchange: %v", ErrSecurityExchangeFailed, err)
	}

	// Derive session keys
	crypto, err := sec.NewRDPCrypto(c.clientRandom[:], blob.ServerRandom, c.serverSec.EncryptionMethod, c.logSec)
	if err != nil {
		return fmt.Errorf("%w: deriving keys: %v", ErrSecurityExchangeFailed, err)
	}
	c.crypto = crypto

	c.logSec.LogAttrs(context.Background(), slog.LevelInfo, "Security Exchange complete", slog.Int("method", int(c.serverSec.EncryptionMethod)))
	return nil
}

// sendClientInfo sends the Client Info PDU.
// With Standard RDP Security, the info PDU is encrypted.
// With TLS, the PDU is sent over the encrypted transport.
func (c *Client) sendClientInfo() error {
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "sending Client Info PDU")

	var perfFlags uint32
	if !c.opts.Wallpaper {
		perfFlags |= sec.PerfDisableWallpaper
	}
	if !c.opts.FullWindowDrag {
		perfFlags |= sec.PerfDisableFullWindowDrag
	}
	if !c.opts.MenuAnimations {
		perfFlags |= sec.PerfDisableMenuAnimations
	}
	if !c.opts.Theming {
		perfFlags |= sec.PerfDisableTheming
	}
	if !c.opts.CursorShadow {
		perfFlags |= sec.PerfDisableCursorShadow
	}
	if !c.opts.CursorSettings {
		perfFlags |= sec.PerfDisableCursorSettings
	}
	if c.opts.FontSmoothing {
		perfFlags |= sec.PerfEnableFontSmoothing
	}
	if c.opts.DesktopComposition {
		perfFlags |= sec.PerfEnableDesktopComposit
	}
	if c.opts.Sound == nil {
		perfFlags |= sec.PerfDisablePlaybackSounds
	}

	domain, username, password, err := c.credentials()
	if err != nil {
		return err
	}
	// The computer's time zone, which a server that redirects it
	// shows the session's clock by (upstream said UTC).
	zone := time.Local
	if c.opts.TimeZone != nil {
		if loc := c.opts.TimeZone(); loc != nil {
			zone = loc
		}
	}
	timeZone := sec.EncodeTimeZone(zone, time.Now())
	info := &sec.ClientInfo{
		Domain:              domain,
		Username:            username,
		Password:            password,
		PerfFlags:           perfFlags,
		AlternateShell:      c.opts.AlternateShell,
		AudioInput:          c.opts.AudioInput != nil,
		RemoteAudio:         false,
		NoAudioPlayback:     c.opts.Sound == nil,
		AutoReconnectCookie: c.arcCookie,
		TimeZone:            timeZone[:],
	}
	info.CredSSPAuthenticated = c.selectedProtocol == x224.ProtocolHybrid
	infoData := sec.EncodeClientInfo(info)

	var payload []byte
	if c.crypto != nil {
		// Standard RDP Security: encrypt and prepend security header
		payload = c.crypto.Encrypt(infoData, sec.InfoPkt|sec.Encrypt)
	} else {
		// TLS mode: prepend basic security header (SEC_INFO_PKT, no encryption)
		payload = make([]byte, 4+len(infoData))
		binary.LittleEndian.PutUint16(payload[0:2], sec.InfoPkt)
		binary.LittleEndian.PutUint16(payload[2:4], 0)
		copy(payload[4:], infoData)
	}

	mcsData := mcs.EncodeSendDataRequest(c.userChannelID, c.ioChannelID, payload)
	if err := c.tpktConn.Write(x224.EncodeDataTPDU(mcsData)); err != nil {
		return fmt.Errorf("sending client info: %w", err)
	}

	c.log.LogAttrs(context.Background(), slog.LevelInfo, "Client Info PDU sent")
	return nil
}

// readDecryptedPDU reads an MCS Send Data Indication and, if Standard RDP
// Security is active, strips the security header and decrypts the payload.
func (c *Client) readDecryptedPDU() (channelID uint16, payload []byte, err error) {
	// Loop to handle fast-path packets that arrive interleaved with slow-path.
	// Fast-path updates are dispatched inline; the loop continues until a
	// slow-path PDU arrives (MS-RDPBCGR 3.2.5.1).
	for {
		pktType, actionByte, data, err := c.tpktConn.ReadPacket()
		if err != nil {
			return 0, nil, fmt.Errorf("reading packet: %w", err)
		}

		if pktType == tpkt.PacketFastPath {
			// Dispatch fast-path update inline (same as receiveLoop)
			c.handleFastPathPDU(actionByte, data)
			continue
		}

		// Slow-path TPKT packet
		mcsPayload, err := x224.DecodeDataTPDU(data)
		if err != nil {
			return 0, nil, fmt.Errorf("decoding X.224 DT: %w", err)
		}

		// Check for MCS Disconnect Provider Ultimatum before assuming SDI.
		if mcs.PDUType(mcsPayload) == mcs.DomainMCSPDUDisconnectProviderUltimatum {
			reason, _ := mcs.DecodeDisconnectProviderUltimatum(c.logMcs, mcsPayload)
			return 0, nil, fmt.Errorf("%w: MCS Disconnect Provider Ultimatum (reason=%d)", ErrDisconnected, reason)
		}

		channelID, userData, err := mcs.DecodeSendDataIndication(c.logMcs, mcsPayload)
		if err != nil {
			return 0, nil, fmt.Errorf("decoding MCS SDI: %w", err)
		}
		if channelID == c.messageChannelID && c.messageChannelID != 0 {
			if err := c.handleMessageChannel(userData); err != nil {
				return 0, nil, err
			}
			continue
		}

		// Decrypt (centralized, matching receiveLoop)
		userData = c.receiveSlowPath(userData)
		if userData == nil {
			return 0, nil, fmt.Errorf("decryption failed")
		}
		if err := c.autodetect.received(len(userData)); err != nil {
			return 0, nil, err
		}

		return channelID, userData, nil
	}
}

// readLicensingPDU reads an MCS Send Data Indication, validates the channel
// and SEC_LICENSE_PKT flag, and returns the licensing preamble and body data.
func (c *Client) readLicensingPDU() (lic.Preamble, []byte, error) {
	earlySessionInfo := 0
	for {
		channelID, userData, err := c.readLicensingDataPDU()
		if err != nil {
			return lic.Preamble{}, nil, fmt.Errorf("%w: %v", ErrLicensingFailed, err)
		}

		if channelID != c.ioChannelID {
			return lic.Preamble{}, nil, fmt.Errorf("%w: licensing PDU on unexpected channel %d (expected %d)",
				ErrLicensingFailed, channelID, c.ioChannelID)
		}

		// A redirection may end any phase of the connection sequence
		// (MS-RDPBCGR 1.3.2): Connect follows it.
		var ri *pdu.RedirectInfo
		var redirectErr error
		if c.crypto != nil {
			// Under Standard RDP Security, every slow-path PDU starts with a
			// Basic Security Header; a Server Redirection PDU is marked by
			// SEC_REDIRECTION_PKT and is encrypted (MS-RDPBCGR 2.2.13.2.1).
			if hasRedirectionSecurityHeader(userData) {
				plain, decErr := c.crypto.Decrypt(userData[4:])
				if decErr != nil {
					return lic.Preamble{}, nil, fmt.Errorf("%w: decrypting server redirection: %v", ErrLicensingFailed, decErr)
				}
				ri, redirectErr = pdu.DecodeRedirectPDU(plain, false)
			}
		} else if isShareRedirectionPDU(userData) {
			// Under Enhanced Security (TLS/CredSSP/RDSTLS), an Enhanced
			// Security Server Redirection PDU starts with a Share Control
			// Header (MS-RDPBCGR 2.2.13.3.1), not a Basic Security Header.
			// Check this before SEC_REDIRECTION_PKT so a redirection PDU whose
			// TotalLength has bit 0x0400 set is not misclassified, and validate
			// the Share Control Header so a SEC_LICENSE_PKT with non-zero
			// FlagsHi (e.g. Windows Server 2019) is not mistaken for a redirect.
			ri, redirectErr = parseShareRedirection(binary.LittleEndian.Uint16(userData[2:4]), userData[6:])
		} else if hasRedirectionSecurityHeader(userData) {
			ri, redirectErr = pdu.DecodeRedirectPDU(userData[4:], false)
		}
		if redirectErr != nil {
			return lic.Preamble{}, nil, fmt.Errorf("%w: parsing server redirection: %v", ErrLicensingFailed, redirectErr)
		}
		if ri != nil {
			if err := c.redirectionToFollow(ri); err != nil {
				return lic.Preamble{}, nil, err
			}
			continue
		}

		hdr, licData, err := sec.DecodeBasicSecurityHeader(userData)
		if err != nil {
			return lic.Preamble{}, nil, fmt.Errorf("%w: %v", ErrLicensingFailed, err)
		}

		if hdr.Flags&sec.LicensePkt == 0 {
			// Some Standard RDP peers send Save Session Info before licensing.
			// Consume only that notification and still require the license PDU.
			if hdr.Flags == sec.Encrypt && c.crypto != nil {
				if earlySessionInfo >= 8 {
					return lic.Preamble{}, nil, fmt.Errorf("%w: too many early session notifications", ErrLicensingFailed)
				}
				if err := c.processEarlyLicensingSessionInfo(licData); err != nil {
					return lic.Preamble{}, nil, fmt.Errorf("%w: expected SEC_LICENSE_PKT flag, got 0x%04X (%v)", ErrLicensingFailed, hdr.Flags, err)
				}
				earlySessionInfo++
				continue
			}
			return lic.Preamble{}, nil, fmt.Errorf("%w: expected SEC_LICENSE_PKT flag, got 0x%04X",
				ErrLicensingFailed, hdr.Flags)
		}

		if hdr.Flags&sec.Encrypt != 0 && c.crypto != nil {
			licData, err = c.crypto.Decrypt(licData)
			if err != nil {
				return lic.Preamble{}, nil, fmt.Errorf("%w: decrypting licensing PDU: %v", ErrLicensingFailed, err)
			}
		}

		preamble, body, err := lic.DecodePreamble(c.logLic, licData)
		if err != nil {
			return lic.Preamble{}, nil, fmt.Errorf("%w: %v", ErrLicensingFailed, err)
		}

		return preamble, body, nil
	}
}

func (c *Client) processEarlyLicensingSessionInfo(encrypted []byte) error {
	data, err := c.crypto.Decrypt(encrypted)
	if err != nil {
		return errors.New("invalid encrypted message")
	}
	share, body, err := pdu.DecodeShareControlHeader(c.logPdu, data)
	if err != nil || int(share.TotalLength) != len(data) {
		return errors.New("invalid share header")
	}
	if share.PDUType != pdu.TypeData {
		return fmt.Errorf("share type 0x%02X", share.PDUType)
	}
	header, payload, err := pdu.DecodeShareDataHeader(c.logPdu, body)
	if err != nil {
		return errors.New("invalid data header")
	}
	if header.PDUType2 != pdu.PDUType2SaveSessionInfo {
		return fmt.Errorf("data type 0x%02X", header.PDUType2)
	}
	if header.CompressedType&mppc.FlagCompressed != 0 || len(payload) < 4 || binary.LittleEndian.Uint32(payload) > 3 {
		return errors.New("unsupported or truncated session info")
	}
	c.handleSaveSessionInfo(payload)
	return nil
}

// isShareRedirectionPDU reports whether userData begins with a Share Control
// Header for a Server Redirection PDU (MS-RDPBCGR 2.2.13.3.1). Checking both
// TotalLength and the exact versioned PDUType (0x0015 / 0x001A) avoids
// misclassifying a SEC_LICENSE_PKT whose reserved FlagsHi field contains
// non-zero bytes (as observed on Windows Server 2019).
func isShareRedirectionPDU(userData []byte) bool {
	if len(userData) < 6 {
		return false
	}
	totalLen := int(binary.LittleEndian.Uint16(userData[0:2]))
	pduType := binary.LittleEndian.Uint16(userData[2:4])
	if pduType != pdu.TypeRedirect && pduType != pdu.TypeEnhancedRedirect {
		return false
	}
	return totalLen == len(userData)
}

// sendLicensingPDU wraps licensing data with a SEC_LICENSE_PKT header and
// sends it via MCS Send Data Request.
func (c *Client) sendLicensingPDU(data []byte) error {
	secHdr := sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{
		Flags: sec.LicensePkt,
	})
	payload := make([]byte, len(secHdr)+len(data))
	copy(payload, secHdr)
	copy(payload[len(secHdr):], data)

	mcsData := mcs.EncodeSendDataRequest(c.userChannelID, c.ioChannelID, payload)
	return c.tpktConn.Write(x224.EncodeDataTPDU(mcsData))
}

// handleLicensing reads and processes the server licensing exchange.
// With TLS connections, the server typically sends a STATUS_VALID_CLIENT
// error alert, indicating no license is required. When a LICENSE_REQUEST
// is received, the full MS-RDPELE handshake is performed.
func (c *Client) handleLicensing() error {
	c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "waiting for licensing PDU")

	// Step 1: Read first PDU
	preamble, body, err := c.readLicensingPDU()
	if err != nil {
		return err
	}

	// Fast path: STATUS_VALID_CLIENT (common TLS case)
	if preamble.MsgType == lic.ErrorAlert {
		ea, err := lic.DecodeErrorAlert(body)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrLicensingFailed, err)
		}
		if ea.ErrorCode == lic.StatusValidClient {
			c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "licensing: STATUS_VALID_CLIENT (no license required)")
			return nil
		}
		return fmt.Errorf("%w: server error alert: code=0x%08X transition=0x%08X",
			ErrLicensingFailed, ea.ErrorCode, ea.StateTransition)
	}

	if preamble.MsgType != lic.LicenseRequest {
		return fmt.Errorf("%w: unexpected licensing message type 0x%02X",
			ErrLicensingFailed, preamble.MsgType)
	}

	// Step 2: Parse LICENSE_REQUEST
	c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "received LICENSE_REQUEST, starting handshake")
	lr, err := lic.DecodeLicenseRequest(body)
	if err != nil {
		c.logLic.LogAttrs(context.Background(), slog.LevelError, "failed to parse license request", slog.String("error", err.Error()), slog.Int("bodyLen", len(body)))
		return fmt.Errorf("%w: parsing license request: %v", ErrLicensingFailed, err)
	}
	c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "parsed LICENSE_REQUEST",
		slog.Int("serverCertLen", len(lr.ServerCert)),
		slog.Int("scopeCount", len(lr.ScopeList)))

	// Extract server RSA public key from the certificate blob
	serverCert, err := sec.DecodeServerCertificate(lr.ServerCert)
	if err != nil {
		c.logLic.LogAttrs(context.Background(), slog.LevelError, "failed to decode license server cert", slog.String("error", err.Error()), slog.Int("certLen", len(lr.ServerCert)))
		return fmt.Errorf("%w: decoding license server cert: %v", ErrLicensingFailed, err)
	}

	// Step 3: Generate client random and pre-master secret
	clientRandom := make([]byte, 32)
	if _, err := rand.Read(clientRandom); err != nil {
		return fmt.Errorf("%w: generating client random: %v", ErrLicensingFailed, err)
	}
	preMasterSecret := make([]byte, 48)
	if _, err := rand.Read(preMasterSecret); err != nil {
		return fmt.Errorf("%w: generating pre-master secret: %v", ErrLicensingFailed, err)
	}

	// Step 4: Derive licensing keys
	licCrypto := lic.DeriveLicenseKeys(preMasterSecret, clientRandom, lr.ServerRandom)

	// Step 5: RSA-encrypt pre-master secret
	encryptedPreMaster := sec.RSAEncrypt(preMasterSecret, &serverCert.PublicKey)

	// Step 6: Build & send NEW_LICENSE_REQUEST
	hostname := c.opts.Host
	if len(hostname) > 15 {
		hostname = hostname[:15]
	}
	newLicReq := lic.EncodeNewLicenseRequest(clientRandom, encryptedPreMaster, c.opts.Username, hostname)
	if err := c.sendLicensingPDU(newLicReq); err != nil {
		return fmt.Errorf("%w: sending new license request: %v", ErrLicensingFailed, err)
	}
	c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "sent NEW_LICENSE_REQUEST")

	// Step 7: Read PLATFORM_CHALLENGE
	preamble, body, err = c.readLicensingPDU()
	if err != nil {
		return err
	}

	// Handle error alert at this stage
	if preamble.MsgType == lic.ErrorAlert {
		ea, err := lic.DecodeErrorAlert(body)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrLicensingFailed, err)
		}
		if ea.ErrorCode == lic.StatusValidClient {
			c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "licensing: STATUS_VALID_CLIENT after new license request")
			return nil
		}
		return fmt.Errorf("%w: server error alert after new license request: code=0x%08X",
			ErrLicensingFailed, ea.ErrorCode)
	}

	if preamble.MsgType != lic.PlatformChallenge {
		return fmt.Errorf("%w: expected PLATFORM_CHALLENGE, got 0x%02X",
			ErrLicensingFailed, preamble.MsgType)
	}

	pc, err := lic.DecodePlatformChallenge(body)
	if err != nil {
		return fmt.Errorf("%w: parsing platform challenge: %v", ErrLicensingFailed, err)
	}

	// Decrypt the challenge
	decryptedChallenge := licCrypto.Decrypt(pc.EncryptedChallenge.Data)

	// Verify MAC (warn on mismatch, don't fail — some servers produce non-conforming MACs)
	expectedMAC := licCrypto.MAC(decryptedChallenge)
	macMatch := true
	for i := 0; i < 16 && i < len(pc.MACData) && i < len(expectedMAC); i++ {
		if pc.MACData[i] != expectedMAC[i] {
			macMatch = false
			break
		}
	}
	if !macMatch {
		c.logLic.LogAttrs(context.Background(), slog.LevelWarn, "platform challenge MAC mismatch (continuing)")
	}

	// Step 8: Build challenge response
	// HWID: PlatformId(u32) + Data1(u32) + Data2(u32) + Data3(u32) + Data4(u32) = 20 bytes
	var hwid [20]byte
	binary.LittleEndian.PutUint32(hwid[0:4], lic.ClientPlatformID)
	// Data1-4 are zero (anonymous client)

	// MAC is computed over (decryptedChallenge + HWID)
	macInput := make([]byte, len(decryptedChallenge)+20)
	copy(macInput, decryptedChallenge)
	copy(macInput[len(decryptedChallenge):], hwid[:])
	responseMAC := licCrypto.MAC(macInput)

	// Encrypt challenge response and HWID
	encryptedResponse := licCrypto.Encrypt(decryptedChallenge)
	encryptedHWID := licCrypto.Encrypt(hwid[:])

	// Step 9: Send PLATFORM_CHALLENGE_RESPONSE
	challengeResp := lic.EncodePlatformChallengeResponse(encryptedResponse, encryptedHWID, responseMAC)
	if err := c.sendLicensingPDU(challengeResp); err != nil {
		return fmt.Errorf("%w: sending platform challenge response: %v", ErrLicensingFailed, err)
	}
	c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "sent PLATFORM_CHALLENGE_RESPONSE")

	// Step 10: Read final PDU
	preamble, body, err = c.readLicensingPDU()
	if err != nil {
		return err
	}

	switch preamble.MsgType {
	case lic.NewLicense, lic.UpgradeLicense:
		c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "licensing complete",
			util.Hex2("msgType", preamble.MsgType))
		return nil
	case lic.ErrorAlert:
		ea, err := lic.DecodeErrorAlert(body)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrLicensingFailed, err)
		}
		if ea.ErrorCode == lic.StatusValidClient {
			c.logLic.LogAttrs(context.Background(), slog.LevelDebug, "licensing: STATUS_VALID_CLIENT")
			return nil
		}
		return fmt.Errorf("%w: licensing failed: error code=0x%08X transition=0x%08X",
			ErrLicensingFailed, ea.ErrorCode, ea.StateTransition)
	default:
		return fmt.Errorf("%w: unexpected final licensing message type 0x%02X",
			ErrLicensingFailed, preamble.MsgType)
	}
}

// handleCapabilitiesExchange reads the server's Demand Active PDU and
// responds with a Confirm Active PDU containing our capability sets.
// With TLS, the MCS user data starts directly with the Share Control Header.
// With Standard RDP Security, the security header is stripped and data decrypted
// by readDecryptedPDU.
func (c *Client) handleCapabilitiesExchange() error {
	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "waiting for Demand Active PDU")

	da, err := c.readDemandActive()
	if err != nil {
		return err
	}

	c.shareID.Store(da.ShareID)
	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "Demand Active", util.Hex8("shareID", da.ShareID), slog.Int("serverCaps", int(da.NumberCapabilities)))

	// Parse server capabilities and build a bitfield for conditional cap echo.
	c.serverCaps = 0
	c.serverInputFlags.Store(0)
	c.refreshRectUnsupported.Store(false)
	c.suppressOutputUnsupported.Store(false)
	if serverCaps, err := caps.DecodeCapabilitySets(c.logPdu, da.CapabilitySets, da.NumberCapabilities); err == nil {
		for _, sc := range serverCaps {
			if sc.Type < 32 {
				c.serverCaps |= 1 << sc.Type
			}
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "server capability", util.Hex4("type", sc.Type), slog.Int("payloadLen", len(sc.Payload)))
			switch sc.Type {
			case caps.TypeGeneral:
				if len(sc.Payload) >= 20 {
					c.refreshRectUnsupported.Store(sc.Payload[18] == 0)
					c.suppressOutputUnsupported.Store(sc.Payload[19] == 0)
					c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "server refresh/suppress support",
						slog.Bool("refreshRect", sc.Payload[18] != 0), slog.Bool("suppressOutput", sc.Payload[19] != 0))
				}
			case caps.TypeInput:
				if len(sc.Payload) >= 2 {
					c.serverInputFlags.Store(uint32(binary.LittleEndian.Uint16(sc.Payload)))
				}
			case caps.TypeBitmap:
				// MS-RDPBCGR 2.2.7.1.2: preferredBitsPerPixel at offset 0
				if len(sc.Payload) >= 2 {
					bpp := int(binary.LittleEndian.Uint16(sc.Payload[0:2]))
					if bpp == 8 || bpp == 15 || bpp == 16 || bpp == 24 || bpp == 32 {
						c.serverBpp = bpp
					}
					c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "server bitmap depth", slog.Int("bpp", bpp))
				}
			case caps.TypeSurfaceCommands:
				if len(sc.Payload) >= 4 {
					flags := binary.LittleEndian.Uint32(sc.Payload[0:4])
					c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "surface command flags", util.Hex8("cmdFlags", flags))
				}
			case caps.TypeBitmapCodecs:
				if len(sc.Payload) >= 1 {
					count := sc.Payload[0]
					c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "bitmap codecs", slog.Int("count", int(count)))
					p := 1
					for i := byte(0); i < count && p+19 <= len(sc.Payload); i++ {
						guid := sc.Payload[p : p+16]
						codecID := sc.Payload[p+16]
						propLen := int(binary.LittleEndian.Uint16(sc.Payload[p+17 : p+19]))
						c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "bitmap codec", slog.Int("index", int(i)), util.Bytes("guid", guid), slog.Int("codecID", int(codecID)), slog.Int("propLen", propLen))
						p += 19 + propLen
					}
				}
			}
		}
	}

	return c.sendConfirmActive()
}

// readDemandActive reads server PDUs until the Demand Active arrives.
//
// The Demand Active is not always the first PDU of the capabilities exchange.
// A server may re-run the connection sequence with a Deactivate All first
// (GNOME Remote Desktop does this: MS-RDPBCGR 1.3.1.3), and the logon result or
// a server-side error can arrive at any point (Save Session Info and Set Error
// Info are out-of-sequence PDUs: MS-RDPBCGR 1.3.2 and 3.2.5.2). Reading past
// those is what reference clients do; failing on them reports a protocol error
// in place of the server's real answer and rejects servers that work with
// other clients.
func (c *Client) readDemandActive() (*pdu.DemandActive, error) {
	for {
		channelID, userData, err := c.readDecryptedPDU()
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCapabilitiesFailed, err)
		}
		da, err := c.capabilitiesPDU(channelID, userData)
		if err != nil {
			return nil, err
		}
		if da != nil {
			return da, nil
		}
	}
}

// capabilitiesPDU decodes one PDU read while waiting for the Demand Active.
// It returns the Demand Active when that PDU arrived and (nil, nil) for a PDU
// that the connection sequence allows before it.
func (c *Client) capabilitiesPDU(channelID uint16, userData []byte) (*pdu.DemandActive, error) {
	if channelID != c.ioChannelID {
		return nil, fmt.Errorf("%w: demand active on unexpected channel %d (expected %d)",
			ErrCapabilitiesFailed, channelID, c.ioChannelID)
	}

	hdr, rest, err := pdu.DecodeShareControlHeader(c.logPdu, userData)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCapabilitiesFailed, err)
	}

	// Match on the low 4 bits: the version nibble is not part of the type.
	switch hdr.PDUType & 0x000F {
	case pdu.TypeDemandActive & 0x000F:
		da, err := pdu.DecodeDemandActive(c.logPdu, rest)
		if err != nil {
			return nil, fmt.Errorf("%w: %v", ErrCapabilitiesFailed, err)
		}
		return da, nil

	case pdu.TypeDeactivateAll & 0x000F:
		// The server starts a deactivation-reactivation sequence. Until the
		// client has activated a share there is nothing to deactivate, so the
		// new Demand Active that follows is the one to answer.
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "Deactivate All before the Demand Active; skipping")
		return nil, nil

	case pdu.TypeData & 0x000F:
		return nil, c.handleOutOfSequenceData(rest)

	case pdu.TypeRedirect & 0x000F:
		return nil, c.outOfSequenceRedirect(rest, false)
	case pdu.TypeEnhancedRedirect & 0x000F:
		return nil, c.outOfSequenceRedirect(rest, true)
	}

	return nil, fmt.Errorf("%w: expected Demand Active (0x%04X), got 0x%04X",
		ErrCapabilitiesFailed, pdu.TypeDemandActive, hdr.PDUType)
}

// handleOutOfSequenceData handles a Share Data PDU that arrived before the
// Demand Active. Save Session Info and Set Error Info are legal at any point in
// the connection sequence; any other data PDU before activation is not, and
// hiding it would turn a server-side failure into a successful connection.
func (c *Client) handleOutOfSequenceData(data []byte) error {
	sdHdr, payload, err := pdu.DecodeShareDataHeader(c.logPdu, data)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCapabilitiesFailed, err)
	}

	if sdHdr.CompressedType&mppc.FlagCompressed != 0 {
		if compType := sdHdr.CompressedType & 0x0F; compType <= mppc.TypeRDP5 {
			if decompressed, derr := c.mppcDecomp.Decompress(payload, sdHdr.CompressedType); derr == nil {
				payload = decompressed
			}
		}
	}

	switch sdHdr.PDUType2 {
	case pdu.PDUType2SaveSessionInfo:
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "Save Session Info before the Demand Active")
		c.handleSaveSessionInfo(payload)
		return nil

	case pdu.PDUType2SetErrorInfo:
		var code uint32
		if len(payload) >= 4 {
			code = binary.LittleEndian.Uint32(payload[0:4])
		}
		if code != 0 {
			return fmt.Errorf("%w: the server reported error 0x%08X (%s)",
				ErrCapabilitiesFailed, code, pdu.ErrorInfoName(code))
		}
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "Set Error Info before the Demand Active", util.Hex8("code", code))
		return nil

	case pdu.PDUType2Control:
		// Server-to-client control (for example a refused shutdown) carries
		// no state the capabilities exchange depends on.
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "Control PDU before the Demand Active")
		return nil
	}

	return fmt.Errorf("%w: data PDU 0x%02X before the Demand Active",
		ErrCapabilitiesFailed, sdHdr.PDUType2)
}

// parseShareRedirection decodes the Server Redirection Packet of a share PDU
// when rest is one; enhanced says which of the two variants the type names.
func parseShareRedirection(pduType uint16, rest []byte) (*pdu.RedirectInfo, error) {
	switch pduType & 0x000F {
	case pdu.TypeRedirect & 0x000F:
		return pdu.DecodeRedirectPDU(rest, false)
	case pdu.TypeEnhancedRedirect & 0x000F:
		return pdu.DecodeRedirectPDU(rest, true)
	}
	return nil, nil
}

// redirectionToFollow keeps a Server Redirect PDU as the error that makes the
// connection follow it, or nil when the PDU only tells where the session
// lives (LB_NOREDIRECT).
func (c *Client) redirectionToFollow(ri *pdu.RedirectInfo) error {
	if ri.Flags&pdu.LBNoRedirect != 0 {
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "redirect PDU with LB_NOREDIRECT; ignoring")
		return nil
	}
	c.logRedirection(ri)
	return &RedirectError{Info: ri}
}

// outOfSequenceRedirect reads a redirection that arrived before the Demand
// Active so the caller follows it rather than report a protocol error.
func (c *Client) outOfSequenceRedirect(data []byte, enhanced bool) error {
	pduType := pdu.TypeRedirect
	if enhanced {
		pduType = pdu.TypeEnhancedRedirect
	}
	ri, err := parseShareRedirection(pduType, data)
	if err != nil {
		return fmt.Errorf("%w: parsing server redirection: %v", ErrCapabilitiesFailed, err)
	}
	return c.redirectionToFollow(ri)
}

// sendConfirmActive builds and sends the Confirm Active PDU with our capability sets.
// Called during initial connection (single-threaded) and reactivation (from receiveLoop).
func (c *Client) sendConfirmActive() error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	const soundBeeps = false
	capsData, capsCount := caps.BuildConfirmCapabilities(
		c.opts.Width, c.opts.Height, c.opts.Depth, c.opts.GFX, c.serverCaps, soundBeeps)

	ca := &pdu.ConfirmActive{
		ShareID:            c.shareID.Load(),
		SourceDescriptor:   []byte("MSTSC\x00"),
		NumberCapabilities: capsCount,
		CapabilitySets:     capsData,
	}

	pduData := pdu.EncodeConfirmActive(ca, c.userChannelID)

	// Encrypt if using Standard RDP Security
	if c.crypto != nil {
		pduData = c.crypto.Encrypt(pduData, sec.Encrypt)
	}

	// Wrap: MCS Send Data Request → X.224 DT → TPKT
	mcsData := mcs.EncodeSendDataRequest(c.userChannelID, c.ioChannelID, pduData)
	if err := c.tpktConn.Write(x224.EncodeDataTPDU(mcsData)); err != nil {
		return fmt.Errorf("%w: failed to send Confirm Active: %v", ErrCapabilitiesFailed, err)
	}

	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "sent Confirm Active", slog.Int("capabilitySets", int(capsCount)))
	return nil
}

// sendDataPDU wraps a Share Data PDU in MCS Send Data Request → X.224 DT → TPKT
// and writes it using a single reusable buffer (zero allocations in steady state).
// If Standard RDP Security is active, the payload is encrypted in-place.
//
// Buffer layout (TLS mode):
//
//	[TPKT(4)] [X.224 DT(3)] [MCS SDR(7-8)] [ShareControl(6) + ShareData(12)] [payload]
//
// Buffer layout (Standard RDP Security):
//
//	[TPKT(4)] [X.224 DT(3)] [MCS SDR(7-8)] [SecHdr(4) + MAC(8)] [ShareControl(6) + ShareData(12)] [payload]
func (c *Client) sendDataPDU(pduType2 uint8, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	payloadLen := len(payload)
	shareDataLen := 18 + payloadLen // Share Control (6) + Share Data (12) + payload

	// Compute MCS user data length (what MCS encapsulates)
	var mcsUserDataLen int
	var secHdrSize int
	if c.crypto != nil {
		secHdrSize = 12 // sec header (4) + MAC (8)
		mcsUserDataLen = secHdrSize + shareDataLen
	} else {
		mcsUserDataLen = shareDataLen
	}

	// MCS PER length encoding size
	mcsLenSize := 1
	if mcsUserDataLen >= 0x80 {
		mcsLenSize = 2
	}
	mcsHdrSize := 6 + mcsLenSize // type(1) + initiator(2) + channel(2) + priority(1) + length

	totalLen := 4 + 3 + mcsHdrSize + mcsUserDataLen // TPKT + X.224 + MCS + data

	// Grow sendBuf if needed
	if cap(c.sendBuf) < totalLen {
		c.sendBuf = make([]byte, totalLen)
	}
	buf := c.sendBuf[:totalLen]

	// TPKT header (4 bytes)
	buf[0] = tpkt.Version
	buf[1] = 0
	binary.BigEndian.PutUint16(buf[2:4], uint16(totalLen))

	// X.224 Data TPDU header (3 bytes)
	buf[4] = 0x02 // LI
	buf[5] = 0xF0 // DT TPDU
	buf[6] = 0x80 // EOT

	// MCS Send Data Request header
	off := 7
	buf[off] = mcs.DomainMCSPDUSendDataRequest
	binary.BigEndian.PutUint16(buf[off+1:off+3], c.userChannelID-1001)
	binary.BigEndian.PutUint16(buf[off+3:off+5], c.ioChannelID)
	buf[off+5] = 0x70 // dataPriority=high, segmentation=begin|end
	off += 6
	if mcsUserDataLen < 0x80 {
		buf[off] = byte(mcsUserDataLen)
		off++
	} else {
		buf[off] = byte(0x80 | (mcsUserDataLen >> 8))
		buf[off+1] = byte(mcsUserDataLen & 0xFF)
		off += 2
	}

	if c.crypto != nil {
		// Security header + MAC placeholder at off, filled by EncryptInPlace
		secStart := off
		off += secHdrSize

		// Share Control Header (6 bytes)
		binary.LittleEndian.PutUint16(buf[off:off+2], uint16(shareDataLen))
		binary.LittleEndian.PutUint16(buf[off+2:off+4], pdu.TypeData)
		binary.LittleEndian.PutUint16(buf[off+4:off+6], c.userChannelID)

		// Share Data Header (12 bytes)
		binary.LittleEndian.PutUint32(buf[off+6:off+10], c.shareID.Load())
		buf[off+10] = 0             // pad1
		buf[off+11] = pdu.StreamLow // streamID
		binary.LittleEndian.PutUint16(buf[off+12:off+14], uint16(payloadLen))
		buf[off+14] = pduType2                               // pduType2
		buf[off+15] = 0                                      // compressedType
		binary.LittleEndian.PutUint16(buf[off+16:off+18], 0) // compressedLength
		off += 18

		// Copy payload
		copy(buf[off:], payload)

		// Encrypt in-place: buf[secStart:] = secHeader(4) + MAC(8) + plaintext
		c.crypto.EncryptInPlace(buf[secStart:secStart+secHdrSize+shareDataLen], sec.Encrypt)
	} else {
		// Share Control Header (6 bytes)
		binary.LittleEndian.PutUint16(buf[off:off+2], uint16(shareDataLen))
		binary.LittleEndian.PutUint16(buf[off+2:off+4], pdu.TypeData)
		binary.LittleEndian.PutUint16(buf[off+4:off+6], c.userChannelID)

		// Share Data Header (12 bytes)
		binary.LittleEndian.PutUint32(buf[off+6:off+10], c.shareID.Load())
		buf[off+10] = 0             // pad1
		buf[off+11] = pdu.StreamLow // streamID
		binary.LittleEndian.PutUint16(buf[off+12:off+14], uint16(payloadLen))
		buf[off+14] = pduType2                               // pduType2
		buf[off+15] = 0                                      // compressedType
		binary.LittleEndian.PutUint16(buf[off+16:off+18], 0) // compressedLength
		off += 18

		// Copy payload
		copy(buf[off:], payload)
	}

	return c.tpktConn.WriteDirect(buf)
}

// handleFinalization performs the RDP connection finalization sequence.
// Matches MS-RDPBCGR 1.3.1.1 and what mstsc and FreeRDP do:
//  1. Send Synchronize, Control Cooperate, Control Request Control and Font List
//     back to back, without waiting for the server in between
//  2. Read the server's Synchronize, Control Cooperate, Control Granted and Font Map
//  3. Send Input Synchronize
//
// The client must not hold the Font List back until the server has answered:
// acceptors such as IronRDP answer nothing before they have the Font List and
// would wait on each other until the server drops the connection.
func (c *Client) handleFinalization() error {
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "connection finalization")

	if err := c.sendDataPDU(pdu.PDUType2Synchronize, pdu.EncodeSynchronize(c.userChannelID)); err != nil {
		return fmt.Errorf("%w: sending synchronize: %v", ErrFinalizationFailed, err)
	}
	if err := c.sendDataPDU(pdu.PDUType2Control, pdu.EncodeControl(pdu.ControlCooperate)); err != nil {
		return fmt.Errorf("%w: sending control cooperate: %v", ErrFinalizationFailed, err)
	}
	if err := c.sendDataPDU(pdu.PDUType2Control, pdu.EncodeControl(pdu.ControlRequestControl)); err != nil {
		return fmt.Errorf("%w: sending control request: %v", ErrFinalizationFailed, err)
	}
	if err := c.sendDataPDU(pdu.PDUType2FontList, pdu.EncodeFontList()); err != nil {
		return fmt.Errorf("%w: sending font list: %v", ErrFinalizationFailed, err)
	}

	c.log.LogAttrs(context.Background(), slog.LevelDebug, "sent 4 finalization PDUs, reading server responses")

	for i := 0; i < 16; i++ {
		channelID, userData, err := c.readDecryptedPDU()
		if err != nil {
			return fmt.Errorf("%w: reading server finalization PDU: %v", ErrFinalizationFailed, err)
		}

		if channelID != c.ioChannelID {
			c.handleVirtualChannelData(channelID, userData)
			continue
		}

		header, scRest, err := pdu.DecodeShareControlHeader(c.logPdu, userData)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrFinalizationFailed, err)
		}
		// A redirection may end any phase of the connection sequence
		// (MS-RDPBCGR 1.3.2): Connect follows it.
		if ri, err := parseShareRedirection(header.PDUType, scRest); ri != nil || err != nil {
			if err != nil {
				return fmt.Errorf("%w: parsing server redirection: %v", ErrFinalizationFailed, err)
			}
			if err := c.redirectionToFollow(ri); err != nil {
				return err
			}
			continue
		}

		sdHdr, sdPayload, err := pdu.DecodeShareDataHeader(c.logPdu, scRest)
		if err != nil {
			return fmt.Errorf("%w: %v", ErrFinalizationFailed, err)
		}

		if sdHdr.CompressedType&mppc.FlagCompressed != 0 {
			if compType := sdHdr.CompressedType & 0x0F; compType <= mppc.TypeRDP5 {
				if decompressed, derr := c.mppcDecomp.Decompress(sdPayload, sdHdr.CompressedType); derr == nil {
					sdPayload = decompressed
				}
			}
		}

		switch sdHdr.PDUType2 {
		case pdu.PDUType2Synchronize:
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "received server Synchronize")
		case pdu.PDUType2Control:
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "received server Control")
		case pdu.PDUType2FontMap:
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "received server Font Map")
			// The server accepts input once it has answered; this is the first
			// point at which the lock-key state is certain to be applied.
			c.sendInputSynchronize()
			c.log.LogAttrs(context.Background(), slog.LevelInfo, "finalization complete")
			return nil
		case pdu.PDUType2SetErrorInfo:
			errCode := uint32(0)
			if len(sdPayload) >= 4 {
				errCode = binary.LittleEndian.Uint32(sdPayload[:4])
			}
			if errCode != 0 {
				return fmt.Errorf("%w: server error info: 0x%08X (%s)", ErrFinalizationFailed, errCode, pdu.ErrorInfoName(errCode))
			}
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "received Set Error Info", util.Hex8("code", errCode))
		default:
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "finalization: ignoring pduType2", slog.Int("pduType2", int(sdHdr.PDUType2)))
		}
	}

	return fmt.Errorf("%w: did not receive Font Map response", ErrFinalizationFailed)
}

// receiveLoop reads server PDUs in a background goroutine and dispatches them.
// It uses ReadPacket to handle both TPKT (slow-path) and fast-path framing.
func (c *Client) receiveLoop() {
	defer func() {
		if c.receiveLoopDone != nil {
			close(c.receiveLoopDone)
		}
	}()
	// Motty addition: whatever the server sends, a bug in a decoder ends this
	// connection and not the application. The decoders are fuzzed, but they are
	// 25,000 lines of code that read hostile bytes.
	defer func() {
		if r := recover(); r != nil {
			c.handleDisconnect(fmt.Errorf("%w: internal error while decoding the server's data: %v", ErrDisconnected, r))
		}
	}()
	for {
		pktType, actionByte, data, err := c.tpktConn.ReadPacket()
		if err != nil {
			c.handleDisconnect(err)
			return
		}
		if c.dispatchPacket(pktType, actionByte, data) {
			return
		}
	}
}

// dispatchPacket handles one received packet. It returns whether the packet
// ended the connection. The framebuffer lock is held for the whole packet so a
// rectangle a viewer reads cannot change halfway through: the decoders write the
// framebuffer only from this goroutine, and ReadRectBGRA takes the read side.
func (c *Client) dispatchPacket(pktType tpkt.PacketType, actionByte byte, data []byte) (ended bool) {
	c.frameMu.Lock()
	defer c.frameMu.Unlock()

	switch pktType {
	case tpkt.PacketTPKT:
		mcsPayload, err := x224.DecodeDataTPDU(data)
		if err != nil {
			c.logX224.LogAttrs(context.Background(), slog.LevelWarn, "receiveLoop: bad X.224 DT", slog.Any("err", err))
			return false
		}
		// Check MCS PDU type before dispatching
		switch mcs.PDUType(mcsPayload) {
		case mcs.DomainMCSPDUDisconnectProviderUltimatum:
			reason, _ := mcs.DecodeDisconnectProviderUltimatum(c.logMcs, mcsPayload)
			c.handleDisconnect(fmt.Errorf("%w: MCS Disconnect Provider Ultimatum (reason=%d)", ErrSessionEnded, reason))
			return true
		case mcs.DomainMCSPDUSendDataIndication:
			channelID, userData, err := mcs.DecodeSendDataIndication(c.logMcs, mcsPayload)
			if err != nil {
				c.logMcs.LogAttrs(context.Background(), slog.LevelWarn, "receiveLoop: bad MCS SDI", slog.Any("err", err))
				return false
			}
			if channelID == c.messageChannelID && c.messageChannelID != 0 {
				if err := c.handleMessageChannel(userData); err != nil {
					c.handleDisconnect(err)
					return true
				}
				return false
			}
			// Centralized security-layer decryption for ALL channels
			// (MS-RDPBCGR 5.3.6). The RC4 stream must be advanced for
			// every encrypted packet to stay in sync.
			userData = c.receiveSlowPath(userData)
			if err := c.autodetect.received(len(userData)); err != nil {
				c.handleDisconnect(err)
				return true
			}
			if channelID != c.ioChannelID {
				c.handleVirtualChannelData(channelID, userData)
				return false
			}
			c.handleSlowPathPDU(userData)
		default:
			c.logMcs.LogAttrs(context.Background(), slog.LevelWarn, "receiveLoop: unhandled MCS PDU type", util.Hex2("type", uint8(mcs.PDUType(mcsPayload))))
		}

	case tpkt.PacketFastPath:
		c.handleFastPathPDU(actionByte, data)
	}
	return false
}

// resetForReconnect closes network connections and resets negotiated state,
// preparing the client for a fresh Connect() call. Callbacks and reusable
// buffers are preserved.
func (c *Client) resetForReconnect() {
	// Mark disconnected first so new Send* calls return ErrNotConnected.
	c.setState(StateDisconnected)
	c.serverErrorInfo.Store(0)

	c.closeTransport(true)
	// Motty: an old graphics sender still calls this client's transport.
	// Drain it after interrupting I/O and before replacing the channel map.
	if c.dvc != nil {
		c.dvc.Retire()
	}
	c.closeMu.Lock()
	c.conn = nil
	c.closeMu.Unlock()

	// Take writeMu to wait for any in-flight sendDataPDU/sendChannelData
	// to finish, then zero the fields they read.
	c.writeMu.Lock()
	c.tlsConn = nil
	c.tpktConn = nil
	c.crypto = nil
	c.userChannelID = 0
	c.ioChannelID = 0
	c.messageChannelID = 0
	c.channelMap = nil
	c.channelOpts = nil
	c.writeMu.Unlock()

	// The new peer may never report its own RTT. An old report would
	// otherwise mask a fresh transport measurement for the whole session.
	c.autodetect.reset()
	c.selectedProtocol = 0
	c.standardSecurity.Store(false)
	c.tlsMinVersion = 0
	c.tlsMaxVersion = 0
	c.tlsHello = helloGo
	c.tlsCert = nil
	c.credsspVersion = 0
	c.rawNTLM = c.opts.RawNTLM
	c.channelIDs = nil
	c.channelNames = nil
	c.channelHandlers = nil
	c.dvc = nil
	c.soundDVC = nil
	if c.egfxHandler != nil {
		c.egfxHandler.Close()
	}
	c.egfxHandler = nil
	if c.clipHandler != nil {
		c.clipHandler.Close()
	}
	c.clipHandler = nil
	if c.soundHandler != nil {
		c.soundHandler.Close()
	}
	c.soundHandler = nil
	if c.rdpdrHandler != nil {
		c.rdpdrHandler.Close()
	}
	c.rdpdrHandler = nil
	if h := c.audinHandler.Swap(nil); h != nil {
		h.Close()
	}
	c.dispHandler = nil
	c.dispReady.Store(false)
	c.dispMaxMonitors.Store(0)
	c.vcReassembly = nil
	c.vcReassemblyTotal = 0
	c.pendingResizeW = 0
	c.pendingResizeH = 0
	c.pendingMonitors = nil
	c.serverCore = nil
	c.serverSec = nil
	c.crypto = nil
	c.shareID.Store(0)
	c.serverCaps = 0
	c.serverInputFlags.Store(0)
	c.refreshRectUnsupported.Store(false)
	c.suppressOutputUnsupported.Store(false)
	c.reactivating.Store(false)

	c.fragBuf = c.fragBuf[:0]
	c.fragCode = 0
	c.mppcDecomp = mppc.Decompressor{}
	c.orderState = orders.DecoderState{}
	c.glyphCache = orders.GlyphCache{}
	c.pointerCache = [128]*PointerUpdate{}
	c.framebufMu.Lock()
	c.framebuf = nil
	c.framebufMu.Unlock()
	c.bitmapCache.Reset()
	c.brushCache.Reset()
	c.scrBltBuf = nil

	c.receiveLoopDone = nil

	c.closeMu.Lock()
	// A redirection during Connect is still the same attempt. Only replace
	// the signal of a session that ended, never undo an owner's Close.
	if !c.closed {
		select {
		case <-c.done:
			c.done = make(chan struct{})
		default:
		}
	}
	c.closeMu.Unlock()
}

// reconnectLoop attempts to re-establish the connection with retries.
func (c *Client) reconnectLoop() {
	c.stopReceiveLoop()

	max := c.opts.MaxReconnectAttempts

	const reconnectDelay = 3 * time.Second

	for attempt := 1; max == 0 || attempt <= max; attempt++ {
		c.resetForReconnect()
		c.log.LogAttrs(context.Background(), slog.LevelWarn, "reconnecting", slog.Int("attempt", attempt), slog.Duration("delay", reconnectDelay))
		select {
		case <-c.Done():
			c.endAttempt()
			return
		case <-time.After(reconnectDelay):
		}
		if err := c.connectFresh(); err != nil {
			c.log.LogAttrs(context.Background(), slog.LevelError, "reconnect attempt failed", slog.Int("attempt", attempt), slog.Any("err", err))
			continue
		}
		c.log.LogAttrs(context.Background(), slog.LevelInfo, "reconnected successfully")
		if fn := c.loadOnReconnected(); fn != nil {
			fn()
		}
		return
	}

	requested := c.endAttempt()
	if fn := c.loadOnDisconnect(); fn != nil && !requested {
		fn(fmt.Errorf("%w: %d attempts exhausted", ErrReconnectFailed, max))
	}
}

// resizeViaReconnect performs a reconnect-based resize for servers that
// don't support the DISP channel (pre-Win8/2012). The new dimensions must
// already be stored in c.opts.Width/Height before calling this method.
func (c *Client) resizeViaReconnect() {
	c.closeMu.Lock()
	if c.closed || c.connecting || c.reconnecting {
		c.closeMu.Unlock()
		return
	}
	c.reconnecting = true
	close(c.done)
	c.closeMu.Unlock()
	c.stopReceiveLoop()

	if fn := c.loadOnReconnecting(); fn != nil {
		fn()
	}

	c.resetForReconnect()
	if err := c.connectFresh(); err != nil {
		c.log.LogAttrs(context.Background(), slog.LevelError, "resize reconnect failed", slog.Any("err", err))
		requested := c.endAttempt()
		if fn := c.loadOnDisconnect(); fn != nil && !requested {
			fn(err)
		}
		return
	}
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "resize reconnect successful",
		slog.Int("width", int(c.opts.Width)), slog.Int("height", int(c.opts.Height)))
	if fn := c.loadOnReconnected(); fn != nil {
		fn()
	}
}

// handleDisconnect is called when the connection is lost.
// Server-initiated disconnects (logoff, admin kick) are not retried.
// If auto-reconnect is enabled and the disconnect was unexpected (I/O error),
// it starts a reconnect loop; otherwise it calls the onDisconnect callback.
func (c *Client) handleDisconnect(err error) {
	c.closeMu.Lock()
	if c.closed || c.connecting || c.reconnecting {
		c.closeMu.Unlock()
		return
	}

	// Close done to stop receiveLoop.
	close(c.done)

	// A Server Redirection PDU is the server moving the session to another
	// endpoint: it is not an ending. The redirection is followed from another
	// goroutine because this one may be inside the receive loop it has to wait
	// for.
	var redirect *RedirectError
	if errors.As(err, &redirect) {
		c.reconnecting = true
		c.closeMu.Unlock()
		go c.followRedirection(redirect.Info)
		return
	}

	// A Set Error Info PDU names the reason the server is ending the session.
	// The close that follows reads as a transport error on its own; report the
	// server's reason instead so a caller knows not to reconnect.
	if code := c.serverErrorInfo.Load(); code != 0 {
		err = &ServerErrorInfo{Code: code}
	}

	// Server-initiated disconnect (logoff, admin kick) — don't reconnect.
	if c.opts.AutoReconnect && !errors.Is(err, ErrDisconnected) {
		c.reconnecting = true
		c.closeMu.Unlock()
		if fn := c.loadOnReconnecting(); fn != nil {
			fn()
		}
		go c.reconnectLoop()
	} else {
		c.endLocked()
		c.closeMu.Unlock()
		c.releaseConnection()
		if fn := c.loadOnDisconnect(); fn != nil {
			fn(err)
		}
	}
}

// decryptSlowPath strips the TS_SECURITY_HEADER and decrypts the payload
// when Standard RDP Security is active. Must be called for ALL channels
// so the RC4 stream stays in sync (MS-RDPBCGR 5.3.6).
func (c *Client) decryptSlowPath(data []byte) []byte {
	if c.crypto == nil || len(data) < 4 {
		return data
	}
	flags := binary.LittleEndian.Uint16(data[0:2])
	rest := data[4:] // skip security header (flags + flagsHi)
	if flags&(sec.Encrypt|sec.RedirectionPkt) != 0 {
		var err error
		rest, err = c.crypto.Decrypt(rest)
		if err != nil {
			c.logSec.LogAttrs(context.Background(), slog.LevelError, "slow-path decrypt error", slog.Any("err", err))
			return nil
		}
	}
	return rest
}

// receiveSlowPath strips the Standard RDP Security header and decrypts, as
// decryptSlowPath does. A Server Redirection PDU of that security layer is
// recognized by its security header alone (MS-RDPBCGR 2.2.13.2.1) and given
// the Share Control Header the share PDU handlers dispatch on.
func (c *Client) receiveSlowPath(data []byte) []byte {
	if c.crypto == nil || !hasRedirectionSecurityHeader(data) {
		return c.decryptSlowPath(data)
	}
	packet := c.decryptSlowPath(data)
	if packet == nil {
		return nil
	}
	return wrapStandardRedirection(packet)
}

// hasRedirectionSecurityHeader says whether an undecrypted slow-path PDU
// starts with a Basic Security Header flagging SEC_REDIRECTION_PKT.
func hasRedirectionSecurityHeader(data []byte) bool {
	return len(data) >= 4 && binary.LittleEndian.Uint16(data[0:2])&sec.RedirectionPkt != 0
}

// wrapStandardRedirection puts a Share Control Header of type
// PDUTYPE_SERVER_REDIR_PDU in front of a decrypted Standard Security Server
// Redirection PDU. That variant has neither the header nor the two padding
// octets of the Enhanced one, so its packet is the standard variant to the
// decoders.
func wrapStandardRedirection(packet []byte) []byte {
	share := make([]byte, 6+len(packet))
	binary.LittleEndian.PutUint16(share[0:2], uint16(len(share)))
	binary.LittleEndian.PutUint16(share[2:4], pdu.TypeRedirect)
	copy(share[6:], packet)
	return share
}

// handleSlowPathPDU decodes a Share Control + Share Data PDU and dispatches
// on the inner pduType2. data has already been decrypted by decryptSlowPath.
func (c *Client) handleSlowPathPDU(data []byte) {
	if data == nil {
		return
	}

	scHdr, rest, err := pdu.DecodeShareControlHeader(c.logPdu, data)
	if err != nil {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "receiveLoop: bad share control header", slog.Any("err", err))
		return
	}

	// Match on low 4 bits (PDU type) ignoring version in high bits
	switch scHdr.PDUType & 0x000F {
	case pdu.TypeDeactivateAll & 0x000F:
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "received Deactivate All PDU")
		// Server reactivation: re-run capabilities exchange + finalization.
		// This happens during RDPEDISP resize AND during normal login on legacy servers
		// (e.g. Windows Server 2003 reactivates after initial desktop draw).
		c.handleReactivation()
		return
	case pdu.TypeRedirect & 0x000F:
		c.handleRedirectPDU(rest, false)
		return
	case pdu.TypeEnhancedRedirect & 0x000F:
		c.handleRedirectPDU(rest, true)
		return
	case pdu.TypeData & 0x000F:
		// fall through to share data handling below
	default:
		return
	}

	sdHdr, payload, err := pdu.DecodeShareDataHeader(c.logPdu, rest)
	if err != nil {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "receiveLoop: bad share data header", slog.Any("err", err))
		return
	}

	// MPPC bulk decompression (MS-RDPBCGR 3.1.8.4.2)
	if sdHdr.CompressedType&mppc.FlagCompressed != 0 {
		compType := sdHdr.CompressedType & 0x0F
		if compType > mppc.TypeRDP5 {
			c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "slow-path: unsupported compression type", util.Hex2("ctype", sdHdr.CompressedType))
		} else {
			decompressed, derr := c.mppcDecomp.Decompress(payload, sdHdr.CompressedType)
			if derr != nil {
				c.logPdu.LogAttrs(context.Background(), slog.LevelError, "slow-path: MPPC decompress error", slog.Any("err", derr))
				return
			}
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "slow-path: MPPC decompressed",
				slog.Int("compressed", len(payload)), slog.Int("decompressed", len(decompressed)))
			payload = decompressed
		}
	}

	switch sdHdr.PDUType2 {
	case pdu.PDUType2Update:
		c.handleUpdatePDU(payload)
	case pdu.PDUType2Pointer:
		c.handleSlowPathPointer(payload)
	case pdu.PDUType2SaveSessionInfo:
		c.handleSaveSessionInfo(payload)
	case pdu.PDUType2AutoReconnectStatus:
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "auto-reconnect using cookie failed")
	case pdu.PDUType2SetErrorInfo:
		if len(payload) >= 4 {
			code := binary.LittleEndian.Uint32(payload[0:4])
			if code != 0 {
				c.serverErrorInfo.Store(code)
				c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "server Set Error Info", util.Hex8("code", code), slog.String("name", pdu.ErrorInfoName(code)))
			}
		}
	default:
		// Ignore other pduType2 values
	}
}

// handleSaveSessionInfo processes TS_SAVE_SESSION_INFO_PDU_DATA (MS-RDPBCGR 2.2.10.1.1).
// Extracts auto-reconnect cookie from TS_LOGON_INFO_EXTENDED when present.
func (c *Client) handleSaveSessionInfo(data []byte) {
	if len(data) < 4 {
		return
	}
	infoType := binary.LittleEndian.Uint32(data[0:4])
	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "Save Session Info", util.Hex8("infoType", infoType))

	const infoTypeLogonExtended uint32 = 3
	if infoType != infoTypeLogonExtended {
		return
	}

	// TS_LOGON_INFO_EXTENDED: length(2) + fieldsPresent(4) + fields...
	rest := data[4:]
	if len(rest) < 6 {
		return
	}
	// skip length(2)
	fieldsPresent := binary.LittleEndian.Uint32(rest[2:6])
	off := 6

	const logonExAutoReconnectCookie uint32 = 1
	if fieldsPresent&logonExAutoReconnectCookie == 0 {
		return
	}

	// TS_LOGON_INFO_FIELD: cbFieldData(4) + fieldData(variable)
	if off+4 > len(rest) {
		return
	}
	off += 4 // skip cbFieldData

	// ARC_SC_PRIVATE_PACKET: cbLen(4) + version(4) + logonId(4) + arcRandomBits(16) = 28
	if off+28 > len(rest) {
		return
	}
	arcLen := binary.LittleEndian.Uint32(rest[off:])
	if arcLen != 28 {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "invalid ARC_SC_PRIVATE_PACKET length", slog.Int("len", int(arcLen)))
		return
	}
	version := binary.LittleEndian.Uint32(rest[off+4:])
	if version != 1 {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "unsupported ARC_SC_PRIVATE_PACKET version", slog.Int("version", int(version)))
		return
	}

	arc := &sec.AutoReconnectCookie{
		LogonID: binary.LittleEndian.Uint32(rest[off+8:]),
	}
	copy(arc.ServerRandom[:], rest[off+12:off+28])
	arc.ClientRandom = c.clientRandom

	c.arcCookie = arc
	c.logPdu.LogAttrs(context.Background(), slog.LevelInfo, "saved auto-reconnect cookie", slog.Int("logonID", int(arc.LogonID)))
}

// handleRedirectPDU reads a Server Redirection PDU. The server hands the
// session to another endpoint, so the connection ends with the redirection
// and handleDisconnect follows it. LB_NOREDIRECT makes the PDU a
// description of the session's placement that needs no reconnection.
func (c *Client) handleRedirectPDU(data []byte, enhanced bool) {
	pduType := pdu.TypeRedirect
	if enhanced {
		pduType = pdu.TypeEnhancedRedirect
	}
	ri, err := parseShareRedirection(pduType, data)
	if err != nil {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "failed to parse redirect PDU", slog.Any("err", err))
		return
	}
	if err := c.redirectionToFollow(ri); err != nil {
		c.handleDisconnect(err)
	}
}

// RedirectError reports a Server Redirection PDU so the connection can be
// re-established as it says; the client follows it itself, and a caller sees
// it only when following fails.
type RedirectError struct {
	Info *pdu.RedirectInfo
}

func (e *RedirectError) Error() string {
	if e.Info.Server == "" {
		return fmt.Sprintf("%s to the same server", ErrServerRedirect)
	}
	return fmt.Sprintf("%s to %s", ErrServerRedirect, e.Info.Server)
}

func (e *RedirectError) Unwrap() error {
	return ErrServerRedirect
}

// followRedirection reconnects as the Server Redirection PDU asks. It runs
// outside the receive loop, which ends the connection with the redirection
// and may still be inside the packet it read it from. Until the redirected
// connection is up, closing is held off and the loops of the old connection
// ending are not reports of the new one failing (see handleDisconnect).
func (c *Client) followRedirection(ri *pdu.RedirectInfo) {
	c.stopReceiveLoop()

	if fn := c.loadOnReconnecting(); fn != nil {
		fn()
	}

	c.resetForReconnect()
	// The session that sent the redirection is over: its auto-reconnect cookie
	// names a session the next server does not have.
	c.arcCookie = nil
	c.redirection = ri
	if err := c.connectFollowing(); err != nil {
		if c.endAttempt() {
			return
		}
		c.log.LogAttrs(context.Background(), slog.LevelError, "redirected connection failed", slog.Any("err", err))
		if fn := c.loadOnDisconnect(); fn != nil {
			fn(err)
		}
		return
	}
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "redirected connection established")

	// The redirected session is a new one at the server and has not been told
	// that nobody is looking at the desktop.
	if c.outputSuppressed.Load() {
		_ = c.sendDataPDU(pdu.PDUType2SuppressOutput, pdu.EncodeSuppressOutput(false, 0, 0, 0, 0))
	}
	if fn := c.loadOnReconnected(); fn != nil {
		fn()
	}
}

// Motty: stop the old receiver before resetting any of its handlers.
func (c *Client) stopReceiveLoop() {
	c.closeTransport(true)
	if c.receiveLoopDone != nil {
		<-c.receiveLoopDone
	}
}

// Only the attempt itself or a settled session may inspect the TLS wrapper.
// Interrupting a handshake goes straight to the underlying socket.
func (c *Client) closeTransport(graceful bool) {
	c.closeMu.Lock()
	conn := c.conn
	c.closeMu.Unlock()
	if graceful && c.tlsConn != nil {
		c.tlsConn.Close()
	} else if conn != nil {
		conn.Close()
	}
}

// handleReactivation handles server deactivation/reactivation.
// The server sends Deactivate All then a new Demand Active in several cases:
// RDPEDISP resize, login completion on legacy servers (Win2003), capability renegotiation.
// We re-run capabilities exchange + finalization without disconnecting
// (MS-RDPBCGR 1.3.1.3 Deactivation-Reactivation Sequence).
func (c *Client) handleReactivation() {
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "reactivation: waiting for new Demand Active")
	c.reactivating.Store(true)
	defer func() {
		c.reactivating.Store(false)
		if err := c.applyOutputSuppression(); err != nil {
			c.log.LogAttrs(context.Background(), slog.LevelWarn, "reactivation: applying deferred output suppression failed", slog.Any("err", err))
		}
	}()

	// Reset order state and resize framebuffer BEFORE capabilities exchange.
	// During finalization, readDecryptedPDU dispatches fast-path order updates
	// inline — these render the new desktop (taskbar, icons, etc.). If we resize
	// AFTER finalization, the clear() in Resize wipes everything the server just
	// drew, and the server won't resend it (it thinks the client already has it).
	c.orderState = orders.DecoderState{}
	c.displayMu.Lock()
	width, height := int(c.opts.Width), int(c.opts.Height)
	c.displayMu.Unlock()
	c.framebufMu.Lock()
	if c.framebuf != nil {
		c.framebuf.Resize(width, height)
	}
	c.framebufMu.Unlock()
	if fn := c.loadOnResize(); fn != nil {
		fn(width, height)
	}

	// Read the new Demand Active from the server
	if err := c.handleCapabilitiesExchange(); err != nil {
		c.log.LogAttrs(context.Background(), slog.LevelError, "reactivation: capabilities exchange failed", slog.Any("err", err))
		c.handleDisconnect(err)
		return
	}

	if err := c.handleFinalization(); err != nil {
		c.log.LogAttrs(context.Background(), slog.LevelError, "reactivation: finalization failed", slog.Any("err", err))
		c.handleDisconnect(err)
		return
	}

	c.log.LogAttrs(context.Background(), slog.LevelInfo, "reactivation complete", slog.Int("width", width), slog.Int("height", height))
}

// sendInputSynchronize sends a TS_INPUT_EVENT with messageType=INPUT_SYNCHRONIZE.
// This notifies the server of the client's toggle key state (numlock, capslock, etc.)
// (MS-RDPBCGR 2.2.8.1.1.3.1.1).
func (c *Client) sendInputSynchronize() {
	// eventTime(4) + messageType(2) + pad(2) + toggleFlags(4)
	var buf [pdu.InputPDUHeaderSize + pdu.SynchronizeEventSize]byte
	payload := pdu.AppendInputPDUHeader(buf[:0], 1) // numEvents
	payload = pdu.AppendSynchronizeEvent(payload, c.toggleFlags.Load())

	if err := c.sendDataPDU(pdu.PDUType2Input, payload); err != nil {
		c.log.LogAttrs(context.Background(), slog.LevelWarn, "failed to send input synchronize", slog.Any("err", err))
	}
}

// SetToggleFlags records which of the client's lock keys are on (pdu.SyncCapsLock
// and its kind). Every INPUT_SYNCHRONIZE reports it from then on: the one
// finalization sends, and the one a reactivation or a reconnection sends again.
// A caller sets it before connecting, so the server is never told that Caps Lock
// is off while this keyboard types capitals.
func (c *Client) SetToggleFlags(flags uint32) { c.toggleFlags.Store(flags) }

// SynchronizeInput tells the server the recorded lock-key state now, for a
// keyboard that changed while the server could not see it: the window regained
// focus after another application toggled a lock key. The server applies what it
// is told, so this is what keeps both keyboards typing the same case.
func (c *Client) SynchronizeInput() error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	c.sendInputSynchronize()
	return nil
}

// handleUpdatePDU dispatches slow-path update PDU subtypes (bitmap, palette, etc.).
func (c *Client) handleUpdatePDU(data []byte) {
	if len(data) < 2 {
		return
	}
	updateType := binary.LittleEndian.Uint16(data[0:2])
	switch updateType {
	case pdu.UpdateBitmap:
		rects, err := pdu.DecodeBitmapUpdateData(data)
		if err != nil {
			c.logPdu.LogAttrs(context.Background(), slog.LevelError, "receiveLoop: bad bitmap update", slog.Any("err", err))
			return
		}
		c.processBitmapRects(rects)
	case pdu.UpdateOrders:
		// Slow-path order update: updateType(2) + pad(2) + numOrders(2) + pad(2) + orderData
		if len(data) < 8 {
			return
		}
		c.handleOrders(data, false)
	case pdu.UpdatePalette:
		// Palette update: updateType(2) + pad(2) + numColors(2) + pad(2) + RGB entries
		c.handlePaletteUpdate(data[2:])
	}
}

// handleFastPathPDU decodes and dispatches fast-path output updates,
// reassembling fragmented updates (FragFirst → FragNext* → FragLast).
// actionByte is the first byte of the fast-path PDU containing security flags
// in bits 6-7 (used for Standard RDP Security decryption).
func (c *Client) handleFastPathPDU(actionByte byte, data []byte) {
	// Fast-path encryption: secFlags in bits 6-7 of the action byte
	secFlags := (actionByte >> 6) & 0x03
	if secFlags != 0 && c.crypto != nil {
		var err error
		data, err = c.crypto.DecryptFastPath(data)
		if err != nil {
			c.logSec.LogAttrs(context.Background(), slog.LevelError, "fast-path decrypt error", slog.Any("err", err))
			return
		}
	}

	if err := c.autodetect.received(len(data)); err != nil {
		c.handleDisconnect(err)
		return
	}
	updates, err := fastpath.DecodeUpdates(c.logFp, data)
	if err != nil {
		c.logFp.LogAttrs(context.Background(), slog.LevelError, "fast-path decode error", slog.Any("err", err))
		return
	}

	// Wrap the entire PDU in a single paint so all updates are atomic.
	// Nested beginPaint/endPaint calls inside individual handlers are no-ops.
	c.beginPaint()
	defer c.endPaint()

	for i := range updates {
		u := &updates[i]

		// MPPC bulk decompression (MS-RDPBCGR 3.1.8.4.1)
		updateData := u.Data
		if u.CompressionFlags&mppc.FlagCompressed != 0 {
			compType := u.CompressionFlags & 0x0F
			if compType > mppc.TypeRDP5 {
				c.logFp.LogAttrs(context.Background(), slog.LevelWarn, "fast-path: unsupported compression type", util.Hex2("ctype", u.CompressionFlags))
				continue
			}
			decompressed, derr := c.mppcDecomp.Decompress(u.Data, u.CompressionFlags)
			if derr != nil {
				c.logFp.LogAttrs(context.Background(), slog.LevelError, "fast-path: MPPC decompress error", slog.Any("err", derr))
				continue
			}
			c.logFp.LogAttrs(context.Background(), slog.LevelDebug, "fast-path: MPPC decompressed",
				slog.Int("compressed", len(u.Data)), slog.Int("decompressed", len(decompressed)))
			updateData = decompressed
		}

		switch u.Frag {
		case fastpath.FragSingle:
			c.dispatchFastPathUpdate(u.Code, updateData)

		case fastpath.FragFirst:
			c.fragCode = u.Code
			c.fragBuf = append(c.fragBuf[:0], updateData...)

		case fastpath.FragNext:
			if len(c.fragBuf) == 0 {
				continue // no FragFirst seen, discard
			}
			c.fragBuf = append(c.fragBuf, updateData...)
			if len(c.fragBuf) > maxFragReassembly {
				c.logFp.LogAttrs(context.Background(), slog.LevelWarn, "fast-path fragment reassembly exceeds limit, dropping", slog.Int("len", len(c.fragBuf)))
				c.fragBuf = c.fragBuf[:0]
				continue
			}

		case fastpath.FragLast:
			if len(c.fragBuf) == 0 {
				continue
			}
			c.fragBuf = append(c.fragBuf, updateData...)
			c.dispatchFastPathUpdate(c.fragCode, c.fragBuf)
			c.fragBuf = c.fragBuf[:0]
		}
	}
}

// dispatchFastPathUpdate routes a complete (or reassembled) fast-path update
// to the appropriate handler by update code.
func (c *Client) dispatchFastPathUpdate(code byte, data []byte) {
	c.logFp.LogAttrs(context.Background(), slog.LevelDebug, "fast-path update", util.Hex2("code", code), slog.Int("len", len(data)))
	switch code {
	case fastpath.UpdateBitmap:
		c.handleFastPathBitmap(data)
	case fastpath.UpdateOrders:
		c.handleOrders(data, true)
	case fastpath.UpdatePtrNull:
		c.handlePointerNull()
	case fastpath.UpdatePtrDefault:
		c.handlePointerDefault()
	case fastpath.UpdatePtrColor:
		c.handlePointerColor(data)
	case fastpath.UpdatePtrNew:
		c.handlePointerNew(data)
	case fastpath.UpdatePtrLarge:
		c.handlePointerLarge(data)
	case fastpath.UpdatePtrCached:
		c.handlePointerCached(data)
	case fastpath.UpdateSurfCmds:
		c.handleSurfaceCommands(data)
	case fastpath.UpdatePalette:
		// Fast-path palette: skip 2 padding bytes, then palette data
		if len(data) > 2 {
			c.handlePaletteUpdate(data[2:])
		}
	case fastpath.UpdatePtrPosition:
		// Pointer position update — we don't track server-side cursor position
	case fastpath.UpdateSynchronize:
		// Synchronize — no action needed
	}
}

// handleSurfaceCommands parses surface command PDUs (frame markers) and
// sends frame acknowledge responses. The server uses frame markers to track
// rendering progress; the client must acknowledge them when advertising
// CAPSTYPE_FRAME_ACKNOWLEDGE.
//
// Surface command format: cmdType(2 LE) + cmdData...
// Frame marker:  cmdType=0x0004, frameAction(2 LE) + frameId(4 LE)
// frameAction: 0x0000=BEGIN, 0x0001=END
func (c *Client) handleSurfaceCommands(data []byte) {
	off := 0
	for off+2 <= len(data) {
		cmdType := binary.LittleEndian.Uint16(data[off : off+2])
		off += 2
		c.logFp.LogAttrs(context.Background(), slog.LevelDebug, "surface cmd", util.Hex4("type", cmdType))
		switch cmdType {
		case 0x0004: // CMDTYPE_FRAME_MARKER
			if off+6 > len(data) {
				return
			}
			frameAction := binary.LittleEndian.Uint16(data[off : off+2])
			frameID := binary.LittleEndian.Uint32(data[off+2 : off+6])
			off += 6
			if frameAction == 0x0001 { // FRAME_END
				c.sendFrameAcknowledge(frameID)
			}
		case 0x0001, 0x0006: // CMDTYPE_SET_SURFACE_BITS, CMDTYPE_STREAM_SURFACE_BITS
			// TS_SURFCMD_SET_SURF_BITS / TS_SURFCMD_STREAM_SURF_BITS (MS-RDPBCGR 2.2.9.2.1):
			//   destLeft(2) + destTop(2) + destRight(2) + destBottom(2)
			// followed immediately by TS_BITMAP_DATA_EX (MS-RDPBCGR 2.2.9.2.3):
			//   bpp(1) + flags(1) + reserved(1) + codecID(1) + width(2) + height(2) + bitmapDataLength(4)
			// Total header: 8 + 12 = 20 bytes minimum
			if off+20 > len(data) {
				c.logFp.LogAttrs(context.Background(), slog.LevelWarn, "surface bits: header truncated", slog.Int("off", off), slog.Int("need", off+20), slog.Int("have", len(data)))
				return
			}
			destLeft := int(binary.LittleEndian.Uint16(data[off : off+2]))
			destTop := int(binary.LittleEndian.Uint16(data[off+2 : off+4]))
			// off+4: destRight(2), off+6: destBottom(2) — not needed, dimensions from TS_BITMAP_DATA_EX

			// TS_BITMAP_DATA_EX starts at off+8
			// bpp := data[off+8]
			// flags := data[off+9]
			// reserved := data[off+10]
			codecID := data[off+11]
			width := int(binary.LittleEndian.Uint16(data[off+12 : off+14]))
			height := int(binary.LittleEndian.Uint16(data[off+14 : off+16]))
			bitmapDataLength := int(binary.LittleEndian.Uint32(data[off+16 : off+20]))
			payloadStart := off + 20
			if payloadStart+bitmapDataLength > len(data) {
				c.logFp.LogAttrs(context.Background(), slog.LevelWarn, "surface bits: payload truncated", slog.Int("off", off), slog.Int("bitmapDataLen", bitmapDataLength), slog.Int("totalLen", len(data)))
				return
			}
			payload := data[payloadStart : payloadStart+bitmapDataLength]

			c.logFp.LogAttrs(context.Background(), slog.LevelDebug, "surface bits", util.Hex2("codecID", codecID), slog.Int("width", width), slog.Int("height", height), slog.Int("x", destLeft), slog.Int("y", destTop), slog.Int("bytes", bitmapDataLength))
			c.handleSurfaceBits(destLeft, destTop, codecID, width, height, payload)

			// Advance past the entire command: dest rect(8) + TS_BITMAP_DATA_EX header(12) + bitmapData
			off = payloadStart + bitmapDataLength
		default:
			// Unknown surface command — can't determine length, stop parsing.
			return
		}
	}
}

// handleSurfaceBits decodes a codec-compressed bitmap and writes it to the framebuffer.
// Emits directly from decoded buffer to avoid the double-copy of emitDirtyRect.
func (c *Client) handleSurfaceBits(destLeft, destTop int, codecID byte, width, height int, payload []byte) {
	c.logFp.LogAttrs(context.Background(), slog.LevelDebug, "surface bits", util.Hex2("codecID", codecID), slog.Int("width", width), slog.Int("height", height), slog.Int("x", destLeft), slog.Int("y", destTop), slog.Int("bytes", len(payload)))
	var data []byte
	switch codecID {
	case 0x01: // NSCodec
		var err error
		c.decompBuf, c.nscodecBuf, err = nscodec.Decompress(c.decompBuf, c.nscodecBuf, width, height, payload, c.logFp)
		if err != nil {
			c.logFp.LogAttrs(context.Background(), slog.LevelError, "nscodec decompression failed", slog.Any("err", err))
			return
		}
		// Force alpha=0xFF — RDP desktops are always fully opaque.
		// Servers often send alpha=0 which causes transparency artifacts.
		for i := 3; i < len(c.decompBuf); i += 4 {
			c.decompBuf[i] = 0xFF
		}
		data = c.decompBuf
	case 0x00: // Uncompressed
		data = payload
	default:
		c.logFp.LogAttrs(context.Background(), slog.LevelWarn, "unsupported surface codec", util.Hex2("codecID", codecID))
		return
	}

	if c.framebuf != nil {
		c.framebuf.WriteRect(destLeft, destTop, width, height, data)
	}
	if fn := c.loadOnBitmap(); fn != nil {
		fn(&BitmapUpdate{
			X: destLeft, Y: destTop, Width: width, Height: height,
			BitsPerPixel: 32,
			Data:         data,
		})
	}
}

// sendFrameAcknowledge sends a TS_FRAME_ACKNOWLEDGE_PDU for a completed frame.
func (c *Client) sendFrameAcknowledge(frameID uint32) {
	var buf [4]byte
	binary.LittleEndian.PutUint32(buf[:], frameID)
	_ = c.sendDataPDU(pdu.PDUType2FrameAcknowledge, buf[:])
}

// handleOrders decodes drawing orders from either fast-path or slow-path updates.
// For fast-path: numOrders(2) + orderData. For slow-path: updateType(2) + pad(2) + numOrders(2) + pad(2) + orderData.
func (c *Client) handleOrders(data []byte, fastPath bool) {
	var numOrders int
	var orderData []byte
	if fastPath {
		if len(data) < 2 {
			return
		}
		numOrders = int(binary.LittleEndian.Uint16(data[0:2]))
		orderData = data[2:]
	} else {
		if len(data) < 8 {
			return
		}
		numOrders = int(binary.LittleEndian.Uint16(data[4:6]))
		orderData = data[8:]
	}

	// Bracket order batch with beginPaint/endPaint so the display renders
	// only after all orders are applied (prevents flicker during FullWindowDrag).
	c.beginPaint()
	defer c.endPaint()

	ctx := context.Background()
	var start time.Time
	if c.logFp.Enabled(ctx, LevelTrace) {
		start = time.Now()
	}
	c.logPdu.LogAttrs(ctx, slog.LevelDebug, "order batch", slog.Int("numOrders", numOrders), slog.Int("dataLen", len(orderData)))
	c.orderState.DebugBailReason = ""
	orders.DecodeOrders(&c.orderState, orderData, numOrders, c.executeOrder)
	if c.orderState.DebugBailReason != "" {
		c.logPdu.LogAttrs(ctx, slog.LevelWarn, "order decode bail", slog.String("reason", c.orderState.DebugBailReason), slog.Int("numOrders", numOrders))
	}
	if !start.IsZero() {
		c.logFp.LogAttrs(ctx, LevelTrace, "order batch",
			slog.Int("orders", numOrders),
			slog.Duration("total", time.Since(start)))
	}
}

// executeOrder handles a single decoded drawing order.
func (c *Client) executeOrder(state *orders.DecoderState, ord *orders.Order) {
	if ord.IsSecondary {
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "secondary order", slog.Int("type", int(ord.SecondaryType)), slog.Int("dataLen", len(ord.SecData)))
		switch ord.SecondaryType {
		case orders.SecondaryCacheGlyph:
			orders.DecodeCacheGlyph(&c.glyphCache, ord.SecData)
		case orders.SecondaryBitmapUncompressed:
			c.decompBuf = orders.DecodeCacheBitmapV1(
				&c.bitmapCache, ord.SecData, false,
				c.decompBuf, c.palette())
		case orders.SecondaryCacheBitmap:
			c.decompBuf = orders.DecodeCacheBitmapV1(
				&c.bitmapCache, ord.SecData, true,
				c.decompBuf, c.palette())
		case orders.SecondaryBitmapUncompV2:
			c.decompBuf = orders.DecodeCacheBitmapV2(
				&c.bitmapCache, ord.ExtraFlags, ord.SecData, false,
				c.decompBuf, c.palette())
		case orders.SecondaryBitmapCompV2:
			c.decompBuf = orders.DecodeCacheBitmapV2(
				&c.bitmapCache, ord.ExtraFlags, ord.SecData, true,
				c.decompBuf, c.palette())
		case orders.SecondaryCacheBrush:
			orders.DecodeCacheBrush(&c.brushCache, ord.SecData)
		default:
			c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "unhandled secondary order", slog.Int("type", int(ord.SecondaryType)))
		}
		return
	}

	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "primary order",
		slog.Int("type", int(ord.Type)),
		slog.Int("bL", int(state.Bounds.Left)), slog.Int("bT", int(state.Bounds.Top)),
		slog.Int("bR", int(state.Bounds.Right)), slog.Int("bB", int(state.Bounds.Bottom)))

	onBitmapFn := c.loadOnBitmap()
	if onBitmapFn == nil {
		return
	}

	// Set clip rect from bounds (MS-RDPEGDI 2.2.2.2.1.1.2)
	if ord.HasBounds {
		c.clipActive = true
		c.clipLeft = int(state.Bounds.Left)
		c.clipTop = int(state.Bounds.Top)
		c.clipRight = int(state.Bounds.Right)
		c.clipBottom = int(state.Bounds.Bottom)
	} else {
		c.clipActive = false
	}

	var pixels []byte
	var x, y, w, h int

	// Framebuffer size for clamping glyph opaque rectangles ("erase to the end
	// of the line" carries a literal 0x7FFE width). Zero means "unknown", which
	// the renderer treats as a large cap.
	fbW, fbH := 0, 0
	if c.framebuf != nil {
		fbW, fbH = c.framebuf.Width, c.framebuf.Height
	}

	switch ord.Type {
	case orders.OrderGlyphIndex:
		pixels, x, y, w, h, c.glyphRenderBuf = orders.RenderGlyphIndex(
			c.glyphRenderBuf, &state.GlyphIndex, &c.glyphCache, c.serverBpp, c.palette())
		if pixels == nil && c.framebuf != nil {
			// Fallback: FB-direct for zero-rect cases (e.g. desktop icon labels)
			x, y, w, h = orders.RenderGlyphIndexFB(
				c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height,
				&state.GlyphIndex, &c.glyphCache, c.serverBpp, c.palette())
			c.onBitmapFromFB(x, y, w, h)
			return
		}
	case orders.OrderFastIndex:
		pixels, x, y, w, h, c.glyphRenderBuf = orders.RenderFastIndex(
			c.glyphRenderBuf, &state.FastIndex, &c.glyphCache, c.serverBpp, c.palette(), fbW, fbH)
		if pixels == nil && c.framebuf != nil {
			x, y, w, h = orders.RenderFastIndexFB(
				c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height,
				&state.FastIndex, &c.glyphCache, c.serverBpp, c.palette())
			c.onBitmapFromFB(x, y, w, h)
			return
		}
	case orders.OrderFastGlyph:
		pixels, x, y, w, h, c.glyphRenderBuf = orders.RenderFastGlyph(
			c.glyphRenderBuf, &state.FastGlyph, &c.glyphCache, c.serverBpp, c.palette(), fbW, fbH)
		if pixels == nil && c.framebuf != nil {
			x, y, w, h = orders.RenderFastGlyphFB(
				c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height,
				&state.FastGlyph, &c.glyphCache, c.serverBpp, c.palette())
			c.onBitmapFromFB(x, y, w, h)
			return
		}
	case orders.OrderOpaqueRect:
		pixels, x, y, w, h, c.glyphRenderBuf = orders.RenderOpaqueRect(
			c.glyphRenderBuf, &state.OpaqueRect, c.serverBpp, c.palette())
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "OpaqueRect",
			slog.Int("x", x), slog.Int("y", y), slog.Int("w", w), slog.Int("h", h),
			slog.Int("r", int(state.OpaqueRect.ColorR)), slog.Int("g", int(state.OpaqueRect.ColorG)), slog.Int("b", int(state.OpaqueRect.ColorB)))
	case orders.OrderPatBlt:
		c.executePatBlt(&state.PatBlt)
		return
	case orders.OrderDstBlt:
		c.executeDstBlt(&state.DstBlt)
		return
	case orders.OrderScrBlt:
		c.executeScrBlt(&state.ScrBlt)
		return
	case orders.OrderMemBlt:
		c.executeMemBlt(&state.MemBlt)
		return
	case orders.OrderMem3Blt:
		c.executeMem3Blt(&state.Mem3Blt)
		return
	case orders.OrderLineTo:
		c.executeLineTo(&state.LineTo)
		return
	case orders.OrderPolyline:
		c.executePolyline(&state.Polyline)
		return
	case orders.OrderPolygonSC:
		c.executePolygonSC(&state.PolygonSC)
		return
	case orders.OrderPolygonCB:
		c.executePolygonCB(&state.PolygonCB)
		return
	case orders.OrderEllipseSC:
		c.executeEllipseSC(&state.EllipseSC)
		return
	case orders.OrderEllipseCB:
		c.executeEllipseCB(&state.EllipseCB)
		return
	case orders.OrderSaveBitmap:
		c.executeSaveBitmap(&state.SaveBitmap)
		return
	default:
		return
	}

	if pixels == nil {
		return
	}

	// Apply order bounds clip (glyph and OpaqueRect orders use the common path
	// and don't go through execute* functions that apply clipRect internally).
	if c.clipActive {
		cx, cy, cw, ch := c.clipRect(x, y, w, h)
		if cw <= 0 || ch <= 0 {
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "common-path CLIPPED OUT",
				slog.Int("ox", x), slog.Int("oy", y), slog.Int("ow", w), slog.Int("oh", h),
				slog.Int("cL", c.clipLeft), slog.Int("cT", c.clipTop), slog.Int("cR", c.clipRight), slog.Int("cB", c.clipBottom))
			return
		}
		if cx != x || cy != y || cw != w || ch != h {
			c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "common-path clip",
				slog.Int("ox", x), slog.Int("oy", y), slog.Int("ow", w), slog.Int("oh", h),
				slog.Int("cx", cx), slog.Int("cy", cy), slog.Int("cw", cw), slog.Int("ch", ch))
			// Extract clipped sub-rect from bottom-up pixel buffer.
			dx := cx - x
			startRow := (y + h) - (cy + ch) // bottom-up row offset
			srcStride := w * 4
			dstStride := cw * 4
			need := ch * dstStride
			if cap(c.clipBuf) >= need {
				c.clipBuf = c.clipBuf[:need]
			} else {
				c.clipBuf = make([]byte, need)
			}
			for r := 0; r < ch; r++ {
				srcOff := (startRow+r)*srcStride + dx*4
				dstOff := r * dstStride
				copy(c.clipBuf[dstOff:dstOff+dstStride], pixels[srcOff:srcOff+dstStride])
			}
			pixels = c.clipBuf
			x, y, w, h = cx, cy, cw, ch
		}
	}

	// Glyph orders use transparent background (alpha=0) for pixels that should
	// preserve the existing framebuffer content. Composite over the framebuffer
	// so the display always receives fully opaque pixels.
	isGlyph := ord.Type == orders.OrderGlyphIndex || ord.Type == orders.OrderFastIndex || ord.Type == orders.OrderFastGlyph
	if c.framebuf != nil {
		if isGlyph {
			need := w * h * 4
			if cap(c.scrBltBuf) >= need {
				c.scrBltBuf = c.scrBltBuf[:need]
			} else {
				c.scrBltBuf = make([]byte, need)
			}
			c.framebuf.ReadRect(c.scrBltBuf, x, y, w, h)
			for i := 0; i < need; i += 4 {
				if pixels[i+3] != 0 {
					c.scrBltBuf[i] = pixels[i]
					c.scrBltBuf[i+1] = pixels[i+1]
					c.scrBltBuf[i+2] = pixels[i+2]
					c.scrBltBuf[i+3] = pixels[i+3]
				}
			}
			c.framebuf.WriteRect(x, y, w, h, c.scrBltBuf)
			pixels = c.scrBltBuf
		} else {
			c.framebuf.WriteRect(x, y, w, h, pixels)
		}
	}

	onBitmapFn(&BitmapUpdate{
		X:            x,
		Y:            y,
		Width:        w,
		Height:       h,
		BitsPerPixel: 32,
		Data:         pixels,
	})
}

// onBitmapFromFB reads the dirty rect back from the framebuffer and sends it
// via onBitmap. Used for orders that render directly into the framebuffer
// (glyph orders that render directly via MS-RDPEGDI 2.2.2.2.1.2.5).
func (c *Client) onBitmapFromFB(x, y, w, h int) {
	fn := c.loadOnBitmap()
	if w <= 0 || h <= 0 || c.framebuf == nil || fn == nil {
		return
	}
	need := w * h * 4
	if cap(c.scrBltBuf) >= need {
		c.scrBltBuf = c.scrBltBuf[:need]
	} else {
		c.scrBltBuf = make([]byte, need)
	}
	c.framebuf.ReadRect(c.scrBltBuf, x, y, w, h)
	fn(&BitmapUpdate{
		X:            x,
		Y:            y,
		Width:        w,
		Height:       h,
		BitsPerPixel: 32,
		Data:         c.scrBltBuf,
	})
}

// clipRect clips a rectangle (x,y,w,h) to the active clip bounds.
// Returns the clipped rectangle. If the result is empty, w or h will be <= 0.
func (c *Client) clipRect(x, y, w, h int) (int, int, int, int) {
	if !c.clipActive {
		return x, y, w, h
	}
	// Intersect with clip bounds (right/bottom are inclusive per MS-RDPEGDI 2.2.2.2.1.1.2)
	if x < c.clipLeft {
		w -= c.clipLeft - x
		x = c.clipLeft
	}
	if y < c.clipTop {
		h -= c.clipTop - y
		y = c.clipTop
	}
	if x+w > c.clipRight+1 {
		w = c.clipRight + 1 - x
	}
	if y+h > c.clipBottom+1 {
		h = c.clipBottom + 1 - y
	}
	return x, y, w, h
}

// executeDstBlt draws a DstBlt directly into the framebuffer with full ROP3.
// Writes framebuffer and output buffer simultaneously (single pass, no read-back).
func (c *Client) executeDstBlt(s *orders.DstBltState) {
	if c.framebuf == nil {
		return
	}

	x := int(s.Left)
	y := int(s.Top)
	w := int(s.Width)
	h := int(s.Height)
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to framebuffer
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > c.framebuf.Width {
		w = c.framebuf.Width - x
	}
	if y+h > c.framebuf.Height {
		h = c.framebuf.Height - y
	}
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to active clip bounds
	x, y, w, h = c.clipRect(x, y, w, h)
	if w <= 0 || h <= 0 {
		return
	}

	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "DstBlt",
		slog.Int("x", x), slog.Int("y", y), slog.Int("w", w), slog.Int("h", h),
		slog.Int("rop", int(s.Rop)))

	rop := s.Rop
	fb := c.framebuf.Pixels
	fbStride := c.framebuf.Stride
	fbBaseRow := c.framebuf.Height - y - h
	copyBytes := w * 4

	// Prepare output buffer
	need := w * h * 4
	if cap(c.glyphRenderBuf) >= need {
		c.glyphRenderBuf = c.glyphRenderBuf[:need]
	} else {
		c.glyphRenderBuf = make([]byte, need)
	}

	// BCE: prove max indices in-bounds
	_ = fb[(fbBaseRow+h-1)*fbStride+x*4+copyBytes-1]
	_ = c.glyphRenderBuf[(h-1)*copyBytes+copyBytes-1]

	switch rop {
	case 0x00: // BLACKNESS
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				fb[fi] = 0
				fb[fi+1] = 0
				fb[fi+2] = 0
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = 0
				c.glyphRenderBuf[oi+1] = 0
				c.glyphRenderBuf[oi+2] = 0
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	case 0xFF: // WHITENESS
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				fb[fi] = 0xFF
				fb[fi+1] = 0xFF
				fb[fi+2] = 0xFF
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = 0xFF
				c.glyphRenderBuf[oi+1] = 0xFF
				c.glyphRenderBuf[oi+2] = 0xFF
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	default:
		// Generic ROP3: pat=0xFF, src=0xFF, dst from framebuffer
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				rr := orders.ApplyROP3(rop, 0xFF, 0xFF, fb[fi])
				rg := orders.ApplyROP3(rop, 0xFF, 0xFF, fb[fi+1])
				rb := orders.ApplyROP3(rop, 0xFF, 0xFF, fb[fi+2])
				fb[fi] = rr
				fb[fi+1] = rg
				fb[fi+2] = rb
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	}

	if fn := c.loadOnBitmap(); fn != nil {
		fn(&BitmapUpdate{
			X:            x,
			Y:            y,
			Width:        w,
			Height:       h,
			BitsPerPixel: 32,
			Data:         c.glyphRenderBuf,
		})
	}
}

// executePatBlt draws a PatBlt directly into the framebuffer with full ROP3 + brush.
// Writes framebuffer and output buffer simultaneously (single pass, no read-back).
func (c *Client) executePatBlt(s *orders.PatBltState) {
	if c.framebuf == nil {
		return
	}

	x := int(s.Left)
	y := int(s.Top)
	w := int(s.Width)
	h := int(s.Height)
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to framebuffer
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > c.framebuf.Width {
		w = c.framebuf.Width - x
	}
	if y+h > c.framebuf.Height {
		h = c.framebuf.Height - y
	}
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to active clip bounds
	x, y, w, h = c.clipRect(x, y, w, h)
	if w <= 0 || h <= 0 {
		return
	}

	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "PatBlt",
		slog.Int("x", x), slog.Int("y", y), slog.Int("w", w), slog.Int("h", h),
		slog.Int("rop", int(s.Rop)), slog.Int("style", int(s.BrushStyle)),
		slog.Int("fg", int(s.ForeColor)), slog.Int("bg", int(s.BackColor)))

	rop := s.Rop
	fb := c.framebuf.Pixels
	fbStride := c.framebuf.Stride
	fbBaseRow := c.framebuf.Height - y - h
	copyBytes := w * 4

	// Prepare output buffer
	need := w * h * 4
	if cap(c.glyphRenderBuf) >= need {
		c.glyphRenderBuf = c.glyphRenderBuf[:need]
	} else {
		c.glyphRenderBuf = make([]byte, need)
	}

	// BCE: prove max indices in-bounds
	_ = fb[(fbBaseRow+h-1)*fbStride+x*4+copyBytes-1]
	_ = c.glyphRenderBuf[(h-1)*copyBytes+copyBytes-1]

	// BLACKNESS/WHITENESS fast paths — no brush or dst read needed
	switch rop {
	case 0x00: // BLACKNESS
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				fb[fi] = 0
				fb[fi+1] = 0
				fb[fi+2] = 0
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = 0
				c.glyphRenderBuf[oi+1] = 0
				c.glyphRenderBuf[oi+2] = 0
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
		if fn := c.loadOnBitmap(); fn != nil {
			fn(&BitmapUpdate{
				X: x, Y: y, Width: w, Height: h,
				BitsPerPixel: 32, Data: c.glyphRenderBuf,
			})
		}
		return
	case 0xFF: // WHITENESS
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				fb[fi] = 0xFF
				fb[fi+1] = 0xFF
				fb[fi+2] = 0xFF
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = 0xFF
				c.glyphRenderBuf[oi+1] = 0xFF
				c.glyphRenderBuf[oi+2] = 0xFF
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
		if fn := c.loadOnBitmap(); fn != nil {
			fn(&BitmapUpdate{
				X: x, Y: y, Width: w, Height: h,
				BitsPerPixel: 32, Data: c.glyphRenderBuf,
			})
		}
		return
	}

	// Resolve brush (same logic as executeMem3Blt)
	fgR, fgG, fgB := orders.ColourToRGBA(s.ForeColor, c.serverBpp, c.palette())
	bgR, bgG, bgB := orders.ColourToRGBA(s.BackColor, c.serverBpp, c.palette())

	// BS_NULL (style=1): hollow brush, no drawing.
	if s.BrushStyle == 0x01 {
		return
	}

	// BS_SOLID (style=0): fill with foreground color.
	if s.BrushStyle == 0x00 {
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				pr := orders.ApplyROP3(rop, fgR, 0xFF, fb[fi])
				pg := orders.ApplyROP3(rop, fgG, 0xFF, fb[fi+1])
				pb := orders.ApplyROP3(rop, fgB, 0xFF, fb[fi+2])
				fb[fi] = pr
				fb[fi+1] = pg
				fb[fi+2] = pb
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = pr
				c.glyphRenderBuf[oi+1] = pg
				c.glyphRenderBuf[oi+2] = pb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
		if fn := c.loadOnBitmap(); fn != nil {
			fn(&BitmapUpdate{
				X: x, Y: y, Width: w, Height: h,
				BitsPerPixel: 32, Data: c.glyphRenderBuf,
			})
		}
		return
	}

	brushMono, brushColorData, colorBrush := c.resolveBrush(
		s.BrushStyle, s.BrushHatch, s.BrushExtra)
	brushOrgX := int(s.BrushOrgX)
	brushOrgY := int(s.BrushOrgY)

	if rop == 0xF0 && !colorBrush {
		// PATCOPY mono fast path — write pattern directly, no dst read
		// Mono brush: bit=1 → bg, bit=0 → fg (inverted per MS-RDPEGDI 2.2.2.2.1.2.3)
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			patRow := brushMono[(y+h-1-r-brushOrgY)&7]
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				if patRow&(0x80>>uint((x+px-brushOrgX)&7)) != 0 {
					fb[fi] = bgR
					fb[fi+1] = bgG
					fb[fi+2] = bgB
					c.glyphRenderBuf[oi] = bgR
					c.glyphRenderBuf[oi+1] = bgG
					c.glyphRenderBuf[oi+2] = bgB
				} else {
					fb[fi] = fgR
					fb[fi+1] = fgG
					fb[fi+2] = fgB
					c.glyphRenderBuf[oi] = fgR
					c.glyphRenderBuf[oi+1] = fgG
					c.glyphRenderBuf[oi+2] = fgB
				}
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	} else if rop == 0xF0 && colorBrush {
		// PATCOPY color brush fast path
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			brushRowBase := ((y + h - 1 - r - brushOrgY) & 7) * 32
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				bi := brushRowBase + ((x+px-brushOrgX)&7)*4
				fb[fi] = brushColorData[bi]
				fb[fi+1] = brushColorData[bi+1]
				fb[fi+2] = brushColorData[bi+2]
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = brushColorData[bi]
				c.glyphRenderBuf[oi+1] = brushColorData[bi+1]
				c.glyphRenderBuf[oi+2] = brushColorData[bi+2]
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	} else if colorBrush {
		// Generic ROP3 with color brush, src=0xFF
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			brushRowBase := ((y + h - 1 - r - brushOrgY) & 7) * 32
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				bi := brushRowBase + ((x+px-brushOrgX)&7)*4
				rr := orders.ApplyROP3(rop, brushColorData[bi], 0xFF, fb[fi])
				rg := orders.ApplyROP3(rop, brushColorData[bi+1], 0xFF, fb[fi+1])
				rb := orders.ApplyROP3(rop, brushColorData[bi+2], 0xFF, fb[fi+2])
				fb[fi] = rr
				fb[fi+1] = rg
				fb[fi+2] = rb
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	} else {
		// Generic ROP3 with mono brush, src=0xFF
		// Mono brush: bit=1 → bg, bit=0 → fg (inverted per MS-RDPEGDI 2.2.2.2.1.2.3)
		for r := 0; r < h; r++ {
			fbOff := (fbBaseRow+r)*fbStride + x*4
			outOff := r * copyBytes
			patRow := brushMono[(y+h-1-r-brushOrgY)&7]
			for px := 0; px < w; px++ {
				fi := fbOff + px*4
				oi := outOff + px*4
				var patR, patG, patB byte
				if patRow&(0x80>>uint((x+px-brushOrgX)&7)) != 0 {
					patR, patG, patB = bgR, bgG, bgB
				} else {
					patR, patG, patB = fgR, fgG, fgB
				}
				rr := orders.ApplyROP3(rop, patR, 0xFF, fb[fi])
				rg := orders.ApplyROP3(rop, patG, 0xFF, fb[fi+1])
				rb := orders.ApplyROP3(rop, patB, 0xFF, fb[fi+2])
				fb[fi] = rr
				fb[fi+1] = rg
				fb[fi+2] = rb
				fb[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	}

	if fn := c.loadOnBitmap(); fn != nil {
		fn(&BitmapUpdate{
			X:            x,
			Y:            y,
			Width:        w,
			Height:       h,
			BitsPerPixel: 32,
			Data:         c.glyphRenderBuf,
		})
	}
}

// executeScrBlt handles screen-to-screen blit via the framebuffer with full ROP3.
func (c *Client) executeScrBlt(s *orders.ScrBltState) {
	if c.framebuf == nil {
		return
	}
	w := int(s.Width)
	h := int(s.Height)
	if w <= 0 || h <= 0 {
		return
	}

	if s.Rop == 0xCC {
		// Clip to active clip bounds
		dstX0, dstY0 := int(s.Left), int(s.Top)
		srcX0, srcY0 := int(s.SrcLeft), int(s.SrcTop)
		nx, ny, nw, nh := c.clipRect(dstX0, dstY0, w, h)
		if nw <= 0 || nh <= 0 {
			return
		}
		srcX0 += nx - dstX0
		srcY0 += ny - dstY0

		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "ScrBlt",
			slog.Int("dx", nx), slog.Int("dy", ny), slog.Int("w", nw), slog.Int("h", nh),
			slog.Int("sx", srcX0), slog.Int("sy", srcY0), slog.Int("rop", int(s.Rop)))

		// SRCCOPY: CopyRect clips both rectangles as one and reports the region
		// it wrote, which is the part of the desktop that changed.
		c.scrBltBuf, nx, ny, nw, nh = c.framebuf.CopyRect(
			nx, ny,
			srcX0, srcY0,
			nw, nh, c.scrBltBuf)
		if nw <= 0 || nh <= 0 {
			return
		}

		if fn := c.loadOnBitmap(); fn != nil {
			fn(&BitmapUpdate{
				X:            nx,
				Y:            ny,
				Width:        nw,
				Height:       nh,
				BitsPerPixel: 32,
				Data:         c.scrBltBuf[:nw*nh*4],
			})
		}
		return
	}

	// Generic ROP3 path: read src region first (overlap safety), then apply per-pixel
	dstX := int(s.Left)
	dstY := int(s.Top)
	srcX := int(s.SrcLeft)
	srcY := int(s.SrcTop)

	// Clip dst to framebuffer
	if dstX < 0 {
		srcX -= dstX
		w += dstX
		dstX = 0
	}
	if dstY < 0 {
		srcY -= dstY
		h += dstY
		dstY = 0
	}
	if dstX+w > c.framebuf.Width {
		w = c.framebuf.Width - dstX
	}
	if dstY+h > c.framebuf.Height {
		h = c.framebuf.Height - dstY
	}
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to active clip bounds
	{
		nx, ny, nw, nh := c.clipRect(dstX, dstY, w, h)
		srcX += nx - dstX
		srcY += ny - dstY
		dstX, dstY, w, h = nx, ny, nw, nh
	}
	if w <= 0 || h <= 0 {
		return
	}

	// Read source into scratch before modifying destination (overlap safety)
	need := w * h * 4
	if cap(c.scrBltBuf) >= need {
		c.scrBltBuf = c.scrBltBuf[:need]
	} else {
		c.scrBltBuf = make([]byte, need)
	}
	c.framebuf.ReadRect(c.scrBltBuf, srcX, srcY, w, h)

	// Prepare output buffer
	if cap(c.glyphRenderBuf) >= need {
		c.glyphRenderBuf = c.glyphRenderBuf[:need]
	} else {
		c.glyphRenderBuf = make([]byte, need)
	}

	// Apply ROP3 per pixel: pat=0xFF, src from scratch, dst from framebuffer
	rop := s.Rop
	fb := c.framebuf.Pixels
	fbStride := c.framebuf.Stride
	fbBaseRow := c.framebuf.Height - dstY - h
	copyBytes := w * 4

	// BCE: prove max indices in-bounds
	_ = fb[(fbBaseRow+h-1)*fbStride+dstX*4+copyBytes-1]
	_ = c.scrBltBuf[(h-1)*copyBytes+copyBytes-1]
	_ = c.glyphRenderBuf[(h-1)*copyBytes+copyBytes-1]

	for r := 0; r < h; r++ {
		fbOff := (fbBaseRow+r)*fbStride + dstX*4
		bufOff := r * copyBytes
		for px := 0; px < w; px++ {
			fi := fbOff + px*4
			bi := bufOff + px*4
			rr := orders.ApplyROP3(rop, 0xFF, c.scrBltBuf[bi], fb[fi])
			rg := orders.ApplyROP3(rop, 0xFF, c.scrBltBuf[bi+1], fb[fi+1])
			rb := orders.ApplyROP3(rop, 0xFF, c.scrBltBuf[bi+2], fb[fi+2])
			fb[fi] = rr
			fb[fi+1] = rg
			fb[fi+2] = rb
			fb[fi+3] = 0xFF
			c.glyphRenderBuf[bi] = rr
			c.glyphRenderBuf[bi+1] = rg
			c.glyphRenderBuf[bi+2] = rb
			c.glyphRenderBuf[bi+3] = 0xFF
		}
	}

	if fn := c.loadOnBitmap(); fn != nil {
		fn(&BitmapUpdate{
			X:            dstX,
			Y:            dstY,
			Width:        w,
			Height:       h,
			BitsPerPixel: 32,
			Data:         c.glyphRenderBuf,
		})
	}
}

// executeMemBlt handles memory-to-screen blit from the bitmap cache with full ROP3.
// Writes to framebuffer and emits bitmap update in a single pass (no double-copy).
func (c *Client) executeMemBlt(s *orders.MemBltState) {
	if c.framebuf == nil {
		return
	}

	// Low byte of CacheID is the actual cache ID
	entry := c.bitmapCache.Get(int(s.CacheID&0xFF), int(s.CacheIndex))
	if entry == nil {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "MemBlt cache miss",
			slog.Int("cacheID", int(s.CacheID&0xFF)), slog.Int("cacheIndex", int(s.CacheIndex)),
			slog.Int("left", int(s.Left)), slog.Int("top", int(s.Top)),
			slog.Int("width", int(s.Width)), slog.Int("height", int(s.Height)))
		_ = c.RefreshRect(int(s.Left), int(s.Top), int(s.Width), int(s.Height))
		return
	}

	dstX := int(s.Left)
	dstY := int(s.Top)
	srcX := int(s.SrcLeft)
	srcY := int(s.SrcTop)
	w := int(s.Width)
	h := int(s.Height)

	// Clamp source rect to cached bitmap bounds
	if srcX < 0 {
		dstX -= srcX
		w += srcX
		srcX = 0
	}
	if srcY < 0 {
		dstY -= srcY
		h += srcY
		srcY = 0
	}
	if srcX+w > entry.Width {
		w = entry.Width - srcX
	}
	if srcY+h > entry.Height {
		h = entry.Height - srcY
	}
	// Clamp to framebuffer bounds
	if dstX < 0 {
		srcX -= dstX
		w += dstX
		dstX = 0
	}
	if dstY < 0 {
		srcY -= dstY
		h += dstY
		dstY = 0
	}
	if dstX+w > c.framebuf.Width {
		w = c.framebuf.Width - dstX
	}
	if dstY+h > c.framebuf.Height {
		h = c.framebuf.Height - dstY
	}
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to active clip bounds
	{
		nx, ny, nw, nh := c.clipRect(dstX, dstY, w, h)
		srcX += nx - dstX
		srcY += ny - dstY
		dstX, dstY, w, h = nx, ny, nw, nh
	}
	if w <= 0 || h <= 0 {
		return
	}

	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "MemBlt",
		slog.Int("dx", dstX), slog.Int("dy", dstY), slog.Int("w", w), slog.Int("h", h),
		slog.Int("sx", srcX), slog.Int("sy", srcY), slog.Int("rop", int(s.Rop)),
		slog.Int("cacheID", int(s.CacheID&0xFF)), slog.Int("cacheIdx", int(s.CacheIndex)),
		slog.Int("entryW", entry.Width), slog.Int("entryH", entry.Height))

	// Prepare output buffer for callback (reuse glyphRenderBuf)
	need := w * h * 4
	if cap(c.glyphRenderBuf) >= need {
		c.glyphRenderBuf = c.glyphRenderBuf[:need]
	} else {
		c.glyphRenderBuf = make([]byte, need)
	}

	// Both cache entry and framebuffer are bottom-up RGBA.
	// After clipping, all rows are in-range — no per-row checks needed.
	entryStride := entry.Width * 4
	copyBytes := w * 4
	cacheBaseRow := entry.Height - srcY - h
	fbStride := c.framebuf.Stride
	fbPixels := c.framebuf.Pixels
	fbBaseRow := c.framebuf.Height - dstY - h

	// BCE: prove max indices are in-bounds so the compiler eliminates per-iteration checks.
	_ = entry.Data[(cacheBaseRow+h-1)*entryStride+srcX*4+copyBytes-1]
	_ = fbPixels[(fbBaseRow+h-1)*fbStride+dstX*4+copyBytes-1]
	_ = c.glyphRenderBuf[(h-1)*copyBytes+copyBytes-1]

	rop := s.Rop
	if rop == 0xCC {
		// SRCCOPY fast path — bulk copy
		for r := 0; r < h; r++ {
			cacheOff := (cacheBaseRow+r)*entryStride + srcX*4
			fbOff := (fbBaseRow+r)*fbStride + dstX*4
			outOff := r * copyBytes
			src := entry.Data[cacheOff : cacheOff+copyBytes]
			copy(fbPixels[fbOff:fbOff+copyBytes], src)
			copy(c.glyphRenderBuf[outOff:outOff+copyBytes], src)
		}
	} else {
		// Generic ROP3: pat=0xFF, src from cache, dst from framebuffer
		for r := 0; r < h; r++ {
			cacheOff := (cacheBaseRow+r)*entryStride + srcX*4
			fbOff := (fbBaseRow+r)*fbStride + dstX*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				ci := cacheOff + px*4
				fi := fbOff + px*4
				oi := outOff + px*4
				rr := orders.ApplyROP3(rop, 0xFF, entry.Data[ci], fbPixels[fi])
				rg := orders.ApplyROP3(rop, 0xFF, entry.Data[ci+1], fbPixels[fi+1])
				rb := orders.ApplyROP3(rop, 0xFF, entry.Data[ci+2], fbPixels[fi+2])
				fbPixels[fi] = rr
				fbPixels[fi+1] = rg
				fbPixels[fi+2] = rb
				fbPixels[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	}

	if fn := c.loadOnBitmap(); fn != nil {
		fn(&BitmapUpdate{
			X:            dstX,
			Y:            dstY,
			Width:        w,
			Height:       h,
			BitsPerPixel: 32,
			Data:         c.glyphRenderBuf,
		})
	}
}

// emitDirtyRect reads a bounding box from the framebuffer and emits it as a BitmapUpdate.
func (c *Client) emitDirtyRect(x, y, w, h int) {
	onBitmapFn := c.loadOnBitmap()
	if onBitmapFn == nil || w <= 0 || h <= 0 {
		return
	}
	// Clamp to framebuffer bounds
	if x < 0 {
		w += x
		x = 0
	}
	if y < 0 {
		h += y
		y = 0
	}
	if x+w > c.framebuf.Width {
		w = c.framebuf.Width - x
	}
	if y+h > c.framebuf.Height {
		h = c.framebuf.Height - y
	}
	if w <= 0 || h <= 0 {
		return
	}
	need := w * h * 4
	if cap(c.scrBltBuf) >= need {
		c.scrBltBuf = c.scrBltBuf[:need]
	} else {
		c.scrBltBuf = make([]byte, need)
	}
	c.framebuf.ReadRect(c.scrBltBuf, x, y, w, h)
	onBitmapFn(&BitmapUpdate{
		X: x, Y: y, Width: w, Height: h,
		BitsPerPixel: 32,
		Data:         c.scrBltBuf[:need],
	})
}

// executeLineTo draws a line directly into the framebuffer.
func (c *Client) executeLineTo(s *orders.LineToState) {
	if c.framebuf == nil {
		return
	}
	x, y, w, h := orders.DrawLineTo(c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height, s, c.serverBpp, c.palette())
	c.emitDirtyRect(x, y, w, h)
}

// executePolyline draws connected line segments directly into the framebuffer.
func (c *Client) executePolyline(s *orders.PolylineState) {
	if c.framebuf == nil {
		return
	}
	var x, y, w, h int
	x, y, w, h, c.polyDeltaBuf = orders.DrawPolyline(
		c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height, s, c.polyDeltaBuf, c.serverBpp, c.palette())
	c.emitDirtyRect(x, y, w, h)
}

// executeEllipseSC draws a solid-color ellipse directly into the framebuffer.
func (c *Client) executeEllipseSC(s *orders.EllipseSCState) {
	if c.framebuf == nil {
		return
	}
	x, y, w, h := orders.DrawEllipseSC(c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height, s, c.serverBpp, c.palette())
	c.emitDirtyRect(x, y, w, h)
}

// executePolygonSC draws a solid-color filled polygon directly into the framebuffer.
func (c *Client) executePolygonSC(s *orders.PolygonSCState) {
	if c.framebuf == nil {
		return
	}
	var x, y, w, h int
	x, y, w, h, c.polyDeltaBuf = orders.DrawPolygonSC(
		c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height, s, c.polyDeltaBuf, c.serverBpp, c.palette())
	c.emitDirtyRect(x, y, w, h)
}

// executePolygonCB draws a brush-filled polygon directly into the framebuffer.
func (c *Client) executePolygonCB(s *orders.PolygonCBState) {
	if c.framebuf == nil {
		return
	}

	fgR, fgG, fgB := orders.ColourToRGBA(s.ForeColor, c.serverBpp, c.palette())
	bgR, bgG, bgB := orders.ColourToRGBA(s.BackColor, c.serverBpp, c.palette())

	if s.BrushStyle == 0x01 { // BS_NULL
		return
	}

	brushMono, brushColorData, colorBrush := c.resolveBrush(
		s.BrushStyle, s.BrushHatch, s.BrushExtra)

	var x, y, w, h int
	x, y, w, h, c.polyDeltaBuf = orders.DrawPolygonCB(
		c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height, s, c.polyDeltaBuf, c.serverBpp,
		brushMono, brushColorData, colorBrush,
		fgR, fgG, fgB, bgR, bgG, bgB,
		int(s.BrushOrgX), int(s.BrushOrgY), s.Rop2)
	c.emitDirtyRect(x, y, w, h)
}

// executeEllipseCB draws a brush-filled ellipse directly into the framebuffer.
func (c *Client) executeEllipseCB(s *orders.EllipseCBState) {
	if c.framebuf == nil {
		return
	}

	fgR, fgG, fgB := orders.ColourToRGBA(s.ForeColor, c.serverBpp, c.palette())
	bgR, bgG, bgB := orders.ColourToRGBA(s.BackColor, c.serverBpp, c.palette())

	if s.BrushStyle == 0x01 { // BS_NULL
		return
	}

	brushMono, brushColorData, colorBrush := c.resolveBrush(
		s.BrushStyle, s.BrushHatch, s.BrushExtra)

	x, y, w, h := orders.DrawEllipseCB(
		c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height, s, c.serverBpp,
		brushMono, brushColorData, colorBrush,
		fgR, fgG, fgB, bgR, bgG, bgB,
		int(s.BrushOrgX), int(s.BrushOrgY), s.Rop2)
	c.emitDirtyRect(x, y, w, h)
}

// resolveBrush resolves a brush from style/hatch/extra into mono pattern, color data, and type flag.
func (c *Client) resolveBrush(style, hatch uint8, extra [7]byte) (brushMono [8]byte, brushColorData [256]byte, colorBrush bool) {
	if style&0x80 != 0 {
		cached := c.brushCache.Get(hatch)
		if cached != nil {
			if cached.Mono {
				brushMono = cached.MonoData
			} else {
				brushColorData = cached.Data
				colorBrush = true
			}
		} else {
			brushMono = [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
		}
	} else if style == 0x03 {
		brushMono[7] = hatch
		for i := range 7 {
			brushMono[6-i] = extra[i]
		}
	} else if style == 0x02 {
		if int(hatch) < len(orders.HatchPatterns) {
			brushMono = orders.HatchPatterns[hatch]
		} else {
			brushMono = [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
		}
	} else {
		brushMono = [8]byte{0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}
	}
	return
}

// executeSaveBitmap handles the SaveBitmap/DesktopSave primary order.
// Action 0 saves a framebuffer rectangle to cache; action 1 restores it.
func (c *Client) executeSaveBitmap(s *orders.SaveBitmapState) {
	if c.framebuf == nil || c.desktopSaveBuf == nil {
		return
	}

	left := int(s.Left)
	top := int(s.Top)
	right := int(s.Right)
	bottom := int(s.Bottom)

	c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "SaveBitmap",
		slog.Int("action", int(s.Action)), slog.Int("offset", int(s.Offset)),
		slog.Int("left", left), slog.Int("top", top),
		slog.Int("right", right), slog.Int("bottom", bottom))

	if s.Action == 0 {
		// Save: copy framebuffer region into desktop cache
		c.desktopSaveBuf.Save(s.Offset, left, top, right, bottom,
			c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height)
	} else {
		// Restore: copy desktop cache back into framebuffer
		x, y, w, h := c.desktopSaveBuf.Restore(s.Offset, left, top, right, bottom,
			c.framebuf.Pixels, c.framebuf.Width, c.framebuf.Height)
		if w > 0 && h > 0 {
			c.emitDirtyRect(x, y, w, h)
		}
	}
}

// executeMem3Blt handles memory-to-screen blit with ternary ROP from the bitmap cache.
func (c *Client) executeMem3Blt(s *orders.Mem3BltState) {
	if c.framebuf == nil {
		return
	}

	entry := c.bitmapCache.Get(int(s.CacheID&0xFF), int(s.CacheIndex))
	if entry == nil {
		c.logPdu.LogAttrs(context.Background(), slog.LevelWarn, "Mem3Blt cache miss",
			slog.Int("cacheID", int(s.CacheID&0xFF)), slog.Int("cacheIndex", int(s.CacheIndex)),
			slog.Int("left", int(s.Left)), slog.Int("top", int(s.Top)),
			slog.Int("width", int(s.Width)), slog.Int("height", int(s.Height)))
		return
	}

	dstX := int(s.Left)
	dstY := int(s.Top)
	srcX := int(s.SrcLeft)
	srcY := int(s.SrcTop)
	w := int(s.Width)
	h := int(s.Height)

	// Clamp source rect to cached bitmap bounds
	if srcX < 0 {
		dstX -= srcX
		w += srcX
		srcX = 0
	}
	if srcY < 0 {
		dstY -= srcY
		h += srcY
		srcY = 0
	}
	if srcX+w > entry.Width {
		w = entry.Width - srcX
	}
	if srcY+h > entry.Height {
		h = entry.Height - srcY
	}
	if dstX < 0 {
		srcX -= dstX
		w += dstX
		dstX = 0
	}
	if dstY < 0 {
		srcY -= dstY
		h += dstY
		dstY = 0
	}
	if dstX+w > c.framebuf.Width {
		w = c.framebuf.Width - dstX
	}
	if dstY+h > c.framebuf.Height {
		h = c.framebuf.Height - dstY
	}
	if w <= 0 || h <= 0 {
		return
	}

	// Clip to active clip bounds
	{
		nx, ny, nw, nh := c.clipRect(dstX, dstY, w, h)
		srcX += nx - dstX
		srcY += ny - dstY
		dstX, dstY, w, h = nx, ny, nw, nh
	}
	if w <= 0 || h <= 0 {
		return
	}

	rop := s.Rop
	fgR, fgG, fgB := orders.ColourToRGBA(s.ForeColor, c.serverBpp, c.palette())
	bgR, bgG, bgB := orders.ColourToRGBA(s.BackColor, c.serverBpp, c.palette())

	// Resolve brush: monochrome pattern, color cache, or solid.
	var brushMono [8]byte        // monochrome 8x8 pattern (bit=1 → bg, 0 → fg)
	var brushColorData [256]byte // color 8x8 RGBA (stack-local, avoids pointer chase)
	colorBrush := false
	solidBrush := false // true = use fg directly as pattern (BS_SOLID)

	if s.BrushStyle == 0x00 {
		// BS_SOLID: pattern = fg for all pixels
		solidBrush = true
	} else if s.BrushStyle == 0x01 {
		// BS_NULL: hollow brush — no pattern fill (rare in Mem3Blt, treat as solid fg)
		solidBrush = true
	} else if s.BrushStyle&0x80 != 0 {
		// Cached brush — BrushHatch is cache entry index
		cached := c.brushCache.Get(s.BrushHatch)
		if cached != nil {
			if cached.Mono {
				brushMono = cached.MonoData
			} else {
				brushColorData = cached.Data
				colorBrush = true
			}
		} else {
			// Cache miss → solid forecolor
			solidBrush = true
		}
	} else if s.BrushStyle == 0x03 {
		// RDP4 brush: reverse byte order (MS-RDPEGDI 2.2.2.2.1.2.3)
		brushMono[7] = s.BrushHatch
		for i := range 7 {
			brushMono[6-i] = s.BrushExtra[i]
		}
	} else if s.BrushStyle == 0x02 {
		// Hatch pattern
		if int(s.BrushHatch) < len(orders.HatchPatterns) {
			brushMono = orders.HatchPatterns[s.BrushHatch]
		} else {
			solidBrush = true
		}
	} else {
		// Unknown style → treat as solid fg
		solidBrush = true
	}
	brushOrgX := int(s.BrushOrgX)
	brushOrgY := int(s.BrushOrgY)

	// Prepare output buffer
	need := w * h * 4
	if cap(c.glyphRenderBuf) >= need {
		c.glyphRenderBuf = c.glyphRenderBuf[:need]
	} else {
		c.glyphRenderBuf = make([]byte, need)
	}

	entryStride := entry.Width * 4
	copyBytes := w * 4
	cacheBaseRow := entry.Height - srcY - h
	fbStride := c.framebuf.Stride
	fbPixels := c.framebuf.Pixels
	fbBaseRow := c.framebuf.Height - dstY - h

	// BCE: prove max indices are in-bounds so the compiler eliminates per-iteration checks.
	maxCacheIdx := (cacheBaseRow+h-1)*entryStride + srcX*4 + copyBytes - 1
	maxFbIdx := (fbBaseRow+h-1)*fbStride + dstX*4 + copyBytes - 1
	maxOutIdx := (h-1)*copyBytes + copyBytes - 1
	_ = entry.Data[maxCacheIdx]
	_ = fbPixels[maxFbIdx]
	_ = c.glyphRenderBuf[maxOutIdx]

	if rop == 0xCC {
		// SRCCOPY fast path — same as MemBlt
		for r := 0; r < h; r++ {
			cacheOff := (cacheBaseRow+r)*entryStride + srcX*4
			fbOff := (fbBaseRow+r)*fbStride + dstX*4
			outOff := r * copyBytes
			src := entry.Data[cacheOff : cacheOff+copyBytes]
			copy(fbPixels[fbOff:fbOff+copyBytes], src)
			copy(c.glyphRenderBuf[outOff:outOff+copyBytes], src)
		}
	} else if solidBrush {
		// Solid brush: use fg as pattern for all pixels
		for r := 0; r < h; r++ {
			cacheOff := (cacheBaseRow+r)*entryStride + srcX*4
			fbOff := (fbBaseRow+r)*fbStride + dstX*4
			outOff := r * copyBytes
			for px := 0; px < w; px++ {
				ci := cacheOff + px*4
				fi := fbOff + px*4
				oi := outOff + px*4
				srcR, srcG, srcB := entry.Data[ci], entry.Data[ci+1], entry.Data[ci+2]
				dstR, dstG, dstB := fbPixels[fi], fbPixels[fi+1], fbPixels[fi+2]
				rr := orders.ApplyROP3(rop, fgR, srcR, dstR)
				rg := orders.ApplyROP3(rop, fgG, srcG, dstG)
				rb := orders.ApplyROP3(rop, fgB, srcB, dstB)
				fbPixels[fi] = rr
				fbPixels[fi+1] = rg
				fbPixels[fi+2] = rb
				fbPixels[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	} else if colorBrush {
		// Color brush ROP3: sample RGBA directly from stack-local brush copy
		for r := 0; r < h; r++ {
			cacheOff := (cacheBaseRow+r)*entryStride + srcX*4
			fbOff := (fbBaseRow+r)*fbStride + dstX*4
			outOff := r * copyBytes
			brushRowBase := ((dstY + h - 1 - r - brushOrgY) & 7) * 32 // screenRow * 8 pixels * 4 bytes
			for px := 0; px < w; px++ {
				ci := cacheOff + px*4
				fi := fbOff + px*4
				oi := outOff + px*4
				srcR, srcG, srcB := entry.Data[ci], entry.Data[ci+1], entry.Data[ci+2]
				dstR, dstG, dstB := fbPixels[fi], fbPixels[fi+1], fbPixels[fi+2]
				bi := brushRowBase + ((dstX+px-brushOrgX)&7)*4
				patR, patG, patB := brushColorData[bi], brushColorData[bi+1], brushColorData[bi+2]
				rr := orders.ApplyROP3(rop, patR, srcR, dstR)
				rg := orders.ApplyROP3(rop, patG, srcG, dstG)
				rb := orders.ApplyROP3(rop, patB, srcB, dstB)
				fbPixels[fi] = rr
				fbPixels[fi+1] = rg
				fbPixels[fi+2] = rb
				fbPixels[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	} else {
		// Monochrome brush ROP3: bit=1 → bg, bit=0 → fg (inverted per MS-RDPEGDI 2.2.2.2.1.2.3)
		for r := 0; r < h; r++ {
			cacheOff := (cacheBaseRow+r)*entryStride + srcX*4
			fbOff := (fbBaseRow+r)*fbStride + dstX*4
			outOff := r * copyBytes
			patRow := brushMono[(dstY+h-1-r-brushOrgY)&7]
			for px := 0; px < w; px++ {
				ci := cacheOff + px*4
				fi := fbOff + px*4
				oi := outOff + px*4
				srcR, srcG, srcB := entry.Data[ci], entry.Data[ci+1], entry.Data[ci+2]
				dstR, dstG, dstB := fbPixels[fi], fbPixels[fi+1], fbPixels[fi+2]
				var patR, patG, patB byte
				if patRow&(0x80>>uint((dstX+px-brushOrgX)&7)) != 0 {
					patR, patG, patB = bgR, bgG, bgB
				} else {
					patR, patG, patB = fgR, fgG, fgB
				}
				rr := orders.ApplyROP3(rop, patR, srcR, dstR)
				rg := orders.ApplyROP3(rop, patG, srcG, dstG)
				rb := orders.ApplyROP3(rop, patB, srcB, dstB)
				fbPixels[fi] = rr
				fbPixels[fi+1] = rg
				fbPixels[fi+2] = rb
				fbPixels[fi+3] = 0xFF
				c.glyphRenderBuf[oi] = rr
				c.glyphRenderBuf[oi+1] = rg
				c.glyphRenderBuf[oi+2] = rb
				c.glyphRenderBuf[oi+3] = 0xFF
			}
		}
	}

	if fn := c.loadOnBitmap(); fn != nil {
		fn(&BitmapUpdate{
			X:            dstX,
			Y:            dstY,
			Width:        w,
			Height:       h,
			BitsPerPixel: 32,
			Data:         c.glyphRenderBuf,
		})
	}
}

// handlePointerNull notifies the callback to hide the cursor.
// handlePaletteUpdate processes a palette update (MS-RDPBCGR 2.2.9.1.1.3.1.1).
// Format: pad(2) + numColors(u16) + pad(2) + RGB entries (3 bytes each).
// MS-RDPBCGR 2.2.9.1.1.3.1.1 TS_UPDATE_PALETTE_DATA.
func (c *Client) handlePaletteUpdate(data []byte) {
	if len(data) < 6 {
		return
	}
	nColors := int(binary.LittleEndian.Uint16(data[2:4]))
	off := 6
	if off+nColors*3 > len(data) {
		nColors = (len(data) - off) / 3
	}
	if c.framebuf != nil {
		for i := 0; i < nColors && i < 256; i++ {
			c.framebuf.Palette[i] = [3]byte{data[off], data[off+1], data[off+2]}
			off += 3
		}
		c.logPdu.LogAttrs(context.Background(), slog.LevelDebug, "palette update", slog.Int("colors", nColors))
	}
}

func (c *Client) handlePointerNull() {
	if fn := c.loadOnPointer(); fn != nil {
		fn(&PointerUpdate{Type: PointerNull})
	}
}

// handlePointerDefault notifies the callback to restore the default OS cursor.
func (c *Client) handlePointerDefault() {
	if fn := c.loadOnPointer(); fn != nil {
		fn(&PointerUpdate{Type: PointerDefault})
	}
}

// handlePointerColor decodes a 24bpp color pointer update, caches it, and notifies.
func (c *Client) handlePointerColor(data []byte) {
	pu, buf, err := pointer.DecodeColorPointer(c.logPtr, c.pointerBuf, data)
	if err != nil {
		c.logPtr.LogAttrs(context.Background(), slog.LevelError, "pointer color decode failed", slog.Any("err", err))
		return
	}
	c.pointerBuf = buf
	c.cacheAndNotifyPointer(&pu)
}

// handlePointerNew decodes a variable-bpp pointer update, caches it, and notifies.
func (c *Client) handlePointerNew(data []byte) {
	pu, buf, err := pointer.DecodeNewPointer(c.logPtr, c.pointerBuf, data)
	if err != nil {
		c.logPtr.LogAttrs(context.Background(), slog.LevelError, "pointer new decode failed", slog.Any("err", err))
		return
	}
	c.pointerBuf = buf
	c.cacheAndNotifyPointer(&pu)
}

// handlePointerLarge decodes a large pointer update (u32 lengths), caches it, and notifies.
func (c *Client) handlePointerLarge(data []byte) {
	pu, buf, err := pointer.DecodeLargePointer(c.logPtr, c.pointerBuf, data)
	if err != nil {
		c.logPtr.LogAttrs(context.Background(), slog.LevelError, "pointer large decode failed", slog.Any("err", err))
		return
	}
	c.pointerBuf = buf
	c.cacheAndNotifyPointer(&pu)
}

// handlePointerCached looks up a cached pointer by index and notifies.
func (c *Client) handlePointerCached(data []byte) {
	idx, err := pointer.DecodeCached(data)
	if err != nil {
		c.logPtr.LogAttrs(context.Background(), slog.LevelError, "pointer cached decode failed", slog.Any("err", err))
		return
	}
	if int(idx) < len(c.pointerCache) && c.pointerCache[idx] != nil {
		if fn := c.loadOnPointer(); fn != nil {
			fn(c.pointerCache[idx])
		}
	} else {
		if fn := c.loadOnPointer(); fn != nil {
			fn(&PointerUpdate{Type: PointerCached, CacheIndex: idx})
		}
	}
}

// cacheAndNotifyPointer stores an owned copy of the pointer RGBA data in the
// cache (since pointerBuf is reused) and notifies the callback.
func (c *Client) cacheAndNotifyPointer(pu *pointer.PointerUpdate) {
	update := &PointerUpdate{
		Type:       PointerShape,
		CacheIndex: pu.CacheIndex,
		HotSpotX:   pu.HotSpotX,
		HotSpotY:   pu.HotSpotY,
		Width:      pu.Width,
		Height:     pu.Height,
		Data:       make([]byte, len(pu.Data)),
	}
	copy(update.Data, pu.Data)
	if len(pu.Invert) > 0 {
		update.Invert = make([]bool, len(pu.Invert))
		copy(update.Invert, pu.Invert)
	}

	if int(pu.CacheIndex) < len(c.pointerCache) {
		c.pointerCache[pu.CacheIndex] = update
	}
	if fn := c.loadOnPointer(); fn != nil {
		fn(update)
	}
}

// handleSlowPathPointer dispatches slow-path pointer PDUs (PDUType2Pointer).
// Wire: messageType(u16) + pad(u16) + pointer data.
func (c *Client) handleSlowPathPointer(data []byte) {
	if len(data) < 4 {
		return
	}
	msgType := binary.LittleEndian.Uint16(data[0:2])
	payload := data[4:]

	switch msgType {
	case pointer.MsgPtrSystem:
		sysType, err := pointer.DecodeSystem(payload)
		if err != nil {
			return
		}
		switch sysType {
		case pointer.SystemPtrNull:
			c.handlePointerNull()
		default:
			c.handlePointerDefault()
		}
	case pointer.MsgPtrColor:
		c.handlePointerColor(payload)
	case pointer.MsgPtrNew:
		c.handlePointerNew(payload)
	case pointer.MsgPtrLarge:
		c.handlePointerLarge(payload)
	case pointer.MsgPtrCached:
		c.handlePointerCached(payload)
	case pointer.MsgPtrPosition:
		// Server-side position update — we don't track this
	}
}

// registerChannelHandler registers a handler for a named static virtual channel.
// The handler receives the channel ID and payload (after CHANNEL_PDU_HEADER is stripped).
func (c *Client) registerChannelHandler(name string, handler func(uint16, []byte)) {
	if c.channelHandlers == nil {
		c.channelHandlers = make(map[string]func(uint16, []byte))
	}
	c.channelHandlers[name] = handler
}

// handleVirtualChannelData dispatches data received on a virtual channel.
// Strips the CHANNEL_PDU_HEADER (8 bytes: totalLength u32 + flags u32),
// reassembles chunked data, and delivers the complete payload to the
// registered handler. Data is already decrypted by decryptSlowPath.
func (c *Client) handleVirtualChannelData(channelID uint16, data []byte) {
	name := c.channelMap[channelID]
	if name == "" {
		c.log.LogAttrs(context.Background(), slog.LevelWarn, "VC data on unmapped channel", slog.Int("channelID", int(channelID)), slog.Int("bytes", len(data)))
		return
	}
	handler := c.channelHandlers[name]
	if handler == nil {
		c.log.LogAttrs(context.Background(), slog.LevelWarn, "VC data but no handler registered", slog.String("channel", name), slog.Int("channelID", int(channelID)))
		return
	}
	// Security header already stripped and decrypted by decryptSlowPath.

	// CHANNEL_PDU_HEADER: totalLength(4) + flags(4)
	if len(data) < 8 {
		return
	}

	const (
		channelFlagFirst uint32 = 0x00000001
		channelFlagLast  uint32 = 0x00000002
	)

	flags := binary.LittleEndian.Uint32(data[4:8])
	chunk := data[8:]

	if flags&channelFlagFirst != 0 && flags&channelFlagLast != 0 {
		// Single complete PDU — no reassembly needed (common case)
		if old, exists := c.vcReassembly[channelID]; exists {
			c.vcReassemblyTotal -= len(old)
			delete(c.vcReassembly, channelID)
		}
		handler(channelID, chunk)
		return
	}

	if flags&channelFlagFirst != 0 {
		// Start of multi-chunk sequence. Cap pre-allocation to avoid
		// OOM from a malformed totalLength value (untrusted server data).
		totalLen := binary.LittleEndian.Uint32(data[0:4])
		const maxVCReassembly = 64 * 1024 * 1024        // 64 MB per channel
		const maxVCReassemblyGlobal = 256 * 1024 * 1024 // 256 MB total
		if totalLen > maxVCReassembly {
			c.log.LogAttrs(context.Background(), slog.LevelWarn, "VC reassembly totalLen exceeds limit, dropping",
				slog.String("channel", name), slog.Int("totalLen", int(totalLen)))
			return
		}
		if c.vcReassemblyTotal+int(totalLen) > maxVCReassemblyGlobal {
			c.log.LogAttrs(context.Background(), slog.LevelWarn, "VC reassembly global limit exceeded, dropping",
				slog.String("channel", name), slog.Int("total", c.vcReassemblyTotal), slog.Int("totalLen", int(totalLen)))
			return
		}
		// Evict any stale buffer for this channel before starting a new one.
		if old, exists := c.vcReassembly[channelID]; exists {
			c.vcReassemblyTotal -= len(old)
		}
		buf := make([]byte, 0, totalLen)
		buf = append(buf, chunk...)
		c.vcReassembly[channelID] = buf
		c.vcReassemblyTotal += len(buf)
		return
	}

	// Middle or last chunk — append to reassembly buffer
	buf, ok := c.vcReassembly[channelID]
	if !ok {
		c.log.LogAttrs(context.Background(), slog.LevelWarn, "VC chunk without FIRST, dropping", slog.String("channel", name), util.Hex8("flags", flags))
		return
	}
	oldLen := len(buf)
	buf = append(buf, chunk...)
	c.vcReassemblyTotal += len(buf) - oldLen

	if flags&channelFlagLast != 0 {
		c.vcReassemblyTotal -= len(buf)
		delete(c.vcReassembly, channelID)
		handler(channelID, buf)
	} else {
		c.vcReassembly[channelID] = buf
	}
}

// vcChunkSize is the maximum virtual channel chunk size (MS-RDPBCGR 2.2.1.3.2).
// Data larger than this must be split across multiple CHANNEL_PDU_HEADER packets.
const vcChunkSize = 1600

// maxFragReassembly is the maximum size of a fast-path fragment reassembly buffer.
// Prevents unbounded memory growth from a server streaming FragNext without FragLast.
const maxFragReassembly = 64 * 1024 * 1024 // 64 MB

// sendChannelData sends data on a named static virtual channel.
// Prepends CHANNEL_PDU_HEADER and wraps in MCS/X.224/TPKT.
// Data larger than vcChunkSize is split into multiple chunks per MS-RDPBCGR 2.2.6.1.
func (c *Client) sendChannelData(name string, data []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	// Look up channel ID
	var channelID uint16
	for id, n := range c.channelMap {
		if n == name {
			channelID = id
			break
		}
	}
	if channelID == 0 {
		return fmt.Errorf("channel %q not found", name)
	}
	const (
		channelFlagFirst        uint32 = 0x00000001
		channelFlagLast         uint32 = 0x00000002
		channelFlagShowProtocol uint32 = 0x00000010
	)

	showProto := c.channelOpts[channelID]&mcs.ChannelOptionShowProtocol != 0
	totalLen := uint32(len(data))

	for off := 0; off < len(data); {
		end := min(off+vcChunkSize, len(data))
		chunk := data[off:end]

		// CHANNEL_PDU_HEADER flags
		var flags uint32
		if off == 0 {
			flags |= channelFlagFirst
		}
		if end == len(data) {
			flags |= channelFlagLast
		}
		if showProto {
			flags |= channelFlagShowProtocol
		}

		// CHANNEL_PDU_HEADER: totalLength(4) + flags(4) + chunk
		pdu := make([]byte, 8+len(chunk))
		binary.LittleEndian.PutUint32(pdu[0:4], totalLen)
		binary.LittleEndian.PutUint32(pdu[4:8], flags)
		copy(pdu[8:], chunk)

		var payload []byte
		if c.crypto != nil {
			payload = c.crypto.Encrypt(pdu, sec.Encrypt)
		} else {
			payload = pdu
		}

		mcsData := mcs.EncodeSendDataRequest(c.userChannelID, channelID, payload)
		if err := c.tpktConn.Write(x224.EncodeDataTPDU(mcsData)); err != nil {
			return err
		}
		off = end
	}
	return nil
}

// handleFastPathBitmap decodes a fast-path bitmap update and delivers rects.
func (c *Client) handleFastPathBitmap(data []byte) {
	rects, err := pdu.DecodeFastPathBitmapUpdate(data)
	if err != nil {
		c.logFp.LogAttrs(context.Background(), slog.LevelError, "fast-path bitmap decode error", slog.Any("err", err))
		return
	}
	c.processBitmapRects(rects)
}

// processBitmapRects decompresses and delivers bitmap rectangles to the callback.
// Shared by slow-path and fast-path bitmap update handlers.
// Uses a single stack-allocated BitmapUpdate reused per iteration (callback is synchronous).
func (c *Client) processBitmapRects(rects []pdu.BitmapData) {
	onBitmapFn := c.loadOnBitmap()
	if onBitmapFn == nil {
		return
	}

	// Bracket bitmap batch with beginPaint/endPaint so the display renders
	// only after all rects are applied (prevents flicker during FullWindowDrag).
	c.beginPaint()
	defer c.endPaint()

	ctx := context.Background()
	tracing := c.logFp.Enabled(ctx, LevelTrace)
	var batchStart, t0 time.Time
	var decompTotal, fbTotal, cbTotal time.Duration
	if tracing {
		batchStart = time.Now()
	}

	var update BitmapUpdate
	for i := range rects {
		r := &rects[i]
		data := r.Data
		bpp := int(r.BitsPerPixel)
		isCompressed := r.Flags&pdu.BitmapCompression != 0

		c.logFp.LogAttrs(ctx, slog.LevelDebug, "bitmap rect",
			slog.Int("i", i),
			slog.Int("destL", int(r.DestLeft)), slog.Int("destT", int(r.DestTop)),
			slog.Int("destR", int(r.DestRight)), slog.Int("destB", int(r.DestBottom)),
			slog.Int("W", int(r.Width)), slog.Int("H", int(r.Height)),
			slog.Int("bpp", bpp), slog.Int("flags", int(r.Flags)),
			slog.Int("dataLen", len(data)))

		if isCompressed {
			if tracing {
				t0 = time.Now()
			}
			var err error
			if bpp == 32 {
				// 32 bpp uses RDP 6.0 Planar Codec — no TS_CD_HEADER.
				c.decompBuf, err = rle.DecompressPlanar(c.decompBuf, int(r.Width), int(r.Height), data)
			} else {
				rleData := data
				// Strip TS_CD_HEADER (8 bytes) if present and use compressedSize
				// from the header (MS-RDPBCGR 2.2.9.1.1.3.1.2.2).
				if r.Flags&pdu.NoBitmapCompressionHdr == 0 && len(data) > 8 {
					compressedSize := int(binary.LittleEndian.Uint16(data[2:4]))
					rleData = data[8:]
					if compressedSize > 0 && compressedSize < len(rleData) {
						rleData = rleData[:compressedSize]
					}
				}
				c.decompBuf, err = rle.DecompressInto(c.decompBuf, int(r.Width), int(r.Height), bpp, rleData)
			}
			if tracing {
				decompTotal += time.Since(t0)
			}
			if err != nil {
				c.logFp.LogAttrs(ctx, slog.LevelError, "bitmap decompression failed", slog.Any("err", err))
				continue
			}
			data = c.decompBuf
		} else if bpp == 32 {
			// Uncompressed rows are bottom-up on the wire, like the framebuffer and
			// the decompressors' output (MS-RDPBCGR 2.2.9.1.1.3.1.2.2): only the
			// pixel order changes, BGRX to RGBA.
			w := int(r.Width)
			h := int(r.Height)
			need := w * h * 4
			if cap(c.decompBuf) < need {
				c.decompBuf = make([]byte, need)
			} else {
				c.decompBuf = c.decompBuf[:need]
			}
			for si := 0; si+3 < len(data) && si+3 < need; si += 4 {
				c.decompBuf[si] = data[si+2]   // R
				c.decompBuf[si+1] = data[si+1] // G
				c.decompBuf[si+2] = data[si]   // B
				c.decompBuf[si+3] = 0xFF       // A
			}
			data = c.decompBuf
		}
		// Other uncompressed depths are bottom-up as well and need no conversion
		// here: the framebuffer reads them in place.

		// Crop bitmap to destination rect (MS-RDPBCGR 2.2.9.1.1.3.1.2.2):
		// Width/Height are the bitmap data dimensions (stride), while
		// DestLeft..DestRight / DestTop..DestBottom define the screen area.
		cx := int(r.DestRight) - int(r.DestLeft) + 1
		cy := int(r.DestBottom) - int(r.DestTop) + 1
		bmpW := int(r.Width)
		bmpH := int(r.Height)
		if cx > bmpW {
			cx = bmpW
		}
		if cy > bmpH {
			cy = bmpH
		}
		if cx <= 0 || cy <= 0 {
			continue
		}

		// Write to framebuffer BEFORE cropping — WriteRectBpp handles bmpW
		// stride natively, reading only cx pixels per bmpW-wide row.
		if c.framebuf != nil {
			if tracing {
				t0 = time.Now()
			}
			c.framebuf.WriteRectBpp(int(r.DestLeft), int(r.DestTop), cx, cy, bpp, bmpW, data)
			if tracing {
				fbTotal += time.Since(t0)
			}
		}

		// 8bpp data is palette-indexed; read back RGBA from framebuffer
		// which already did the palette lookup in WriteRectBpp.
		if bpp == 8 && c.framebuf != nil {
			if tracing {
				t0 = time.Now()
			}
			c.onBitmapFromFB(int(r.DestLeft), int(r.DestTop), cx, cy)
			if tracing {
				cbTotal += time.Since(t0)
			}
			continue
		}

		// Crop bitmap for the OnBitmap callback which expects compact rows.
		if cx < bmpW {
			bytesPP := bppToBytes(bpp)
			if bytesPP > 0 {
				srcStride := bmpW * bytesPP
				dstStride := cx * bytesPP
				for row := 1; row < cy; row++ {
					copy(data[row*dstStride:row*dstStride+dstStride], data[row*srcStride:row*srcStride+dstStride])
				}
				data = data[:cy*dstStride]
			}
		} else if cy < bmpH {
			bytesPP := bppToBytes(bpp)
			if bytesPP > 0 {
				data = data[:cy*bmpW*bytesPP]
			}
		}

		if tracing {
			t0 = time.Now()
		}
		update = BitmapUpdate{
			X:            int(r.DestLeft),
			Y:            int(r.DestTop),
			Width:        cx,
			Height:       cy,
			BitsPerPixel: bpp,
			IsCompressed: false,
			Data:         data,
		}
		onBitmapFn(&update)
		if tracing {
			cbTotal += time.Since(t0)
		}
	}

	if tracing {
		c.logFp.LogAttrs(ctx, LevelTrace, "bitmap batch",
			slog.Int("rects", len(rects)),
			slog.Duration("decompress", decompTotal),
			slog.Duration("framebuf", fbTotal),
			slog.Duration("callback", cbTotal),
			slog.Duration("total", time.Since(batchStart)))
	}
}

// State returns the current connection state
func (c *Client) State() ConnectionState {
	c.stateMu.RLock()
	defer c.stateMu.RUnlock()
	return c.state
}

func (c *Client) setState(state ConnectionState) {
	c.stateMu.Lock()
	c.state = state
	c.stateMu.Unlock()
}

// callback loaders — read under cbMu.RLock for concurrent access from any goroutine.

func (c *Client) loadOnBitmap() func(*BitmapUpdate) {
	c.cbMu.RLock()
	fn := c.onBitmap
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnStridedBitmap() func(x, y, w, h int, data []byte, stride int) {
	c.cbMu.RLock()
	fn := c.onStridedBitmap
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnH264Frame() func(*egfx.H264Frame) {
	c.cbMu.RLock()
	fn := c.onH264Frame
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnH264Texture() func(egfx.H264TextureUpdate) {
	c.cbMu.RLock()
	fn := c.onH264Texture
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnH264Drop() func(uint16) {
	c.cbMu.RLock()
	fn := c.onH264Drop
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnBeginPaint() func() {
	c.cbMu.RLock()
	fn := c.onBeginPaint
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnEndPaint() func() {
	c.cbMu.RLock()
	fn := c.onEndPaint
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnPointer() func(*PointerUpdate) {
	c.cbMu.RLock()
	fn := c.onPointer
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnResize() func(width, height int) {
	c.cbMu.RLock()
	fn := c.onResize
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnDynChannel() func(name string, ch *dvc.DynChannel) {
	c.cbMu.RLock()
	fn := c.onDynChannel
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnDisconnect() func(error) {
	c.cbMu.RLock()
	fn := c.onDisconnect
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnReconnecting() func() {
	c.cbMu.RLock()
	fn := c.onReconnecting
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnReconnected() func() {
	c.cbMu.RLock()
	fn := c.onReconnected
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnClipboardUpdate() func(hasText, hasImage, hasFiles bool) {
	c.cbMu.RLock()
	fn := c.onClipboardUpdate
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnClipboardFiles() func(cliprdr.RemoteFiles, error) {
	c.cbMu.RLock()
	fn := c.onClipboardFiles
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnClipboardText() func(text string) {
	c.cbMu.RLock()
	fn := c.onClipboardText
	c.cbMu.RUnlock()
	return fn
}

func (c *Client) loadOnClipboardImage() func(pngData []byte) {
	c.cbMu.RLock()
	fn := c.onClipboardImage
	c.cbMu.RUnlock()
	return fn
}

// OnBitmap sets the callback for bitmap updates
func (c *Client) OnBitmap(fn func(*BitmapUpdate)) {
	c.cbMu.Lock()
	c.onBitmap = fn
	c.cbMu.Unlock()
}

// OnStridedBitmap sets the callback for EGFX bitmap updates with strided surface data.
// Data points directly into the surface buffer; the callback must not retain it.
// stride is the byte offset between consecutive rows (may be wider than w*4).
// This is only called for GFX pipeline updates. Non-GFX updates still use OnBitmap.
func (c *Client) OnStridedBitmap(fn func(x, y, w, h int, data []byte, stride int)) {
	c.cbMu.Lock()
	c.onStridedBitmap = fn
	c.cbMu.Unlock()
}

// OnH264Frame sets the callback for H.264 pass-through frames.
// When set, the client advertises AVC support in EGFX capabilities
// and forwards raw H.264 NAL units instead of decoding them.
// Must be set before Connect().
func (c *Client) OnH264Frame(fn func(*egfx.H264Frame)) {
	c.cbMu.Lock()
	c.onH264Frame = fn
	c.cbMu.Unlock()
}

// OnH264Texture sets the callback for AVC surface updates decoded on the GPU
// into a shared texture. It runs in PDU order with OnStridedBitmap updates.
func (c *Client) OnH264Texture(fn func(egfx.H264TextureUpdate)) {
	c.cbMu.Lock()
	c.onH264Texture = fn
	c.cbMu.Unlock()
}

// OnH264Drop sets the callback that tells the display a surface's GPU texture
// layer no longer exists.
func (c *Client) OnH264Drop(fn func(surfaceID uint16)) {
	c.cbMu.Lock()
	c.onH264Drop = fn
	c.cbMu.Unlock()
}

// OnBeginPaint sets the callback invoked before a batch of display updates
// (EGFX frame flush, fast-path bitmap/order batch, or slow-path update).
// The display can acquire a lock here so that all per-rect bitmap callbacks
// within the batch are applied atomically.
func (c *Client) OnBeginPaint(fn func()) {
	c.cbMu.Lock()
	c.onBeginPaint = fn
	c.cbMu.Unlock()
}

// OnEndPaint sets the callback invoked after all updates in a batch have
// been emitted. The display should release any lock acquired in OnBeginPaint.
func (c *Client) OnEndPaint(fn func()) {
	c.cbMu.Lock()
	c.onEndPaint = fn
	c.cbMu.Unlock()
}

// beginPaint calls the OnBeginPaint callback if not already inside a paint.
// Reentrant-safe: nested calls (e.g. EGFX inside a fast-path PDU) are no-ops.
func (c *Client) beginPaint() {
	if fn := c.loadOnBeginPaint(); !c.painting && fn != nil {
		c.painting = true
		fn()
	}
}

// endPaint calls the OnEndPaint callback if this is the outermost paint.
func (c *Client) endPaint() {
	if c.painting {
		c.painting = false
		if fn := c.loadOnEndPaint(); fn != nil {
			fn()
		}
	}
}

// OnPointer sets the callback for pointer (cursor) updates
func (c *Client) OnPointer(fn func(*PointerUpdate)) {
	c.cbMu.Lock()
	c.onPointer = fn
	c.cbMu.Unlock()
}

// OnResize sets the callback invoked after the server completes a session resize
// (deactivation/reactivation). The new width and height are in pixels.
func (c *Client) OnResize(fn func(width, height int)) {
	c.cbMu.Lock()
	c.onResize = fn
	c.cbMu.Unlock()
}

// OnDynChannel sets the callback for when the server creates a dynamic virtual channel.
func (c *Client) OnDynChannel(fn func(name string, ch *dvc.DynChannel)) {
	c.cbMu.Lock()
	c.onDynChannel = fn
	c.cbMu.Unlock()
}

// OnDisconnect sets the callback for disconnection events.
// With auto-reconnect enabled, this only fires after all attempts are exhausted.
func (c *Client) OnDisconnect(fn func(error)) {
	c.cbMu.Lock()
	c.onDisconnect = fn
	c.cbMu.Unlock()
}

// OnReconnecting sets the callback fired when auto-reconnect starts.
func (c *Client) OnReconnecting(fn func()) {
	c.cbMu.Lock()
	c.onReconnecting = fn
	c.cbMu.Unlock()
}

// OnReconnected sets the callback fired after a successful auto-reconnect.
func (c *Client) OnReconnected(fn func()) {
	c.cbMu.Lock()
	c.onReconnected = fn
	c.cbMu.Unlock()
}

// GetOnDisconnect returns the current disconnect callback.
func (c *Client) GetOnDisconnect() func(error) { return c.loadOnDisconnect() }

// GetOnReconnecting returns the current reconnecting callback.
func (c *Client) GetOnReconnecting() func() { return c.loadOnReconnecting() }

// GetOnReconnected returns the current reconnected callback.
func (c *Client) GetOnReconnected() func() { return c.loadOnReconnected() }

// OnClipboardUpdate sets the callback invoked when the remote clipboard changes.
// hasText is true if the server advertises CF_UNICODETEXT; hasImage is true if
// the server advertises CF_DIB; hasFiles is true if it advertises file transfer.
// Call RequestClipboard, RequestClipboardImage or RequestClipboardFiles to
// fetch the data.
func (c *Client) OnClipboardUpdate(fn func(hasText, hasImage, hasFiles bool)) {
	c.cbMu.Lock()
	c.onClipboardUpdate = fn
	c.cbMu.Unlock()
}

// RemoteClipboardFormats reports the formats in the server's last clipboard
// format list: text, a picture, and files. It reports none before the server
// announces a clipboard.
func (c *Client) RemoteClipboardFormats() (hasText, hasImage, hasFiles bool) {
	handler := c.clipHandler
	if handler == nil {
		return false, false, false
	}
	return handler.RemoteClipboardFormats()
}

// OnClipboardText sets the callback invoked when clipboard text data arrives
// from the server (in response to RequestClipboard).
func (c *Client) OnClipboardText(fn func(text string)) {
	c.cbMu.Lock()
	c.onClipboardText = fn
	c.cbMu.Unlock()
}

// OnClipboardImage sets the callback invoked when clipboard image data arrives
// from the server (in response to RequestClipboardImage). The data is PNG-encoded.
func (c *Client) OnClipboardImage(fn func(pngData []byte)) {
	c.cbMu.Lock()
	c.onClipboardImage = fn
	c.cbMu.Unlock()
}

// OnClipboardFiles sets the callback invoked when the files the server put on
// its clipboard have arrived, or could not be read. The paths are in files.Dir;
// the callback runs on a goroutine of its own.
func (c *Client) OnClipboardFiles(fn func(files cliprdr.RemoteFiles, err error)) {
	c.cbMu.Lock()
	c.onClipboardFiles = fn
	c.cbMu.Unlock()
}

// ClipboardFile is one entry of the file list the server's clipboard holds.
type ClipboardFile = cliprdr.RemoteFile

// OnClipboardFileList sets the callback invoked with the file list alone, for a
// caller that reads its files on demand instead of downloading them (see
// RequestClipboardFileList). It runs on a goroutine of its own.
func (c *Client) OnClipboardFileList(fn func(files []ClipboardFile, version uint64, err error)) {
	c.cbMu.Lock()
	c.onClipboardFileList = fn
	c.cbMu.Unlock()
}

// ClipboardFilesProgress is how far the files the server copied have been read
// (see OnClipboardFilesProgress).
type ClipboardFilesProgress = cliprdr.RemoteFilesProgress

// OnClipboardFilesProgress sets the callback that hears how far the files the
// server put on its clipboard have been read, after every chunk and once with
// Active false when the download is over. It runs on the download's goroutine.
func (c *Client) OnClipboardFilesProgress(fn func(ClipboardFilesProgress)) {
	c.cbMu.Lock()
	c.onClipboardFilesProgress = fn
	c.cbMu.Unlock()
}

// CancelClipboardFiles stops reading the files the server copied; nothing is
// delivered for them (see OnClipboardFiles).
func (c *Client) CancelClipboardFiles() {
	if c.clipHandler != nil {
		c.clipHandler.CancelRemoteFiles()
	}
}

// SetClipboardEnabled toggles clipboard forwarding at runtime. When disabled
// the protocol channel stays alive but no data is exchanged. When re-enabled,
// a fresh format list is sent to the server.
func (c *Client) SetClipboardEnabled(enabled bool) {
	if c.clipHandler == nil {
		return
	}
	c.clipHandler.SetEnabled(enabled)
}

// SetClipboard updates the local clipboard content and notifies the server
// that CF_UNICODETEXT is available. The server will request the data when
// the user pastes.
func (c *Client) SetClipboard(text string) error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.SetLocalClipboard(text)
}

// SetClipboardImage updates the local clipboard image (PNG-encoded) and
// notifies the server. The server will request CF_DIB when the user pastes.
func (c *Client) SetClipboardImage(pngData []byte) error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.SetLocalImage(pngData)
}

// ClipboardFileOffer says what SetClipboardFiles put on the clipboard.
type ClipboardFileOffer = cliprdr.Offer

// ClipboardFiles are files the server put on its clipboard, saved on this
// computer (see OnClipboardFiles).
type ClipboardFiles = cliprdr.RemoteFiles

// Why SetClipboardFiles may refuse; a caller tells the user which.
var (
	ErrClipboardFilesUnsupported = cliprdr.ErrFileClipUnsupported
	ErrClipboardNotReady         = cliprdr.ErrNotReady
	ErrClipboardOff              = cliprdr.ErrClipboardDisabled
	ErrNothingToOffer            = cliprdr.ErrNothingToOffer
	ErrTooManyFiles              = cliprdr.ErrTooManyFiles
	ErrFileNameTooLong           = cliprdr.ErrNameTooLong
)

// SetClipboardFiles makes the files and folders at paths what this side's
// clipboard holds, and tells the server, which pastes them when its user does
// and reads their contents from this computer then. The list is made before it
// returns and walks the folders, so a caller does not call it from its UI
// goroutine. It fails when the server did not negotiate file transfer.
func (c *Client) SetClipboardFiles(paths []string) (ClipboardFileOffer, error) {
	handler := c.clipHandler
	if handler == nil {
		return ClipboardFileOffer{}, ErrNotConnected
	}
	return handler.SetLocalFiles(paths)
}

// SetClipboardFilesWithImage makes the files and folders at paths what this
// side's clipboard holds and, when pngData is non-empty, also announces CF_DIB
// in the same format list so remote applications can paste either the files or
// the picture.
func (c *Client) SetClipboardFilesWithImage(paths []string, pngData []byte) (ClipboardFileOffer, error) {
	handler := c.clipHandler
	if handler == nil {
		return ClipboardFileOffer{}, ErrNotConnected
	}
	return handler.SetLocalFilesWithImage(paths, pngData)
}

// ClipboardFileSource is one file or folder to offer when its contents are
// not a path on this computer (see SetClipboardFileSources).
type ClipboardFileSource = cliprdr.LocalFile

// SetClipboardFileSources makes files whose contents Open supplies what this
// side's clipboard holds, and tells the server, which pastes them when its
// user does and reads each one through its Open then. Open is not called
// before the server asks for the file. It fails when the server did not
// negotiate file transfer.
func (c *Client) SetClipboardFileSources(files []ClipboardFileSource) (ClipboardFileOffer, error) {
	handler := c.clipHandler
	if handler == nil {
		return ClipboardFileOffer{}, ErrNotConnected
	}
	return handler.SetLocalFileSources(files)
}

// ClipboardFilesInForce reports whether the server negotiated file transfer.
func (c *Client) ClipboardFilesInForce() bool {
	handler := c.clipHandler
	return handler != nil && handler.FileClipboardInForce()
}

// RequestClipboard sends a request to the server for its clipboard text.
// The result is delivered asynchronously via the OnClipboardText callback.
func (c *Client) RequestClipboard() error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.RequestRemoteText()
}

// RequestClipboardImage sends a request to the server for its clipboard image.
// The result is delivered asynchronously via the OnClipboardImage callback as PNG.
func (c *Client) RequestClipboardImage() error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.RequestRemoteImage()
}

// RequestClipboardFiles asks the server for its clipboard's file list, then
// reads the files. OnClipboardFiles receives the result.
func (c *Client) RequestClipboardFiles() error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.RequestRemoteFiles()
}

// RequestClipboardFileList asks the server for its clipboard's file list alone.
// The list arrives through OnClipboardFileList; its files are read with
// ReadClipboardFile while the caller holds them, and ReleaseClipboardFileList
// lets the server's data go.
func (c *Client) RequestClipboardFileList() error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.RequestRemoteFileList()
}

// ReadClipboardFile reads up to length bytes at offset of the file at index of
// the list the server's clipboard holds, blocking until it answers. A range
// past the file's end yields nothing.
func (c *Client) ReadClipboardFile(version uint64, index int, offset int64, length int) ([]byte, error) {
	if c.clipHandler == nil {
		return nil, ErrNotConnected
	}
	return c.clipHandler.ReadRemoteFileRange(version, index, offset, length)
}

// ReleaseClipboardFileList drops the server's on-demand file list and lets its
// clipboard data go.
func (c *Client) ReleaseClipboardFileList(version uint64) {
	if c.clipHandler != nil {
		c.clipHandler.ReleaseRemoteFileList(version)
	}
}

// DownloadClipboardFiles reads the on-demand list the server's clipboard holds
// into a staging directory instead, delivering it through OnClipboardFiles,
// for a caller that decided not to read it on demand.
func (c *Client) DownloadClipboardFiles(version uint64) error {
	if c.clipHandler == nil {
		return ErrNotConnected
	}
	return c.clipHandler.DownloadRemoteFiles(version)
}

// Done returns a channel that is closed when the connection ends,
// whether by explicit Close() or unexpected disconnect.
func (c *Client) Done() <-chan struct{} {
	c.closeMu.Lock()
	done := c.done
	c.closeMu.Unlock()
	return done
}

// SendKeyboard sends a keyboard event. repeat marks a press of a key the server
// already has down, the client's auto-repeat: a server does not repeat a held
// key by itself, so every repeat is sent again with that flag.
func (c *Client) SendKeyboard(scancode uint16, pressed, repeat bool) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	flags := uint16(0)
	if !pressed {
		flags |= pdu.KbdFlagsRelease
	} else if repeat {
		flags |= pdu.KbdFlagsDown
	}
	// Motty divergence: a scancode of the form 0xE0xx is the extended key xx
	// (arrows, Home, the Windows key); upstream dropped the extended flag.
	if scancode&0xFF00 == 0xE000 {
		flags |= pdu.KbdFlagsExtended
		scancode &= 0x00FF
	}
	// Stack-allocated: input header (4) + scancode event (12) = 16 bytes
	var buf [pdu.InputPDUHeaderSize + pdu.ScancodeEventSize]byte
	payload := pdu.AppendInputPDUHeader(buf[:0], 1)
	payload = pdu.AppendScancodeEvent(payload, scancode, flags)
	return c.sendDataPDU(pdu.PDUType2Input, payload)
}

// SendUnicode sends a Unicode keyboard event (TS_UNICODE_KEYBOARD_EVENT,
// MS-RDPBCGR 2.2.8.1.1.3.1.1.1). Use this for characters that don't map
// to a physical scancode (e.g. accented characters, CJK, emoji). repeat marks a
// press of a character the server already has down.
func (c *Client) SendUnicode(codepoint uint16, pressed, repeat bool) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	flags := uint16(0)
	if !pressed {
		flags |= pdu.KbdFlagsRelease
	} else if repeat {
		flags |= pdu.KbdFlagsDown
	}
	var buf [pdu.InputPDUHeaderSize + pdu.UnicodeEventSize]byte
	payload := pdu.AppendInputPDUHeader(buf[:0], 1)
	payload = pdu.AppendUnicodeEvent(payload, codepoint, flags)
	return c.sendDataPDU(pdu.PDUType2Input, payload)
}

// SendMouse sends a mouse event
func (c *Client) SendMouse(x, y int, buttons uint16) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	// Stack-allocated: input header (4) + mouse event (12) = 16 bytes
	var buf [pdu.InputPDUHeaderSize + pdu.MouseEventSize]byte
	payload := pdu.AppendInputPDUHeader(buf[:0], 1)
	payload = pdu.AppendMouseEvent(payload, buttons, uint16(x), uint16(y))
	return c.sendDataPDU(pdu.PDUType2Input, payload)
}

// SendMouseX sends an extended mouse event, the X1/X2 side buttons a server
// reads as buttons 4 and 5 when the client's Input Capability Set advertises
// INPUT_FLAG_MOUSEX. flags are PTRXFLAGS_BUTTON1 or PTRXFLAGS_BUTTON2, with
// PTRXFLAGS_DOWN for a press (MS-RDPBCGR 2.2.8.1.1.3.1.1.4).
func (c *Client) SendMouseX(x, y int, flags uint16) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	var buf [pdu.InputPDUHeaderSize + pdu.MouseXEventSize]byte
	payload := pdu.AppendInputPDUHeader(buf[:0], 1)
	payload = pdu.AppendMouseXEvent(payload, flags, uint16(x), uint16(y))
	return c.sendDataPDU(pdu.PDUType2Input, payload)
}

// SendMouseWheel sends a mouse wheel event. Positive delta scrolls up/right,
// negative scrolls down/left. Set horizontal to true for horizontal scrolling.
// Uses TS_POINTER_EVENT (InputMouse 0x8001) with PTRFLAGS_WHEEL/HWHEEL flags.
// Rotation is encoded as 0x78 (120) per click, matching Windows WHEEL_DELTA.
func (c *Client) SendMouseWheel(x, y int, delta int, horizontal bool) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	// MS-RDPBCGR 2.2.8.1.1.3.1.1.3 forbids horizontal wheel events
	// unless the server advertises TS_INPUT_FLAG_MOUSE_HWHEEL.
	if horizontal && c.serverInputFlags.Load()&uint32(caps.InputFlagMouseHWheel) == 0 {
		return nil
	}
	var flags uint16
	if horizontal {
		flags = pdu.PtrFlagsHWheel
	} else {
		flags = pdu.PtrFlagsWheel
	}
	if delta < 0 {
		flags |= pdu.PtrFlagsWheelNegative
		// Negative: two's complement in low byte (256 - rotation)
		rotation := min(-delta*0x78, 0xFF)
		flags |= uint16(0x100-rotation) & 0x00FF
	} else {
		rotation := min(delta*0x78, 0xFF)
		flags |= uint16(rotation) & 0x00FF
	}

	var buf [pdu.InputPDUHeaderSize + pdu.MouseEventSize]byte
	payload := pdu.AppendInputPDUHeader(buf[:0], 1)
	payload = pdu.AppendMouseEvent(payload, flags, uint16(x), uint16(y))
	return c.sendDataPDU(pdu.PDUType2Input, payload)
}

// Resize requests the server to change the session resolution dynamically
// via MS-RDPEDISP. If the display control channel isn't ready yet, the
// resize is queued and sent automatically when the channel opens.
func (c *Client) Resize(width, height int) error {
	c.displayMu.Lock()
	defer c.displayMu.Unlock()
	return c.resizeLocked(width, height)
}

// CanResize reports whether the server has opened its display control channel,
// so that ResizeDisplay changes the desktop's size at once and keeps the
// session. A server that has not (Windows before 8, or one that is still
// starting the channel) would only reconnect.
func (c *Client) CanResize() bool { return c.dispReady.Load() }

// MaxMonitors is how many monitors the server accepts in ResizeMulti: what its
// display control channel announced, zero while the channel is not open.
func (c *Client) MaxMonitors() int { return int(c.dispMaxMonitors.Load()) }

// ErrResizeUnsupported is returned by ResizeDisplay when the server does not
// support changing the desktop's size in a running session.
var ErrResizeUnsupported = errors.New("rdp: the server cannot change the desktop size in a running session")

// ResizeDisplay asks the server for a width x height desktop whose interface is
// drawn at scale percent (one of the Windows scale levels: 100, 125, 150 ...),
// in the running session. Unlike Resize it never reconnects: it returns
// ErrResizeUnsupported when CanResize is false.
func (c *Client) ResizeDisplay(width, height int, scale uint32) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	if !c.CanResize() {
		return ErrResizeUnsupported
	}
	c.displayMu.Lock()
	defer c.displayMu.Unlock()
	c.opts.DesktopScaleFactor = scale
	return c.resizeLocked(width, height)
}

// resizeLocked is Resize with displayMu held.
func (c *Client) resizeLocked(width, height int) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	// Update stored dimensions so sendConfirmActive() uses the new size
	// during the upcoming reactivation (DISP path) or reconnect (fallback).
	c.opts.Width = uint16(width)
	c.opts.Height = uint16(height)

	if c.dispHandler == nil {
		// Server doesn't support DISP (pre-Win8): reconnect with new dimensions.
		c.log.LogAttrs(context.Background(), slog.LevelInfo, "DISP not available, reconnect-based resize",
			slog.Int("width", width), slog.Int("height", height))
		go c.resizeViaReconnect()
		return nil
	}
	if !c.dispHandler.Ready() {
		// DISP channel opened but caps not received yet — queue.
		c.log.LogAttrs(context.Background(), slog.LevelDebug, "display channel not ready, queuing resize",
			slog.Int("width", width), slog.Int("height", height))
		c.pendingResizeW = uint16(width)
		c.pendingResizeH = uint16(height)
		return nil
	}
	if c.opts.DesktopScaleFactor > 0 {
		if err := c.dispHandler.ResizeWithDPI(uint32(width), uint32(height), c.opts.DesktopScaleFactor, c.opts.DeviceScaleFactor); err != nil {
			c.log.LogAttrs(context.Background(), slog.LevelError, "resize send error", slog.Any("err", err))
			return err
		}
	} else {
		if err := c.dispHandler.Resize(uint32(width), uint32(height)); err != nil {
			c.log.LogAttrs(context.Background(), slog.LevelError, "resize send error", slog.Any("err", err))
			return err
		}
	}
	return nil
}

// ResizeMulti requests a multi-monitor layout change via MS-RDPEDISP.
// Each monitor in the slice describes position, size, and flags. Exactly one
// monitor must have the primary flag (0x01). The bounding box of all monitors
// is used for c.opts.Width/Height during reactivation.
//
// If the display control channel isn't ready yet, the layout is queued and
// sent automatically when the channel opens.
func (c *Client) ResizeMulti(monitors []disp.MonitorLayout) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	if limit := c.MaxMonitors(); limit > 0 && len(monitors) > limit {
		return fmt.Errorf("rdp: %d monitors asked for, the server accepts %d", len(monitors), limit)
	}
	c.displayMu.Lock()
	defer c.displayMu.Unlock()

	// The desktop is the box around the monitors: another monitor may lie left
	// of or above the primary one, which is at the origin. Propagate DPI scale
	// from opts so resize preserves desktop scaling.
	var minLeft, minTop, maxRight, maxBottom int32
	for i := range monitors {
		m := &monitors[i]
		minLeft, minTop = min(minLeft, m.Left), min(minTop, m.Top)
		maxRight = max(maxRight, m.Left+int32(m.Width))
		maxBottom = max(maxBottom, m.Top+int32(m.Height))
		if c.opts.DesktopScaleFactor > 0 && m.DesktopScaleFactor == 0 {
			m.DesktopScaleFactor = c.opts.DesktopScaleFactor
		}
		if c.opts.DeviceScaleFactor > 0 && m.DeviceScaleFactor == 0 {
			m.DeviceScaleFactor = c.opts.DeviceScaleFactor
		}
		if m.Flags&disp.MonitorLayoutPrimary != 0 && m.DesktopScaleFactor > 0 {
			c.opts.DesktopScaleFactor = m.DesktopScaleFactor
		}
	}
	c.opts.Width = uint16(maxRight - minLeft)
	c.opts.Height = uint16(maxBottom - minTop)

	if c.dispHandler == nil {
		// Server doesn't support DISP (pre-Win8): reconnect with new dimensions.
		c.log.LogAttrs(context.Background(), slog.LevelInfo, "DISP not available, reconnect-based resize",
			slog.Int("width", int(c.opts.Width)), slog.Int("height", int(c.opts.Height)))
		go c.resizeViaReconnect()
		return nil
	}
	if !c.dispHandler.Ready() {
		c.log.LogAttrs(context.Background(), slog.LevelDebug, "display channel not ready, queuing multi-monitor resize", slog.Int("monitors", len(monitors)))
		c.pendingMonitors = monitors
		return nil
	}
	if err := c.dispHandler.ResizeMulti(monitors); err != nil {
		c.log.LogAttrs(context.Background(), slog.LevelError, "resize multi send error", slog.Any("err", err))
		return err
	}
	return nil
}

// RefreshRect requests the server to redraw the specified screen area.
func (c *Client) RefreshRect(x, y, width, height int) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	// A Demand Active can say the server does not accept Refresh Rect PDUs.
	// Nor may one be sent while the server is reactivating the session: after
	// Deactivate All, Windows servers reset their graphics pipeline and fail
	// it with 0x112F if a legacy Refresh Rect arrives before the new activation
	// has finished; they repaint the desktop on their own.
	if c.refreshRectUnsupported.Load() || c.reactivating.Load() {
		return nil
	}
	// RefreshRect coordinates are inclusive: a w×h rect at (x,y) spans
	// (x,y)..(x+w-1,y+h-1). A zero/negative size underflows x+width-1 to 0xFFFF,
	// turning an "empty" request (e.g. the keepalive's RefreshRect(0,0,0,0)) into a
	// full-screen refresh — which forces the server to repaint the whole desktop.
	// Clamp to a minimal 1×1 so an empty request stays a single pixel.
	if width < 1 {
		width = 1
	}
	if height < 1 {
		height = 1
	}
	return c.sendDataPDU(pdu.PDUType2RefreshRect,
		pdu.EncodeRefreshRect(uint16(x), uint16(y), uint16(x+width-1), uint16(y+height-1)))
}

// Close closes the RDP connection. During a handshake it interrupts the
// transport; the goroutine building the session releases its handlers.
func (c *Client) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		// A first Close may still be sending a clipboard unlock or TLS alert.
		c.closeTransport(false)
		return nil
	}
	c.endLocked()
	busy, cancel := c.connecting || c.reconnecting, c.cancelDial
	c.closeMu.Unlock()
	if cancel != nil {
		cancel()
	}
	if busy {
		c.closeTransport(false)
	} else {
		c.releaseConnection()
	}
	c.log.LogAttrs(context.Background(), slog.LevelInfo, "connection closed")
	return nil
}

// endLocked marks the client terminal. The old receiver may already have
// signalled Done before handing the session over to a reconnecting path.
func (c *Client) endLocked() {
	c.closed = true
	c.setState(StateDisconnected)
	select {
	case <-c.done:
	default:
		close(c.done)
	}
}

// endAttempt handles a failed connection, after all retries and redirects.
// Return whether Close won, so no failure is reported back to that owner.
func (c *Client) endAttempt() bool {
	c.closeMu.Lock()
	requested := c.closed
	// An initial dial failure leaves a fresh client available for retry.
	retry := !requested && c.connecting && c.conn == nil
	c.connecting, c.reconnecting = false, false
	if retry {
		c.setState(StateDisconnected)
	} else {
		c.endLocked()
	}
	c.closeMu.Unlock()
	if !retry {
		c.releaseConnection()
	}
	return requested
}

// releaseConnection lets go of what the connection holds once the client has
// ended for good, whichever side ended it: the transport, and the channel
// handlers with their goroutines, audio devices and transfers. The graphics
// handler's acknowledgement goroutine refers to the client, so a handler left
// open keeps the whole client, framebuffer and decoder caches included, alive.
func (c *Client) releaseConnection() {
	// Bound best-effort writes even if the underlying transport ignores
	// deadlines. Capture this connection, never a later dial.
	if conn := c.conn; conn != nil && (c.clipHandler != nil || c.tlsConn != nil) {
		stop := time.AfterFunc(5*time.Second, func() { conn.Close() })
		defer stop.Stop()
	}
	if c.clipHandler != nil {
		// Before the transport: it unlocks the server's clipboard data on the
		// way out when the connection can still carry that.
		c.clipHandler.Close()
	}
	c.closeTransport(true)
	if c.egfxHandler != nil {
		c.egfxHandler.Close()
	}
	if c.soundHandler != nil {
		c.soundHandler.Close()
	}
	if c.rdpdrHandler != nil {
		c.rdpdrHandler.Close()
	}
	if h := c.audinHandler.Load(); h != nil {
		h.Close()
	}
}

// DumpFramebuffer saves the current framebuffer as a PPM image file.
// Returns the filename written, or an error.
// FramebufferTopDown returns the framebuffer contents as top-down RGBA and its dimensions.
// Returns nil if no framebuffer exists.
func (c *Client) FramebufferTopDown() (pix []byte, w, h int) {
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	if c.framebuf == nil {
		return nil, 0, 0
	}
	w, h = c.framebuf.Width, c.framebuf.Height
	stride := c.framebuf.Stride
	dstStride := w * 4
	pix = make([]byte, w*h*4)
	for y := 0; y < h; y++ {
		srcOff := (h - 1 - y) * stride
		dstOff := y * dstStride
		copy(pix[dstOff:dstOff+dstStride], c.framebuf.Pixels[srcOff:srcOff+dstStride])
	}
	return pix, w, h
}

// FramebufferWriteTopDown writes the framebuffer as top-down RGBA into dst.
// Returns (width, height). dst must be at least width*height*4 bytes.
// Returns (0, 0) if no framebuffer exists or dst is too small.
// palette returns a pointer to the framebuffer palette for 8bpp color lookup.
func (c *Client) palette() *[256][3]byte {
	if c.framebuf != nil {
		return &c.framebuf.Palette
	}
	return nil
}

// FramebufferDims returns the current framebuffer width and height.
// Returns (0, 0) if no framebuffer is allocated.
func (c *Client) FramebufferDims() (int, int) {
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	if c.framebuf == nil {
		return 0, 0
	}
	return c.framebuf.Width, c.framebuf.Height
}

func (c *Client) FramebufferWriteTopDown(dst []byte) (int, int) {
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	if c.framebuf == nil {
		return 0, 0
	}
	w, h := c.framebuf.Width, c.framebuf.Height
	need := w * h * 4
	if len(dst) < need {
		return 0, 0
	}
	stride := c.framebuf.Stride
	dstStride := w * 4
	for y := 0; y < h; y++ {
		srcOff := (h - 1 - y) * stride
		dstOff := y * dstStride
		copy(dst[dstOff:dstOff+dstStride], c.framebuf.Pixels[srcOff:srcOff+dstStride])
	}
	return w, h
}

// ReadRectBGRA reads the screen rectangle (x, y, w, h), clipped to the screen,
// band by band, and hands each band to emit as top-down BGRA rows stride bytes
// apart (fourth byte 0xFF). The framebuffer is held still for the whole
// rectangle, so a decoder cannot write into it between bands. Motty addition.
//
// buffer is the caller's reusable scratch and must hold width*bandRows*4 bytes.
// emit's pixels are valid only during the call.
func (c *Client) ReadRectBGRA(buffer []byte, x, y, w, h, bandRows int, emit func(x, y, w, h int, pix []byte, stride int)) {
	if w <= 0 || h <= 0 || bandRows <= 0 || len(buffer) < w*bandRows*4 {
		return
	}
	c.frameMu.RLock()
	defer c.frameMu.RUnlock()
	c.framebufMu.RLock()
	defer c.framebufMu.RUnlock()
	fb := c.framebuf
	if fb == nil {
		return
	}
	for top := 0; top < h; top += bandRows {
		rows := min(bandRows, h-top)
		rx, ry, rw, rh := fb.clipRect(x, y+top, w, rows)
		if rw <= 0 || rh <= 0 {
			continue
		}
		if len(buffer) < rw*rh*4 {
			return
		}
		for row := 0; row < rh; row++ {
			// Row row of the rectangle is screen row ry+row, which the bottom-up
			// framebuffer keeps at index fb.Height-1-(ry+row).
			src := fb.Pixels[(fb.Height-1-(ry+row))*fb.Stride+rx*4:][:rw*4]
			out := buffer[row*rw*4:][:rw*4]
			for i := 0; i < len(src); i += 4 {
				out[i], out[i+1], out[i+2], out[i+3] = src[i+2], src[i+1], src[i], 0xFF
			}
		}
		emit(rx, ry, rw, rh, buffer[:rw*rh*4], rw*4)
	}
}

// SetOutputSuppressed asks the server to stop (or resume) sending screen
// updates, as a minimized window does (MS-RDPBCGR 2.2.11.3). Resuming makes the
// server repaint the whole desktop. Motty addition.
func (c *Client) SetOutputSuppressed(suppressed bool) error {
	if c.State() != StateConnected {
		return ErrNotConnected
	}
	c.outputWanted.Store(suppressed)
	return c.applyOutputSuppression()
}

// applyOutputSuppression tells the server whenever the requested suppression
// differs from what it was last told. A reactivating session waits until the
// new activation completes, and a server that does not accept Suppress Output
// PDUs (Demand Active General Capability Set) is never sent one.
func (c *Client) applyOutputSuppression() error {
	c.outputSyncMu.Lock()
	defer c.outputSyncMu.Unlock()
	if c.State() != StateConnected || c.reactivating.Load() {
		return nil
	}
	wanted := c.outputWanted.Load()
	if wanted == c.outputSuppressed.Load() {
		return nil
	}
	if c.suppressOutputUnsupported.Load() {
		if !wanted {
			c.outputSuppressed.Store(false)
		}
		return nil
	}
	if wanted {
		if err := c.sendDataPDU(pdu.PDUType2SuppressOutput, pdu.EncodeSuppressOutput(false, 0, 0, 0, 0)); err != nil {
			return err
		}
		c.outputSuppressed.Store(true)
		return nil
	}
	w, h := c.FramebufferDims()
	if w < 1 || h < 1 {
		return nil
	}
	if err := c.sendDataPDU(pdu.PDUType2SuppressOutput, pdu.EncodeSuppressOutput(true, 0, 0, uint16(w-1), uint16(h-1))); err != nil {
		return err
	}
	c.outputSuppressed.Store(false)
	return c.RefreshRect(0, 0, w, h)
}

type ClipboardOfferStatus = cliprdr.OfferStatus

func (c *Client) ClipboardOfferStatus() ClipboardOfferStatus {
	if c.clipHandler == nil {
		return ClipboardOfferStatus{}
	}
	return c.clipHandler.OfferStatus()
}
func (c *Client) OnClipboardOfferChanged(fn func()) {
	c.cbMu.Lock()
	c.onClipboardOfferChanged = fn
	c.cbMu.Unlock()
}

func (c *Client) InvalidateClipboardReads() {
	if c.clipHandler != nil {
		c.clipHandler.InvalidateReads()
	}
}
