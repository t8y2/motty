package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
	"motty/internal/term"
)

// monokaiSodaLook is the look the reporter of #3065 used: its color7 (ANSI
// white) is the same #c4c5b5 as the scheme foreground.
func monokaiSodaLook(t *testing.T) palette {
	t.Helper()
	index, ok := communitySchemeIndex["community:Monokai Soda"]
	if !ok {
		t.Fatal("Monokai Soda scheme missing")
	}
	scheme := communitySchemes[index]
	look := darkPalette
	look.dark = true
	look.terminal = gfx.RGB(scheme.background[0], scheme.background[1], scheme.background[2])
	look.termFG = gfx.RGB(scheme.foreground[0], scheme.foreground[1], scheme.foreground[2])
	look.cursor = gfx.RGB(scheme.cursor[0], scheme.cursor[1], scheme.cursor[2])
	look.ansi = scheme.ansi
	return look
}

// firstInkRun returns the prepared text run for the first cell and the
// background span under it (hasSpan says whether any span covers that cell).
func firstInkRun(t *testing.T, pal *palette, input string) (gfx.TextRun, gfx.Color, bool) {
	t.Helper()
	screen := term.New(24, 1, 0)
	screen.Write([]byte(input))
	var cache rowCache
	cache.begin()
	row := cache.row(screen.Row(0), 24, -1, cellSpan{}, pal, false)
	if len(row.runs) == 0 {
		t.Fatal("no text run")
	}
	run := row.runs[0]
	for _, s := range row.spans {
		if int(run.Column) >= s.from && int(run.Column) < s.to {
			return run, s.color, true
		}
	}
	return run, pal.terminal, false
}

// A program that paints a light background band but leaves the foreground at
// the terminal default must not make its text vanish. Monokai Soda's color7 is
// its own foreground, so a Vim visual selection that sets only ctermbg=7 drew
// invisible text (#3065); the terminal switches such default ink to the other
// ground color.
func TestDefaultInkReadsOnProgramBackground(t *testing.T) {
	pal := monokaiSodaLook(t)
	run, span, hasSpan := firstInkRun(t, &pal, "\x1b[47mVIM VISUAL\x1b[0m")
	if !hasSpan {
		t.Fatal("expected a background span under the text")
	}
	if run.Color == span {
		t.Fatalf("default ink %v equals the fill %v: the text vanishes", rgb8(run.Color), rgb8(span))
	}
	if c := contrastRatio(rgb8(run.Color), rgb8(span)); c < minBackgroundInkContrast {
		t.Fatalf("default ink contrast on the fill is %.2f, want >= %.2f", c, minBackgroundInkContrast)
	}
}

// A light scheme paints dark fills; the same rescue applies the other way, so
// default ink stays readable on a dark band too.
func TestDefaultInkReadsOnDarkBackgroundInLightScheme(t *testing.T) {
	look := lightPalette
	look.terminal = gfx.RGB(244, 244, 247)
	look.termFG = gfx.RGB(38, 38, 42)
	run, span, hasSpan := firstInkRun(t, &look, "\x1b[40mDARK BAND\x1b[0m")
	if !hasSpan {
		t.Fatal("expected a background span under the text")
	}
	if c := contrastRatio(rgb8(run.Color), rgb8(span)); c < minBackgroundInkContrast {
		t.Fatalf("default ink contrast on the dark fill is %.2f, want >= %.2f", c, minBackgroundInkContrast)
	}
}

// An ink the program sets itself is its own choice and is never changed, even
// when it matches the fill.
func TestExplicitInkOnProgramBackgroundIsKept(t *testing.T) {
	pal := monokaiSodaLook(t)
	want := gfx.RGB(pal.ansi[7][0], pal.ansi[7][1], pal.ansi[7][2]) // fg=white (37), bg=white (47)
	run, _, _ := firstInkRun(t, &pal, "\x1b[37;47mSAME INK\x1b[0m")
	if run.Color != want {
		t.Fatalf("explicit ink changed: got %v, want %v", rgb8(run.Color), rgb8(want))
	}
}

// Plain text on no fill keeps the ordinary default foreground.
func TestDefaultInkWithoutBackgroundIsUntouched(t *testing.T) {
	pal := monokaiSodaLook(t)
	run, span, hasSpan := firstInkRun(t, &pal, "PLAIN TEXT")
	if hasSpan {
		t.Fatalf("unexpected background span %v", rgb8(span))
	}
	if run.Color != pal.termFG {
		t.Fatalf("plain default ink changed: got %v, want %v", rgb8(run.Color), rgb8(pal.termFG))
	}
}
