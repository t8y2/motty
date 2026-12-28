package workbench

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"motty/internal/desktop"
	layoutcore "motty/internal/workspace"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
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
	eventCanvases[state] = &screen.canvas
	addStreamHost(state, host)
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width > 0 })
	return state, session, server, &asked, screen
}

func TestRDPFitsWhenTheSessionManagerLeavesLessThanTheMinimumHeight(t *testing.T) {
	size := gfx.Size{Width: 1024, Height: 500}
	state, session, server, _, screen := followState(t, 1, true, size)
	defer server.Close()
	state.setPanelEdge(sidePanelHosts, components.DockBottom)
	screen.paint(size, 0)
	view := session.desk
	before := view.area

	state.Click(hitHostsPanel)
	screen.paint(size, time.Second)
	screen.paint(size, time.Second+desktopResizeDelay)
	// RDP clamps the requested height to its display channel's minimum.
	if got := server.asked(); len(got) != 1 || got[0].height >= 200 {
		t.Fatalf("expected a short pane to request a resize, got %v", got)
	}
	if err := server.Resize(1024, 200, 1); err != nil {
		t.Fatal(err)
	}
	screen.canvas.Reset()
	screen.paint(size, 2*time.Second)
	tiles := pictureTiles(&screen.canvas)
	if len(tiles) == 0 {
		t.Fatal("missing desktop picture")
	}
	for _, tile := range tiles {
		if tile.Bounds.Bottom() > view.area.Bottom() {
			t.Errorf("desktop tile %v extends below %v", tile.Bounds, view.area)
			break
		}
	}
	if _, y := view.remote(view.area, view.area.Width/2, view.area.Bottom()-0.5); y != view.height-1 {
		t.Errorf("bottom of the picture maps to row %d, want %d", y, view.height-1)
	}

	state.Click(hitHostsPanel)
	screen.paint(size, 3*time.Second)
	screen.paint(size, 3*time.Second+desktopResizeDelay)
	screen.paint(size, 4*time.Second)
	if view.area != before || view.height != int(before.Height) || !view.oneToOne() {
		t.Fatalf("closing the session manager did not restore the native desktop: %v, height %d", view.area, view.height)
	}
}

// Reconnecting the same pane must not make a second login once the desktop
// appears. A server can refuse a TOTP that the first login has just used.
func TestRDPReconnectKeepsThePaneSize(t *testing.T) {
	for _, action := range []string{"ended", "live", "edited bars", "retry", "retry bottom rail", "retry in a split"} {
		t.Run(action, func(t *testing.T) {
			state, _ := otpState(t)
			state.options.WallNow = func() time.Time { return time.Unix(29, 0) }
			state.options.Invalidate = func() {}
			state.connectionReconnect = reconnectOff
			answers := make(chan string, 3)
			retry := action == "retry" || action == "retry bottom rail" || action == "retry in a split"
			failFirst := retry
			state.dialDesktop = func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
				if failFirst {
					failFirst = false
					return nil, errors.New("desktop unavailable")
				}
				answer, err := request.Ask()
				if err != nil {
					return nil, err
				}
				answers <- answer
				return newFollowingDesktop(request.Width, request.Height, true), nil
			}
			screen := newFrames(state, 1)
			size := gfx.Size{Width: 1400, Height: 900}
			screen.paint(size, 0)
			eventCanvases[state] = &screen.canvas
			host := addStreamHost(state, Host{
				Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP,
				ReconnectOnResize: true, AppendTOTP: true,
			})
			vault := state.secrets.vault
			if err := vault.Prepare(); err != nil {
				t.Fatal(err)
			}
			if err := vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "sample"); err != nil {
				t.Fatal(err)
			}
			if err := vault.Set(hostSecretName(host.CatalogID, hostOTPPart), testOTPSeed); err != nil {
				t.Fatal(err)
			}
			openHost(state)
			session, _ := state.sessionByIDPointer(state.activeSessionID)
			connected := func() bool { return session.desk != nil && !session.desk.ended }
			if retry {
				waitUntil(t, state, "failed dial", func() bool { return session.failed() })
				switch action {
				case "retry bottom rail":
					state.ensureToolbarDock()
					for i := range state.toolbars.dock {
						if entry := &state.toolbars.dock[i]; entry.Group == toolbarTerminal {
							entry.Zone = toolbarDockBottom
						}
					}
				case "retry in a split":
					id := session.ID
					openHostInSplit(t, state, 2, layoutcore.Horizontal)
					state.ActivatePane(id)
					session, _ = state.sessionByIDPointer(id)
				}
			} else {
				waitUntil(t, state, "initial desktop", connected)
				if len(answers) != 1 {
					t.Fatal("expected one initial login")
				}
				<-answers
			}
			screen.paint(size, time.Second)
			if action == "edited bars" {
				// Editing the saved host leaves the current view unchanged.
				state.noteSidebarState().open = true
				updated := session.host
				updated.Chromeless = true
				state.replaceHost(state.hostIndex(session.HostID), session.host, updated)
			}

			// Let the code roll over before the user asks to reconnect.
			state.options.WallNow = func() time.Time { return time.Unix(59, 0) }
			switch {
			case retry:
				state.Click(state.paneIdentity(session, hitConnRetry))
			case action == "ended":
				session.desk.session.Close()
				waitUntil(t, state, "disconnected desktop", func() bool { return session.desk.ended })
				state.Click(state.paneIdentity(session, hitDesktopReconnect))
			default:
				state.askSessionLink(session, false)
				state.Click(hitSessionLinkConfirm)
			}
			waitUntil(t, state, "reconnected desktop", connected)
			if len(answers) != 1 || <-answers != "sample"+testOTPCode {
				t.Fatal("reconnect did not send one fresh password and code")
			}
			conn := session.conn
			screen.paint(size, 2*time.Second)
			want := desktopTargetFor(session.desk.area, session.desk.remoteScale())
			if got := session.desk.asked; got != want {
				t.Errorf("reconnect requested %+v, want the displayed pane %+v", got, want)
			}
			screen.paint(size, 2*time.Second+desktopResizeDelay)
			state.Wake()
			if session.conn != conn {
				t.Fatal("an unchanged pane triggered another login")
			}
			size.Width += 80
			screen.paint(size, 3*time.Second)
			screen.paint(size, 3*time.Second+desktopResizeDelay)
			state.Wake()
			if session.conn == conn {
				t.Fatal("a real resize did not reconnect")
			}
			waitUntil(t, state, "resized desktop", connected)
		})
	}
}
