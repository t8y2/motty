//go:build windows

package workbench

import (
	"fmt"
	"os"
	"testing"
	"time"
	"unsafe"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"golang.org/x/sys/windows"
)

func TestCtrlCCopyProtectionWin32Release(t *testing.T) {
	state, _, _, shell := liveSession(t)
	state.terminalCtrlCMode = ctrlCAll
	shell.say("\x1b[?9001h")
	state.Wake()
	if !state.sessions[0].term.screen.Modes().Win32Input {
		t.Fatal("Win32 input mode not negotiated")
	}
	event := ctrlCEvent(terminalHit(state, 0))
	event.Win32 = gfx.Win32Key{VirtualKey: 'C', ScanCode: 0x2e, Unicode: 3, ControlState: 8, Repeat: 1}
	release := event
	release.Release = true
	shell.input = nil
	routeCtrlCEvent(state, event)
	routeCtrlCEvent(state, release)
	if len(shell.input) != 0 {
		t.Fatalf("first press/release sent %q", shell.input)
	}
	routeCtrlCEvent(state, event)
	routeCtrlCEvent(state, release)
	if got, want := string(shell.input), "\x1b[67;46;3;1;8;1_\x1b[67;46;3;0;8;1_"; got != want {
		t.Fatalf("second press/release sent %q, want %q", got, want)
	}
}

// TestCtrlCCopyProtectionNativeWindow exercises the Windows shortcut path
// before character translation. Send messages only to this test's own window.
// Run with MOTTY_TEST_CTRL_C_WINDOW=1 on a Windows desktop.
func TestCtrlCCopyProtectionNativeWindow(t *testing.T) {
	if os.Getenv("MOTTY_TEST_CTRL_C_WINDOW") != "1" {
		t.Skip("requires a Windows desktop")
	}
	state, _, _, shell := liveSession(t)
	state.terminalCtrlCMode = ctrlCAll
	shell.say("\x1b[?9001h")
	state.Wake()
	if !state.sessions[0].term.screen.Modes().Win32Input {
		t.Fatal("win32-input-mode not enabled")
	}
	title := fmt.Sprintf("Motty Ctrl+C test %d", os.Getpid())
	var presses int
	err := app.RunApplication(func(a *app.Application) error {
		config := state.WindowConfig(app.Config{Title: title, Width: 980, Height: 640,
			Paint: state.Paint, TextInput: state.TerminalInput, OnKey: state.Key, OnPointer: state.Pointer, OnResize: state.Resize,
			OnShortcut: func(e gfx.KeyEvent) gfx.EventResult {
				// Route to the fixture terminal without depending on mouse focus.
				e.Target = terminalHit(state, 0)
				presses++
				t.Logf("shortcut %d: %+v", presses, e.Win32)
				return state.Shortcut(e)
			},
		})
		window, err := a.OpenWindow(config, &gfx.Canvas{})
		if err != nil {
			return err
		}
		a.PostAfter(300*time.Millisecond, func() {
			defer window.Close()
			user := windows.NewLazySystemDLL("user32.dll")
			hwnd, _, _ := user.NewProc("FindWindowW").Call(0, uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(title))))
			var pid uint32
			thread, _, _ := user.NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
			if hwnd == 0 || pid != uint32(os.Getpid()) || uint32(thread) != windows.GetCurrentThreadId() {
				t.Error("test window not found on UI thread")
				return
			}
			var original, keys [256]byte
			if ok, _, err := user.NewProc("GetKeyboardState").Call(uintptr(unsafe.Pointer(&original[0]))); ok == 0 {
				t.Error(err)
				return
			}
			set := user.NewProc("SetKeyboardState")
			defer set.Call(uintptr(unsafe.Pointer(&original[0])))
			keys[0x11], keys[0xa2] = 0x80, 0x80
			send := user.NewProc("SendMessageW")
			shell.input = nil
			for i := 0; i < 2; i++ {
				for _, up := range []bool{false, true} {
					msg, flags := uintptr(0x100), uintptr(0x2e<<16|1)
					keys['C'] = 0x80
					if up {
						keys['C'] = 0
						msg = 0x101
						flags |= 3 << 30
					}
					if ok, _, err := set.Call(uintptr(unsafe.Pointer(&keys[0]))); ok == 0 {
						t.Error(err)
						return
					}
					send.Call(hwnd, msg, 'C', flags)
				}
				if i == 0 && len(shell.input) != 0 {
					t.Errorf("first Ctrl+C sent %q", shell.input)
				}
			}
			const want = "\x1b[67;46;3;1;8;1_\x1b[67;46;3;0;8;1_"
			t.Logf("terminal input: %q", shell.input)
			if string(shell.input) != want {
				t.Errorf("want exactly %q", want)
			}
		})
		return nil
	})
	if err != nil || presses != 2 {
		t.Fatalf("window: %v, shortcuts=%d", err, presses)
	}
}
