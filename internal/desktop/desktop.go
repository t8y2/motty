// Package desktop is what a remote-desktop protocol offers the workbench,
// whichever protocol it is: a picture that changes in rectangles, and a way to
// send the pointer, keys and clipboard back. A backend (package vnc today, RDP
// next) implements Session; the workbench shows any Session in the same tab, with
// no knowledge of the protocol under it. See docs/remote-desktop.md.
package desktop

import (
	"context"
	"errors"
	"io"
	"net"
	"time"
)

// Rect is a region of the remote picture in pixels.
type Rect struct{ X, Y, Width, Height int }

// Empty reports whether the rectangle covers nothing.
func (r Rect) Empty() bool { return r.Width <= 0 || r.Height <= 0 }

// Contains reports whether other lies entirely inside r.
func (r Rect) Contains(other Rect) bool {
	return other.X >= r.X && other.Y >= r.Y &&
		other.X+other.Width <= r.X+r.Width && other.Y+other.Height <= r.Y+r.Height
}

// Union is the smallest rectangle holding both.
func (r Rect) Union(other Rect) Rect {
	switch {
	case r.Empty():
		return other
	case other.Empty():
		return r
	}
	left, top := min(r.X, other.X), min(r.Y, other.Y)
	right, bottom := max(r.X+r.Width, other.X+other.Width), max(r.Y+r.Height, other.Y+other.Height)
	return Rect{left, top, right - left, bottom - top}
}

// Buttons is the set of pointer buttons held.
type Buttons uint8

const (
	ButtonLeft Buttons = 1 << iota
	ButtonMiddle
	ButtonRight
	// ButtonBack and ButtonForward are the side buttons of a mouse, which
	// browsers and file managers use to move through history. A protocol with
	// no such buttons ignores them.
	ButtonBack
	ButtonForward
)

// Wheel is a scroll of whole notches: positive Y is down (toward newer
// content), positive X is right.
type Wheel struct{ X, Y int }

// Modifiers is a set of held modifier keys.
type Modifiers uint8

const (
	ModShift Modifiers = 1 << iota
	ModControl
	ModAlt
	// ModMeta is the Command key on a Mac, the Windows key elsewhere: what the
	// remote system calls Super, Windows or Command.
	ModMeta
)

// Key names a key that is not a character. Characters are the Rune of a
// KeyEvent.
type Key uint16

const (
	KeyNone Key = iota
	KeyEnter
	KeyTab
	KeyBackspace
	KeyEscape
	KeyDelete
	KeyInsert
	KeyHome
	KeyEnd
	KeyPageUp
	KeyPageDown
	KeyLeft
	KeyRight
	KeyUp
	KeyDown
	KeyF1 // KeyF1..KeyF12 are consecutive
	KeyF2
	KeyF3
	KeyF4
	KeyF5
	KeyF6
	KeyF7
	KeyF8
	KeyF9
	KeyF10
	KeyF11
	KeyF12
	KeyShift
	// KeyControl is the left Control key. Some applications, including
	// VirtualBox, use the right one as a separate shortcut.
	KeyControl
	KeyControlRight
	// KeyAlt is the left Alt key; KeyAltRight is the right one, which Windows
	// reports as a key of its own (AltGr shares the physical key).
	KeyAlt
	KeyAltRight
	KeyMeta
	KeyCapsLock
	KeyMenu
)

// KeyEvent is one key going down or up. Exactly one of Key and Rune is set. A
// Rune is the character the key stands for without modifiers applied ("c" for
// Ctrl+C, "a" for what the user typed as "A" with Shift held: the modifiers are
// sent as their own KeyShift, KeyControl events around it), except that
// printable text from an input method arrives as the committed character itself
// (see Session.SendText).
//
// Typed is the character the press types with the modifiers held ("A" for Shift
// and a, "!" for Shift and 1 on a US layout), zero when it is the Rune or the
// system cannot say. A backend that names characters (VNC) sends it instead of
// the Rune. A backend that names keys (RDP) sends a scancode for a character
// that has a key of its own and leaves the modifiers to the remote, and Typed
// for a character it sends as a Unicode event, which the remote types as it is.
//
// Repeat marks a press that repeats a key the remote already has down: the
// local system's auto-repeat. A backend whose server repeats a held key by
// itself ignores it; one whose server waits for the client (RDP) sends the key
// down again and says that it was already down.
//
// Scan is the set-1 scancode of the key that made a Rune, zero where the system
// does not say (only Windows does). A backend that names keys (RDP) sends it in
// place of the character, so the remote layout decides what the key types, as
// it does for the letter keys; one that names characters (VNC) ignores it,
// and SPICE, which names keys, does not read it yet.
//
// Layout means Typed was resolved by the local layout (for example AltGr).
// A backend that supports Unicode input sends that character as it is, without
// applying the remote layout or modifiers to the key's base Rune.
type KeyEvent struct {
	Key    Key
	Rune   rune
	Typed  rune
	Scan   uint16
	Down   bool
	Repeat bool
	Layout bool
}

// LockKeys is which of this computer's lock keys are on. A lock key stays on
// after it is released, so the remote system cannot follow the keys it is sent:
// a protocol that carries the state (RDP) is told, and applies it, so that both
// keyboards type the same case and the keypad types the same digits.
type LockKeys struct {
	CapsLock   bool
	NumLock    bool
	ScrollLock bool
}

// Info describes a connection for display.
type Info struct {
	// Protocol is "VNC", "RDP" or "SPICE".
	Protocol string
	// Name is what the remote system calls itself, if it says.
	Name string
	// Encrypted reports whether the traffic is protected between here and the
	// server: false for a plain VNC connection, true through an SSH tunnel's or
	// RDP's own encryption.
	Encrypted bool
	// ProtocolEncrypted excludes protection supplied by an outer SSH tunnel.
	ProtocolEncrypted bool
	// Security and Authentication describe the negotiated protocol mode and
	// authentication (none, vnc-password or user-password for VNC).
	Security, Authentication string
	// Cipher names the negotiated TLS suite or authentication cipher. An
	// authentication-only cipher does not imply an encrypted desktop session.
	Cipher, TLSVersion string
	// SecurityTypes lists the modes offered in this connection. SecuritySubtypes
	// lists only VeNCrypt subtypes actually obtained after selecting VeNCrypt.
	// The backend prepares these strings during connection, before painting.
	SecurityTypes, SecuritySubtypes string
}

// Texture is a picture decoded on the GPU and shared with the window's
// renderer. Width and Height are its surface size in pixels; Version increases
// each time a picture is drawn into it.
type Texture struct {
	ID      uint64
	Handle  uintptr
	Width   int
	Height  int
	Version uint32
}

// TextureLayer places one shared GPU texture over the picture. Dest is where
// the whole texture sits in picture pixels. Regions, when non-empty, are the
// parts of Dest still supplied by this texture; an empty Regions means the
// whole Dest. A session keeps only the regions not overwritten by CPU updates
// since the texture was last drawn.
type TextureLayer struct {
	Texture Texture
	Dest    Rect
	Regions []Rect
}

// TextureSource is a Session whose picture is wholly or partly drawn from
// shared GPU textures. Its Textures method returns the layers to draw over the
// CPU picture, bottom to top, and is called on the painting goroutine.
type TextureSource interface {
	Textures() []TextureLayer
}

// Presenter receives the picture. ui.Surface implements it.
type Presenter interface {
	// Resize sets the picture's size; its content is undefined until updated.
	Resize(width, height int)
	// Update copies a width x height rectangle of BGRA pixels with its top-left
	// at (x, y), rows stride bytes apart. The fourth byte of a pixel is not
	// meaningful. pix is valid only during the call.
	Update(x, y, width, height int, pix []byte, stride int)
}

// Session is one live connection to a remote desktop. Methods may be called from
// any goroutine except Present, which belongs to the goroutine that paints and
// draws the picture.
type Session interface {
	// Info describes the connection.
	Info() Info
	// Size is the picture's current size, zero until the first Present has run.
	Size() (width, height int)
	// Present brings dst up to date: Resize if the size changed since the last
	// call, then Update for the rectangles that changed, and returns whether it
	// did anything. A backend keeps the full picture and a list of changed
	// rectangles, so the cost of a call follows what changed and not the picture's
	// size.
	Present(dst Presenter) bool
	// Snapshot copies the whole current picture into dst, growing it when it
	// is too small, as BGRA rows width*4 bytes apart (the fourth byte is not
	// meaningful), and returns it with the picture's size: zero before the
	// first picture. It may be called from any goroutine and does not touch
	// what Present has yet to deliver.
	Snapshot(dst []byte) (pix []byte, width, height int)
	// Done is closed when the connection has ended; Err then says why (nil for a
	// close requested by Close).
	Done() <-chan struct{}
	Err() error

	// SendPointer reports the pointer at (x, y) of the picture with the buttons
	// held.
	SendPointer(x, y int, buttons Buttons) error
	// SendWheel scrolls at (x, y).
	SendWheel(x, y int, wheel Wheel, buttons Buttons) error
	// SendKey presses or releases a key.
	SendKey(KeyEvent) error
	// SendText types text that is not a key: what an input method committed, a
	// paste. The backend sends it however the protocol types characters.
	SendText(text string) error
	// SetClipboard gives the remote system text for its clipboard.
	SetClipboard(text string) error
	// RemoteClipboard returns the text the remote system last put on its clipboard
	// since the previous call, if any.
	RemoteClipboard() (text string, ok bool)
	// Bells returns how many times the remote system rang its bell since the
	// previous call.
	Bells() int

	// SetActive tells the backend whether anyone can see the picture. While it is
	// false a backend asks for no more picture data.
	SetActive(active bool)
	// Close ends the connection. It is safe to call more than once.
	Close() error
}

// LockKeySynchronizer is a Session whose protocol tells the remote system which
// of this computer's lock keys are on (RDP; VNC has no such message and does not
// implement it). The remote applies what it is told, so a session is given the
// state when it opens and again whenever the keyboard may have changed while
// the remote could not see it: the window regaining focus after another
// application toggled a key.
type LockKeySynchronizer interface {
	Session
	// SyncLockKeys tells the remote system which of this computer's lock keys
	// are on.
	SyncLockKeys(keys LockKeys) error
}

// AccountSource is a Session whose server authenticated a system account and
// still holds the password that account was let in with. Authentication signs
// in the connection, not the user's session: macOS Screen Sharing accepts the
// account with ARD and then shows its own login window, where the same account
// still has to be signed in by hand. The workbench types that password when the
// user asks it to, because the protocol cannot do it for them. A session that
// authenticated no account (a password-only VNC server) does not implement it.
type AccountSource interface {
	Session
	// Account returns the account the server accepted and its password; ok is
	// false when the session no longer holds them.
	Account() (username, password string, ok bool)
}

// GuestFiles separates explicit drops (saved by the guest agent) from
// clipboard pastes (read on demand until the caller revokes ctx). Unlike
// FileClipboard, neither operation may run as background clipboard sync.
type GuestFiles interface {
	Session
	SendDroppedFiles(ctx context.Context, paths []string, progress func(FileProgress)) (int, error)
	OfferPasteFiles(ctx context.Context, paths []string) error
}

// FileClipboard is a Session that can give files from this computer to the
// remote system's clipboard, so that the remote user pastes them: RDP does, as
// a clipboard file transfer; VNC has no such transfer and does not implement it.
type FileClipboard interface {
	Session
	// SetClipboardFiles makes the files and folders at paths what the remote
	// clipboard holds. The list is made before it returns, which walks folders, so
	// a caller does not call it from a goroutine that paints. What the remote then
	// pastes is read from this computer when it does. The error is one of the
	// Err values below or a failure of the connection; the FileOffer comes back
	// with it so the path that caused it can be named.
	SetClipboardFiles(paths []string) (FileOffer, error)
	// SetClipboardFileSources makes files whose bytes come from somewhere other
	// than a path on this computer, such as the files another remote desktop
	// copied, what the remote clipboard holds. The list is made before it
	// returns; Open is called for a file's bytes only when the remote pastes it,
	// so nothing is read from the source until then. The error is one of the Err
	// values below or a failure of the connection.
	SetClipboardFileSources(files []FileSource) (FileOffer, error)
}

// FileImageClipboard is a FileClipboard that can also announce a picture
// alongside copied files (for screenshot tools that put both file paths and
// image data on the local clipboard), so a remote file manager can paste the
// file while a remote chat or image editor can paste the picture.
type FileImageClipboard interface {
	FileClipboard
	SetClipboardFilesWithImage(paths []string, png []byte) (FileOffer, error)
}

// FileSource is one file or folder to offer to a remote clipboard whose bytes
// are not at a path on this computer: Name is its path inside the selection,
// `\` separated, and Open returns the file's contents when the remote pastes
// it. It is how the files one remote desktop copied are offered to another.
type FileSource struct {
	Name string
	// Size is the file's length; -1 when the remote did not name it, and
	// ignored for a folder.
	Size int64
	Dir  bool
	// Open returns the file's contents; nil for a folder.
	Open func() (io.ReadCloser, error)
}

// ImageClipboard is a Session that can give the picture on this computer's
// clipboard to the remote system's clipboard, so that its user pastes it: RDP
// does; VNC carries text only.
type ImageClipboard interface {
	Session
	// SetClipboardImage makes the PNG picture what the remote clipboard holds,
	// replacing the text it held before.
	SetClipboardImage(png []byte) error
}

// ImageReceiver is a Session that can take the picture the remote system put
// on its clipboard: RDP does; VNC carries text only. The workbench puts the
// picture on this computer's clipboard, so the user can paste it where they
// are working.
type ImageReceiver interface {
	Session
	// RemoteClipboardImage returns the PNG picture the remote clipboard
	// delivered since the previous call, if any.
	RemoteClipboardImage() ([]byte, bool)
}

// ClipboardSharer is a Session whose clipboard exchange can be turned on and
// off while it runs, as the status line's switch does. Off, the session neither
// sends the local clipboard nor keeps the remote's. VNC and RDP are.
type ClipboardSharer interface {
	Session
	// SetClipboardSharing turns the exchange on or off. Turning it off drops
	// what the remote already copied here; turning it on takes the remote's
	// next copy.
	SetClipboardSharing(shared bool)
}

// CommandPaste is a Session whose remote desktop pastes with Command+V
// (Meta+V) instead of Ctrl+V, as macOS does. VNC reports it for a macOS
// Screen Sharing server once it has identified it.
type CommandPaste interface {
	Session
	CommandPastes() bool
}

// WheelScaler is a Session whose server scrolls a different distance per wheel
// notch than the workbench's default. VNC reports it for macOS Screen Sharing,
// which scrolls one point per notch rather than whole lines.
type WheelScaler interface {
	Session
	// WheelPixelsPerNotch reports how many logical pixels of a scroll gesture
	// one wheel notch moves on this server. Zero keeps the workbench's default.
	WheelPixelsPerNotch() float32
}

// SetClipboardSharing resumes VNC without asking for the server's previous
// copy when that answer would overwrite text the user has kept locally.
func SetClipboardSharing(session Session, shared, keepLocal bool) {
	if shared && keepLocal {
		if next, ok := session.(interface{ ShareNextClipboardCopy() }); ok {
			next.ShareNextClipboardCopy()
			return
		}
	}
	if sharer, ok := session.(ClipboardSharer); ok {
		sharer.SetClipboardSharing(shared)
	}
}

// FileReceiver is a Session that can take files the remote system put on its
// clipboard. The files are saved beside this computer's own clipboard, so the
// user can paste them where they are working.
type FileReceiver interface {
	Session
	// RemoteFiles returns the files the remote clipboard delivered since the
	// previous call, if any. Paths names the top-level entries to put on the
	// local clipboard; Err says why none or only some arrived.
	RemoteFiles() (ReceivedFiles, bool)
	// ReceivingFiles reports the files the remote copied that are being saved
	// now, and false when none are; a change wakes the window like the rest.
	ReceivingFiles() (FileProgress, bool)
	// CancelReceivingFiles stops saving them. What arrived is deleted and
	// RemoteFiles delivers nothing for them.
	CancelReceivingFiles()
}

// FileListing is one entry of the file list a remote system's clipboard holds:
// Name is the path inside the copied selection (`\` separated), Size is the
// length the server named, and Dir says the entry is a folder.
type FileListing struct {
	Name string
	Size int64
	Dir  bool
}

// ClipboardFileList is a remote clipboard's file list, or why none arrived.
type ClipboardFileList struct {
	Files []FileListing
	// Version names this list: a read, release or download of it passes it back,
	// so one that has since been replaced is left alone.
	Version uint64
	Err     error
}

// FileLister is a Session that can take the file list the remote system put on
// its clipboard and leave the content on the server until a paste here reads
// it. The workbench promises the files to the local clipboard (Windows), so a
// copy inside the remote session transfers nothing until it is pasted; the
// promise reads the content a range at a time.
type FileLister interface {
	Session
	// RemoteFileList returns the list the remote clipboard delivered since the
	// previous call, if any.
	RemoteFileList() (ClipboardFileList, bool)
	// ReadRemoteFile returns up to length bytes at offset of the file at index
	// of the list called version. It blocks until the server answers.
	ReadRemoteFile(version uint64, index int, offset int64, length int) ([]byte, error)
	// ReleaseRemoteFileList drops the list called version and lets the server's
	// clipboard data go, once the local clipboard no longer holds the promise.
	// A newer list is left alone.
	ReleaseRemoteFileList(version uint64)
	// DownloadRemoteFileList reads the list called version into a staging
	// directory instead, for a caller that decided not to promise it; the files
	// then arrive through FileReceiver. It fails when the list is gone.
	DownloadRemoteFileList(version uint64) error
}

// FileProgress is how far files being received have come.
type FileProgress struct {
	// Name is the entry being transferred, a `/` separated path inside the selection.
	Name string
	// Done is the bytes transferred so far out of Size, which is -1 when the remote
	// did not say how large its files are.
	Done, Size int64
}

// ReceivedFiles is a remote file list saved on this computer.
type ReceivedFiles struct {
	// Paths are the top-level files and folders, absolute and local.
	Paths []string
	// Files and Folders count what arrived; Bytes is their total size.
	Files, Folders int
	Bytes          uint64
	// Skipped counts entries that could not be saved.
	Skipped int
	// Err reports a failure, including one that left only some entries saved.
	Err error
}

// FileOffer says what SetClipboardFiles put on the remote clipboard.
type FileOffer struct {
	// Files and Folders count what is offered; Bytes is the total size of the files.
	Files, Folders int
	Bytes          uint64
	// Skipped counts what could not be offered (links, devices, files the server
	// cannot take, unreadable entries) and FirstSkipped names the first. With an
	// error, FirstSkipped names the path that caused it.
	Skipped      int
	FirstSkipped string
}

// Why SetClipboardFiles refuses.
var (
	// ErrFilesUnsupported: the server does not take files through the clipboard.
	ErrFilesUnsupported = errors.New("the remote system does not take files through the clipboard")
	// ErrClipboardOff: the host shares no clipboard.
	ErrClipboardOff = errors.New("clipboard sharing is off for this host")
	// ErrClipboardNotReady: the clipboard channel is still starting.
	ErrClipboardNotReady = errors.New("the clipboard channel is not ready")
	// ErrNothingToOffer: none of the paths can be offered.
	ErrNothingToOffer = errors.New("there is nothing to offer")
	// ErrTooManyFiles: the selection is larger than one offer holds (MaxOfferFiles).
	ErrTooManyFiles = errors.New("the selection holds too many files")
	// ErrPathTooLong: a path inside the selection does not fit what the remote can name.
	ErrPathTooLong = errors.New("a path in the selection is too long")
)

// MaxOfferFiles is the most files and folders one offer holds, as RDP counts them.
const MaxOfferFiles = 20000

// Resizer is a Session whose server changes the desktop's size while the
// session runs, so that the picture can be kept the size of the pane and shown
// pixel for pixel, as a window of the remote machine would be.
type Resizer interface {
	Session
	// CanResize reports whether the server accepts Resize now. A server that
	// does not (or not yet) leaves the picture the size it was opened at.
	CanResize() bool
	// Resize asks for a width x height desktop, in device pixels, whose
	// interface is drawn at scale (see Options.Scale). The new size arrives
	// through Present, when the server has made it.
	Resize(width, height int, scale float32) error
}

// Refresher is a Session that can ask the server to repaint a desktop region.
// It is used when a desktop becomes visible again after it was out of sight.
type Refresher interface {
	Session
	Refresh(rect Rect) error
}

// FrameRefresher is a Session that can request all pixels of the current view
// on demand while keeping the connection open.
type FrameRefresher interface {
	Session
	RefreshFrame() error
}

// Screen is one display of a remote desktop as the server describes it: the
// rectangle of the remote desktop's pixels it covers, and an id the server
// keeps for that screen while it exists.
type Screen struct {
	ID uint32
	Rect
}

// ScreenSource is a Session whose server describes its desktop as screens:
// VNC's ExtendedDesktopSize pseudo-encoding or macOS Screen Sharing's
// DisplayInfo2. A server that describes none has no list.
type ScreenSource interface {
	Session
	// Screens returns the screens the server last described, in the order it
	// named them, and a version that changes whenever the list does. The list is
	// empty until the server has described it.
	Screens() (screens []Screen, version uint64)
}

// ScreenSelector is a ScreenSource that can show one of the screens it names
// alone. For VNC that is a macOS Screen Sharing server switched with
// SetDisplay, or a server whose desktop is one picture whose part the session
// asks for and shows; either way the caller names the screen by its id.
type ScreenSelector interface {
	ScreenSource
	// SelectScreen shows the screen with id alone, or all screens together
	// when id is zero. The picture the server draws arrives through Present.
	SelectScreen(id uint32) error
	// ShownScreen is the id of the screen shown alone, or zero when all of them
	// are shown together (or a region that is not one of the screens).
	ShownScreen() uint32
}

// RegionViewer is a Session that can show part of the remote desktop instead of
// all of it: one screen of a desktop the server draws as one picture, or a
// region the user chose on it. VNC is; RDP resizes the desktop instead.
type RegionViewer interface {
	Session
	// ViewRegion is the part of the remote desktop the picture shows, in the
	// remote desktop's pixels, or the zero Rect when it shows all of it.
	ViewRegion() Rect
	// SetViewRegion makes the session show rect of the remote desktop; the zero
	// Rect shows all of it again. The picture changes to the region's size, and
	// pointer and wheel positions are taken relative to the region.
	SetViewRegion(rect Rect) error
}

// SharedFolder is a local directory offered to the remote system as a drive.
type SharedFolder struct {
	// Name is the drive's name on the remote system.
	Name string
	// Path is the local directory.
	Path string
}

// Monitor is one display of a multi-monitor desktop, in the pixels of the
// remote desktop. The primary monitor's top-left corner is the origin, so a
// monitor left of or above it has a negative X or Y.
type Monitor struct {
	X, Y, Width, Height int
	// Scale is the interface scale the server draws this monitor at (see
	// Options.Scale).
	Scale float32
	// Primary marks the monitor the origin is on; exactly one is primary.
	Primary bool
}

// MonitorResizer is a Resizer whose server can show several monitors as one
// desktop, as the RDP display channel does. A Resize afterwards returns the
// desktop to one monitor.
type MonitorResizer interface {
	Resizer
	// MaxMonitors is how many monitors the server accepts: zero until its
	// display channel is open, one for a server that takes a single monitor.
	MaxMonitors() int
	// ResizeMonitors asks for the desktop the monitors make together, kept
	// in the running session. The new size arrives through Present, when the
	// server has made it.
	ResizeMonitors(monitors []Monitor) error
}

// QualityAdjuster is a Session whose colour depth and encoding can change while
// it runs, without a new connection (VNC). RDP fixes both in its handshake and
// is not one: a change there needs the session opened again.
type QualityAdjuster interface {
	Session
	// SetQuality asks the server for colorDepth bits per pixel (see
	// Options.ColorDepth) and the encoding preferred (see Options.Encoding). The
	// whole picture is sent again in the new format.
	SetQuality(colorDepth int, encoding Encoding) error
}

// LatencySource reports the latest network RTT measurement.
// A zero timestamp means no measurement is available.
type LatencySource interface {
	NetworkRTT() (time.Duration, time.Time)
}

// PointerKind is what a session's remote system last said about its pointer.
type PointerKind uint8

const (
	// PointerNone: the session has not named a pointer shape at all.
	PointerNone PointerKind = iota
	// PointerHidden: the remote system hides its pointer (full-screen video
	// and the like); the viewer hides its own and paints nothing.
	PointerHidden
	// PointerSystem: the remote asks for the local system's ordinary pointer.
	PointerSystem
	// PointerBitmap: the remote paints its pointer with PointerShape's bitmap.
	PointerBitmap
)

// PointerShape is a pointer as the remote system paints it: BGRA rows, top
// down, the color not multiplied by alpha, with the hotspot that names which
// pixel of it is the pointer's point.
//
// Invert, when not empty, holds one entry per pixel for those that show the
// inverse of the picture behind them instead of a color: the remote's
// monochrome inverting pointer, whose body is white over a dark picture and
// black over a light one. A static system cursor cannot express that, so the
// workbench makes a picture of the shape for the pointer's place, each
// inverting pixel the inverse of the picture under it, and hands that to the
// system as the pointer; the BGRA entry there is transparent and says nothing.
type PointerShape struct {
	Width, Height int
	HotX, HotY    int
	BGRA          []byte
	Invert        []bool
}

// PointerSource is a Session whose remote system names its pointer's shape.
// The workbench hands the bitmap to the system as the local pointer over the
// picture, which draws and moves it like any pointer. A shape with inverting
// pixels becomes a picture made for the pointer's place, so it follows what
// lies under the pointer.
type PointerSource interface {
	Session
	// PointerShape returns what the remote last said about its pointer, the
	// shape itself when the kind is PointerBitmap, and a version that changes
	// whenever the answer does. The BGRA bytes and the invert mask belong to
	// the caller: a session makes new ones for every shape and never writes to
	// them again.
	PointerShape() (PointerKind, PointerShape, int)
}

// Options are what a backend needs to connect that is not in its own address.
type Options struct {
	// Password is the secret the server asks for, empty if none was saved.
	Password string
	// AskPassword is called while connecting if the server wants a secret and
	// Password is empty. It may block until the user has answered; the same
	// connection then goes on. An error ends the attempt.
	AskPassword func() (string, error)
	// AskAccountPassword is called when an RDP server sends the connection on
	// to another account (a domain and user name) without its password: the
	// password of the account the user logged on with is never given to it. It
	// may block like AskPassword. Nil sends that account an empty password.
	AskAccountPassword func(domain, username string) (string, error)
	// AskCredentials obtains an account and its password for VNC RSA-AES,
	// VeNCrypt ARD or MS-Logon II. It is distinct from a legacy VNC password.
	AskCredentials func() (username, password string, err error)
	// AllowUnencrypted permits VNC's explicitly requested authentication-only
	// encryption modes; the session itself is not protected by those modes.
	AllowUnencrypted bool
	// ServerName is the user-entered VNC host for TLS verification when the
	// actual connection goes through a tunnel or proxy.
	ServerName string
	// Notify is called, from any goroutine, when the session has something new:
	// a changed picture, a clipboard, the end of the connection. It must not
	// block.
	Notify func()
	// Encrypted says the stream the Dialer returns is already protected, as a
	// channel through an SSH connection is: the backend reports it in Info.
	Encrypted bool
	// Clipboard starts the clipboard crossing in both directions. Off, the
	// backend neither sends the local clipboard nor keeps the remote's; a
	// backend that implements ClipboardSharer can turn it on while it runs.
	Clipboard bool
	// ShowLocalPointer keeps the local system pointer visible when a VNC
	// server sends no visible pointer shape: an empty (0x0) shape or a mask
	// with no opaque pixel. A server on a headless X display, such as
	// x0vncserver without a physical mouse, may send such a shape and the
	// remote desktop shows no pointer to aim with; this shows the local one.
	// Off keeps the server's pointer hidden, so a pointer the server paints
	// into the picture is not doubled. RDP and SPICE ignore it.
	ShowLocalPointer bool
	// DeferClipboardFiles asks a backend whose protocol can do it to deliver
	// the remote clipboard's file list without its content, so the caller reads
	// the content later (see FileLister): when a local paste asks for it, or
	// once the user has decided to receive the files. A backend that cannot
	// leaves it false and downloads as usual.
	DeferClipboardFiles bool
	// Audio plays the remote system's sound on this computer's default output
	// device. Off, the backend asks the server for no audio at all. A machine
	// whose device cannot be opened, or whose server offers no PCM format,
	// simply plays nothing; the connection is unaffected.
	Audio bool
	// Microphone redirects this computer's default input device to the remote
	// system when the backend supports it (RDP). Off, the backend asks the
	// server for no microphone redirection. A machine whose input device cannot
	// be opened simply sends no microphone audio; the connection is unaffected.
	Microphone bool
	// DirectTCP permits measuring the socket RTT. A relay or proxy socket
	// measures only the first hop and must leave this false.
	DirectTCP bool
	// SharedFolders are local directories the remote system sees as drives
	// (RDP drive redirection). The server reads and writes them with this
	// user's rights, confined to each directory. Backends without drive
	// redirection ignore them.
	SharedFolders []SharedFolder
	// AlternateShell is the program an RDP server starts instead of its
	// default desktop shell. Bastion hosts that hand out one-time single
	// sign-on credentials through this field (ActiveX StartProgram, FreeRDP
	// /shell) need it. Empty asks for the normal desktop; VNC ignores it.
	AlternateShell string
	// TimeZone returns this computer's time zone as it is now, which an RDP
	// server that redirects the client's time zone shows the session's clock
	// by. Nil means time.Local, which Go reads once when the process starts.
	TimeZone func() *time.Location
	// Console asks an RDP server for its console (administrative) session
	// instead of a new one, as mstsc /admin does. Windows decides whether the
	// request is granted: the account still needs the right to log on, and what
	// happens when someone is already at the console is its decision, not the
	// client's. VNC has no such session.
	Console bool
	// LockKeys is which of this computer's lock keys are on when the connection
	// opens. A backend whose protocol carries the state (RDP) tells the remote
	// system during the handshake, so a session that starts with Caps Lock on
	// types capitals on both sides from the first key; a backend that has no
	// such message (VNC) ignores it. The state is asked for again through
	// LockKeySynchronizer while the session runs.
	LockKeys LockKeys
	// StandardSecurity makes an RDP connection use Standard RDP Security only,
	// with no TLS and no NLA, for a server that offers nothing else or whose
	// administrator chose that layer. Its traffic is encrypted from a server key
	// that is never authenticated, so anyone on the path can read and alter the
	// session; the backend reports the connection as not encrypted. VNC chooses
	// its security types with the server and ignores this.
	StandardSecurity bool
	// AllowStandardSecurity lets an RDP connection that asks for TLS and NLA
	// accept Standard RDP Security from a server that offers nothing else, as
	// the Windows client does once its user agreed. A server that offers TLS
	// is still connected with TLS. The backend reports a session that fell
	// back as not encrypted.
	AllowStandardSecurity bool
	// TLSOnly makes an RDP connection use TLS without CredSSP.
	TLSOnly bool
	// LegacyTLS lets an RDP connection offer the TLS suites that use RSA key
	// exchange (with AES-CBC, AES-GCM or 3DES) to a server that offers nothing newer.
	// They have no forward secrecy and CBC has known weaknesses, so this is an
	// explicit accommodation for an old server, not a default. Modern suites
	// stay in the offer; VNC ignores this.
	LegacyTLS bool
	// RawNTLM starts an RDP connection's CredSSP with unwrapped NTLM tokens
	// instead of SPNEGO, for a server whose SPNEGO support is broken. TLS,
	// NTLMv2 MIC/channel binding and the CredSSP public-key check stay in
	// force. VNC ignores this.
	RawNTLM bool
	// NoH264 keeps an RDP connection from offering H.264 (AVC) to the server,
	// which then paints with RemoteFX or ClearCodec, for a machine that decodes
	// it slowly or a server whose H.264 stream is wrong. VNC ignores this.
	NoH264 bool
	// ColorDepth is the bits per pixel to ask the server for, to spend less
	// bandwidth at the cost of colours: 32, 16 or 8 for VNC, 32, 24 or 16 for
	// RDP. Zero, and any depth the protocol has no format for, is 32. An RDP
	// depth below 32 also leaves out the graphics pipeline, which draws in 32
	// bits whatever the session's depth says, so that the server sends the
	// bitmaps at the depth asked for.
	ColorDepth int
	// Encoding selects bitmap updates for RDP or the preferred pixel encoding
	// for VNC. The zero value keeps the protocol default.
	Encoding Encoding
	// Effects is which visual effects an RDP server may render into the session.
	// Nil is DefaultEffects. VNC ignores it: its server draws the desktop as it
	// is.
	Effects *Effects
	// Username and Domain are the account a protocol with accounts signs in as.
	// VNC account authentication uses Username; Domain belongs to RDP.
	Username, Domain string
	// Width and Height are the size, in device pixels, of the desktop to ask for
	// when the protocol lets the client choose it (RDP); zero lets the backend
	// choose.
	Width, Height int
	// Scale is the device pixels the client shows per logical pixel (1 for a
	// 100% display, 1.25 for 125%). A backend that can tell the server draws
	// its interface at that scale (RDP), so that text and controls come out the
	// size the user's own display makes them; zero is 1.
	Scale float32
	// TLS makes a SPICE connection use TLS. SPICE has a separate TLS port:
	// the client dials its address and runs the TLS handshake before any SPICE
	// bytes, rather than upgrading a plaintext connection. VNC and RDP choose
	// their security from the protocol and ignore this.
	TLS bool
	// VerifyCertificate checks a VNC, SPICE or RDP server's DER certificate before
	// any secret is sent. address is the user-entered name used for pinning.
	// A callback error ends the connection. VNC uses CA and hostname verification when nil.
	// Nil is only used by tests for
	// SPICE (and never for RDP, which verifies against the server's identity).
	VerifyCertificate func(address string, der []byte) error
	// VerifyServerKey checks a RealVNC server's canonical PKIX RSA public key
	// before the client sends credentials. Nil does not trust an RSA-AES server.
	VerifyServerKey func(address string, publicKeyDER []byte) error
}

// Encoding selects how the server sends remote desktop pictures.
type Encoding string

const (
	// EncodingAuto lets the client list the encodings in the order of its
	// choice: the most compact first.
	EncodingAuto Encoding = ""
	// EncodingBitmap asks for the RDP bitmap and drawing-order path without
	// the graphics pipeline. Bitmap compression and caching are still allowed.
	EncodingBitmap Encoding = "bitmap"
	// EncodingZRLE is compact and cheap to decode; the usual choice of a slow link.
	EncodingZRLE Encoding = "zrle"
	// EncodingHextile is lighter on the server's processor than ZRLE and
	// heavier on the network.
	EncodingHextile Encoding = "hextile"
	// EncodingRaw is uncompressed pixels: the least work for both ends and the
	// most bytes, for a fast local link.
	EncodingRaw Encoding = "raw"
)

// ValidVNC reports whether encoding is a VNC encoding preference.
func (encoding Encoding) ValidVNC() bool {
	switch encoding {
	case EncodingAuto, EncodingZRLE, EncodingHextile, EncodingRaw:
		return true
	}
	return false
}

// Effects are the visual effects of a remote Windows session: each one that is
// on costs bandwidth on the screen updates it produces, and the experience
// settings of Windows' own remote desktop client switch the same ones.
type Effects struct {
	// Wallpaper shows the desktop background picture instead of a plain colour.
	Wallpaper bool `json:"wallpaper,omitempty"`
	// FontSmoothing smooths the edges of text (ClearType).
	FontSmoothing bool `json:"font_smoothing,omitempty"`
	// Composition renders windows with the desktop window manager (transparent
	// glass, live thumbnails).
	Composition bool `json:"composition,omitempty"`
	// WindowDrag shows a window's contents while it is dragged, instead of only
	// its outline.
	WindowDrag bool `json:"window_drag,omitempty"`
	// Animations animates menus and windows.
	Animations bool `json:"animations,omitempty"`
	// Themes draws windows and controls in the system's visual style.
	Themes bool `json:"themes,omitempty"`
	// CursorShadow draws a shadow under the pointer.
	CursorShadow bool `json:"cursor_shadow,omitempty"`
}

// DefaultEffects are the effects of a host that never chose: what a session
// has always had, with the effects that cost the most (the wallpaper, window
// contents while dragging, animations, composition) off.
func DefaultEffects() Effects {
	return Effects{FontSmoothing: true, Themes: true, CursorShadow: true}
}

// Dialer opens the byte stream to the server: a direct TCP connection, or a
// channel through an SSH connection, or one through a proxy.
type Dialer func(ctx context.Context, network, address string) (net.Conn, error)

// ClipboardOfferStatus describes the current remote format announcement.
type ClipboardOfferStatus struct {
	Version                            uint64
	RemoteVersion                      uint64 // last server announcement, unaffected by local offers
	FileOfferStart                     uint64 // first announcement of the current file selection
	Ready, Pending, Accepted, Rejected bool
	HasFiles                           bool // current remote announcement contains file formats
	FileListPending                    bool // waiting for the current remote file descriptors
}
type ClipboardConfirmer interface {
	ClipboardOfferStatus() ClipboardOfferStatus
	InvalidateClipboardReads()
}
