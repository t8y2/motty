// Package rfb is a client for the Remote Framebuffer protocol (RFC 6143), the
// protocol of VNC. It has no dependency on a user interface: pixels go to a
// Sink, input comes in through the Send methods, and package
// internal/desktop/vnc connects the two to the workbench.
//
// What it speaks: protocol versions 3.3, 3.7 and 3.8; the security types None
// and VNC Authentication, RSA-AES with server-key verification and
// AES-128/256-EAX (types 5/129 for the session, types 6/130 for authentication
// only with explicit permission), VeNCrypt 0.2 with X.509 TLS, and Apple Remote
// Desktop authentication (type 30) for macOS Screen Sharing, which encrypts the
// credentials but not the session that follows. Tight capability negotiation supports None and
// VNC Authentication. UltraVNC MS-Logon II protects credentials only.
// Known 4.0, RealVNC 4.1, and RealVNC 5.0 banners
// are negotiated down to 3.8. A 32-bit true-colour pixel format is requested from the
// server by default, so no pixel is converted; Config.PixelFormat asks for 16
// or 8 bits to save bandwidth, and the decoders widen each pixel back to 32.
// Supported encodings are Raw, CopyRect, RRE, Hextile and ZRLE; the DesktopSize
// and ExtendedDesktopSize pseudo-encodings, macOS Screen Sharing's DisplayInfo2
// display list (as a pseudo-rectangle or the 0x51 server message) and its
// SetDisplay client message; pointer, key and clipboard messages: UTF-8 text
// through Extended Clipboard or TightVNC's clipboard capabilities where the
// server supports them, macOS Screen Sharing's own pasteboard messages
// (ViewerInfo, AutoPasteboard, MiscStatus, ClipboardFetch and ClipboardSend)
// for a Mac, and Latin-1 text otherwise. What it does not: anonymous TLS
// and bare Plain, the cursor shape pseudo-encoding (the server
// then draws the cursor into the framebuffer), the extended clipboard's other
// formats (RTF, HTML, images, files), Tight and the other encodings, audio.
//
// A server is not trusted. Every length it sends is checked against a limit
// before memory is allocated for it, every rectangle against the framebuffer,
// and no decoder reads further than the structure it is decoding says.
package rfb
