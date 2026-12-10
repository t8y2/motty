package workbench

import (
	"context"
	"math"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"motty/internal/desktop"
)

// followingDesktop is the picture of a server that changes its desktop to the
// size it is asked for, as an RDP server with a display control channel does.
type followingDesktop struct {
	mu      sync.Mutex
	done    chan struct{}
	once    sync.Once
	width   int
	height  int
	shown   [2]int
	can     bool
	sharing bool
	resizes []desktopTarget
	pointer [][2]int
}

func newFollowingDesktop(width, height int, can bool) *followingDesktop {
	return &followingDesktop{done: make(chan struct{}), width: width, height: height, can: can}
}

func (s *followingDesktop) Info() desktop.Info { return desktop.Info{Protocol: "RDP", Encrypted: true} }
func (s *followingDesktop) Size() (int, int)   { return s.width, s.height }
func (s *followingDesktop) Present(dst desktop.Presenter) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.shown == [2]int{s.width, s.height} {
		return false
	}
	s.shown = [2]int{s.width, s.height}
	dst.Resize(s.width, s.height)
	return true
}
func (s *followingDesktop) Done() <-chan struct{} { return s.done }
func (s *followingDesktop) Err() error            { return nil }
func (s *followingDesktop) SendPointer(x, y int, _ desktop.Buttons) error {
	s.mu.Lock()
	s.pointer = append(s.pointer, [2]int{x, y})
	s.mu.Unlock()
	return nil
}
func (s *followingDesktop) SendWheel(int, int, desktop.Wheel, desktop.Buttons) error { return nil }
func (s *followingDesktop) SendKey(desktop.KeyEvent) error                           { return nil }
func (s *followingDesktop) SendText(string) error                                    { return nil }
func (s *followingDesktop) SetClipboard(string) error                                { return nil }
func (s *followingDesktop) SetClipboardSharing(shared bool) {
	s.mu.Lock()
	s.sharing = shared
	s.mu.Unlock()
}
func (s *followingDesktop) sharedClipboard() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.sharing
}
func (s *followingDesktop) RemoteClipboard() (string, bool) { return "", false }
func (s *followingDesktop) Bells() int                      { return 0 }
func (s *followingDesktop) SetActive(bool)                  {}
func (s *followingDesktop) Close() error                    { s.once.Do(func() { close(s.done) }); return nil }
func (s *followingDesktop) CanResize() bool                 { return s.can }
func (s *followingDesktop) Resize(width, height int, scale float32) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.resizes = append(s.resizes, desktopTarget{width: width, height: height, scale: scale})
	s.width, s.height = width, height
	return nil
}

func (s *followingDesktop) Snapshot(dst []byte) ([]byte, int, int) {
	width, height := s.Size()
	return append(dst[:0], make([]byte, width*height*4)...), width, height
}

func (s *followingDesktop) asked() []desktopTarget {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]desktopTarget(nil), s.resizes...)
}

// pictureTiles are the tiles of the remote picture among a frame's images; the
// window's own icons and backgrounds are bitmaps too.
func pictureTiles(canvas *gfx.Canvas) []gfx.Image {
	var tiles []gfx.Image
	for _, image := range canvas.Images() {
		if image.Bitmap.ID >= 1<<61 {
			tiles = append(tiles, image)
		}
	}
	return tiles
}

// frames paints a state the way a window does: one canvas that knows the
// display scale and a clock the test moves.
type frames struct {
	state  *State
	canvas gfx.Canvas
	now    time.Duration
}

func newFrames(state *State, scale float32) *frames {
	f := &frames{state: state}
	f.canvas.SetPixelScale(scale)
	f.canvas.SetClock(func() time.Duration { return f.now })
	return f
}

func (f *frames) paint(size gfx.Size, at time.Duration) {
	f.now = at
	f.state.Resize(size)
	f.canvas.BeginFrame()
	f.state.Paint(&f.canvas, size)
	f.canvas.EndFrame()
}

func followState(t *testing.T, scale float32, can bool, size gfx.Size) (*State, *Session, *followingDesktop, *desktopRequest, *frames) {
	t.Helper()
	return followStateOf(t, scale, can, size, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, DesktopScale: desktopScaleStandard})
}

func followStateOf(t *testing.T, scale float32, can bool, size gfx.Size, host Host) (*State, *Session, *followingDesktop, *desktopRequest, *frames) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	var server *followingDesktop
	var asked desktopRequest
	state.dialDesktop = func(_ context.Context, request desktopRequest) (desktop.Session, error) {
		asked = request
		width, height := request.Width, request.Height
		if width == 0 {
			width, height = 1600, 900
		}
		server = newFollowingDesktop(width, height, can)
		return server, nil
	}
	screen := newFrames(state, scale)
	screen.paint(size, 0)
	eventCanvases[state] = &screen.canvas // events go through the canvas that knows the scale
	addStreamHost(state, host)
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width > 0 })
	return state, session, server, &asked, screen
}

func TestRDPResizeReconnectUsesSettledPaneWithoutDisplayControl(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	host := Host{Label: "Win", Address: "win.example.com", Protocol: protocolRDP, DesktopScale: desktopScaleStandard, ReconnectOnResize: true}
	var loaded Host
	loaded.applyTransport(host.transport())
	if !loaded.ReconnectOnResize {
		t.Fatal("the host lost its resize preference")
	}
	state, session, first, _, screen := followStateOf(t, 1, false, size, host)
	original := session.conn
	screen.paint(size, 0)
	state.setDesktopChromeless(session, true)
	screen.paint(size, time.Second)
	size.Height += 48
	screen.paint(size, time.Second+desktopResizeDelay/2)
	screen.paint(size, time.Second+desktopResizeDelay)
	state.Wake()
	if session.conn != original {
		t.Fatal("reconnected while the pane was still changing")
	}
	// A server may return a different size than requested. It must not cause
	// another dial until the pane changes again.
	state.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) {
		return newFollowingDesktop(800, 600, false), nil
	}
	screen.paint(size, 2*time.Second)
	state.Wake()
	waitUntil(t, state, "replacement desktop", func() bool { return session.conn != original && session.desk != nil })
	replacement := session.conn.(*desktopConn)
	want := desktopTargetFor(desktopLayout(size, true).area, 1)
	if replacement.request.Width != want.width || replacement.request.Height != want.height || len(first.asked()) != 0 {
		t.Fatalf("wanted a new %dx%d connection, got %dx%d and %v dynamic requests", want.width, want.height, replacement.request.Width, replacement.request.Height, first.asked())
	}
	screen.paint(size, 3*time.Second)
	screen.paint(size, 4*time.Second)
	state.Wake()
	if session.conn != replacement {
		t.Fatal("reconnected again at the same pane size")
	}
	state.winChrome.fullscreenSession = session.ID
	state.SetWindowFullscreen(true)
	screen.paint(size, 5*time.Second)
	screen.paint(size, 6*time.Second)
	state.Wake()
	waitUntil(t, state, "fullscreen desktop", func() bool { return session.conn != replacement && session.desk != nil })
	if !session.desk.fullscreen || session.desk.asked.height != int(size.Height) {
		t.Fatalf("fullscreen redial returned fullscreen=%v, target=%+v", session.desk.fullscreen, session.desk.asked)
	}
	fullscreen := session.conn
	session.host.Address = "edited.example.com"
	size.Height += 100
	screen.paint(size, 7*time.Second)
	screen.paint(size, 8*time.Second)
	state.Wake()
	if session.conn != fullscreen {
		t.Fatal("a resize implicitly applied an edited host address")
	}
	screen.canvas.BeginFrame()
	state.followDesktop(&screen.canvas, session)
	screen.canvas.EndFrame()
	if _, scheduled := screen.canvas.NextFrame(); scheduled {
		t.Fatal("a blocked resize kept scheduling idle frames")
	}
	session.host.Address = host.Address
	screen.canvas.BeginFrame()
	state.followDesktop(&screen.canvas, session)
	screen.canvas.EndFrame()
	if _, scheduled := screen.canvas.NextFrame(); !scheduled {
		t.Fatal("restoring the host did not resume the pending resize")
	}
}

// A host that follows this display is asked for the pane's device pixels at the
// display's scale, and shows them pixel for pixel.
func TestRDPDesktopIsAskedForThePanesPixelsAndFollowsItOnceItSettles(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	host := Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, DesktopScale: desktopScaleDisplay}
	state, session, server, request, screen := followStateOf(t, 1.25, true, size, host)

	area := desktopLayout(size, false).area
	wantWidth, wantHeight := int(math.Floor(float64(area.Width)*1.25))&^1, int(math.Floor(float64(area.Height)*1.25))
	if request.Width != wantWidth || request.Height != wantHeight || request.Scale != 1.25 {
		t.Fatalf("the server was asked for %dx%d at %v, want the pane's %dx%d pixels at 1.25", request.Width, request.Height, request.Scale, wantWidth, wantHeight)
	}

	// The picture reaches the screen as the pane's own device pixels.
	screen.paint(size, 10*time.Millisecond)
	if len(pictureTiles(&screen.canvas)) == 0 {
		t.Fatal("the picture was not painted")
	}
	covered := 0
	for _, image := range pictureTiles(&screen.canvas) {
		if !image.DevicePixels {
			t.Fatalf("a tile of a picture the size of the pane is scaled: %+v", image.Bounds)
		}
		covered += image.Bitmap.Width * image.Bitmap.Height
	}
	if covered != wantWidth*wantHeight {
		t.Fatalf("%d of %d picture pixels are drawn", covered, wantWidth*wantHeight)
	}
	if got := server.asked(); len(got) != 0 {
		t.Fatalf("a pane that did not change asked the server for %v", got)
	}

	// A press at logical (100, 50) of the picture is the remote pixel (125, 62).
	origin, scale := session.desk.place(area)
	if math.Abs(float64(scale)-0.8) > 1e-6 {
		t.Fatalf("one picture pixel is %v logical pixels, want 0.8", scale)
	}
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerMove, X: origin.X + 100, Y: origin.Y + 50, Target: hitTerminalList.At(int(session.ID)), Viewport: size})
	waitUntil(t, state, "the pointer", func() bool { server.mu.Lock(); defer server.mu.Unlock(); return len(server.pointer) > 0 })
	if got := server.pointer[len(server.pointer)-1]; got != [2]int{125, 62} {
		t.Fatalf("the press reached the remote at %v, want 125,62", got)
	}

	// A window being dragged asks for nothing until it holds a size.
	shrunk := gfx.Size{Width: 1000, Height: 700}
	screen.paint(shrunk, 1000*time.Millisecond)
	screen.paint(gfx.Size{Width: 900, Height: 650}, 1100*time.Millisecond)
	screen.paint(gfx.Size{Width: 800, Height: 600}, 1200*time.Millisecond)
	if got := server.asked(); len(got) != 0 {
		t.Fatalf("a pane still being dragged asked for %v", got)
	}
	if delay, ok := screen.canvas.NextFrame(); !ok || delay <= 0 || delay > desktopResizeDelay {
		t.Fatalf("no frame is wanted to end the wait: %v %v", delay, ok)
	}
	screen.paint(gfx.Size{Width: 800, Height: 600}, 1200*time.Millisecond+desktopResizeDelay)
	settled := desktopLayout(gfx.Size{Width: 800, Height: 600}, false).area
	want := desktopTarget{width: int(math.Floor(float64(settled.Width)*1.25)) &^ 1, height: int(math.Floor(float64(settled.Height) * 1.25)), scale: 1.25}
	if got := server.asked(); len(got) != 1 || got[0] != want {
		t.Fatalf("the settled pane asked for %v, want exactly %v", got, want)
	}
	screen.paint(gfx.Size{Width: 800, Height: 600}, 3*time.Second)
	if got := server.asked(); len(got) != 1 {
		t.Fatalf("a settled pane asked again: %v", got)
	}

	// Moving to a display of another scale is a new desktop too.
	screen.canvas.SetPixelScale(2)
	screen.paint(gfx.Size{Width: 800, Height: 600}, 4*time.Second)
	screen.paint(gfx.Size{Width: 800, Height: 600}, 4*time.Second+desktopResizeDelay)
	if got := server.asked(); len(got) != 2 || got[1].scale != 2 || got[1].width != int(math.Floor(float64(settled.Width)*2))&^1 {
		t.Fatalf("a new display scale asked for %v", got)
	}
}

// A host at 100% asks the server for 100%, whatever this display's scale: its
// interface scale is the remote session's DPI, and a Retina display asking for
// 200% rearranged the taskbar and fonts of a shared Windows session (#1465).
// The desktop is the pane's logical size, drawn scaled up to it on a scaled
// display and pixel for pixel on one at 100%; another display scale asks the
// server for nothing.
func TestRDPDesktopAtOneHundredPercentIsScaledOnThisSide(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	state, session, server, request, screen := followState(t, 2, true, size)

	area := desktopLayout(size, false).area
	want := desktopTargetFor(area, 1)
	if request.Width != want.width || request.Height != want.height || request.Scale != 1 {
		t.Fatalf("the server was asked for %dx%d at %v, want the pane's logical %dx%d at 1", request.Width, request.Height, request.Scale, want.width, want.height)
	}
	screen.paint(size, 10*time.Millisecond)
	tiles := pictureTiles(&screen.canvas)
	if len(tiles) == 0 {
		t.Fatal("the picture was not painted")
	}
	for _, image := range tiles {
		if image.DevicePixels {
			t.Fatal("a picture at 100% on a 2x display was drawn as device pixels, a quarter of the pane")
		}
	}
	origin, scale := session.desk.place(area)
	if scale != 1 || origin.X != area.X || origin.Y != area.Y {
		t.Fatalf("the picture is placed at %v at %v logical pixels per pixel, want the pane's corner at 1", origin, scale)
	}
	if shown := float32(session.desk.width) * scale; shown > area.Width || area.Width-shown >= 2 {
		t.Fatalf("the picture is %v wide in a pane %v wide", shown, area.Width)
	}
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerMove, X: origin.X + 100, Y: origin.Y + 50, Target: hitTerminalList.At(int(session.ID)), Viewport: size})
	waitUntil(t, state, "the pointer", func() bool { server.mu.Lock(); defer server.mu.Unlock(); return len(server.pointer) > 0 })
	if got := server.pointer[len(server.pointer)-1]; got != [2]int{100, 50} {
		t.Fatalf("the press reached the remote at %v, want 100,50", got)
	}

	// Another display scale is not a new desktop.
	for _, displayScale := range []float32{1, 1.5} {
		screen.canvas.SetPixelScale(displayScale)
		screen.paint(size, time.Second)
		screen.paint(size, time.Second+desktopResizeDelay)
		if got := server.asked(); len(got) != 0 {
			t.Fatalf("a display at %v asked the server for %v", displayScale, got)
		}
	}
	// At 1x the picture's pixels are the display's, so it is not resampled.
	screen.canvas.SetPixelScale(1)
	screen.canvas.Reset()
	screen.paint(size, 2*time.Second)
	for _, image := range pictureTiles(&screen.canvas) {
		if !image.DevicePixels {
			t.Fatal("a picture at 100% on a 1x display is resampled")
		}
	}

	// A pane that settles at another size asks for its logical size at 100%.
	smaller := gfx.Size{Width: 900, Height: 700}
	screen.canvas.SetPixelScale(2)
	screen.paint(smaller, 3*time.Second)
	screen.paint(smaller, 3*time.Second+desktopResizeDelay)
	if got, want := server.asked(), desktopTargetFor(desktopLayout(smaller, false).area, 1); len(got) != 1 || got[0] != want {
		t.Fatalf("the settled pane asked for %v, want exactly %v", got, want)
	}
}

// The remote scale is chosen on an open session from the quality menu: it is
// saved with the host and asks to connect again, as the handshake fixes it.
func TestRemoteScaleChosenOnAnOpenSessionIsSavedAndReconnects(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	state, session, server, _, _ := followState(t, 2, true, size)
	state.setDesktopQuality(session, func(host *Host) { host.DesktopScale = desktopScaleDisplay })
	if state.modal != modalSessionLink {
		t.Fatalf("a new remote scale did not ask to connect again: modal %v", state.modal)
	}
	if index := state.hostIndex(session.HostID); index < 0 || state.hosts[index].DesktopScale != desktopScaleDisplay {
		t.Fatalf("the remote scale was not saved with the host: %+v", state.hosts)
	}
	if session.desk.remoteScale() != 1 || len(server.asked()) != 0 {
		t.Fatal("the open connection changed its scale before connecting again")
	}
}

func TestDesktopThatCannotFollowIsScaledAndNeverAsked(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	_, _, server, _, screen := followState(t, 1.25, false, size)
	screen.paint(size, 10*time.Millisecond)
	screen.paint(gfx.Size{Width: 900, Height: 700}, 20*time.Millisecond)
	screen.paint(gfx.Size{Width: 900, Height: 700}, time.Second)
	if got := server.asked(); len(got) != 0 {
		t.Fatalf("a server that cannot resize was asked for %v", got)
	}
	if len(pictureTiles(&screen.canvas)) == 0 {
		t.Fatal("the picture was not painted")
	}
	for _, image := range pictureTiles(&screen.canvas) {
		if image.DevicePixels {
			t.Fatal("a picture that has to be scaled was drawn as device pixels")
		}
	}
}

// A server that cannot resize its desktop keeps the picture it delivered when
// the pane shows it at 100%: one picture pixel on one device pixel, as its own
// screen would show it, and as a picture the size of the pane already is. Drawn
// on logical pixels instead, a desktop that fills the pane was magnified by the
// display scale, so its edges were off the pane and had to be panned to (issue
// #1400: a server desktop that "grew" at 100% on a Mac's 2x display).
func TestActualSizeKeepsAPictureThatCannotFollowOnDevicePixels(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	state, session, server, _, screen := followState(t, 2, false, size)
	screen.paint(size, 10*time.Millisecond)
	state.clickDesktop(state.paneIdentity(session, hitDesktopActual))
	if session.desk.fit {
		t.Fatal("the 100% control did not stop fitting the picture")
	}
	// A window paints each frame into a canvas the runtime has reset; these
	// paints share one, so the frame before the click has to go first.
	screen.canvas.Reset()
	screen.paint(size, 20*time.Millisecond)

	area, deviceScale := session.desk.area, screen.canvas.PixelScale()
	origin, scale := session.desk.place(area)
	if got := scale * deviceScale; math.Abs(float64(got-1)) > 1e-6 {
		t.Fatalf("one picture pixel covers %v device pixels at 100%%, want 1", got)
	}

	// The picture reaches the screen as the server's own pixels, not resampled.
	tiles := pictureTiles(&screen.canvas)
	if len(tiles) == 0 {
		t.Fatal("the picture was not drawn")
	}
	for _, image := range tiles {
		if !image.DevicePixels {
			t.Fatalf("a tile of a picture shown at 100%% is scaled: %+v", image.Bounds)
		}
	}

	// The pointer lands on the remote pixel under it: a point n logical pixels
	// into the picture is the remote pixel its n device pixels cover.
	pointer(state, gfx.PointerEvent{Kind: gfx.PointerMove, X: origin.X + 100, Y: origin.Y + 50, Target: hitTerminalList.At(int(session.ID)), Viewport: size})
	waitUntil(t, state, "the pointer", func() bool {
		server.mu.Lock()
		defer server.mu.Unlock()
		return len(server.pointer) > 0
	})
	want := [2]int{int(math.Round(100 * float64(deviceScale))), int(math.Round(50 * float64(deviceScale)))}
	if got := server.pointer[len(server.pointer)-1]; got != want {
		t.Fatalf("a point 100x50 logical pixels into the picture reached remote %v, want %v", got, want)
	}
}

// A host with a chosen resolution asks for exactly that size at 100% whatever
// the pane or the display is, is never asked to follow the pane afterwards even
// by a server that could, and shows the picture scaled to the pane.
func TestFixedResolutionIsAskedOnceAndScaledToThePane(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	host := Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, DesktopWidth: 1920, DesktopHeight: 1080, ReconnectOnResize: true}
	state, session, server, request, screen := followStateOf(t, 2, true, size, host)
	original := session.conn
	if request.Width != 1920 || request.Height != 1080 || request.Scale != 1 {
		t.Fatalf("the server was asked for %dx%d at %v, want 1920x1080 at 1", request.Width, request.Height, request.Scale)
	}
	screen.paint(size, 10*time.Millisecond)
	screen.paint(gfx.Size{Width: 900, Height: 700}, 20*time.Millisecond)
	screen.paint(gfx.Size{Width: 900, Height: 700}, time.Second)
	state.Wake()
	if session.conn != original {
		t.Fatal("a fixed resolution reconnected when the pane changed")
	}
	if got := server.asked(); len(got) != 0 {
		t.Fatalf("a fixed resolution was asked to follow the pane: %v", got)
	}
	if session.desk.oneToOne() {
		t.Fatal("a fixed picture is shown pixel for pixel instead of scaled to the pane")
	}
	if w, h := session.desk.width, session.desk.height; w != 1920 || h != 1080 {
		t.Fatalf("the picture is %dx%d", w, h)
	}
}

// A resolution chosen on an open RDP session is saved with its host and asks to
// connect again, since the size is fixed in the handshake; one that is not a
// size is refused and keeps the dialog open.
func TestResolutionChosenOnAnOpenSessionIsSavedAndReconnects(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	state, session, _, _, _ := followState(t, 2, true, size)
	state.openDesktopResolutionDialog(session)
	if state.modal != modalDesktopResolution {
		t.Fatalf("the dialog did not open: modal %v", state.modal)
	}
	state.desktopResolution.editor = text.Editor{}
	state.desktopResolution.editor.Insert("wide")
	state.clickDesktopResolutionDialog(hitDesktopResolutionSubmit)
	if state.modal != modalDesktopResolution || state.dialogError == "" {
		t.Fatal("a text that is not a size was accepted")
	}
	state.desktopResolution.editor = text.Editor{}
	state.desktopResolution.editor.Insert("1600 x 900")
	state.clickDesktopResolutionDialog(hitDesktopResolutionSubmit)
	if state.modal != modalSessionLink {
		t.Fatalf("a new resolution did not ask to connect again: modal %v", state.modal)
	}
	if index := state.hostIndex(session.HostID); index < 0 || state.hosts[index].DesktopWidth != 1600 || state.hosts[index].DesktopHeight != 900 {
		t.Fatalf("the resolution was not saved with the host: %+v", state.hosts)
	}
}

// The resolution menu of an RDP session lists the choices, and the quality menu
// leaves them out: a resolution is not a quality.
func TestResolutionMenuOffersTheChoices(t *testing.T) {
	size := gfx.Size{Width: 1400, Height: 900}
	host := Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP, DesktopWidth: 1920, DesktopHeight: 1080}
	_, session, _, _, screen := followStateOf(t, 1, true, size, host)
	m := screen.state.messages.Desktop
	session.desk.qualityMenu = true
	screen.canvas.Reset()
	screen.paint(size, 10*time.Millisecond)
	if texts := canvasTexts(&screen.canvas); hasText(texts, m.ResolutionAuto) || hasText(texts, "1280 × 720") {
		t.Errorf("the quality menu offers resolutions: %v", texts)
	}
	session.desk.qualityMenu, session.desk.resolutionMenu = false, true
	screen.canvas.Reset()
	screen.paint(size, 20*time.Millisecond)
	texts := canvasTexts(&screen.canvas)
	for _, want := range []string{m.ResolutionAuto, "1280 × 720", "1920 × 1080", m.ResolutionCustom} {
		if !hasText(texts, want) {
			t.Errorf("the resolution menu does not offer %q: %v", want, texts)
		}
	}
}
