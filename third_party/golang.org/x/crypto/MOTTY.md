# Patched golang.org/x/crypto

This is `golang.org/x/crypto` v0.60.0, reduced to the packages Motty builds
(`ssh`, `ssh/agent`, `ssh/knownhosts`, `nacl/secretbox` and `blake2b` for the
Eternal Terminal client, the `chacha20poly1305`, `hkdf` and
`sha3` that `github.com/refraction-networking/utls` imports, and what they
import) with test files and test data removed. `go.mod` replaces the module
with this directory. The upstream BSD license and patent grant are in
`LICENSE` and `PATENTS`.

## Change

`ssh/mldsa.go`: OpenSSH's hybrid post-quantum `ssh-mldsa44-ed25519` keys and
certificates, and the pure IETF `ssh-mldsa-*` keys, are built in. Upstream
guards them behind Go 1.27, where `crypto/mldsa` exists; Motty still builds with
Go 1.26 so that the Windows executable keeps loading on Windows 8.1 and Server
2012 (commit 362e5180). The file therefore imports the Go authors'
[filippo.io/mldsa](https://pkg.go.dev/filippo.io/mldsa) backport of the same
package, which uses the standard library on Go 1.27 and later, and
`ssh/mldsa_unsupported.go` is gone: there is no build without ML-DSA. This adds
`filippo.io/mldsa` to this module's `go.mod` and `go.sum`.
`internal/keyidentity/mldsa_test.go` covers an OpenSSH-generated hybrid key,
its passphrase-protected copy and its signatures.

`ssh/client_auth.go`: a public key query (the unsigned request that precedes
the signed one) may be answered with `SSH_MSG_USERAUTH_FAILURE` carrying the
partial success flag instead of `SSH_MSG_USERAUTH_PK_OK`. Servers that treat the
key as the first of several factors do this, notably bastion hosts written in Go
on an older `x/crypto` server, which sent a failure for a `PartialSuccessError`
at the query. OpenSSH accepts that answer as the method having succeeded and
continues with the methods the server lists, without signing. Unpatched
`x/crypto` read it as a rejected key, dropped the flag, and ended with "no
supported methods remain" (Motty issue #1226).

`ssh/client_auth_keyquery_test.go` covers it against a scripted server: it fails
on the unpatched client with the error above.

`ssh/keys.go`: `passphraseProtectedOpenSSHKey` is extended to decrypt additional
OpenSSH private-key ciphers (`3des-cbc`, `blowfish-cbc`, `aes128-cbc`,
`aes192-cbc`, `rijndael-cbc@lysator.liu.se`, `aes128-ctr`, `aes192-ctr`,
`aes128-gcm@openssh.com`, `aes256-gcm@openssh.com`, and
`chacha20-poly1305@openssh.com`) in addition to `aes256-ctr` and `aes256-cbc`.
`ssh/openssh_key_ciphers_test.go` covers these ciphers with encrypted test keys
and wrong-passphrase handling.

`ssh/common.go` and `ssh/cipher.go`: `aes192-cbc` and `aes256-cbc` are
implemented next to the existing `aes128-cbc`, on the same CBC packet layer and
registered with the insecure ciphers (RFC 4253 defines the three as alike, but
upstream implements only the 128-bit one). A device that offers just
`aes256-cbc` was unreachable with the defaults and with every opt-in list,
because the library had no name for it (Motty issue #2162). They are counted as
AES block ciphers for rekeying like `aes128-cbc`. `ssh/cbc_ciphers_test.go`
covers each key size and a handshake on each cipher against OpenSSH 9.9, which
served `Ciphers aes128-cbc`, `aes192-cbc` and `aes256-cbc` in turn.

`ssh/common.go`, `ssh/keys.go`: `ssh-dss` (DSA with SHA-1) host keys are
implemented so Motty can reach legacy network devices that offer no other host
key (Motty issue #3134). The key type is parsed per RFC 4253 section 6.6 and
verified with SHA-1 through `hashFunc`, which refuses it in FIPS 140 modes;
`keyFormatForAlgorithm` recognizes it so an explicit host-key list can name it.
It is registered as an insecure host key: Motty offers it only in compatible or
custom lists, or when a DSA key is already saved for the host, and the library's
default offer leaves it out. `ssh/dsa_test.go` covers parsing, marshaling,
verification, malformed signatures and keys, FIPS rejection, a handshake on a
server offering only `ssh-dss`, and the default client not offering it.
`internal/sshconn/algorithms_test.go` covers the compatible/custom lists, the
weak-algorithm warning, saved DSA keys, and the default fallback excluding it.

`ssh/common.go`, `ssh/client_auth.go`: RSA keys prefer `rsa-sha2-512` over
`rsa-sha2-256`, as OpenSSH does, and a signature whose format differs from the
algorithm requested is re-requested and declared under the format the signer
actually returned. An agent that ignores the SHA-2 signature flags and always
signs with SHA-512 (notably Bitwarden's) made the client declare
`rsa-sha2-256` alongside a `rsa-sha2-512` signature blob, which OpenSSH rejects
(Motty issue #3375). Unpatched `x/crypto` also preferred `rsa-sha2-256` first.
`ssh/client_auth_agent_sig_test.go` covers the preference and the retry
against a scripted server that checks the declared algorithm against the
signature format.

`ssh/agent/client.go`, `ssh/client_auth.go`: an `SSH_AGENT_FAILURE` reply to
a signing request (such as rejecting a hardware security key prompt) skips only
that key and continues offering the remaining keys in order, as OpenSSH does
(Motty issue #4695). The agent returns a typed `signFailureError` that keeps
the `"agent: failed to sign challenge"` message and exposes
`SignFailure() bool`, so transport errors, unexpected agent message types,
cancellations, and untyped errors with matching text still stop authentication.
When no later key succeeds, the first signing refusal error is returned.
`ssh/agent/client_sign_error_test.go`, `ssh/client_auth_agent_fail_test.go`,
and `internal/sshconn/auth_agent_fail_test.go` cover these paths.

`ssh/mux.go`, `ssh/messages.go`, `ssh/handshake.go`, `ssh/transport.go`: an
`SSH_MSG_UNIMPLEMENTED` (RFC 4253 section 11.4) after authentication no longer
ends the connection. Restricted bastion hosts answer a global request they do
not support, such as `keepalive@openssh.com`, with it instead of
`SSH_MSG_REQUEST_FAILURE`; unpatched `x/crypto` read it as an unknown message
and closed the connection with "unexpected message type 3" (Motty issue #2606).
The transport records the wire sequence number of the last outbound global
request that wants a reply, and the mux answers a pending `SendRequest` with a
failure when the reported sequence number matches, so keepalives do not hang.
Any other `SSH_MSG_UNIMPLEMENTED` is ignored; a malformed one still fails.
`ssh/mux_unimplemented_test.go` covers it, including an end-to-end connection
with strict key exchange.

`ssh/client.go`, `ssh/mux.go`, `ssh/channel.go`: `Client.OpenChannelContext`
opens a channel whose wait for the peer can be canceled and whose local I/O ends
with `Abort`, without an answer from the peer. The local ID of a channel the peer
has not answered stays reserved, so at most 16 of them can wait on one
connection. `Client.ChannelsInUse` counts the channels that are open and not
given up, and tells when the next one ends, so that a connection can be closed
once its last transfer is done. `AbortableChannel.Heard` tells when data last
moved on any channel of the connection, so that a request queued behind it is not
taken for one the peer ignores. `ssh/mux_contextual_test.go` covers the
bookkeeping; the tests of `internal/sftpclient` cover silent peers.

## Removal

Drop this directory and the `replace` line in `go.mod` once `x/crypto` releases
the upstreamable changes (handling the partial success flag on the key query,
decrypting the full set of OpenSSH private-key ciphers, handling
`SSH_MSG_UNIMPLEMENTED` after authentication, preferring `rsa-sha2-512`, and
retrying a signature returned in another algorithm, and continuing past a
per-key `SSH_AGENT_FAILURE` signing refusal). The AES-CBC cipher
additions, the `ssh-dss` host-key implementation and the cancelable channels are
Motty's own, not an upstream patch: keep them until `x/crypto` implements
`aes192-cbc` and `aes256-cbc` itself, DSA host keys are no longer needed, and a
channel can be given up without its peer. The ML-DSA build can
return to upstream once Motty builds with Go 1.27. Nothing else in this tree
differs from v0.60.0.
