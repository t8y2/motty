package workbench

import (
	"math"
	"testing"

	"github.com/vivaui/viva/gfx"
)

// colorDistance is how far apart two painted fills are in 8-bit RGB. Luminance
// contrast cannot judge this pair: a light palette's tinted fills are all light,
// so a clearly different yellow and a clearly different blue still sit within
// about 1.2:1 of each other.
func colorDistance(a, b gfx.Color) float64 {
	x, y := rgb8(a), rgb8(b)
	var sum float64
	for i := range 3 {
		d := float64(x[i]) - float64(y[i])
		sum += d * d
	}
	return math.Sqrt(sum)
}

// The open tab has to stand out whatever colour a tab carries. The tabs at rest
// are held back to a faint wash, so the open one keeps its colour at the
// strongest amount its name can be read over without having to out-shine them.
// Mixing every state in by a different amount used to squeeze bright colours such
// as yellow into nearly the same fill.
func TestActiveTabRemainsVisuallyDistinct(t *testing.T) {
	const apart = 30
	for name, pal := range map[string]*palette{"dark": &darkPalette, "light": &lightPalette} {
		t.Run(name, func(t *testing.T) {
			if contrast := inkContrast(pal.tabActive, pal.tab); contrast < 1.2 {
				t.Errorf("plain open and idle tabs are too similar: %.2f", contrast)
			}
			colors := append(append([]string{}, tabColors[1:]...), hostColors[1:]...)
			for _, color := range colors {
				idle := tabFill(pal, pal.tab, color, false)
				active := tabFill(pal, pal.tabActive, color, true)
				if d := colorDistance(active, idle); d < apart {
					t.Errorf("%q: open and idle tabs are too similar: distance %.0f", color, d)
				}
			}
			// Whatever the colour, the name stays readable over the open tab.
			for _, color := range append([]string{"", "#ffffff", "#000000", "invalid"}, colors...) {
				active := tabFill(pal, pal.tabActive, color, true)
				if contrast := inkContrast(pal.text, active); contrast < tabColorInkFloor {
					t.Errorf("%q: open tab title is unreadable: %.2f", color, contrast)
				}
			}
		})
	}
}
