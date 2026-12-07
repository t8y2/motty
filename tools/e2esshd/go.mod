module e2esshd

go 1.26.11

require (
	github.com/creack/pty v1.1.24
	github.com/pkg/sftp v1.13.11
	golang.org/x/crypto v0.59.0
)

require (
	filippo.io/mldsa v1.0.0 // indirect
	github.com/kr/fs v0.1.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace golang.org/x/crypto => ../../third_party/golang.org/x/crypto
