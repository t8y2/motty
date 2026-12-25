// Package egfx implements the RDPGFX Graphics Pipeline Extension (MS-RDPEGFX).
//
// RDPGFX provides modern display codec support over a dynamic virtual channel,
// including RemoteFX (CAVIDEO), ClearCodec, RemoteFX progressive, Planar and
// Uncompressed pixel formats. All server data arrives wrapped in ZGFX
// compression.
package egfx

import (
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"log/slog"
	"sync"
	"time"

	"motty/internal/rdpcore/protocol/rfx"
	"motty/internal/rdpcore/protocol/rle"
	"motty/internal/rdpcore/protocol/zgfx"
	sloghex "motty/internal/rdpcore/util"
)

// levelTrace is a custom log level below Debug for very verbose diagnostics.
const levelTrace = slog.LevelDebug - 4

// ChannelName is the dynamic virtual channel name for RDPGFX.
const ChannelName = "Microsoft::Windows::RDS::Graphics"

// PDU command IDs (MS-RDPEGFX 2.2.2).
const (
	CmdWireToSurface1           = 0x0001
	CmdWireToSurface2           = 0x0002
	CmdDeleteEncodingCtx        = 0x0003
	CmdSolidFill                = 0x0004
	CmdSurfaceToSurface         = 0x0005
	CmdSurfaceToCache           = 0x0006
	CmdCacheToSurface           = 0x0007
	CmdEvictCacheEntry          = 0x0008
	CmdCreateSurface            = 0x0009
	CmdDeleteSurface            = 0x000A
	CmdStartFrame               = 0x000B
	CmdEndFrame                 = 0x000C
	CmdFrameAcknowledge         = 0x000D
	CmdResetGraphics            = 0x000E
	CmdMapSurfaceToOutput       = 0x000F
	CmdCapsAdvertise            = 0x0012
	CmdCapsConfirm              = 0x0013
	CmdMapSurfaceToWindow       = 0x0015
	CmdQoEFrameAcknowledge      = 0x0016 // MS-RDPEGFX 2.2.3.2 (v10+)
	CmdMapSurfaceToScaledOutput = 0x0017
)

// Codec IDs (MS-RDPEGFX 2.2.2.1).
const (
	CodecUncompressed = 0x0000
	CodecRemoteFX     = 0x0003 // CAVIDEO
	CodecClearCodec   = 0x0008
	CodecProgressive  = 0x0009 // CAPROGRESSIVE (RemoteFX Progressive, v8.1+)
	CodecPlanar       = 0x000A
	CodecAVC420       = 0x000B
	CodecAlpha        = 0x000C
	CodecAVC444       = 0x000E
	CodecAVC444v2     = 0x000F
)

// Pixel formats.
const (
	PixelFormatXRGB8888 = 0x20
	PixelFormatARGB8888 = 0x21
)

// Capability versions.
const (
	CapVersion8   = 0x00080004
	CapVersion81  = 0x00080105
	CapVersion10  = 0x000A0002
	CapVersion101 = 0x000A0100
	CapVersion102 = 0x000A0200
	CapVersion103 = 0x000A0301
	CapVersion104 = 0x000A0400
	CapVersion105 = 0x000A0502
	CapVersion106 = 0x000A0600
	CapVersion107 = 0x000A0701
)

// Capability flags.
const (
	FlagThinsClient   = 0x00000001
	FlagSmallCache    = 0x00000002
	FlagAVC420Enabled = 0x00000010 // v8.1: enable AVC420
	FlagAVCDisabled   = 0x00000020
	FlagAVCThinclient = 0x00000040 // v10.3+: thin client AVC
)

// ClearCodecDecoder is the interface for a ClearCodec decoder.
type ClearCodecDecoder interface {
	Decompress(dst []byte, width, height int, src []byte) ([]byte, error)
	ResetState() // reset sequence number on ResetGraphics (MS-RDPEGFX 3.1.8.1.1)
}

// H264YUV420 is one decoded picture as YUV 4:2:0 planes in NV12 layout: the
// full-resolution luma plane Y, then the half-resolution chroma plane UV with
// U and V interleaved (MS-RDPEGFX 3.3.8.3). Rows are Stride bytes apart and
// the slices are valid until the decoder's next Decode, DecodeYUV420 or Close.
type H264YUV420 struct {
	Y, UV             []byte
	YStride, UVStride int
	Width, Height     int
}

// H264Decoder decodes the H.264 stream of one AVC surface. A surface carries a
// continuous stream with its own parameter sets and reference pictures, so the
// handler keeps one decoder per surface. The implementation owns the platform
// decoder: this package only parses the wire format and blits the picture.
type H264Decoder interface {
	// Decode feeds one Annex B access unit and returns the picture it
	// produced, if any, as top-down RGBA 32bpp with rows stride bytes apart.
	// The slice belongs to the decoder and stays valid until the next Decode
	// call. A nil slice, or a zero width or height, means the unit produced no
	// picture yet.
	Decode(accessUnit []byte) (pix []byte, stride, width, height int, err error)
	// DecodeYUV420 feeds one Annex B access unit and returns the picture it
	// produced as YUV 4:2:0 planes for AVC444 combination. ok is false when
	// the unit produced no picture yet. The slices belong to the decoder and
	// stay valid until the next Decode or DecodeYUV420 call.
	DecodeYUV420(accessUnit []byte) (picture H264YUV420, ok bool, err error)
	// Close releases the decoder's resources.
	Close()
}

// H264DecoderFactory creates the decoder of one AVC surface.
type H264DecoderFactory func() (H264Decoder, error)

// H264Texture is a shared GPU texture a surface's AVC decoder draws pictures
// into. ID and Handle identify the texture; Version increases each time a
// picture is drawn.
type H264Texture struct {
	ID      uint64
	Handle  uintptr
	Width   int
	Height  int
	Version uint32
}

// H264TextureDecoder decodes the AVC stream of one surface into a persistent
// shared GPU texture the size of the surface. Decode draws the decoded picture
// into the destination, clipped to the AVC420 region mask in surface
// coordinates (MS-RDPEGFX 2.2.4.4). The mask may be empty for a full
// destination update. Decode returns the exact rectangles written by the
// output samples, valid until the next Decode. ok is false without output.
type H264TextureDecoder interface {
	Decode(accessUnit []byte, x, y, width, height int, mask []H264Region) (texture H264Texture, updated []image.Rectangle, ok bool, err error)
	Close()
}

// H264TextureReader is a texture decoder that can copy pixels of its current
// surface back to memory. The graphics handler uses it when an EGFX operation
// reads surface pixels that the GPU texture still supplies.
type H264TextureReader interface {
	ReadPixels(dst []byte, x, y, width, height int) error
}

// H264TextureDecoderFactory creates the GPU decoder of one AVC surface of the
// given surface size.
type H264TextureDecoderFactory func(surfaceWidth, surfaceHeight int) (H264TextureDecoder, error)

// H264TextureUpdate tells the display that an AVC surface's shared texture was
// updated. OutputX and OutputY are the surface's screen-space origin;
// SurfaceWidth and SurfaceHeight its size. DirtyX, DirtyY, DirtyWidth and
// DirtyHeight are the refreshed rectangle in screen coordinates.
type H264TextureUpdate struct {
	SurfaceID     uint16
	Texture       H264Texture
	OutputX       int
	OutputY       int
	SurfaceWidth  int
	SurfaceHeight int
	DirtyX        int
	DirtyY        int
	DirtyWidth    int
	DirtyHeight   int
}

// maxH264Decoders bounds the hardware decoders one session holds. A server
// normally paints the desktop on one AVC surface and may add one per monitor;
// each decoder keeps reference pictures and device buffers, so a server that
// named hundreds of AVC surfaces must not make the client open one for each.
const maxH264Decoders = 8

// maxTextureRuntimeErrors is how many GPU decode or readback failures in a row
// a surface may have before it stays on the CPU decoder. One failure is
// usually transient (a device reset, a slot readback that collided with a
// frame): closing that decoder and opening a fresh one on the next picture
// keeps the fast shared-texture path. Demoting the surface on the first
// failure would leave a 4K desktop decoding on the CPU for the rest of the
// session, and the fresh CPU decoder cannot read the mid-stream P-frames that
// follow, so the picture stays black until the server sends a keyframe.
const maxTextureRuntimeErrors = 3

// H264Region describes a quality region for an H.264 frame (MS-RDPEGFX 2.2.4.4).
type H264Region struct {
	Left, Top, Right, Bottom uint16
	QPVal, QualityVal        byte
}

// H264Frame carries H.264 NAL data and metadata for decoding.
type H264Frame struct {
	SurfaceID                    uint16
	CodecMode                    byte // 0=AVC420, 1=AVC444-luma, 2=AVC444-chroma
	AVC444v2                     bool // true when codec is RDPGFX_CODECID_AVC444v2 (chroma packing differs)
	Left, Top, Right, Bottom     int  // destRect from WireToSurface1
	OutputOriginX, OutputOriginY int  // screen-space origin from MapSurfaceToOutput
	Regions                      []H264Region
	NALData                      []byte
}

// Surface represents an RDPGFX surface (top-down RGBA 32bpp).
type Surface struct {
	ID     uint16
	Width  uint16
	Height uint16
	Data   []byte // top-down RGBA 32bpp pixel buffer
}

// cacheEntry stores a cached bitmap for SurfaceToCache/CacheToSurface.
type cacheEntry struct {
	data   []byte // top-down RGBA pixels
	width  int
	height int
}

// maxSurfaceBytes bounds the pixel buffers the server can make the client hold
// in surfaces.
//
// Every surface is sized from numbers the server chooses, and MS-RDPEGFX
// carries them in 16 bits: a 20-byte CreateSurface PDU can name a surface of
// 60471 by 12338 pixels, which is 2.8 GiB, and 256 surfaces fit in the count
// limit. The session frame buffer tops out at 7680x7680 (236 MiB, see
// maxSize in internal/desktop/rdp), and a surface may be larger than the output
// it is scaled into, so the budget admits a few of those and no more.
const maxSurfaceBytes = 512 << 20

// maxCacheBytes is the bitmap cache ceiling of a client that did not ask for a
// small cache: MS-RDPEGFX 3.3.1.4 makes it 100 MB, and a conforming client
// drops a connection that exceeds it. This client evicts entries instead. The
// cache has its own budget: sharing the surface budget let one session hold
// 512 MB of cache alone.
const maxCacheBytes = 100 << 20

// maxSmallCacheBytes is the ceiling of a client that asked for a small cache:
// MS-RDPEGFX 2.2.3.1 constrains the bitmap cache to 16 MB when the client
// advertises RDPGFX_CAPS_FLAG_SMALL_CACHE.
const maxSmallCacheBytes = 16 << 20

// maxCacheEntries bounds how many bitmaps the cache holds: the server picks the
// slots, and each entry is a copy of a surface region.
const maxCacheEntries = 8192

// dirtyRect represents a single dirty rectangle on a surface.
type dirtyRect struct {
	surfID                   uint16
	left, top, right, bottom int
}

// frameOp is one display update accumulated during a frame: a CPU bitmap
// rectangle or a shared GPU texture update, in the order the server sent them.
type frameOp struct {
	texture       bool
	rect          dirtyRect
	textureUpdate H264TextureUpdate
}

// Handler manages RDPGFX protocol state.
type Handler struct {
	log             *slog.Logger
	sendFn          func([]byte) error
	zgfx            zgfx.Decompressor
	clearcodec      ClearCodecDecoder
	surfaces        map[uint16]*Surface
	outputMap       map[uint16][2]int      // surfaceID → (screenX, screenY)
	cache           map[uint16]*cacheEntry // slot → cached bitmap
	surfaceBytes    int                    // surfaces, see maxSurfaceBytes
	cacheBytes      int                    // cache entries, see maxCacheBytes
	cacheLimit      int                    // cache ceiling, see maxCacheBytes
	framesDecoded   uint32
	curFrameID      uint32
	onBitmap        func(surfID uint16, x, y, w, h int, data []byte)
	onStridedBitmap func(surfID uint16, x, y, w, h int, data []byte, stride int) // strided surface data
	onResetGraphics func(w, h int)
	onBeginPaint    func()           // called before EndFrame flush loop
	onEndPaint      func()           // called after EndFrame flush loop
	onH264Frame     func(*H264Frame) // H.264 pass-through callback
	onH264Texture   func(H264TextureUpdate)
	onH264Drop      func(surfaceID uint16)
	progressive     *rfx.Decoder         // RemoteFX Progressive codec decoder
	remotefx        *rfx.RemoteFXDecoder // RemoteFX (CAVIDEO) codec decoder
	avcEnabled      bool                 // advertise AVC support in CAPS_ADVERTISE

	// H.264 decode path. h264Factory is nil when the caller wants raw frames
	// (OnH264Frame) or no AVC at all. h264Mu serializes Decode against Close,
	// which may arrive on the owner's goroutine while the receive goroutine
	// still decodes a PDU.
	h264Factory         H264DecoderFactory
	h264Decoders        map[uint16]H264Decoder
	h264AuxDecoders     map[uint16]H264Decoder
	h264AuxFailed       map[uint16]struct{}
	h264Failed          map[uint16]struct{}
	h264TextureFactory  H264TextureDecoderFactory
	h264TextureDecoders map[uint16]H264TextureDecoder
	h264TextureFailed   map[uint16]struct{}
	h264TextureErrors   map[uint16]int
	h264ReadbackErrors  map[uint16]int
	h264TextureActive   map[uint16]bool
	// avc444Frames is the combined YUV 4:4:4 picture of each AVC444 surface,
	// kept between updates because luma-only and chroma-only updates each
	// carry one view. Guarded by h264Mu and charged to the surface budget.
	avc444Frames    map[uint16]*yuv444Frame
	h264Mu          sync.Mutex
	h264Closed      bool
	h264LimitWarned bool
	avc444Warned    bool

	// textureRegions is the part of each surface still supplied by its GPU
	// texture rather than CPU updates, in surface coordinates. textureRegionMu
	// is separate from h264Mu because CPU codec paths carve it while holding
	// h264Mu.
	textureRegionMu sync.Mutex
	textureRegions  map[uint16][]avcRect
	// textureReadBuf is the scratch of syncSurfacePixels, guarded by h264Mu.
	textureReadBuf []byte

	// Negotiated cap version from CAPS_CONFIRM. Used to gate v10+ features
	// like RDPGFX_QOE_FRAME_ACKNOWLEDGE_PDU. Zero until caps are confirmed.
	negotiatedCapVersion uint32
	// Wall-clock millisecond timestamp captured at handleStartFrame. Used
	// as the timestamp field of the QoE ack and to compute timeDiffSE.
	frameStartMs int64

	// Frame batching: accumulate individual dirty rects during
	// StartFrame..EndFrame and emit each independently at EndFrame.
	// Per-rect (not bounding-box) tracking prevents inflation when
	// unrelated regions are updated in the same frame.
	inFrame   bool
	frameOps  []frameOp
	frameH264 []*H264Frame // H.264 frames batched during StartFrame..EndFrame
	// frameProgressiveTiles is the set of tiles decoded in this frame. A region
	// split over several PDUs reuses these tiles, never tiles from an older frame.
	frameProgressiveTiles map[uint16]map[[2]int]struct{}

	// Asynchronous frame ACK — decouples ACK sending from writeMu
	// contention so the receive goroutine isn't blocked waiting to write.
	ackCh chan []byte
	done  chan struct{} // closed by Close() to stop the ack goroutine

	// Reusable buffers
	decompBuf   []byte // ZGFX decompression output
	codecBuf    []byte // codec decompression output
	callbackBuf []byte // reusable buffer for onBitmap callback data

}

// NewHandler creates an RDPGFX handler.
// sendFn is called to write data on the RDPGFX dynamic virtual channel.
func NewHandler(sendFn func([]byte) error, log *slog.Logger) *Handler {
	h := &Handler{
		log:                   log,
		sendFn:                sendFn,
		surfaces:              make(map[uint16]*Surface),
		outputMap:             make(map[uint16][2]int),
		cache:                 make(map[uint16]*cacheEntry),
		cacheLimit:            maxCacheBytes,
		h264TextureActive:     make(map[uint16]bool),
		progressive:           rfx.NewDecoder(log),
		remotefx:              rfx.NewRemoteFXDecoder(log),
		frameProgressiveTiles: make(map[uint16]map[[2]int]struct{}),
		ackCh:                 make(chan []byte, 32),
		done:                  make(chan struct{}),
	}
	// Send frame ACKs asynchronously — decoupled from writeMu so the
	// receive goroutine isn't blocked waiting for a write slot.
	go func() {
		for {
			select {
			case buf := <-h.ackCh:
				if err := h.sendFn(buf); err != nil {
					h.log.LogAttrs(context.Background(), slog.LevelError, "failed to send frame ack", slog.Any("err", err))
					return
				}
			case <-h.done:
				return
			}
		}
	}()
	return h
}

// Close stops the background ACK goroutine and releases resources.
// Must be called when the handler is no longer needed (e.g. on disconnect).
func (h *Handler) Close() {
	h.h264Mu.Lock()
	var dropped []uint16
	if !h.h264Closed {
		h.h264Closed = true
		for _, dec := range h.h264Decoders {
			dec.Close()
		}
		for _, dec := range h.h264AuxDecoders {
			dec.Close()
		}
		for id, dec := range h.h264TextureDecoders {
			dec.Close()
			if h.h264TextureActive[id] {
				dropped = append(dropped, id)
			}
		}
		clear(h.h264Decoders)
		clear(h.h264AuxDecoders)
		clear(h.h264AuxFailed)
		clear(h.h264Failed)
		clear(h.h264TextureDecoders)
		clear(h.h264TextureFailed)
		clear(h.h264TextureErrors)
		clear(h.h264ReadbackErrors)
		clear(h.h264TextureActive)
		clear(h.avc444Frames)
		h.avc444Frames = nil
		h.clearAllTextureRegions()
	}
	h.h264Mu.Unlock()
	if h.onH264Drop != nil {
		for _, id := range dropped {
			h.onH264Drop(id)
		}
	}
	select {
	case <-h.done:
	default:
		close(h.done)
	}
}

// fitsSurfaceBytes reports whether n more pixel bytes fit in the surface budget.
func (h *Handler) fitsSurfaceBytes(n int) bool {
	return n >= 0 && h.surfaceBytes+n <= maxSurfaceBytes
}

// giveSurfaceBytes returns a surface buffer to the budget when it is dropped.
func (h *Handler) giveSurfaceBytes(n int) {
	h.surfaceBytes -= n
	if h.surfaceBytes < 0 {
		h.surfaceBytes = 0
	}
}

// fitsCacheBytes reports whether n more pixel bytes fit in the cache budget.
func (h *Handler) fitsCacheBytes(n int) bool {
	return n >= 0 && h.cacheBytes+n <= h.cacheLimit
}

// giveCacheBytes returns a cache entry to the budget when it is dropped.
func (h *Handler) giveCacheBytes(n int) {
	h.cacheBytes -= n
	if h.cacheBytes < 0 {
		h.cacheBytes = 0
	}
}

// rectInside reports whether a rectangle named by a PDU lies within its
// surface. The client sizes buffers from the rectangle, so one the server
// placed outside its own surface must be refused rather than trusted.
func rectInside(s *Surface, left, top, right, bottom int) bool {
	return s != nil && left >= 0 && top >= 0 && left < right && top < bottom &&
		right <= int(s.Width) && bottom <= int(s.Height)
}

// SetClearCodecDecoder sets the ClearCodec decoder used for CodecClearCodec payloads.
func (h *Handler) SetClearCodecDecoder(d ClearCodecDecoder) {
	h.clearcodec = d
}

// OnBitmap sets the callback for bitmap updates.
// Data is top-down RGBA 32bpp for the given surface rectangle.
func (h *Handler) OnBitmap(fn func(surfID uint16, x, y, w, h int, data []byte)) {
	h.onBitmap = fn
}

// OnStridedBitmap sets the callback for strided bitmap updates.
// Data points directly into the surface buffer with the given stride (bytes per row).
// This avoids an intermediate copy compared to OnBitmap.
func (h *Handler) OnStridedBitmap(fn func(surfID uint16, x, y, w, h int, data []byte, stride int)) {
	h.onStridedBitmap = fn
}

// OnResetGraphics sets the callback for graphics reset (resolution change).
func (h *Handler) OnResetGraphics(fn func(w, h int)) {
	h.onResetGraphics = fn
}

// OnBeginPaint sets the callback invoked before the EndFrame flush loop.
// The display can use this to acquire a lock so all per-rect emissions
// within a single frame are applied atomically.
func (h *Handler) OnBeginPaint(fn func()) {
	h.onBeginPaint = fn
}

// OnEndPaint sets the callback invoked after the EndFrame flush loop.
func (h *Handler) OnEndPaint(fn func()) {
	h.onEndPaint = fn
}

// OnH264Frame sets the callback for H.264 pass-through frames.
// When set, AVC420/AVC444 data is forwarded as raw NAL units instead of decoded.
func (h *Handler) OnH264Frame(fn func(*H264Frame)) {
	h.onH264Frame = fn
}

// SetAVCEnabled controls whether AVC (H.264) codecs are advertised in CAPS_ADVERTISE.
func (h *Handler) SetAVCEnabled(v bool) {
	h.avcEnabled = v
}

// SetH264DecoderFactory installs the platform decoder a session uses for AVC
// surfaces. It decodes AVC420 to RGBA and the YUV 4:2:0 views of AVC444 to
// NV12, which lets the session advertise AVC444/AVC444v2 as well. Without
// one, AVC frames are passed through to OnH264Frame, and a session that has
// neither asks the server for no H.264.
func (h *Handler) SetH264DecoderFactory(factory H264DecoderFactory) {
	h.h264Factory = factory
}

// SetH264TextureDecoderFactory installs the GPU decoder that draws AVC420
// pictures into a shared surface texture instead of blitting CPU pixels. When
// both factories are set this one is tried first; a surface whose GPU decoder
// cannot be created falls back to the CPU decoder factory. AVC444 pictures
// always use the CPU decoder factory and drop the surface's texture layer.
func (h *Handler) SetH264TextureDecoderFactory(factory H264TextureDecoderFactory) {
	h.h264TextureFactory = factory
}

// OnH264Texture sets the callback for surface texture updates decoded on the
// GPU. The callback runs in PDU order with OnBitmap/OnStridedBitmap updates of
// the same frame.
func (h *Handler) OnH264Texture(fn func(H264TextureUpdate)) {
	h.onH264Texture = fn
}

// OnH264Drop sets the callback that tells the display a surface's GPU texture
// layer no longer exists (the surface was deleted or recreated, or its decoder
// closed or failed).
func (h *Handler) OnH264Drop(fn func(surfaceID uint16)) {
	h.onH264Drop = fn
}

// hasH264Decoder reports whether a built-in AVC decoder (CPU or GPU) is set.
func (h *Handler) hasH264Decoder() bool {
	return h.h264Factory != nil || h.h264TextureFactory != nil
}

// decodeAVC420 decodes one AVC420 access unit into its surface. With a GPU
// texture decoder the picture stays on the GPU; otherwise it is decoded to
// pixels and blitted into the surface so it takes the same surface-to-output
// and dirty-rectangle path as every other codec.
func (h *Handler) decodeAVC420(surfID uint16, left, top, right, bottom int, regions []H264Region, accessUnit []byte) {
	surf := h.surfaces[surfID]
	if surf == nil || len(accessUnit) == 0 {
		return
	}
	if h.h264TextureFactory != nil {
		h.decodeAVC420Texture(surfID, surf, left, top, right, bottom, regions, accessUnit)
		return
	}
	h.decodeAVC420CPU(surfID, left, top, right, bottom, regions, accessUnit)
}

// decodeAVC420Texture decodes one AVC420 access unit with the surface's GPU
// texture decoder and reports the refreshed texture rectangle.
func (h *Handler) decodeAVC420Texture(surfID uint16, surf *Surface, left, top, right, bottom int, regions []H264Region, accessUnit []byte) {
	h.h264Mu.Lock()
	if h.h264Closed {
		h.h264Mu.Unlock()
		return
	}
	if _, failed := h.h264TextureFailed[surfID]; failed {
		cpu := h.h264Factory
		h.h264Mu.Unlock()
		if cpu != nil {
			h.decodeAVC420CPU(surfID, left, top, right, bottom, regions, accessUnit)
		}
		return
	}
	dec := h.h264TextureDecoders[surfID]
	if dec == nil {
		if h.h264DecoderCountLocked() >= maxH264Decoders {
			if !h.h264LimitWarned {
				h.h264LimitWarned = true
				h.log.LogAttrs(context.Background(), slog.LevelWarn, "too many AVC surfaces, dropping H.264 picture data",
					slog.Int("surfaceId", int(surfID)), slog.Int("limit", maxH264Decoders))
			}
			h.h264Mu.Unlock()
			return
		}
		var err error
		dec, err = h.h264TextureFactory(int(surf.Width), int(surf.Height))
		if err != nil {
			if h.h264TextureFailed == nil {
				h.h264TextureFailed = make(map[uint16]struct{})
			}
			h.h264TextureFailed[surfID] = struct{}{}
			h.log.LogAttrs(context.Background(), slog.LevelError, "cannot create a GPU H.264 decoder for the surface",
				slog.Int("surfaceId", int(surfID)), slog.Any("err", err))
			cpu := h.h264Factory
			h.h264Mu.Unlock()
			if cpu != nil {
				h.decodeAVC420CPU(surfID, left, top, right, bottom, regions, accessUnit)
			}
			return
		}
		if h.h264TextureDecoders == nil {
			h.h264TextureDecoders = make(map[uint16]H264TextureDecoder)
		}
		h.h264TextureDecoders[surfID] = dec
	}
	texture, updated, ok, err := dec.Decode(accessUnit, left, top, right-left, bottom-top, regions)
	if err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "GPU H.264 decode error",
			slog.Int("surfaceId", int(surfID)), slog.Any("err", err))
		dec.Close()
		delete(h.h264TextureDecoders, surfID)
		dropped := h.h264TextureActive[surfID]
		delete(h.h264TextureActive, surfID)
		h.clearTextureRegion(surfID)
		cpu := h.h264Factory
		h.noteTextureFailureLocked(surfID, &h.h264TextureErrors, cpu != nil)
		h.h264Mu.Unlock()
		if dropped && h.onH264Drop != nil {
			h.onH264Drop(surfID)
		}
		if cpu != nil {
			h.decodeAVC420CPU(surfID, left, top, right, bottom, regions, accessUnit)
		}
		return
	}
	if !ok || texture.ID == 0 || texture.Handle == 0 || len(updated) == 0 {
		h.h264Mu.Unlock()
		return
	}
	// Use the decoder's output mask, not the input's: it may have drained a
	// delayed picture. The renderer and cache reads must agree on every hole.
	bounds := image.Rect(0, 0, int(surf.Width), int(surf.Height))
	for _, r := range updated {
		r = r.Intersect(bounds)
		if !r.Empty() {
			h.setTextureRegion(surfID, avcRect{r.Min.X, r.Min.Y, r.Max.X, r.Max.Y})
		}
	}
	delete(h.h264TextureErrors, surfID)
	h.h264TextureActive[surfID] = true
	h.h264Mu.Unlock()

	origin := h.outputMap[surfID]
	for _, r := range updated {
		r = r.Intersect(bounds)
		if r.Empty() {
			continue
		}
		update := H264TextureUpdate{
			SurfaceID: surfID, Texture: texture,
			OutputX: origin[0], OutputY: origin[1],
			SurfaceWidth: int(surf.Width), SurfaceHeight: int(surf.Height),
			DirtyX: origin[0] + r.Min.X, DirtyY: origin[1] + r.Min.Y,
			DirtyWidth: r.Dx(), DirtyHeight: r.Dy(),
		}
		if h.inFrame {
			h.frameOps = append(h.frameOps, frameOp{texture: true, textureUpdate: update})
		} else if h.onH264Texture != nil {
			h.onH264Texture(update)
		}
	}
}

// decodeAVC420CPU decodes one AVC420 access unit and blits the picture into its
// surface, so the picture takes the same surface-to-output and dirty-rectangle
// path as every other codec.
func (h *Handler) decodeAVC420CPU(surfID uint16, left, top, right, bottom int, regions []H264Region, accessUnit []byte) {
	surf := h.surfaces[surfID]
	if surf == nil || len(accessUnit) == 0 {
		return
	}
	h.h264Mu.Lock()
	defer h.h264Mu.Unlock()
	if h.h264Closed {
		return
	}
	dec := h.h264Decoder(surfID)
	if dec == nil {
		return
	}
	pix, stride, width, height, err := dec.Decode(accessUnit)
	if err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "H.264 decode error",
			slog.Int("surfaceId", int(surfID)), slog.Any("err", err))
		// A stream that went wrong is restarted with the next IDR: a new
		// decoder has no reference pictures from the failed one.
		h.dropH264Decoder(surfID)
		return
	}
	if width <= 0 || height <= 0 || len(pix) == 0 {
		return
	}
	// A picture reaching the destination rectangle's far edge is addressed in
	// surface coordinates (MS-RDPEGFX 2.2.4.4): the encoder codes the whole
	// surface and the PDU names the part that changed, so the rectangle is
	// read from the picture where it lies. Anything smaller can only be the
	// rectangle's own content and is placed at its top-left corner.
	if stride < width*4 || len(pix) < stride*height {
		h.log.LogAttrs(context.Background(), slog.LevelError, "H.264 picture buffer too short",
			slog.Int("stride", stride), slog.Int("width", width), slog.Int("height", height), slog.Int("bytes", len(pix)))
		return
	}
	dest := clipRect(left, top, right, bottom, int(surf.Width), int(surf.Height))
	originX, originY := 0, 0
	if width < right || height < bottom {
		originX, originY = left, top
		h.log.LogAttrs(context.Background(), slog.LevelDebug, "H.264 picture is local to its destination rectangle",
			slog.Int("surfaceId", int(surfID)), slog.Int("width", width), slog.Int("height", height),
			slog.Int("destWidth", right-left), slog.Int("destHeight", bottom-top))
	}
	// Placement chooses the source coordinates. The surface-space mask
	// applies independently, including after a GPU failure on this picture.
	if len(regions) == 0 {
		h.blitAVCRect(surfID, surf, pix, stride, width, height, originX, originY, dest)
		return
	}
	for _, r := range regions {
		rect := intersectAvc(dest, avcRect{int(r.Left), int(r.Top), int(r.Right), int(r.Bottom)})
		h.blitAVCRect(surfID, surf, pix, stride, width, height, originX, originY, rect)
	}
}

// avcRect is a half-open rectangle in surface coordinates.
type avcRect struct{ left, top, right, bottom int }

// clipRect limits a rectangle to [0,maxX) x [0,maxY).
func clipRect(left, top, right, bottom, maxX, maxY int) avcRect {
	return avcRect{max(left, 0), max(top, 0), min(right, maxX), min(bottom, maxY)}
}

// avcEmpty reports whether r covers nothing.
func (r avcRect) empty() bool { return r.right <= r.left || r.bottom <= r.top }

// intersectAvc returns the intersection of two rectangles.
func intersectAvc(a, b avcRect) avcRect {
	if b.left > a.left {
		a.left = b.left
	}
	if b.top > a.top {
		a.top = b.top
	}
	if b.right < a.right {
		a.right = b.right
	}
	if b.bottom < a.bottom {
		a.bottom = b.bottom
	}
	if a.empty() {
		return avcRect{}
	}
	return a
}

// setTextureRegion records that updated now comes from the GPU texture,
// removing any older covered parts.
func (h *Handler) setTextureRegion(surfID uint16, updated avcRect) {
	if updated.empty() {
		return
	}
	h.textureRegionMu.Lock()
	defer h.textureRegionMu.Unlock()
	if h.textureRegions == nil {
		h.textureRegions = make(map[uint16][]avcRect)
	}
	regions := subtractAvcRects(h.textureRegions[surfID], updated)
	regions = append(regions, updated)
	h.textureRegions[surfID] = regions
}

// carveTextureRegion removes rect from the surface's GPU-visible regions after
// a CPU update overwrote it.
func (h *Handler) carveTextureRegion(surfID uint16, cut avcRect) {
	if cut.empty() {
		return
	}
	h.textureRegionMu.Lock()
	defer h.textureRegionMu.Unlock()
	if len(h.textureRegions) == 0 {
		return
	}
	regions, ok := h.textureRegions[surfID]
	if !ok {
		return
	}
	regions = subtractAvcRects(regions, cut)
	if len(regions) == 0 {
		delete(h.textureRegions, surfID)
	} else {
		h.textureRegions[surfID] = regions
	}
}

func (h *Handler) clearTextureRegion(surfID uint16) {
	h.textureRegionMu.Lock()
	delete(h.textureRegions, surfID)
	h.textureRegionMu.Unlock()
}

func (h *Handler) clearAllTextureRegions() {
	h.textureRegionMu.Lock()
	clear(h.textureRegions)
	h.textureRegionMu.Unlock()
}

// textureRegionsOf returns a copy of the surface's GPU-visible regions.
func (h *Handler) textureRegionsOf(surfID uint16) []avcRect {
	h.textureRegionMu.Lock()
	defer h.textureRegionMu.Unlock()
	regions := h.textureRegions[surfID]
	if len(regions) == 0 {
		return nil
	}
	return append([]avcRect(nil), regions...)
}

// subtractAvcRects returns the pieces of each rectangle not covered by cut.
func subtractAvcRects(rects []avcRect, cut avcRect) []avcRect {
	if cut.empty() || len(rects) == 0 {
		return rects
	}
	// One rectangle can become four pieces, so the output is written to a slice
	// of its own: reusing rects' backing array would overwrite rects not yet read.
	out := make([]avcRect, 0, len(rects)+3)
	for _, r := range rects {
		overlap := intersectAvc(r, cut)
		if overlap.empty() {
			out = append(out, r)
			continue
		}
		if overlap.top > r.top {
			out = append(out, avcRect{r.left, r.top, r.right, overlap.top})
		}
		if overlap.bottom < r.bottom {
			out = append(out, avcRect{r.left, overlap.bottom, r.right, r.bottom})
		}
		if overlap.left > r.left {
			out = append(out, avcRect{r.left, overlap.top, overlap.left, overlap.bottom})
		}
		if overlap.right < r.right {
			out = append(out, avcRect{overlap.right, overlap.top, r.right, overlap.bottom})
		}
	}
	return out
}

// syncSurfacePixels fills surf.Data with the pixels its GPU texture still
// supplies inside rect, leaving CPU-updated pixels as they are. It reports
// false when the GPU texture supplies part of rect and cannot be read back;
// the caller then skips the CPU operation and drops the GPU layer.
func (h *Handler) syncSurfacePixels(surfID uint16, surf *Surface, rect avcRect) bool {
	rect = clipRect(rect.left, rect.top, rect.right, rect.bottom, int(surf.Width), int(surf.Height))
	if rect.empty() {
		return true
	}
	regions := h.textureRegionsOf(surfID)
	needs := false
	for _, r := range regions {
		if !intersectAvc(r, rect).empty() {
			needs = true
			break
		}
	}
	if !needs {
		return true
	}
	h.h264Mu.Lock()
	dec := h.h264TextureDecoders[surfID]
	reader, ok := dec.(H264TextureReader)
	if dec == nil || !ok {
		h.h264Mu.Unlock()
		return false
	}
	w, hh := rect.right-rect.left, rect.bottom-rect.top
	need := w * hh * 4
	if cap(h.textureReadBuf) < need {
		h.textureReadBuf = make([]byte, need)
	}
	buf := h.textureReadBuf[:need]
	err := reader.ReadPixels(buf, rect.left, rect.top, w, hh)
	if err == nil {
		delete(h.h264ReadbackErrors, surfID)
	}
	h.h264Mu.Unlock()
	if err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "cannot read back a GPU H.264 surface",
			slog.Int("surfaceId", int(surfID)), slog.Any("err", err))
		return false
	}
	rowBytes := w * 4
	for _, region := range regions {
		part := intersectAvc(region, rect)
		if part.empty() {
			continue
		}
		for y := part.top; y < part.bottom; y++ {
			srcOff := (y-rect.top)*rowBytes + (part.left-rect.left)*4
			dstOff := y*int(surf.Width)*4 + part.left*4
			copy(surf.Data[dstOff:dstOff+(part.right-part.left)*4], buf[srcOff:srcOff+(part.right-part.left)*4])
		}
	}
	return true
}

// noteTextureFailureLocked counts one runtime GPU decode or readback failure
// of surfID in counts and reports whether the surface has now failed often
// enough in a row to stay on the CPU decoder. Decode and readback failures are
// counted apart: a picture that decodes fine says nothing about whether the
// next readback works. Each counter is cleared by a success of its own kind.
// Without a CPU decoder there is nothing to fall back to, so the GPU path is
// always retried. The caller holds h264Mu.
func (h *Handler) noteTextureFailureLocked(surfID uint16, counts *map[uint16]int, cpu bool) bool {
	if *counts == nil {
		*counts = make(map[uint16]int)
	}
	(*counts)[surfID]++
	if !cpu || (*counts)[surfID] < maxTextureRuntimeErrors {
		return false
	}
	if h.h264TextureFailed == nil {
		h.h264TextureFailed = make(map[uint16]struct{})
	}
	h.h264TextureFailed[surfID] = struct{}{}
	return true
}

// abandonTextureLayer closes a surface's GPU decoder after ReadPixels failed
// and tells the display its GPU layer is gone. The next picture opens a fresh
// GPU decoder unless readback keeps failing; when it does, the surface moves to
// the CPU decoder for good.
func (h *Handler) abandonTextureLayer(surfID uint16) {
	h.h264Mu.Lock()
	if dec := h.h264TextureDecoders[surfID]; dec != nil {
		dec.Close()
		delete(h.h264TextureDecoders, surfID)
	}
	dropped := h.h264TextureActive[surfID]
	delete(h.h264TextureActive, surfID)
	h.noteTextureFailureLocked(surfID, &h.h264ReadbackErrors, h.h264Factory != nil)
	h.clearTextureRegion(surfID)
	h.h264Mu.Unlock()
	if dropped && h.onH264Drop != nil {
		h.onH264Drop(surfID)
	}
}

// blitAVCRect copies rect from the decoded picture into the surface. The
// picture's pixel for surface point (x, y) sits at (x-originX, y-originY).
func (h *Handler) blitAVCRect(surfID uint16, surf *Surface, pix []byte, stride, width, height, originX, originY int, rect avcRect) {
	x1, y1 := max(rect.left, originX), max(rect.top, originY)
	x2, y2 := min(rect.right, originX+width), min(rect.bottom, originY+height)
	if x2 <= x1 || y2 <= y1 {
		return
	}
	dstStride := int(surf.Width) * 4
	n := (x2 - x1) * 4
	for y := y1; y < y2; y++ {
		dstOff := y*dstStride + x1*4
		srcOff := (y-originY)*stride + (x1-originX)*4
		copy(surf.Data[dstOff:dstOff+n], pix[srcOff:srcOff+n])
	}
	h.notifyBitmap(surfID, x1, y1, x2-x1, y2-y1)
}

// h264DecoderCountLocked returns the total number of live H.264 decoders
// (main, auxiliary, and GPU texture). The caller holds h264Mu.
func (h *Handler) h264DecoderCountLocked() int {
	return len(h.h264Decoders) + len(h.h264AuxDecoders) + len(h.h264TextureDecoders)
}

// dropH264Decoder closes and forgets a surface's decoders. The caller holds
// h264Mu.
func (h *Handler) dropH264Decoder(surfID uint16) {
	if dec := h.h264Decoders[surfID]; dec != nil {
		dec.Close()
		delete(h.h264Decoders, surfID)
	}
	if dec := h.h264AuxDecoders[surfID]; dec != nil {
		dec.Close()
		delete(h.h264AuxDecoders, surfID)
	}
	// A restarted stream must be able to recreate the auxiliary decoder too;
	// otherwise one transient creation failure leaves the surface main-only
	// for the rest of its lifetime.
	delete(h.h264AuxFailed, surfID)
}

// h264Decoder returns the surface's decoder, creating it on first use. The
// caller holds h264Mu.
func (h *Handler) h264Decoder(surfID uint16) H264Decoder {
	if dec := h.h264Decoders[surfID]; dec != nil {
		return dec
	}
	if _, failed := h.h264Failed[surfID]; failed {
		return nil
	}
	if h.h264Factory == nil {
		return nil
	}
	if h.h264DecoderCountLocked() >= maxH264Decoders {
		if !h.h264LimitWarned {
			h.h264LimitWarned = true
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "too many AVC surfaces, dropping H.264 picture data",
				slog.Int("surfaceId", int(surfID)), slog.Int("limit", maxH264Decoders))
		}
		return nil
	}
	dec, err := h.h264Factory()
	if err != nil {
		if h.h264Failed == nil {
			h.h264Failed = make(map[uint16]struct{})
		}
		h.h264Failed[surfID] = struct{}{}
		h.log.LogAttrs(context.Background(), slog.LevelError, "cannot create an H.264 decoder for the surface",
			slog.Int("surfaceId", int(surfID)), slog.Any("err", err))
		return nil
	}
	if h.h264Decoders == nil {
		h.h264Decoders = make(map[uint16]H264Decoder)
	}
	h.h264Decoders[surfID] = dec
	return dec
}

// h264AuxDecoder returns the surface's AVC444 auxiliary view decoder,
// creating it on first use. Main (luma) and auxiliary (chroma) views are
// independent H.264 streams with their own reference frames and parameter sets.
// The caller holds h264Mu.
func (h *Handler) h264AuxDecoder(surfID uint16) H264Decoder {
	if dec := h.h264AuxDecoders[surfID]; dec != nil {
		return dec
	}
	if _, failed := h.h264AuxFailed[surfID]; failed {
		return nil
	}
	if h.h264Factory == nil {
		return nil
	}
	if h.h264DecoderCountLocked() >= maxH264Decoders {
		if !h.h264LimitWarned {
			h.h264LimitWarned = true
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "too many AVC surfaces, dropping H.264 picture data",
				slog.Int("surfaceId", int(surfID)), slog.Int("limit", maxH264Decoders))
		}
		return nil
	}
	dec, err := h.h264Factory()
	if err != nil {
		if h.h264AuxFailed == nil {
			h.h264AuxFailed = make(map[uint16]struct{})
		}
		h.h264AuxFailed[surfID] = struct{}{}
		h.log.LogAttrs(context.Background(), slog.LevelError, "cannot create an auxiliary H.264 decoder for the surface",
			slog.Int("surfaceId", int(surfID)), slog.Any("err", err))
		return nil
	}
	if h.h264AuxDecoders == nil {
		h.h264AuxDecoders = make(map[uint16]H264Decoder)
	}
	h.h264AuxDecoders[surfID] = dec
	return dec
}

// notifyBitmap records a display-dirty region. During a frame (between
// StartFrame and EndFrame), dirty rects are accumulated individually and
// flushed at EndFrame. Each rect is emitted independently, preventing
// bounding-box inflation when source and destination regions are far apart
// (MS-RDPEGFX 3.3.5 — per-rect invalidation). Outside of frames, the
// callback fires immediately so interactive updates are not delayed.
func (h *Handler) notifyBitmap(surfID uint16, x, y, w, hh int) {
	h.carveTextureRegion(surfID, avcRect{x, y, x + w, y + hh})
	if h.onBitmap == nil && h.onStridedBitmap == nil {
		return
	}
	r := x + w
	b := y + hh
	if !h.inFrame {
		h.emitBitmapRect(surfID, x, y, r, b)
		return
	}
	h.frameOps = append(h.frameOps, frameOp{rect: dirtyRect{surfID, x, y, r, b}})
}

// emitBitmapRect sends a rectangle of surface pixels to the display callback.
func (h *Handler) emitBitmapRect(surfID uint16, left, top, right, bottom int) {
	surf := h.surfaces[surfID]
	if surf == nil {
		return
	}
	// Clamp to surface bounds
	if right > int(surf.Width) {
		right = int(surf.Width)
	}
	if bottom > int(surf.Height) {
		bottom = int(surf.Height)
	}
	w := right - left
	hh := bottom - top
	if w <= 0 || hh <= 0 {
		return
	}
	origin := h.outputMap[surfID]
	dstStride := int(surf.Width) * 4

	// Strided path: pass surface data directly, no intermediate copy.
	if h.onStridedBitmap != nil {
		srcOff := top*dstStride + left*4
		h.onStridedBitmap(surfID, origin[0]+left, origin[1]+top, w, hh, surf.Data[srcOff:], dstStride)
	}

	// Legacy path: copy into contiguous buffer for callers that need it.
	if h.onBitmap != nil {
		rectSize := w * hh * 4
		if cap(h.callbackBuf) < rectSize {
			h.callbackBuf = make([]byte, rectSize)
		}
		h.callbackBuf = h.callbackBuf[:rectSize]
		for row := range hh {
			srcOff := (top+row)*dstStride + left*4
			copy(h.callbackBuf[row*w*4:(row+1)*w*4], surf.Data[srcOff:srcOff+w*4])
		}
		h.onBitmap(surfID, origin[0]+left, origin[1]+top, w, hh, h.callbackBuf)
	}
}

// Capability flags (MS-RDPEGFX 2.2.3).
const (
	CapsFlagAVCDisabled = 0x00000020 // No H.264 support (v10.0+)
)

// SendCapsAdvertise sends a CAPS_ADVERTISE PDU advertising supported RDPGFX versions.
// When the built-in H.264 decoder is active, v10.x without AVC_DISABLED advertises
// AVC444/AVC444v2 too (MS-RDPEGFX 2.2.3.3–2.2.3.10). A decoder from h264Factory can
// return the YUV planes AVC444 needs, so those versions are offered; a texture-only
// decoder (H264TextureDecoderFactory without H264DecoderFactory) decodes AVC420 only,
// and only v8.1 (with AVC420_ENABLED) and v8.0 are advertised. Otherwise v10.7
// through v8.0 are advertised (highest first), with AVC_DISABLED omitted on v10.x
// only when avcEnabled is set for raw H.264 pass-through.
//
// The v10.x-capable path never sets AVC420_ENABLED in the v8.1 set, even when
// H.264 is enabled. A server that tops out at RDPGFX 8.1 (Windows 8.1, Server
// 2012 R2) takes the flag as permission to encode frames in H.264 and ends the
// session with ERRINFO_GRAPHICS_SUBSYSTEM_FAILED (0x112F) when its server-side
// encoder fails, which Windows Server 2012 R2 does on virtual machines and for
// resolutions above its 2048-pixel limit. Current Windows mstsc does not request
// AVC420 in its v8.1 set either; servers that can use H.264 over EGFX negotiate
// one of the v10.x sets, whose flags stay AVC-enabled here.
func (h *Handler) SendCapsAdvertise() error {
	type capEntry struct {
		version uint32
		flags   uint32
	}

	var caps []capEntry
	// A CPU decoder also implements DecodeYUV420; a GPU texture decoder is
	// AVC420 only.
	yuv420 := h.avcEnabled && h.h264Factory != nil
	if h.avcEnabled && h.hasH264Decoder() && !yuv420 {
		// The GPU texture decoder decodes AVC420 only. Advertising v10.x
		// without CapsFlagAVCDisabled tells the server that AVC444/AVC444v2 is
		// supported, whereas v8.1 with FlagAVC420Enabled (MS-RDPEGFX 2.2.3.2)
		// negotiates AVC420 without AVC444.
		//
		// That version's flags must carry SMALL_CACHE or THINCLIENT next to
		// AVC420_ENABLED (MS-RDPEGFX 2.2.3.2). A Windows server that sees
		// AVC420_ENABLED alone confirms v8.0 instead of v8.1, which leaves the
		// session on the older graphics pipeline. THINCLIENT is not an option:
		// it requires the RemoteFX codec in place of the RemoteFX Progressive
		// codec, and this client decodes the progressive one.
		caps = []capEntry{
			{CapVersion81, FlagAVC420Enabled | FlagSmallCache},
			{CapVersion8, 0},
		}
	} else {
		v10flags := uint32(CapsFlagAVCDisabled)
		v103flags := uint32(CapsFlagAVCDisabled)
		v81flags := uint32(0)
		if h.avcEnabled {
			v10flags = 0 // omit AVC_DISABLED → server may send H.264 (AVC420/AVC444)
			v103flags = 0
			if yuv420 {
				// Signal preference for AVC444 on v10.3+ (MS-RDPEGFX 2.2.3.6-2.2.3.10),
				// matching mstsc's capability negotiation.
				v103flags = FlagAVCThinclient
			}
			// SMALL_CACHE alone is a valid v8.1 combination (MS-RDPEGFX
			// 2.2.3.2) and keeps the server's bitmap cache within the 16 MB
			// this client then allows. AVC420_ENABLED is left out on purpose:
			// see the comment above SendCapsAdvertise.
			v81flags = FlagSmallCache
		}
		caps = []capEntry{
			{CapVersion107, v103flags},
			{CapVersion106, v103flags},
			{CapVersion105, v103flags},
			{CapVersion104, v103flags},
			{CapVersion103, v103flags},
			{CapVersion102, v10flags},
			{CapVersion10, v10flags},
			{CapVersion81, v81flags},
			{CapVersion8, 0},
		}
	}

	const capsetSize = 12 // version(4) + capsDataLength(4) + flags(4)
	pduLen := uint32(8 + 2 + len(caps)*capsetSize)
	buf := make([]byte, pduLen)
	binary.LittleEndian.PutUint16(buf[0:2], CmdCapsAdvertise)
	binary.LittleEndian.PutUint32(buf[4:8], pduLen)
	binary.LittleEndian.PutUint16(buf[8:10], uint16(len(caps)))
	off := 10
	for _, c := range caps {
		binary.LittleEndian.PutUint32(buf[off:], c.version)
		binary.LittleEndian.PutUint32(buf[off+4:], 4)
		binary.LittleEndian.PutUint32(buf[off+8:], c.flags)
		off += capsetSize
	}
	return h.sendFn(buf)
}

// ProcessPDU handles raw data received on the RDPGFX DVC channel.
// The data is first decompressed via ZGFX, then parsed as RDPGFX PDUs.
// Runs synchronously on the receive goroutine so TCP backpressure naturally
// throttles the server when the client can't keep up.
func (h *Handler) ProcessPDU(data []byte) {
	var err error
	h.decompBuf, err = h.zgfx.Decompress(h.decompBuf[:0], data)
	if err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "ZGFX decompress error", slog.Any("err", err))
		return
	}

	// Parse one or more RDPGFX PDUs from the decompressed buffer
	buf := h.decompBuf
	for len(buf) >= 8 {
		cmdId := binary.LittleEndian.Uint16(buf[0:2])
		// flags := binary.LittleEndian.Uint16(buf[2:4])
		pduLen := binary.LittleEndian.Uint32(buf[4:8])
		if pduLen < 8 || int(pduLen) > len(buf) {
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "PDU length invalid", slog.Int("pduLen", int(pduLen)), slog.Int("bufLen", len(buf)))
			break
		}
		pduData := buf[8:pduLen] // payload after 8-byte header
		h.handleCommand(cmdId, pduData)
		buf = buf[pduLen:]
	}
}

// egfxCmdName returns a human-readable name for an RDPGFX command ID.
func egfxCmdName(cmdId uint16) string {
	switch cmdId {
	case CmdWireToSurface1:
		return "WireToSurface1"
	case CmdWireToSurface2:
		return "WireToSurface2"
	case CmdDeleteEncodingCtx:
		return "DeleteEncodingCtx"
	case CmdSolidFill:
		return "SolidFill"
	case CmdSurfaceToSurface:
		return "SurfaceToSurface"
	case CmdSurfaceToCache:
		return "SurfaceToCache"
	case CmdCacheToSurface:
		return "CacheToSurface"
	case CmdEvictCacheEntry:
		return "EvictCacheEntry"
	case CmdCreateSurface:
		return "CreateSurface"
	case CmdDeleteSurface:
		return "DeleteSurface"
	case CmdStartFrame:
		return "StartFrame"
	case CmdEndFrame:
		return "EndFrame"
	case CmdFrameAcknowledge:
		return "FrameAcknowledge"
	case CmdResetGraphics:
		return "ResetGraphics"
	case CmdMapSurfaceToOutput:
		return "MapSurfaceToOutput"
	case CmdCapsAdvertise:
		return "CapsAdvertise"
	case CmdCapsConfirm:
		return "CapsConfirm"
	case CmdMapSurfaceToWindow:
		return "MapSurfaceToWindow"
	case CmdQoEFrameAcknowledge:
		return "QoEFrameAcknowledge"
	case CmdMapSurfaceToScaledOutput:
		return "MapSurfaceToScaledOutput"
	default:
		return "Unknown"
	}
}

func (h *Handler) handleCommand(cmdId uint16, data []byte) {
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "command received", slog.String("cmd", egfxCmdName(cmdId)), sloghex.Hex4("cmdId", cmdId), slog.Int("len", len(data)))
	switch cmdId {
	case CmdCreateSurface:
		h.handleCreateSurface(data)
	case CmdDeleteSurface:
		h.handleDeleteSurface(data)
	case CmdMapSurfaceToOutput:
		h.handleMapSurfaceToOutput(data)
	case CmdMapSurfaceToScaledOutput:
		h.handleMapSurfaceToScaledOutput(data)
	case CmdStartFrame:
		h.handleStartFrame(data)
	case CmdEndFrame:
		h.handleEndFrame(data)
	case CmdWireToSurface1:
		h.handleWireToSurface1(data)
	case CmdResetGraphics:
		h.handleResetGraphics(data)
	case CmdCapsConfirm:
		h.handleCapsConfirm(data)
	case CmdSolidFill:
		h.handleSolidFill(data)
	case CmdSurfaceToSurface:
		h.handleSurfaceToSurface(data)
	case CmdCacheToSurface:
		h.handleCacheToSurface(data)
	case CmdSurfaceToCache:
		h.handleSurfaceToCache(data)
	case CmdEvictCacheEntry:
		h.handleEvictCacheEntry(data)
	case CmdWireToSurface2:
		h.handleWireToSurface2(data)
	case CmdDeleteEncodingCtx:
		h.handleDeleteEncodingCtx(data)
	default:
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "unhandled command", sloghex.Hex4("cmdId", cmdId), slog.Int("len", len(data)))
	}
}

func (h *Handler) handleCreateSurface(data []byte) {
	if len(data) < 7 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	w := binary.LittleEndian.Uint16(data[2:4])
	hh := binary.LittleEndian.Uint16(data[4:6])
	// pixFmt := data[6]

	// Cap surface count and pixel bytes to prevent unbounded memory growth.
	const maxSurfaces = 256
	old, replacing := h.surfaces[surfId]
	if !replacing && len(h.surfaces) >= maxSurfaces {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "surface limit reached, ignoring create",
			slog.Int("limit", maxSurfaces), slog.Int("surfaceId", int(surfId)))
		return
	}

	// Count in 64 bits: the product of two 16-bit sides overflows int on the
	// 32-bit targets.
	need := int64(w) * int64(hh) * 4
	// The surface replaces the one already under its id, so that buffer goes
	// back to the budget before the new one is counted.
	held := int64(h.surfaceBytes)
	if replacing {
		held -= int64(len(old.Data))
		held -= int64(h.avc444Bytes(surfId))
	}
	if held+need > maxSurfaceBytes {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "surface exceeds the client's surface budget, ignoring create",
			slog.Int("surfaceId", int(surfId)), slog.Int("width", int(w)), slog.Int("height", int(hh)),
			slog.Int64("bytes", need), slog.Int("budget", maxSurfaceBytes))
		return
	}

	pixBuf := make([]byte, int(need))
	// Fill with 0xFF (opaque white) per MS-RDPEGFX 3.3.5.2.
	// Ensures no pixel has alpha=0, which would cause transparency artifacts
	// if the framebuffer is blitted to the screen before every pixel is painted.
	for i := range pixBuf {
		pixBuf[i] = 0xFF
	}
	if replacing {
		h.giveSurfaceBytes(len(old.Data))
	}
	h.surfaceBytes += int(need)
	// A recreated surface starts a new H.264 stream: the decoder of the old
	// surface, and any failure remembered for it, no longer apply.
	h.closeH264Decoder(surfId)
	h.surfaces[surfId] = &Surface{
		ID:     surfId,
		Width:  w,
		Height: hh,
		Data:   pixBuf,
	}
	// Preserve in-bounds progressive tile state across ResetGraphics surface
	// recreations while reclaiming tiles outside a shrunk replacement surface.
	h.progressive.TrimContext(uint32(surfId), int(w), int(hh))
	h.log.LogAttrs(context.Background(), slog.LevelInfo, "surface created", slog.Int("surfaceId", int(surfId)), slog.Int("width", int(w)), slog.Int("height", int(hh)))
}

func (h *Handler) handleDeleteSurface(data []byte) {
	if len(data) < 2 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	if surf := h.surfaces[surfId]; surf != nil {
		h.giveSurfaceBytes(len(surf.Data))
	}
	delete(h.surfaces, surfId)
	delete(h.outputMap, surfId)
	delete(h.frameProgressiveTiles, surfId)
	h.progressive.ClearContext(uint32(surfId))
	h.closeH264Decoder(surfId)
	h.log.LogAttrs(context.Background(), slog.LevelInfo, "surface deleted", slog.Int("surfaceId", int(surfId)))
}

// closeH264Decoder drops both decoders of a surface. Decoding and closing are
// serialized because the owner closes the handler from its own goroutine.
func (h *Handler) closeH264Decoder(surfID uint16) {
	h.h264Mu.Lock()
	dropped := h.closeSurfaceDecodersLocked(surfID)
	h.h264Mu.Unlock()
	if dropped && h.onH264Drop != nil {
		h.onH264Drop(surfID)
	}
}

// closeSurfaceDecodersLocked closes and forgets the CPU and GPU decoders of a
// surface and reports whether a GPU texture layer was active.
func (h *Handler) closeSurfaceDecodersLocked(surfID uint16) bool {
	if dec := h.h264Decoders[surfID]; dec != nil {
		dec.Close()
		delete(h.h264Decoders, surfID)
	}
	if dec := h.h264AuxDecoders[surfID]; dec != nil {
		dec.Close()
		delete(h.h264AuxDecoders, surfID)
	}
	if dec := h.h264TextureDecoders[surfID]; dec != nil {
		dec.Close()
		delete(h.h264TextureDecoders, surfID)
	}
	delete(h.h264Failed, surfID)
	delete(h.h264AuxFailed, surfID)
	delete(h.h264TextureFailed, surfID)
	delete(h.h264TextureErrors, surfID)
	delete(h.h264ReadbackErrors, surfID)
	dropped := h.h264TextureActive[surfID]
	delete(h.h264TextureActive, surfID)
	h.releaseAVC444Locked(surfID)
	h.clearTextureRegion(surfID)
	return dropped
}

// releaseAVC444Locked drops a surface's combined AVC444 picture and returns
// its bytes to the surface budget. The caller holds h264Mu and runs on the
// receive goroutine.
func (h *Handler) releaseAVC444Locked(surfID uint16) {
	if frame := h.avc444Frames[surfID]; frame != nil {
		h.giveSurfaceBytes(frame.allocatedBytes())
		delete(h.avc444Frames, surfID)
	}
}

// avc444Bytes reports the bytes a surface's combined AVC444 picture holds.
func (h *Handler) avc444Bytes(surfID uint16) int {
	h.h264Mu.Lock()
	defer h.h264Mu.Unlock()
	if frame := h.avc444Frames[surfID]; frame != nil {
		return frame.allocatedBytes()
	}
	return 0
}

func (h *Handler) handleMapSurfaceToOutput(data []byte) {
	if len(data) < 12 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	// reserved := binary.LittleEndian.Uint16(data[2:4])
	outputOriginX := int(int32(binary.LittleEndian.Uint32(data[4:8])))
	outputOriginY := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	previous, mapped := h.outputMap[surfId]
	h.outputMap[surfId] = [2]int{outputOriginX, outputOriginY}
	if mapped && previous != [2]int{outputOriginX, outputOriginY} {
		h.dropTextureLayer(surfId)
	}
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "map surface to output", slog.Int("surfaceId", int(surfId)), slog.Int("x", outputOriginX), slog.Int("y", outputOriginY))
}

// dropTextureLayer tells the display a surface's GPU layer sits at an old
// position or no longer holds the surface's pixels, and asks for a repaint of
// the surface's CPU copy. A later GPU picture recreates the layer.
func (h *Handler) dropTextureLayer(surfID uint16) {
	h.h264Mu.Lock()
	active := h.h264TextureActive[surfID]
	delete(h.h264TextureActive, surfID)
	h.h264Mu.Unlock()
	if active && h.onH264Drop != nil {
		h.onH264Drop(surfID)
	}
}

func (h *Handler) handleMapSurfaceToScaledOutput(data []byte) {
	// MS-RDPEGFX 2.2.2.18: RDPGFX_MAP_SURFACE_TO_SCALED_OUTPUT_PDU
	// surfaceId(2) + reserved(2) + outputOriginX(4) + outputOriginY(4) + targetWidth(4) + targetHeight(4) = 20
	if len(data) < 20 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	outputOriginX := int(int32(binary.LittleEndian.Uint32(data[4:8])))
	outputOriginY := int(int32(binary.LittleEndian.Uint32(data[8:12])))
	targetWidth := binary.LittleEndian.Uint32(data[12:16])
	targetHeight := binary.LittleEndian.Uint32(data[16:20])
	previous, mapped := h.outputMap[surfId]
	h.outputMap[surfId] = [2]int{outputOriginX, outputOriginY}
	if mapped && previous != [2]int{outputOriginX, outputOriginY} {
		h.dropTextureLayer(surfId)
	}
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "map surface to scaled output",
		slog.Int("surfaceId", int(surfId)),
		slog.Int("x", outputOriginX), slog.Int("y", outputOriginY),
		slog.Uint64("targetWidth", uint64(targetWidth)),
		slog.Uint64("targetHeight", uint64(targetHeight)),
	)
}

// parseAVC420Metablock parses an RDPGFX_AVC420_BITMAP_STREAM (MS-RDPEGFX 2.2.4.4).
// Returns region rects, quant/quality values, and remaining NAL unit data.
// If dst is non-nil and has sufficient capacity, it is reused to avoid allocation.
func parseAVC420Metablock(dst []H264Region, data []byte) ([]H264Region, []byte, error) {
	if len(data) < 4 {
		return nil, nil, fmt.Errorf("AVC420 metablock too short: %d", len(data))
	}
	numRegions := binary.LittleEndian.Uint32(data[0:4])
	off := 4

	// Each region rect: 8 bytes (left/top/right/bottom as u16 LE)
	// Each quant/quality: 2 bytes (qpVal:u8, qualityVal:u8)
	need := int(numRegions)*8 + int(numRegions)*2
	if len(data)-off < need {
		return nil, nil, fmt.Errorf("AVC420 metablock truncated: need %d, have %d", need, len(data)-off)
	}

	n := int(numRegions)
	if cap(dst) >= n {
		dst = dst[:n]
	} else {
		dst = make([]H264Region, n)
	}
	for i := range dst {
		dst[i].Left = binary.LittleEndian.Uint16(data[off:])
		dst[i].Top = binary.LittleEndian.Uint16(data[off+2:])
		dst[i].Right = binary.LittleEndian.Uint16(data[off+4:])
		dst[i].Bottom = binary.LittleEndian.Uint16(data[off+6:])
		off += 8
	}
	for i := range dst {
		dst[i].QPVal = data[off]
		dst[i].QualityVal = data[off+1]
		off += 2
	}

	return dst, data[off:], nil
}

func (h *Handler) handleStartFrame(data []byte) {
	if len(data) < 8 {
		return
	}
	// timestamp := binary.LittleEndian.Uint32(data[0:4])
	h.curFrameID = binary.LittleEndian.Uint32(data[4:8])
	// Capture decode start for the QoE frame ack (MS-RDPEGFX 2.2.3.2). The
	// server uses (timeDiffSE, timeDiffEDR) to tune Progressive RFX quality.
	h.frameStartMs = time.Now().UnixMilli()
	h.inFrame = true
	h.frameOps = h.frameOps[:0]
	h.forgetFrameTiles()
	clear(h.frameH264)
	h.frameH264 = h.frameH264[:0]
}

// forgetFrameTiles empties the per-frame tile sets. It keeps their maps so the
// next frame does not allocate them again.
func (h *Handler) forgetFrameTiles() {
	for _, tiles := range h.frameProgressiveTiles {
		clear(tiles)
	}
}

func (h *Handler) handleEndFrame(data []byte) {
	if len(data) < 4 {
		return
	}
	frameID := binary.LittleEndian.Uint32(data[0:4])
	h.framesDecoded++
	h.inFrame = false

	// Send Frame Acknowledge BEFORE display callbacks. The server only
	// needs to know we decoded the frame — rendering can lag behind without
	// stalling the server's frame pipeline.
	// RDPGFX_FRAME_ACKNOWLEDGE_PDU: header(8) + queueDepth(4) + frameId(4) + totalDecoded(4) = 20
	ackBuf := make([]byte, 20)
	binary.LittleEndian.PutUint16(ackBuf[0:2], CmdFrameAcknowledge)
	binary.LittleEndian.PutUint32(ackBuf[4:8], 20) // pduLength
	// queueDepth = QUEUE_DEPTH_UNAVAILABLE (0x00000000): client decodes synchronously
	// so the queue depth is effectively zero on each ack. Sending 0xFFFFFFFF would
	// be SUSPEND_FRAME_ACKNOWLEDGEMENT, which disables server-side adaptive quality
	// throttling for Progressive RFX and other EGFX codecs.
	binary.LittleEndian.PutUint32(ackBuf[8:12], 0x00000000)
	binary.LittleEndian.PutUint32(ackBuf[12:16], frameID)
	binary.LittleEndian.PutUint32(ackBuf[16:20], h.framesDecoded)
	select {
	case h.ackCh <- ackBuf:
	default:
		if err := h.sendFn(ackBuf); err != nil {
			h.log.LogAttrs(context.Background(), slog.LevelError, "failed to send frame ack", slog.Any("err", err))
		}
	}

	// Flush each accumulated dirty rect as an independent display update.
	// Measure display callback duration for the QoE timeDiffEDR field.
	displayStart := time.Now()
	if h.onBeginPaint != nil {
		h.onBeginPaint()
	}
	for _, op := range h.frameOps {
		if op.texture {
			if h.surfaces[op.textureUpdate.SurfaceID] != nil && h.onH264Texture != nil {
				h.onH264Texture(op.textureUpdate)
			}
			continue
		}
		h.emitBitmapRect(op.rect.surfID, op.rect.left, op.rect.top, op.rect.right, op.rect.bottom)
	}
	for _, f := range h.frameH264 {
		if h.onH264Frame != nil {
			h.onH264Frame(f)
		}
	}
	if h.onEndPaint != nil {
		h.onEndPaint()
	}
	displayMs := time.Since(displayStart).Milliseconds()
	h.frameOps = h.frameOps[:0]
	clear(h.frameH264)
	h.frameH264 = h.frameH264[:0]

	// QoE Frame Acknowledge (MS-RDPEGFX 2.2.3.2). Only valid on cap version
	// 10 and above; sending on v8/v8.1 is a protocol error. Provides decode
	// + display latency so the server can adapt Progressive RFX quality
	// tiers to actual client performance.
	if h.negotiatedCapVersion >= CapVersion10 && h.frameStartMs != 0 {
		h.sendQoEFrameAck(frameID, displayMs)
	}
}

// sendQoEFrameAck builds and dispatches a RDPGFX_QOE_FRAME_ACKNOWLEDGE_PDU.
// Layout: header(8) + frameId(4) + timestamp(4) + timeDiffSE(2) + timeDiffEDR(2) = 20.
//
//	timestamp:    low 32 bits of frameStartMs (matches FreeRDP semantics)
//	timeDiffSE:   total ms from handleStartFrame to now (decode + display)
//	timeDiffEDR:  ms spent in display callbacks (clamped to u16)
func (h *Handler) sendQoEFrameAck(frameID uint32, displayMs int64) {
	diffSE := time.Now().UnixMilli() - h.frameStartMs
	if diffSE < 0 || diffSE > 65000 {
		diffSE = 0
	}
	if displayMs < 0 || displayMs > 65000 {
		displayMs = 0
	}
	qoeBuf := make([]byte, 20)
	binary.LittleEndian.PutUint16(qoeBuf[0:2], CmdQoEFrameAcknowledge)
	binary.LittleEndian.PutUint32(qoeBuf[4:8], 20) // pduLength
	binary.LittleEndian.PutUint32(qoeBuf[8:12], frameID)
	binary.LittleEndian.PutUint32(qoeBuf[12:16], uint32(h.frameStartMs))
	binary.LittleEndian.PutUint16(qoeBuf[16:18], uint16(diffSE))
	binary.LittleEndian.PutUint16(qoeBuf[18:20], uint16(displayMs))
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "QoE frame ack",
		slog.Int64("frameId", int64(frameID)),
		slog.Int64("timeDiffSE", diffSE),
		slog.Int64("timeDiffEDR", displayMs))
	select {
	case h.ackCh <- qoeBuf:
	default:
		if err := h.sendFn(qoeBuf); err != nil {
			h.log.LogAttrs(context.Background(), slog.LevelError, "failed to send QoE frame ack", slog.Any("err", err))
		}
	}
}

func (h *Handler) handleWireToSurface1(data []byte) {
	// RDPGFX_WIRE_TO_SURFACE_PDU_1:
	//   surfaceId(2) + codecId(2) + pixelFormat(1) + destRect(8: left,top,right,bottom as u16)
	//   + bitmapDataLength(4) + bitmapData(...)
	if len(data) < 17 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	codecId := binary.LittleEndian.Uint16(data[2:4])
	// pixFmt := data[4]
	left := int(binary.LittleEndian.Uint16(data[5:7]))
	top := int(binary.LittleEndian.Uint16(data[7:9]))
	right := int(binary.LittleEndian.Uint16(data[9:11]))
	bottom := int(binary.LittleEndian.Uint16(data[11:13]))
	bitmapLen := binary.LittleEndian.Uint32(data[13:17])
	if int(bitmapLen) > len(data)-17 {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface1 bitmap data truncated")
		return
	}
	bitmapData := data[17 : 17+bitmapLen]

	w := right - left
	hh := bottom - top
	if w <= 0 || hh <= 0 {
		return
	}

	surf := h.surfaces[surfId]
	if surf == nil {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface1 unknown surface", slog.Int("surfaceId", int(surfId)))
		return
	}
	if !rectInside(surf, left, top, right, bottom) {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface1 rectangle outside its surface",
			slog.Int("surfaceId", int(surfId)), slog.Int("surfaceWidth", int(surf.Width)), slog.Int("surfaceHeight", int(surf.Height)),
			slog.Int("left", left), slog.Int("top", top), slog.Int("right", right), slog.Int("bottom", bottom))
		return
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "WireToSurface1", slog.Int("surfaceId", int(surfId)), sloghex.Hex4("codecId", codecId),
		slog.Int("left", left), slog.Int("top", top), slog.Int("right", right), slog.Int("bottom", bottom), slog.Int("width", w), slog.Int("height", hh), slog.Int("bitmapLen", int(bitmapLen)))

	var pixels []byte

	switch codecId {
	case CodecUncompressed:
		// Wire format is BGRX; convert to RGBA in-place using codecBuf.
		need := w * hh * 4
		if len(bitmapData) < need {
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface1 uncompressed bitmap shorter than its rectangle",
				slog.Int("surfaceId", int(surfId)), slog.Int("width", w), slog.Int("height", hh),
				slog.Int("bytes", len(bitmapData)), slog.Int("want", need))
			return
		}
		if cap(h.codecBuf) >= need {
			h.codecBuf = h.codecBuf[:need]
		} else {
			h.codecBuf = make([]byte, need)
		}
		for i := 0; i < need; i += 4 {
			h.codecBuf[i] = bitmapData[i+2]   // R
			h.codecBuf[i+1] = bitmapData[i+1] // G
			h.codecBuf[i+2] = bitmapData[i]   // B
			h.codecBuf[i+3] = 0xFF
		}
		pixels = h.codecBuf

	case CodecPlanar:
		// RDP 6.0 Planar Codec. In EGFX, planar wire data is already
		// top-down (FreeRDP gfx.c passes vFlip=FALSE). DecompressPlanar
		// preserves wire order, so no flip is needed here. Legacy bitmap
		// updates are bottom-up on the wire and need no flip either (client.go).
		var err error
		h.codecBuf, err = rle.DecompressPlanar(h.codecBuf[:0], w, hh, bitmapData)
		if err != nil {
			h.log.LogAttrs(context.Background(), slog.LevelError, "planar decompress error", slog.Any("err", err))
			return
		}
		pixels = h.codecBuf

	case CodecClearCodec:
		if h.clearcodec == nil {
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "ClearCodec data but no decoder set")
			return
		}
		var err error
		h.codecBuf, err = h.clearcodec.Decompress(h.codecBuf[:0], w, hh, bitmapData)
		if err != nil {
			h.log.LogAttrs(context.Background(), slog.LevelError, "ClearCodec decompress error", slog.Any("err", err))
			return
		}
		pixels = h.codecBuf

		// Sample pixels for color diagnostics
		if w > 0 && hh > 0 {
			midY := hh / 2
			midX := w / 2
			midOff := midY*w*4 + midX*4
			if midOff+4 <= len(pixels) {
				h.log.Log(context.Background(), levelTrace, "ClearCodec output midPixel",
					"width", w, "height", hh,
					"r", pixels[midOff], "g", pixels[midOff+1], "b", pixels[midOff+2], "a", pixels[midOff+3])
			}
		}

	case CodecAVC420:
		regions, nalData, err := parseAVC420Metablock(nil, bitmapData)
		if err != nil {
			h.log.LogAttrs(context.Background(), slog.LevelError, "AVC420 parse error", slog.Any("err", err))
			return
		}
		if h.hasH264Decoder() {
			h.decodeAVC420(surfId, left, top, right, bottom, regions, nalData)
			return
		}
		if h.onH264Frame == nil {
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "AVC420 data but no H.264 decoder or callback set")
			return
		}
		// Make a copy of the NAL data since bitmapData references the decompression buffer.
		nalCopy := make([]byte, len(nalData))
		copy(nalCopy, nalData)
		origin := h.outputMap[surfId]
		frame := &H264Frame{
			SurfaceID:     surfId,
			CodecMode:     0, // AVC420
			Left:          left,
			Top:           top,
			Right:         right,
			Bottom:        bottom,
			OutputOriginX: origin[0],
			OutputOriginY: origin[1],
			Regions:       regions,
			NALData:       nalCopy,
		}
		if h.inFrame {
			h.frameH264 = append(h.frameH264, frame)
		} else {
			h.onH264Frame(frame)
		}
		return

	case CodecAVC444, CodecAVC444v2:
		h.handleAVC444(surfId, codecId, left, top, right, bottom, bitmapData)
		return

	case CodecRemoteFX:
		if h.remotefx == nil {
			h.log.LogAttrs(context.Background(), slog.LevelWarn, "RemoteFX data but no decoder set")
			return
		}
		dstStride := int(surf.Width) * 4
		err := h.remotefx.Decode(bitmapData, func(x, y, tw, th int, pixels []byte, stride int) {
			// The message's own rectangles are relative to the destination
			// the server placed it at, and only the update's rectangle is
			// valid.
			x1 := max(left+x, left)
			y1 := max(top+y, top)
			x2 := min(left+x+tw, right)
			y2 := min(top+y+th, bottom)
			if x1 >= x2 || y1 >= y2 {
				return
			}
			srcBase := (y1-(top+y))*stride + (x1-(left+x))*4
			copyW := (x2 - x1) * 4
			for row := y1; row < y2; row++ {
				srcOff := srcBase + (row-y1)*stride
				dstOff := row*dstStride + x1*4
				if dstOff+copyW > len(surf.Data) || srcOff+copyW > len(pixels) {
					continue
				}
				copy(surf.Data[dstOff:dstOff+copyW], pixels[srcOff:srcOff+copyW])
			}
			h.notifyBitmap(surfId, x1, y1, x2-x1, y2-y1)
		})
		if err != nil {
			h.log.LogAttrs(context.Background(), slog.LevelError, "RemoteFX decode error",
				slog.Int("surfaceId", int(surfId)), slog.Any("err", err))
		}
		return

	default:
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "unsupported codec", sloghex.Hex4("codecId", codecId))
		return
	}

	// Write decoded pixels to surface (top-down RGBA)
	srcStride := w * 4
	dstStride := int(surf.Width) * 4

	if len(pixels) < srcStride*hh {
		return
	}

	for row := 0; row < hh; row++ {
		dstOff := (top+row)*dstStride + left*4
		srcOff := row * srcStride
		if dstOff+srcStride <= len(surf.Data) {
			copy(surf.Data[dstOff:dstOff+w*4], pixels[srcOff:srcOff+w*4])
		}
	}

	h.notifyBitmap(surfId, left, top, w, hh)
}

func (h *Handler) handleWireToSurface2(data []byte) {
	// RDPGFX_WIRE_TO_SURFACE_PDU_2 (MS-RDPEGFX 2.2.2.2):
	//   surfaceId(2) + codecId(2) + codecContextId(4) + pixelFormat(1)
	//   + bitmapDataLength(4) + bitmapData(...)
	if len(data) < 13 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	codecId := binary.LittleEndian.Uint16(data[2:4])
	ctxId := binary.LittleEndian.Uint32(data[4:8])
	// pixFmt := data[8]
	bitmapLen := binary.LittleEndian.Uint32(data[9:13])

	if codecId != CodecProgressive {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface2 unsupported codec", sloghex.Hex4("codecId", codecId),
			slog.Int("surfaceId", int(surfId)), slog.Int("ctxId", int(ctxId)), slog.Int("bitmapLen", int(bitmapLen)))
		return
	}

	if int(bitmapLen) > len(data)-13 {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface2 bitmap data truncated")
		return
	}
	bitmapData := data[13 : 13+bitmapLen]

	surf := h.surfaces[surfId]
	if surf == nil {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "WireToSurface2 unknown surface", slog.Int("surfaceId", int(surfId)))
		return
	}

	// Progressive tile state is stored per surface (not per codecContextId).
	// The server increments codecContextId per PDU, but coeffDiff tiles reference
	// prior state within the same surface.
	regions, err := h.progressive.DecodeForSurface(bitmapData, uint32(surfId), int(surf.Width), int(surf.Height))
	if err != nil {
		h.log.LogAttrs(context.Background(), slog.LevelError, "progressive decode error", slog.Int("surfaceId", int(surfId)), slog.Int("ctxId", int(ctxId)), slog.Any("err", err))
		return
	}

	// Log decoded regions and tile coordinates for diagnostics.
	for ri, region := range regions {
		for _, r := range region.Rects {
			h.log.LogAttrs(context.Background(), slog.LevelDebug, "WireToSurface2 region rect",
				slog.Int("surfaceId", int(surfId)), slog.Int("region", ri),
				slog.Int("left", int(r[0])), slog.Int("top", int(r[1])),
				slog.Int("right", int(r[2])), slog.Int("bottom", int(r[3])))
		}
		for _, tile := range region.Tiles {
			h.log.LogAttrs(context.Background(), slog.LevelDebug, "WireToSurface2 tile",
				slog.Int("surfaceId", int(surfId)), slog.Int("region", ri),
				slog.Int("tileX", tile.X), slog.Int("tileY", tile.Y))
		}
	}

	// Write decoded tiles to surface, clipped to region rects.
	// Region rects define the valid output area — tiles on boundaries must be
	// clipped to avoid overwriting adjacent content (e.g. window pixels placed
	// by a prior SurfaceToSurface).
	//
	// The server may split a progressive region across WTS2 PDUs in one frame.
	// Later PDUs re-blit tiles decoded earlier in that frame, but historical
	// tiles must not overwrite newer drawing commands. A PDU outside
	// StartFrame/EndFrame has no frame to share, so it reuses only the tiles it
	// decodes itself.
	if !h.inFrame {
		h.forgetFrameTiles()
	}
	frameTiles := h.frameProgressiveTiles[surfId]
	if frameTiles == nil {
		frameTiles = make(map[[2]int]struct{})
		h.frameProgressiveTiles[surfId] = frameTiles
	}
	dstStride := int(surf.Width) * 4
	for _, region := range regions {
		// Blit freshly decoded tiles and track which tile positions were decoded.
		decodedSet := make(map[[2]int]struct{}, len(region.Tiles))
		for _, tile := range region.Tiles {
			key := [2]int{tile.X / 64, tile.Y / 64}
			decodedSet[key] = struct{}{}
			frameTiles[key] = struct{}{}
			tileRight := tile.X + 64
			tileBottom := tile.Y + 64
			for _, r := range region.Rects {
				rl, rt, rr, rb := int(r[0]), int(r[1]), int(r[2]), int(r[3])
				cl := tile.X
				if rl > cl {
					cl = rl
				}
				ct := tile.Y
				if rt > ct {
					ct = rt
				}
				cr := tileRight
				if rr < cr {
					cr = rr
				}
				cb := tileBottom
				if rb < cb {
					cb = rb
				}
				if cl < cr && ct < cb {
					h.blitTileClipped(surf, dstStride, surfId, tile.X, tile.Y, tile.Data,
						cl, ct, cr, cb)
				}
			}
			rfx.ReleaseTileBuffer(tile.Data)
		}

		// Blit cached tiles that overlap region rects but weren't decoded above.
		// Compute bounding box of all region rects to limit cache lookup scope.
		var bbL, bbT, bbR, bbB int
		for i, r := range region.Rects {
			rl, rt, rr, rb := int(r[0]), int(r[1]), int(r[2]), int(r[3])
			if i == 0 {
				bbL, bbT, bbR, bbB = rl, rt, rr, rb
			} else {
				if rl < bbL {
					bbL = rl
				}
				if rt < bbT {
					bbT = rt
				}
				if rr > bbR {
					bbR = rr
				}
				if rb > bbB {
					bbB = rb
				}
			}
		}
		cached := h.progressive.GetCachedTiles(uint32(surfId), bbL, bbT, bbR, bbB)
		for _, ct := range cached {
			key := [2]int{ct.X / 64, ct.Y / 64}
			if _, ok := frameTiles[key]; !ok {
				continue
			}
			if _, ok := decodedSet[key]; ok {
				continue // already blitted from freshly decoded tiles
			}
			ctRight := ct.X + 64
			ctBottom := ct.Y + 64
			for _, r := range region.Rects {
				rl, rt, rr, rb := int(r[0]), int(r[1]), int(r[2]), int(r[3])
				cl := ct.X
				if rl > cl {
					cl = rl
				}
				ctp := ct.Y
				if rt > ctp {
					ctp = rt
				}
				cr := ctRight
				if rr < cr {
					cr = rr
				}
				cb := ctBottom
				if rb < cb {
					cb = rb
				}
				if cl < cr && ctp < cb {
					h.blitTileClipped(surf, dstStride, surfId, ct.X, ct.Y, ct.Data,
						cl, ctp, cr, cb)
				}
			}
		}
	}
}

// blitTile writes a 64x64 RGBA tile to the surface at (tileX, tileY) and emits the bitmap callback.
func (h *Handler) blitTile(surf *Surface, dstStride int, surfId uint16, tileX, tileY int, tileData []byte) {
	tw := 64
	th := 64
	// Clamp to surface bounds
	if tileX+tw > int(surf.Width) {
		tw = int(surf.Width) - tileX
	}
	if tileY+th > int(surf.Height) {
		th = int(surf.Height) - tileY
	}
	if tw <= 0 || th <= 0 {
		return
	}

	srcStride := 64 * 4
	for row := 0; row < th; row++ {
		dstOff := (tileY+row)*dstStride + tileX*4
		srcOff := row * srcStride
		copyLen := tw * 4
		if dstOff+copyLen <= len(surf.Data) && srcOff+copyLen <= len(tileData) {
			copy(surf.Data[dstOff:dstOff+copyLen], tileData[srcOff:srcOff+copyLen])
		}
	}

	h.notifyBitmap(surfId, tileX, tileY, tw, th)
}

func (h *Handler) handleResetGraphics(data []byte) {
	if len(data) < 12 {
		return
	}
	w := int(binary.LittleEndian.Uint32(data[0:4]))
	hh := int(binary.LittleEndian.Uint32(data[4:8]))
	// monitorCount := binary.LittleEndian.Uint32(data[8:12])
	// followed by monitor definitions, pad to 340 bytes

	// Only the per-frame state goes. The surfaces and their output mappings stay:
	// a graphics reset resets the output, not the surface store. Windows keeps
	// drawing into the surfaces it had before the reset (WireToSurface1/2,
	// SolidFill, CacheToSurface) until it deletes and recreates each of them, and
	// it fills its bitmap cache from them first (SurfaceToCache). Dropping them
	// here threw those paints away and left the cache holding something the
	// server no longer agreed with, so the full repaint that follows pasted
	// stale bitmaps: black rectangles and wrong glyphs over the resized desktop.
	// A surface created again under the same id replaces the old one, so the byte
	// budget still follows the server.
	//
	// The progressive decoder and the bitmap cache are kept for the same reason:
	// Windows sends only UPGRADE tiles for a surface it recreates after the
	// reset, without repeating the first pass's SYNC and CONTEXT blocks, and it
	// expects cached bitmaps to survive the reset.
	clear(h.frameProgressiveTiles)
	h.frameOps = h.frameOps[:0]
	clear(h.frameH264)
	h.frameH264 = h.frameH264[:0]
	h.inFrame = false
	// Reset ClearCodec sequence number per MS-RDPEGFX 3.1.8.1.1.
	// Required by MS-RDPEGFX 3.1.8.1.1 on graphics reset.
	if h.clearcodec != nil {
		h.clearcodec.ResetState()
	}

	h.log.LogAttrs(context.Background(), slog.LevelInfo, "graphics reset", slog.Int("width", w), slog.Int("height", hh))

	if h.onResetGraphics != nil {
		h.onResetGraphics(w, hh)
	}
}

func (h *Handler) handleCapsConfirm(data []byte) {
	if len(data) < 12 {
		return
	}
	version := binary.LittleEndian.Uint32(data[0:4])
	capsDataLength := binary.LittleEndian.Uint32(data[4:8])
	h.negotiatedCapVersion = version
	// A server that negotiates capabilities again restarts its graphics
	// pipeline and numbers the first frame 1. Frame Acknowledge carries the
	// count of frames decoded since the start of that sequence, and Windows
	// rejects a count larger than the current frame ID (it restarted at 1).
	h.framesDecoded = 0
	// The confirmed capability set says how large the server may keep its
	// bitmap cache (MS-RDPEGFX 2.2.3.1): SMALL_CACHE and THINCLIENT constrain
	// it to 16 MB, anything else leaves it at 100 MB. The client's own ceiling
	// follows the declaration, so what the server may send is what the client
	// is prepared to hold. The flags are the capability data of every version
	// this client advertises; a set with other data carries none.
	var flags uint32
	if capsDataLength == 4 {
		flags = binary.LittleEndian.Uint32(data[8:12])
		h.cacheLimit = maxCacheBytes
		if flags&(FlagSmallCache|FlagThinsClient) != 0 {
			h.cacheLimit = maxSmallCacheBytes
		}
	}
	h.log.LogAttrs(context.Background(), slog.LevelInfo, "caps confirmed", sloghex.Hex8("version", version),
		sloghex.Hex8("flags", flags), slog.Int("cacheLimit", h.cacheLimit))
}

func (h *Handler) handleSolidFill(data []byte) {
	// RDPGFX_SOLID_FILL_PDU:
	//   surfaceId(2) + fillPixel(4: B,G,R,A) + fillRectCount(2) + rects(8 each)
	if len(data) < 8 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	b := data[2]
	g := data[3]
	r := data[4]
	// a := data[5]
	rectCount := binary.LittleEndian.Uint16(data[6:8])

	surf := h.surfaces[surfId]
	if surf == nil {
		return
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "SolidFill", slog.Int("surfaceId", int(surfId)), slog.Int("b", int(b)), slog.Int("g", int(g)), slog.Int("r", int(r)), slog.Int("rectCount", int(rectCount)))

	dstStride := int(surf.Width) * 4
	off := 8
	for i := 0; i < int(rectCount); i++ {
		if off+8 > len(data) {
			break
		}
		left := int(binary.LittleEndian.Uint16(data[off : off+2]))
		top := int(binary.LittleEndian.Uint16(data[off+2 : off+4]))
		right := int(binary.LittleEndian.Uint16(data[off+4 : off+6]))
		bottom := int(binary.LittleEndian.Uint16(data[off+6 : off+8]))
		off += 8

		// Clamp to the surface so a huge rect cannot spin the receive loop.
		right = min(right, int(surf.Width))
		bottom = min(bottom, int(surf.Height))
		if left >= right || top >= bottom {
			continue
		}
		w := right - left
		hh := bottom - top
		h.log.LogAttrs(context.Background(), slog.LevelDebug, "SolidFill rect", slog.Int("index", i), slog.Int("left", left), slog.Int("top", top), slog.Int("right", right), slog.Int("bottom", bottom), slog.Int("width", w), slog.Int("height", hh))
		for row := 0; row < hh; row++ {
			rowOff := (top+row)*dstStride + left*4
			for col := 0; col < w; col++ {
				px := rowOff + col*4
				if px+4 <= len(surf.Data) {
					surf.Data[px] = r
					surf.Data[px+1] = g
					surf.Data[px+2] = b
					surf.Data[px+3] = 0xFF
				}
			}
		}

		h.notifyBitmap(surfId, left, top, w, hh)
	}
}

func (h *Handler) handleSurfaceToSurface(data []byte) {
	// RDPGFX_SURFACE_TO_SURFACE_PDU:
	//   surfIdSrc(2) + surfIdDst(2) + srcRect(8) + destPtsCount(2) + destPts(4 each)
	if len(data) < 14 {
		return
	}
	srcSurfId := binary.LittleEndian.Uint16(data[0:2])
	dstSurfId := binary.LittleEndian.Uint16(data[2:4])
	srcLeft := int(binary.LittleEndian.Uint16(data[4:6]))
	srcTop := int(binary.LittleEndian.Uint16(data[6:8]))
	srcRight := int(binary.LittleEndian.Uint16(data[8:10]))
	srcBottom := int(binary.LittleEndian.Uint16(data[10:12]))
	destPtsCount := binary.LittleEndian.Uint16(data[12:14])

	srcSurf := h.surfaces[srcSurfId]
	dstSurf := h.surfaces[dstSurfId]
	if srcSurf == nil || dstSurf == nil {
		return
	}
	if !rectInside(srcSurf, srcLeft, srcTop, srcRight, srcBottom) {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "SurfaceToSurface source rectangle outside its surface",
			slog.Int("srcSurf", int(srcSurfId)), slog.Int("surfaceWidth", int(srcSurf.Width)), slog.Int("surfaceHeight", int(srcSurf.Height)),
			slog.Int("srcLeft", srcLeft), slog.Int("srcTop", srcTop), slog.Int("srcRight", srcRight), slog.Int("srcBottom", srcBottom))
		return
	}

	w := srcRight - srcLeft
	hh := srcBottom - srcTop
	if w <= 0 || hh <= 0 {
		return
	}
	if !h.syncSurfacePixels(srcSurfId, srcSurf, avcRect{srcLeft, srcTop, srcRight, srcBottom}) {
		h.abandonTextureLayer(srcSurfId)
		return
	}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "SurfaceToSurface",
		slog.Int("srcSurf", int(srcSurfId)), slog.Int("dstSurf", int(dstSurfId)),
		slog.Int("srcLeft", srcLeft), slog.Int("srcTop", srcTop),
		slog.Int("srcRight", srcRight), slog.Int("srcBottom", srcBottom),
		slog.Int("width", w), slog.Int("height", hh),
		slog.Int("destPtsCount", int(destPtsCount)))

	sameSurface := srcSurfId == dstSurfId
	srcStride := int(srcSurf.Width) * 4
	dstStride := int(dstSurf.Width) * 4
	rowBytes := w * 4

	// A same-surface blit can overlap itself. A single destination is copied
	// row by row in the order that never overwrites a source row still to read,
	// so it needs no copy of the source at all. Several destinations can write
	// over the source of a later one, so only then is a copy kept, for the
	// length of this PDU; it is not retained for the whole session.
	direct := sameSurface && int(destPtsCount) == 1
	var srcData []byte
	var tmpStride int
	if sameSurface && int(destPtsCount) > 1 {
		tmp := make([]byte, rowBytes*hh)
		for row := 0; row < hh; row++ {
			srcOff := (srcTop+row)*srcStride + srcLeft*4
			if srcOff+rowBytes <= len(srcSurf.Data) {
				copy(tmp[row*rowBytes:], srcSurf.Data[srcOff:srcOff+rowBytes])
			}
		}
		srcData = tmp
		tmpStride = rowBytes
	} else if !sameSurface {
		srcData = srcSurf.Data
		tmpStride = srcStride
	}

	off := 14
	for i := 0; i < int(destPtsCount); i++ {
		if off+4 > len(data) {
			break
		}
		dstX := int(binary.LittleEndian.Uint16(data[off : off+2]))
		dstY := int(binary.LittleEndian.Uint16(data[off+2 : off+4]))
		off += 4

		h.log.LogAttrs(context.Background(), slog.LevelDebug, "SurfaceToSurface dest",
			slog.Int("dstX", dstX), slog.Int("dstY", dstY),
			slog.Int("dstRight", dstX+w), slog.Int("dstBottom", dstY+hh))

		copyRow := func(row int) {
			var srcOff int
			if sameSurface {
				if direct {
					srcOff = (srcTop+row)*srcStride + srcLeft*4
				} else {
					srcOff = row * tmpStride
				}
			} else {
				srcOff = (srcTop+row)*tmpStride + srcLeft*4
			}
			dOff := (dstY+row)*dstStride + dstX*4
			var source []byte
			if direct {
				source = srcSurf.Data
			} else {
				source = srcData
			}
			if srcOff+rowBytes <= len(source) && dOff+rowBytes <= len(dstSurf.Data) {
				copy(dstSurf.Data[dOff:dOff+rowBytes], source[srcOff:srcOff+rowBytes])
			}
		}
		if direct && dstY > srcTop {
			// Moving down: copy from the bottom, or a source row would be
			// overwritten before it is read.
			for row := hh - 1; row >= 0; row-- {
				copyRow(row)
			}
		} else {
			for row := 0; row < hh; row++ {
				copyRow(row)
			}
		}

		h.notifyBitmap(dstSurfId, dstX, dstY, w, hh)
	}
	// The server repaints exposed source areas via WTS1/WTS2/CacheToSurface
	// commands in this frame; each calls notifyBitmap for its own region.
	// No source marking needed — per-rect dirty tracking prevents the
	// bounding box inflation that caused ghost artifacts with the old
	// single-bounding-box approach.
}

func (h *Handler) handleSurfaceToCache(data []byte) {
	// RDPGFX_SURFACE_TO_CACHE_PDU:
	//   surfaceId(2) + cacheKey(8) + cacheSlot(2) + rectSrc(8: left,top,right,bottom as u16)
	if len(data) < 20 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	// cacheKey at data[2:10] — not needed for cache storage
	cacheSlot := binary.LittleEndian.Uint16(data[10:12])
	left := int(binary.LittleEndian.Uint16(data[12:14]))
	top := int(binary.LittleEndian.Uint16(data[14:16]))
	right := int(binary.LittleEndian.Uint16(data[16:18]))
	bottom := int(binary.LittleEndian.Uint16(data[18:20]))

	surf := h.surfaces[surfId]
	if surf == nil {
		return
	}
	if !rectInside(surf, left, top, right, bottom) {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "SurfaceToCache rectangle outside its surface",
			slog.Int("surfaceId", int(surfId)), slog.Int("surfaceWidth", int(surf.Width)), slog.Int("surfaceHeight", int(surf.Height)),
			slog.Int("left", left), slog.Int("top", top), slog.Int("right", right), slog.Int("bottom", bottom))
		return
	}

	w := right - left
	hh := bottom - top
	if w <= 0 || hh <= 0 {
		return
	}
	if !h.syncSurfacePixels(surfId, surf, avcRect{left, top, right, bottom}) {
		h.abandonTextureLayer(surfId)
		return
	}

	srcStride := int(surf.Width) * 4
	rowBytes := w * 4
	pixBuf := make([]byte, rowBytes*hh)
	for row := 0; row < hh; row++ {
		srcOff := (top+row)*srcStride + left*4
		if srcOff+rowBytes <= len(surf.Data) {
			copy(pixBuf[row*rowBytes:], surf.Data[srcOff:srcOff+rowBytes])
		}
	}

	// Cap cache entries and pixel bytes to prevent unbounded memory growth: the
	// old entry under this slot and then other entries make room.
	if old := h.cache[cacheSlot]; old != nil {
		h.giveCacheBytes(len(old.data))
		delete(h.cache, cacheSlot)
	}
	for len(h.cache) >= maxCacheEntries || !h.fitsCacheBytes(len(pixBuf)) {
		evicted := false
		for k, entry := range h.cache {
			h.giveCacheBytes(len(entry.data))
			delete(h.cache, k)
			evicted = true
			break
		}
		if !evicted {
			break
		}
	}
	if !h.fitsCacheBytes(len(pixBuf)) {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "bitmap cache would exceed the client's cache budget, not caching",
			slog.Int("cacheSlot", int(cacheSlot)), slog.Int("bytes", len(pixBuf)), slog.Int("budget", maxCacheBytes))
		return
	}
	h.cacheBytes += len(pixBuf)
	h.cache[cacheSlot] = &cacheEntry{data: pixBuf, width: w, height: hh}

	h.log.LogAttrs(context.Background(), slog.LevelDebug, "SurfaceToCache",
		slog.Int("surfaceId", int(surfId)), slog.Int("cacheSlot", int(cacheSlot)),
		slog.Int("left", left), slog.Int("top", top), slog.Int("right", right), slog.Int("bottom", bottom),
		slog.Int("width", w), slog.Int("height", hh))
}

func (h *Handler) handleCacheToSurface(data []byte) {
	// RDPGFX_CACHE_TO_SURFACE_PDU:
	//   cacheSlot(2) + surfaceId(2) + destPtsCount(2) + destPts(4 each)
	if len(data) < 6 {
		return
	}
	cacheSlot := binary.LittleEndian.Uint16(data[0:2])
	surfId := binary.LittleEndian.Uint16(data[2:4])
	destPtsCount := int(binary.LittleEndian.Uint16(data[4:6]))

	entry := h.cache[cacheSlot]
	if entry == nil || entry.data == nil {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "CacheToSurface cache slot is nil", slog.Int("cacheSlot", int(cacheSlot)))
		return
	}

	surf := h.surfaces[surfId]
	if surf == nil {
		h.log.LogAttrs(context.Background(), slog.LevelWarn, "CacheToSurface surface not found", slog.Int("surfaceId", int(surfId)))
		return
	}

	w := entry.width
	hh := entry.height
	dstStride := int(surf.Width) * 4
	rowBytes := w * 4

	off := 6
	for i := 0; i < destPtsCount; i++ {
		if off+4 > len(data) {
			break
		}
		dstX := int(binary.LittleEndian.Uint16(data[off : off+2]))
		dstY := int(binary.LittleEndian.Uint16(data[off+2 : off+4]))
		off += 4
		h.log.LogAttrs(context.Background(), slog.LevelDebug, "CacheToSurface",
			slog.Int("cacheSlot", int(cacheSlot)),
			slog.Int("surfaceId", int(surfId)),
			slog.Int("width", w), slog.Int("height", hh),
			slog.Int("dstX", dstX), slog.Int("dstY", dstY))

		for row := 0; row < hh; row++ {
			srcOff := row * rowBytes
			dOff := (dstY+row)*dstStride + dstX*4
			if dOff+rowBytes <= len(surf.Data) && srcOff+rowBytes <= len(entry.data) {
				copy(surf.Data[dOff:dOff+rowBytes], entry.data[srcOff:srcOff+rowBytes])
			}
		}

		h.notifyBitmap(surfId, dstX, dstY, w, hh)
	}
}

func (h *Handler) handleDeleteEncodingCtx(data []byte) {
	// RDPGFX_DELETE_ENCODING_CONTEXT_PDU:
	//   surfaceId(2) + codecContextId(4)
	if len(data) < 6 {
		return
	}
	surfId := binary.LittleEndian.Uint16(data[0:2])
	ctxId := binary.LittleEndian.Uint32(data[2:6])
	// Progressive tile state is keyed by surfaceId; we cannot selectively
	// clear by codecContextId. This is intentionally a no-op to avoid
	// destroying tile coefficients needed by other encoding contexts.
	h.log.LogAttrs(context.Background(), slog.LevelDebug, "encoding context deleted",
		slog.Int("surfaceId", int(surfId)), slog.Int("ctxId", int(ctxId)))
}

// DumpSurfaces returns a snapshot of all surfaces as top-down RGBA pixel data.
// Each entry maps surfaceID to (width, height, []byte).
func (h *Handler) DumpSurfaces() map[uint16]struct {
	Width, Height int
	Data          []byte
} {
	result := make(map[uint16]struct {
		Width, Height int
		Data          []byte
	}, len(h.surfaces))
	for id, surf := range h.surfaces {
		w := int(surf.Width)
		hh := int(surf.Height)
		snap := make([]byte, len(surf.Data))
		copy(snap, surf.Data)
		result[id] = struct {
			Width, Height int
			Data          []byte
		}{w, hh, snap}
	}
	return result
}

// blitTileClipped writes a 64x64 RGBA tile to the surface, clipped to the given rect,
// and emits the bitmap callback for the clipped region.
func (h *Handler) blitTileClipped(surf *Surface, dstStride int, surfId uint16,
	tileX, tileY int, tileData []byte, clipLeft, clipTop, clipRight, clipBottom int) {
	// Tile covers [tileX, tileX+64) x [tileY, tileY+64)
	tileRight := tileX + 64
	tileBottom := tileY + 64

	// Intersect tile rect with clip rect
	x1 := tileX
	if clipLeft > x1 {
		x1 = clipLeft
	}
	y1 := tileY
	if clipTop > y1 {
		y1 = clipTop
	}
	x2 := tileRight
	if clipRight < x2 {
		x2 = clipRight
	}
	y2 := tileBottom
	if clipBottom < y2 {
		y2 = clipBottom
	}

	// Clamp to surface bounds
	if x2 > int(surf.Width) {
		x2 = int(surf.Width)
	}
	if y2 > int(surf.Height) {
		y2 = int(surf.Height)
	}

	w := x2 - x1
	hh := y2 - y1
	if w <= 0 || hh <= 0 {
		return
	}

	srcStride := 64 * 4
	for row := 0; row < hh; row++ {
		srcOff := (y1-tileY+row)*srcStride + (x1-tileX)*4
		dstOff := (y1+row)*dstStride + x1*4
		copyLen := w * 4
		if dstOff+copyLen <= len(surf.Data) && srcOff+copyLen <= len(tileData) {
			copy(surf.Data[dstOff:dstOff+copyLen], tileData[srcOff:srcOff+copyLen])
		}
	}

	h.notifyBitmap(surfId, x1, y1, w, hh)
}

func (h *Handler) handleEvictCacheEntry(data []byte) {
	if len(data) < 2 {
		return
	}
	cacheSlot := binary.LittleEndian.Uint16(data[0:2])
	if entry := h.cache[cacheSlot]; entry != nil {
		h.giveCacheBytes(len(entry.data))
	}
	delete(h.cache, cacheSlot)
}
