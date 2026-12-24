# Patched github.com/shibukawa/hwmediacodec

This is `github.com/shibukawa/hwmediacodec` v0.6.0, reduced to the root package
and `internal/` that Motty builds, with test files, test data, documentation,
examples and the nested `capture`, `image`, `net` and `playback` packages
removed. `go.mod` replaces the module with this directory. The upstream Apache
2.0 license is in `LICENSE`.

`mediaformat/` is `github.com/shibukawa/hwmediacodec/mediaformat` v0.1.0,
reduced the same way to the root, `annexb` and `internal/bitstream` packages,
and replaced the same way; its license is in `mediaformat/LICENSE`.

This module's own `go.mod` also replaces `mediaformat` with the `mediaformat/`
directory and no longer requires `audiocodec`, which nothing here imports.

## Changes

Both `go.mod` files declare `go 1.26.11` instead of upstream's `go 1.27.0`. The
code Motty builds needs nothing from Go 1.27, and the Go 1.27 linker marks a
Windows executable as needing Windows 10, which stops Windows Server 2012 and
Windows 8.1 from loading Motty at all (Motty issue #2322).

`internal/mediafoundation/decoder.go`: with `WithDecodeOrder`, the Media
Foundation decoder turns on `CODECAPI_AVLowLatencyMode` before it is
configured. Without it the Microsoft H.264 decoder holds about eleven pictures
back before it returns the first one (measured with an Intel Iris Xe on
Windows 11: one access unit in, nothing out for eleven units). A remote desktop
sends few access units while the screen is idle, so the last pictures stayed
inside the decoder and the session showed a black screen until something moved
(Motty issue: RDP shows no picture after 0.4.53).

## Removal

Drop this directory, both `replace` lines in the root `go.mod` and the
`replace` line in this directory's `go.mod` once hwmediacodec
releases a decoder that returns each picture without a reorder delay and
modules that declare a Go version Motty can build Windows packages with.

## Coded-frame output

`WithCodedFrame` asks the Media Foundation, VA-API, Intel VPL and NVDEC
decoders to return NV12 frames at the stream's coded size instead of cropping
to the visible display area. MS-RDPEGFX AVC444 keeps auxiliary chroma samples
in the macroblock padding (and AVC444v2 at half the 32-aligned coded width),
so Motty's AVC444 decoder requests those frames; without the option the
backends behave as upstream and crop to the display area.
