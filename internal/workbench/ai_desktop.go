package workbench

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/jpeg"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/draw"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/desktop"
)

// The assistant works a remote desktop the way a person at the pane would: it
// looks at the picture and sends the pointer and keys the pane sends. It works
// only a desktop on show, so the user sees every step, and any press of the
// user's own on the picture takes the desktop back at once.

// desktopAI is the assistant's turn at a desktop, kept on the view while the
// steps run. It belongs to the window thread; the steps run on the tool call's
// goroutine and reach it through the run.
type desktopAI struct {
	run *desktopAIRun
	// inApp is set for the in-app assistant, whose request the banner's Stop
	// also ends; a call from the MCP server only gives the desktop back.
	inApp bool
	// at is where the assistant's pointer is on the remote picture, valid once
	// a step has placed it.
	at    [2]int
	moved bool
}

// desktopAIRun is the state the steps and the window share.
type desktopAIRun struct {
	remote        desktop.Session
	width, height int
	stop          chan struct{}
	once          sync.Once
	mu            sync.Mutex
	reason        string
}

// halt ends the steps for reason; the first reason given is kept.
func (run *desktopAIRun) halt(reason string) {
	run.once.Do(func() {
		run.mu.Lock()
		run.reason = reason
		run.mu.Unlock()
		close(run.stop)
	})
}

func (run *desktopAIRun) haltReason() string {
	run.mu.Lock()
	defer run.mu.Unlock()
	return run.reason
}

// Why the assistant's steps stop before the last.
const (
	desktopTookOver     = "the user took over the desktop; ask them how to go on before acting again"
	desktopUserStopped  = "the user stopped the assistant at the desktop"
	desktopOutOfSight   = "the desktop tab is no longer on screen; ask the user to show it"
	desktopDisconnected = "the remote desktop disconnected"
	desktopResized      = "the remote screen changed size; take a new desktop_screenshot before acting"
	desktopCancelled    = "the request was stopped"
)

// Pacing of the steps: a pause between steps lets the remote take each one in
// before the next, the way a person's hand would; a click's press and release
// and the clicks of a double click sit well inside every system's double-click
// time; a drag moves in a few stretches, so the remote sees it move.
const (
	desktopStepPause  = 40 * time.Millisecond
	desktopPressHold  = 30 * time.Millisecond
	desktopClickGap   = 70 * time.Millisecond
	desktopDragSteps  = 12
	desktopDragPause  = 15 * time.Millisecond
	desktopWheelPause = 12 * time.Millisecond
	// A long type action is sent in chunks with a pause between them: a single
	// 129-character burst came out garbled on Windows Server 2022 RDP, while
	// the same text in 32-character chunks with 300 ms gaps arrived intact
	// (PR #3140 review, issue #2582).
	// shortcut: the chunk size and gap are tuned to that retest; recheck if
	// longer text or a slower RDP link still loses characters.
	desktopTypeChunk = 32
	desktopTypePause = 300 * time.Millisecond
)

// Screenshot sizes and JPEG qualities, by detail. The standard picture reads a
// screen's layout and ordinary text; high is for dense text and keeps a small
// region at the remote's own pixels.
const (
	desktopStandardEdge    = 1280
	desktopHighEdge        = 1920
	desktopStandardQuality = 80
	desktopHighQuality     = 90
)

// aiDesktop resolves the remote desktop a desktop tool addresses. It runs on
// the window thread.
func (b *aiBackend) aiDesktop(handle string) (*Session, *desktopView, error) {
	session, err := b.session(handle)
	if err != nil {
		return nil, nil, err
	}
	view := session.desk
	if desktopProtocol(session) == "" {
		return nil, nil, errors.New("session " + sessionHandle(session.ID) + " is a terminal, not a remote desktop: use the terminal tools")
	}
	if view == nil || view.ended {
		return nil, nil, errors.New("the remote desktop is not connected")
	}
	if !b.state.desktopVisible(session) {
		return nil, nil, errors.New(desktopOutOfSight)
	}
	if width, height := view.session.Size(); width <= 0 || height <= 0 {
		return nil, nil, errors.New("the remote desktop has not shown a picture yet; try again shortly")
	}
	return session, view, nil
}

func (b *aiBackend) DesktopScreenshot(ctx context.Context, args tools.DesktopScreenshotArgs) (gate.DesktopCapture, error) {
	remote, err := aiCall(b.state, ctx, func() (desktop.Session, error) {
		_, view, err := b.aiDesktop(args.Session)
		if err != nil {
			return nil, err
		}
		return view.session, nil
	})
	if err != nil {
		return gate.DesktopCapture{}, err
	}
	return captureDesktop(remote, args.Region, args.Detail)
}

func (b *aiBackend) DesktopAct(ctx context.Context, args tools.DesktopActArgs) (gate.DesktopActResult, error) {
	type started struct {
		run *desktopAIRun
		id  uint32
	}
	begun, err := aiCall(b.state, ctx, func() (started, error) {
		session, view, err := b.aiDesktop(args.Session)
		if err != nil {
			return started{}, err
		}
		if view.readOnly {
			return started{}, errors.New("the remote desktop is read-only and does not accept input")
		}
		if view.ai != nil {
			return started{}, errors.New("another assistant is working this desktop; wait for it to finish")
		}
		width, height := view.session.Size()
		run := &desktopAIRun{remote: view.session, width: width, height: height, stop: make(chan struct{})}
		view.ai = &desktopAI{run: run, inApp: b.scoped}
		// A key the user holds would mix with the assistant's.
		view.releaseInput()
		return started{run, session.ID}, nil
	})
	if err != nil {
		return gate.DesktopActResult{}, err
	}
	run := begun.run
	defer b.state.aiPost(func(state *State) {
		if session, ok := state.sessionByIDPointer(begun.id); ok && session.desk != nil && session.desk.ai != nil && session.desk.ai.run == run {
			session.desk.ai = nil
		}
	})
	place := func(x, y int) {
		b.state.aiPost(func(state *State) {
			if session, ok := state.sessionByIDPointer(begun.id); ok && session.desk != nil && session.desk.ai != nil && session.desk.ai.run == run {
				session.desk.ai.at, session.desk.ai.moved = [2]int{x, y}, true
			}
		})
	}
	result := gate.DesktopActResult{}
	result.Completed, result.Stopped = run.perform(ctx, args.Actions, place)
	if !args.Screenshot || result.Stopped != "" && result.Stopped != desktopResized {
		return result, nil
	}
	if !run.sleep(ctx, time.Duration(args.SettleMS)*time.Millisecond) {
		result.Stopped = run.stopReason(ctx)
		return result, nil
	}
	if capture, err := captureDesktop(run.remote, tools.FullDesktop(), args.Detail); err == nil {
		result.Capture = &capture
	}
	return result, nil
}

// stopReason is why the steps stopped: what the window said, or the request
// ending.
func (run *desktopAIRun) stopReason(ctx context.Context) string {
	if reason := run.haltReason(); reason != "" {
		return reason
	}
	if ctx.Err() != nil {
		return desktopCancelled
	}
	return ""
}

// sleep waits d, and reports false when the steps were stopped first.
func (run *desktopAIRun) sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		select {
		case <-run.stop:
			return false
		case <-ctx.Done():
			return false
		default:
			return true
		}
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return true
	case <-run.stop:
		return false
	case <-ctx.Done():
		return false
	}
}

// point turns thousandths of the screen into a pixel of it.
func (run *desktopAIRun) point(x, y int) (int, int) {
	return (x*(run.width-1) + tools.DesktopScale/2) / tools.DesktopScale, (y*(run.height-1) + tools.DesktopScale/2) / tools.DesktopScale
}

// perform runs the steps in order and returns how many it finished and, when
// it stopped early, why. Whatever a step held down is let go of on the way out,
// however it ends: a key or button left down would stay down on the remote.
func (run *desktopAIRun) perform(ctx context.Context, actions []tools.DesktopAction, place func(x, y int)) (int, string) {
	input := desktopAIInput{remote: run.remote}
	defer input.releaseAll()
	for index, action := range actions {
		if index > 0 && !run.sleep(ctx, desktopStepPause) {
			return index, run.stopReason(ctx)
		}
		if !run.sleep(ctx, 0) {
			return index, run.stopReason(ctx)
		}
		if width, height := run.remote.Size(); width != run.width || height != run.height {
			return index, desktopResized
		}
		if err := run.step(ctx, &input, action, place); err != nil {
			if reason := run.stopReason(ctx); reason != "" {
				return index, reason
			}
			return index, "the step could not be sent: " + err.Error()
		}
	}
	return len(actions), ""
}

var errDesktopStopped = errors.New("stopped")

func (run *desktopAIRun) step(ctx context.Context, input *desktopAIInput, action tools.DesktopAction, place func(x, y int)) error {
	wait := func(d time.Duration) error {
		if !run.sleep(ctx, d) {
			return errDesktopStopped
		}
		return nil
	}
	switch action.Kind {
	case tools.DesktopMove, tools.DesktopClick, tools.DesktopScroll, tools.DesktopDrag:
		x, y := run.point(action.X, action.Y)
		place(x, y)
		if err := input.move(x, y); err != nil {
			return err
		}
	}
	switch action.Kind {
	case tools.DesktopClick:
		if err := input.modifiers(action.Mods, true); err != nil {
			return err
		}
		button := desktopAIButton(action.Button)
		for click := 0; click < action.Count; click++ {
			if click > 0 {
				if err := wait(desktopClickGap); err != nil {
					return err
				}
			}
			if err := input.press(button); err != nil {
				return err
			}
			if err := wait(desktopPressHold); err != nil {
				return err
			}
			if err := input.unpress(button); err != nil {
				return err
			}
		}
		return input.modifiers(action.Mods, false)
	case tools.DesktopDrag:
		button := desktopAIButton(action.Button)
		if err := input.press(button); err != nil {
			return err
		}
		fromX, fromY := input.x, input.y
		toX, toY := run.point(action.ToX, action.ToY)
		for stretch := 1; stretch <= desktopDragSteps; stretch++ {
			if err := wait(desktopDragPause); err != nil {
				return err
			}
			x := fromX + (toX-fromX)*stretch/desktopDragSteps
			y := fromY + (toY-fromY)*stretch/desktopDragSteps
			place(x, y)
			if err := input.move(x, y); err != nil {
				return err
			}
		}
		return input.unpress(button)
	case tools.DesktopScroll:
		for _, notch := range [2]struct{ n, x, y int }{{action.DY, 0, 1}, {action.DX, 1, 0}} {
			sign := 1
			if notch.n < 0 {
				sign = -1
			}
			for count := 0; count < notch.n*sign; count++ {
				if count > 0 {
					if err := wait(desktopWheelPause); err != nil {
						return err
					}
				}
				if err := run.remote.SendWheel(input.x, input.y, desktop.Wheel{X: notch.x * sign, Y: notch.y * sign}, input.buttons); err != nil {
					return err
				}
			}
		}
	case tools.DesktopType:
		// A line break is Enter, which the remote's own keyboard handling
		// turns into a new line or a submitted field.
		lines := strings.Split(strings.ReplaceAll(action.Text, "\r\n", "\n"), "\n")
		typed := 0
		pace := func() error {
			if typed < desktopTypeChunk {
				return nil
			}
			typed = 0
			return wait(desktopTypePause)
		}
		for index, line := range lines {
			if index > 0 {
				if err := pace(); err != nil {
					return err
				}
				if err := input.tap(tools.DesktopKey{Name: "Enter"}); err != nil {
					return err
				}
				typed++
			}
			runes := []rune(line)
			for start := 0; start < len(runes); {
				if err := pace(); err != nil {
					return err
				}
				end := min(start+desktopTypeChunk-typed, len(runes))
				if err := input.typeText(string(runes[start:end])); err != nil {
					return err
				}
				typed += end - start
				start = end
			}
		}
	case tools.DesktopKeyPress:
		return input.tap(action.Key)
	case tools.DesktopWait:
		return wait(time.Duration(action.WaitMS) * time.Millisecond)
	}
	return nil
}

func desktopAIButton(button tools.DesktopButton) desktop.Buttons {
	switch button {
	case tools.DesktopButtonMiddle:
		return desktop.ButtonMiddle
	case tools.DesktopButtonRight:
		return desktop.ButtonRight
	}
	return desktop.ButtonLeft
}

// desktopAIInput is what the assistant holds down on the remote side.
type desktopAIInput struct {
	remote  desktop.Session
	x, y    int
	buttons desktop.Buttons
	keys    []desktop.KeyEvent
}

func (input *desktopAIInput) move(x, y int) error {
	input.x, input.y = x, y
	return input.remote.SendPointer(x, y, input.buttons)
}

func (input *desktopAIInput) press(button desktop.Buttons) error {
	input.buttons |= button
	return input.remote.SendPointer(input.x, input.y, input.buttons)
}

func (input *desktopAIInput) unpress(button desktop.Buttons) error {
	input.buttons &^= button
	return input.remote.SendPointer(input.x, input.y, input.buttons)
}

func (input *desktopAIInput) keyDown(event desktop.KeyEvent) error {
	input.keys = append(input.keys, event)
	event.Down = true
	return input.remote.SendKey(event)
}

// keyUp lets go of the last key pressed.
func (input *desktopAIInput) keyUp() error {
	event := input.keys[len(input.keys)-1]
	input.keys = input.keys[:len(input.keys)-1]
	event.Down = false
	return input.remote.SendKey(event)
}

// desktopAIModifiers are the modifier keys in the order a chord presses them.
var desktopAIModifiers = []struct {
	mod tools.DesktopMods
	key desktop.Key
}{{tools.DesktopControl, desktop.KeyControl}, {tools.DesktopAlt, desktop.KeyAlt}, {tools.DesktopShift, desktop.KeyShift}, {tools.DesktopMeta, desktop.KeyMeta}}

// modifiers presses the modifiers of mods, or lets go of them in the reverse
// order.
func (input *desktopAIInput) modifiers(mods tools.DesktopMods, down bool) error {
	if down {
		for _, modifier := range desktopAIModifiers {
			if mods&modifier.mod != 0 {
				if err := input.keyDown(desktop.KeyEvent{Key: modifier.key}); err != nil {
					return err
				}
			}
		}
		return nil
	}
	for count := 0; count < len(desktopAIModifiers); count++ {
		if mods&desktopAIModifiers[len(desktopAIModifiers)-1-count].mod == 0 {
			continue
		}
		if err := input.keyUp(); err != nil {
			return err
		}
	}
	return nil
}

// typeText types text as key presses, one character at a time, not as
// character-style text (Session.SendText): the assistant types into the
// remote's own console, where applications such as Windows PowerShell 5.1
// with PSReadLine 2.0 ignore Unicode keyboard events but accept scancodes. The
// backend's SendKey decides the encoding (on RDP a character with a US key
// goes as its scancode; others stay Unicode).
func (input *desktopAIInput) typeText(text string) error {
	for _, r := range text {
		switch r {
		case '\r', '\n':
			if err := input.tap(tools.DesktopKey{Name: "Enter"}); err != nil {
				return err
			}
		case '\t':
			if err := input.tap(tools.DesktopKey{Name: "Tab"}); err != nil {
				return err
			}
		default:
			if err := input.keyDown(desktop.KeyEvent{Rune: r}); err != nil {
				return err
			}
			if err := input.keyUp(); err != nil {
				return err
			}
		}
	}
	return nil
}

// tap presses a key with its modifiers around it and lets go of all of them.
func (input *desktopAIInput) tap(key tools.DesktopKey) error {
	event, ok := desktopAIKey(key)
	if !ok {
		return errors.New("the key " + key.String() + " cannot be sent")
	}
	if err := input.modifiers(key.Mods, true); err != nil {
		return err
	}
	if err := input.keyDown(event); err != nil {
		return err
	}
	if err := input.keyUp(); err != nil {
		return err
	}
	return input.modifiers(key.Mods, false)
}

// releaseAll lets go of every key, last pressed first, and every button.
func (input *desktopAIInput) releaseAll() {
	for len(input.keys) > 0 {
		_ = input.keyUp()
	}
	if input.buttons != 0 {
		input.buttons = 0
		_ = input.remote.SendPointer(input.x, input.y, 0)
	}
}

var desktopAIKeys = map[string]desktop.Key{
	"Enter": desktop.KeyEnter, "Tab": desktop.KeyTab, "Backspace": desktop.KeyBackspace,
	"Escape": desktop.KeyEscape, "Delete": desktop.KeyDelete, "Insert": desktop.KeyInsert,
	"Home": desktop.KeyHome, "End": desktop.KeyEnd, "PageUp": desktop.KeyPageUp, "PageDown": desktop.KeyPageDown,
	"Left": desktop.KeyLeft, "Right": desktop.KeyRight, "Up": desktop.KeyUp, "Down": desktop.KeyDown,
	"CapsLock": desktop.KeyCapsLock, "Menu": desktop.KeyMenu,
	"Shift": desktop.KeyShift, "Ctrl": desktop.KeyControl, "Alt": desktop.KeyAlt, "Meta": desktop.KeyMeta,
	"F1": desktop.KeyF1, "F2": desktop.KeyF2, "F3": desktop.KeyF3, "F4": desktop.KeyF4,
	"F5": desktop.KeyF5, "F6": desktop.KeyF6, "F7": desktop.KeyF7, "F8": desktop.KeyF8,
	"F9": desktop.KeyF9, "F10": desktop.KeyF10, "F11": desktop.KeyF11, "F12": desktop.KeyF12,
}

// desktopAIKey is the remote key a parsed key stands for.
func desktopAIKey(key tools.DesktopKey) (desktop.KeyEvent, bool) {
	if key.Name == "" {
		return desktop.KeyEvent{Rune: key.Rune}, key.Rune != 0
	}
	remote, ok := desktopAIKeys[key.Name]
	return desktop.KeyEvent{Key: remote}, ok
}

// captureDesktop takes the picture of region of the remote screen, scaled to
// fit detail's size, as a JPEG.
func captureDesktop(remote desktop.Session, region tools.DesktopRegion, detail string) (gate.DesktopCapture, error) {
	pix, width, height := remote.Snapshot(nil)
	if width <= 0 || height <= 0 {
		return gate.DesktopCapture{}, errors.New("the remote desktop has not shown a picture yet; try again shortly")
	}
	// The region in pixels: its edges rounded outward, so a thin region still
	// shows at least a pixel.
	left := region.X * width / tools.DesktopScale
	top := region.Y * height / tools.DesktopScale
	right := min(width, max(left+1, ((region.X+region.Width)*width+tools.DesktopScale-1)/tools.DesktopScale))
	bottom := min(height, max(top+1, ((region.Y+region.Height)*height+tools.DesktopScale-1)/tools.DesktopScale))
	cropped := image.NewRGBA(image.Rect(0, 0, right-left, bottom-top))
	for row := top; row < bottom; row++ {
		src := pix[(row*width+left)*4:][:(right-left)*4]
		dst := cropped.Pix[(row-top)*cropped.Stride:][:(right-left)*4]
		for i := 0; i < len(src); i += 4 {
			dst[i], dst[i+1], dst[i+2], dst[i+3] = src[i+2], src[i+1], src[i], 0xFF
		}
	}
	edge, quality := desktopStandardEdge, desktopStandardQuality
	if detail == tools.DesktopDetailHigh {
		edge, quality = desktopHighEdge, desktopHighQuality
	}
	var picture image.Image = cropped
	cw, ch := right-left, bottom-top
	if longest := max(cw, ch); longest > edge {
		scaledW, scaledH := max(1, cw*edge/longest), max(1, ch*edge/longest)
		scaled := image.NewRGBA(image.Rect(0, 0, scaledW, scaledH))
		draw.CatmullRom.Scale(scaled, scaled.Bounds(), cropped, cropped.Bounds(), draw.Src, nil)
		picture = scaled
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, picture, &jpeg.Options{Quality: quality}); err != nil {
		return gate.DesktopCapture{}, err
	}
	bounds := picture.Bounds()
	return gate.DesktopCapture{
		Image:    gate.Image{MediaType: "image/jpeg", Data: encoded.Bytes()},
		Protocol: remote.Info().Protocol,
		Width:    width, Height: height,
		ImageWidth: bounds.Dx(), ImageHeight: bounds.Dy(),
		Region: region,
	}, nil
}

// desktopUserInput is a press of the user's own on a desktop: while the
// assistant works it, the desktop is theirs again from this press on.
func (view *desktopView) desktopUserInput() {
	view.haltAI(desktopTookOver)
}

// haltAI ends the assistant's steps on the desktop for reason, and takes the
// marks off the picture at once.
func (view *desktopView) haltAI(reason string) {
	if view.ai == nil {
		return
	}
	view.ai.run.halt(reason)
	view.ai = nil
}
