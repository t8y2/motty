package workbench

import (
	"io"
	"strconv"
	"unicode"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/x11"
	"motty/internal/x11fwd"
)

// x11Windows is one workbench's built-in X11 display server: forwarded X11
// sessions connect to it instead of an X server installed on the computer, and
// each mapped top-level X window is shown in its own Motty content window.
type x11Windows struct {
	owner  *State
	server *x11.Server
	open   map[uint32]*x11WindowView
}

type x11WindowView struct {
	display *x11Windows
	id      uint32
	server  *x11.Server
	window  *app.ContentWindow
	surface gfx.Surface
	present *x11.PresentBuffer
	hit     gfx.ID

	width, height int // X window size in pixels
	windowW       int // last size the presenter window was asked for
	windowH       int
	area          gfx.Rect
	buttons       uint8
	wheel         gfx.Point
	pointerPos    gfx.Point
	input         app.TextInput
	title         string
	maximized     bool
	// undecorated is true when the X client draws its own title bar and asked
	// for no window frame (_MOTIF_WM_HINTS); the content window then opens
	// frameless so only the client's own chrome shows.
	undecorated      bool
	sentClip         string
	deletePending    bool
	forceClosePrompt bool
	allowClose       func()
	forceCloseBar    gfx.Rect
	forceCloseRect   gfx.Rect
	keepWaitingRect  gfx.Rect
	closed           bool
}

var (
	x11WindowHits     = tree.Feature("x11-window")
	x11ForceCloseHits = tree.Feature("x11-force-close")
	x11KeepWaitHits   = tree.Feature("x11-keep-waiting")
)

// x11Builtin returns the workbench's built-in X11 display server, creating it
// lazily. It satisfies x11fwd.Builtin.
func (state *State) x11Builtin() x11fwd.Builtin {
	state.x11Mu.Lock()
	defer state.x11Mu.Unlock()
	if state.x11 == nil {
		display := &x11Windows{owner: state, open: make(map[uint32]*x11WindowView)}
		display.server = x11.NewServer(x11.Options{Notify: display.notify})
		state.x11 = display
	}
	return state.x11
}

// currentX11 returns the built-in server once it exists, without creating it.
// A client connecting over TCP may have created it on another goroutine, so
// every read takes the same lock x11Builtin does.
func (state *State) currentX11() *x11Windows {
	state.x11Mu.Lock()
	defer state.x11Mu.Unlock()
	return state.x11
}

func (d *x11Windows) Display() x11fwd.Display { return x11fwd.Display{Number: 0, Screen: 0} }

// Owns reports whether display names this server's own TCP listener.
func (d *x11Windows) Owns(display x11fwd.Display) bool {
	return d.owner.x11RemoteOwnsDisplay(display)
}

// closeAll closes every X11 window and stops the display server. It runs on
// the window thread when the workbench closes.
func (d *x11Windows) closeAll() {
	for id, view := range d.open {
		delete(d.open, id)
		if !view.closed {
			view.closed = true
			if view.window != nil {
				view.window.Close()
			}
		}
	}
	d.server.Close()
}

func (d *x11Windows) invalidate() {
	for _, view := range d.open {
		if view.window != nil {
			view.window.Invalidate()
		}
	}
}

func (d *x11Windows) Serve(setup []byte, conn io.ReadWriteCloser) {
	_ = d.server.Serve(setup, conn)
}

// notify runs on the X server's notification goroutine; window work is posted
// to the workbench's window thread.
func (d *x11Windows) notify(event x11.Event) {
	state := d.owner
	post := state.options.Post
	if post == nil {
		post = func(fn func()) { fn() }
	}
	post(func() { d.handle(event) })
}

func (d *x11Windows) handle(event x11.Event) {
	state := d.owner
	if state.closed {
		return
	}
	switch event.Kind {
	case x11.EventMapped:
		view := d.open[event.Window]
		if view != nil && !view.closed {
			if view.window != nil {
				view.window.Show()
				view.window.Invalidate()
			}
			return
		}
		info, ok := d.server.WindowInfo(event.Window)
		if !ok || !info.Mapped {
			return
		}
		if state.options.OpenContentWindow == nil {
			return
		}
		view = &x11WindowView{
			display: d, id: event.Window, server: d.server,
			width: info.Width, height: info.Height, windowW: info.Width, windowH: info.Height,
			title:       info.Title,
			maximized:   info.Maximized,
			undecorated: info.Undecorated,
			hit:         tree.ID(x11WindowHits, strconv.FormatUint(uint64(event.Window), 10)),
		}
		view.input = app.TextInput{
			KeyReleases: true, DisableIME: true,
			OnEvent: func(e app.TextEvent) (app.TextState, error) {
				if !view.closed && (e.Kind == app.TextInsert || e.Kind == app.TextPaste) && e.Text != "" {
					view.server.SendText(view.id, e.Text)
				}
				return app.TextState{}, nil
			},
		}
		window, err := state.options.OpenContentWindow(view.config(), nil)
		if err != nil {
			return
		}
		view.window = window
		d.open[event.Window] = view
		window.Show()
		d.owner.invalidateContentWindows()
	case x11.EventUpdated:
		if view := d.open[event.Window]; view != nil && !view.closed {
			info, ok := d.server.WindowInfo(event.Window)
			if ok {
				view.refreshInfo(info)
			}
			if view.window != nil {
				view.window.Invalidate()
			}
		}
	case x11.EventUnmapped, x11.EventDestroyed:
		if view := d.open[event.Window]; view != nil && !view.closed {
			view.closeFromServer()
		}
	case x11.EventMoveResize:
		// The X client asked its window manager to drag the window, as a
		// toolkit with client-side decorations does from its own title bar or
		// resize border. The platform owns the drag until the button is up.
		view := d.open[event.Window]
		if view == nil || view.closed || view.window == nil {
			return
		}
		if event.Direction == x11.MoveResizeMove {
			_ = view.window.BeginMove()
		} else if event.Direction < x11.MoveResizeMove {
			_ = view.window.BeginResize(app.EdgeTopLeft + app.WindowEdge(event.Direction))
		}
	case x11.EventClipboard:
		// The server fetched text an X client put on the clipboard; take it
		// for the local clipboard.
		if text, ok := d.server.RemoteClipboard(); ok && text != "" && state.options.SetClipboardText != nil {
			if err := state.options.SetClipboardText(text); err == nil {
				for _, view := range d.open {
					if !view.closed {
						view.sentClip = text
					}
				}
			}
		}
	}
}

func (view *x11WindowView) titleText() string {
	if view.title != "" {
		return view.title
	}
	return "X11"
}

func (view *x11WindowView) refreshInfo(info x11.WindowInfo) {
	if info.Title != view.title {
		view.title = info.Title
		if view.window != nil {
			_ = view.window.SetTitle(view.titleText())
		}
	}
	if info.Width != view.width || info.Height != view.height {
		view.width, view.height = info.Width, info.Height
		if view.window != nil && info.Width > 0 && info.Height > 0 && (info.Width != view.windowW || info.Height != view.windowH) {
			view.windowW, view.windowH = info.Width, info.Height
			_ = view.window.SetSize(info.Width, info.Height)
		}
	}
}

func (view *x11WindowView) config() app.Config {
	owner := view.display.owner
	width, height := max(view.width, 120), max(view.height, 80)
	mode := app.WindowTitled
	borderColor := func() app.Color {
		return app.Color{Red: 0, Green: 0, Blue: 0, Alpha: 1}
	}
	if view.undecorated {
		// The client draws its own title bar; a frame around it would be a
		// second one. A transparent border color draws no border on macOS.
		mode = app.WindowFrameless
		borderColor = func() app.Color { return app.Color{} }
	}
	return app.Config{
		Title:             view.titleText(),
		Icon:              owner.WindowIcon(),
		Width:             width,
		Height:            height,
		MinWidth:          80,
		MinHeight:         60,
		Tree:              &tree,
		Maximized:         view.maximized,
		WindowMode:        mode,
		ClearColor:        app.Color{Red: 0, Green: 0, Blue: 0, Alpha: 1},
		WindowBorderColor: borderColor,
		Paint:             view.paint,
		OnPointer:         view.onPointer,
		OnKey:             view.key,
		OnScroll:          view.scroll,
		TextInput:         view.textInput,
		OnCloseRequest: func(allow func()) {
			if view.closeRequested(allow) {
				allow()
			}
		},
		OnResize: func(size gfx.Size) {
			w, h := int(size.Width), int(size.Height)
			if view.closed || w <= 0 || h <= 0 || (w == view.width && h == view.height) {
				return
			}
			view.width, view.height = w, h
			view.windowW, view.windowH = w, h
			view.server.ResizeWindow(view.id, w, h)
		},
		OnClosed: func() { view.closedByWindow() },
		OnFocusLost: func() gfx.EventResult {
			view.server.SendFocus(0)
			if view.buttons != 0 {
				view.buttons = 0
				x, y := view.toX(view.pointerPos.X, view.pointerPos.Y)
				view.server.SendPointer(view.id, x, y, 0)
			}
			return gfx.EventResult{}
		},
	}
}

func (view *x11WindowView) textInput(app.TextInputContext) *app.TextInput {
	if view.closed {
		return nil
	}
	view.input.Bounds = gfx.Rect{X: view.pointerPos.X, Y: view.pointerPos.Y, Width: 2, Height: 18}
	view.input.FontSize = 14
	view.input.Color = view.display.owner.pal.text
	return &view.input
}

func (view *x11WindowView) paint(canvas *gfx.Canvas, size gfx.Size) {
	if view.closed {
		return
	}
	view.present, _ = view.server.PresentWindow(view.id, &view.surface, view.present)
	sw, sh := view.surface.Size()
	if sw > 0 && sh > 0 {
		view.width, view.height = sw, sh
		area := fitPicture(sw, sh, size)
		view.area = area
		view.surface.Draw(canvas, area)
		canvas.HitWithOptions(view.hit, area, view.titleText(), gfx.HitOptions{
			Role: gfx.RoleTerminal, Autofocus: true, Cursor: gfx.PointerCursorDefault,
		})
		view.paintForceCloseBar(canvas, size)
		return
	}
	canvas.Fill(gfx.Rect{Width: size.Width, Height: size.Height}, gfx.Color{Red: 0, Green: 0, Blue: 0, Alpha: 1})
	canvas.HitWithOptions(view.hit, gfx.Rect{Width: size.Width, Height: size.Height}, "X11", gfx.HitOptions{
		Role: gfx.RoleTerminal, Autofocus: true,
	})
	view.paintForceCloseBar(canvas, size)
}

func (view *x11WindowView) paintForceCloseBar(canvas *gfx.Canvas, size gfx.Size) {
	if !view.forceClosePrompt || size.Width <= 0 || size.Height <= 0 {
		view.forceCloseBar = gfx.Rect{}
		view.forceCloseRect = gfx.Rect{}
		view.keepWaitingRect = gfx.Rect{}
		return
	}
	owner := view.display.owner
	pal := owner.pal
	m := owner.messages
	barH := min(float32(36), size.Height)
	bar := gfx.Rect{X: 0, Y: 0, Width: size.Width, Height: barH}
	view.forceCloseBar = bar
	canvas.Fill(bar, pal.surface)
	canvas.Fill(gfx.Rect{X: 0, Y: max(barH-1, 0), Width: size.Width, Height: 1}, pal.line)

	const (
		padX     float32 = 10
		gap      float32 = 8
		btnPadX  float32 = 10
		btnH     float32 = 24
		fontSize float32 = 12
	)
	btnY := (barH - btnH) / 2
	forceLabel := m.X11ForceCloseAction
	waitLabel := m.X11ForceCloseWait
	forceW := canvas.TextWidthWeight(forceLabel, fontSize, gfx.WeightMedium) + btnPadX*2
	waitW := canvas.TextWidthWeight(waitLabel, fontSize, gfx.WeightRegular) + btnPadX*2

	forceX := max(size.Width-padX-forceW, padX)
	waitX := max(forceX-gap-waitW, padX)
	forceRect := gfx.Rect{X: forceX, Y: btnY, Width: forceW, Height: btnH}
	waitRect := gfx.Rect{X: waitX, Y: btnY, Width: waitW, Height: btnH}
	view.forceCloseRect = forceRect
	view.keepWaitingRect = waitRect

	if textW := max(waitX-padX-gap, 0); textW > 20 {
		canvas.Label(m.X11ForceClosePrompt, gfx.Rect{X: padX, Y: 0, Width: textW, Height: barH},
			gfx.TextStyle{Size: fontSize, Color: pal.text})
	}
	canvas.RoundedBorder(waitRect, radius.control, 1, pal.line, pal.surfaceSoft)
	canvas.LabelCenter(waitLabel, waitRect, gfx.TextStyle{Size: fontSize, Color: pal.text})
	canvas.HitWithOptions(tree.ID(x11KeepWaitHits, strconv.FormatUint(uint64(view.id), 10)), waitRect, waitLabel, gfx.HitOptions{
		Role: gfx.RoleButton, Cursor: gfx.PointerCursorHand,
	})

	canvas.RoundedBorder(forceRect, radius.control, 0, gfx.Color{}, pal.danger)
	canvas.LabelCenter(forceLabel, forceRect, gfx.TextStyle{Size: fontSize, Weight: gfx.WeightMedium, Color: gfx.Color{Red: 1, Green: 1, Blue: 1, Alpha: 1}})
	canvas.HitWithOptions(tree.ID(x11ForceCloseHits, strconv.FormatUint(uint64(view.id), 10)), forceRect, forceLabel, gfx.HitOptions{
		Role: gfx.RoleButton, Cursor: gfx.PointerCursorHand,
	})
}

func fitPicture(width, height int, size gfx.Size) gfx.Rect {
	if width <= 0 || height <= 0 {
		return gfx.Rect{}
	}
	scale := min(float32(1), size.Width/float32(width), size.Height/float32(height))
	w, h := float32(width)*scale, float32(height)*scale
	return gfx.Rect{
		X: (size.Width - w) / 2, Y: (size.Height - h) / 2, Width: w, Height: h,
	}
}

func (view *x11WindowView) toX(x, y float32) (int, int) {
	if view.width <= 0 || view.height <= 0 || view.area.Width <= 0 || view.area.Height <= 0 {
		return 0, 0
	}
	rx := int((x - view.area.X) / view.area.Width * float32(view.width))
	ry := int((y - view.area.Y) / view.area.Height * float32(view.height))
	return min(max(rx, 0), view.width-1), min(max(ry, 0), view.height-1)
}

func (view *x11WindowView) onPointer(event gfx.PointerEvent) gfx.EventResult {
	if view.closed {
		return gfx.EventResult{Handled: true}
	}
	if view.forceClosePrompt && pointInRect(event.X, event.Y, view.forceCloseBar) {
		if event.Kind == gfx.PointerDown && event.Button == gfx.PointerButtonPrimary {
			switch {
			case pointInRect(event.X, event.Y, view.forceCloseRect):
				view.forceClose()
			case pointInRect(event.X, event.Y, view.keepWaitingRect):
				view.forceClosePrompt = false
				if view.window != nil {
					view.window.Invalidate()
				}
			}
		}
		return gfx.EventResult{Handled: true}
	}
	var bit uint8
	switch event.Button {
	case gfx.PointerButtonPrimary:
		bit = 1
	case gfx.PointerButtonMiddle:
		bit = 2
	case gfx.PointerButtonSecondary:
		bit = 4
	case gfx.PointerButtonBack:
		bit = 8
	case gfx.PointerButtonForward:
		bit = 16
	}
	if event.Kind == gfx.PointerDown {
		view.server.SendFocus(view.id)
	}
	switch event.Kind {
	case gfx.PointerDown:
		view.buttons |= bit
		view.syncClipboard()
	case gfx.PointerUp:
		view.buttons &^= bit
	}
	view.pointerPos = gfx.Point{X: event.X, Y: event.Y}
	if event.Kind == gfx.PointerExit {
		view.server.SendPointerLeave(view.id)
		return gfx.EventResult{Handled: true}
	}
	x, y := view.toX(event.X, event.Y)
	view.server.SendPointer(view.id, x, y, view.buttons)
	return gfx.EventResult{Handled: true}
}

func (view *x11WindowView) scroll(event gfx.ScrollEvent) gfx.EventResult {
	if view.closed {
		return gfx.EventResult{Handled: true}
	}
	view.wheel.X += event.StepXIn(desktopWheelStep, view.area.Width)
	view.wheel.Y += event.StepYIn(desktopWheelStep, view.area.Height)
	notches := func(accumulated *float32) int {
		whole := int(*accumulated / desktopWheelStep)
		*accumulated -= float32(whole) * desktopWheelStep
		return whole
	}
	wx, wy := notches(&view.wheel.X), notches(&view.wheel.Y)
	if wx != 0 || wy != 0 {
		x, y := view.toX(event.X, event.Y)
		view.server.SendWheel(view.id, x, y, wx, wy, view.buttons)
	}
	return gfx.EventResult{Handled: true}
}

func x11NamedKeysym(key gfx.Key) uint32 {
	if key >= gfx.KeyF1 && key <= gfx.KeyF12 {
		return 0xffbe + uint32(key-gfx.KeyF1)
	}
	switch key {
	case gfx.KeyShiftLeft, gfx.KeyShiftRight:
		if key == gfx.KeyShiftLeft {
			return 0xffe1
		}
		return 0xffe2
	case gfx.KeyControlLeft, gfx.KeyControlRight:
		if key == gfx.KeyControlLeft {
			return 0xffe3
		}
		return 0xffe4
	case gfx.KeyAltLeft, gfx.KeyAltRight:
		if key == gfx.KeyAltLeft {
			return 0xffe9
		}
		return 0xffea
	case gfx.KeyMetaLeft, gfx.KeyMetaRight:
		if key == gfx.KeyMetaLeft {
			return 0xffeb
		}
		return 0xffec
	case gfx.KeySpace:
		return 0x20
	case gfx.KeyEnter:
		return 0xff0d
	case gfx.KeyTab:
		return 0xff09
	case gfx.KeyBackspace:
		return 0xff08
	case gfx.KeyEscape:
		return 0xff1b
	case gfx.KeyDelete:
		return 0xffff
	case gfx.KeyInsert:
		return 0xff63
	case gfx.KeyHome:
		return 0xff50
	case gfx.KeyEnd:
		return 0xff57
	case gfx.KeyPageUp:
		return 0xff55
	case gfx.KeyPageDown:
		return 0xff56
	case gfx.KeyLeft:
		return 0xff51
	case gfx.KeyRight:
		return 0xff53
	case gfx.KeyUp:
		return 0xff52
	case gfx.KeyDown:
		return 0xff54
	case gfx.KeyCapsLock:
		return 0xffe5
	}
	return 0
}

func x11Keysym(event gfx.KeyEvent) uint32 {
	if sym := x11NamedKeysym(event.Key); sym != 0 {
		return sym
	}
	text := event.Text
	if text == "" {
		return 0
	}
	r, _ := firstRune(text)
	if r == 0 || r == unicode.ReplacementChar {
		return 0
	}
	// event.Text is the character without modifiers; the server's keymap
	// decides shift from the held modifier keys.
	r = unicode.ToLower(r)
	if r < 0x20 || r == 0x7f || r > 0x10ffff {
		return 0
	}
	if r < 0x100 {
		return uint32(r)
	}
	return 0x01000000 + uint32(r)
}

func firstRune(text string) (rune, int) {
	for _, r := range text {
		return r, len(string(r))
	}
	return 0, 0
}

func (view *x11WindowView) key(event gfx.KeyEvent) gfx.EventResult {
	if view.closed {
		return gfx.EventResult{Handled: true}
	}
	if !event.Release {
		view.server.SendFocus(view.id)
		view.syncClipboard()
	}
	keysym := x11Keysym(event)
	if keysym == 0 {
		return gfx.EventResult{Handled: true}
	}
	view.server.SendKey(view.id, keysym, !event.Release, event.Repeat)
	return gfx.EventResult{Handled: true}
}

func (view *x11WindowView) syncClipboard() {
	owner := view.display.owner
	if owner.options.ClipboardText == nil {
		return
	}
	text, err := owner.options.ClipboardText()
	if err != nil || text == "" || text == view.sentClip {
		return
	}
	view.sentClip = text
	view.server.SetClipboard(text)
}

func (view *x11WindowView) closeRequested(allow func()) bool {
	if view.closed {
		return true
	}
	if view.deletePending {
		view.allowClose = allow
		view.forceClosePrompt = true
		if view.window != nil {
			view.window.Invalidate()
		}
		return false
	}
	if view.server.CloseWindow(view.id) {
		view.deletePending = true
		view.allowClose = allow
		return false
	}
	view.closed = true
	delete(view.display.open, view.id)
	return true
}

func (view *x11WindowView) forceClose() {
	if view.closed {
		return
	}
	allow := view.allowClose
	view.allowClose = nil
	view.deletePending = false
	view.forceClosePrompt = false
	view.closed = true
	delete(view.display.open, view.id)
	view.server.DestroyWindow(view.id)
	if allow != nil {
		allow()
	}
}

func (view *x11WindowView) closeFromServer() {
	if view.closed {
		return
	}
	view.closed = true
	view.deletePending = false
	view.forceClosePrompt = false
	view.allowClose = nil
	delete(view.display.open, view.id)
	if view.window != nil {
		view.window.Close()
	}
}

func (view *x11WindowView) closedByWindow() {
	if view.closed {
		return
	}
	view.closed = true
	if view.display.open[view.id] == view {
		delete(view.display.open, view.id)
	}
	view.server.CloseWindow(view.id)
}
