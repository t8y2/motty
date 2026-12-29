# Origin of this directory

`internal/rdpcore` is a trimmed and modified copy of
<https://github.com/bouncyball-git/gopher-rdp> at commit
`bfc357b3a95b9bf770c38b10fd8041e0251a0955` (2026-06-15), MIT licensed; its licence
text is `LICENSE` here. It is a copy and not a `go.mod` dependency because Motty
needs to change how it dials, how it checks the server and what it decodes (below),
and because the upstream module's `go.mod` requires a GUI toolkit (Ebiten) that
only its demo client uses; the library itself imports the Go standard library
only (`go list -deps` shows nothing else).

This is a fork; it does not track upstream. Every change is listed, and marked
"Motty" in a comment where it is in code:

Removed: `client/`, `display/`, `util/ppm.go`, and the protocol packages
`audin`, `rdpdr`, `rdpecam`, `rdpsnd`, `urbdrc` (audio input, drive, printer,
serial, parallel, smartcard, USB and camera redirection), with the options and
code in `client.go` that used them, and `Dump*` debugging functions that wrote
files. Audio output came back as a new `protocol/rdpsnd` package (PCM, and
MP3 from xrdp) and microphone input as a new `protocol/audin` package (PCM only) after the
copy was taken; see `docs/remote-desktop.md`. Drive redirection came back from
upstream's `protocol/rdpdr` (the handshake and `disk.go`, without the printer,
serial, parallel and smartcard devices), with the changes listed below.

Changed:

* `Client.Close` cancels a pending dial and interrupts a handshake, including
  retries and server redirections. A socket returned after cancellation is
  closed without sending a request. The attempt that builds the channel
  handlers releases them if the connection does not come up. A graphics
  channel opened during shutdown cannot leave an acknowledgement goroutine
  running. EGFX writes belong to the dynamic channel instance. Closing the
  channel finishes an ongoing write and retires its sender before the close
  response, so pending frame acknowledgements cannot reach a reused ID.
  Reconnecting also retires the old senders before installing a new transport.
* After CredSSP, leave `INFO_AUTOLOGON` clear in the Client Info PDU.
  Requesting automatic logon again can leave an existing Windows session
  locked at "Please wait" on reconnect. Keep `INFO_LOGONNOTIFY` and the
  credential fields unchanged.
* Network characteristics auto-detection (MS-RDPBCGR 2.2.14): negotiate and join
  the MCS message channel, answer server RTT/bandwidth requests during licensing
  and the connected session, and expose the server's average RTT with its sample
  timestamp. No synthetic input, graphics probes or client polling are added.
  Continuous bandwidth measurements count normal slow-path, fast-path and
  virtual-channel PDU data after the security header and before decompression;
  connect-time measurements count only their explicit payloads. Bandwidth
  results report a timeDelta of at least 1 ms (the server divides byteCount by
  it, and a sub-millisecond window otherwise reports 0), a continuous Stop with
  no open window is answered with an untimed zero-byte result instead of
  ending the session, and unknown or malformed message-channel PDUs are
  ignored rather than treated as fatal.
* The Client Info PDU carries this computer's time zone (`sec.EncodeTimeZone`:
  the bias, and the daylight saving rules as they fall this year) where
  upstream sent zeros, which a server that redirects the client's time zone
  took for UTC. `Options.TimeZone` gives the zone as it is at each connection
  (Go's `time.Local` is the one the process started in).
* The Client Info PDU sends an alternate shell (`Options.AlternateShell`,
  `sec.ClientInfo.AlternateShell`): `cbAlternateShell` is the UTF-16LE byte
  length without the null terminator, followed by the string and its null
  terminator; upstream hard-coded both `cbAlternateShell` and `cbWorkingDir` to
  zero. Bastion hosts that hand out one-time single sign-on credentials through
  this field need it. `ValidAlternateShell` refuses a multi-line value or one
  longer than the field's 32767 UTF-16 code units before connecting.
* `Options.Dial`, `Options.VerifyCertificate`: the connection comes from the
  caller (SSH tunnel, proxy) and the server's certificate is passed to the caller
  before any credential is sent, instead of `net.DialTimeout` and a blanket
  `InsecureSkipVerify`. A refused certificate ends the attempt (`ErrCertificateRejected`)
  and does not fall back to other TLS versions.
* Standard RDP Security (RC4 without TLS) is used only when
  `Options.Security` is `SecurityStandard`; the default refuses a server that
  offers nothing else.
* `Options.LegacyTLS` adds the RSA key exchange cipher suites (AES-CBC,
  AES-GCM, and 3DES) to the TLS offer for a server that leaves nothing newer
  reachable. They are named explicitly because Go's default offer leaves RSA key exchange
  out (`tlsrsakex`) and CBC-SHA256 out of every list it builds.
* When TLS handshake fails on the standard TLS (non-NLA) path, the client probes
  pinned TLS versions (1.2, 1.1, 1.0) before giving up, matching the CredSSP path.
* A wrong password stops after one attempt (`%w` instead of `%v` kept
  `nla.ErrCredentialsFatal` visible). A server that drops the connection after the
  credentials were sent is still not retried, but it is reported as an unproven
  outcome (`nla.ErrClosedAfterCredentials`) instead of a refusal, and the saved
  password is kept: Windows Server 2012 and other old CredSSP peers close on
  handshake mismatches as well. Upstream made 14 logon attempts for one wrong
  password, which locks an account out.
* A server redirection that names no password logs on with the user's own while
  the account stays the user's (none named, or the same one), as FreeRDP does,
  and for any other account with the password `Options.AskRedirectPassword`
  returns. What a redirection leaves out comes from the account the hop before
  it logged on as, with the password a redirection sent for that account. Upstream sent no user name or password in the first case and an
  empty password in the second, where FreeRDP sends the user's own password to
  whichever account the server names.
* CredSSP can reconnect once with raw NTLM tokens when SPNEGO negotiation fails
  before credentials are sent, for older WinPR servers. Raw NTLM keeps TLS,
  NTLMv2 MIC/channel binding and public-key verification, but does not consume
  SPNEGO mechanism-list MIC sequence numbers. Failures after an Authenticate
  write stop probing and TLS-only fallback; protocol errors remain distinct
  from credential refusals so the UI does not discard a saved password for them.
* CredSSP runs the SPNEGO token exchange to its end before sending the
  public-key binding. When the acceptor requests a mechListMIC (WinPR never
  treats NTLM as its preferred mechanism, so GNOME Remote Desktop does), the
  client signs the mechanism list it offered and verifies the acceptor's MIC
  with sequence zero; the binding then travels in a separate TSRequest. The MIC
  exchange counts as a signed message on both peers — WinPR's Negotiate layer
  adds one to every later EncryptMessage/DecryptMessage sequence and Windows
  advances its own counters — so the CredSSP sealing sequences start at one,
  while the RC4 handles stay at their start (MS-SPNG 3.2.5.1). Sending the
  Authenticate token and the binding in one TSRequest made libfreerdp 3.x
  answer with its own token in a message that still carried the client's
  pubKeyAuth bytes; the client unsealed them as the server's binding and failed
  the MAC check (issue #661). Windows accepts both forms.
* CredSSP keeps the client's own supported version in every TSRequest and uses
  the server's lower version only to pick the public-key binding. Echoing the
  server's version back made every target older than Windows 10 abort the TLS
  session (internal_error) right after the Authenticate message; patched
  Windows 7 and Server 2008 R2 report version 5 and expect the client's own.
* Extended scancodes (`0xE0xx`) set the extended flag. `ReadRectBGRA` and
  `SetOutputSuppressed` were added. The receive loop recovers from a panic in a
  decoder and ends the connection.
* A key's auto-repeat is sent instead of left to the server, which does not
  repeat a held key: `SendKeyboard` and `SendUnicode` take a `repeat` argument
  and a repeat press carries `KBD_FLAGS_DOWN` (`0x4000`), the flag FreeRDP and
  mstsc set on a key the server already has down.
* Removed the upstream `RefreshRect` heartbeat and 10-second silence timeout (`HeartbeatTimeout` / `ErrHeartbeatTimeout`); idle RDP links rely on transport-level TCP keepalives so silent desktops and gateway portals are not disconnected. `SetOutputSuppressed` asks the server to pause updates while a tab is hidden and requests a full repaint when active again.
* A 32bpp pointer's alpha channel decides transparency, with the AND mask able
  only to hide a pixel; 32bpp data with no alpha at all still falls back to the
  masks. A server that omits the AND mask entirely (`lengthAndMask = 0`) leaves
  each pixel to its alpha; GNOME Remote Desktop sends Debian 13's cursor this
  way, and reading the absent mask as "hide" rendered the whole cursor
  invisible. xrdp sends X cursors at 32bpp with per-pixel alpha and a zero AND
  mask, which upstream's rule rendered as an opaque black square around the
  pointer.
* The EGFX RemoteFX (CAVIDEO) codec is decoded (`protocol/rfx/remotefx.go`). It
  is the only bitmap codec the RDP 8.0 graphics pipeline offers, so Windows 8
  and Windows Server 2012 (not R2), which cannot use the progressive codec,
  send every frame in it; without a decoder their sessions showed black or
  shredded pictures. The decoder parses MS-RDPRFX's blocks and reuses the
  progressive codec's RLGR, inverse DWT and colour conversion; the only state
  that crosses a message is the context's entropy mode. A 1280x720 frame
  captured from a live server is the test fixture.
* The EGFX `ResetGraphics` PDU clears surfaces, output maps and frame state but
  keeps the progressive-codec decoder. Its tile context (SYNC, CONTEXT and
  simple tiles) is not part of the graphics output; Windows sends only UPGRADE
  tiles for a surface it recreates after resizing and does not repeat the first
  pass. Rebuilding the decoder dropped those base tiles and left the resized
  desktop black or fragmented.
* The Bitmap Codecs capability advertises NSCodec only (RemoteFX was advertised
  without being usable by the session's pixel path and made xrdp send surface
  commands that were not drawn).
* Fixes found by fuzzing (`fuzz_test.go`, corpus in `testdata/fuzz`): zero-length
  runs in the Planar codec, ZGFX history distance, padding and expansion limits,
  an MPPC history bound.
* The progressive decoder keeps a coefficient's sign in one byte instead of two.
  The value is +1, -1 or 0, so the byte is exact; every tile the decoder keeps
  for a later UPGRADE is 12 KiB smaller. Coefficients stay for the surface's
  whole lifetime because a later tile may be differential to them.
* The EGFX pixel budget is split in two: surfaces keep the 512 MiB bound, and the
  bitmap cache is held to the 100 MiB ceiling MS-RDPEGFX 3.3.1.4 gives a client
  that does not ask for the small cache (the cache is evicted instead of dropping
  the connection). One shared budget had let a session hold 512 MiB of cache
  alone, five times what the protocol allows.
* `disp.Handler.Resize` and `ResizeMulti` compute physical monitor dimensions at
  96 DPI (100% scale) instead of 75 DPI, matching `ResizeWithDPI` and the
  `TS_UD_CS_CORE` handshake calculation (rounded to the nearest millimeter).
* `Client.ResizeMulti` sizes the desktop as the box around the monitors, so a
  monitor left of or above the primary one (which is at the origin) counts,
  refuses more monitors than the server's display control capabilities allow
  (`MaxMonitors`), takes `displayMu` as `ResizeDisplay` does, and keeps the
  primary monitor's scale as the session's.
* Uncompressed legacy bitmaps (bitmap updates, Cache Bitmap Rev1/Rev2) are taken
  as bottom-up, the order the wire carries them in (MS-RDPBCGR 2.2.9.1.1.3.1.2.2)
  and the framebuffer and cache keep. Upstream flipped them as if top-down, so
  every tile a server sent uncompressed was drawn upside down. Servers do that
  for 64x64 tiles run-length coding cannot shrink, such as a remote desktop shown
  inside the session (issue #1932).
* DRDYNVC answers at most version 2: version 3 lets the server send compressed
  dynamic channel data, which `protocol/dvc` does not decompress, and upstream
  answered 3 and dropped such data. A channel the server closes is answered
  with a close of its own (MS-RDPEDYC 3.2.5.2), so it can be opened again.
* FIPS is not offered in the client security data under Standard RDP Security:
  `protocol/sec` has no 3DES and no 16-byte FIPS security header, so a server
  that chose it could not be read. Under TLS and NLA it is still offered, as
  mstsc does, for servers whose encryption level is FIPS Compliant.
  `sec.NewRDPCrypto` refuses the FIPS method instead of deriving RC4.
* NSCodec with chroma subsampling pads luma rows to a multiple of 8 and sizes the
  chroma planes from that padded width (MS-RDPNSC 3.1.8.1.3, as FreeRDP does);
  upstream used the unpadded width, which skewed any bitmap whose width was not
  a multiple of 8.
* `protocol/rdpdr` (drive redirection, restored from upstream; each change is
  marked "Motty" in the code):
  * Paths are opened through an `os.Root`, which confines them, symlinks
    included, to the shared directory when the file is opened. Upstream checked
    them with `filepath.EvalSymlinks` first and opened them by name after, and
    only lexically when the parent did not exist yet. An absolute symlink is
    treated as leading out of the share.
  * A directory marked for deletion is removed with `Remove`, and marking one
    that holds anything answers `STATUS_DIRECTORY_NOT_EMPTY`. Upstream used
    `RemoveAll`, so `rmdir` on a non-empty directory deleted everything in it
    on the client.
  * A missing file is `STATUS_NO_SUCH_FILE`, as FreeRDP answers. xrdp turns
    upstream's `STATUS_OBJECT_NAME_NOT_FOUND` into EIO, so no file could be
    created on the drive.
  * A rename honours `ReplaceIfExists` (upstream replaced the target
    regardless), takes a name that finds the file itself (a change of case on a
    case-insensitive file system) for no collision, and closes every handle on
    the file or under the directory around the rename, which Windows needs;
    those handles follow it to the new name (upstream's kept the old one).
  * The volume reports the shared directory's real size and free space
    (upstream: a fixed 4 GiB with 2 GiB free) and the file system "NTFS"
    (upstream: FAT32, whose 4 GiB file limit Windows then applies).
  * FILETIME values of -1 and -2 (and any other negative one) leave a time
    unchanged, and converting a late one no longer overflows.
  * A read returns at most 16 MiB (upstream allocated the server's Length, up to
    4 GiB); a read at the end is an empty success; every failure carries its
    Length field; `FileAllocationInformation` is supported, and
    `FileBasicInformation` sets the times.
  * The handshake answers Server Core Capability Request with the Client Core
    Capability Response at once, as FreeRDP does; upstream waited for Client
    ID Confirm first, which Windows never sends until it has seen that
    response, so the handshake deadlocked and the drive was never announced.
    The client version is negotiated from the server's version (major up to 1,
    minor up to 13). The drive capability is returned only when the server
    announced one and drives are configured, the device list is sent once
    after User Logged On (or after Client ID Confirm on an RDP 5.1 server, or
    when User Logged On arrived first), and an empty device list is never sent.
    A Server Announce starts the handshake over, so one run answers once.
  * A drive's full name is announced in `DeviceData` as UTF-8 (what Windows
    displays), with the characters Windows refuses in a drive name replaced
    by `_`; the 7-character `PreferredDosName` that xrdp and older Windows
    read is taken from the name's leading ASCII letters, digits, spaces, `_`,
    `-` and `.` (`motty` when there are none). Upstream sent ASCII only and
    could put forbidden or non-ASCII bytes in `PreferredDosName`, which makes
    Windows refuse the drive. A colliding short name gets a numeric suffix
    so a redirected drive letter and a folder keep distinct short names.
  * A search pattern longer than a file name (255 characters) is refused;
    I/O requests waiting for the worker are bounded in number as well as in
    bytes; every completion carries the body its request's response has
    (upstream sent none for a lock, an unknown request or device).
  * A handle that lost its file (a reopen after a rename failed) still
    deletes it on close.
  * A file that is read-only on this computer opens read-only for
    `FILE_OPEN_IF` as for `FILE_OPEN` (upstream refused it), but only for a
    request that asks for no write access (upstream's `FILE_OPEN` fell back
    for any). Its read-only attribute can be set and cleared through
    `FileBasicInformation` (the owner's write permission); it can be deleted
    either way, as on Unix, when its directory can be written; otherwise, or
    when it opened read-only for another reason (a read-only file system, a
    file in use), the delete is refused when it is asked for. Drives are announced in order
    of device ID.
  * A read-only drive refuses delete-on-close; `FILE_OVERWRITE` needs the file
    to exist; a missing parent directory is not created.
  * Patterns match `[` and `\` literally and understand the DOS wildcards
    `<`, `>` and `"` that Windows sends (upstream: `filepath.Match`, so `dir
    *.txt` from cmd found nothing), and the root lists no `..`.
  * I/O requests run on a goroutine of their own, from a copy of their bytes,
    so a slow disk does not hold up the receive loop; files are closed when the
    connection ends, and nothing is sent after `Close`, so a completion
    finished late cannot reach the next connection.
