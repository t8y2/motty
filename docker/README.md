# Motty — browser build

The Motty SSH workspace in a container: terminal, SFTP, port forwarding, VNC/RDP
desktops and an AI assistant in one browser page.

Images are published for `linux/amd64` and `linux/arm64` as
`t8y2/motty-web:<version>` and `t8y2/motty-web:latest`. The same images are
published at `ghcr.io/t8y2/motty`.

## Run

```sh
docker run -d --name motty \
  -p 8090:8090 \
  -e 'MOTTY_PASSWORD=change-me' \
  -v motty-data:/data \
  t8y2/motty-web:latest
```

Open `http://localhost:8090` and sign in with `MOTTY_PASSWORD`.
For local-only use, bind `-p 127.0.0.1:8090:8090` and keep the password or
token configured.

Replace `change-me` with your password. In Docker Compose, use a mapping
under the Motty service.

```yaml
environment:
  MOTTY_PASSWORD: 'change-me'
```

This sets the password to `change-me`. In a list entry such as
`- MOTTY_PASSWORD='change-me'`, the single quotes become part of the password.
In a NAS or container UI, enter the raw value in the password field. Recreate
the container with the same data volume after changing the environment.

## Data

Everything the container saves lives in the `/data` volume: configuration, known
hosts, saved password and vault key, RDP and VNC certificate pins, command
history, session logs and the assistant's data. Keep the same volume when
upgrading the image. A host directory works too if it is owned by uid 1000. A
desktop `config.db` placed in the volume seeds the configuration.

If a bind mount gives `open /data/config.db: permission denied`, check that
the container user (`1000:1000`) can read and write the directory and any
existing database files. The container can stay unprivileged.

## TLS and access control

Configure the TLS reverse proxy to preserve the browser's `Host` (including
any non-default port) and `Origin`. Set `-e MOTTY_SECURE_COOKIES=1` for HTTPS
origin checks and secure cookies, including when using token authentication.
To accept only a specific Host, set `-e MOTTY_PUBLIC_HOST=relay.example.com`
(include the port if non-default).

You can also authenticate with a fixed token through `-e MOTTY_TOKEN=...`, and use
`-allow host:port,...` to restrict the targets the relay dials on behalf of the
page, such as remote forward destinations.

## MCP

In **Settings > MCP**, choose authorized SSH hosts, enable HTTP MCP and copy
the client configuration. The relay serves Streamable HTTP at `/mcp` on the
existing port. Use HTTPS for remote access. Forward the `Authorization` and
`Mcp-Session-Id` headers and allow WebSocket upgrades on `/mcp/approvals`.
Use the separate MCP bearer token. Resetting it or switching the service off
invalidates the old configuration.

The service starts disabled, with read-only access by default. Clients use
their own SSH connections to saved hosts, even with the browser closed. In
Ask mode, requests that need human approval fail if no signed-in page can
answer. Keep the `/data` volume to preserve settings and host grants.

## Limitations

- The page has no local file list, so the file panel only shows remote files.
- Remote forward destinations are dialed from the container's network, not from
  the computer running the browser.
- Desktop-only local file features are hidden: linked Markdown notes, OpenSSH
  config sync, the terminal output log, ZMODEM/XMODEM/YMODEM/trzsz, background
  pictures, the custom external editor and importing another client's session
  files.
- The page neither checks for nor downloads updates; upgrade by replacing the
  image and keeping the data volume.

## Links

- Documentation: https://motty.page/en/docs/guides/docker
- Source code (Apache-2.0): https://github.com/t8y2/motty
