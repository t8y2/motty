package richtext

import (
	"errors"
	"image"
	"image/color"
)

// Bitmap is a rendered picture for the terminal's image channel: premultiplied
// BGRA pixels, top row first, tightly packed. The background of a rendered
// picture is transparent.
type Bitmap struct {
	Pix           []byte
	Width, Height int
}

// MaxBitmapPixels bounds one rendered picture in either size: a formula or a
// diagram larger than this is refused rather than handed to the terminal.
const MaxBitmapPixels = 2 << 20

var errBitmapTooLarge = errors.New("richtext: rendered image exceeds the pixel limit")

// BitmapFromImage converts a decoded image into the premultiplied BGRA bitmap
// the terminal paints. It rejects images larger than MaxBitmapPixels.
func BitmapFromImage(source image.Image) (Bitmap, error) {
	if source == nil {
		return Bitmap{}, errors.New("richtext: no image to convert")
	}
	bounds := source.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 || width > MaxBitmapPixels/height {
		return Bitmap{}, errBitmapTooLarge
	}
	pix := make([]byte, width*height*4)
	for y := 0; y < height; y++ {
		row := pix[y*width*4:]
		for x := 0; x < width; x++ {
			red, green, blue, alpha := source.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			offset := x * 4
			row[offset], row[offset+1], row[offset+2], row[offset+3] =
				byte(blue>>8), byte(green>>8), byte(red>>8), byte(alpha>>8)
		}
	}
	return Bitmap{Pix: pix, Width: width, Height: height}, nil
}

// transparent reports whether the bitmap's corner is fully transparent, used
// by tests to confirm the background is not filled.
func (bitmap Bitmap) transparent() bool {
	if bitmap.Width == 0 || bitmap.Height == 0 {
		return false
	}
	return bitmap.Pix[3] == 0
}

var _ = color.RGBA{}
