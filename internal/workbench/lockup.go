package workbench

import (
	"bytes"
	"image/png"
	"sync"

	"github.com/vivaui/viva/gfx"
	"motty/assets"
)

const (
	lockupStandardWidth  = 138
	lockupStandardHeight = 36
)

// logoSize controls the wordmark's footprint in the navigation rail.
type logoSize uint8

const (
	logoSizeStandard logoSize = iota
	logoSizeSmall
	logoSizeLarge
)

var logoSizeChoices = [...]logoSize{logoSizeSmall, logoSizeStandard, logoSizeLarge}

func (size logoSize) normalized() logoSize {
	if size > logoSizeLarge {
		return logoSizeStandard
	}
	return size
}

func (size logoSize) saved() string {
	switch size.normalized() {
	case logoSizeSmall:
		return "small"
	case logoSizeLarge:
		return "large"
	default:
		return "standard"
	}
}

func logoSizeFromString(value string) logoSize {
	switch value {
	case "small":
		return logoSizeSmall
	case "large":
		return logoSizeLarge
	default:
		return logoSizeStandard
	}
}

func (size logoSize) dimensions() (width, height float32) {
	switch size.normalized() {
	case logoSizeSmall:
		return 110, 29
	case logoSizeLarge:
		return 166, 43
	default:
		return lockupStandardWidth, lockupStandardHeight
	}
}

func (state *State) lockupDimensions() (width, height float32) {
	return state.logoSize.dimensions()
}

// embeddedBitmap decodes one embedded picture to the premultiplied BGRA the
// canvas draws. The pictures are fixed and embedded, so a bad one is a build
// error.
func embeddedBitmap(data []byte, id uint64) func() gfx.Bitmap {
	return sync.OnceValue(func() gfx.Bitmap {
		picture, err := png.Decode(bytes.NewReader(data))
		if err != nil {
			panic("workbench: the embedded logo is not a PNG: " + err.Error())
		}
		pix, width, height, err := scaleToBGRA(picture, 1<<14)
		if err != nil {
			panic("workbench: the embedded logo is unusable: " + err.Error())
		}
		return gfx.Bitmap{Pix: pix, Width: width, Height: height, Stride: width * 4, ID: id}
	})
}

var (
	lockupDark  = embeddedBitmap(assets.LockupDark, 1<<60|1)
	lockupLight = embeddedBitmap(assets.LockupLight, 1<<60|2)
)

// paintLockup draws the logo with the name beside it into the slot the sidebar
// header kept for it. Every build paints the same picture: a development build
// says which copy it is on the Dock icon (see buildinfo.DockBadge), not by
// renaming the product inside its own interface.
func (state *State) paintLockup(canvas *gfx.Canvas, bounds gfx.Rect) {
	art := state.iconColor.artwork()
	bitmap := art.light
	if state.pal.dark {
		bitmap = art.dark
	}
	canvas.DrawBitmap(bitmap, bounds)
}
