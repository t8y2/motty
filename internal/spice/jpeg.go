package spice

import (
	"bytes"
	"fmt"
	"image/jpeg"
)

// decodeJPEG decodes a JPEG image to BGRA, top-down.
func decodeJPEG(data []byte, width, height int) (*decodedImage, error) {
	if err := checkDimensions(width, height); err != nil {
		return nil, err
	}
	im, err := jpeg.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("spice: bad JPEG image: %w", err)
	}
	b := im.Bounds()
	if b.Dx() != width || b.Dy() != height {
		return nil, fmt.Errorf("spice: JPEG is %dx%d, want %dx%d", b.Dx(), b.Dy(), width, height)
	}
	pix := make([]byte, width*height*4)
	o := 0
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			r, g, bl, _ := im.At(b.Min.X+x, b.Min.Y+y).RGBA()
			pix[o] = byte(bl >> 8)
			pix[o+1] = byte(g >> 8)
			pix[o+2] = byte(r >> 8)
			pix[o+3] = 0xff
			o += 4
		}
	}
	return &decodedImage{Width: width, Height: height, Pix: pix}, nil
}

// decodeJPEGAlpha decodes the JPEG part and the LZ XXXA alpha stream of a
// JPEG_ALPHA image, returning them combined.
func decodeJPEGAlpha(jpegData, alphaData []byte, flags uint8, width, height int) (*decodedImage, error) {
	img, err := decodeJPEG(jpegData, width, height)
	if err != nil {
		return nil, err
	}
	alpha, err := decodeLZ(alphaData, nil)
	if err != nil {
		return nil, fmt.Errorf("spice: JPEG_ALPHA alpha: %w", err)
	}
	if alpha.Width != width || alpha.Height != height {
		return nil, fmt.Errorf("spice: JPEG_ALPHA alpha is %dx%d, want %dx%d", alpha.Width, alpha.Height, width, height)
	}
	for i := 0; i < width*height; i++ {
		img.Pix[i*4+3] = alpha.Pix[i*4+3]
	}
	img.HasAlpha = true
	return img, nil
}
