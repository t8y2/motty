//go:build darwin && vivahead

package workbench

import (
	"fmt"
	"math"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"motty/internal/sshconn"
)

func TestHeadlessTransparentTerminalClearsPreviousFrames(t *testing.T) {
	for _, percent := range []int{35, 100} {
		t.Run(fmt.Sprintf("%d-percent", percent), func(t *testing.T) {
			state, _, _, shell := liveSession(t)
			state.options.TerminalTransparency = true
			state.windowComposited.Store(true)
			state.terminalTransparency.Value = float32(percent)
			shell.say("\x1b[?25l\x1b[2J\x1b[H")
			state.Wake()
			var invalidator app.Invalidator
			view, err := headless.Open(state.WindowConfig(app.Config{
				Width: 1000, Height: 700, Invalidator: &invalidator, Paint: state.Paint,
			}), nil, headless.Options{Scale: 1})
			if err != nil {
				t.Fatal(err)
			}
			defer view.Close()
			baseline, err := view.Image()
			if err != nil {
				t.Fatal(err)
			}
			geometry := state.layoutForSession(state.sessions[0].ID)
			left, top := int(math.Ceil(float64(geometry.left))), int(math.Ceil(float64(geometry.top)))
			right := min(left+600, int(geometry.area.X+geometry.area.Width)-20)
			bottom := min(top+int(4*state.cellHeight), int(geometry.area.Y+geometry.area.Height))
			if left >= right || top >= bottom {
				t.Fatalf("empty terminal sample: %+v", geometry)
			}
			pixel := baseline.RGBAAt(right-1, bottom-1)
			wantAlpha := 255 * (100 - percent) / 100
			if difference := int(pixel.A) - wantAlpha; difference < -1 || difference > 1 {
				t.Fatalf("terminal alpha = %d, want %d", pixel.A, wantAlpha)
			}
			for frame := 0; frame < 8; frame++ {
				value := fmt.Sprintf("process-%d worker/%d", frame, frame)
				shell.say("\x1b[H\x1b[2K" + value)
				state.Wake()
				invalidator.Invalidate()
				picture, err := view.Image()
				if err != nil {
					t.Fatal(err)
				}
				if !containsExact(view.Texts(), value) {
					t.Fatalf("terminal did not present %q: %q", value, view.Texts())
				}
				changed := false
				for y := top; y < bottom && !changed; y++ {
					for x := left; x < right; x++ {
						if picture.RGBAAt(x, y) != baseline.RGBAAt(x, y) {
							changed = true
							break
						}
					}
				}
				if !changed {
					t.Fatal("terminal text did not reach the rendered pixels")
				}
				shell.say("\x1b[2J\x1b[H")
				state.Wake()
				invalidator.Invalidate()
				cleared, err := view.Image()
				if err != nil {
					t.Fatal(err)
				}
				for y := top; y < bottom; y++ {
					for x := left; x < right; x++ {
						if got, want := cleared.RGBAAt(x, y), baseline.RGBAAt(x, y); got != want {
							t.Fatalf("frame %d left a pixel at (%d,%d): %v, want %v", frame, x, y, got, want)
						}
					}
				}
			}
		})
	}
}

func TestHeadlessTransparentTerminalLoopbackSSH(t *testing.T) {
	portText := os.Getenv("MOTTY_TEST_TRANSPARENCY_SSH_PORT")
	if portText == "" {
		t.Skip("set MOTTY_TEST_TRANSPARENCY_SSH_PORT to the loopback tools/e2esshd port")
	}
	port, err := strconv.ParseUint(portText, 10, 16)
	if err != nil || port == 0 {
		t.Fatalf("invalid loopback port %q", portText)
	}
	_, options := newWorld(t)
	options.TerminalTransparency = true
	options.Invalidate = func() {}
	options.Dial = func(config sshconn.Config) Connection { return realConn{sshconn.Dial(config)} }
	state := newTestState(t, options)
	host := state.hosts[0]
	host.Address, host.Port, host.User, host.Auth = "127.0.0.1", uint16(port), "ops", authPassword
	state.hosts = []Host{host}
	if err := state.secrets.vault.Set(hostSecretName(host.CatalogID, hostPasswordPart), "secret"); err != nil {
		t.Fatal(err)
	}
	remote := state.newHostSession(host)
	if remote == nil {
		t.Fatal("SSH session was not created")
	}
	waitUntil(t, state, "authenticated loopback SSH terminal", func() bool {
		if remote.phase == sshconn.PhaseHostKeyPrompt {
			state.Click(hitHostKeyTrust)
		}
		return remote.term != nil && remote.term.shell != nil && remote.term.live && !state.showsProgress(remote)
	})
	state.windowComposited.Store(true)
	state.terminalTransparency.Value = 65
	var invalidator app.Invalidator
	view, err := headless.Open(state.WindowConfig(app.Config{
		Width: 1000, Height: 700, Paint: state.Paint, Invalidator: &invalidator,
	}), nil, headless.Options{Scale: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()
	if err := view.ClickLabel(fmt.Sprintf(state.messages.LabelTerminalFmt, remote.Address)); err != nil {
		t.Fatal(err)
	}
	run := func(command, marker string) {
		t.Helper()
		if err := view.Type(command); err != nil {
			t.Fatal(err)
		}
		if err := view.Keys("enter"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, state, marker, func() bool {
			return strings.Contains(string(remote.term.screen.AppendRetainedText(nil)), marker)
		})
		invalidator.Invalidate()
		if err := view.Rest(); err != nil {
			t.Fatal(err)
		}
	}
	run("stty -echo; PS1=''; printf '\\033[?1049h\\033[?25l\\033[2J\\033[HBASE-%s' LINE", "BASE-LINE")
	baseline, err := view.Image()
	if err != nil {
		t.Fatal(err)
	}
	geometry := state.layoutForSession(remote.ID)
	left, top := int(math.Ceil(float64(geometry.left))), int(math.Ceil(float64(geometry.top)))
	right := min(left+600, int(geometry.area.X+geometry.area.Width)-20)
	bottom := min(top+int(4*state.cellHeight), int(geometry.area.Y+geometry.area.Height))
	if left >= right || top >= bottom {
		t.Fatalf("empty terminal sample: %+v", geometry)
	}
	for frame := 0; frame < 4; frame++ {
		marker := fmt.Sprintf("PROCESS-%d", frame)
		run(fmt.Sprintf("printf '\\033[2J\\033[HPROCESS-%%s' %d", frame), marker)
		picture, err := view.Image()
		if err != nil {
			t.Fatal(err)
		}
		changed := false
		for y := top; y < bottom; y++ {
			for x := left; x < right; x++ {
				changed = changed || picture.RGBAAt(x, y) != baseline.RGBAAt(x, y)
			}
		}
		if !changed {
			t.Fatal("SSH output did not reach the rendered terminal")
		}
		run("printf '\\033[2J\\033[HBASE-%s' LINE", "BASE-LINE")
		cleared, err := view.Image()
		if err != nil {
			t.Fatal(err)
		}
		for y := top; y < bottom; y++ {
			for x := left; x < right; x++ {
				if got, want := cleared.RGBAAt(x, y), baseline.RGBAAt(x, y); got != want {
					t.Fatalf("SSH frame %d left a pixel at (%d,%d): %v, want %v", frame, x, y, got, want)
				}
			}
		}
	}
}
