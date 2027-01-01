# Remote desktops (VNC, RDP and SPICE)

A remote-desktop host is a tab that shows a picture instead of a terminal. The
protocol-independent part lives in `internal/desktop` and the workbench; a
protocol is a backend that implements `desktop.Session`. VNC is the first
(`internal/rfb` + `internal/desktop/vnc`). RDP is the second
(`internal/rdpcore` + `internal/desktop/rdp`); it needed `desktop.Options` to grow
the account, the size and the certificate hook, and the workbench the protocol
entry, the certificate question and the pin store. SPICE is the third
(`internal/spice` + `internal/desktop/spice`): a pure-Go client for QEMU/KVM
remote desktops with the QXL display channel, QUIC/LZ/GLZ/LZ4/JPEG decoding,
scancode input, cursor shapes, a ticket-password prompt, explicit TLS, and
clipboard/resize through the guest's spice-vdagent.

## Boundaries

| Part | Owner |
| --- | --- |
| Bitmap that changes in place, partial upload of only the changed tiles | Viva: `gfx.Surface` (`github.com/vivaui/viva/gfx/surface.go`), with the painter staging only bitmaps whose identity or version changed |
| Showing such a bitmap one pixel to one device pixel at any display scale | Viva: `gfx.Surface.DrawPixels` and `gfx.Image.DevicePixels`; the painter keeps those images on device pixels instead of rounding them to logical pixels |
| Pointer with buttons and positions, wheel, raw keys, committed IME text, focus | Viva (already: `RoleTerminal` focus gives raw keys and text events) |
| RFB wire protocol, decoders, security types | `internal/rfb` (pure Go, no UI, no cgo) |
| What every desktop backend offers (`Session`, `Presenter`, key/button vocabulary) | `internal/desktop` |
| Tab, scaling, focus capture, status line, reconnect, host editor, vault | `internal/workbench` (`desktop.go`, `desktop_conn.go`) |

## The interface (`internal/desktop/desktop.go`)

```go
type Session interface {
    Info() Info                       // protocol, remote name, whether encrypted
    Size() (w, h int)
    Present(dst Presenter) bool       // UI goroutine: Resize + Update for what changed
    Done() <-chan struct{}; Err() error
    SendPointer(x, y int, b Buttons) error
    SendWheel(x, y int, w Wheel, b Buttons) error
    SendKey(KeyEvent) error           // Key (named) or Rune, Down true/false
    SendText(string) error            // committed IME text, pastes
    SetClipboard(string) error; RemoteClipboard() (string, bool)
    Bells() int
    SetActive(bool)                   // false: ask for no more picture data
    Close() error
}
```

* A backend presents the picture through `Presenter`. `desktop.Frame` is the
  shared implementation for a backend whose decoders need their own back buffer
  (VNC): BGRA pixels plus a short list of dirty rectangles, with `Update`,
  `Fill` and `Copy` for the decoders. An RDP session keeps only the dirty list
  and reads the changed rectangles from the client library's framebuffer, so an
  RDP picture is held once, not twice. The workbench passes a `gfx.Surface`,
  which satisfies `Presenter`, so a changed 64x64 patch of a 1080p desktop
  uploads 64 KB, not 8 MB. Pixels are BGRA with an undefined fourth byte;
  `Surface` makes it opaque.
* Everything the network goroutine produces ends in `Options.Notify`, which wakes
  the window; `Present` runs on the UI goroutine from `State.Wake` and from the
  page's paint. Nothing polls and an idle desktop schedules no frame.
* Keys go down and up as the keyboard does it (Viva's `TextInput.KeyReleases`):
  a key is down on the remote while it is down here, modifiers are keys of their
  own, so Shift-click and a held Ctrl work, and a key's auto-repeat reaches the
  remote: an RDP server does not repeat a held key by itself, so each repeat is
  sent with the key marked already down (`KBD_FLAGS_DOWN`), while a VNC server
  repeats the key itself and is sent it once. Whatever is still down when the
  window loses focus, the tab is hidden, the keyboard is released with
  `Ctrl+Alt+G` or the connection ends is released first. A backend maps `Key`/`Rune` to its own vocabulary (VNC: X11
  keysyms, `internal/desktop/vnc/keysym.go`; RDP: scancodes or Unicode events).
  `SendText` types characters that are not keys. On Linux, a printable AltGr
  combination is resolved by the local XKB layout; RDP receives that character
  as Unicode, not the base key with a remote Alt held.
* A backend that can receive files through the clipboard implements
  `desktop.FileReceiver`. The workbench puts the received paths on the system
  clipboard and remembers them as what the clipboard holds, so the next sync
  does not offer the remote's own files back to it.
* A backend that can receive a picture through the clipboard implements
  `desktop.ImageReceiver`. The workbench puts the received PNG on this
  computer's clipboard and remembers it as what the clipboard holds, so the next
  sync does not offer the remote's own picture back to it.
* Passwords are asked through `Options.AskPassword` during the handshake, on the
  same connection. RealVNC system accounts use `Options.AskCredentials` after
  server-key verification. The ordinary password dialog supports vault autofill
  and saving; system-account passwords are kept separately from a host's
  traditional VNC password. A password never reaches the settings file.
* `Dialer` is the byte stream: direct TCP, an HTTP/SOCKS proxy, or a channel of
  an SSH connection. A backend never dials by itself.

## What the workbench does for any backend

* Fit-to-window and 100% scaling; at 100% one picture pixel is shown on one
  device pixel, as the server's own screen shows it, and a picture larger than
  the pane pans with the pointer so that the remote pixel under the pointer stays
  under it. The bar's eye button (and the tab menu's checkbox) hides the bar and
  status line at once, as the host editor's "the picture alone" switch does, and
  the tab menu's checkbox brings them back while they are hidden.
* **Fullscreen** in the desktop toolbar or tab menu, or `Ctrl+Alt+Enter`, uses
  Viva's native fullscreen window and gives the whole monitor to the selected
  desktop, hiding other panes, tabs and side panels without changing their saved
  layout. The floating bar holds the pin, the exit button, the keyboard switch,
  the RTT badge and a menu that docks it to the top, bottom, left or right edge;
  it can also be dragged anywhere over the picture, snapping to an edge when let
  go near one, and it keeps the spot along that edge where it was let go. Its
  placement, edge or spot, is remembered on this computer. Pinned (the
  default), the bar stays visible; unpinned, it slides under its edge (a free
  bar fades into the middle of where it was) and leaves a small translucent
  tab with the connection light where it sits. Only that tab brings the bar
  out; the rest of the picture, the edge included, keeps its clicks. The
  same chord restores the window.
  `Ctrl+Alt+G` releases the keyboard. In VNC, open the command palette to view
  security details without leaving fullscreen. After closing the dialog, press
  `Ctrl+Alt+G` again to return keyboard input to the remote desktop. Fullscreen
  exits when the connection ends, another page opens or a dialog needs the
  main workspace. The
  fullscreen frame is not saved as the next launch's window placement.
* RDP tabs offer **Show network latency (RTT)** in the tab menu, sharing the
  existing latency display preference with SSH terminals (off by default).
  The status line and fullscreen bar prefer the average TCP RTT reported by
  the server through MS-RDPBCGR network characteristics auto-detection.
  When a direct connection has no report, the badge reads the existing TCP
  socket's smoothed RTT on demand, at most once per second. Proxy and tunnel
  sockets are excluded because they measure only the first hop. The tooltip
  gives the sample time. This measures network latency, not input-to-display
  latency. Without a measurement the badge shows `RTT —`. No extra packets,
  artificial frame refreshes or background timers are needed.
  Headless acceptance covers focus handoff, keyboard input, exiting for dialogs,
  restoring the normal layout and idle frame scheduling. A loopback xrdp
  session also verifies real rendering and resizing to 3840x2160. Native Win11
  fullscreen and physical keyboards still need platform verification.
* A backend whose server can change its desktop's size while it runs implements
  `desktop.Resizer` (RDP, once the server has opened its display control
  channel). The workbench then asks for a desktop the size of the pane when it
  connects (`desktop.Options.Width/Height/Scale`) and, in Fit mode, asks the
  server for a new size when the pane has held one for 250 ms. Actual size stops
  the following and keeps the size the server has.
* The scale an RDP server is asked for (`DesktopScaleFactor`, in the handshake
  and in every display-control resize) is the remote session's DPI, so it is the
  host's **Remote scaling** choice, not this display's scale. A host that never
  chose gets its platform's default, as the platform's own client does: **Match
  this display** on Windows, **100%** on macOS and Linux; the choice is saved
  only when it differs from that default. At **100%** the desktop is the pane's logical size: on a 1x display it is drawn
  pixel for pixel, on a scaled display it is scaled up to the pane, and moving
  the window to another display asks the server for nothing. **Match this
  display** asks for the pane's device pixels at the display's scale and draws
  them pixel for pixel (`Surface.DrawPixels`), the sharpest text on a Retina or
  125%/150% display; it changes the remote session's DPI to that scale, which a
  Windows session shared with other clients keeps (Explorer's taskbar toolbars
  rearrange, icons and menus stay large). A fixed resolution is always at 100%.
  The choice is in the host editor's Quality and bandwidth section and the
  desktop bar's quality menu, and a change connects again. Scaling a picture to
  the pane (what VNC and a server without the channel get) resamples text the
  server rasterized for another size. The status line reads 100% for a picture
  at its own size.
* Pointer events with left, middle, right, wheel notches, and the held modifiers.
* Focus capture: while the picture has the focus, none of Motty's shortcuts run
  and the keys go to the remote. `Ctrl+Alt+G` releases the keyboard (the status
  line says so) and takes it again. The shortcut handler returns before any
  configured shortcut sees the chord.
* The status line: remote size, scale, "Through SSH" or "Not encrypted", the
  clipboard switch, and the escape chord. The switch shows whether the
  clipboard crosses; when it is off it offers to turn it on, and a click turns
  the exchange on or off in the running session and saves the choice with the
  host, as its editor's switch does. A host that chose "the picture alone" (its
  editor switch, or the tab menu's checkbox) drops the bar above the picture and
  this line: their room goes to the picture, and nothing is laid over it, so
  the remote's own taskbar and panels along its edges stay visible and
  clickable. The size and protection move to the tab's tooltip, and the bar's
  controls (scaling, Ctrl+Alt+Del, the keyboard switch with its chord) live in
  the tab's menu; the RTT badge, a part of the status line, is not shown.
* Hidden tabs ask for nothing (`SetActive`); the tab visible in the active
  workspace is active. Viva cannot say whether the window is minimized or covered,
  so that case still receives updates.
* A lost connection keeps the last picture, dimmed, with a Reconnect button and
  Enter; the reconnect policy of Settings applies to network failures (the
  session reports `sshconn.ErrDisconnected`). A session the server ended on
  purpose (`rdp.ErrSessionEnded`: logoff, another connection taking the
  session, shutdown) waits for a manual reconnect instead of redialing over
  whoever the server gave the session to.

A remote desktop is normally added as a host (the New Host form's RDP or VNC
protocol). It can also be typed in the host list's search box:
`rdp://user@host:port`, `vnc://user@host:port`, and the `+ssh` forms
`rdp+ssh://user@host` and `vnc+ssh://host` for a server reached through SSH.
Ports default to 3389 and 5900. An RDP target needs its Windows account
(`rdp://alice@host`), because the server never asks for the login itself; a VNC
target may leave it out. An address typed without a scheme opens the saved host
at that address and port whatever its protocol; with no host saved there it is
an SSH target, as before.

An RDP link may also carry `?shell=<program>` (URL-encoded), sent in the Client
Info PDU's alternate shell field: the program the server starts instead of its
default desktop shell, as ActiveX's `StartProgram` and FreeRDP's `/shell:` do.
Some bastion hosts use it to hand out a one-time account and single sign-on
credential (for example an OTP ticket) to the target server. The host editor's
**Startup program (alternate shell)** field sets the same value for a saved
host; empty opens the normal desktop. A link's `shell` applies to that
connection only and is not saved with the host, so treat such links as secrets.
A value typed into the host editor is saved in the host configuration file in
plain text, not in the vault; prefer a link for one-time credentials.

An RDP link can also request the remote resolution with
`?width=1920&height=1080` or `?resolution=1920x1080`, so the first connection
opens at that size instead of following the pane. This matters for bastion
tickets whose one-time password cannot be reused to reconnect after changing
the resolution. Both sides are required, each within what the RDP display
channel accepts, and the two forms cannot be combined. A link can instead ask
for the content size of its temporary window with `?size=1920x1080`: the link
cannot also carry a resolution, the window opens at that size (at least the
minimum window size, 720 × 465, and within what an RDP desktop accepts) in a
window of its own unless it is the window being opened for that link, and the
host's desktop stays automatic and follows the pane. Like `shell`, a
resolution and a window size apply to that connection only and are not saved
with the host. Unknown query parameters, an empty or multi-line shell, and a
shell longer than 32767 characters are refused rather than silently ignored.

To add a backend: implement `Session`, add a protocol to the host model
(`protocol.go`: `protocolRDP`, saved transport, default port) and the editor,
and return it from `openDesktopSession`. The host editor's VNC rows
(`paintVNCRows`) are the template for protocol specific switches.

## VNC specifics

* **Read-only mode**: the VNC host editor's **Read-only mode** switch, the bar's
  **Read-only** button and the tab menu's checkbox turn the mode on or off in
  the running session. It sends no keyboard, pointer, clipboard or dropped-file
  input. Turning it on releases keys still held on the remote, stops the
  assistant and forces clipboard sharing off without changing the host's saved
  clipboard preference; turning it off restores that preference and gives the
  keyboard back. The picture keeps updating and Motty's own shortcuts stay
  active, while the status line shows "Read-only" and the input controls are
  hidden or disabled. The choice is saved with the host.

VNC negotiates RFB 3.3/3.7/3.8, mapping known 4.0, RealVNC 4.1 and RealVNC 5.0
banners to 3.8. Security types include None, VNC Authentication, RSA-AES
(types 5/6/129/130), VeNCrypt 0.2 X509None/X509Vnc/X509Plain and Apple Remote
Desktop (type 30), UltraVNC MS-Logon II (type 113) and Tight capability negotiation. Motty requests 32-bit true colour by default. Supported
encodings are Raw, CopyRect, RRE, Hextile and ZRLE (one zlib stream for the
connection), with DesktopSize and ExtendedDesktopSize pseudo-encodings. The client also
handles pointer, key and clipboard messages.

* **Displays**: the bar's **Displays** menu chooses which part of the remote
  desktop the picture shows. A server that describes its screens (the
  ExtendedDesktopSize pseudo-encoding, -308) is listed screen by screen, and the
  chosen one is shown alone: the picture becomes that screen's size, the client
  requests updates of only its rectangle, and pointer and wheel positions are
  offset by the screen's place in the desktop, so the remote pointer lands where
  the user points. macOS Screen Sharing describes its displays with DisplayInfo2
  (1105), which the client requests: each display is listed, and choosing one
  asks the Mac for it alone with SetDisplay (0x0d), so the Mac sends only that
  display at its own size; choosing the whole desktop asks for every display
  together. A server that describes none gets **Select area…**: the picture
  returns to the whole desktop with a hint, and the user drags the rectangle that
  is one display on it (the rest dims, Esc cancels and shows what was shown
  before). A server answering a non-incremental request with the layout alone
  (as the specification requires of -308 servers) is answered with an
  incremental request, never another non-incremental one, which would loop.
  The choice is saved with the host: a server screen by the id the server keeps
  for it (shown whole if the server stops naming it), a drawn region by its
  rectangle in remote pixels.

* **RealVNC RSA-AES** authenticates the server's RSA public key before asking
  for credentials and keeps authentication, framebuffer, input, and clipboard
  messages encrypted with AES-128-EAX (RA2) or AES-256-EAX (RA256).
  RA2ne/RA256ne encrypt only authentication and require explicit host permission.
  Certificate-based VeNCrypt supports X509None/X509Vnc/X509Plain using TLS 1.2
  or newer. A server using **Always on** encryption
  and **UNIX password** authentication asks for its system username/password.
  Direct VNC hosts have an optional username field; if omitted, the connection
  asks for both fields. A tunneled host's saved username continues to name the
  SSH account; the VNC system account is asked for separately.
  A new key raises a trust question; a changed saved key stops the connection.
  VNC and RDP pins share a local endpoint store, keyed by protocol, the typed
  address, and port. Deleting or merging a host preserves its server pin;
  **Forget this server** removes the pin so the next connection asks again.
  An identity rejection ends the connection without trying another security
  type. See [VNC security negotiation](vnc-realvnc.md).
  The status strip names the negotiated mode. Security details show the actual
  authentication, cipher, TLS version, server fingerprint and offers read in
  this connection, with SSH protection listed separately.

* **VNC Authentication is weak**: DES with at most eight password characters and a
  challenge that crosses the network in the clear, so a captured exchange can be
  searched offline. The tab says "Not encrypted" and the log warns. Use
  **Connect through SSH**: the host's address is then the SSH server; Motty uses the
  saved SSH host with the same address and account (its port, algorithms and
  jump route) or plain SSH on port 22, asks the SSH questions first, and dials
  `127.0.0.1:<port>` from the SSH server through a `direct-tcpip` channel.
* **A jump route reaches a desktop too**: a route whose target is a VNC or RDP
  host signs in to the route's nearest jump host (that host's own route still
  applies) and dials the desktop's address and port from there, with a
  forwarded channel or the route's shell relay. The desktop machine therefore
  needs no SSH server. A route owns the connection: while one is configured,
  **Connect through SSH** is dimmed, because that switch is the same-machine
  tunnel to the server's loopback. Only an SSH host can be a jump, since the
  route has to sign in to it.
* Limits on a server: every length is checked before allocating (desktop at most
  7680x4320 pixels, names, reasons, clipboard 256 KB, ZRLE data in proportion to
  the rectangle, RRE sub-rectangles at most the pixels), every rectangle and copy
  must lie inside the desktop, and decoders read no further than the structure
  they decode. Fuzz tests cover the message loop, ZRLE tiles and the handshake.
* **Scrolling**: macOS Screen Sharing scrolls one point per RFB wheel notch,
  while other servers scroll lines. A session that recognizes it (Apple's RFB
  003.889 banner, Apple Remote Desktop authentication, or its DisplayInfo2
  displays) sends a scroll gesture as one notch per logical pixel, paced at
  2000 notches a second, the rate the server keeps up with without scrolling
  on after the fingers stop; a classic wheel notch still moves the 40 logical
  pixels of a notch. Other servers keep one notch per 40 logical pixels.
* The remote cursor is drawn by the server into the framebuffer (the cursor
  pseudo-encoding is not requested). The local pointer over the picture is a
  crosshair.
* Clipboard sharing is per host and carries text only. Only the selected
  VNC pane in the active, visible window shares text. With sharing on, the
  system paste shortcut gives the text to the remote clipboard and presses the
  remote's paste chord (Command+V on a macOS desktop, Ctrl+V elsewhere); with
  sharing off it types the text directly on the remote desktop.
  When you turn sharing back on or go directly from a desktop with
  sharing turned off to another desktop, the current text stays local.
  While it is protected, Motty waits for a new remote copy. Switching
  tabs or windows and clicking a desktop also leave text copied from
  another VNC session alone.
  The windows share a digest of the protected text. A different or empty
  clipboard clears it. On Windows a new clipboard sequence also identifies
  a new copy of the same text. When that signal is unavailable, use Paste.
  Servers that support Extended Clipboard (TigerVNC, libvncserver and
  compatible servers) exchange UTF-8. macOS Screen Sharing uses its own
  pasteboard messages (ViewerInfo, AutoPasteboard, MiscStatus, ClipboardFetch
  and ClipboardSend) and exchanges UTF-8 in both directions; Motty starts
  monitoring it when sharing is on, stops it when sharing is off, and keeps a
  copy made while sharing was off from replacing the local clipboard when
  sharing resumes. Other servers use Latin-1 and receive `?` for characters
  outside that range.
* Quality and bandwidth (host editor, **Quality and bandwidth**): the colour
  depth asked from the server (32 bits by default, or 16 as 5-6-5, or 8 as
  3-3-2; every decoder widens the pixels back to 32 bits, so a smaller format
  only costs colours) and the encoding the client lists first (automatic, ZRLE,
  Hextile or Raw; the others stay behind it, because a server may not offer the
  preferred one). Both default to what a host has always used. The bar's
  **Quality** menu changes them on a running session (and saves them with the
  host): `Client.SetQuality` sends SetPixelFormat and SetEncodings only after
  the reply to the outstanding update request has been read, because a server
  answers in whichever format it has when it answers, then asks for the whole
  desktop again. JPEG quality needs
  the Tight encoding, which is not implemented.
* An idle connection sends nothing of its own: RFB is demand-driven, so a
  visible desktop with no changes has one update request outstanding and no
  traffic. A server or middlebox that expires idle clients then drops it. When
  the server offers one, the client uses the server's own keepalive: the Fence
  extension (RealVNC, TigerVNC), whose server requests are answered in any case,
  or UltraVNC's one-byte KeepAlive. One is sent every 15 seconds while the
  connection is up. A server that offers neither is sent nothing it might refuse.
* Not supported: anonymous VeNCrypt/TLS, Tight/JPEG, non-text clipboard
  formats, audio, file transfer, changing the remote resolution.
* macOS Screen Sharing: Apple Remote Desktop authentication (security type 30)
  signs in with the Mac's own account and password, so the server needs no
  legacy VNC password. That exchange encrypts the credentials only; the desktop
  stream itself stays in the clear, so route the connection through SSH when the
  network is not trusted. The server's Diffie-Hellman parameters are bounded
  (512-bit to 4096-bit) and validated before the client computes anything.
  Authentication signs in the connection, not the Mac's user session: a Mac at
  its login window (after a restart or a logout, or with its screen locked)
  shows that window over VNC, and the account password has to be typed there,
  exactly as with Apple's own Screen Sharing. **Type login password** in the
  bar (and in the tab menu) types the password the connection was accepted with
  and presses Return, for a session that authenticated a system account. It
  runs only when the user asks, because only the user can see that the login
  window is what the picture shows.
* Key releases reach the remote on macOS, Windows and X11; they were exercised
  with synthetic key events on the Windows and Linux machines (xdotool,
  `keybd_event`), not with a physical keyboard or an input method. Viva's web
  backend does not deliver them.
* KasmVNC (a TigerVNC fork) reads a PointerEvent as 12 bytes (16-bit button mask
  plus scroll deltas) instead of the 6 of RFC 6143, so it cannot be driven by a
  standards-following client. TigerVNC, and any server that follows the RFC,
  works.

## Verification

`tools/live/vnc_live.sh` starts throwaway servers and runs the live tests of
`internal/rfb` (`MOTTY_VNC_ADDR` and friends; skipped without them). What was
exercised on real servers when this landed: KasmVNC `Xvnc` on the Linux test
machine (None and VNC Authentication, every encoding, window moves drawn,
DesktopSize, key events seen by `xev`) and TigerVNC in Docker (the same, plus
the headless application: password dialog, picture, pointer position, typed text,
through an SSH tunnel to the e2e SSH fixture). `tools/e2e/vnc_e2e.txt` drives the
headless application.

Windows testing against a Raspberry Pi also verified system-account login,
desktop display, and clipboard sharing. See
[RealVNC support](vnc-realvnc.md) for the protocol probe and test coverage.
The latest password and server-key persistence changes still need a real-server
retest.
Physical keyboard and pointer interaction in a native window, IME composition,
hidden or covered windows, and a Windows server still need
manual testing. Apple Remote Desktop authentication (macOS Screen Sharing) is
covered by the protocol tests in `internal/rfb/ard_test.go`; a run against a
real Mac still needs `MOTTY_VNC_ADDR`, `MOTTY_VNC_USERNAME` and
`MOTTY_VNC_PASSWORD`.

## RDP

### Library decision

| | `rcarmo/go-rdp` | `bouncyball-git/gopher-rdp` |
| --- | --- | --- |
| Licence | MIT | MIT |
| Dependencies | pion/dtls, golang.org/x/net, testify, yaml.v3 (MIT/BSD/Apache) | core: standard library only (the Ebiten GUI of its demo is not imported by the library) |
| Aim | browser/WASM client; its README: "primarily tested with XRDP; Windows servers may have issues", NLA "with limitations" | native client, Windows servers, NLA by default |
| NLA/CredSSP | NTLMv2, own MD4 | CredSSP v2-v6, NTLMv2 over SPNEGO with EPA channel binding and MIC, own MD4 (`crypto/rc4`, `hmac`, `md5`, `sha256` from the standard library) |
| Bitmaps | RLE, NSCodec, planar, RemoteFX | RLE (8-32), Planar, NSCodec, RDPGFX with RemoteFX (CAVIDEO), ClearCodec, progressive RemoteFX, ZGFX, MPPC, drawing orders |
| Maintenance | active (July 2026) | active (June 2026) |

The grdp family (x90skysn3k, nakagami, icodeface) is GPL-3.0 and cannot be used in
this Apache-2.0 project. gopher-rdp was chosen because it is the only one of the two
that is a native-Windows-oriented client, and it was tried first: its demo logic
ran against the Windows 11 test machine (NLA on) and connected, authenticated and
drew the logon screen before any Motty code was written.

**It is a copy, not a dependency** (`internal/rdpcore`, see its `NOTICE.md`, origin
commit `bfc357b`, licence kept): the library hard-codes `net.DialTimeout` (no SSH
tunnel or proxy) and `InsecureSkipVerify: true` with no hook to see the certificate
(no pinning), starts 14 logon attempts for one wrong password (account lockout), and
carries 20,000 lines for audio input, drive, printer, camera and USB redirection
that Motty does not expose (drive redirection was later restored, see Shared
folder); the audio output channel was reimplemented
(`internal/rdpcore/protocol/rdpsnd`). 37,000 lines remain in the tree (24,000 of code, the rest tests). It is
a fork that does not track upstream; `NOTICE.md` lists every change. The cost of
the copy in the stripped macOS binary is +1.04 MB (19.53 MB to 20.57 MB). H.264
pictures are decoded by the operating system's decoder through
`github.com/shibukawa/hwmediacodec` (see "What it speaks"); that is the one
module this path added.

### What it speaks

TLS (1.0-1.3; TLS 1.2 for CredSSP) with NLA (CredSSP + NTLMv2) preferred, TLS
without NLA if the server allows it; standard RDP Security (RC4 without TLS) is
refused unless the host's **Use standard RDP security** switch asks for it. That
switch makes the client offer Standard RDP Security only, for a server that
offers nothing else or whose administrator chose the RDP security layer. Its
keys come from a server key that is never authenticated, so anyone on the path
can read and alter the session, including the password: the switch states that,
and the status line reports the connection as **Not encrypted** (a tunneled host
still reports the SSH protection). Go leaves the TLS suites that use RSA key
exchange out of its defaults; a server that offers nothing newer is reached by
the host's **TLS compatibility mode** switch, or by **Retry with TLS
compatibility mode** on the failure page, which turns that switch on and saves
it. Either adds those AES-CBC, AES-GCM and 3DES suites to the offer and probes
down to TLS 1.0 when needed. It is off by default because RSA key exchange has
no forward secrecy and CBC/3DES have known weaknesses. NLA starts with
SPNEGO; if token negotiation fails before credentials are sent, it reconnects
once using raw NTLM tokens for older WinPR servers such as GNOME Remote Desktop
on Ubuntu 22.04. A server that breaks on the SPNEGO wrapping itself, after the
challenge or the Authenticate message, cannot be retried automatically without
a second logon attempt, so the host's **CredSSP compatibility mode (raw NTLM
tokens)** switch starts the handshake with raw tokens instead. Both paths keep
certificate checks, NTLMv2 MIC/channel binding and CredSSP public-key
verification. The Client Info PDU carries an optional alternate shell (host
**Startup program**, `rdp://...?shell=`), encoded as UTF-16LE with the byte
count in `cbAlternateShell` and a null terminator, for bastion hosts that pass
one-time credentials through that field. The client always signs the SPNEGO
mechanism list it offered; Windows 11 24H2 and Server 2025 reject the
public-key binding when that MIC is absent, even though their challenge does
not request it. The MIC exchange counts as a signed message, so both directions
seal the binding at sequence one, not zero. When the server asks for the MIC,
the client verifies the acceptor's MIC and sends its public-key binding in a
later TSRequest; that is what libfreerdp 3.x (GNOME Remote Desktop on
Ubuntu 24.04 and later) requires, and sending both in one message makes it
echo the client's own binding back. When it does not ask, the Authenticate token
is the client's last SPNEGO token, and MS-CSSP 3.2.5 requires the binding in
that same TSRequest; Windows tears the TLS session down with an internal_error
when the two are split. After sending an Authenticate
message, failures stop automatic retries and TLS-only fallback.
Bitmap updates (RLE, Planar, NSCodec, drawing orders) and the RDPGFX
pipeline (RemoteFX, ClearCodec, progressive RemoteFX, uncompressed; H.264/AVC420
through the operating system's decoder, see below), fast-path updates, 32-bit
colour. Input: a character key (the main block and the ISO key beside Left Shift)
as the scancode of the key that made it where
the system names that key (Windows, `KeyEvent.Scan`), as `mstsc` sends it, so
the remote layout decides the character whatever this computer's layout is: the
1 key of a Thai layout types 1 on an English remote and ๅ on a Thai one, its 2
key (`/` here) types 2 and `/`, and a German z or ü types y or `[` on an English
remote. The keypad goes by the character it types, since its place types a digit
only under a Num Lock the remote may not know about (a toggle made in the session
arrives as no key), so an AZERTY keypad 1 still reaches the remote as the top-row
1 key; its `/` goes as the main `/` key, since the scancode reported carries no
extended bit, and the extra keys of Japanese and Brazilian keyboards go by
character; elsewhere keys as scancodes of a US keyboard (the
remote layout decides characters; Shift is added where the character needs it,
`internal/desktop/rdp/scancode.go`), and a character with no US key there (a
letter of another alphabet) as a Unicode event carrying the character as it was typed,
since the remote applies none of its modifiers to a Unicode event, the committed
text of an input method and
pastes as Unicode events (UTF-16 pairs; a server application that ignores Unicode
events, such as a terminal in xrdp, shows only some of them; while the desktop is
focused the host's input method is disabled — `TextInput.DisableIME` — so the keys
that switch and feed a method reach the remote, which composes with its own),
pointer with three buttons
and the mouse's back and forward side buttons (sent as RDP extended mouse
events), and horizontal/vertical wheel. Clipboard text, pictures and files in
both directions (CLIPRDR, see "Copying a picture to the server", "Copying a
picture from the server", "Copying files to the server" and "Copying files from
the server"), per host, off by default. Audio output over rdpsnd — the static channel, or the
AUDIO_PLAYBACK_DVC dynamic channel that Windows 11 opens: the server's 16-bit
PCM, mono or stereo, played on this computer's default output device. An xrdp
built with lame also offers MP3 at the rate of that PCM, which the client
accepts in stereo and decodes, a tenth of the bandwidth for music. The
compressed formats Windows offers (ADPCM and others) are declined, so Windows
sends PCM; the lossy dynamic channel is refused. Audio is on by default
for every RDP connection; the host's **Play remote audio** switch turns it off,
in which case the client asks the server for no audio channel at all and this
computer opens no output device. The system's own output volume and mute decide
whether what is played is heard. The sound is written on the session's receive
path, so an output device that stops consuming pauses the session's other
channel data for at most the sound buffer, a fifth of a second. Microphone
input is redirected over the `AUDIO_INPUT` dynamic virtual channel (MS-RDPEAI,
16-bit PCM mono or stereo): it is off by default per host, and the host's
**Forward local microphone** switch turns it on, opening the computer's default
input device only when a remote application starts recording. The client reports this computer's time zone, which a server whose
"Allow time zone redirection" policy is on uses for the session's clock; in the browser it is the browser's time zone, not the relay's.
Suppress Output while the tab is hidden. The initial desktop matches
the pane at the host's remote scaling (1600x900 only when the caller supplies
no size). A server with the RDPEDISP display-control channel follows the pane
in Fit mode, including fullscreen transitions; otherwise the picture is scaled.

### Multiple monitors

On a Windows client with multiple displays, an RDP host's **Fullscreen display**
setting chooses the current display, a specific display, or all displays. The
selection applies to the toolbar button, `Ctrl+Alt+Enter`, and **Open in
fullscreen**. If the saved display is unavailable, the session uses the
current display and remembers the selection for the next time.

The host's **Open in fullscreen** switch enters fullscreen when a user-started
connection's desktop opens and sign-in or certificate dialogs have closed.
Restored tabs and automatic retries open normally.

**All displays** in the display picker and **Use all my monitors for the remote
session** on other clients request the same layout. When this is selected,
entering fullscreen asks Viva for a window over the box
around all monitors (`Window.SetFullscreenAllMonitors`, `Window.Monitors`) and
gives the server the monitors through the RDPEDISP monitor layout
(`MS-RDPEDISP` `DISPLAYCONTROL_MONITOR_LAYOUT`, `Session.ResizeMonitors`): the
primary monitor at the origin, the others at their places around it, each at
the host's remote scaling. Leaving fullscreen asks for the pane's single desktop
again. The layout is sent in the running session, not in the handshake, so it
needs a server whose display channel announces room for that many monitors
(`Session.MaxMonitors`); a Windows 10 server accepted two monitors, one left
of the primary, and made a desktop the size of their bounding box. Without
that, with one monitor, or where the window cannot span (a Wayland compositor,
or macOS with "Displays have separate Spaces" on) the session is fullscreen on
one monitor as before. Only a picture that follows the window (Fit mode) is
given the monitors.

### The pointer

The server names the pointer's shape and Motty shows it as this system's
cursor, so the remote's arrow, I-beam and resize shapes are the ones the
remote system drew (`internal/desktop/rdp/session.go`, `desktop.PointerShape`).
A hidden pointer hides this one; a system pointer is the ordinary arrow.

One kind of shape a system cursor image cannot express on its own: the
monochrome inverting pointers of Windows' **Windows Inverted** schemes, whose
body shows the inverse of whatever is behind it (MS-RDPBCGR's AND/XOR masks,
`XOR=1` over `AND=1`). Motty keeps those pixels apart in the decode
(`internal/rdpcore/protocol/pointer`: `PointerUpdate.Invert`) instead of
picking a color for them, and for the pointer's place makes a cursor image in
which each of them is the inverse of the picture under it read from the
presented surface (`gfx.Surface.Pixel`). The system draws that image as the
pointer and moves it like any other, so it keeps the hardware pointer's
smoothness and the picture is not repainted as it moves; the image is made
again only when the pointer reaches pixels with another picture under them or
that picture changes, and the picture hit asks for it at each pointer place
through `gfx.HitOptions.CursorImageAt`. Over the bars the ordinary arrow is
shown, since the picture is not there to be inverted. The image has the
picture's own scale, as for every shape the remote names: one image pixel is
one picture pixel, so the pointer covers the same picture pixels at every size
the picture is shown at — the pane's own picture at the scale the server was
asked for, a picture shown pixel for pixel at the display's scale, and a
picture scaled to the pane (a chosen resolution, or a server that cannot
follow the pane) at the scale it is scaled by.

### The keyboard

On macOS, Command is sent as the Windows key, except for the chords below, which
reach the remote as the Ctrl chord of the same letter, Shift kept. The editing,
find and undo chords are the ones Microsoft's own clients translate. Save, open,
new and redo mean the same on Windows and are translated the same way.

| Mac chord | Reaches the remote as | Function |
| --- | --- | --- |
| Command+C | Ctrl+C | Copy |
| Command+X | Ctrl+X | Cut |
| Command+V | Ctrl+V | Paste |
| Command+A | Ctrl+A | Select all |
| Command+Z | Ctrl+Z | Undo |
| Command+Shift+Z | Ctrl+Shift+Z | Redo |
| Command+Y | Ctrl+Y | Redo |
| Command+F | Ctrl+F | Find |
| Command+S | Ctrl+S | Save |
| Command+O | Ctrl+O | Open |
| Command+N | Ctrl+N | New |

Every other chord keeps Command as the Windows key, so Command+R and Command+E
still open Run and Explorer, and Command+W closes the Motty tab as in the rest
of the app. **Keyboard shortcuts** in Settings lists these chords under a
switch, on by default; it shows on macOS only. Off, the chords are left alone.

Command+V is not translated like the others. Pressing the remote's Ctrl+V alone
would paste what the remote already held, which is not what is on this computer's
clipboard unless the two are shared. So the chord takes the path of the
application's Edit -> Paste entry instead: it gives the remote the clipboard
first, then presses the remote's paste chord (Command+V on a macOS Screen
Sharing desktop, Ctrl+V elsewhere). A VNC desktop whose sharing is off types the
text as key events instead.

The Windows key is let go of before the Ctrl chord is sent, masked by a Ctrl
press of its own, and that mask is a whole press and release: on an RDP server a
Ctrl held across the Windows key's release does not reach the chord, and the
letter arrives alone.

### Quality and bandwidth

The host editor's **Quality and bandwidth** section chooses the session's colour
depth (32, 24 or 16 bits) and which visual effects the server renders: desktop
background, font smoothing, desktop composition, window contents while dragging,
menu and window animations, visual styles and the pointer shadow. These are the
experience flags of Windows' own client (`TS_EXTENDED_INFO` performance flags).
The defaults are what a session has always had (32 bits; font smoothing, visual
styles and pointer shadow on, the rest off), and a host that keeps them is saved
without any of these fields.

A depth below 32 turns the graphics pipeline off for that session: the pipeline
draws in 32 bits whatever the session's depth says (as with Windows' own client),
so only the plain bitmap updates the server falls back to honour the depth.
Checked on a Windows 10 machine at 32, 24 and 16 bits (the first picture of
the 16-bit session was about half the size of the 32-bit one as a PNG). Not
done: adapting the depth to the measured round-trip time. RDP fixes depth
and effects in its handshake, so the bar's **Quality** menu saves the choice and
asks to reconnect (not exercised against a live server: only the dialog logic
is tested).

### Certificates

An RDP server's certificate is self-signed, so what can be checked is that it is the
one the user accepted. It is passed to the workbench before any credential is sent
(`Options.VerifyCertificate`): a certificate not pinned for that address opens the
same dialog as an unknown SSH host key (type "RDP certificate", SHA-256 fingerprint
in `SHA256:` base64 as `ssh-keygen` prints a key's) with Trust and save, This
connection only, or Reject; a pinned certificate that changed opens it again with a
louder text that shows the old fingerprint; rejecting or dismissing ends the
connection without trying other TLS versions. Pins are in `rdp_certificates` next to
`known_hosts`, one `rdp:host:port SHA256:...` or `vnc:host:port SHA256:...` line per
server, written atomically with mode 0600 (`internal/desktop/pins/pins.go`). Legacy
untyped RDP entries remain readable. **Forget this server** is available in the
changed-certificate prompt and on the failure page after rejection; it removes
the pin without granting trust. For a host reached through SSH the pin is
kept under the name typed in the host, not the loopback address that is dialed.
Nothing is trusted silently: `InsecureSkipVerify` stays on only because Go's chain
check cannot succeed, and `VerifyConnection` does the real check.

### Accounts

The host's user is the Windows account (`user`, `DOMAIN\user` or a principal name).
The password is asked on the same connection after the certificate (so a server
that was not trusted never sees it), with autofill and "save" through the vault
under `password:rdp:<user>@<host>:<port>`. A wrong password is tried once: Windows
counts every failed NLA logon towards the account lockout (10 on the test machine);
Motty reports the refusal and asks again. xrdp checks the password after the
handshake and shows its own login screen, so a wrong one there is not detected by the
client. "Connect through SSH" uses the first saved SSH host with the same address
(or plain SSH on port 22), as VNC does; a jump route reaches the RDP port from
the route's jump host instead and leaves the Windows machine without SSH.

**Console session.** An RDP host can ask Windows for its console session instead
of a new one, which is what `mstsc /admin` does: the client sets
`REDIRECTED_SESSIONID_FIELD_VALID` in its cluster data and sends session id 0
(`internal/rdpcore/client.go`). The switch is per host (`console` in the state
file), off by default, and only the RDP form shows it. Windows decides whether to
grant the request: the account still needs the right to log on, policy still
applies, and what happens when someone is already sitting at the console is
Windows' decision, not the client's. Only Windows has a console session; xrdp
ignores the field and always starts a new session, so the switch does nothing
there.

**Server redirection.** Some servers log the client on in one place and move the
session elsewhere: GNOME Remote Desktop's remote login (Ubuntu 24.04) takes the
connection in its system daemon and, once the user session is up, hands the client
to that session's daemon with a Server Redirection PDU — a routing token, an
account and that daemon's certificate, naming no other host. The client follows
it as FreeRDP-based clients do (`internal/rdpcore/client.go`, `Connect`): it
reconnects with the routing token as `routingToken`, authenticates the
redirected session, accepts the redirection's certificate without asking again (it
came over a connection already accepted), and the session continues there; a
redirection may end any phase of the connection sequence. A redirection that names
another host reconnects there on the same port, at most eight in a row. A password
flagged `LB_PASSWORD_IS_PK_ENCRYPTED` is a cookie, and the client presents it over
MS-RDSTLS (`internal/rdpcore/protocol/rdstls`) as mstsc and FreeRDP do. This is
what GNOME Remote Desktop needs: it takes a client that announces Windows for
mstsc and, unless the client asks for RDSTLS, expects the account of the first
connection instead of the one the redirection names, so NLA with the
redirection's account is refused with `STATUS_LOGON_FAILURE`. A server that does
not select RDSTLS gets the NLA attempt as before. A redirection that names no
password logs on with the user's own while the account stays the user's (a
connection broker that names no account, or the same one); for any other account,
another spelling of the user's included (`CORP\alice` for `alice`, a UPN), Motty
asks for that account's password rather than send it the user's
(`desktopConn.askAccount`). That question is not filled from the vault and offers
no save box; the answer lasts for the connection and the redials of a resized
pane. When the server refuses that account, the next attempt asks for the user's own
again as a first try, which the vault answers as before, and for that account as a
retry. A session that a redirection moves to a new account while it runs ends
instead of asking. The browser workbench has no such question yet and sends that
account an empty password. The handover is replayed by a
scripted server (`redirection_test.go`, which checks the NTLM response, the
sealed credentials, the RDSTLS exchange and the routing token), not by a live GNOME
Remote Desktop machine.

### Copying files to the server

Files go from this computer to the server through the clipboard, the way
`mstsc` does it (MS-RDPECLIP file transfer, `internal/rdpcore/protocol/cliprdr/files.go`).
Copy files in Finder, Explorer or a Linux file manager and paste in the remote
system, or drop them on the picture and paste. The paste shortcut of this computer
(Command+V on macOS, Ctrl+V elsewhere) pastes them by pressing the remote's own
Ctrl+V; a file manager also leaves the files' names on the clipboard as text, and
those are not typed instead. The files dropped stay the remote clipboard until
something new is copied here. The host's clipboard
sharing must be on (the status line's clipboard switch turns it on) and the
server must negotiate file transfer; a drop on a
connection that cannot take files says why in a notice.

Nothing is sent when the files are copied. Motty announces `FileGroupDescriptorW`
and `FileContents`; when the remote user pastes, the server asks for the list
(names relative to the copied entries, sizes, times, folders before what is in
them) and then for each file's size and byte ranges, which are read from this
computer on demand. So a paste of a large folder needs this window open until it
ends, and a file that was changed after it was copied is refused when it is
read (its size or modification time no longer matches the list) instead of
arriving half old, half new. No file is held open between requests, so a copied
file can still be moved or deleted here meanwhile.

The server only reaches what was copied: it asks by index into the list, never by
path. Limits: 20000 files and folders per copy (a larger selection is refused,
not cut), paths of at most 259 characters inside the copied folder, folders
nested at most 32 deep; symbolic links inside a copied folder are left out (one
that was itself copied is followed), as are devices and sockets, and a file of 4
GiB or more when the server did not announce support for it. What was left out is
counted in the notice. Characters Windows forbids in a name (`\ : * ? " < > |` and
control characters) become `_`. The list is made on a goroutine of its own, since
it walks folders; a second copy made meanwhile replaces a waiting one.

### Copying a picture to the server

A picture on this computer's clipboard — a screenshot, one copied from a browser
or a viewer — pastes on the server the way `mstsc` carries it (MS-RDPECLIP, a
`CF_DIB` image): copy it here, then press that application's paste shortcut in the
remote window, or use its own Paste command. Motty reads the system clipboard when
the remote is about to be pasted into — the pointer pressed in the picture or a
paste chord typed — and announces the picture when the clipboard holds one and no
text, so an application that takes pictures gets the image and one that takes only
text finds nothing. The PNG is turned into a DIB when the server's application asks
for it, and the same picture is not announced again by every click. Text or files
copied afterwards replace the picture on the remote clipboard, and copying the
same picture again offers it again. The host's clipboard sharing must be on, or
turned on from the status line's clipboard switch.

The picture is read as a PNG of at most 32 MiB (`app.MaxClipboardImageBytes`); a
larger one is not offered. A picture copied on the server comes back the other
way; see "Copying a picture from the server" below.

### Copying a picture from the server

A picture copied on the server comes back the other way: the server announces
`CF_DIB`, Motty requests it, turns the DIB into a PNG and puts the PNG on this
computer's clipboard, so it pastes in any application that takes a picture. The
picture is remembered as what the clipboard holds, so the next sync does not
offer it back to the server; a later local copy is still offered. A clipboard
that holds text and a picture arrives as its text, as the other direction
prefers text over a picture. The host's clipboard sharing must be on, and
turning it on asks the server for the format its last announcement named. A
picture announced while the desktop had the keyboard still arrives if the window
loses focus before the transfer finishes, so a screenshot copied on the server
can be pasted in a local application straight away; a picture announced while
the desktop was already unfocused is ignored.

The server's picture is limited by the 64 MiB the cliprdr channel reassembles:
about 16.7 million pixels at 32 bits per pixel. The PNG put on this computer's
clipboard must be at most 32 MiB (`app.MaxClipboardImageBytes`) and hold pixels
the system clipboard can take; a larger picture reports a clipboard error in the
status line. 24- and 32-bit `CF_DIB` pictures are converted (a 32-bit DIB whose
fourth byte is zero everywhere is opaque, as many Windows producers leave it
unused); palette, 16-bit and compressed DIBs are not.

### Copying files from the server

Files copied on the server come back through the same protocol: the server
announces `FileGroupDescriptorW` and `FileContents`, and Motty reads the list and
each file's bytes into a private directory under the system temporary
directory. The top-level entries are then put on this computer's clipboard as a
file list (`CF_HDROP` on Windows, file URLs on macOS, `text/uri-list` and
`x-special/gnome-copied-files` on Linux), so they paste in Finder, Explorer, a
Linux file manager or any application that takes files.

On Windows the list is promised to this computer's clipboard instead
(`app.SetClipboardFilePromises`): the descriptor tree goes on the clipboard, and
a file's bytes are fetched from the server only when the user pastes it. Copying
a large file inside the remote session therefore transfers nothing until it is
pasted here, as with Windows' own client; Explorer shows the copy's progress.
The promise reads the content a 64 KiB range at a time, and the server's
clipboard data stays locked while it is on the clipboard. When something else
replaces the local clipboard, the promise's release callback unlocks the
server's data and the list is dropped. macOS and Linux file managers copy the
paths the clipboard names and cannot ask for a file's content at paste time, so
there the files are still read into the staging directory as soon as the server
copies them.

The server's clipboard data is locked (`CB_LOCK_CLIPDATA`) while it is read, as
`mstsc` does, and unlocked when the read ends; a copy made on the server
meanwhile therefore cannot change the list under the read. A new remote
clipboard cancels an older read and releases its lock, so an old selection never
replaces a newer one. The lock is taken before the list request; the size and
64 KiB byte-range requests carry its id, which is what makes Windows serve the
contents after the lock. In the promised case the same lock is held for as long
as the clipboard holds the promise, and a newer remote clipboard or a local copy
releases it.

Files copied in one remote desktop host can also be pasted into another remote
desktop host on this computer. Where the local clipboard holds the received
paths (macOS and Linux), the other host is offered them like any local copy.
On Windows the promise is offered to another host as a file list whose contents
are read from the source host when the target pastes them: the other host sees
the files on its clipboard as soon as it comes to the front, so its own paste
(Ctrl+V, or Explorer's right-click Paste) works at once, and nothing is saved or
read here until a paste asks for the bytes. A promised file whose contents
cannot be read fails that paste without affecting the other files. A copy the
user started keeps going while they switch to another host's tab or window or
to another application; copying anything else on this computer replaces the
clipboard and revokes that copy.

Where the files are downloaded, the clipboard holds paths, not copies: the
staging directory has to stay while a paste may still read it, and the system's
temporary-directory cleanup or the user removes it afterwards. A promised list
takes at most 4096 entries and names the shell can describe; a larger selection,
or one the platform refuses, is downloaded as before. Names that could leave the staging directory
(`..`, absolute paths, empty components) are refused and counted; Windows'
forbidden characters and device names (`CON`, `COM1`, …) are made safe the same
way as in the other direction; paths are limited to 32 levels and the list to
20000 entries. An entry that cannot be written is counted in the notice rather
than leaving a paste that looks complete.

### H.264 pictures

The server sends AVC420 only after the client advertises it in the RDPGFX
capabilities, and this client does so only when the operating system has a
decoder: VideoToolbox on macOS, Media Foundation on Windows, and VA-API, Intel
VPL or NVDEC on Linux. A machine without one keeps the old path, where the
server paints with RemoteFX or ClearCodec. The library
`github.com/shibukawa/hwmediacodec` loads the system decoder at run time, so the
decoder itself needs no cgo and the Windows and Linux builds still cross-compile
with `CGO_ENABLED=0`. Each AVC surface has its own decoder
and its own stream; the picture is copied into the surface at its destination
rectangle and then takes the same surface-to-output and dirty-rectangle path as
every other codec. A stream that errors is dropped, and the next IDR restarts it
with a fresh decoder. The AVC420 picture is requested in RGBA display order:
RDP's low-latency streams have no B-frames, and a remote desktop wants the
newest picture rather than an intermediate one.

With a decoder factory installed the client also advertises AVC444 and
AVC444v2: the v10.x capabilities omit the AVC-disabled flag, and the factory
returns each view's NV12 planes as the stream's coded picture, including the
macroblock padding and, for AVC444v2, the width rounded up to 32 pixels that
the auxiliary chroma view is laid out across. The handler combines the main
luma view and the auxiliary chroma view into one YUV 4:4:4 picture per surface
(MS-RDPEGFX 3.3.8.3.2 for AVC444 and 3.3.8.3.3 for AVC444v2), keeps that
picture for luma-only and chroma-only updates, applies the reverse chroma
filter with its 30-level cutoff, and converts updated rectangles to RGBA with
the full-range BT.709 transform. The combined picture is held in the surface
byte budget: stride and rows are rounded to macroblocks, with two bytes of
chroma per pixel block. The GPU texture decoder only handles AVC420; a surface
that receives AVC444 moves to the CPU surface path, tells the display to drop
its texture layer, and repaints from the surface.

AVC420 is requested only through the v10.x capability sets; the v8.1 set
carries SMALL_CACHE alone. A server limited to RDPGFX 8.1 (Windows 8.1,
Server 2012 R2) therefore paints with ClearCodec, RemoteFX or
progressive RemoteFX instead, as with current mstsc, which also does not
request AVC420 in v8.1. Telling such a server to use H.264 ends the session with
0x112F when its server-side encoder fails: Server 2012 R2 limits H.264 to
2048 pixels per side and some virtual machines have no usable encoder.
Servers that support v10.x still negotiate H.264 and AVC444 there.

### Shared folder

An RDP host's **Local folder shared as a drive** shares one directory under
its own name. On Windows, **Share drives** also lets you select individual
drive letters. Both are off by default. Select a drive only if you trust the
server with read and write access to the entire drive under your local
account. The selection follows the letter, including when another disk takes
that letter. A drive unavailable at connection time is skipped.

In a Windows session, open a redirected D drive at `\\tsclient\D`. The
server controls which redirected resources are available. Applications
requiring a local fixed disk may still reject the path. If you also share
the same root as a folder, it appears once. A separate folder named `D`
appears as `D-folder` when D is redirected.

Each share lasts for the session (MS-RDPEFS over the `rdpdr` channel,
`internal/rdpcore/protocol/rdpdr`). An `os.Root` confines access to each
shared directory or drive, rejecting paths and symlinks leading outside it,
including absolute links. A host that shares nothing keeps the channel as before
(joined only for the audio endpoints, its PDUs ignored). The full drive name
travels in the device announcement's `DeviceData` field as UTF-8, with the
characters Windows refuses in a drive name replaced by `_`, so Windows shows a
name outside ASCII too. The 8-byte `PreferredDosName` holds at most 7 ASCII
characters, taken from the directory name's leading ASCII letters, digits,
spaces, `_`, `-` and `.` (`motty` when there are none); servers that name the
drive from it alone — xrdp, whose `~/thinclient_drives` shows the drive, and
older Windows — show that shorter name.

### Limits

Printer, smartcard and USB redirection,
multiple monitors other than in fullscreen (see Multiple monitors), RD Gateway,
Kerberos or certificate-based logon
(NTLM only), network-level authentication to a domain server that disables NTLM,
H.264 on a machine whose operating system has no hardware decoder,
clipboard formats other than text, images and files, the auto-reconnect
cookie variant of MS-RDSTLS. A fresh Windows logon
that finds the user signed in elsewhere asks the usual "sign out the other user?"
question inside the picture, and a console session is disconnected when the same
user signs in remotely (that is Windows policy, `fSingleSessionPerUser`).
Server-controlled lengths are capped (a segmented ZGFX message at 64 MB, history
distances, MPPC history, Planar runs); the RDPGFX bitmap cache is held to the
ceiling the confirmed capability set allows (100 MB, or 16 MB when the client
advertised a small cache) and surfaces to a budget of their own. While remote
desktops are shown the process also sets a soft heap limit derived from their
pictures (32 bytes per pixel plus a fixed base and the bitmap cache, with
headroom; 512 MiB floor, 4 GiB ceiling), so Go's doubling of a large live heap
does not turn a 5K desktop into a gigabyte. It is removed when the last desktop
closes; `MOTTY_MEMORY_LIMIT_MIB` overrides it for measurements. The decoders are
fuzzed (`fuzz_test.go`,
`go test ./internal/rdpcore -run '^$' -fuzz FuzzZGFX -parallel 3`; fuzzing found
several faults in the upstream decoders, all fixed with their inputs kept in
`testdata/fuzz`), and the receive loop recovers from a decoder panic and ends only
that connection.

### What was exercised

On a real **Windows 11 Pro** machine (test binary run ON it against
localhost:3389 with a throwaway local user): NLA off and NLA on; TLS 1.2 handshake,
certificate pinned, logon, the "other user is signed in" question answered by a
click, the profile build, the desktop (non-uniform, 1000+ colours), the Start menu
opened by the Windows key, the taskbar hover, a wrong password (one attempt,
`STATUS_LOGON_FAILURE`), a refused certificate (one connection), a clean close, and
files copied to the server: four files and two folders (one file of 3 MiB, so many
requests, one folder two levels deep, a name outside ASCII) copied by the test and pasted
by the remote Explorer, every file compared by SHA-256
(`TestLiveFilesCopiedHereArePastedInExplorer`, `MOTTY_RDP_PASTE_DIR`); files
copied on the server (a `CF_HDROP` list, the same form Explorer's Copy leaves)
locked, read back into the client and compared by SHA-256
(`TestLiveFilesCopiedOnTheServerArriveHere`); text copied on the server arriving
on this computer (`TestLiveTextCopiedOnTheServerArrivesHere`); and the Windows
file-list writer's result read back by PowerShell's
`Get-Clipboard -Format FileDropList` as the same paths
(`TestSetClipboardFilesRoundTrip` in `../viva`). Audio output was exercised
from this Mac against the same Windows 11 machine: the test opens Run in the
remote desktop, plays a system WAV, and checks that 16-bit PCM at 44.1 kHz
stereo arrives (`TestLiveAudio`, `MOTTY_RDP_AUDIO=1`); the static rdpsnd
channel's PDUs are covered by unit tests. On
**xrdp** in Docker (amd64 under Rosetta): TLS without NLA, pixels via the RDPGFX
path, keys typed as scancodes with Shift (`echo Key-Typed_1` shown in the xterm),
and the headless Motty application end to end (`tools/e2e/rdp_e2e.txt`: add the host,
certificate dialog, password dialog, the picture, click and typing, status line
"TLS"). On a **FreeRDP 3.5 shadow server** in a container (`freerdp3-shadow-x11`
on Ubuntu 24.04, NLA with a SAM file, which is the libfreerdp the GNOME Remote
Desktop server on Ubuntu 24.04 links): the CredSSP handshake with SPNEGO tokens
and with raw NTLM (`TestLiveCredSSPTokenLegs`, `MOTTY_RDP_NLA_ADDR`,
`MOTTY_RDP_NLA_USER`, `MOTTY_RDP_NLA_PASSWORD`). The shadow server cannot carry
the rest of the session — it answers the network auto-detect PDU with
`unsupported security flags` — so the full desktop on Ubuntu was not retested.
On the **Windows 11 test VM** (`tools/winenv`), with clipboard sharing on: a picture
copied on this computer reached the session's clipboard (`Clipboard.GetImage`
returned the same 320x200 picture, corner pixels included) and pasted into the
remote Paint, shown in a capture of the session. The same VM, with the **Windows
Inverted** pointer scheme (its `*_i.cur` files) applied, is where the inverted
arrow of `internal/rdpcore/protocol/pointer/testdata/inverted-arrow.bin` came
from. The pointer is now handed to the system as a cursor picture: over Notepad's
text, an inverting I-beam reached the system at the pointer's place as a 64x64
picture whose body was the inverse of the white page under it (`cursor` ->
`image=64x64 hot=19,20 scale=2`), and moving the pointer did not repaint the
picture.
The H.264 path was exercised on this Mac (Apple Silicon): an IDR generated with
x264 decodes through VideoToolbox into a 64x64 RGBA picture
(`TestH264DecoderDecodesAPicture` in `internal/desktop/rdp`), and the graphics
handler decodes an AVC420 PDU with a stub decoder, blits it into the surface at
the PDU's destination rectangle and reports that rectangle
(`TestAVC420DecodedPictureIsBlittedIntoItsSurface`,
`TestAVC420DecoderFailureLeavesTheSurfaceAlone`). The AVC444 combination is
covered with a stub decoder against the fixture layouts
(`TestAVC444V1CombinesAuxiliaryChroma`, `TestAVC444V2CombinesAuxiliaryChroma`,
`TestAVC444LumaThenChromaOnlyUpdatesCombine` in
`internal/rdpcore/protocol/egfx`). Not exercised: a live server that sends
AVC420 or AVC444 (a Windows host with hardware video, or macrdp), the Media
Foundation, VideoToolbox NV12 and VA-API/VPL/NVDEC decoders, the coded-frame
output option on real hardware, and a picture that changes size between IDRs.
The workbench's certificate question (new, trusted, changed, rejected) is
covered by a unit test with a fake server. Not exercised: a domain-joined server,
Windows Server editions, Windows 10, an RD Gateway, Kerberos, a real window,
physical keyboards and input-method composition, the macOS and Linux builds of the
window, resizing, a picture copied on the server arriving here, a real Windows or
Linux desktop pasting the file list the other way, reconnect after a
network loss.
The console session switch was not exercised either: it needs a Windows host with
a console session, and xrdp ignores the field.


## SPICE

A SPICE host connects to the server's plaintext port (typically 5930 with QEMU)
or, with **Use TLS** checked, directly to its TLS port. SPICE's TLS port starts a
TLS handshake before any SPICE byte; the certificate is checked through the same
pin store and certificate question as RDP (`spice:` entries in
`rdp_certificates`), under the key type "SPICE certificate (X.509)". A plaintext
connection refuses a TLS-only server with a clear "server requires TLS" error
and never upgrades or falls back silently. The ticket password is asked through
the ordinary password dialog and can be saved like VNC/RDP passwords; an empty
ticket is sent first so servers without ticketing connect without a prompt.
Servers that offer only SASL are reported as unsupported.

The main, display, inputs and cursor channels are opened over the same
`Dialer`, so direct connections, the global or host proxy and SSH tunnels all
work. The backend supports:

- QXL display drawing: solid/pattern brushes, copy/blend with clipping and
  masks, opaque, blackness/whiteness/invers, Rop3, transparent, alpha blend,
  ROP3/composite operations, text glyphs, strokes and copy-bits, over the
  primary and created surfaces.
- Image decoding: QUIC, LZ (RGB/PLT/RGBA), GLZ and zlib-linked GLZ, LZ4, JPEG,
  JPEG alpha, raw indexed/RGB bitmaps and palettes, with the protocol's image
  and palette caches bounded to 64 MiB / 65536 entries and 4096 palettes.
- Pointer shapes (alpha, monochrome, 4/16/32-bit cursors), server and client
  mouse modes, wheel, scancode keyboard input, and committed text for ASCII and
  basic Latin characters. SPICE's inputs channel has no Unicode event: text
  outside that scancode table returns `desktop/spice.ErrUnsupportedCharacter`
  rather than being dropped or overwriting the remote clipboard.
- Text clipboard and dynamic desktop resize through spice-vdagent, gated by the
  host's clipboard switch and implemented with `desktop.ClipboardSharer` and
  `desktop.Resizer`. Without the agent, resize and clipboard are unavailable.

With clipboard sharing on, dropping local files on the desktop sends them
through the guest agent's file transfer protocol. The guest chooses its save
directory. The progress card cancels the current upload. Completed files stay
in place. Empty files work, but the drop protocol cannot create empty folders.

To paste into a specific folder, copy local files or folders, focus the guest
file manager and use the paste shortcut. This needs the SPICE WebDAV port
(`org.spice-space.webdav.0`), spice-webdavd and a guest agent that accepts
clipboard file lists. On Linux this includes the X11 clipboard backend with
GVfs DAV support. Some GTK builds accept drops but ignore file lists. If
paste does nothing, try dragging the files. A paste never silently uploads
them to another directory.

Only an explicit paste offers the selection. Motty serves that list read-only
over the SPICE channel, without a listening socket. A new copy, leaving the
desktop, disabling sharing or disconnecting revokes access. Links and special
files are refused. File transfer from the guest to this computer is not supported.

Not implemented in this version: audio, multiple monitors, video
streams (MJPEG/VP8/H.264), SASL/GSSAPI, channel migration, and the interpolation
filters of scaled/composite drawing. The host form therefore offers no quality
menu or encoding choices for SPICE, and the desktop toolbar shows encryption
status honestly: plain SPICE displays as not encrypted, TLS or an SSH tunnel
displays as TLS/encrypted.

Tests: `internal/spice` has decoder, display drawing, protocol framing,
acknowledgement, password/TLS/SASL and fuzz tests; `internal/desktop/spice` has
an end-to-end fake SPICE server suite (link/auth, TLS certificate callback,
NEED_SECURED, mini and full headers, display, input, clipboard, resize and
cursor). File drops and clipboard reads were exercised on QEMU with a Linux guest,
spice-vdagent 0.22.1 (X11 clipboard backend) and spice-webdavd.

## Follow-ups

* Anonymous VeNCrypt/TLS suites that Go's TLS implementation does not support.
* Telling a covered or minimized window apart (Viva).
