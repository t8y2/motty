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
  -e MOTTY_PASSWORD='change-me' \
  -v motty-data:/data \
  t8y2/motty-web:latest
```

Open `http://localhost:8090` and sign in with `MOTTY_PASSWORD`.
For local-only use, bind `-p 127.0.0.1:8090:8090` and keep the password or
token configured.

## Data

Everything the container saves lives in the `/data` volume: configuration, known
hosts, saved password and vault key, RDP and VNC certificate pins, command
history, session logs and the assistant's data. Keep the same volume when
upgrading the image. A host directory works too if it is owned by uid 1000. A
desktop `config.db` placed in the volume seeds the configuration.

## TLS and access control

Configure the TLS reverse proxy to preserve the browser's `Host` (including
any non-default port) and `Origin`. Set `-e MOTTY_SECURE_COOKIES=1` for HTTPS
origin checks and secure cookies, including when using token authentication.
To accept only a specific Host, set `-e MOTTY_PUBLIC_HOST=relay.example.com`
(include the port if non-default).

You can also authenticate with a fixed token through `-e MOTTY_TOKEN=...`, and use
`-allow host:port,...` to restrict the targets the relay dials on behalf of the
page, such as remote forward destinations.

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
