# Origin of this directory

`internal/tsshd` implements the client half of the `tsshd` protocol from
<https://github.com/trzsz/tsshd> at tag `v0.1.12`, MIT licensed; its licence
text is `LICENSE` here.

It is a client-only implementation rather than importing the upstream module
directly because the upstream package bundles the `tsshd` server and its
server-only dependencies (`conpty`, `go-te`, `shellwords`, `shlex`, `ansi`)
alongside KCP block ciphers that depend on legacy `golang.org/x/crypto`
packages omitted from Motty's trimmed `third_party/golang.org/x/crypto`, and
because Motty integrates roaming, TCP-proxy dialing, idle-safe timers and a
WebAssembly stub directly with its workbench connection lifecycle.

This package uses `github.com/trzsz/quic-go` (MIT licensed) for the QUIC
transport and `github.com/klauspost/compress/zstd` for negotiated session
output decompression, following the wire formats, proxy authentication,
stream bus, session, subsystem and TCP forwarding messages of `tsshd`
protocol versions 0–4.
