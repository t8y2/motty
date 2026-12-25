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

Open `http://localhost:8090` and sign in with `MOTTY_PASSWORD`. A
container listening on a non-loopback address requires a password or token;
for local-only use, bind `-p 127.0.0.1:8090:8090` and leave it unset.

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
upgrading the image. A desktop `config.db` placed in the volume seeds the
configuration.

If a bind mount gives `open /data/config.db: permission denied`, check that
the container user (`1000:1000`) can read and write the directory and any
existing database files. The container can stay unprivileged.

## TLS and access control

Put a TLS-terminating reverse proxy in front of the container and set
`-e MOTTY_SECURE_COOKIES=1` so the login cookie is only sent over HTTPS. You can
also authenticate with a fixed token through `-e MOTTY_TOKEN=...`, and use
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
