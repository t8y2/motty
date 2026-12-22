package rdp

import (
	"context"
	"errors"
	"fmt"
	"image"
	"io"
	"sync"

	"github.com/shibukawa/hwmediacodec"
	"github.com/vivaui/viva/video"

	"motty/internal/rdpcore/protocol/egfx"
)

// h264Supported reports whether this machine has an H.264 decoder the app can
// use. It runs once per process: the probe opens and closes a real decoder, and
// a session that advertises AVC to the server must have one to show the
// pictures. A machine without a decoder keeps the old behavior, where the
// server paints with RemoteFX or ClearCodec instead.
var h264Supported = sync.OnceValue(func() bool {
	decoder, err := hwmediacodec.NewDecoder(context.Background(), hwmediacodec.H264)
	if err != nil {
		return false
	}
	_ = decoder.Close()
	return true
})

// gpuH264Supported reports whether the Viva GPU stream decoder can open on
// this machine. The probe decodes nothing and creates its surface textures
// lazily, so it costs one decoder open, once per process.
var gpuH264Supported = sync.OnceValue(func() bool {
	decoder, err := video.NewH264Decoder(16, 16)
	if err != nil {
		return false
	}
	_ = decoder.Close()
	return true
})

// newH264TextureDecoder opens the GPU decoder of one AVC surface. Its
// pictures are converted from NV12 to BGRA on the GPU into a shared texture
// the window renderer samples directly, without a readback through memory.
func newH264TextureDecoder(surfaceWidth, surfaceHeight int) (egfx.H264TextureDecoder, error) {
	decoder, err := video.NewH264Decoder(surfaceWidth, surfaceHeight)
	if err != nil {
		return nil, err
	}
	return &h264TextureDecoder{decoder: decoder}, nil
}

type h264TextureDecoder struct {
	decoder *video.Decoder
	mask    []video.Rect
	updated []image.Rectangle
}

func (d *h264TextureDecoder) Decode(accessUnit []byte, x, y, width, height int, regions []egfx.H264Region) (egfx.H264Texture, []image.Rectangle, bool, error) {
	d.mask = d.mask[:0]
	for _, r := range regions {
		// Leave even an empty clip in the mask: removing all clips would
		// incorrectly turn a fully masked picture into a full update.
		d.mask = append(d.mask, video.Rect{X: int(r.Left), Y: int(r.Top), Width: int(r.Right) - int(r.Left), Height: int(r.Bottom) - int(r.Top)})
	}
	frame, ok, err := d.decoder.Decode(accessUnit, video.Rect{X: x, Y: y, Width: width, Height: height}, d.mask...)
	if err != nil || !ok {
		return egfx.H264Texture{}, nil, false, err
	}
	texture := frame.Texture
	d.updated = d.updated[:0]
	for _, r := range frame.Regions {
		d.updated = append(d.updated, image.Rect(r.X, r.Y, r.X+r.Width, r.Y+r.Height))
	}
	return egfx.H264Texture{
			ID: texture.ID, Handle: texture.Handle,
			Width: texture.Width, Height: texture.Height, Version: texture.Version,
		},
		d.updated,
		true, nil
}

func (d *h264TextureDecoder) ReadPixels(dst []byte, x, y, width, height int) error {
	return d.decoder.ReadPixels(dst, video.Rect{X: x, Y: y, Width: width, Height: height})
}

func (d *h264TextureDecoder) Close() {
	_ = d.decoder.Close()
}

// newH264Decoder opens the decoder of one AVC surface. The platform engine is
// the operating system's: VideoToolbox on macOS, Media Foundation on Windows
// and VA-API, Intel VPL or NVDEC on Linux, loaded at run time without cgo.
func newH264Decoder() (egfx.H264Decoder, error) {
	decoder, err := hwmediacodec.NewDecoder(context.Background(), hwmediacodec.H264,
		hwmediacodec.WithOutputFormat(hwmediacodec.RGBA),
		hwmediacodec.WithDecodeOrder())
	if err != nil {
		return nil, err
	}
	return &h264Decoder{decoder: decoder}, nil
}

// h264Decoder adapts the platform decoder to the graphics pipeline's per-surface
// interface. It is used from the client's receive goroutine only; Close is
// serialized against Decode by the pipeline handler.
type h264Decoder struct {
	decoder hwmediacodec.Decoder
	// held is the picture Decode last returned. Its pixels are the platform
	// decoder's own, handed out without a copy: the pipeline blits them before
	// the next Decode, which is when they are given back.
	held *hwmediacodec.Frame
}

// releaseHeld gives the last returned picture back to the platform decoder.
func (d *h264Decoder) releaseHeld() {
	if d.held != nil {
		d.held.Release()
		d.held = nil
	}
}

// Decode feeds one access unit and returns the picture it produced, if any.
func (d *h264Decoder) Decode(accessUnit []byte) ([]byte, int, int, int, error) {
	d.releaseHeld()
	if len(accessUnit) == 0 {
		return nil, 0, 0, 0, nil
	}
	ctx := context.Background()
	packet := hwmediacodec.Packet{Data: accessUnit}
	var pix []byte
	var stride, width, height int
	err := d.decoder.Send(ctx, packet)
	if errors.Is(err, hwmediacodec.ErrAgain) {
		// The decoder is saturated: take the picture it holds, then hand it
		// this unit. Dropping that picture would stall a stream that is one
		// frame behind.
		p, s, w, h, recvErr := d.receive(ctx)
		if recvErr != nil {
			return nil, 0, 0, 0, recvErr
		}
		pix, stride, width, height = p, s, w, h
		// The decoder needs this picture back before it takes another unit,
		// so the one in hand is the last it will give for it.
		if pix != nil {
			pix = append([]byte(nil), pix...)
			d.releaseHeld()
		}
		err = d.decoder.Send(ctx, packet)
	}
	if errors.Is(err, io.EOF) {
		return pix, stride, width, height, nil
	}
	if err != nil {
		return nil, 0, 0, 0, fmt.Errorf("h264: sending an access unit: %w", err)
	}
	p, s, w, h, err := d.receive(ctx)
	if err != nil {
		return nil, 0, 0, 0, err
	}
	if p != nil {
		pix, stride, width, height = p, s, w, h
	}
	return pix, stride, width, height, nil
}

// receive keeps the newest picture the decoder has in d.held and returns its
// pixels. Frames older than the newest one, which a reordering stream can
// deliver in the same call, are released unread: a remote desktop shows the
// latest picture, not every intermediate one.
func (d *h264Decoder) receive(ctx context.Context) ([]byte, int, int, int, error) {
	var pix []byte
	var stride, width, height int
	for {
		frame, err := d.decoder.Receive(ctx)
		if errors.Is(err, hwmediacodec.ErrAgain) || errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, 0, 0, 0, fmt.Errorf("h264: receiving a picture: %w", err)
		}
		if len(frame.Planes) == 0 || len(frame.Planes[0]) == 0 || len(frame.Strides) == 0 || frame.Width <= 0 || frame.Height <= 0 {
			frame.Release()
			continue
		}
		stride = frame.Strides[0]
		if stride < frame.Width*4 {
			frame.Release()
			return nil, 0, 0, 0, fmt.Errorf("h264: picture stride %d is narrower than %d pixels", stride, frame.Width)
		}
		need := stride * frame.Height
		if len(frame.Planes[0]) < need {
			frame.Release()
			return nil, 0, 0, 0, fmt.Errorf("h264: picture plane holds %d bytes, need %d", len(frame.Planes[0]), need)
		}
		d.releaseHeld()
		d.held = frame
		pix, width, height = frame.Planes[0][:need], frame.Width, frame.Height
	}
	return pix, stride, width, height, nil
}

// Close releases the platform decoder.
func (d *h264Decoder) Close() {
	d.releaseHeld()
	_ = d.decoder.Close()
}
