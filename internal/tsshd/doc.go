// Package tsshd implements a client for the tsshd UDP/QUIC roaming SSH server.
//
// A tsshd host authenticates over SSH first, starts tsshd on the remote host
// to obtain its ephemeral port and TLS/proxy credentials, and then closes the
// bootstrap SSH link while carrying interactive shells, remote commands, SFTP
// subsystems and TCP port forwards over a roaming QUIC connection.
package tsshd
