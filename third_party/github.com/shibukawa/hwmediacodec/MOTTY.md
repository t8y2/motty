# Patched github.com/shibukawa/hwmediacodec

This is `github.com/shibukawa/hwmediacodec` v0.6.0, reduced to the root package
and `internal/` that Motty builds, with test files, test data, documentation,
examples and the nested `capture`, `image`, `net` and `playback` packages
removed. `go.mod` replaces the module with this directory. The upstream Apache
2.0 license is in `LICENSE`.

## Change

`internal/mediafoundation/decoder.go`: with `WithDecodeOrder`, the Media
Foundation decoder turns on `CODECAPI_AVLowLatencyMode` before it is
configured. Without it the Microsoft H.264 decoder holds about eleven pictures
back before it returns the first one (measured with an Intel Iris Xe on
Windows 11: one access unit in, nothing out for eleven units). A remote desktop
sends few access units while the screen is idle, so the last pictures stayed
inside the decoder and the session showed a black screen until something moved
(Motty issue: RDP shows no picture after 0.4.53).

## Removal

Drop this directory and the `replace` line in `go.mod` once hwmediacodec
releases a decoder that returns each picture without a reorder delay.
