# Patched github.com/refraction-networking/utls

This is `github.com/refraction-networking/utls` v1.8.2, reduced to the packages
Motty builds, with test files, test data, examples and `fipsonly` removed.
`go.mod` replaces the module with this directory. The upstream BSD license is
in `LICENSE`. `u_roller.go` is also run through `gofmt`, which upstream does
not.

## Change

`common.go`, `conn.go`, `u_conn.go`: `Config.DisableCBCRecordSplitting` turns off
the 1/n-1 record split (the BEAST countermeasure) that is applied to the first
write of a TLS 1.0 connection using a CBC cipher suite. `Conn.Write` and
`UConn.Write` both carry the split and both honor the switch. It has no effect
on TLS 1.1 and later, which never split.

Windows' own TLS stack does not split, and a Windows Server 2008 R2 that was
never patched past TLS 1.0 drops the connection when the first CredSSP message
arrives as two records (Motty issue #1839). Motty sets the switch on the
connection that stands in for Windows' ClientHello (`handshakeSchannel`) only;
every other connection keeps the split. The switch only matters where the
server cannot speak anything newer than TLS 1.0.

`internal/rdpcore/tls10_record_test.go` covers it against a TLS 1.0 server that
reads the records as they were sent: it fails with the switch off.

## Removal

Drop this directory and the `replace` line in `go.mod` once utls offers a way
to turn the split off.
