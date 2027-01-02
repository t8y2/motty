package workbench

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/ui"
	"motty/internal/desktop"
	"motty/internal/desktop/rdp"
	"motty/internal/memlimit"
	"motty/internal/sessionlog"
	"motty/internal/sshconn"
	layoutcore "motty/internal/workspace"
)

// The tab of a remote desktop (VNC today; see docs/remote-desktop.md): the
// picture the server draws, scaled into the pane, and the pointer, keys, text
// and clipboard that go back. Everything here works on desktop.Session, so a
// second protocol needs no change in this file.

var desktopHits = tree.Feature("desktop")

var (
	hitDesktopFit         = tree.ID(desktopHits, "fit")
	hitDesktopActual      = tree.ID(desktopHits, "actual")
	hitDesktopCapture     = tree.ID(desktopHits, "capture")
	hitDesktopCtrlAltDel  = tree.ID(desktopHits, "ctrl-alt-del")
	hitDesktopLogin       = tree.ID(desktopHits, "type-login-password")
	hitDesktopReconnect   = tree.ID(desktopHits, "reconnect")
	hitDesktopFullscreen  = tree.ID(desktopHits, "fullscreen")
	hitDesktopBarPin      = tree.ID(desktopHits, "bar-pin")
	hitDesktopBarMinimize = tree.ID(desktopHits, "bar-minimize")
	hitDesktopBarDock     = tree.ID(desktopHits, "bar-dock")
	hitDesktopBarDrag     = tree.ID(desktopHits, "bar-drag")
	hitDesktopLatency     = tree.ID(desktopHits, "latency")
	hitDesktopClipboard   = tree.ID(desktopHits, "clipboard")
	hitDesktopRefresh     = tree.ID(desktopHits, "refresh")
	hitDesktopQuality     = tree.ID(desktopHits, "quality")
	hitDesktopDisplay     = tree.ID(desktopHits, "display")
	hitDesktopResolution  = tree.ID(desktopHits, "resolution")
	hitDesktopAIStop      = tree.ID(desktopHits, "ai-stop")
	hitDesktopReadOnly    = tree.ID(desktopHits, "read-only")
	hitDesktopHideBars    = tree.ID(desktopHits, "hide-bars")

	hitDesktopSecurity       = tree.ID(desktopHits, "security")
	hitDesktopSecurityStatus = tree.ID(desktopHits, "security-status")
)

const (
	desktopStripHeight = float32(24)
	// desktopEscapeChord releases the keyboard from the remote desktop, and takes
	// it again. It is a fixed chord, because while the keyboard is captured no
	// configurable shortcut of Motty can run to change it.
	desktopEscapeChord = "Ctrl+Alt+G"
	// desktopWheelStep is how far a scroll must travel, in logical pixels, to
	// count as one notch of a wheel.
	desktopWheelStep = float32(40)
	desktopMaxScale  = float32(4)
	// desktopResizeDelay is how long the pane must keep its size before a server
	// that follows it is asked for a desktop of that size: a window being dragged
	// would otherwise ask for a new desktop at every step.
	desktopResizeDelay = 250 * time.Millisecond
	// desktopKeyboardLabelMinWidth is the narrowest desktop bar that names the
	// keyboard's owner in words on its switch. A narrower bar keeps the compact
	// icon so its title and other tools still have room.
	desktopKeyboardLabelMinWidth = float32(900)
)

// desktopEscapeKeys is the escape chord as the menus show it, one keycap a key.
var desktopEscapeKeys = strings.Split(desktopEscapeChord, "+")

type desktopView struct {
	session   desktop.Session
	surface   gfx.Surface
	clipboard bool
	// readOnly is a VNC host's choice to show the remote picture without sending
	// it any keyboard, pointer or clipboard input.
	readOnly bool
	// fit scales the picture to the pane; off shows it at its own size, panning
	// with the pointer when it is larger than the pane.
	fit bool
	// released hands the keyboard back to Motty (its shortcuts work, nothing is
	// sent) until the escape chord takes it again.
	released bool
	ended    bool
	active   bool
	pointer  gfx.Point // the pointer in page coordinates, last seen over the picture
	buttons  desktop.Buttons
	// held is the keys pressed on the remote side and not yet released, so a
	// release is sent only for a press that was.
	held  []heldKey
	wheel gfx.Point
	// sentClip is the text this side last gave the remote clipboard and sentImage
	// the picture: an unchanged clipboard is not offered again, and whichever
	// format is offered replaces the other one on the remote side.
	shareActive      bool
	shareKnown       bool
	sharedGeneration uint64
	// A VNC can detect local edits while inactive even without a watcher.
	inactiveClipboard      desktopClipboardHold
	inactiveClipboardKnown bool
	pasteVersion           uint64
	pasteGeneration        uint64
	pasteSequence          uint32
	pasteDeadline          time.Time
	pasteStop              func()
	sentClip               string
	sentImage              imageDigest
	// writtenClip records the last remote text or picture write made to the
	// local clipboard so its asynchronous OS notification is not mistaken for
	// a new local copy.
	writtenClip desktopClipboardWrite
	// imageReceive is the remote picture that was in flight when the user left
	// the window for another application.
	imageReceive desktopImageReceive
	// ai is the assistant working the desktop, nil when it is not.
	ai *desktopAI
	// files is the transfer of files from this computer to the remote clipboard.
	files desktopFiles
	// chromeless is the host's choice to show only the picture: no bar above it
	// and no status line under it. Their controls move to the tab's menu, and
	// the capture note to a corner of the picture.
	chromeless   bool
	fullscreen   bool
	focusPending bool
	// width and height are the picture's size as last presented.
	width, height int
	// account is the system account the session's server authenticated, when the
	// session still holds it: a login window of the server's own needs that
	// password typed (macOS Screen Sharing), and the protocol cannot sign in.
	// nil when the session named no account.
	account desktop.AccountSource
	// resizer is the session when its server can change the picture's size to
	// follow the pane, nil for one that cannot (VNC).
	resizer desktop.Resizer
	// span is the displays a fullscreen window covers when the remote desktop
	// is made of several monitors, nil when it is one picture of the window;
	// spanSent says the server was last given such a layout, so that leaving
	// fullscreen asks for the pane's single desktop again even when its size
	// happens to be the same.
	span     []app.Monitor
	spanSent bool
	// followScale says the server is asked for the display's scale, not 100%:
	// the host follows this display, by choice or by the platform's default
	// (Host.followsDisplayScale). It is fixed
	// when the connection opens, so the size the handshake asked for and every
	// resize after it are at the same scale.
	followScale bool
	// pointerKind, pointerShape and pointerVersion are what the remote last
	// said about its pointer; cursorImage is the shape made for the system to
	// draw as the pointer, at cursorScale. A session that names no shape
	// leaves all of it empty.
	pointerKind    desktop.PointerKind
	pointerShape   desktop.PointerShape
	pointerVersion int
	cursorImage    *gfx.CursorImage
	cursorScale    float32
	// inverted is whether the remote's pointer shows the picture through its
	// body (see desktop.PointerShape.Invert). A system cursor image cannot
	// express that, so the workbench makes one from the shape and the picture
	// under it for the pointer's place, and the system draws and moves it like
	// any pointer. cursorInverted is that picture at cursorInvertedScale and
	// cursorPixels its two alternating buffers, so the picture the system holds
	// stays immutable while the next is built; the hit asks for the one at each
	// pointer place through cursorAt.
	inverted            bool
	cursorInverted      *gfx.CursorImage
	cursorInvertedScale float32
	cursorPixels        [2][]byte
	cursorPixelSlot     int
	cursorAt            gfx.CursorImageFunc
	// pixelScale is the device pixels per logical pixel as last painted, and area
	// where the picture was shown, in the page's coordinates.
	pixelScale float32
	area       gfx.Rect
	// asked is the size and scale the server was last given, or had when the
	// picture first came; pending is a different one the pane has taken, waiting
	// since pendingSince to be sure it stays (see desktopResizeDelay).
	asked, pending    desktopTarget
	reconnectOnResize bool
	resizeReady       bool
	pendingSince      time.Duration
	settling          bool
	// qualityMenu is whether the quality menu of the bar is open.
	qualityMenu bool
	// screenMenu is whether the displays menu of the bar is open.
	screenMenu bool
	// screens is the screen layout the server last named (see
	// desktop.ScreenSource) and screensVersion the version it came with.
	screens        []desktop.Screen
	screensVersion uint64
	// screenID is the screen the host chose to show, zero when the host shows
	// the whole desktop or a region the user drew.
	screenID uint32
	// picking is whether the user is drawing the region of the desktop to show
	// on the picture; pickFrom and pickTo are the drag's ends in page
	// coordinates, and pickPrevious and pickPreviousScreen what was shown
	// before the pick started, for a cancelled one.
	picking            bool
	pickDragging       bool
	pickFrom, pickTo   gfx.Point
	pickPrevious       desktop.Rect
	pickPreviousScreen uint32
	// resolutionMenu is whether the resolution menu of an RDP bar is open.
	resolutionMenu bool
	// dockMenu is whether the fullscreen bar's dock menu is open.
	dockMenu bool

	securityInfo   desktop.Info
	securityLocale string
	securityStatus string
}

// imageDigest identifies the picture a desktop's clipboard was last given, so the
// same one is not offered by every click; the zero value says none was.
type imageDigest [sha256.Size]byte

// desktopTarget is the desktop a pane wants of a server that follows it: as
// many pixels as the pane has at the scale the server is asked for, and that
// scale.
type desktopTarget struct {
	width, height int
	scale         float32
}

// desktopTargetFor is the desktop that fills area exactly at an interface scale.
// The width is even, as a server's display channel needs it.
func desktopTargetFor(area gfx.Rect, scale float32) desktopTarget {
	if scale <= 0 {
		scale = 1
	}
	return desktopTarget{
		width:  int(math.Floor(float64(area.Width)*float64(scale)+1e-3)) &^ 1,
		height: int(math.Floor(float64(area.Height)*float64(scale) + 1e-3)),
		scale:  scale,
	}
}

func newDesktopView(session desktop.Session, clipboard bool) *desktopView {
	view := &desktopView{session: session, clipboard: clipboard, fit: true, active: true}
	view.resizer, _ = session.(desktop.Resizer)
	view.cursorAt = view.cursorImageAt
	view.files.remote, _ = session.(desktop.FileClipboard)
	trackDesktopPicture(view)
	return view
}

// desktopPictures tracks the remote desktops open in this process so the heap
// soft limit follows the pictures shown. Every window of one process shares the
// same heap, so the registry is shared too, not kept per window.
var desktopPictures struct {
	sync.Mutex
	views map[*desktopView]memlimit.Size
}

func trackDesktopPicture(view *desktopView) {
	desktopPictures.Lock()
	if desktopPictures.views == nil {
		desktopPictures.views = make(map[*desktopView]memlimit.Size)
	}
	desktopPictures.views[view] = memlimit.Size{}
	desktopPictures.Unlock()
	applyDesktopMemoryLimit()
}

func untrackDesktopPicture(view *desktopView) {
	desktopPictures.Lock()
	delete(desktopPictures.views, view)
	desktopPictures.Unlock()
	applyDesktopMemoryLimit()
}

// noteDesktopSize records a picture's size and moves the limit when it changed.
// It does nothing on the frames where the size stayed the same.
func noteDesktopSize(view *desktopView, width, height int) {
	desktopPictures.Lock()
	old, tracked := desktopPictures.views[view]
	size := memlimit.Size{Width: width, Height: height}
	if !tracked || old == size {
		desktopPictures.Unlock()
		return
	}
	desktopPictures.views[view] = size
	desktopPictures.Unlock()
	applyDesktopMemoryLimit()
}

// applyDesktopMemoryLimit gives the runtime the soft limit for every picture
// shown, or removes the limit when no remote desktop is open.
func applyDesktopMemoryLimit() {
	desktopPictures.Lock()
	sizes := make([]memlimit.Size, 0, len(desktopPictures.views))
	for _, size := range desktopPictures.views {
		sizes = append(sizes, size)
	}
	desktopPictures.Unlock()
	memlimit.Apply(memlimit.ForDesktops(sizes))
}

// follows reports whether the server can change its desktop's size, so in Fit
// mode the picture is made the size of the pane instead of scaled to it.
func (view *desktopView) follows() bool {
	return view.resizer != nil && view.resizer.CanResize()
}

// following reports whether Fit mode can ask the server to follow the pane.
func (view *desktopView) following() bool {
	return view.fit && view.follows()
}

// followingIn keeps the picture at its native scale while a resize is pending.
// If the pane is smaller than RDP allows, the server's picture will stay too
// large, so Fit must scale it locally even with display control available.
func (view *desktopView) followingIn(area gfx.Rect) bool {
	if !view.following() {
		return false
	}
	target := desktopTargetFor(area, view.remoteScale())
	if view.width <= target.width && view.height <= target.height {
		return true
	}
	return rdp.ValidSize(target.width, target.height) || !view.isRDP()
}

// displayScale is the device pixels per logical pixel as last painted.
func (view *desktopView) displayScale() float32 {
	if view.pixelScale <= 0 {
		return 1
	}
	return view.pixelScale
}

// remoteScale is the interface scale the server is asked for: the display's
// when the host follows it, 100% otherwise.
func (view *desktopView) remoteScale() float32 {
	if view.followScale {
		return view.displayScale()
	}
	return 1
}

// logicalPerPixel is the logical size of one picture pixel shown pixel for pixel.
func (view *desktopView) logicalPerPixel() float32 {
	return 1 / view.displayScale()
}

// oneToOne reports whether the picture is drawn one picture pixel to one device
// pixel: at 100% whatever the server's size is, and in Fit mode for the pane's
// own picture when its scale is the display's (a display at 100%, or a host that
// follows the display). On a scaled display a picture at 100% is the pane's
// logical size, and is drawn scaled up to it.
func (view *desktopView) oneToOne() bool {
	return !view.fit || (view.followingIn(view.area) && view.remoteScale() == view.displayScale())
}

// pointerScale is the image pixels per logical pixel of the remote's pointer
// shapes: the picture's own scale, as the server draws its pointer in picture
// pixels. The pointer therefore covers the same picture pixels at every size
// the picture is shown at: the pane's own picture at the scale the server was
// asked for, a picture shown pixel for pixel at the display's scale, and a
// picture scaled to the pane at the scale it is scaled by.
func (view *desktopView) pointerScale() float32 {
	_, scale := view.place(view.area)
	if scale <= 0 {
		return 1
	}
	return 1 / scale
}

func (view *desktopView) close() {
	if view.pasteStop != nil {
		view.pasteStop()
		view.pasteStop = nil
	}
	view.files.epoch.Add(1)
	view.files.stopGuestFiles()
	view.haltAI(desktopDisconnected)
	untrackDesktopPicture(view)
	if view.session != nil {
		view.session.Close()
	}
}

// closeDesktop discards the picture when its tab or window goes away or the
// session replaces it. A disconnected tab still displays its last picture.
func (session *Session) closeDesktop() {
	if session.desk != nil {
		session.desk.close()
		session.desk = nil
	}
}

// present brings the picture up to date and reports whether it changed.
func (view *desktopView) present() bool {
	view.syncScreens()
	changed := view.session.Present(&view.surface)
	if changed {
		view.width, view.height = view.surface.Size()
		noteDesktopSize(view, view.width, view.height)
	}
	if !view.ended {
		view.presentPointer()
	}
	return changed
}

// presentPointer takes what the remote last said about its pointer, and
// forgets the cursor made from the shape before it when that changed.
func (view *desktopView) presentPointer() {
	source, ok := view.session.(desktop.PointerSource)
	if !ok {
		return
	}
	kind, shape, version := source.PointerShape()
	if version == view.pointerVersion {
		return
	}
	view.pointerVersion, view.pointerKind, view.pointerShape = version, kind, shape
	view.cursorImage = nil
	view.cursorInverted = nil
	view.inverted = pointerShapeInverts(kind, shape)
}

// pointerShapeInverts reports whether the remote's shape has pixels that show
// the inverse of the picture behind them, the one thing a system cursor image
// cannot express.
func pointerShapeInverts(kind desktop.PointerKind, shape desktop.PointerShape) bool {
	if kind != desktop.PointerBitmap || shape.Width < 1 || shape.Height < 1 ||
		shape.Width > gfx.MaxCursorImageSize || shape.Height > gfx.MaxCursorImageSize ||
		len(shape.BGRA) != shape.Width*shape.Height*4 || len(shape.Invert) != shape.Width*shape.Height {
		return false
	}
	for _, inverts := range shape.Invert {
		if inverts {
			return true
		}
	}
	return false
}

// pointerCursor is the cursor over the remote's picture: the system draws the
// shape the remote names as its own pointer, hides it where the remote hides
// its own, and shows the ordinary one where the remote asks for it. The
// crosshair stays for a remote that has named nothing. An inverting shape goes
// through cursorImageAt instead, because its body takes its colour from the
// picture under it. scale is the image pixels per logical pixel the shape is
// made for (pointerScale).
func (view *desktopView) pointerCursor(scale float32) (gfx.PointerCursor, *gfx.CursorImage) {
	if view.ended || view.readOnly {
		return gfx.PointerCursorDefault, nil
	}
	switch view.pointerKind {
	case desktop.PointerHidden:
		return gfx.PointerCursorHidden, nil
	case desktop.PointerSystem:
		return gfx.PointerCursorDefault, nil
	case desktop.PointerBitmap:
		if view.cursorImage == nil || view.cursorScale != scale {
			shape := view.pointerShape
			hotX, hotY := min(max(shape.HotX, 0), shape.Width-1), min(max(shape.HotY, 0), shape.Height-1)
			image, err := gfx.NewCursorImage(shape.Width, shape.Height, hotX, hotY, scale, shape.BGRA)
			if err != nil {
				return gfx.PointerCursorDefault, nil // a shape no system could draw: the ordinary pointer
			}
			view.cursorImage, view.cursorScale = image, scale
		}
		return gfx.PointerCursorImage, view.cursorImage
	}
	return gfx.PointerCursorCrosshair, nil
}

// cursorImageAt is the system pointer over the remote's picture at at: the
// remote's shape, with each pixel that shows the picture through it the
// inverse of the picture under it there. The image is at pointerScale, so the
// pointer is the size of every other shape the remote names, and the
// system draws and moves it like any pointer. The same image comes back while
// the pixels it would show do not change: a pointer over one surface costs no
// new cursor, and moving it costs no repaint. A new position over other pixels,
// or a changed picture under it, makes a new one.
func (view *desktopView) cursorImageAt(at gfx.Point) *gfx.CursorImage {
	shape := view.pointerShape
	if !view.inverted || view.ended || view.pointerKind != desktop.PointerBitmap ||
		shape.Width < 1 || shape.Height < 1 ||
		len(shape.BGRA) != shape.Width*shape.Height*4 || len(shape.Invert) != shape.Width*shape.Height {
		return nil
	}
	pictureWidth, pictureHeight := view.surface.Size()
	if pictureWidth < 1 || pictureHeight < 1 {
		return nil
	}
	pixelScale := view.pointerScale()
	origin, scale := view.place(view.area)
	if scale <= 0 {
		scale = 1
	}
	hotX, hotY := min(max(shape.HotX, 0), shape.Width-1), min(max(shape.HotY, 0), shape.Height-1)
	// Each image pixel is read from the picture at its centre, measured from the
	// shape's hotspot.
	needed := shape.Width * shape.Height * 4
	slot := view.cursorPixelSlot
	if cap(view.cursorPixels[slot]) < needed {
		view.cursorPixels[slot] = make([]byte, needed)
	}
	pixels := view.cursorPixels[slot][:needed]
	for y := 0; y < shape.Height; y++ {
		for x := 0; x < shape.Width; x++ {
			index := y*shape.Width + x
			at4 := index * 4
			copy(pixels[at4:at4+4], shape.BGRA[at4:at4+4])
			if !shape.Invert[index] {
				continue
			}
			pageX := at.X + (float32(x-hotX)+0.5)/pixelScale
			pageY := at.Y + (float32(y-hotY)+0.5)/pixelScale
			remoteX := min(max(int(math.Floor((float64(pageX-origin.X))/float64(scale))), 0), pictureWidth-1)
			remoteY := min(max(int(math.Floor((float64(pageY-origin.Y))/float64(scale))), 0), pictureHeight-1)
			blue, green, red, _, ok := view.surface.Pixel(remoteX, remoteY)
			if !ok {
				pixels[at4], pixels[at4+1], pixels[at4+2], pixels[at4+3] = 0, 0, 0, 0
				continue
			}
			pixels[at4], pixels[at4+1], pixels[at4+2], pixels[at4+3] = 255-blue, 255-green, 255-red, 255
		}
	}
	if view.cursorInverted != nil && view.cursorInvertedScale == pixelScale && bytes.Equal(pixels, view.cursorInverted.Pixels()) {
		return view.cursorInverted
	}
	image, err := gfx.NewCursorImage(shape.Width, shape.Height, hotX, hotY, pixelScale, pixels)
	if err != nil {
		return nil
	}
	view.cursorInverted, view.cursorInvertedScale = image, pixelScale
	view.cursorPixelSlot = 1 - slot
	return image
}

// desktopGeometry is where a remote-desktop page puts things, in the page's own
// coordinates: the bar under the window bar, the area the picture is shown in,
// and the status line under it. Painting and input both use it.
type desktopGeometry struct {
	area  gfx.Rect
	strip gfx.Rect
}

// desktopLayout places the page for a pane of size. A host that asked for the
// bars gone (Chromeless) gives their room to the picture: the page is the window
// bar and the picture, nothing between.
func desktopLayout(size gfx.Size, chromeless bool) desktopGeometry {
	top := windowBarHeight
	bottom := desktopStripHeight
	if chromeless {
		bottom = 0
	} else {
		top += infoBarHeight
	}
	height := max(size.Height-top-bottom, 0)
	return desktopGeometry{
		area:  gfx.Rect{Y: top, Width: size.Width, Height: height},
		strip: gfx.Rect{Y: top + height, Width: size.Width, Height: min(bottom, max(size.Height-top, 0))},
	}
}

// desktopGeometryAt places the page in a pane: the same geometry desktopLayout
// gives a page-sized area, moved to the pane. The pane's top is where the window
// bar ends, so the page's own windowBarHeight offset is taken back out.
func desktopGeometryAt(bounds gfx.Rect, chromeless bool) desktopGeometry {
	geometry := desktopLayout(gfx.Size{Width: bounds.Width, Height: bounds.Height + windowBarHeight}, chromeless)
	geometry.area.X += bounds.X
	geometry.area.Y += bounds.Y - windowBarHeight
	geometry.strip.X += bounds.X
	geometry.strip.Y += bounds.Y - windowBarHeight
	return geometry
}

// layout is desktopGeometryAt for the pane the view is shown in, or the whole
// window for a fullscreen desktop.
func (view *desktopView) layout(bounds gfx.Rect) desktopGeometry {
	if view.fullscreen {
		return desktopGeometry{area: gfx.Rect{Width: bounds.Width, Height: bounds.Height}}
	}
	return desktopGeometryAt(bounds, view.chromeless)
}

// place says where the picture sits in area and at what scale (logical pixels
// per picture pixel). A picture shown pixel for pixel starts at the top left of
// the area, as the window of a remote machine does, and sits on a device pixel.
func (view *desktopView) place(area gfx.Rect) (origin gfx.Point, scale float32) {
	width, height := float32(view.width), float32(view.height)
	if width <= 0 || height <= 0 || area.Width <= 0 || area.Height <= 0 {
		return gfx.Point{X: area.X, Y: area.Y}, 1
	}
	following := view.followingIn(area)
	switch {
	case following:
		scale = 1 / view.remoteScale()
	case !view.fit:
		scale = view.logicalPerPixel()
	default:
		scale = min(area.Width/width, area.Height/height, desktopMaxScale)
	}
	shownWidth, shownHeight := width*scale, height*scale
	axis := func(start, room, shown, pointer float32) float32 {
		if following {
			return start
		}
		if shown <= room {
			return start + (room-shown)/2
		}
		// Larger than the pane: the part shown follows the pointer, so that the
		// remote pixel under the pointer stays under it.
		fraction := min(max((pointer-start)/room, 0), 1)
		return start - fraction*(shown-room)
	}
	origin = gfx.Point{
		X: axis(area.X, area.Width, shownWidth, view.pointer.X),
		Y: axis(area.Y, area.Height, shownHeight, view.pointer.Y),
	}
	if (!view.fit || following) && view.pixelScale > 0 {
		snap := func(value float32) float32 {
			return float32(math.Floor(float64(value)*float64(view.pixelScale)+0.5)) / view.pixelScale
		}
		origin = gfx.Point{X: snap(origin.X), Y: snap(origin.Y)}
	}
	return origin, scale
}

// remote converts a page point to a pixel of the remote picture, clamped to it.
func (view *desktopView) remote(area gfx.Rect, x, y float32) (int, int) {
	origin, scale := view.place(area)
	rx := int(math.Floor(float64((x - origin.X) / scale)))
	ry := int(math.Floor(float64((y - origin.Y) / scale)))
	return min(max(rx, 0), max(view.width-1, 0)), min(max(ry, 0), max(view.height-1, 0))
}

// desktopBounds is the rectangle the desktop is shown in, in window coordinates:
// its pane, or the whole window when it is fullscreen.
func (state *State) desktopBounds(session *Session) gfx.Rect {
	return state.desktopBoundsAt(session, state.viewport)
}

func (state *State) desktopBoundsAt(session *Session, size gfx.Size) gfx.Rect {
	return toolbarLayout{State: state}.desktopBounds(session, size)
}

func (layout toolbarLayout) desktopBounds(session *Session, size gfx.Size) gfx.Rect {
	if session.desk != nil && session.desk.fullscreen {
		return gfx.Rect{Width: size.Width, Height: size.Height}
	}
	if bounds, ok := layout.paneWindowBounds(session.ID, size); ok {
		return bounds
	}
	return gfx.Rect{Width: size.Width, Height: size.Height}
}

// desktopGeometry is where the session's desktop puts its bars and picture.
func (state *State) desktopGeometry(session *Session) desktopGeometry {
	return session.desk.layout(state.desktopBounds(session))
}

// desktopGeometryAtSize is desktopGeometry for an event's viewport, which may be
// newer than the last paint.
func (state *State) desktopGeometryAtSize(session *Session, size gfx.Size) desktopGeometry {
	return session.desk.layout(state.desktopBoundsAt(session, size))
}

// openDesktop starts showing the desktop a connection has brought up.
func (state *State) openDesktop(session *Session) {
	source, ok := session.conn.(desktopSource)
	var remote desktop.Session
	if ok {
		remote = source.Desktop()
	}
	if remote == nil {
		session.term.ended = true
		session.tone = toneFail
		session.err, session.shellFailed = fmt.Errorf("%s", state.messages.Desktop.ErrNoDesktop), true
		session.finished = state.now()
		// The transport connected but there is no desktop to show: the journal
		// records a failed session rather than a usable one.
		state.submitSessionLogEvent(session, sessionlog.EventShellFailed, 0)
		state.finishSessionLog(session, sessionlog.StatusFailed, sessionlog.ReasonShellFailed)
		state.describe(session)
		return
	}
	session.closeDesktop()
	session.desk = newDesktopView(remote, session.host.Clipboard && !session.host.desktopReadOnly())
	session.desk.readOnly = session.host.desktopReadOnly()
	state.restoreDesktopViewRegion(session)
	if account, ok := remote.(desktop.AccountSource); ok {
		if _, _, held := account.Account(); held {
			// Only a session that named a system account can type it at a login
			// window of the server's own; a password-only server cannot.
			session.desk.account = account
		}
	}
	if _, fixed := session.host.fixedDesktopSize(); fixed {
		// A host with a chosen resolution keeps it: the server is never asked
		// to follow the pane, so the picture is scaled to the pane instead.
		session.desk.resizer = nil
	} else if conn, ok := session.conn.(*desktopConn); ok && session.host.Protocol == protocolRDP && session.host.ReconnectOnResize {
		session.desk.reconnectOnResize = true
		// Compare against the handshake, even if the server supplied a different size.
		session.desk.asked = desktopTarget{conn.request.Width, conn.request.Height, conn.request.Scale}
		if conn.resizeRedial {
			session.desk.released = conn.keyboardReleased
			session.desk.fullscreen = state.winChrome.fullscreen && state.winChrome.fullscreenSession == session.ID
			if session.desk.fullscreen {
				session.desk.span = state.winChrome.spanMonitors
			}
		}
	}
	if session.desk.readOnly {
		session.desk.released = false
	}
	session.desk.followScale = session.host.followsDisplayScale()
	session.desk.chromeless = session.host.Chromeless
	session.term.ended = false
	session.desk.active = state.desktopVisible(session)
	remote.SetActive(session.desk.active)
	session.desk.present()
	state.goLive(session)
}

// endDesktop keeps the last picture on show, dimmed, behind the page that says
// the connection ended and offers to start it again.
func (state *State) endDesktop(session *Session) {
	if session.desk == nil || session.desk.ended {
		return
	}
	state.cancelDesktopPaste(session.desk)
	session.desk.ended = true
	session.desk.picking, session.desk.pickDragging = false, false
	session.desk.haltAI(desktopDisconnected)
	session.desk.pointerKind = desktop.PointerSystem
	session.desk.inverted = false
	session.desk.cursorImage = nil
	session.desk.cursorInverted = nil
	session.desk.releaseInput()
	session.term.ended = true
}

// desktopVisible reports whether anyone can see the session's picture: the
// window is not minimized, the session is in the active workspace and the
// section that shows sessions is open. A window another window covers still
// counts as visible; Viva does not report occlusion.
func (state *State) desktopVisible(session *Session) bool {
	if state.winChrome.minimized || state.activeSection != sectionTerminal {
		return false
	}
	if fullscreen := state.fullscreenDesktop(); fullscreen != nil {
		return fullscreen.ID == session.ID
	}
	owner, _, ok := state.deck.PaneForSession(layoutcore.SessionID(session.ID))
	return ok && owner == state.deck.ActiveWorkspace()
}

// pumpDesktop moves what the connection delivered to the picture and the clipboard,
// and tells it whether to keep asking for updates.
func (state *State) pumpDesktop(session *Session) {
	view := session.desk
	if view == nil {
		return
	}
	state.syncDesktopSharing(view)
	state.finishDesktopPaste(view)
	if view.resizeReady {
		conn, desktopConnLive := session.conn.(*desktopConn)
		if desktopConnLive && view.fit && !view.ended && state.modal == modalNone && state.desktopVisible(session) && state.canReconnectLive(session) &&
			state.desktopTargetFor(session, view.chromeless) == view.pending && state.canRedialDesktopAtSize(session, conn.request.Host) {
			state.startConnectionWithSize(session, session.host, true, &view.pending)
			return
		}
		view.resizeReady = false
		view.settling = false
	}
	view.present()
	if visible := state.desktopVisible(session); visible != view.active {
		view.active = visible
		view.session.SetActive(visible)
		if !visible {
			view.haltAI(desktopOutOfSight)
			view.releaseInput()
		} else {
			// Back in sight: the keys pressed meanwhile went nowhere near the
			// remote, so it is told what this keyboard does now.
			view.syncLockKeys(state.lockKeys())
			if refresher, ok := view.session.(desktop.Refresher); ok && view.width > 0 && view.height > 0 {
				_ = refresher.Refresh(desktop.Rect{X: 0, Y: 0, Width: view.width, Height: view.height})
			}
		}
	}
	view.session.Bells() // a bell has no sound to make here
	state.finishFileOffers(view)
	state.pumpGuestFiles(view)
	// Drain the previous download before accepting a newer list. A late
	// completion must never inherit the newer copy's permission.
	receivedFiles := false
	if receiver, ok := view.session.(desktop.FileReceiver); ok {
		state.pumpReceivingFiles(view, receiver)
		if files, ok := receiver.RemoteFiles(); ok {
			if state.finishFileReceive(view) {
				state.receiveDesktopFiles(view, files)
				receivedFiles = len(files.Paths) > 0
			}
		}
	}
	if lister, ok := view.session.(desktop.FileLister); ok {
		state.pumpDesktopFileList(view, lister)
	}
	text, hasText := view.session.RemoteClipboard()
	var png []byte
	var hasImage bool
	if receiver, ok := view.session.(desktop.ImageReceiver); ok {
		png, hasImage = receiver.RemoteClipboardImage()
	}
	if !receivedFiles {
		switch {
		case hasText:
			if state.canReceiveDesktopText(view) {
				generationBefore := state.clipboardGeneration.Load()
				view.sentClip = text // what the remote has: not to be sent back
				state.dropPendingRemoteFiles(view)
				writeSequence, err := state.writeDesktopClipboardText(text)
				if err != nil {
					view.writtenClip = desktopClipboardWrite{}
					state.status = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
				} else if view.isVNC() {
					state.holdDesktopText(text, nil)
				} else {
					*state.desktopTextHold() = desktopClipboardHold{}
					if view.isRDP() {
						view.sharedGeneration = generationBefore
						state.recordDesktopClipboardWrite(view, generationBefore, writeSequence)
					}
				}
			}
		case hasImage:
			if state.canReceiveDesktopImage(view) {
				state.receiveDesktopImage(view, png)
			}
		}
	}
}

// receiveDesktopImage puts the picture the remote system copied on this
// computer's clipboard. The picture stands for the clipboard from then on: the
// sync that offers the local clipboard to the remote must not send it back.
func (state *State) receiveDesktopImage(view *desktopView, png []byte) {
	generationBefore := state.clipboardGeneration.Load()
	owns := state.ownsDesktopClipboard(view)
	view.imageReceive.revoke()
	state.clipboardImageCache = desktopClipboardImageCache{}
	view.sentImage = imageDigest(sha256.Sum256(png)) // what the remote has: not to be sent back
	view.sentClip = ""
	state.dropPendingRemoteFiles(view)
	writeSequence, err := state.writeDesktopClipboardImage(png)
	if err != nil {
		view.writtenClip = desktopClipboardWrite{}
		state.status = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
		return
	}
	*state.desktopTextHold() = desktopClipboardHold{}
	if view.isRDP() && owns {
		view.sharedGeneration = generationBefore
		state.recordDesktopClipboardWrite(view, generationBefore, writeSequence)
	}
}

// ClipboardChanged reports that the system clipboard's content changed. It
// may run on any goroutine (the platform's clipboard watcher); the next Wake
// offers the new content to the desktop session the user is working in.
func (state *State) ClipboardChanged() {
	state.clipboardGeneration.Add(1)
	state.clipboardDirty.Store(true)
	if state.options.Invalidate != nil {
		state.options.Invalidate()
	}
}

// offerClipboard gives a changed clipboard to the desktop session in front of
// the user: the focused pane's, in a window that is showing. Other sessions,
// on tabs behind or in a window hidden to the tray, are not told what is copied
// elsewhere; they get it when the user comes to them and their own input
// offers it (syncClipboard), and the change stays pending until a desktop
// session is in front.
func (state *State) offerClipboard() {
	if !state.clipboardDirty.Load() || state.windowInactive || !state.desktopHoldsTheKeyboard() || state.activeSection != sectionTerminal ||
		state.winChrome.minimized || (state.windowVisible != nil && !state.windowVisible()) {
		return
	}
	for index := range state.sessions {
		session := &state.sessions[index]
		if session.ID != state.activeSessionID || session.desk == nil {
			continue
		}
		if state.clipboardDirty.CompareAndSwap(true, false) {
			if session.desk.sharedGeneration != state.clipboardGeneration.Load() {
				samePromise := false
				if _, seq, ok := state.livePromisedFiles(); ok && session.desk.files.sentKey == promiseFilesKey(seq) {
					// Our own promise reaching the clipboard while a paste of it
					// is being offered does not replace what is being pasted.
					samePromise = true
				}
				// A native paste may have started preparing files before the
				// watcher reported that same copy. Keep its offer alive.
				view := session.desk
				samePaste := view.files.pasteAfter && view.pasteSequence != 0 && state.pasteClipboardCurrent(view)
				if !samePromise && !samePaste {
					if view.files.busy() {
						// The offer in flight is abandoned by the epoch bump;
						// clear sentKey so syncClipboard offers it again.
						view.files.sentKey = ""
					}
					view.files.epoch.Add(1)
				}
			}
			generation := state.clipboardGeneration.Load()
			generationChanged := session.desk.sharedGeneration != generation
			sequenceChanged := session.desk.isRDP() && state.rdpClipboardSequenceChanged(session.desk)
			if confirmer, ok := session.desk.session.(desktop.ClipboardConfirmer); ok && (generationChanged || sequenceChanged) {
				selfEcho := !sequenceChanged && session.desk.writtenClip.generation == session.desk.sharedGeneration && state.clipboardWriteCurrent(session.desk, generation)
				if !selfEcho && !state.keepPendingFileList(session.desk, confirmer) {
					confirmer.InvalidateClipboardReads()
				}
			}
			state.syncClipboard(session.desk)
			session.desk.sharedGeneration = generation
			if generationChanged || sequenceChanged {
				session.desk.writtenClip = desktopClipboardWrite{}
			}
			if wait := session.desk.files.crossHostPaste; wait != nil && wait.source != nil {
				state.finishDesktopFileCopyPaste(session.desk, wait)
			}
		}
		return
	}
}

// syncClipboard gives the remote the local clipboard if it changed since the
// last time, for a host that shares it: its files, or its text, or the picture a
// clipboard with no words holds.
func (state *State) syncClipboard(view *desktopView) {
	if !state.ownsDesktopClipboard(view) {
		return
	}
	state.syncDesktopSharing(view)
	// A file manager can also publish the local paths as plain text.
	// Keep both local until an explicit paste on a guest-agent desktop.
	if _, ok := view.session.(desktop.GuestFiles); ok {
		if paths, err := state.options.ClipboardFiles(); len(paths) > 0 || guestFilesReadFailed(err) {
			return
		}
	}
	if view.files.remote != nil && state.syncClipboardFiles(view) {
		return
	}
	text, held := state.desktopTextForOffer()
	if held {
		return
	}
	if text != "" {
		if text == view.sentClip {
			return
		}
		if err := view.session.SetClipboard(text); err != nil {
			view.sentClip = ""
			return
		}
		view.sentClip = text
		view.sentImage = imageDigest{}
		view.files.dropped = false
		return
	}
	// The clipboard holds no words, and some systems answer a text request on a
	// picture with an error. A picture is not an empty clipboard on a host that
	// takes one: offer it, as a paste in a terminal gives the shell a path to it.
	state.syncClipboardImage(view)
}

// syncClipboardImage offers the picture on the system clipboard when it is what
// the clipboard holds. A host whose protocol carries only text (VNC) is never
// asked for it.
func (state *State) syncClipboardImage(view *desktopView) {
	clipboard, ok := view.session.(desktop.ImageClipboard)
	if !ok {
		return
	}
	png, digest, ok := state.clipboardImage()
	if !ok {
		view.sentImage = imageDigest{}
		return
	}
	if digest == view.sentImage {
		return
	}
	if err := clipboard.SetClipboardImage(png); err != nil {
		// The remote did not get the picture; leave sentImage empty so the
		// caller does not paste what it held before.
		view.sentImage = imageDigest{}
		return
	}
	view.sentImage = digest
	// The picture replaces what the remote clipboard held, not only the words
	// here: text it still had is not what was copied any more.
	view.sentClip = ""
	view.files.dropped = false
}

// clipboardImage reads the picture on the system clipboard, if one is there.
func (state *State) clipboardImage() (png []byte, digest imageDigest, ok bool) {
	png, digest, ok, _ = state.readClipboardImage()
	return png, digest, ok
}

func (state *State) readClipboardImage() (png []byte, digest imageDigest, ok bool, err error) {
	png, err = state.options.ClipboardImagePNG()
	if err != nil || len(png) == 0 {
		return nil, imageDigest{}, false, err
	}
	return png, imageDigest(sha256.Sum256(png)), true, nil
}

// heldKey is a key the remote side has down: the local key that is holding it
// (Key and Text identify it from press to release) and what was pressed there.
type heldKey struct {
	local  gfx.Key
	text   string
	remote desktop.KeyEvent
}

// remoteModifier is the remote modifier a local modifier key stands for.
func remoteModifier(key gfx.Key) (desktop.Key, bool) {
	switch key {
	case gfx.KeyShiftLeft, gfx.KeyShiftRight:
		return desktop.KeyShift, true
	case gfx.KeyControlLeft:
		return desktop.KeyControl, true
	case gfx.KeyControlRight:
		return desktop.KeyControlRight, true
	case gfx.KeyAltLeft:
		return desktop.KeyAlt, true
	case gfx.KeyAltRight:
		return desktop.KeyAltRight, true
	case gfx.KeyMetaLeft, gfx.KeyMetaRight:
		return desktop.KeyMeta, true
	}
	return desktop.KeyNone, false
}

func (view *desktopView) holding(local gfx.Key, text string) int {
	for index, entry := range view.held {
		if entry.local == local && entry.text == text {
			return index
		}
	}
	return -1
}

// remoteHolds reports whether another held key keeps the same remote key down,
// as the left and right Shift do.
func (view *desktopView) remoteHolds(event desktop.KeyEvent, except int) bool {
	for index, entry := range view.held {
		if index != except && entry.remote == event {
			return true
		}
	}
	return false
}

// press sends a key going down. A press that repeats a key already down is sent
// again with Repeat set: RDP servers do not repeat a key they see held, and a
// backend whose server does repeat it ignores the flag. A repeat whose first
// press went to a shortcut of Motty's is not sent, because the remote never had
// the key down.
func (view *desktopView) press(local gfx.Key, text string, event desktop.KeyEvent) {
	if view.readOnly {
		return
	}
	index := view.holding(local, text)
	if index < 0 {
		if event.Repeat {
			return
		}
		view.held = append(view.held, heldKey{local: local, text: text, remote: event})
		event.Down = true
		_ = view.session.SendKey(event)
		return
	}
	if !event.Repeat {
		return
	}
	repeat := view.held[index].remote
	repeat.Down = true
	repeat.Repeat = true
	_ = view.session.SendKey(repeat)
}

// release sends the end of a key that press sent, and nothing for any other.
func (view *desktopView) release(local gfx.Key, text string) {
	index := view.holding(local, text)
	if index < 0 {
		return
	}
	event := view.held[index].remote
	shared := view.remoteHolds(event, index)
	view.held = slices.Delete(view.held, index, index+1)
	if !shared {
		event.Down = false
		_ = view.session.SendKey(event)
	}
}

// releaseInput lets go of everything held on the remote side, last pressed
// first: a key or button left down by an interrupted gesture would stay down
// there.
func (view *desktopView) releaseInput() {
	view.buttons = 0
	for len(view.held) > 0 {
		last := view.held[len(view.held)-1]
		view.release(last.local, last.text)
	}
}

// tap presses and releases a chord that has no physical keys behind it.
func (view *desktopView) tap(mods []desktop.Key, event desktop.KeyEvent) {
	if view.readOnly {
		return
	}
	for _, key := range mods {
		_ = view.session.SendKey(desktop.KeyEvent{Key: key, Down: true})
	}
	event.Down = true
	_ = view.session.SendKey(event)
	event.Down = false
	_ = view.session.SendKey(event)
	for index := len(mods) - 1; index >= 0; index-- {
		_ = view.session.SendKey(desktop.KeyEvent{Key: mods[index]})
	}
}

func (view *desktopView) isVNC() bool {
	return view != nil && view.session != nil && view.session.Info().Protocol == "VNC"
}

// isRDP reports whether view is backed by an RDP session.
func (view *desktopView) isRDP() bool {
	return view != nil && view.session != nil && view.session.Info().Protocol == "RDP"
}

// isSPICE reports whether view is backed by a SPICE session.
func (view *desktopView) isSPICE() bool {
	return view != nil && view.session != nil && view.session.Info().Protocol == "SPICE"
}

// lockKeys is which of this computer's lock keys are on, as a remote desktop is
// told them.
func (state *State) lockKeys() desktop.LockKeys {
	keys := state.options.LockKeys()
	return desktop.LockKeys{CapsLock: keys.CapsLock, NumLock: keys.NumLock, ScrollLock: keys.ScrollLock}
}

// syncLockKeys tells the remote system which of this computer's lock keys are
// on. The remote applies what it is told, and a key it never saw pressed changes
// nothing there: the state is sent whenever this keyboard may have changed
// without the remote seeing it — the window regaining focus, the picture coming
// back into sight, the keyboard being handed to the remote again. A protocol
// with no such message (VNC) has nothing to tell.
func (view *desktopView) syncLockKeys(keys desktop.LockKeys) {
	if view == nil || view.ended || view.readOnly {
		return
	}
	if sync, ok := view.session.(desktop.LockKeySynchronizer); ok {
		_ = sync.SyncLockKeys(keys)
	}
}

// releaseRemoteModifier drops every held local key mapped to key and sends its
// release to the remote once if any was held.
func (view *desktopView) releaseRemoteModifier(key desktop.Key) {
	target := desktop.KeyEvent{Key: key}
	released := false
	kept := view.held[:0]
	for _, entry := range view.held {
		if entry.remote == target {
			released = true
			continue
		}
		kept = append(kept, entry)
	}
	view.held = kept
	if released {
		_ = view.session.SendKey(desktop.KeyEvent{Key: key})
	}
}

// remoteControlChord presses Ctrl+<r>, with Shift when shift is set, on the
// remote side and lets go of it.
//
// When the local Command/Meta key is held down on the remote (from macOS
// Command+A/C/F/X/Z, and the paste of Command+V), it has to go first: a bare
// release opens the remote's Start menu or overview, so Control masks it.
// Control that was down across that release does not reach the chord on an RDP
// server (the letter arrives alone), so the mask is a whole press and release
// of its own, and the chord is sent once Meta is gone. Meta is dropped from
// view.held, so the later physical release is ignored.
//
// Shift comes from a key the user holds, which the remote already has down, and
// it is left there for the physical release to lift. Tapping it would lift it
// on the remote while it is still held here, and a Shift+click or Shift+arrow
// before the key goes up would arrive without its Shift. It is tapped only
// where the remote does not have it, as when Shift went down before the
// desktop took the keyboard.
func (view *desktopView) remoteControlChord(r rune, shift bool) {
	if view.readOnly {
		return
	}
	letter := desktop.KeyEvent{Rune: r}
	mods := []desktop.Key{desktop.KeyControl}
	if shift && !view.remoteHolds(desktop.KeyEvent{Key: desktop.KeyShift}, -1) {
		mods = append(mods, desktop.KeyShift)
	}
	if !view.remoteHolds(desktop.KeyEvent{Key: desktop.KeyMeta}, -1) {
		view.tap(mods, letter)
		return
	}
	// The mask, then the chord, as two whole presses of Control.
	_ = view.session.SendKey(desktop.KeyEvent{Key: desktop.KeyControl, Down: true})
	view.releaseRemoteModifier(desktop.KeyMeta)
	_ = view.session.SendKey(desktop.KeyEvent{Key: desktop.KeyControl})
	view.tap(mods, letter)
}

// copyChord presses Ctrl+C on the remote side and lets go of it.
func (view *desktopView) copyChord() {
	view.remoteControlChord('c', false)
}

// desktopControlRune maps a single-letter Command chord that macOS users expect
// to behave as Ctrl+<letter> inside a Windows desktop (Select All, Copy, Cut,
// Find, Undo, Redo, Save, Open, New) instead of firing as Win+<letter> or
// triggering a local menu action. Paste is not among them: it is the remote's
// paste of this computer's clipboard, which the chord alone would not carry, so
// it has a path of its own.
func desktopControlRune(text string) (rune, bool) {
	if len(text) != 1 {
		return 0, false
	}
	r := rune(text[0])
	if r >= 'A' && r <= 'Z' {
		r += 'a' - 'A'
	}
	switch r {
	case 'a', 'c', 'f', 'n', 'o', 's', 'x', 'y', 'z':
		return r, true
	}
	return 0, false
}

// releaseMetaBeforeTyping lets go of a held Meta/Command key before typing
// or pasting, masking the release with Control so the remote does not open its Start
// menu or overview and so Enter keys inside SendText are not received as
// Win+Enter / Super+Enter.
func (view *desktopView) releaseMetaBeforeTyping() {
	if view.readOnly || !view.remoteHolds(desktop.KeyEvent{Key: desktop.KeyMeta}, -1) {
		return
	}
	controlHeld := view.remoteHolds(desktop.KeyEvent{Key: desktop.KeyControl}, -1) ||
		view.remoteHolds(desktop.KeyEvent{Key: desktop.KeyControlRight}, -1)
	if !controlHeld {
		_ = view.session.SendKey(desktop.KeyEvent{Key: desktop.KeyControl, Down: true})
	}
	view.releaseRemoteModifier(desktop.KeyMeta)
	if !controlHeld {
		_ = view.session.SendKey(desktop.KeyEvent{Key: desktop.KeyControl})
	}
}

var desktopKeys = map[gfx.Key]desktop.Key{
	gfx.KeyTab: desktop.KeyTab, gfx.KeyEnter: desktop.KeyEnter, gfx.KeyEscape: desktop.KeyEscape,
	gfx.KeyLeft: desktop.KeyLeft, gfx.KeyRight: desktop.KeyRight, gfx.KeyUp: desktop.KeyUp, gfx.KeyDown: desktop.KeyDown,
	gfx.KeyHome: desktop.KeyHome, gfx.KeyEnd: desktop.KeyEnd, gfx.KeyBackspace: desktop.KeyBackspace,
	gfx.KeyDelete: desktop.KeyDelete, gfx.KeyPageUp: desktop.KeyPageUp, gfx.KeyPageDown: desktop.KeyPageDown,
	gfx.KeyInsert: desktop.KeyInsert, gfx.KeyCapsLock: desktop.KeyCapsLock,
}

// desktopKeyEvent maps a Viva key event to the remote key it means.
func desktopKeyEvent(event gfx.KeyEvent) (desktop.KeyEvent, bool) {
	switch {
	case event.Key >= gfx.KeyF1 && event.Key <= gfx.KeyF12:
		return desktop.KeyEvent{Key: desktop.KeyF1 + desktop.Key(event.Key-gfx.KeyF1)}, true
	case event.Key == gfx.KeySpace:
		return desktop.KeyEvent{Rune: ' '}, true
	case event.Key != gfx.KeyUnknown:
		key, ok := desktopKeys[event.Key]
		return desktop.KeyEvent{Key: key}, ok
	}
	r, _ := utf8.DecodeRuneInString(event.Text)
	if r == utf8.RuneError || r == 0 {
		return desktop.KeyEvent{}, false
	}
	key := desktop.KeyEvent{Rune: unicode.ToLower(r), Scan: event.Win32.ScanCode}
	if typed, _ := utf8.DecodeRuneInString(event.Typed); typed != utf8.RuneError && typed != key.Rune {
		key.Typed = typed
		key.Layout = event.AltGr && typed != 0
	}
	return key, true
}

// focusedDesktop is the live desktop a keyboard event is for: the session whose
// picture has the focus. An ended desktop no longer holds the keyboard.
func (state *State) focusedDesktop(target gfx.ID) (*Session, *desktopView) {
	if _, local, ok := state.decodePaneHit(target); ok {
		target = local
	}
	if state.activeSection != sectionTerminal || state.modal != modalNone {
		return nil, nil
	}
	session := state.terminalSession(target)
	if session == nil || session.desk == nil || session.desk.ended || session.desk.readOnly {
		return nil, nil
	}
	return session, session.desk
}

func isEscapeChord(event gfx.KeyEvent) bool {
	return event.Modifiers == gfx.ModifierControl|gfx.ModifierAlt && strings.EqualFold(event.Text, "g")
}

// toggleCapture hands the keyboard to the remote desktop, or back to Motty.
func (state *State) toggleCapture(view *desktopView) {
	if view.readOnly {
		return
	}
	view.released = !view.released
	if view.released {
		view.releaseInput()
		state.status = state.messages.Desktop.StatusReleased
	} else {
		state.status = state.messages.Desktop.StatusCaptured
		// The keys Motty kept while the remote had none may have changed a lock
		// key this side alone.
		view.syncLockKeys(state.lockKeys())
	}
	state.syncDesktopSharing(view)
	state.syncShortcutCapture()
}

// syncDesktopLockKeys tells the remote desktop that holds the keyboard which of
// this computer's lock keys are on, for a keyboard that changed while the
// window was in the background: another application toggled Caps Lock, and the
// remote, which never saw the key, still types the other case.
func (state *State) syncDesktopLockKeys() {
	if !state.desktopHoldsTheKeyboard() {
		return
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok {
		return
	}
	session.desk.syncLockKeys(state.lockKeys())
}

// desktopHoldsTheKeyboard reports whether a remote desktop is what the user is typing into: the
// session in front is a live desktop whose keyboard has not been handed back to Motty, in a
// window that is showing, with no dialog of Motty's over it.
func (state *State) desktopHoldsTheKeyboard() bool {
	if state.activeSection != sectionTerminal || state.modal != modalNone || state.winChrome.minimized ||
		(state.windowVisible != nil && !state.windowVisible()) {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.desk == nil || session.desk.ended || session.desk.released || session.desk.readOnly {
		return false
	}
	return state.desktopVisible(session)
}

// keepKeyboardOnDesktop gives the keyboard back to the remote desktop in front after a click on
// one of Motty's own controls (a tab, a toolbar button, a menu entry). A press moves the focus to
// the control, but while the desktop holds the keyboard every key, Alt+Tab included, is the
// remote's, and only the focused desktop is sent them: left on the control, Alt+Tab would be a
// Tab through Motty's controls and the modifier press would never leave the window. The picture
// asks for it in the paint that follows, so a control that opens its own field or menu in the
// same click still decides where the keyboard goes, and a click into a text field keeps it
// there (see claimDesktopFocus).
func (state *State) keepKeyboardOnDesktop() {
	if !state.desktopHoldsTheKeyboard() {
		return
	}
	if session, ok := state.sessionByIDPointer(state.activeSessionID); ok && session.desk != nil {
		session.desk.focusPending = true
	}
}

// systemKeyCapture is how the window takes the system's shortcuts (the Windows key and its
// chords, Alt+Tab, Ctrl+Esc) for itself, nil where it cannot, and what it was last asked.
type systemKeyCapture struct {
	take  func(bool) error
	taken bool
}

// syncShortcutCapture has the window take the system's shortcuts while a remote desktop holds
// the keyboard and give them back when it does not, as mstsc does for its own window. Viva keeps
// them for the window only while it has the focus, and any other window keeps its own. The
// escape chord that hands the keyboard back hands the shortcuts back with it.
func (state *State) syncShortcutCapture() {
	capture := &state.systemKeys
	if capture.take == nil {
		return
	}
	if want := !state.appAccessBlocked() && state.desktopHoldsTheKeyboard(); want != capture.taken {
		capture.taken = want
		if err := capture.take(want); err != nil && want {
			// A platform that cannot take them leaves them with the system, as before.
			capture.take = nil
		}
	}
}

// desktopCommandAsCtrl reports whether Command chords of desktopControlRune are
// sent to view as Ctrl+<letter>: the user's choice on macOS, where Command is the
// key such chords are made with, for an RDP session, which is a Windows desktop.
// Over VNC the remote may be a Mac or Linux desktop, where Ctrl+C is not what
// Command+C means, so Command stays the Windows key there.
func (state *State) desktopCommandAsCtrl(view *desktopView) bool {
	return primaryModifier == gfx.ModifierMeta && !state.desktopCommandCtrlOff && view.isRDP()
}

// desktopControlChord sends Command+<letter> as the remote's Ctrl+<letter> when
// the user had it so. It reports whether the chord was taken.
//
// Shift is kept for Z alone: Command+Shift+Z, the Mac's redo, is the remote's
// Ctrl+Shift+Z. Any other Shift chord stands for something else on Windows,
// Ctrl+Shift+N being a new folder, so it is left alone. Ctrl or Alt with
// Command is not a Mac editing chord and is left alone as well.
func (state *State) desktopControlChord(view *desktopView, event gfx.KeyEvent) bool {
	if !state.desktopCommandAsCtrl(view) {
		return false
	}
	shift := event.Modifiers&gfx.ModifierShift != 0
	if event.Modifiers != gfx.ModifierMeta && event.Modifiers != gfx.ModifierMeta|gfx.ModifierShift {
		return false
	}
	r, ok := desktopControlRune(event.Text)
	if !ok || (shift && r != 'z') {
		return false
	}
	if !event.Repeat {
		if r == 'c' || r == 'x' {
			state.expectDesktopCopy(view)
		}
		view.remoteControlChord(r, shift)
	}
	return true
}

// remotePastesWithCommand reports whether the remote desktop pastes with
// Command+V instead of Ctrl+V (desktop.CommandPaste).
func remotePastesWithCommand(view *desktopView) bool {
	remote, ok := view.session.(desktop.CommandPaste)
	return ok && remote.CommandPastes()
}

// desktopShortcut keeps Motty's own shortcuts from running while the keyboard
// belongs to the remote desktop. Only the escape chord is Motty's then.
func (state *State) desktopShortcut(view *desktopView, event gfx.KeyEvent) gfx.EventResult {
	if view.readOnly {
		return gfx.EventResult{}
	}
	if isEscapeChord(event) {
		if !event.Repeat {
			state.toggleCapture(view)
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	if !event.Release && (event.Modifiers == primaryModifier && strings.EqualFold(event.Text, "v") || event.Modifiers == gfx.ModifierShift && event.Key == gfx.KeyInsert) {
		if !event.Repeat {
			state.pasteDesktopFromClipboard(view)
		}
		return gfx.EventResult{Handled: true}
	}
	// Standard editing and find Command chords translate to the remote desktop's
	// Ctrl+<letter> so they do not fire as Win+<letter> (e.g. Win+A opening
	// Windows Notification Center).
	if !event.Release && state.desktopControlChord(view, event) {
		return gfx.EventResult{Handled: true}
	}
	return gfx.EventResult{}
}

// desktopKey sends a raw key to the remote desktop.
func (state *State) desktopKey(session *Session, event gfx.KeyEvent) gfx.EventResult {
	view := session.desk
	if view.ended {
		if event.Key == gfx.KeyEnter && !event.Repeat && state.canReconnect(session) {
			state.reconnect(session)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{Handled: true}
	}
	if view.picking {
		if event.Key == gfx.KeyEscape && !event.Release {
			state.cancelDesktopPick(session)
			return gfx.EventResult{Handled: true, Repaint: true}
		}
		return gfx.EventResult{Handled: true}
	}
	if view.readOnly {
		return gfx.EventResult{}
	}
	if isEscapeChord(event) {
		return state.desktopShortcut(view, event)
	}
	if view.released {
		return gfx.EventResult{}
	}
	if !event.Release {
		// A key that goes to the remote is the user's hand on the desktop.
		view.desktopUserInput()
	}
	if event.AltGr && event.Key == gfx.KeyAltRight {
		// ISO_Level3_Shift selects the local character. Forwarding it as a
		// remote Alt would turn AltGr+2 into Alt+2, not the resolved @.
		return gfx.EventResult{Handled: true}
	}
	if modifier, ok := remoteModifier(event.Key); ok {
		if event.Release {
			view.release(event.Key, event.Text)
		} else {
			view.press(event.Key, event.Text, desktop.KeyEvent{Key: modifier, Repeat: event.Repeat})
		}
		return gfx.EventResult{Handled: true}
	}
	if event.Release {
		view.release(event.Key, event.Text)
		return gfx.EventResult{Handled: true}
	}
	if key, ok := desktopKeyEvent(event); ok {
		if key.Rune == 'v' && (event.Modifiers == gfx.ModifierControl ||
			view.isVNC() && view.clipboard && event.Modifiers == primaryModifier) {
			if !event.Repeat {
				state.pasteDesktopFromClipboard(view)
			}
			return gfx.EventResult{Handled: true}
		}
		if !event.Repeat && event.Modifiers == gfx.ModifierControl && (key.Rune == 'c' || key.Rune == 'x' || event.Key == gfx.KeyInsert) {
			state.expectDesktopCopy(view)
		}
		key.Repeat = event.Repeat
		view.press(event.Key, event.Text, key)
	}
	return gfx.EventResult{Handled: true}
}

// desktopPointer sends the pointer to the remote desktop.
func (state *State) desktopPointer(session *Session, event gfx.PointerEvent) gfx.EventResult {
	view := session.desk
	if view.ended {
		return gfx.EventResult{}
	}
	if view.picking {
		return state.desktopPickPointer(session, event)
	}
	if event.Kind == gfx.PointerExit {
		return gfx.EventResult{}
	}
	geometry := state.desktopGeometryAtSize(session, event.Viewport)
	before := view.pointer
	view.pointer = gfx.Point{X: event.X, Y: event.Y}
	moved := view.pointer != before
	panned := moved && !view.fit
	if view.readOnly {
		return gfx.EventResult{Handled: event.Kind != gfx.PointerMove, Repaint: panned && view.width > 0}
	}
	x, y := view.remote(geometry.area, event.X, event.Y)
	var button desktop.Buttons
	switch event.Button {
	case gfx.PointerButtonPrimary:
		button = desktop.ButtonLeft
	case gfx.PointerButtonMiddle:
		button = desktop.ButtonMiddle
	case gfx.PointerButtonSecondary:
		button = desktop.ButtonRight
	case gfx.PointerButtonBack:
		button = desktop.ButtonBack
	case gfx.PointerButtonForward:
		button = desktop.ButtonForward
	}
	switch event.Kind {
	case gfx.PointerDown:
		view.desktopUserInput()
		state.syncClipboard(view)
		view.buttons |= button
	case gfx.PointerUp:
		view.buttons &^= button
	}
	_ = view.session.SendPointer(x, y, view.buttons)
	return gfx.EventResult{Handled: event.Kind != gfx.PointerMove, Repaint: panned && view.width > 0}
}

// desktopScroll turns scrolling into wheel notches.
func (state *State) desktopScroll(session *Session, event gfx.ScrollEvent) gfx.EventResult {
	view := session.desk
	if view.ended {
		return gfx.EventResult{Handled: true}
	}
	if view.picking || view.readOnly {
		return gfx.EventResult{Handled: true}
	}
	view.desktopUserInput()
	area := state.desktopGeometryAtSize(session, event.Viewport).area
	view.wheel.X += event.StepXIn(desktopWheelStep, area.Width)
	view.wheel.Y += event.StepYIn(desktopWheelStep, area.Height)
	notchStep := desktopWheelStep
	if scaler, ok := view.session.(desktop.WheelScaler); ok {
		if step := scaler.WheelPixelsPerNotch(); step > 0 {
			notchStep = step
		}
	}
	notches := func(accumulated *float32) int {
		whole := int(*accumulated / notchStep)
		*accumulated -= float32(whole) * notchStep
		return whole
	}
	wheel := desktop.Wheel{X: notches(&view.wheel.X), Y: notches(&view.wheel.Y)}
	if wheel != (desktop.Wheel{}) {
		x, y := view.remote(area, event.X, event.Y)
		_ = view.session.SendWheel(x, y, wheel, view.buttons)
	}
	return gfx.EventResult{Handled: true}
}

// desktopTextInput is the native text surface of a focused desktop: a paste, or
// text a service inserts, is typed on the remote side. The host's input method
// stays off it — the desktop on the other side runs its own, whose candidate
// windows appear in the picture — so the keys that switch and feed a method are
// the remote's raw keys, the way the platform's own client behaves.
func (state *State) desktopTextInput(session *Session) *app.TextInput {
	view, t := session.desk, session.term
	if view.readOnly {
		return nil
	}
	t.input.Bounds = gfx.Rect{X: view.pointer.X, Y: view.pointer.Y, Width: 2, Height: 18}
	t.input.FontSize = 14
	t.input.Color = state.pal.text
	t.input.State = t.preedit
	t.input.AltSendsEscape = true
	t.input.KeyReleases = true
	t.input.DisableIME = true
	if t.input.OnEvent == nil {
		sessionID := session.ID
		t.input.OnEvent = func(event app.TextEvent) (app.TextState, error) {
			return state.desktopText(sessionID, event), nil
		}
	}
	return &t.input
}

func (state *State) desktopText(sessionID uint32, event app.TextEvent) app.TextState {
	session, ok := state.sessionByIDPointer(sessionID)
	if !ok || session.desk == nil {
		return app.TextState{}
	}
	view, t := session.desk, session.term
	if view.readOnly {
		return app.TextState{}
	}
	typing := !view.released && !view.ended
	if typing && (event.Kind == app.TextInsert || event.Kind == app.TextPaste || event.Kind == app.TextPasteNoText) {
		state.tabHover = windowTabHover{}
		view.desktopUserInput()
	}
	switch event.Kind {
	case app.TextInsert:
		t.preedit = app.TextState{}
		if typing {
			view.releaseMetaBeforeTyping()
			_ = view.session.SendText(event.Text)
		}
	case app.TextPaste, app.TextPasteNoText:
		if !typing {
			break
		}
		state.pasteDesktop(view, event)
	case app.TextSetMarked:
		runes := utf8.RuneCountInString(event.Text)
		t.preedit = app.TextState{
			Value: event.Text, Selection: event.MarkedSelection,
			Composition: app.TextRange{End: runes}, Composing: runes > 0,
		}
	case app.TextUnmark:
		t.preedit = app.TextState{}
	}
	return t.preedit
}

// pasteDesktop gives pasted text to a remote desktop. RDP, SPICE and a VNC
// desktop whose host shares its clipboard carry it through the remote's
// clipboard, so the remote pastes it with its own chord. A VNC desktop that
// does not share its clipboard types it as key events instead, so the text
// stays off the remote clipboard.
func (state *State) pasteDesktop(view *desktopView, event app.TextEvent) {
	if view.readOnly {
		return
	}
	if view.isRDP() || view.isSPICE() {
		state.pasteDesktopClipboard(view, event)
		return
	}
	if view.isVNC() && view.clipboard {
		if event.Kind == app.TextPaste && event.Text != "" {
			state.pasteDesktopClipboard(view, event)
		}
		return
	}
	if event.Kind == app.TextPaste && event.Text != "" {
		view.releaseMetaBeforeTyping()
		// Typing the paste as key events: Ctrl+V and Shift+Insert may already
		// have sent their modifier to the server. Keep it in view.held for the
		// next chord and the physical key-up.
		for _, key := range []desktop.Key{desktop.KeyControl, desktop.KeyControlRight, desktop.KeyShift} {
			if !view.remoteHolds(desktop.KeyEvent{Key: key}, -1) {
				continue
			}
			if err := view.session.SendKey(desktop.KeyEvent{Key: key}); err != nil {
				return
			}
			defer view.session.SendKey(desktop.KeyEvent{Key: key, Down: true})
		}
		_ = view.session.SendText(event.Text)
	}
}

// pasteDesktopClipboard makes a paste through the remote clipboard for a
// protocol that carries text (RDP, SPICE, and VNC with clipboard sharing on):
// the text is offered to the remote clipboard and the remote's paste chord is
// pressed. RDP offers text only after its format list is accepted; SPICE hands
// text to the guest agent, which serves it to the guest while the agent is
// connected; VNC sends it as a ClientCutText, UTF-8 when the server supports
// it and Latin-1 otherwise.
func (state *State) pasteDesktopClipboard(view *desktopView, event app.TextEvent) {
	if view.readOnly {
		return
	}
	if !view.clipboard {
		view.pasteChord()
		return
	}
	if !state.ownsDesktopClipboard(view) {
		return
	}
	state.syncDesktopSharing(view)
	state.cancelDesktopPaste(view)
	if view.isRDP() {
		// Command is already down as the Windows key. Mask its release
		// now, before file preparation or format confirmation can outlast
		// the physical key press and open Start over the paste target.
		view.releaseMetaBeforeTyping()
		view.pasteSequence = 0
		if sequence := state.options.ClipboardSequence; sequence != nil {
			view.pasteSequence = sequence()
		}
		if state.waitForDesktopFileCopy(view) {
			return
		}
	}
	// A refused offer never reached the remote, so it is made again. An
	// offer that is not accepted because the remote copied since is not:
	// the remote's newer copy is what Ctrl+V pastes there.
	if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok && confirmer.ClipboardOfferStatus().Rejected {
		view.sentClip, view.sentImage = "", imageDigest{}
		view.files.sentKey, view.files.offeredKey = "", ""
	}
	if guest, ok := view.session.(desktop.GuestFiles); ok {
		copy := state.desktopClipboardCopy(view)
		paths, err := state.options.ClipboardFiles()
		if guestFilesReadFailed(err) {
			state.status = fmt.Sprintf(state.messages.StatusClipboardFailedFmt, err)
			return
		}
		view.files.revokePaste()
		if len(paths) > 0 {
			state.pasteGuestFiles(view, guest, paths, copy)
			return
		}
	}
	if state.pasteFiles(view) {
		return
	}
	if event.Kind == app.TextPaste && event.Text != "" {
		if !state.offerDesktopText(view, event.Text) {
			return
		}
	} else if event.Kind == app.TextPasteNoText {
		state.syncClipboardImage(view)
	}
	state.queueDesktopPaste(view)
}

// offerDesktopText gives text to the remote clipboard for the paste that
// follows. It reports whether the remote takes it; a failed write clears what
// was offered so the next paste sends it again.
func (state *State) offerDesktopText(view *desktopView, text string) bool {
	if view.sentClip == text && !view.files.dropped {
		return true
	}
	if err := view.session.SetClipboard(text); err != nil {
		view.sentClip = ""
		return false
	}
	view.sentClip, view.sentImage, view.files.dropped = text, imageDigest{}, false
	return true
}

// pasteDesktopFromClipboard pastes the current system clipboard into a focused
// remote desktop (used by the application Edit -> Paste menu entry).
func (state *State) pasteDesktopFromClipboard(view *desktopView) {
	if view.readOnly {
		return
	}
	if text, err := state.options.ClipboardText(); err == nil && text != "" {
		state.pasteDesktop(view, app.TextEvent{Kind: app.TextPaste, Text: text})
		return
	}
	state.pasteDesktop(view, app.TextEvent{Kind: app.TextPasteNoText})
}

// clickDesktop handles the controls of a desktop page.
func (state *State) clickDesktop(id gfx.ID) bool {
	if id.Scope() != desktopHits {
		return false
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.desk == nil {
		return true
	}
	view := session.desk
	switch id {
	case hitDesktopFit:
		view.fit = true
	case hitDesktopActual:
		view.fit = false
	case hitDesktopFullscreen:
		state.toggleDesktopFullscreen(session)
	case hitDesktopBarPin:
		state.setDesktopFullscreenBarAutoHide(!state.desktopBar.autoHide)
	case hitDesktopBarMinimize:
		state.minimizeDesktopWindow(session)
	case hitDesktopBarDock:
		view.dockMenu = !view.dockMenu
	case hitDesktopRefresh:
		if refresher, ok := view.session.(desktop.FrameRefresher); ok && !view.ended {
			if err := refresher.RefreshFrame(); err != nil {
				state.showActionFailure(state.messages.Desktop.RefreshFrame, err, err.Error())
			}
		}
	case hitDesktopQuality:
		if !view.ended {
			view.qualityMenu = !view.qualityMenu
		}
	case hitDesktopDisplay:
		if !view.ended {
			view.screenMenu = !view.screenMenu
		}
	case hitDesktopResolution:
		if !view.ended {
			view.resolutionMenu = !view.resolutionMenu
		}
	case hitDesktopCapture:
		state.toggleCapture(view)
	case hitDesktopClipboard:
		state.toggleDesktopClipboard(session)
	case hitDesktopReadOnly:
		if !view.ended && session.host.Protocol == protocolVNC {
			state.setDesktopReadOnly(session, !view.readOnly)
		}
	case hitDesktopHideBars:
		state.setDesktopChromeless(session, true)
	case hitDesktopAIStop:
		if view.ai != nil {
			inApp := view.ai.inApp
			view.haltAI(desktopUserStopped)
			if inApp {
				state.aiStop()
			}
		}
	case hitDesktopSecurity, hitDesktopSecurityStatus:
		state.openDesktopSecurity(session)
	case hitDesktopCtrlAltDel:
		if !view.ended && !view.readOnly {
			view.desktopUserInput()
			view.tap([]desktop.Key{desktop.KeyControl, desktop.KeyAlt}, desktop.KeyEvent{Key: desktop.KeyDelete})
		}
	case hitDesktopLogin:
		view.typeLoginPassword()
	case hitDesktopReconnect:
		if state.canReconnect(session) {
			state.reconnect(session)
		}
	}
	return true
}

// toggleDesktopClipboard turns the clipboard exchange of a running desktop on
// or off and saves the choice with its host, as the host editor's switch does.
// The session keeps the exchange itself; the view is what the status line and
// the file paths read, and both change together.
func (state *State) toggleDesktopClipboard(session *Session) {
	view := session.desk
	if view == nil || view.ended || view.readOnly {
		return
	}
	shared := !view.clipboard
	state.setDesktopClipboard(view, shared)
	if index := state.hostIndex(session.HostID); index >= 0 {
		saved := state.hosts[index]
		if saved.Clipboard != shared {
			updated := saved
			updated.Clipboard = shared
			state.replaceHost(index, saved, updated)
			state.save()
		}
	} else {
		session.host.Clipboard = shared
	}
	session.reusePolicy.clipboard = shared
}

// setDesktopClipboard turns the view's clipboard exchange on or off for the
// running session, without touching the host's saved preference: the status
// line's switch saves it, while read-only mode forces it off and back.
func (state *State) setDesktopClipboard(view *desktopView, shared bool) {
	if view.clipboard == shared {
		return
	}
	state.cancelDesktopPaste(view)
	if !shared {
		view.files.stopGuestFiles()
	}
	view.clipboard = shared
	keepLocal := false
	if view.isVNC() {
		if shared {
			// Pending notifications from before the switch belong to the
			// snapshot, not to the next copy made by the remote.
			view.sharedGeneration = state.clipboardGeneration.Load()
			state.holdDesktopText(state.options.ClipboardText())
			keepLocal = *state.desktopTextHold() != (desktopClipboardHold{})
		} else {
			// The user may switch straight to another desktop. Leave its
			// first copy local without reading the clipboard while off.
			*state.desktopTextHold() = desktopClipboardHold{unread: true}
		}
	}
	view.sentClip, view.sentImage = "", imageDigest{}
	view.files.sentKey, view.files.offeredKey, view.files.dropped, view.files.pasteAfter = "", "", false, false
	if !shared {
		view.files.receive = desktopFileReceive{}
		state.dropPendingRemoteFiles(view)
	}
	view.shareActive = state.ownsDesktopClipboard(view)
	if view.isVNC() {
		view.shareKnown = true
		desktop.SetClipboardSharing(view.session, view.shareActive, keepLocal)
	} else if sharer, ok := view.session.(desktop.ClipboardSharer); ok {
		sharer.SetClipboardSharing(shared)
	}
}

// setDesktopReadOnly turns a VNC session's read-only mode on or off while it
// runs and saves the choice with its host, as the host editor's switch does.
// Turning it on lets go of everything the remote holds, stops the assistant
// and forces the clipboard exchange off without changing the host's clipboard
// preference; turning it off restores that preference and the keyboard.
func (state *State) setDesktopReadOnly(session *Session, readOnly bool) {
	view := session.desk
	if view == nil || view.ended || session.host.Protocol != protocolVNC || view.readOnly == readOnly {
		return
	}
	if readOnly {
		view.releaseInput()
		view.readOnly = true
		view.released = false
		view.desktopUserInput()
		state.setDesktopClipboard(view, false)
	} else {
		view.readOnly = false
		view.released = false
		state.setDesktopClipboard(view, session.host.Clipboard)
	}
	host := session.host
	host.ReadOnly = readOnly
	if index := state.hostIndex(session.HostID); index >= 0 {
		saved := state.hosts[index]
		if saved.ReadOnly != readOnly {
			updated := saved
			updated.ReadOnly = readOnly
			state.replaceHost(index, saved, updated)
			state.save()
		}
	} else {
		session.host = host
	}
	session.reusePolicy.clipboard = session.host.Clipboard && !session.host.desktopReadOnly()
	state.syncShortcutCapture()
}

// typeLoginPassword types the password of the system account the session's
// server authenticated at the server's own login window, and presses Return.
// Authentication signs in the connection, not the user's session: macOS Screen
// Sharing accepts the account with ARD and still shows its login window, where
// the password has to be typed by hand. Only the user can know that window is
// what the picture shows, so this runs only when they ask for it.
func (view *desktopView) typeLoginPassword() {
	if view.ended || view.readOnly || view.account == nil {
		return
	}
	_, password, ok := view.account.Account()
	if !ok || password == "" {
		return
	}
	view.desktopUserInput()
	if err := view.session.SendText(password); err != nil {
		return
	}
	view.tap(nil, desktop.KeyEvent{Key: desktop.KeyEnter})
}

// declareDesktopBody declares the bars of a remote desktop in its pane: the
// title and state over the picture, the controls that act on it, and the strip
// that names the escape chord under it. The picture itself is a slot the page
// paints, so the controls declared over it are page elements too.
func (state *State) declareDesktopBody(session *Session, bounds gfx.Rect) {
	view, s := session.desk, state.paneBody(session)
	s.declared = true
	pal := state.pal
	canvas := ui.Canvas()
	view.present()
	view.pixelScale = canvas.PixelScale()
	view.area = view.layout(bounds).area
	title := session.Title
	if title == "" {
		title = session.Address
	}
	status, _ := state.sessionStatus(session)
	showStatus := session.phase != sshconn.PhaseConnected || view.ended
	s.light, s.capture, s.latency = ui.Box{}, ui.Box{}, ui.Box{}
	s.latencyShown = false
	if !view.chromeless && !view.fullscreen {
		s.latencyBadge, s.latencyShown = state.desktopLatencyBadge(canvas, view)
	}
	if s.pictureDraw == nil || s.pictureSession != session.ID {
		// A pane slot outlives the session it showed: bind the draw to this
		// session's identity and look it up by it, so a later one in the same
		// slot paints its own picture.
		id := session.ID
		s.pictureSession = id
		s.pictureDraw = func(d *ui.DrawContext) {
			if session, ok := state.sessionByIDPointer(id); ok && session.desk != nil {
				state.paintDesktopPicture(d, session)
			}
		}
	}
	if view.chromeless || view.fullscreen {
		// The picture fills the pane or the whole window: a view that shows the
		// picture alone drops the bars, and a fullscreen view keeps only its
		// floating bar over the picture. Absolute children paint after the
		// picture, so declaring the bars here would lay them over it.
		ui.Stack().Fill().Background(pal.workspace).Children(func() {
			ui.Slot().Fill().Background(state.ground(state.termPal.terminal)).Draw(s.pictureDraw)
			state.declareDesktopEnded(session, view.area.X-bounds.X, view.area.Y-bounds.Y)
			state.declareDesktopAI(session, view.area.X-bounds.X, view.area.Y-bounds.Y)
			if view.fullscreen {
				state.declareDesktopFullscreenControls(view, session)
			}
		})
		return
	}
	ui.Column().Fill().Background(pal.workspace).Children(func() {
		state.declareDesktopInfoBar(session, view, s, bounds, title, status, showStatus)
		ui.Stack().Grow(1).Children(func() {
			ui.Slot().Fill().Background(state.ground(state.termPal.terminal)).Draw(s.pictureDraw)
			state.declareDesktopEnded(session, 0, 0)
			state.declareDesktopAI(session, 0, 0)
		})
		state.declareDesktopStrip(session, view, s)
	})
}

// declareDesktopInfoBar declares the line over the picture: the light, the
// title and state, the controls that act on the desktop, and the keyboard
// switch. Only a windowed view with its bars shows it.
func (state *State) declareDesktopInfoBar(session *Session, view *desktopView, s *sessionPaneUI, bounds gfx.Rect, title, status string, showStatus bool) {
	pal, m := state.pal, state.messages
	canvas := ui.Canvas()
	bar := ui.Stack().Height(infoBarHeight).Shrink(0).Background(pal.workspace)
	bar.Children(func() {
		ui.Row().Fill().PadSides(0, termPadX, 0, termPadX-2).Items(ui.Center).Children(func() {
			ui.Row().Grow(1).Gap(8).MarginSides(0, 10, 0, 0).Items(ui.Center).Children(func() {
				s.light = ui.Slot().Size(16, 16)
				if session.busy {
					// The page's spinner paints the light's place while the
					// connection is busy and asks for frames itself.
					s.light = s.light.Children(func() { ui.Spinner().Size(16, 16) })
				}
				ui.Text(title).FontSize(barTitleSize).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(22).
					Width(canvas.TextWidthWeight(title, barTitleSize, gfx.WeightSemibold)+2).Ellipsis().MarginSides(0, 4, 0, 0)
				if showStatus {
					ui.Text(status).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.muted).LineHeight(22).
						Width(canvas.TextWidthWeight(status, metrics.FontSizeS, gfx.WeightMedium) + 2)
				}
			})
			ui.Row().Gap(barToolGap).Shrink(0).Items(ui.Center).Children(func() {
				state.declareDesktopTools(session, view, bounds)
				state.declareIconButton(state.paneIdentity(session, hitDesktopHideBars), iconEyeOff, m.Desktop.HideBars, false, iconButtonQuiet).Size(barToolSize, barToolSize).Shrink(0)
				if state.desktopOwnsNotesToggle(session) && state.toolbarVisible(toolbarTerminal, hitNotesPanel) {
					notesStyle := iconButtonQuiet
					if state.notesPanelOpen() {
						notesStyle = iconButtonActive
					}
					state.declareIconButton(state.paneIdentity(session, hitNotesPanel), iconNotebook, state.noteText("Notes", "笔记", "Заметки"), false, notesStyle).Size(barToolSize, barToolSize).Shrink(0)
				}
				if !view.readOnly {
					s.capture, _ = state.declareDesktopKeyboardSwitch(session, view, view.area.Width >= desktopKeyboardLabelMinWidth)
				}
				if state.toolbarVisible(toolbarTerminal, hitSwitchConnection) {
					state.declareSwitchConnectionButton(hitPaneSwitchConnectionList.At(int(session.ID)))
				}
				if state.paneInSplit(session.ID) {
					state.declareSessionMaximizeButton(session)
					state.declarePaneBarClose(session)
				}
			})
		})
		ui.Row().FillWidth().Height(1).Self(ui.End).Background(pal.line)
	})
}

// desktopInfoBarSession is the active desktop pane when its normal info bar
// with tools is on screen: not chromeless, not a fullscreen desktop.
func (state *State) desktopInfoBarSession() *Session {
	if state.activeSection != sectionTerminal || state.fullscreenDesktop() != nil {
		return nil
	}
	session, ok := state.sessionByIDPointer(state.activeSessionID)
	if !ok || session.desk == nil || session.desk.chromeless || session.desk.fullscreen {
		return nil
	}
	return session
}

// desktopOwnsNotesToggle reports whether this desktop pane is where the notes
// toggle lives: its info bar is drawn and no shared terminal rail carries the
// workspace's terminal tools. A desktop sharing its workspace with a live
// terminal gets the toggle from that rail instead, so the action has one place.
func (state *State) desktopOwnsNotesToggle(session *Session) bool {
	return session != nil && session.ID == state.activeSessionID && (toolbarLayout{State: state}).desktopHasNotesToggle()
}

// declareDesktopKeyboardSwitch declares the keyboard switch of a desktop bar.
// Where the bar has room it names the keyboard's owner in words beside the
// keyboard icon, like the bar's other tools; on a narrow bar it stays a compact
// icon. While Motty keeps the keyboard the switch takes the warning treatment,
// as broadcast does, because keystrokes no longer go to the remote desktop. It
// returns the control and the width it takes so a bar laid out by hand can
// reserve its room.
func (state *State) declareDesktopKeyboardSwitch(session *Session, view *desktopView, named bool) (ui.Box, float32) {
	m := state.messages.Desktop
	hint := fmt.Sprintf(m.TipCapture, desktopEscapeChord)
	if view.released {
		hint = fmt.Sprintf(m.TipRelease, desktopEscapeChord)
	}
	id := state.paneIdentity(session, hitDesktopCapture)
	if !named {
		style := iconButtonActive
		if view.released {
			style = iconButtonWarning
		}
		return state.declareIconButton(id, iconKeyboard, hint, view.ended, style).Size(barToolSize, barToolSize), barToolSize
	}
	label, variant := m.CaptureOwnerDesktop, ui.ButtonSecondary
	if view.released {
		label, variant = m.CaptureOwnerMotty, ui.ButtonWarning
	}
	button := ui.Button(label).XSmall().Icon(lucideIcons[iconKeyboard]).Variant(variant).
		HitWith(id, label, gfx.HitOptions{Hint: hint}).Shrink(0)
	if view.ended {
		button = button.Disabled(true)
	}
	return button, state.desktopKeyboardLabelWidth(ui.Canvas(), label)
}

// desktopKeyboardLabelWidth is the width the named keyboard switch takes: an
// XSmall button with its leading icon and label, measured as ui.Button fits it.
func (state *State) desktopKeyboardLabelWidth(canvas *gfx.Canvas, label string) float32 {
	height, padding, fontSize, _ := style.ButtonGeometry(state.theme.Metrics, style.SizeXSmall)
	return canvas.TextWidthWeight(label, fontSize, gfx.WeightMedium) + 2*padding +
		style.ButtonIconExtent(height) + style.ButtonIconGap
}

// declareDesktopTools declares the scaling choice, Ctrl+Alt+Del where the pane
// has room for it, and the keyboard switch along the right of the info bar. The
// row sizes itself to its labels; the app's identities are kept, so the central
// click handler still runs the actions.
func (state *State) declareDesktopTools(session *Session, view *desktopView, bounds gfx.Rect) {
	m := state.messages.Desktop
	ui.Row().Gap(state.theme.Metrics.GapItem).Shrink(0).Items(ui.Center).Children(func() {
		if bounds.Width >= 760 && !view.readOnly {
			state.declareDesktopTool(session, view, hitDesktopCtrlAltDel, m.CtrlAltDel)
			if view.account != nil {
				// A server that signs the account in but runs its own login window
				// (macOS Screen Sharing) needs that password typed there.
				state.declareDesktopTool(session, view, hitDesktopLogin, m.TypeLoginPassword)
			}
		}
		fitLabel, actualLabel, fullscreenLabel := m.Fit, m.Actual, m.Fullscreen
		fit := ui.Button(fitLabel).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopFit), fitLabel)
		if view.fit {
			fit = fit.Secondary()
		}
		actual := ui.Button(actualLabel).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopActual), actualLabel)
		if !view.fit {
			actual = actual.Secondary()
		}
		var resolution ui.Box
		rdpBar := session.host.Protocol == protocolRDP
		if rdpBar {
			resolution = ui.Button(m.Resolution).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopResolution), m.Resolution)
			if view.ended {
				resolution = resolution.Disabled(true)
			}
		}
		fullscreen := ui.Button(fullscreenLabel).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopFullscreen), fullscreenLabel)
		if view.ended {
			fullscreen = fullscreen.Disabled(true)
		}
		if _, ok := view.session.(desktop.FrameRefresher); ok {
			state.declareDesktopRefresh(session, view).Shrink(0)
		}
		if session.host.Protocol != protocolSPICE {
			quality := ui.Button(m.Quality).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopQuality), m.Quality)
			if view.ended {
				quality = quality.Disabled(true)
			}
			state.declareDesktopQualityMenu(session, view, quality)
		}
		if view.showsDisplays() {
			display := ui.Button(m.Display).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopDisplay), m.Display)
			if view.ended {
				display = display.Disabled(true)
			}
			state.declareDesktopDisplayMenu(session, view, display)
		}
		if session.host.Protocol == protocolVNC {
			readOnly := ui.Button(m.StripReadOnly).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopReadOnly), m.StripReadOnly)
			if view.readOnly {
				readOnly = readOnly.Secondary()
			}
			if view.ended {
				readOnly = readOnly.Disabled(true)
			}
		}
		if session.host.Protocol == protocolVNC && bounds.Width >= 640 {
			ui.Button(m.SecurityDetails).XSmall().Ghost().Hit(state.paneIdentity(session, hitDesktopSecurity), m.SecurityDetails)
		}
		if rdpBar {
			state.declareDesktopResolutionMenu(session, view, resolution)
		}
	})
}

func (state *State) declareDesktopRefresh(session *Session, view *desktopView) ui.Box {
	return state.declareIconButton(state.paneIdentity(session, hitDesktopRefresh), iconRefresh,
		state.messages.Desktop.RefreshFrame, view.ended, iconButtonQuiet).Size(barToolSize, barToolSize)
}

// declareDesktopTool declares one text button of the desktop bar, disabled once
// the connection has ended.
func (state *State) declareDesktopTool(session *Session, view *desktopView, id gfx.ID, label string) {
	button := ui.Button(label).XSmall().Ghost().Hit(state.paneIdentity(session, id), label)
	if view.ended {
		button = button.Disabled(true)
	}
}

const (
	desktopEndedCardWidth  = float32(460)
	desktopEndedCardHeight = float32(172)
	desktopEndedCardPad    = float32(20)
)

func (state *State) declareDesktopEnded(session *Session, left, top float32) {
	view := session.desk
	if !view.ended {
		return
	}
	area := view.area
	cardWidth := min(max(area.Width-16, 0), desktopEndedCardWidth)
	cardHeight := min(max(area.Height-16, 0), desktopEndedCardHeight)
	pad := min(desktopEndedCardPad, max((cardHeight-52)/2, 0))
	pal, m := state.pal, state.messages.Desktop
	reason := state.failureLine(session)
	if session.err != nil && reason == "" {
		reason = session.err.Error()
	}
	ui.Stack().Absolute().Left(left).Top(top).Width(area.Width).Height(area.Height).Clip().
		Background(withAlpha(pal.shell, 0.78)).Children(func() {
		ui.Slot().Fill().Draw(func(d *ui.DrawContext) { d.Canvas.Block(d.Rect) })
		ui.Stack().Absolute().Left((area.Width-cardWidth)/2).Top((area.Height-cardHeight)/2).
			Width(cardWidth).Height(cardHeight).Background(pal.surface).Radius(radius.popup).
			Border(1, pal.line).Shadow(gfx.ShadowMD).Clip().Children(func() {
			ui.Column().Fill().Pad(pad).Children(func() {
				if cardHeight >= 52 {
					ui.Text(m.Disconnected).FontSize(16).Weight(gfx.WeightSemibold).Color(pal.text).LineHeight(24).Shrink(0).Ellipsis()
				}
				if reason != "" {
					ui.Scroll().Grow(1).MinHeight(0).FillWidth().Scrollbars().Children(func() {
						ui.Wrap(fmt.Sprintf(m.DisconnectedFmt, reason)).FillWidth().FontSize(metrics.FontSizeS).Color(pal.muted).LineHeight(18)
					})
				} else {
					ui.Slot().Grow(1).MinHeight(0)
				}
				if state.canReconnect(session) {
					ui.Row().FillWidth().Height(28).Shrink(0).Items(ui.Center).Justify(ui.End).Children(func() {
						ui.Button(m.Reconnect).Small().Hit(state.paneIdentity(session, hitDesktopReconnect), m.Reconnect)
					})
					if cardHeight >= 140 {
						ui.Text(m.ReconnectHint).FontSize(metrics.FontSizeS).Color(pal.faint).LineHeight(18).Shrink(0).Ellipsis()
					}
				}
			})
		})
	})
}

// declareDesktopAI declares the banner over the top of the picture while the
// assistant works the desktop: what is going on, and Stop. The picture around
// it still takes the user's pointer, which takes the desktop back as well.
func (state *State) declareDesktopAI(session *Session, left, top float32) {
	view := session.desk
	if view.ai == nil || view.ended {
		return
	}
	pal, m, canvas := state.pal, state.messages.Desktop, ui.Canvas()
	const bannerHeight, bannerMargin = 32, 8
	ui.Row().Absolute().Left(left).Top(top + bannerMargin).Width(view.area.Width).Height(bannerHeight).Justify(ui.Center).Children(func() {
		ui.Row().Height(bannerHeight).PadSides(0, 6, 0, 12).Gap(10).Shrink(1).Items(ui.Center).
			Background(pal.surface).Border(1, pal.accent).Radius(radius.popup).Shadow(gfx.ShadowMD).Children(func() {
			ui.Text(m.AIControlling).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.text).LineHeight(18).
				Width(canvas.TextWidthWeight(m.AIControlling, metrics.FontSizeS, gfx.WeightMedium) + 2).Shrink(1).Ellipsis()
			ui.Button(m.AIStop).Small().Hit(state.paneIdentity(session, hitDesktopAIStop), m.AIStop).Shrink(0)
		})
	})
}

// paintDesktopAI marks the picture while the assistant works it: an outline
// round what is shown, and a ring where its pointer is.
func (state *State) paintDesktopAI(canvas *gfx.Canvas, view *desktopView, area gfx.Rect, origin gfx.Point, scale float32) {
	accent := state.pal.accent
	shown := gfx.Rect{X: origin.X, Y: origin.Y, Width: float32(view.width) * scale, Height: float32(view.height) * scale}
	left, top := max(shown.X, area.X), max(shown.Y, area.Y)
	right, bottom := min(shown.X+shown.Width, area.X+area.Width), min(shown.Y+shown.Height, area.Y+area.Height)
	if right > left && bottom > top {
		canvas.RoundedOutline(gfx.Rect{X: left + 1, Y: top + 1, Width: right - left - 2, Height: bottom - top - 2}, 0, 2, accent)
	}
	if !view.ai.moved {
		return
	}
	const ring = 7
	x := origin.X + (float32(view.ai.at[0])+0.5)*scale
	y := origin.Y + (float32(view.ai.at[1])+0.5)*scale
	mark := gfx.Rect{X: x - ring, Y: y - ring, Width: 2 * ring, Height: 2 * ring}
	canvas.Rounded(mark, ring, withAlpha(accent, 0.3))
	canvas.RoundedOutline(mark, ring, 2, accent)
}

// declareDesktopStrip declares the status line under the picture: what the
// picture shows, the escape chord, and the latency badge. Only a windowed view
// with its bars shows it.
func (state *State) declareDesktopStrip(session *Session, view *desktopView, s *sessionPaneUI) {
	pal, m := state.pal, state.messages
	canvas := ui.Canvas()
	strip := ui.Stack().Height(desktopStripHeight).Shrink(0).Background(pal.workspace)
	strip.Children(func() {
		ui.Row().FillWidth().Height(1).Self(ui.Start).Background(pal.line)
		ui.Row().Fill().PadX(termPadX).Items(ui.Center).Children(func() {
			// The facts take what room the chord leaves; the clipboard switch
			// keeps its room and follows them, where a host that does not share
			// shows the copy this opens.
			ui.Row().Grow(1).Shrink(1).Items(ui.Center).Gap(10).Children(func() {
				if facts := state.desktopStripFacts(view, session); facts != "" {
					status := ui.Text(facts).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(pal.faint).LineHeight(16).Ellipsis().Shrink(1)
					if session.host.Protocol == protocolVNC && !view.chromeless && !view.fullscreen {
						status.HitWith(state.paneIdentity(session, hitDesktopSecurityStatus), m.Desktop.SecurityDetails, gfx.HitOptions{Role: gfx.RoleButton})
					}
				}
				if !view.readOnly {
					state.declareDesktopClipboardSwitch(session, view)
				}
			})
			if s.latencyShown {
				s.latency = ui.Slot().Size(s.latencyBadge.width+12, 16).MarginSides(0, 8, 0, 0).Shrink(0)
			}
			chordText := m.Desktop.StripCaptured
			colour := pal.muted
			if view.readOnly {
				chordText, colour = m.Desktop.StripReadOnly, pal.faint
			} else {
				if view.released {
					chordText, colour = m.Desktop.StripReleased, pal.warning
				}
				chordText = fmt.Sprintf(chordText, desktopEscapeChord)
			}
			ui.Text(chordText).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(colour).LineHeight(16).
				Width(canvas.TextWidthWeight(chordText, metrics.FontSizeS, gfx.WeightMedium) + 2).Shrink(0)
		})
	})
}

// declareDesktopClipboardSwitch declares the status line's clipboard switch. It
// shows the state the session is in; when the host does not share, it offers
// to, and a click turns the exchange on or off while the desktop runs, saving
// the choice with the host.
func (state *State) declareDesktopClipboardSwitch(session *Session, view *desktopView) {
	if view.readOnly {
		return
	}
	pal, m := state.pal, state.messages.Desktop
	id := state.paneIdentity(session, hitDesktopClipboard)
	label, colour := m.StripClipboardShare, pal.accent
	if view.clipboard {
		label, colour = m.StripClipboard, pal.faint
		if !state.ownsDesktopClipboard(view) {
			label = m.StripClipboardPaused
		} else if view.files.busy() {
			label = m.StripClipboardPreparing
		} else if confirmer, ok := view.session.(desktop.ClipboardConfirmer); ok {
			status := confirmer.ClipboardOfferStatus()
			if !status.Ready {
				label = m.StripClipboardConnecting
			} else if status.Rejected {
				label = m.StripClipboardRejected
			} else if status.Pending {
				label = m.StripClipboardConnecting
			}
		}
	}
	if view.ended {
		colour = pal.faint
	}
	if canvas := ui.Canvas(); canvas != nil && canvas.Hovered() == id && !view.ended {
		colour = pal.accent
	}
	ui.Text(label).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(colour).LineHeight(16).Shrink(0).
		HitWith(id, m.ShareClipboard, gfx.HitOptions{
			Role: gfx.RoleCheckbox, Checked: view.clipboard, Disabled: view.ended,
			Cursor: gfx.PointerCursorHand, Hint: m.ShareClipboard,
		})
}

// paintDesktopDetails paints what a remote desktop's page leaves by hand: the
// light or spinner in the info bar, the latency badge on the status strip, and
// the one the fullscreen bar holds. A chromeless view lays nothing over the
// picture: its edges are the remote's own taskbar and panels, so a badge there
// would hide them and take their clicks. The picture itself and the bars'
// controls are page elements.
func (state *State) paintDesktopDetails(canvas *gfx.Canvas, session *Session, bounds gfx.Rect) {
	pal := state.pal
	view, s := session.desk, state.paneBody(session)

	if !view.chromeless && !view.fullscreen {
		if s.latencyShown {
			state.paintDesktopLatency(canvas, s.latency.Rect(), s.latencyBadge, state.paneIdentity(session, hitDesktopLatency))
		}
		// The busy spinner is a page leaf in the light's place; the resting
		// light is the window's own dot.
		if !session.busy {
			kind, _ := state.sessionLight(session)
			_, dot := state.sessionStatus(session)
			spot := s.light.Rect()
			paintLight(canvas, spot.X+spot.Width/2, spot.Y+spot.Height/2, kind, dot, pal.workspace)
		}
	}
	if view.fullscreen {
		state.paintDesktopFullscreenLatency(canvas, session)
	}
}

// paintDesktopPicture paints the picture in the slot the page declared for it:
// the ground, the picture clipped to its area, the end notice over it, the
// remote pointer where the workbench draws it, and the hit and focus of the
// picture itself.
func (state *State) paintDesktopPicture(d *ui.DrawContext, session *Session) {
	m := state.messages
	view := session.desk
	canvas := d.Canvas
	area := view.area
	view.pixelScale = canvas.PixelScale()
	view.area = area
	state.followDesktop(canvas, session)
	// The area behind the picture is the terminal's ground, so a picture that
	// does not fill the pane sits on a quiet surface. The bars lay that ground
	// in their flex stack; a chromeless or fullscreen session drops the stack,
	// so the ground is painted here instead.
	if view.chromeless || view.fullscreen {
		canvas.Fill(area, state.ground(state.termPal.terminal))
	}
	canvas.Clip(area)
	var origin gfx.Point
	var scale float32 = 1
	if view.width > 0 && view.height > 0 {
		origin, scale = view.place(area)
		if view.oneToOne() {
			view.surface.DrawPixels(canvas, origin)
		} else {
			view.surface.Draw(canvas, gfx.Rect{X: origin.X, Y: origin.Y, Width: float32(view.width) * scale, Height: float32(view.height) * scale})
		}
		state.paintDesktopTextures(canvas, view, origin, scale)
	}
	if view.picking && view.width > 0 && view.height > 0 {
		state.paintDesktopPick(canvas, view, area, origin, scale)
	}
	if view.ai != nil && view.width > 0 && view.height > 0 {
		state.paintDesktopAI(canvas, view, area, origin, scale)
	}
	canvas.Unclip()

	name := fmt.Sprintf(m.Desktop.AccessibleFmt, session.Address)
	cursor, cursorImage := view.pointerCursor(view.pointerScale())
	var cursorAt gfx.CursorImageFunc
	if view.inverted && !view.readOnly {
		// The remote's shape takes its colour from the picture under it, so the
		// system is given one it makes for the pointer's place instead.
		cursor, cursorImage, cursorAt = gfx.PointerCursorImage, nil, view.cursorAt
	}
	if view.ended || view.readOnly {
		cursor, cursorImage, cursorAt = gfx.PointerCursorDefault, nil, nil
	}
	if view.picking {
		cursor, cursorImage, cursorAt = gfx.PointerCursorCrosshair, nil, nil
	}
	canvas.HitWithOptions(hitTerminalList.At(int(session.ID)), area, name, gfx.HitOptions{
		Role: gfx.RoleTerminal, Autofocus: session.ID == state.activeSessionID && !view.ended,
		Cursor: cursor, CursorImage: cursorImage, CursorImageAt: cursorAt,
	})
	if view.focusPending {
		state.desktopFocus = hitTerminalList.At(int(session.ID))
		view.focusPending = false
	}
}

// paintDesktopTextures draws the shared GPU texture layers a session decoded
// instead of copying through the CPU picture. Each layer's texture is mapped
// over its whole destination rectangle; the layer's regions clip that draw to
// the parts CPU updates have not overwritten.
func (state *State) paintDesktopTextures(canvas *gfx.Canvas, view *desktopView, origin gfx.Point, scale float32) {
	source, ok := view.session.(desktop.TextureSource)
	if !ok {
		return
	}
	layers := source.Textures()
	if len(layers) == 0 {
		return
	}
	oneToOne := view.oneToOne()
	mapRect := func(r desktop.Rect) gfx.Rect {
		left := origin.X + float32(r.X)*scale
		top := origin.Y + float32(r.Y)*scale
		right := origin.X + float32(r.X+r.Width)*scale
		bottom := origin.Y + float32(r.Y+r.Height)*scale
		if !oneToOne {
			left, top = snapDesktopEdge(left), snapDesktopEdge(top)
			right, bottom = snapDesktopEdge(right), snapDesktopEdge(bottom)
		}
		return gfx.Rect{X: left, Y: top, Width: right - left, Height: bottom - top}
	}
	for _, layer := range layers {
		t := layer.Texture
		if t.ID == 0 || t.Handle == 0 || t.Width <= 0 || t.Height <= 0 || layer.Dest.Empty() {
			continue
		}
		texture := gfx.NativeTexture{ID: t.ID, Handle: t.Handle, Width: t.Width, Height: t.Height, Version: t.Version}
		bounds := mapRect(layer.Dest)
		if len(layer.Regions) == 0 {
			canvas.DrawTexture(&texture, bounds, 0)
			continue
		}
		for _, region := range layer.Regions {
			if region.Empty() {
				continue
			}
			clip := mapRect(region)
			if clip.Width <= 0 || clip.Height <= 0 {
				continue
			}
			canvas.Clip(clip)
			canvas.DrawTexture(&texture, bounds, 0)
			canvas.Unclip()
		}
	}
}

func snapDesktopEdge(value float32) float32 {
	return float32(math.Floor(float64(value) + 0.5))
}

// claimDesktopFocus gives the keyboard back to the remote desktop that asked
// for it in this paint, unless the click before it put the keyboard in a text
// field or a keyboard-navigable list/tree row or combobox (such as the session
// manager's host list or filter): those keep what the user clicked them for,
// until a click on the picture takes the keyboard to the remote again. A
// button, a tab or a menu entry types nothing, so the desktop has it back.
func (state *State) claimDesktopFocus(canvas *gfx.Canvas) {
	claim := state.desktopFocus
	if claim.IsZero() {
		return
	}
	state.desktopFocus = gfx.ID{}
	// Do not override the non-modal transfer center popover's focus request or
	// focus inside it; closing the center re-arms focusPending for the desktop.
	if state.transferCenterTakesFocus() {
		return
	}
	if focused := canvas.Focused(); !focused.IsZero() && focused != claim {
		if state.hostsPanelOwnsTreeFocus(focused) || state.noteSidebarOwnsFocus(focused) {
			return
		}
		for _, hit := range canvas.Hits() {
			if hit.ID == focused && (hit.Role == gfx.RoleTextField || hit.Role == gfx.RoleOption || hit.Role == gfx.RoleCombobox) {
				return
			}
		}
	}
	canvas.RequestFocus(claim)
}

// desktopTargetFor is the desktop a session's pane asks for when it connects:
// the picture area of the page it is on, at the interface scale its host asks
// for on the display last painted. A new dial uses the saved bar setting,
// which may have changed since the current view opened.
func (state *State) desktopTargetFor(session *Session, chromeless bool) desktopTarget {
	scale := session.host.remoteScale(state.pixelScale)
	layout := toolbarLayout{State: state, desktop: session, chromeless: chromeless}
	bounds := layout.desktopBounds(session, state.viewport)
	if session.desk != nil && session.desk.fullscreen {
		return desktopTargetFor(bounds, scale)
	}
	return desktopTargetFor(desktopGeometryAt(bounds, chromeless).area, scale)
}

// setDesktopChromeless turns a session's bars off or on, from its tab's menu: the
// choice is the host's, so it is written there for the next connection, and every
// session of the host that is open now is brought into step.
func (state *State) setDesktopChromeless(session *Session, chromeless bool) {
	if session.desk == nil || session.host.Chromeless == chromeless {
		return
	}
	for index := range state.hosts {
		if state.hosts[index].ID == session.HostID {
			state.hosts[index].Chromeless = chromeless
		}
	}
	for index := range state.sessions {
		other := &state.sessions[index]
		if other.HostID != session.HostID {
			continue
		}
		// The host copy is written even for a session with no view yet (one
		// waiting at the VNC password prompt), so its openDesktop follows.
		other.host.Chromeless = chromeless
		if other.desk != nil {
			other.desk.chromeless = chromeless
		}
	}
	state.save()
}

// canRedialDesktopAtSize keeps an automatic resize from applying host edits
// that would otherwise take effect the next time the user connects.
func (state *State) canRedialDesktopAtSize(session *Session, dialed Host) bool {
	host := session.host
	algoMode, algoList := host.savedAlgo()
	if !sameEndpoint(host, dialed) || reusePolicyFor(host) != session.reusePolicy ||
		!session.reuseOptions.Equal(host.SSHOptions) ||
		algoMode != session.dialedAlgoMode || algoList != session.dialedAlgoList ||
		host.Auth != dialed.Auth || host.Identity != dialed.Identity ||
		host.Credential != dialed.Credential || host.IdentitiesOnly != dialed.IdentitiesOnly {
		return false
	}
	route, valid := state.reuseRouteFor(host)
	return valid == session.reuseRouteValid && route.proxyKey == session.reuseRoute.proxyKey &&
		route.jumpPath == session.reuseRoute.jumpPath && slices.EqualFunc(route.jumpPolicies, session.reuseRoute.jumpPolicies, jumpPolicy.equal)
}

// followDesktop keeps a server that can change its desktop's size the size of
// the pane. The pane has to hold a size for desktopResizeDelay before the server
// is asked, and a frame is requested for the end of the wait, so a settled pane
// costs nothing and a dragged window asks once.
func (state *State) followDesktop(canvas *gfx.Canvas, session *Session) {
	view := session.desk
	if view.ended || !view.active || !view.fit || !(view.reconnectOnResize || view.follows()) || view.width <= 0 {
		view.settling = false
		view.resizeReady = false
		return
	}
	scale := view.remoteScale()
	if view.asked == (desktopTarget{}) {
		view.asked = desktopTarget{width: view.width, height: view.height, scale: scale}
	}
	// A display of another scale is a new target only for a host that follows
	// it; at 100% the pane's logical size is what the server is given.
	target := desktopTargetFor(view.area, scale)
	leavingSpan := view.spanSent && view.span == nil
	if target != view.pending {
		view.resizeReady = false
	}
	if target.width <= 0 || target.height <= 0 || target == view.asked && !leavingSpan {
		view.settling = false
		return
	}
	if view.reconnectOnResize && view.span == nil {
		conn, ok := session.conn.(*desktopConn)
		if !ok || state.modal != modalNone || !state.canReconnectLive(session) || !state.canRedialDesktopAtSize(session, conn.request.Host) {
			view.settling = false
			view.resizeReady = false
			return
		}
	}
	now := canvas.Now()
	if !view.settling || target != view.pending {
		view.pending, view.pendingSince, view.settling = target, now, true
	}
	if wait := view.pendingSince + desktopResizeDelay - now; wait > 0 {
		canvas.RequestFrameIn(wait)
		return
	}
	// A spanned desktop needs its monitor layout sent over Display Control.
	if view.reconnectOnResize && view.span == nil {
		if !view.resizeReady {
			view.resizeReady = true
			state.postWake()
		}
		return
	}
	view.settling = false
	view.asked = target
	if monitors, ok := view.resizer.(desktop.MonitorResizer); ok && view.span != nil {
		view.spanSent = true
		_ = monitors.ResizeMonitors(desktopMonitorLayout(view.span, target.scale/view.displayScale(), target.scale))
		return
	}
	view.spanSent = false
	_ = view.resizer.Resize(target.width, target.height, target.scale)
}

// desktopStripFacts is the left side of the status line without the clipboard
// switch: the remote picture's size and the scale it is shown at, and what
// protects the connection.
func (state *State) desktopStripFacts(view *desktopView, session *Session) string {
	m := state.messages.Desktop
	var parts []string
	if view.width > 0 {
		size := fmt.Sprintf(m.StripSizeFmt, view.width, view.height)
		_, scale := view.place(view.area)
		if view.oneToOne() {
			scale *= max(view.pixelScale, 1) // a picture drawn pixel for pixel is at 100%
		}
		if percent := int(math.Round(float64(scale) * 100)); percent != 100 {
			size += fmt.Sprintf(" (%d%%)", percent)
		}
		parts = append(parts, size)
	}
	switch {
	case session.host.Protocol == protocolVNC && view.session.Info().Security != "":
		parts = append(parts, state.vncSecurityStatus(view))
		if session.host.tunneled() || session.desktopTunnel {
			parts = append(parts, m.StripEncrypted)
		}
	case session.host.tunneled() || session.desktopTunnel:
		parts = append(parts, m.StripEncrypted)
	case view.session.Info().Encrypted:
		if session.host.Protocol == protocolVNC {
			parts = append(parts, m.StripVNCEncrypted)
		} else {
			parts = append(parts, m.StripTLS)
		}
	default:
		parts = append(parts, m.StripPlain)
	}
	return strings.Join(parts, " · ")
}

// desktopStripLeft is the status line's text for the tab's tooltip: the facts
// and, when the clipboard is shared, that state too.
func (state *State) desktopStripLeft(view *desktopView, session *Session) string {
	facts := state.desktopStripFacts(view, session)
	if view.readOnly {
		if facts == "" {
			return state.messages.Desktop.StripReadOnly
		}
		return facts + " · " + state.messages.Desktop.StripReadOnly
	}
	if !view.clipboard {
		return facts
	}
	if facts == "" {
		return state.messages.Desktop.StripClipboard
	}
	return facts + " · " + state.messages.Desktop.StripClipboard
}

// hostSubtitle is the line under a host's name in the list: the account it signs
// in as, or for a VNC host that signs in to nothing, the protocol.
func (state *State) hostSubtitle(host Host) string {
	switch {
	case host.Protocol == protocolADB:
		return state.messages.Tools.ProtocolADB
	case host.Protocol == protocolWeb:
		return state.messages.Tools.ProtocolWeb
	case host.Protocol == protocolLocal:
		return state.messages.Tools.ProtocolLocal
	case host.Protocol == protocolRDP:
		if host.User == "" {
			return state.messages.Desktop.ProtocolRDP
		}
		return host.User
	case host.Protocol == protocolSPICE && !host.ViaSSH:
		return state.messages.Desktop.ProtocolSPICE
	case host.isDesktop() && !host.ViaSSH && host.User == "":
		return state.messages.Desktop.ProtocolVNC
	}
	return state.login(host)
}

// rdpCertificateDescription is the line the host-key dialog opens with when it
// asks about an RDP server's certificate: that it is new, or, more loudly, that it
// is not the one the user trusted.
func (state *State) rdpCertificateDescription(key sshconn.HostKeyInfo) string {
	m := state.messages.Desktop
	if len(key.Known) > 0 {
		return fmt.Sprintf(m.CertChangedFmt, key.Address, key.Known[0])
	}
	return fmt.Sprintf(m.CertNewFmt, key.Address)
}

// spiceCertificateDescription is the line the host-key dialog opens with when
// it asks about a SPICE server's TLS certificate.
func (state *State) spiceCertificateDescription(key sshconn.HostKeyInfo) string {
	m := state.messages.Desktop
	if len(key.Known) > 0 {
		return fmt.Sprintf(m.SpiceCertChangedFmt, key.Address, key.Known[0])
	}
	return fmt.Sprintf(m.SpiceCertNewFmt, key.Address)
}

func (state *State) vncKeyDescription(key sshconn.HostKeyInfo) string {
	m := state.messages.Desktop
	if len(key.Known) > 0 {
		return fmt.Sprintf(m.VNCKeyChangedFmt, key.Address, key.Known[0])
	}
	return fmt.Sprintf(m.VNCKeyNewFmt, key.Address)
}

func (state *State) vncCertificateDescription(key sshconn.HostKeyInfo) string {
	m := state.messages.Desktop
	if len(key.Known) > 0 {
		return fmt.Sprintf(m.VNCCertChangedFmt, key.Address, key.Known[0])
	}
	return fmt.Sprintf(m.VNCCertNewFmt, key.Address)
}
