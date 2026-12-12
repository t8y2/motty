package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

// 隐藏索引色和真彩色底色时，仍保留光标、反显和文字。
func TestBackgroundApplicationFillKeepsCursorAndInverse(t *testing.T) {
	screen := term.New(20, 2, 0)
	screen.Write([]byte("\x1b[48;2;9;29;73mRGB\x1b[48;5;234mINDEX\x1b[0;7mI\x1b[0m"))
	look := darkPalette
	var cache rowCache
	cache.begin()
	original := cache.row(screen.Row(0), 20, 0, cellSpan{}, &look, false)
	originalText, originalSpans := original.text, len(original.spans)
	look.hideApplicationBackground = true
	hidden := cache.row(screen.Row(0), 20, 0, cellSpan{}, &look, false)
	if hidden.text != originalText || len(hidden.spans) != 2 {
		t.Fatalf("hidden row: text=%q spans=%+v", hidden.text, hidden.spans)
	}
	if hidden.spans[0].color != look.cursor || hidden.spans[0].from != 0 || hidden.spans[0].to != 1 {
		t.Fatalf("cursor changed: %+v", hidden.spans[0])
	}
	if hidden.spans[1].from != 8 || hidden.spans[1].to != 9 {
		t.Fatalf("inverse changed: %+v", hidden.spans[1])
	}
	look.hideApplicationBackground = false
	restored := cache.row(screen.Row(0), 20, 0, cellSpan{}, &look, false)
	if restored.text != originalText || len(restored.spans) != originalSpans {
		t.Fatalf("original row not restored: %+v", restored.spans)
	}
}

// 设置搜索定位后，开关和下方说明均出现在实际设置页面中。
func TestBackgroundSettingsExposeSwitchAndDescription(t *testing.T) {
	state, _ := backgroundTestState(t, "")
	m := state.messages.Tools
	for _, label := range []string{m.BgEnabled, m.BgHideApplication} {
		// A chosen result leaves the search up, so the next query starts from an
		// empty box instead of gluing itself to the first one.
		state.clearSettingsSearch()
		searchSettings(t, state, label)
		found := false
		for index, row := range state.settings.results[:state.settings.count] {
			if row.label == label {
				state.Click(hitSettingsResultList.At(index))
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("setting not searchable: %s", label)
		}
	}
	driver := paneDriver(t, state, gfx.Size{Width: 1400, Height: 900})
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	state.bg.set = true
	state.bg.disabled = false
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	hitOf(t, driver, hitBgHideApplication)
	clickPaintedHit(t, driver, hitBgHideApplication)
	if !state.bg.hideApplicationBackground {
		t.Fatal("switch did not enable the setting")
	}
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 900})
	for _, label := range canvas.Texts() {
		if label.Value == m.BgHideApplicationDescription {
			return
		}
	}
	t.Fatal("application background explanation was not painted")
}

// 隐藏应用底色时，保留 k9s/htop 等 TUI 的选中高亮、表头栏与高对比底色，仅隐藏与终端底色同极性的暗/亮画布底色。
func TestBackgroundApplicationFillPreservesTUISelections(t *testing.T) {
	t.Run("dark palette keeps htop and k9s highlights while hiding canvas fills", func(t *testing.T) {
		screen := term.New(40, 4, 0)
		// Row 0: htop column header (black on green) + trailing spaces.
		screen.Write([]byte("\x1b[30;42mPID USER   \x1b[0m\r\n"))
		// Row 1: htop selected row (black on cyan) + trailing spaces.
		screen.Write([]byte("\x1b[30;46m1042 root  \x1b[0m\r\n"))
		// Row 2: k9s canvas (cyan on black) + k9s selected row (black on skyblue truecolor) + classic blue selection (white on #0000aa).
		screen.Write([]byte("\x1b[36;40mCANVAS\x1b[38;2;0;0;0;48;2;135;206;235mSELECT \x1b[37;48;2;0;0;170mBLUE\x1b[0m\r\n"))
		// Row 3: dark surface fills (black, 256-color dark gray, dark navy) with light text.
		screen.Write([]byte("\x1b[40mBLK\x1b[48;5;235mGRAY\x1b[48;2;9;29;73mNAVY\x1b[0m"))

		look := darkPalette
		look.hideApplicationBackground = true
		var cache rowCache
		cache.begin()

		header := cache.row(screen.Row(0), 40, -1, cellSpan{}, &look, false)
		wantGreen := gfx.RGB(look.ansi[2][0], look.ansi[2][1], look.ansi[2][2])
		if len(header.spans) != 1 || header.spans[0].from != 0 || header.spans[0].to != 11 || header.spans[0].color != wantGreen {
			t.Fatalf("htop header spans = %+v, want [0,11) green %v", header.spans, wantGreen)
		}

		selected := cache.row(screen.Row(1), 40, -1, cellSpan{}, &look, false)
		wantCyan := gfx.RGB(look.ansi[6][0], look.ansi[6][1], look.ansi[6][2])
		if len(selected.spans) != 1 || selected.spans[0].from != 0 || selected.spans[0].to != 11 || selected.spans[0].color != wantCyan {
			t.Fatalf("htop selected spans = %+v, want [0,11) cyan %v", selected.spans, wantCyan)
		}

		k9s := cache.row(screen.Row(2), 40, -1, cellSpan{}, &look, false)
		wantSky := gfx.RGB(135, 206, 235)
		wantBlue := gfx.RGB(0, 0, 170)
		if len(k9s.spans) != 2 ||
			k9s.spans[0].from != 6 || k9s.spans[0].to != 13 || k9s.spans[0].color != wantSky ||
			k9s.spans[1].from != 13 || k9s.spans[1].to != 17 || k9s.spans[1].color != wantBlue {
			t.Fatalf("k9s row spans = %+v, want skyblue [6,13) and blue [13,17)", k9s.spans)
		}

		canvasRow := cache.row(screen.Row(3), 40, -1, cellSpan{}, &look, false)
		if len(canvasRow.spans) != 0 {
			t.Fatalf("dark canvas row spans = %+v, want none", canvasRow.spans)
		}
	})

	t.Run("light palette hides light canvas fills and keeps dark selection bars", func(t *testing.T) {
		screen := term.New(30, 1, 0)
		screen.Write([]byte("\x1b[30;48;2;244;244;247mPAPER\x1b[37;48;2;30;100;200mSELECT\x1b[0m"))

		look := lightPalette
		look.hideApplicationBackground = true
		var cache rowCache
		cache.begin()

		row := cache.row(screen.Row(0), 30, -1, cellSpan{}, &look, false)
		wantSelect := gfx.RGB(30, 100, 200)
		if len(row.spans) != 1 || row.spans[0].from != 5 || row.spans[0].to != 11 || row.spans[0].color != wantSelect {
			t.Fatalf("light palette row spans = %+v, want [5,11) %v", row.spans, wantSelect)
		}
	})

	t.Run("painted terminal keeps TUI selection bar when hideApplicationBackground is enabled", func(t *testing.T) {
		state, _, _, shell := liveSession(t)
		state.bg = backgroundState{set: true, hideApplicationBackground: true, pix: []byte{0, 0, 0, 255}, width: 1, height: 1}
		state.bg.visibility.Value = 35
		shell.say("\x1b[48;2;9;29;73mCANVAS\x1b[38;2;0;0;0;48;2;135;206;235mSELECTED\x1b[0m\r\n")
		state.Wake()

		var canvas gfx.Canvas
		state.Paint(&canvas, gfx.Size{Width: 1200, Height: 800})
		canvasFill, selectionFill := false, false
		for _, r := range canvas.Rectangles() {
			if r.Color == gfx.RGB(9, 29, 73) {
				canvasFill = true
			}
			if r.Color == gfx.RGB(135, 206, 235) {
				selectionFill = true
			}
		}
		if canvasFill || !selectionFill {
			t.Fatalf("painted fills: canvasFill=%v (want false) selectionFill=%v (want true)", canvasFill, selectionFill)
		}
	})
}
