package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"sync"
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/desktop"
)

// recordingDesktop is a remote desktop that keeps every input it was sent, in
// order, as the server would receive it.
type recordingDesktop struct {
	*followingDesktop
	inputMu sync.Mutex
	inputs  []desktopInput
}

type desktopInput struct {
	pointer bool
	x, y    int
	buttons desktop.Buttons
	key     desktop.KeyEvent
	text    string
}

func (s *recordingDesktop) SendPointer(x, y int, buttons desktop.Buttons) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.inputs = append(s.inputs, desktopInput{pointer: true, x: x, y: y, buttons: buttons})
	return nil
}

func (s *recordingDesktop) SendKey(event desktop.KeyEvent) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.inputs = append(s.inputs, desktopInput{key: event})
	return nil
}

func (s *recordingDesktop) SendText(text string) error {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	s.inputs = append(s.inputs, desktopInput{text: text})
	return nil
}

func (s *recordingDesktop) received() []desktopInput {
	s.inputMu.Lock()
	defer s.inputMu.Unlock()
	return append([]desktopInput(nil), s.inputs...)
}

// openRecordingDesktop opens an RDP host whose server records its input, and
// waits for its picture.
func openRecordingDesktop(t *testing.T) (*State, *Session, *recordingDesktop) {
	t.Helper()
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.options.Invalidate = func() {}
	state.connectionReconnect = reconnectOff
	remote := &recordingDesktop{followingDesktop: newFollowingDesktop(1000, 500, false)}
	state.dialDesktop = func(context.Context, desktopRequest) (desktop.Session, error) { return remote, nil }
	addStreamHost(state, Host{Label: "Win", Address: "win.example.com", User: "alice", Protocol: protocolRDP})
	openHost(state)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	waitUntil(t, state, "the picture", func() bool { return session.desk != nil && session.desk.width > 0 })
	return state, session, remote
}

// runOnWindow runs call on a goroutine of its own, as a tool call does, and
// turns the window's loop until it returns.
func runOnWindow[T any](t *testing.T, state *State, call func() T) T {
	t.Helper()
	done := make(chan T, 1)
	go func() { done <- call() }()
	var result T
	waitUntil(t, state, "the tool call", func() bool {
		select {
		case result = <-done:
			return true
		default:
			return false
		}
	})
	return result
}

func decodeAct(t *testing.T, raw string) tools.DesktopActArgs {
	t.Helper()
	args, err := tools.DecodeDesktopAct([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return args
}

// TestTheAssistantWorksADesktopOnShow: the steps reach the remote as the
// pointer and keys a person would send, every press let go of, and the screen
// after them comes back as a picture of the whole desktop.
func TestTheAssistantWorksADesktopOnShow(t *testing.T) {
	state, session, remote := openRecordingDesktop(t)
	backend := &aiBackend{state: state}
	handle := sessionHandle(session.ID)
	if info := aiSessionInfo(session); !info.Ready || info.Desktop != "RDP" {
		t.Fatalf("a desktop on show is a ready RDP session: %+v", info)
	}

	args := decodeAct(t, `{"session":"`+handle+`","actions":[{"type":"click","x":500,"y":500},{"type":"key","key":"Ctrl+C"}],"settle_ms":0}`)
	type outcome struct {
		result gate.DesktopActResult
		err    error
	}
	got := runOnWindow(t, state, func() outcome {
		result, err := backend.DesktopAct(context.Background(), args)
		return outcome{result, err}
	})
	if got.err != nil || got.result.Completed != 2 || got.result.Stopped != "" {
		t.Fatalf("act = %+v, %v", got.result, got.err)
	}

	inputs := remote.received()
	width, height := remote.Size()
	middleX, middleY := (&desktopAIRun{width: width, height: height}).point(500, 500)
	var pressed, released bool
	var keys []desktop.KeyEvent
	for _, input := range inputs {
		if input.pointer {
			// The middle of the screen, in its own pixels.
			if input.x != middleX || input.y != middleY || middleX <= 0 || middleX >= width-1 || middleY <= 0 || middleY >= height-1 {
				t.Fatalf("pointer at %d,%d on a %dx%d screen", input.x, input.y, width, height)
			}
			pressed = pressed || input.buttons == desktop.ButtonLeft
			released = released || pressed && input.buttons == 0
			continue
		}
		keys = append(keys, input.key)
	}
	if !pressed || !released {
		t.Fatalf("click was not a press and a release: %+v", inputs)
	}
	want := []desktop.KeyEvent{{Key: desktop.KeyControl, Down: true}, {Rune: 'c', Down: true}, {Rune: 'c'}, {Key: desktop.KeyControl}}
	if len(keys) != len(want) {
		t.Fatalf("keys %+v, want %+v", keys, want)
	}
	for index := range want {
		if keys[index] != want[index] {
			t.Fatalf("keys %+v, want %+v", keys, want)
		}
	}

	capture := got.result.Capture
	if capture == nil || capture.Width != width || capture.Height != height || capture.Region != tools.FullDesktop() {
		t.Fatalf("capture after the steps: %+v", capture)
	}
	picture, err := jpeg.Decode(bytes.NewReader(capture.Image.Data))
	if err != nil {
		t.Fatal(err)
	}
	if bounds := picture.Bounds(); bounds.Dx() != capture.ImageWidth || bounds.Dy() != capture.ImageHeight || bounds.Dx() > desktopStandardEdge {
		t.Fatalf("picture %v for capture %+v", bounds, capture)
	}
	if session.desk.ai != nil {
		t.Fatal("the desktop still shows the assistant at work after the steps")
	}
}

// TestTheUserTakesTheDesktopBack: a press of the user's own on the picture
// ends the assistant's steps there; nothing after it is sent, and no picture of
// what the user then does goes to the model.
func TestTheUserTakesTheDesktopBack(t *testing.T) {
	state, session, remote := openRecordingDesktop(t)
	backend := &aiBackend{state: state}
	args := decodeAct(t, `{"actions":[{"type":"click","x":10,"y":10},{"type":"wait","ms":3000},{"type":"key","key":"Enter"}]}`)
	type outcome struct {
		result gate.DesktopActResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() {
		result, err := backend.DesktopAct(context.Background(), args)
		done <- outcome{result, err}
	}()
	waitUntil(t, state, "the click", func() bool {
		return session.desk.ai != nil && len(remote.received()) >= 3
	})
	area := session.desk.area
	state.desktopPointer(session, gfx.PointerEvent{
		Kind: gfx.PointerDown, Button: gfx.PointerButtonPrimary,
		X: area.X + area.Width/2, Y: area.Y + area.Height/2, Viewport: state.viewport,
	})
	if session.desk.ai != nil {
		t.Fatal("the marks of the assistant stay on the picture after the user took over")
	}
	var got outcome
	waitUntil(t, state, "the steps to stop", func() bool {
		select {
		case got = <-done:
			return true
		default:
			return false
		}
	})
	if got.err != nil || got.result.Completed != 1 || got.result.Stopped != desktopTookOver || got.result.Capture != nil {
		t.Fatalf("after the user took over: %+v, %v", got.result, got.err)
	}
	for _, input := range remote.received() {
		if input.key.Key == desktop.KeyEnter {
			t.Fatal("a step after the user took over was sent")
		}
	}
}

// TestTheAssistantLetsGoOfWhatItHolds: steps that end early, however they
// end, leave no key or button down on the remote.
func TestTheAssistantLetsGoOfWhatItHolds(t *testing.T) {
	remote := &recordingDesktop{followingDesktop: newFollowingDesktop(100, 100, false)}
	input := desktopAIInput{remote: remote}
	if err := input.modifiers(tools.DesktopControl|tools.DesktopShift, true); err != nil {
		t.Fatal(err)
	}
	if err := input.press(desktop.ButtonLeft); err != nil {
		t.Fatal(err)
	}
	input.releaseAll()
	down := map[desktop.KeyEvent]bool{}
	var buttons desktop.Buttons
	for _, event := range remote.received() {
		if event.pointer {
			buttons = event.buttons
			continue
		}
		up := event.key
		up.Down = false
		down[up] = event.key.Down
	}
	for key, held := range down {
		if held {
			t.Fatalf("%+v is still down", key)
		}
	}
	if buttons != 0 {
		t.Fatalf("buttons %v still down", buttons)
	}
}

// TestADesktopOutOfSightIsNotWorked: the assistant only works a desktop the
// user can see, and says how to get it shown.
func TestADesktopOutOfSightIsNotWorked(t *testing.T) {
	state, session, _ := openRecordingDesktop(t)
	backend := &aiBackend{state: state}
	state.activeSection = sectionSettings
	if state.desktopVisible(session) {
		t.Fatal("the settings page still shows the desktop")
	}
	result := runOnWindow(t, state, func() error {
		_, err := backend.DesktopScreenshot(context.Background(), tools.DesktopScreenshotArgs{Session: sessionHandle(session.ID), Region: tools.FullDesktop()})
		return err
	})
	if result == nil || result.Error() != desktopOutOfSight {
		t.Fatalf("screenshot of a desktop out of sight: %v", result)
	}
}

// TestTerminalToolsTurnAwayADesktop: a terminal tool aimed at a remote desktop
// says what to use instead rather than failing on a missing shell.
func TestTerminalToolsTurnAwayADesktop(t *testing.T) {
	state, session, _ := openRecordingDesktop(t)
	target := aiSessionInfo(session)
	g := gate.Gate{Backend: &aiBackend{state: state}, Target: &target}
	raw, _ := json.Marshal(map[string]string{"command": "uname -a"})
	result := runOnWindow(t, state, func() gate.Result { return g.Run(context.Background(), tools.NameTerminalExec, raw) })
	if !result.IsError || !bytes.Contains([]byte(result.Text), []byte(tools.NameDesktopAct)) {
		t.Fatalf("terminal_exec on a desktop: %+v", result)
	}
}
