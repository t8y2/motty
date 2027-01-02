# tsshd connections

A host can run its SSH session over [tsshd](https://github.com/trzsz/tsshd)
instead of a plain TCP SSH connection. Like Mosh and Eternal Terminal, tsshd
keeps sessions alive across Wi-Fi/cellular/VPN switches, sleep and packet loss;
unlike Mosh and Eternal Terminal, tsshd multiplexes shells, SFTP file browsing,
remote commands and TCP port forwarding over the same roaming QUIC connection.

Enable it in the host form: **New Host → tsshd**. All SSH settings (address,
port, user, password or key, one-time codes, host key trust and outbound proxy)
are reused for the bootstrap.

## How it works

1. Motty authenticates to the remote host over SSH and runs `tsshd` (with
   optional `--port` from the host's **tsshd port range** field, or `--tcp`
   when the host connects through an outbound HTTP/SOCKS5 proxy).
2. `tsshd` forks into the background, binds a UDP port (61001–61999 by default,
   or the configured port range), and prints its port, proxy key and mutual-TLS
   certificates as JSON.
3. Motty connects to `tsshd` over QUIC (UDP by default, or framed TCP when an
   outbound proxy applies) and closes the bootstrap SSH connection.
4. Interactive terminals, tab sharing, SFTP, remote commands/monitoring and
   local/remote TCP port forwards run over the roaming `tsshd` connection.

## Requirements

- `tsshd` (v0.1.6 or newer) installed on the remote host.
- UDP reachability to the port range `tsshd` listens on (61001–61999 by default,
  or the custom range set in the host form). When an outbound HTTP/SOCKS5 proxy
  is configured for the host, Motty automatically passes `--tcp` and dials
  through the proxy.
- Jump hosts are not supported for tsshd yet, and X11/ssh-agent forwarding is
  disabled for tsshd hosts in Motty.
