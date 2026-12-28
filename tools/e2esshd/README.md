# e2esshd

A throwaway SSH server for end-to-end checks of the terminal. Password `secret`
for any user, loopback only, runs `/bin/bash --norc` on a real pty (so colors,
`stty size`, `less`, Ctrl+C and resizing all behave as on a real server), and
serves an SFTP fixture containing `alpha.txt` and `docs/guide.txt`. The pty's
window size carries the pixel fields a `pty-req` or `window-change` names, so a
program on the far side reads back the same text area in pixels a real sshd
would pass on (`TIOCGWINSZ`, as `tools/e2e/pixel_size_e2e.txt` checks). The fixture
root is a fresh temporary directory and is writable so upload, recursive
transfer, atomic replacement, cancellation, and resume paths can be exercised;
the entire root is removed when the server exits.
It also prints the path to a temporary encrypted Ed25519 identity accepted by
the server; its passphrase is `key-secret`, so public-key and passphrase flows
can be exercised without touching the user's real SSH files.
For local, remote, SOCKS5, and HTTP CONNECT forwarding checks it also starts and
prints a loopback uppercase echo endpoint plus an `echo.gop.test` alias. The
alias is resolved by the SSH fixture to the echo endpoint, which proves dynamic
proxies preserve remote DNS semantics. The SSH server accepts `direct-tcpip`
only for those endpoints and any additional loopback endpoints named after the
port argument; all other destinations are rejected, so the fixture is never a
general proxy. Remote `tcpip-forward` requests must name a literal loopback IP;
their listeners close on cancellation or with the owning SSH connection, and
the server logs each `remote-listen` and `remote-forward` event for path checks.
The terminal resource-monitor fixture accepts the fixed `motty-stats-v2`
protocol either on channel stdin after `exec /bin/sh -s` (the default) or on
the exec command line (the fallback), and streams deterministic CPU, memory, and
network counters, a reading every 200 ms until the client closes the session;
arbitrary exec requests are rejected unless the server is started with
`E2E_ALLOW_EXEC=1`, which runs them with `/bin/sh -c` (or `/bin/sh -s` for stdin
scripts, for checking features that run a command on the server).
This permits one instance to act as a jump host for another local fixture:

With `E2E_ALLOW_EXEC=1` a command requested together with a terminal runs on a pty, as sshd does, which is how Motty starts its folder-reporting shell. `E2E_LOGIN_SHELL=/path/to/bash` makes that shell the account's login shell: `$SHELL` names it for the client's probe, and a plain shell request starts it too. Use it to check Bash versions older than the system's.

`E2E_HANG_EXEC=1` accepts every command except the resource-monitor one and never answers it. A client that probes the host for its system therefore has to give up at its own timeout, and the session must be left open: closing a session whose command still runs ends the whole connection on a minimal server such as dropbear. The fixture only stops answering — it never ends the connection itself — so an e2e run shows the client keeps the session, not that it survives dropbear tearing the connection down.

`E2E_NO_SFTP=1` makes it a server without an SFTP subsystem: the subsystem request is refused and the only commands accepted are the `scp -f`/`scp -t` source and sink and the fixed listing, `mkdir`, `rm`, `rmdir`, `mv`, `chmod` and `ln` commands of Motty's SCP backend, matched by exact shape, run without a shell and confined to the fixture root (see `tools/e2e/scp_e2e.txt`).

`E2E_MAX_SFTP=n` refuses an SFTP subsystem request while n are open, as a server with a small `MaxSessions` does; every subsystem opened, refused or closed is logged. Use it to see how a second channel for a folder search behaves (see `tools/e2e/sftp_search_e2e.txt`).
`E2ESSHD_BANNER=SSH-2.0-OpenSSH_9.0` makes the server announce a real implementation instead of `SSH-2.0-GopE2E`. The client only probes for and starts its shell integration (the OSC 7 directory report path completion reads) on a banner it recognizes, so a check that needs that integration must also run with `E2E_ALLOW_EXEC=1` (see `tools/e2e/path_completion_e2e.txt`).

`E2ESSHD_KEX=name[,name]` restricts the key exchange to those algorithms, so a test can stand in for a server that offers only one, old or unusual KEX (see `tools/e2e/group_exchange_e2e.txt`).

`E2ESSHD_CIPHERS=name[,name]` restricts the ciphers to those algorithms, so a test can stand in for a device that offers only a cipher the client keeps out of its default offer, such as `aes256-cbc` (see `tools/e2e/legacy_cipher_e2e.txt`). It needs the patched `golang.org/x/crypto` in `third_party`, which `go.mod` replaces the fixture's dependency with.

`E2E_LOGIN_MESSAGE='line one\nline two'` gives the server a login message (PAM's MOTD, last login) that behaves as in OpenSSH: it belongs to the connection, the first session that starts a program takes it, and only a shell request prints it. A command or an SFTP subsystem that comes first drops it for good, so a client that opens one before its shell loses the banner; the log says `login-message shown to shell` or `login-message dropped by <exec|subsystem>` (see `tools/e2e/login_message_e2e.txt`).

`E2E_DEVICE_CLI=1` makes the shell request start a network device's command line instead of Bash: a `<switch>` prompt, echo and line editing by the server, `display clock`, `reboot` (which leaves the board at an initramfs `localhost:/#` prompt) and `quit`, and every other line answered with a caret and `Error: Unrecognized command found at '^' position.`, as a VRP device answers it. `display cpu-usage`, `display memory-usage`, `display interface` and `screen-length 0 temporary` answer a resource monitor's probes with a fixed CPU, memory and 24-port listing, the pager turning off for the session as VRP does. `E2E_DEVICE_CLI_VENDOR=comware` switches that command line to an H3C S7506-style `<H3C>` prompt, `screen-length disable`, `display memory`, and Comware V5 output; `E2E_DEVICE_CLI_VENDOR=comware7` uses Comware V7's two-line interface headers and rate-labelled output instead. Each line is logged as `device-cli command=...`. Pair it with `E2ESSHD_BANNER=SSH-2.0-HUAWEI-1.5` or `SSH-2.0-H3C-Comware-7.1.064` to stand in for a device whose server names its vendor (see `tools/e2e/device_console_e2e.py` and, for the monitor, `tools/e2e/device_monitor_e2e.py`). `E2E_DEVICE_CLI_LOGS=1` also prints an asynchronous kernel record after every prompt, as a board's console does (issue #2378).

`E2E_SFTP_GBK=1` serves SFTP from memory with file names in GBK bytes (`报告.txt`, `中文资料/测试.txt`) beside a UTF-8 folder (`新建文件夹`), under `/home/motty`, as an old server set to a legacy locale holds them. It is in memory because some file systems refuse a name that is not UTF-8. Every create, write and rename is logged as `legacy-write <method> <hex path>`, so a check can see which encoding Motty wrote in (see `tools/e2e/sftp_legacy_names_e2e.txt`).

`E2E_SFTP_HOLD=1` keeps an SFTP channel open after the client ends its input, until the connection ends, and logs `sftp subsystem held open`. The client waits for a channel close that never comes, as it does on a link that stalled; closing a tab must not wait for it (see `tools/e2e/close_tab_stalled_sftp_e2e.txt`).

`E2E_SFTP_ONLY=1` makes it an account restricted to SFTP: a shell request is accepted, prints `This service allows sftp connections only.` and ends with exit status 1, while the SFTP subsystem keeps working (see `tools/e2e/sftp_only_e2e.txt`).

`E2E_BASTION_ASSETS=alpha[,beta]` turns every shell into a bastion's asset menu: the first shell asks for an asset and, once one is picked, prints `connected to <asset>`; every later shell on the same transport starts inside that asset instead of showing the menu, as an appliance that binds a connection to the asset chosen on it does. A client that opens a second tab of the same host must therefore dial its own transport — a borrowed one skips the menu (see `tools/e2e/bastion_new_tab_e2e.txt`; the log says `bastion asset=<name>` when a transport is bound). With `E2E_BASTION_SFTP=1` the SFTP subsystem follows the same binding: a transport that has picked an asset serves `<sftpRoot>/<asset>`, and one that has not (such as a second connection a client opens behind the user's back) serves `<sftpRoot>/bastion`, so a file panel that leaves the user's connection lands in the bastion's own directory instead of the asset's (see `tools/e2e/bastion_sftp_asset_e2e.txt`, issue #2759).

`E2E_ONE_SESSION=1` allows one session channel per SSH connection: the first one accepted claims the transport and every later session channel is refused with `administratively prohibited ("open failed")`, as an embedded SSH server that binds a connection to its first service does. A file panel on such a server has to open a connection of its own (see `tools/e2e/sftp_separate_connection_e2e.txt`; the log says `session-refused session` when the second channel is turned away).

`E2E_SFTP_STALL_ON_SHELL=1` accepts a later session channel on a transport that already runs a shell and answers none of its requests, as an access appliance that binds a connection to its first session and leaves a later one waiting instead of refusing it. A file panel that probes the shell's transport for its working directory would wait forever; it must give up at the probe deadline and read the files over a connection of its own (see `tools/e2e/sftp_gateway_stall_e2e.txt`; the log says `session stalled`, issue #3092).

`E2E_BASTION_MENU=1` changes the look of that menu into an appliance's: a box of help text over the asset table, with the cursor at the end of a sentence of help and no prompt on its line, which still reports an OpenSSH banner if `E2ESSHD_BANNER` says so. Combined with `E2ESSHD_BANNER=SSH-2.0-OpenSSH_9.6p1` it is a bastion whose command sessions are refused while its pty is a menu, so shell integration's pty-only hook must leave it alone; what is typed there is logged as `bastion search=…` (see `tools/e2e/bastion_menu_e2e.txt`, issue #3020).

`E2ESSHD_LARGE_TEXT_MIB=n` adds `large-preview.txt`, a plain text file of that many MiB, to the SFTP fixture. It exists for the document window's preview size bound, which only shows on a file larger than it (see `tools/e2e/file_preview_limit_e2e.txt`).

It is its own module so the pty dependency never reaches the application.

```sh
cd tools/e2esshd && go build -o /tmp/e2esshd . && /tmp/e2esshd 2222
# In another shell, after starting a target on 2223:
/tmp/e2esshd 2222 127.0.0.1:2223
```

Never expose it: anyone who can reach the port gets a shell as you.

With `E2E_X11=1` it also answers a session's `x11-req` the way sshd does: it
listens on `127.0.0.1:6000+N` (N from 10), gives the shell `DISPLAY=127.0.0.1:N.0`
and `E2E_X11_COOKIE` (the hex of the fake cookie the client sent), and opens an
`x11` channel back to the client for every connection a program makes there.

With `E2E_ALLOW_EXEC=1` the resource-monitor handler also runs the GPU section of
the real monitor command, so a fake `nvidia-smi` first on the fixture's PATH
shows up as GPUs (see `tools/e2e/gpu_stats_e2e.txt`).

With `E2ESSHD_KBI=1` it authenticates through one keyboard-interactive round
instead of a password: it asks `Password: ` and `Verification code: ` together
and accepts `secret` and `123456`. Password authentication is refused, so a
client that answers only one question cannot get in. Run it on a port of its
own (`E2ESSHD_KBI=1 /tmp/e2esshd 2223`) to drive the multi-factor login path.

With `E2ESSHD_KBI=menu` it logs in the way a bastion with a second factor
does: the password `secret` is a partial success, then one keyboard-interactive
request asks `1. OTP` / `2. EMAIL` above an `Option> ` line and, after `1`, for
`[OTP Code]: ` (accepting `123456`; see `tools/e2e/kbi_menu_e2e.txt`).

With `E2ESSHD_KBI=password` the only keyboard-interactive question is `Password: `
(accepting `secret`), which is how a default OpenSSH with PAM takes the password;
the plain password method stays refused (see `tools/e2e/vault_kbi_e2e.txt`).
