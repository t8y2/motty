// Package spice implements a SPICE client for the QEMU/KVM remote desktop
// protocol: the link handshake, authentication and TLS, the main, display,
// inputs and cursor channels, the image decoders and a framebuffer that the
// workbench presents. It has no UI and does not use cgo.
//
// The wire structures and constants come from spice-protocol and
// spice-common's spice.proto (see NOTICE.md). The QUIC decoder is based on the
// MIT-licensed Shells-com/spice project (see NOTICE.md).
package spice
