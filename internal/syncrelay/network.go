package syncrelay

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
)

// networkDetail explains connection failures using only the target host, never
// the request URL: signed query parameters or credentials may live there.
func networkDetail(err error) string {
	host, hostname := "", ""
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		if parsed, parseErr := url.Parse(urlErr.URL); parseErr == nil {
			host, hostname = parsed.Host, parsed.Hostname()
		}
	}
	target := host
	if target == "" {
		target = "the server"
	}
	var unknownAuthority x509.UnknownAuthorityError
	var systemRoots x509.SystemRootsError
	var hostnameErr x509.HostnameError
	var invalidCert x509.CertificateInvalidError
	var recordErr tls.RecordHeaderError
	var dnsErr *net.DNSError
	var netErr net.Error
	switch {
	case errors.As(err, &unknownAuthority):
		return "cannot verify the TLS certificate for " + target + " (unknown certificate authority); check the server certificate and the authorities trusted where Motty runs"
	case errors.As(err, &systemRoots):
		return "cannot check the TLS certificate for " + target + " because Motty has no trusted certificate authorities where it runs"
	case errors.As(err, &hostnameErr):
		return "the TLS certificate for " + target + " is not valid for that host"
	case errors.As(err, &invalidCert):
		return "the TLS certificate for " + target + " is not valid"
	case errors.As(err, &recordErr):
		return target + " did not answer with TLS; check whether the address uses http or https"
	case errors.As(err, &dnsErr):
		name := hostname
		if name == "" {
			name = dnsErr.Name
		}
		if name == "" {
			name = target
		}
		return "cannot resolve " + name + "; the Web version uses the network where Motty runs"
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		return "the connection to " + target + " closed before the server finished answering"
	case errors.As(err, &netErr) && netErr.Timeout():
		return target + " did not answer in time"
	case strings.Contains(err.Error(), "server gave HTTP response to HTTPS client"):
		return target + " answered HTTP on an https address; check whether the address uses http or https"
	}
	return errnoNetworkDetail(err, target, hostname)
}

func isLoopbackHostname(host string) bool {
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
