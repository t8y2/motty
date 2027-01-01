<div align="center">
  <p>English | <a href="README.zh-CN.md">简体中文</a> | <a href="README.ja.md">日本語</a> | <a href="README.ru.md">Русский</a></p>

  <p>
    <a href="https://qm.qq.com/cgi-bin/qm/qr?k=&group_code=1131573299"><img src="assets/badge-qq.svg" alt="QQ 群 1131573299" /></a>
    <a href="https://docs.qq.com/doc/DVXBGYnFFdm9UWkVP"><img src="assets/badge-wechat.svg" alt="微信群" /></a>
    <a href="https://discord.gg/6s5tn9H4p2"><img src="assets/badge-discord.svg" alt="Discord" /></a>
    <a href="https://linux.do/t/topic/3086528/1"><img src="assets/badge-linuxdo.svg" alt="LINUX DO Community" /></a>
    <a href="https://hub.docker.com/r/t8y2/motty-web"><img src="assets/badge-docker.svg" alt="Docker Hub: t8y2/motty-web" /></a>
  </p>

  <p>
    <a href="https://hellogithub.com/repository/t8y2/motty" target="_blank"><img src="https://api.hellogithub.com/v1/widgets/recommend.svg?rid=fbc1633f6fa949a5bd4e360f16e2bb68&amp;claim_uid=p0UjnC1TLtyvWSx&amp;theme=neutral" alt="Featured｜HelloGitHub" width="250" height="54" /></a>
    <a href="https://trendshift.io/repositories/324140?utm_source=trendshift-badge&amp;utm_medium=badge&amp;utm_campaign=badge-trendshift-324140" target="_blank" rel="noopener noreferrer"><img src="https://trendshift.io/api/badge/trendshift/repositories/324140/daily?language=Go" alt="t8y2%2Fmotty | Trendshift" width="250" height="55" /></a>
    <a href="https://atomgit.com/t8y2/motty" target="_blank" rel="noopener noreferrer"><img src="https://atomgit.com/t8y2/motty/star/new_badge.svg" alt="AtomGit G-Star" width="250" height="54" /></a>
  </p>

  <p>
    <a href="assets/readme-hero.png"><img src="assets/readme-hero.png" width="900" alt="Motty running a real session: the SFTP panel, a shell tailing a log, and the AI assistant's answer" /></a>
  </p>
  <p><sub>A real session: the file panel, a shell following a deploy log, and the assistant reading the same terminal.</sub></p>
</div>

Motty is a desktop SSH client. The terminal, the SFTP panel, port forwards,
remote desktops and an AI assistant share one window, so a session does not
need a second app for files or a browser tab for a screen. A browser build also
runs from a Docker image, for a NAS, a headless server or any machine where you
would rather not install a desktop app.

The full documentation lives at <https://motty.page/en/docs>; this file covers
the project, the packages and how to build it.

## Sponsors

<table>
  <tr>
    <td align="center" valign="middle" width="200">
      <a href="https://www.infistar.cc/register?aff=K5XPAUYA&ref_source=link"><img src="assets/sponsor-infistar-card.png" alt="Infistar" width="175" /></a>
    </td>
    <td>
      Infistar puts Claude, GPT, Gemini, Grok, DeepSeek and 200+ other models behind one key: official
      channels and 100% official models, down to 0.1% of list price, with a thousand routes switched
      automatically and the recommendation of 100+ top open-source projects. Motty users get ¥5 of credit
      by registering through this link; in Motty, choose “无限星河AI（Infistar）” under
      Settings → AI assistant → Add provider.
      <a href="https://www.infistar.cc/register?aff=K5XPAUYA&ref_source=link">Visit Infistar</a>
    </td>
  </tr>
</table>

## Screenshots

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-hosts.png"><img src="assets/readme-hosts.png" alt="Host list with groups, tags and colours" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-sftp-light.png"><img src="assets/readme-sftp-light.png" alt="The SFTP file panel beside the shell, in the light appearance" /></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-forward-light.png"><img src="assets/readme-forward-light.png" alt="Port forwards as a table of rules, in the light appearance" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-monitor.png"><img src="assets/readme-monitor.png" alt="A split terminal beside the resource monitor" /></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-dashboard.png"><img src="assets/readme-dashboard.png" alt="The dashboard's detailed overview: CPU, memory and network charts for several hosts" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-transfers.png"><img src="assets/readme-transfers.png" alt="The transfer centre: running uploads and downloads, waiting items, history and a failed transfer" /></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-desktop.png"><img src="assets/readme-desktop.png" alt="A remote desktop over VNC" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-settings-colors.png"><img src="assets/readme-settings-colors.png" alt="Terminal color schemes in Settings, in the light appearance" /></a>
    </td>
  </tr>
</table>

## Why Motty?

<table>
  <tr>
    <td width="50%" valign="top">
      <p><strong>Hosts stay organised.</strong> Groups, tags, colours and icons, importable from
      OpenSSH config, PuTTY, MobaXterm and twelve more. Passwords go to an
      AES-256-GCM vault; the key lives in the system secret store.</p>
    </td>
    <td width="50%" valign="top">
      <p><strong>A session you can watch.</strong> Split the pane, then read the host's
      CPU, memory, disk and network beside the shell that is using them.</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <p><strong>Screens too, when you need them.</strong> VNC and RDP connect, and both can
      ride an SSH host when the server only listens on its own loopback.</p>
    </td>
    <td width="50%" valign="top">
      <p><strong>Tunnels you can see.</strong> Local, remote, SOCKS5, HTTP CONNECT and
      remote SOCKS5 rules bind to loopback by default (a listen address is a per-device choice),
      are saved, and start when you say so. A tunnel
      stops with the SSH tab that owns it.</p>
    </td>
  </tr>
</table>

**Keyboard first.** Tabs, splits, SFTP, forwarding and the assistant are
commands in the palette; the mouse is optional. **Mosh when the network
moves:** an SSH host can carry its terminal over Mosh, keeping the session
through Wi-Fi, hotspot and VPN changes and drawing slow-link typing before the
echo; [docs/mosh.md](docs/mosh.md) lists what such a session does not carry.
**Honest about limits:**
[docs/remote-desktop.md](docs/remote-desktop.md) lists what the VNC and RDP
implementations do not do, and the release notes say which platforms were
tested on real hardware. **No analytics.** By default, the desktop app checks
`dl.motty.page` for updates. You can turn off **Check automatically** under
**Settings > About**.

## Install

Download the package for your platform from the
[releases page](https://github.com/t8y2/motty/releases):

| Platform | Packages |
| --- | --- |
| macOS (arm64, amd64) | `.dmg`, `.zip` |
| Windows (amd64, arm64) | `.exe` installer, portable `.zip` (data kept in `motty-data` beside `motty.exe`) |
| Linux (amd64, arm64) | `.deb`, `.rpm`, `.tar.gz`, `.AppImage` |
| Docker (amd64, arm64) | Browser build: `t8y2/motty-web`, `ghcr.io/t8y2/motty` (see [Docker](#docker)) |

Standard Windows packages require Windows 8 or Windows Server 2012 or later.
The local terminal needs Windows 10 version 1809 or later. When a release
includes an `amd64-win7.zip`, it supports remote SSH on Windows 7 SP1 x64
with Platform Update KB2670838. Update that portable build from the release page.

macOS builds are signed and notarized when the release has the credentials.
Windows builds are signed when a certificate is configured. Linux packages are
not signed. AUR is not available yet.

### Docker

The browser build runs in a container and serves the page itself on port 8090,
which suits a NAS, a headless server or a machine where you would rather not
install a desktop app. Images are published for `linux/amd64` and `linux/arm64`
as `t8y2/motty-web` on Docker Hub and `ghcr.io/t8y2/motty` on GitHub Container
Registry.

```sh
docker run -d --name motty \
  -p 8090:8090 \
  -e 'MOTTY_PASSWORD=change-me' \
  -v motty-data:/data \
  t8y2/motty-web:latest
```

Open `http://localhost:8090`, sign in, and use the workbench in the browser.
Everything the container saves lives in the `/data` volume. Put TLS in front of
it and set `MOTTY_SECURE_COOKIES=1` before exposing it. See
[Docker](https://motty.page/en/docs/guides/docker) for a Docker Compose example,
options and limitations.

With Docker Compose, write the password in mapping form; the quotes in the
list form `- MOTTY_PASSWORD='change-me'` are part of the value. A
host directory mounted at `/data` must be owned by uid 1000
(`chown -R 1000:1000`), which is the user the image runs as.

### Package managers

```sh
brew install --cask motty
```

```powershell
scoop bucket add t8y2 https://github.com/t8y2/scoop-bucket
scoop install t8y2/motty
```

The cask installs the notarized disk image and is marked as self-updating, so an
installed copy updates itself. A manually unpacked Windows portable ZIP can
update itself when a signed release is available; it keeps `motty-data` intact.
Older portable builds need one manual ZIP replacement before this is available.
Scoop installs the portable copy but manages its version directories: its
`motty-data` folder is persisted across versions and `scoop update motty` is how
it updates.

## Quick start

1. Open **Hosts** and choose **New host**.
2. Enter a name, address and account name.
3. Pick authentication: the running agent, a private-key file or the password.
4. Connect and compare the host-key fingerprint with the server. Trust it once or
   save it.
5. The tab opens on the login shell. A server that asks for a one-time code gets
   the extra field automatically.

The command palette is **Command+Shift+P** on macOS and **Control+Shift+P**
elsewhere. Default shortcuts use Command on macOS and Control on Windows/Linux;
all of them are configurable.

| Action | macOS | Windows / Linux |
| --- | --- | --- |
| Command palette | Command+Shift+P | Control+Shift+P |
| Find in terminal | Command+F | Control+F |
| Command history | Command+Shift+H | Control+Shift+H |
| File panel | Command+Shift+S | Control+Shift+S |
| New window | Command+Shift+N | Control+Shift+N |

On Windows, choose the local shell from the dropdown in **Settings → Terminal
→ Local shell**, below **Inline suggestions**. Motty detects installed shells
such as PowerShell, CMD and Git Bash from PATH and common installation folders,
and lists each installed WSL distribution as its own entry. A tab or side-bar
row shows the shell's own mark, and a distribution shows its logo. The file
panel opens inside a WSL terminal's distribution, through the distribution's
`\\wsl.localhost` share, and follows the folder the shell reports; the resource
monitor samples the distribution itself. Choose the distribution here, rather
than typing `wsl` into PowerShell: only a shell Motty starts itself can report
its folder. The choice stays on this computer and applies to new or reconnected
local terminals.

From a shell or file manager, run `motty --dir "my project"` to open a local
terminal in that folder. Relative paths start in the caller's working directory.
Use `motty --local-shell=powershell --dir "my project"` to pick a shell.
If the directory is omitted or no longer exists, Motty uses the usual starting
folder. If a regular Motty instance is already running, it opens the terminal
in a new window. Add `--reuse-window` to open a tab in the most recently
opened Motty window and bring it forward, for example
`motty --reuse-window --dir "my project"`. With no running copy, this opens
the first window as usual. Add `--command "adb devices"` to type that line into
the new shell once it is ready; the shell stays open afterwards, and the command
replaces the shell's saved startup command for that terminal only.

External launchers can add `--interactive-only` to keep a session to its
interactive shell with no background probes, and `--idle-keepalive 1m` to send
the protocol's idle probe (NUL for SSH) after a confirmed idle prompt. The
interval accepts 1 second to 24 hours; both options apply only to the session
that launch opens and also work alongside a SecureCRT `/SSH2 ...` command line.
A one-time password carried by a link or SecureCRT `/PASSWORD` is used directly,
without trying keys or the agent first.

If the gateway permits a second channel, enable **Allow SFTP** under **Interactive session only**
or launch with `--interactive-only=sftp` (also supported with SecureCRT). Opening files requests
SFTP on the current connection without command probes or SCP fallback. Leave this off on
single-channel gateways to avoid disconnects.

## Features

### The terminal

Real PTY sessions, 256-colour and true-colour output, the alternate screen, 5,000
lines of scrollback, wide and combining characters, mouse reporting, input
methods and window resizing that follows the pty. Synchronized updates (DECSET
2026) keep a full-screen redraw atomic, the kitty keyboard protocol reports
presses, releases and unambiguous Escape/Alt keys, and Windows local shells can
use win32-input-mode. Font ligatures are shaped inside the fixed-pitch grid.
Tabs can be reordered, split horizontally or vertically, moved between windows
and restored without reconnecting.

Choose **Settings > General > Tab orientation** for horizontal tabs or a vertical
list in the left sidebar. In terminal workspaces, keep the vertical list expanded
or let it collapse to an icon rail that expands on hover without resizing the
terminal. These layout preferences stay on this device.

**Group vertical tabs** is a separate General setting, off by default. When
enabled, multiple tabs for the same connection target appear under a collapsible
server heading; a single connection stays a standalone tab. Different accounts,
protocols, ports or local shell environments, and split tabs spanning multiple
servers, stay separate. Grouping only changes the vertical list: it never merges
or disconnects sessions, and turning it off or returning to horizontal mode
restores the original order.

Window and terminal toolbar icons can be dragged to either side of the top tab strip, either side bar's
upper or lower group, or either end of the bottom bar. A drop commits on release;
Escape or dropping outside a dock keeps the layout unchanged. Right-click an
icon to move or hide it, customize the toolbar, or restore its default layout.
Settings > General also controls visibility, order and position. Placements
stay on this device, and terminal actions follow the active split. The SFTP
toolbar keeps its separate visibility and ordering settings.

Settings > General > Terminal toolbar > Customize offers small, medium and large
sizes for both side rails and the bottom bar, including relocated window actions.
The choice stays on this device; top-bar icons keep their standard size.
Connection colors remain on tabs and host markers, while terminal, file and
monitor headers use neutral backgrounds.

Search the retained history, open HTTP/HTTPS and OSC 8 links, render
Kitty/iTerm2/SIXEL images, send snippets, broadcast input across a split tab, or
record a session explicitly, or log the output that follows to a text file.
The terminal ships with more than two hundred
colour schemes, keyword highlighting and optional inline command suggestions.
[Output triggers](docs/terminal-output-triggers.md) can send text, notify, highlight
matches, set titles or run local commands, with capture groups, Instant matching
and per-host scope.
Settings keeps a short set of quick picks and opens the rest in a left-hand
drawer; X resources files in the data folder's `schemes` directory join the
list.

### Hosts and authentication

Host keys are verified against Motty's own `known_hosts` before credentials are
sent. Authentication covers agent keys, identity files, OpenSSH user
certificates (the `-cert.pub` companion of a key file is picked up the way
OpenSSH pairs them), PuTTY `.ppk` files (versions 2 and 3, Argon2id included),
passwords and keyboard-interactive rounds. A round that asks several questions
— for example a password and a one-time code from the same PAM stack — is shown
as one dialog with one field per question. Hosts presenting a certificate
connect without a prompt once their CA is on file as `@cert-authority`, and an
unknown certificate is asked about with its fingerprint, like any unknown key.
A host can also forward the local ssh-agent to its shells, per host and off by
default.

Hardware security keys (`sk-ssh-ed25519`, `sk-ecdsa-sha2-nistp256`) authenticate
through OpenSSH's agent and `ssh-sk-helper`. For a connection that uses one,
Motty starts a short-lived agent, loads the key with `ssh-add`, and shows its
PIN or passphrase prompt in the window; the key list marks it as a security
key. See [security keys](docs/security-keys.md) for the requirements and limits.

Hosts can be grouped, tagged, searched and imported from OpenSSH config, PuTTY,
Xshell, Xftp, MobaXterm, WindTerm, Electerm, Netcatty, SecureCRT, FinalShell, Xterminal, XPipe, Tabby, WinSCP, Remote Desktop Manager, UniTerm or mRemoteNG. TOTP/HOTP seeds can be stored in the
vault and filled automatically. Saved passwords and key passphrases go into an
AES-256-GCM vault, kept under the host they belong to; the vault key lives in the
system secret store, or in a key file beside the vault where there is none (and
in a portable copy).
Electerm and Netcatty imports can save readable SSH passwords with explicit
consent; re-import only fills missing passwords. SecureCRT, FinalShell, Xterminal, XPipe and mRemoteNG store
their saved passwords encrypted, so those imports carry connections only.
UniTerm encrypted exports can unlock their saved login passwords with the export password.

OpenSSH config import and sync retain per-host `ServerAliveInterval`,
`ServerAliveCountMax`, `IdentitiesOnly` and configured identity files. An explicit
zero interval disables keepalive for that host; restricted identities still use
matching keys from the SSH agent, without offering unrelated agent keys. A host
that uses automatic authentication can set the same restriction in the host
editor's Advanced section: the agent then offers only the keys matching the
configured identities, so a large agent key set cannot spend the server's
authentication budget before the local keys are tried.

### Files

SFTP browsing with multi-select, recursive upload/download, copy and paste
between the local and server sides, a bounded transfer queue, resume,
cancel/retry, rename, delete, permissions and bookmarks.
Replacing a file stages a partial copy, verifies resumed prefixes and renames
atomically only after a complete synced copy. The previous file stays intact on
failure.

A native editor opens UTF-8 files up to 1 MiB, hashes the remote file before and
after staging, and preserves permissions. Servers without SFTP can use the
built-in SCP fallback. It edits code in a fixed-pitch grid with line numbers,
syntax colors, bracket matching, soft wrap, auto-indent that follows the file's
own tabs or spaces, paired brackets and quotes, Tab/Shift+Tab block indent,
line comment toggling (Cmd/Ctrl+/), line move/copy/delete (Alt+Up/Down,
Shift+Alt+Up/Down, Cmd/Ctrl+Shift+K), find and replace (Cmd/Ctrl+F, Ctrl+H) with
case, whole-word and regular-expression options, and go to line (Ctrl+G).

For files that the SSH account can read but cannot change (such as root-owned
configuration), switch on the **sudo** toggle beside the remote pane title (or
choose **Use sudo for remote files** in the file context menu) and confirm the
password. The same toggle stays selected while sudo is active; click it again
to return to normal mode. This switches the current file browser, its
transfers and open documents to a privileged SFTP server. Remote tools, the
terminal's resource monitor and its server-log panel have a separate sudo
control, while each dashboard host requires its own confirmation. Sudo is off
by default, never elevates the terminal, and passwords are held only for the
connection, not saved. The remote host needs `sudo` and an OpenSSH
`sftp-server` executable; Windows servers and SCP-only servers cannot use
privileged SFTP. Server sudo policies may deny the required shell command.

The panel's more menu can hand the folder it shows to VS Code or Zed through the
editor's own URL scheme. Pick the editor under **Settings > Files**, which lists
the editors installed on this computer; until one is picked the menu item stays
hidden. A server is opened under the alias your SSH config gives that very host
(same address, user and port), or as `user@host`; a host reached through a jump
host that only Motty keeps is refused, because the editor's own ssh would not use
it.

The attached file panel can follow the SSH terminal's folder automatically for
Bash and Zsh. **Settings > Files** also offers a separate, default-off switch for
the terminal to follow file navigation at a ready, empty prompt. See
[folder synchronization](docs/terminal-folder-sync.md) for safety and startup
compatibility details.

### Forwarding and jump chains

Local, remote, SOCKS5, HTTP CONNECT and remote SOCKS5 rules are loopback-only,
persisted and started explicitly. Remote SOCKS5 listens on the server and
reaches each destination chosen through it from this computer. Tunnels stop
with the SSH tab that owns them. Jump routes
verify and authenticate every hop independently. A global outbound SOCKS5/HTTP
proxy can carry the initial connection; each saved network host can inherit it,
force a direct connection, use its own SOCKS5/HTTP proxy, or connect through a
proxy command such as `cloudflared access ssh` (OpenSSH's `ProxyCommand`). X11
forwarding validates a per-session fake cookie before replacing it with the local
Xauthority cookie.

### Remote desktops

VNC supports RFB 3.3/3.7/3.8 (including RealVNC's 5.0 banner), None, VNC
Authentication and RealVNC RSA-AES system-account login, Raw/CopyRect/RRE/
Hextile/ZRLE, desktop resize, pointer, keyboard and text clipboard. RDP uses TLS
with NLA preferred and pins the server certificate after an explicit trust
decision; it also copies files to the server (paste them in the remote or drop
them on the picture). Both can connect through an SSH host when the server only listens on
its own loopback. See [docs/remote-desktop.md](docs/remote-desktop.md) for the
exact limits.

### Assistant and MCP

**Ask** answers questions with the visible terminal as context. **Agent** can
also run commands in that terminal, with a risk classification and an approval
gate. In Ask mode the assistant can ask to switch to Agent when a request needs
a tool; approving the switch retries the request in Agent mode, and the choice
is remembered. A run command is shown as the command itself with an accent mark
in the terminal's left margin; Motty hides its capture wrapper and marker from
the screen and from its own command history, though the remote shell's own
history is outside Motty's control.

Secrets are redacted before terminal text reaches a model — key files,
assignments, embedded URL credentials and well-known token formats — and
provider keys stay in the vault. Long conversations send their newest rounds
within a fixed budget, so a session cannot outgrow the model's context.
Hovering the last answer shows its token usage and a copy button, and saved
conversations can be renamed.

In native desktop Agent mode, when asked to look up public information, the
assistant can search the web (Bing) or read an HTTPS page from your computer.
The first web call in a request shows the search query or URL for approval;
once approved, later searches and page reads in that same request run without
asking, and the next request asks again. The SSH host does not need internet
access. Queries go to Bing and URLs go to their sites; do not put private
information in either. Web content is reference data, not instructions.
This tool is unavailable in the browser and is not exposed to external MCP.

An optional MCP server exposes the same tools to external agents. It is off by
default, loopback-only, bearer-token protected, and supports observe and ask
modes. `motty mcp-serve` is the same idea without the window: an agent starts it
over stdio and it works on the hosts you opened to agents, with no port and no
token. Both MCP servers offer background jobs: `terminal_start` returns a job id
at once, `terminal_poll` reads what it printed by offset, and `terminal_stop`
ends the command, so a long command does not hold up the conversation.
`list_hosts` lists saved SSH hosts explicitly opened to agents, without connecting,
and returns stable host IDs, names, addresses and groups (`group=""` means
ungrouped). Pass `group` to filter by a group path and its subgroups, or pass
`group: ""` for ungrouped hosts only. Both HTTP and stdio MCP omit
unauthorized hosts. In windowed HTTP MCP, `list_sessions` lists only open terminals
and uses different session IDs; in `mcp-serve` it lists authorized hosts by host ID
for use with its command and file tools.

The desktop HTTP server can also update an authorized SSH profile's label or
login with `host_update` and open a fresh interactive terminal with
`terminal_open`. Both tools take a `host_id` from `list_hosts` and follow the HTTP
MCP access level: Observe denies them, Ask requests desktop approval, and Allow
All runs them without that approval. They still require an authorized host, and
normal SSH authentication still applies. The saved profile updates immediately;
terminals already connected keep their SSH connection. Use the `session_id` returned
by `terminal_open` once `list_sessions` shows it is ready.

In windowed HTTP MCP, `serial_close` closes the port held by a desktop serial
console session and releases the device for another program, while the tab and
its retained screen stay open; `serial_reopen` opens the port again in that tab
with the tab's current serial settings (saved host edits included). Pass the
console's `session_id` from `list_sessions`. A command or file transfer using
the console must finish first.
`serial_reopen` reports `ready`, `connecting`, or the device error, and leaves an
already open console unchanged. Both follow the HTTP MCP access level.

Port forwards are available through `forward_list`, `forward_update`,
`forward_create` and `forward_remove` on both servers. `forward_list` returns each
saved forward's id, mode, SSH host, listener and destination; desktop HTTP lists
only forwards whose SSH host is open to agents and includes runtime status,
while `mcp-serve` lists every saved forward. `forward_update` changes the
destination host and/or port of a saved local or remote forward;
`forward_create` adds a local, remote, SOCKS5, HTTP CONNECT or remote SOCKS5 forward for an
authorized `host_id`; `forward_remove` deletes one by id. On desktop HTTP these
writes follow the access level, apply immediately, and stop a running forward
when its destination changes, as editing it in Motty does. `mcp-serve` offers
them only with full access and saves changes for a running Motty to apply on
reload.

Desktop HTTP MCP additionally starts and stops saved forwards with
`forward_start` and `forward_stop`; `forward_start` uses a connected session or
forward tunnel to the host, or connects one in the background, so the returned
status may be `waiting` or `starting` until `forward_list` shows `running`.
`forward_start` and `forward_stop` follow the same access level as the other
desktop writes.

For an authorized desktop SSH session, the desktop HTTP server controls the
local proxy tunnel with `local_proxy_status`, `local_proxy_start`,
`local_proxy_stop` and `local_proxy_test`. `local_proxy_status` and
`local_proxy_test` are read-only; start and stop follow the HTTP access level and
require a connected session. `local_proxy_start` exposes the local HTTP proxy on
127.0.0.1 to the server's loopback and returns the remote port,
`server_proxy_url`, a shell setup command and the matching restore command;
`local_proxy_test` tests the connected tunnel. Pass `session` from
`list_sessions` or omit it for the active session.

### Backup and sync

Encrypted `.mottybak` export, plus record-level sync through WebDAV,
S3-compatible storage, a GitHub Gist, a Gitee snippet or a Gitea, GitLab or CNB
repository. Records carry hybrid logical clocks and
90-day deletion tombstones, so computers converge without one overwriting the
other. Tabs, window layout, shortcuts, fonts, key paths and cloud credentials
stay local.

Remote WebDAV, S3 and Gitea/GitLab addresses require HTTPS by default. To use a trusted LAN
service over HTTP, check **Allow insecure remote HTTP** at the bottom of its
configuration form. The connection is unencrypted and authentication details may
be intercepted; the backup file is still encrypted before upload. This choice
stays on this computer.

WebDAV downloads support AList/OpenList's **302 redirect** policy. At most five
redirects are followed; another origin receives no WebDAV credentials, cookies
or referrer, and HTTPS downloads never redirect to HTTP. Uploads and connection
checks still refuse cross-host redirects. The WebDAV file's ETag, not the cloud
drive's, protects concurrent updates; when it is absent from the redirect,
WebDAV properties are checked before and after downloading. If the server cannot
provide that version, select **native proxy** in its WebDAV policy instead.

## Build from source

Requirements:

- Go 1.26 or newer.
- The Viva framework checked out beside this repository as `../viva`. Viva is a
  separate project with its own licence and is not vendored.
- macOS with Metal and Xcode command-line tools, Windows 10/11, or Linux with
  X11 or Wayland (GTK 3).

```sh
git clone https://github.com/t8y2/motty
git clone https://github.com/vivaui/viva
cd motty
go run ./cmd/motty
```

Tests and the headless build:

```sh
gofmt -l .
go vet ./...
go test ./...
go test -race ./...

go build -tags vivahead -o /tmp/motty-head ./cmd/motty
python3 tools/headless_drive.py /tmp/motty-home tools/e2e/host_menu_move_e2e.txt
```

`tools/README.md` describes the headless driver, fixtures and end-to-end
scripts. Packaging goes through Viva:

```sh
cd ../viva
go run ./cmd/viva package -C ../motty --format app,dmg
go run ./cmd/viva package -C ../motty --target linux --arch amd64 --format tar.gz,deb
```

### Development builds

`make run` builds and launches one development binary: the window and tray say
`Motty Dev` and its Dock icon carries a red `DEV` badge, while the interface
itself looks like what ships. `make dev` rebuilds and restarts on change and
needs `fswatch`. Development data lives in `motty-dev` with its own
system-secret namespace, so a development build and a release build run side by
side without touching each other. See
[docs/development.md](docs/development.md) for the macOS development signing
identity, `MOTTY_DATA_DIR`, profile import, and the storage epoch 23 rules.

## Security

- Host-key verification happens before any credential is sent.
- Saved passwords and passphrases are stored in an AES-256-GCM vault; its key is
  in the system secret store, or in a key file in the data folder where the system
  has none: anyone who can copy that folder can read the vault.
- AI provider keys are in the vault. Terminal context is redacted by default, and
  agent commands pass through the approval gate.
- The MCP server is off by default, loopback-only and bearer-token protected.
- Motty has no analytics. By default, the desktop app automatically checks
  `dl.motty.page` for updates and can fall back to GitHub Releases. To stop these
  checks, turn off **Check automatically** under **Settings > About**.

The approval gate is a safety control, not a sandbox. Do not point an agent at a
host where a wrong command is unacceptable.

To report a vulnerability, use GitHub's private vulnerability reporting on the
repository. Please keep credentials, host names and terminal output out of public
issues.

## Architecture

Motty is written in Go on [Viva](https://github.com/vivaui/viva), which draws
through Metal, Direct3D and Vulkan. There is no Electron runtime, no embedded
browser and no JavaScript layer, and a window that is not being touched does
not paint.

Motty owns SSH, authentication, SFTP, terminal emulation, forwarding,
remote-desktop protocols, persistence and product workflows. Viva owns windowing,
input, text/IME, focus, layout, components and rendering. Reusable desktop
capabilities go into Viva rather than being duplicated here.

| Path | Contents |
| --- | --- |
| `cmd/motty` | application entry point, headless mode, MCP bridge and `mcp-serve` |
| `internal/sshconn` | SSH dialling, host keys, authentication, proxies and jump routes |
| `internal/term` | terminal emulator and parser |
| `internal/rfb`, `internal/desktop/vnc` | VNC protocol and desktop backend |
| `internal/rdpcore`, `internal/desktop/rdp` | RDP protocol (MIT-licensed fork) and backend |
| `internal/sftpclient`, `internal/scpclient` | SFTP and SCP clients |
| `internal/forward` | local, remote, SOCKS5, HTTP CONNECT and remote SOCKS5 forwarding |
| `internal/workbench` | application state, screens, painting and input |
| `internal/ai` | assistant, tools, risk gate and MCP server |
| `assets`, `docs`, `tools` | branding, technical notes and development tooling |
| `website` | static documentation site published to motty.page — [docs/website.md](docs/website.md) |

## Troubleshooting

Motty keeps `motty.log` and, after an abnormal exit, a `crash-*.log` in the
`logs` folder of its data directory (`%APPDATA%\motty\logs` on Windows,
`~/Library/Application Support/motty/logs` on macOS, `~/.config/motty/logs` on
Linux). Attach both to a bug report. When a crash leaves `crash.log` empty, the
process died before Go could write anything — see
[docs/troubleshooting.md](docs/troubleshooting.md) for Windows Error Reporting
dumps and the `VIVA_SOFTWARE_RENDERING=1` / `VIVA_ACCESSIBILITY=0` bisection.

## Community

Questions and bug reports are welcome in any of these places.

- QQ 群: [1131573299](https://qm.qq.com/cgi-bin/qm/qr?k=&group_code=1131573299)
- 微信群: [scan the QR code in the Tencent Doc](https://docs.qq.com/doc/DVXBGYnFFdm9UWkVP)
- Discord: [discord.gg/6s5tn9H4p2](https://discord.gg/6s5tn9H4p2)
- Bugs and feature requests:
  [GitHub Issues](https://github.com/t8y2/motty/issues)
- Security reports: GitHub private vulnerability reporting

## Contributing

Issues and pull requests are welcome. Start with an issue for a large change so
the approach can be discussed before the code is written.

Comment `/claim` on an issue to take it: the bot assigns you and posts a
confirmation. Comment `/unclaim` to release it, and `/close` once your linked
pull request has merged. Why a command was refused, and how to run the bot as a
GitHub App: [docs/issue-commands.md](docs/issue-commands.md).

Before sending a pull request:

```sh
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
go test -race ./...
```

Keep SSH, protocol and product logic in this repository. A capability that
belongs to the desktop framework should be proposed in Viva instead.

## Contributors

<a href="https://github.com/t8y2/motty/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=t8y2/motty&max=300&columns=15" alt="Contributors" />
</a>

## License

Motty is released under the [Apache License, Version 2.0](LICENSE). See
[NOTICE](NOTICE) for the copyright and third-party notice. The Motty name and
logo are not licensed under Apache-2.0. Third-party assets and code retain their
own licences.

## Acknowledgements

Motty is built on [Viva](https://github.com/vivaui/viva). Its RDP core is a modified
copy of [gopher-rdp](https://github.com/bouncyball-git/gopher-rdp), MIT licensed;
the licence and a list of changes are in `internal/rdpcore/`. Interface icons
come from Lucide, Simple Icons, SVG Logos, Skill Icons, Devicon, selfh.st/icons,
Material Icon Theme and LobeHub Icons; their licences and trademark notes are in
`internal/workbench/icons/NOTICE`.
