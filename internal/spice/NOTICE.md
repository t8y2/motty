# SPICE protocol implementation

`internal/spice` is based on the MIT-licensed Go SPICE client
[Shells-com/spice](https://github.com/Shells-com/spice) at commit
`efe943549e7ba1bec3a9a3e5639e82f1b4a24ed9`. The upstream license is reproduced in
`LICENSE`.

The protocol constants, message layouts and display semantics follow the public
SPICE definitions in `spice-protocol` (Copyright Red Hat, Inc.,
BSD-3-Clause), `spice-common` and the reference clients, and were reimplemented
for Motty's protocol layer, display decoders and drawing code. The package adds
the link/TLS handshake, ticket authentication, channel framing and
acknowledgements, the display channel and its drawing operations, LZ/GLZ/LZ4,
JPEG, raw bitmap and palette decoding, cursors, inputs and the vdagent clipboard
and monitor-configuration messages in pure Go, without cgo or audio channels.

Modifications compared with the upstream snapshot: the transport became a
multi-channel SPICE client rather than a library over a single byte stream, the
display decoder and canvas were replaced by a streaming display channel with
incremental dirty rectangles, the LZ/GLZ decoders were extended and corrected to
match the reference decoder templates, and the QUIC decoder was kept as the
pure-Go implementation under `quic/`. `quic/testdata/test1.quic`,
`test2.quic`, `test3.quic`, `test4.quic` and `test1.png` are the upstream test
images.
