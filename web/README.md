# Motty Web (spike)

The Motty workbench compiled to WebAssembly. The page renders the workbench;
the relay serves it, runs each SSH session (`/session`) and remote-desktop
client (`/desktop`) over WebSockets, and keeps the deployment's state on disk.
The servers the page reaches see connections from the relay.

## Run

```sh
./tools/build-web.sh                 # build/web/motty-full.wasm and its page
go build -o /tmp/motty-relay ./cmd/motty-relay
(cd tools/e2esshd && go build -o /tmp/e2esshd .)   # any SSH server works

/tmp/e2esshd 2222
# Set MOTTY_PASSWORD in the environment before starting the relay.
/tmp/motty-relay -listen 127.0.0.1:8090 -static build/web
```

Open `http://127.0.0.1:8090/`, sign in, search for `user@host:port`, and
connect. The relay requires credentials even on loopback. Set
`MOTTY_PASSWORD` for the browser login. The HttpOnly session cookie lasts
seven days. After three wrong passwords the login asks for a code, and
after five it pauses new attempts. `/logout` ends the session. For development
you can instead set `MOTTY_TOKEN` and open `/full.html?token=...`. Use a
random token and keep URLs containing it private.

Serve the page and WebSockets from the same origin. Each upgrade requires a
single matching `Origin`, including scheme and port. A loopback listener
accepts only `localhost` and loopback IPs by default. Behind a reverse proxy,
preserve the original `Host` (including any non-default port) and `Origin`.
Set `MOTTY_PUBLIC_HOST=relay.example.com` to restrict requests to that host
or to serve a public name through a loopback listener. Include any non-default
port, for example `relay.example.com:8443`. For HTTPS set
`MOTTY_SECURE_COOKIES=1` even in token mode so the relay checks for HTTPS
origins. Health checks at `/healthz` need no credentials but must use an
allowed Host.

The relay:

- serves the page and the `.wasm` with `application/wasm`; the build also
  writes `motty-full.wasm.br` and `.gz`, which the relay sends to browsers that
  accept Brotli (about 16 MB instead of 85 MB; gzip is about 20 MB) and
  revalidates with an ETag, so a reload does not fetch the module again;
- accepts `GET /forward?token=...` as a WebSocket that binds one listener on
  the relay for a page's forward. The page asks for the address, and every
  accepted connection is carried to the page in multiplexed frames; the relay
  never dials the forward's destination, the page's SSH connection does;
- serves `GET /shell?token=...&cols=..&rows=..` as a PTY running this machine's
  login shell, so the page's local terminal works. `-shell` defaults to true;
  `-shell=false` removes the endpoint;
- keeps all of the page's state under `-data` (`build/web-data` by default):
  `config.db` holds the configuration records, `known_hosts` the trusted keys,
  `vault.json` and `vault.key` the saved passwords, `history.db` the command
  history, `session-logs.db` the connection journal. The relay is the
  authority: `GET /state` loads the page's read-through cache and
  `POST /state/commit` commits every record change to the SQLite database
  before returning; `POST /state/merge` persists records received from cloud
  sync, and `/state/observe`, `/state/prune` and `/state/stamp` keep the
  relay's clock and tombstones authoritative; `/known-hosts`, `/vault`, `/vault-key`, `/history`,
  `/sessionlog/*`, `/rdp-pins`, `/ai/sql` and `/ai/run` are called over the
  same authenticated origin. Point `-data` at a directory containing a desktop
  `config.db` (as `config.db`) to start the page from that configuration. The
  vault and its key share the volume: the encryption protects copies and
  backups of it, not a host that is itself compromised;
- keeps device-local values (window and workspace layout) in the browser's own
  storage, not on the relay;
- refuses a wrong token (403) and, given `-allow host:port,...`, any direct
  forward-dial target not on the list. The token can also come from
  `MOTTY_TOKEN`, which is how a container passes it.

## Docker

```sh
./tools/build-docker.sh          # amd64; GOARCH=arm64 for an arm64 host
docker run --rm -e MOTTY_PASSWORD=change-me \
  -p 8090:8090 -v motty-data:/data motty-web:dev
```

Release tags also publish multi-architecture images to
`ghcr.io/t8y2/motty:<version>` and `:latest`, and to Docker Hub as
`t8y2/motty-web:<version>` and `:latest` when the repository has
`DOCKERHUB_USERNAME` and `DOCKERHUB_TOKEN` secrets, from the release workflow;
ordinary `main` pushes do not publish an image.

Open `http://127.0.0.1:8090/`, sign in, and use the page. Everything the
container saves lives in the `/data` volume (`config.db`, `known_hosts`,
`rdp_certificates`, `vault.json`, `vault.key`, `history.db`,
`session-logs.db`), so a named volume survives image upgrades; a host
directory works too (`-v $PWD/motty-data:/data`, owned by uid 1000). The
image runs as uid 1000 and requires a password or token. Before exposing it,
configure a TLS reverse proxy as described above and pass
`-e MOTTY_SECURE_COOKIES=1` to the container.
`-shell=false` removes the container's local shell.

## What works

- Browser login: a password on the server, an HttpOnly session cookie, a code
  after three wrong attempts, and `/logout`. Token mode requires an explicit
  `MOTTY_TOKEN` or `-token` instead.
- The whole workbench UI: host list, settings, tabs, terminal, dialogs.
- Hosts and settings persist on the relay: a reload, or another browser on the
  same relay, gets them back. Host keys the user trusts, passwords the user
  saves, command history (once 记住命令 is on) and the session journal persist
  the same way; device-local layout stays in the browser. The cloud-sync
  account and its category selection are shared by every browser through the
  relay, while its password stays in the relay's vault and none of it is
  uploaded as part of the synced configuration.
- The browser encrypts and merges backups locally. It sends storage credentials
  and encrypted files to the same-origin `POST /sync` endpoint over the relay
  connection. Use HTTPS outside loopback. The relay performs connection tests
  and reads and writes for WebDAV, S3, snippets and Git repositories. Storage
  addresses (including localhost) resolve from the relay. Use a GitHub token
  for Gist in Web mode. The relay does not use its own GitHub CLI login.
- SSH: host-key confirmation, password and keyboard-interactive prompts, PTY
  sessions, terminal input and output.
- Telnet: the relay dials the device through the same direct session stream
  (`dial_direct`) as remote-forward destinations, so the device sees the
  relay's network.
- Quick connect (`user@host:port`) and the terminal tab.
- Port forwards. A page cannot bind a port, so a local forward's listener runs
  on the relay and each connection is carried over the page's SSH connection;
  publish the port from the container (`-p 8080:8080`) to reach it from
  outside. SOCKS5 and HTTP CONNECT forwards use the same listener. A remote
  forward listens on the SSH server as it does on the desktop, and its
  destination is dialed from the relay's network through the session protocol
  (`dial_direct`), which is the page's client network.
- Remote desktops: the relay runs the VNC, RDP and SPICE clients and sends
  framebuffer rectangles to the page, which paints them and sends pointer,
  keyboard, text and clipboard input back. The server identities the user
  trusts (RDP certificates, VNC server keys) are kept on the relay beside
  `known_hosts`. RDP audio, microphone redirection and local drive sharing are
  not part of the server-rendered path.
- The terminal rings its bell with a short Web Audio tone, because a browser
  exposes no system-sound API.
- Updates come with the deployment: the settings offer no update check or
  download, because the desktop application's release feed is not what a
  container installs from. Rebuild the image (and its data volume stays).
- The assistant: providers, models, conversations and the chat itself. The
  assistant's store keeps its SQLite database on the relay (`/ai/sql`). The
  agent loop itself also runs on the relay: the page sends the conversation
  and provider settings over `/ai/run`, the relay streams model output and
  tool-call events back, and the browser answers each tool call by running
  the local gate (approval dialogs, terminal and desktop tools) where the
  sessions and UI live. Provider HTTP therefore comes from the relay directly;
  the model-listing and connection-test calls still use `/ai/http`. Saved API
  keys stay in the relay's vault; a key in use is sent to the relay over the
  authenticated `/ai/run` socket for that run and is not persisted there.
- Remote files: the SFTP pane browses, renames, deletes and edits the
  server's files as it does on the desktop. Upload, folder upload and download
  use the browser's own file, directory and save dialogs, through the transfer
  engine (staged partials, conflicts, progress, pause and cancel); uploading a
  folder recreates its relative tree on the server, and downloading one folder
  saves it as a zip archive (a browser save dialog writes one file, so several
  selected items with a folder among them are refused). A page has no local
  file list, so the local pane is absent.
- Local shells.

## What is missing

- **Desktop-only local-file features** are hidden in the page: linked Markdown
  notes, OpenSSH config sync, the terminal output log, terminal packet-transfer
  tools (ZMODEM, XMODEM/YMODEM, trzsz), background pictures, the custom external
  editor, and importing another client's session files.
- **Remote-forward destinations on your own machine**: the browser has no
  local network, so that side of a remote forward is the relay's.
- **Server-side core**: the relay owns the SSH core, the remote desktop
  protocols, persistence and the assistant's agent loop. The page's
  `workbench.Connection` adapter speaks `/session` to a relay-side `sshconn`
  session (shells, commands, SFTP, forwarding, host-key/password prompts,
  shell integration and shared tabs) and `/desktop` to the relay's
  VNC/RDP/SPICE clients. The relay keeps configuration (`config.db`), trusted
  hosts, vault and vault key, command history, session journal, RDP pins and
  the assistant database; the page commits every change to those endpoints
  synchronously and keeps only read-through caches. The design is recorded in
  `.private/decisions/0042-web-runs-the-ssh-core-on-the-server.md`.
- **Size**: the current build is about 84.5 MB uncompressed, 16.1 MB with
  Brotli and 19.8 MB gzipped. The page build omits the desktop-only
  session-import parsers and their archive/crypto dependencies, no longer
  links the VNC/RDP/SPICE client stacks (the relay runs them), and the desktop
  Nerd Font lives outside the modules the page links; the rest is the workbench
  UI and Viva.
