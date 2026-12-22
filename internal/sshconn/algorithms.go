package sshconn

import (
	"crypto/fips140"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Algorithms narrows or widens what one endpoint negotiates. An empty list keeps
// the connection default for that kind, which excludes the algorithms with
// known weaknesses; those have to be asked for by name. The default key
// exchange offer is defaultKeyExchanges; the other kinds are the library's own.
type Algorithms struct {
	KeyExchanges []string
	Ciphers      []string
	MACs         []string
	HostKeys     []string
}

// IsZero reports whether the host made no choice, so the connection
// defaults apply.
func (algorithms Algorithms) IsZero() bool {
	return len(algorithms.KeyExchanges)+len(algorithms.Ciphers)+len(algorithms.MACs)+len(algorithms.HostKeys) == 0
}

// CompatibleAlgorithms offers everything the library implements: the secure
// ones first, in the library's order, then the weak ones, so a modern server
// still gets a modern choice and an old device can be reached at all.
func CompatibleAlgorithms() Algorithms {
	supported, weak := ssh.SupportedAlgorithms(), ssh.InsecureAlgorithms()
	return Algorithms{
		KeyExchanges: slices.Concat(supported.KeyExchanges, weak.KeyExchanges),
		Ciphers:      slices.Concat(supported.Ciphers, weak.Ciphers),
		MACs:         slices.Concat(supported.MACs, weak.MACs),
		HostKeys:     slices.Concat(supported.HostKeys, weak.HostKeys),
	}
}

// CompatibleWouldAgree reports whether offering the compatibility algorithms
// would have given the connection something in common with the peer after an
// algorithm negotiation failure. A kind the compatibility offer cannot widen,
// such as compression, or a peer algorithm this build lacks returns false.
func CompatibleWouldAgree(err error) bool {
	var mismatch *ssh.AlgorithmNegotiationError
	if !errors.As(err, &mismatch) {
		return false
	}
	compatible := CompatibleAlgorithms()
	var offered []string
	switch mismatch.What {
	case "key exchange":
		offered = compatible.KeyExchanges
	case "host key":
		offered = compatible.HostKeys
		if fips140.Enabled() {
			// ssh-dss signs with SHA-1, which FIPS mode refuses.
			offered = slices.DeleteFunc(offered, func(name string) bool { return name == ssh.InsecureKeyAlgoDSA })
		}
	case "client to server cipher", "server to client cipher":
		offered = compatible.Ciphers
	case "client to server MAC", "server to client MAC":
		offered = compatible.MACs
	default:
		return false
	}
	for _, peer := range mismatch.RequestedAlgorithms {
		if slices.Contains(offered, peer) {
			return true
		}
	}
	return false
}

// DefaultAlgorithms lists the selectable algorithms offered to a new host when
// no overrides are set. The transport also advertises protocol aliases and
// prefers a previously trusted host key when one is on file.
func DefaultAlgorithms() Algorithms {
	kex := defaultKeyExchanges()
	config := ssh.Config{KeyExchanges: kex}
	config.SetDefaults()
	// Keep the selectable names that this build offers. SetDefaults may add a
	// wire alias for curve25519 that is not a separate user preference.
	kex = slices.DeleteFunc(kex, func(name string) bool { return !slices.Contains(config.KeyExchanges, name) })
	return Algorithms{KeyExchanges: kex, Ciphers: config.Ciphers, MACs: config.MACs, HostKeys: ssh.DefaultHostKeyAlgorithms()}
}

// defaultKeyExchanges is what a host with no algorithm choice offers: every key
// exchange the library implements and considers secure, in its own preference
// order, then diffie-hellman-group14-sha1, which the library keeps last in its
// default offer for old servers.
//
// The library leaves diffie-hellman-group-exchange-sha256 out of its default
// because it costs an extra round trip, but a server may support no other key
// exchange; OpenSSH offers it by default, so a host that only speaks group
// exchange must still be reachable. The library's support for it is what the
// negotiated key exchange is checked against, so offering it here cannot send a
// name this build cannot run.
func defaultKeyExchanges() []string {
	return append(ssh.SupportedAlgorithms().KeyExchanges, ssh.InsecureKeyExchangeDH14SHA1)
}

// UnknownAlgorithmError names a requested algorithm this build does not implement.
type UnknownAlgorithmError struct{ Name string }

func (err *UnknownAlgorithmError) Error() string {
	return fmt.Sprintf("sshconn: %q is not an algorithm this program implements", err.Name)
}

// AlgorithmNames splits an editable custom policy without discarding unknown
// names. The host editor and the connection parser use the same separators.
func AlgorithmNames(list string) []string {
	return strings.FieldsFunc(list, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' })
}

// ParseAlgorithms reads names separated by commas or blanks and sorts each into
// the kind it belongs to, keeping the order given: the first is preferred. A
// kind the list does not mention keeps the defaults. A name this build does not
// implement is an error rather than silently ignored, so a typo cannot quietly
// leave a connection on the defaults.
func ParseAlgorithms(list string) (Algorithms, error) {
	available := CompatibleAlgorithms()
	var result Algorithms
	type kind struct {
		known  []string
		target *[]string
	}
	kinds := []kind{
		{available.KeyExchanges, &result.KeyExchanges},
		{available.Ciphers, &result.Ciphers},
		{available.MACs, &result.MACs},
		{available.HostKeys, &result.HostKeys},
	}
	for _, name := range AlgorithmNames(list) {
		placed := false
		for _, kind := range kinds {
			if slices.Contains(kind.known, name) {
				if !slices.Contains(*kind.target, name) {
					*kind.target = append(*kind.target, name)
				}
				placed = true
				break
			}
		}
		if !placed {
			return Algorithms{}, &UnknownAlgorithmError{Name: name}
		}
	}
	return result, nil
}

// weakNames is every algorithm the library marks as having known weaknesses.
func weakNames() []string {
	weak := ssh.InsecureAlgorithms()
	return slices.Concat(weak.KeyExchanges, weak.Ciphers, weak.MACs, weak.HostKeys)
}

// Weak lists the algorithms among the offered ones that have known weaknesses.
func (algorithms Algorithms) Weak() []string {
	var found []string
	known := weakNames()
	for _, list := range [][]string{algorithms.KeyExchanges, algorithms.Ciphers, algorithms.MACs, algorithms.HostKeys} {
		for _, name := range list {
			if slices.Contains(known, name) && !slices.Contains(found, name) {
				found = append(found, name)
			}
		}
	}
	return found
}

// Negotiated is what the two ends agreed on for one connection.
type Negotiated struct {
	KeyExchange string
	HostKey     string
	Cipher      string
	MAC         string
}

func (negotiated Negotiated) String() string {
	parts := []string{negotiated.KeyExchange, negotiated.HostKey, negotiated.Cipher}
	if negotiated.MAC != "" {
		parts = append(parts, negotiated.MAC)
	}
	return strings.Join(parts, " · ")
}

// Weak lists the agreed algorithms that have known weaknesses.
func (negotiated Negotiated) Weak() []string {
	known := weakNames()
	var found []string
	for _, name := range []string{negotiated.KeyExchange, negotiated.HostKey, negotiated.Cipher, negotiated.MAC} {
		if name != "" && slices.Contains(known, name) && !slices.Contains(found, name) {
			found = append(found, name)
		}
	}
	return found
}

func negotiatedFrom(metadata ssh.ConnMetadata) (Negotiated, bool) {
	reporter, ok := metadata.(ssh.AlgorithmsConnMetadata)
	if !ok {
		return Negotiated{}, false
	}
	agreed := reporter.Algorithms()
	return Negotiated{
		KeyExchange: agreed.KeyExchange, HostKey: agreed.HostKey,
		Cipher: agreed.Read.Cipher, MAC: agreed.Read.MAC,
	}, true
}

// hostKeyAlgorithms picks what to offer for the host key. known are the
// signature algorithms of keys already on file for the host (nil for a new one),
// wanted the caller's list (nil for the library's defaults).
//
// Prefer trusted keys within the configured host-key list, then offer the
// remaining algorithms. A server that has regenerated its keys can still offer
// another allowed type, which verifyHostKey asks the user to confirm.
func hostKeyAlgorithms(known, wanted []string) []string {
	if len(known) == 0 {
		return wanted
	}
	rest := wanted
	if len(rest) == 0 {
		rest = defaultHostKeys()
	}
	var first []string
	for _, name := range known {
		if slices.Contains(rest, name) {
			first = append(first, name)
		}
	}
	if len(first) == 0 && len(wanted) == 0 {
		first = known // No explicit list restricts the trusted keys.
	}
	offer := slices.Clone(first)
	for _, name := range rest {
		if !slices.Contains(offer, name) {
			offer = append(offer, name)
		}
	}
	return offer
}

// defaultHostKeys is the fallback order for an already-known host. The secure
// algorithms precede the legacy ones after the trusted keys have had priority.
// ssh-dss is left out: it is offered only when the host's algorithm list asks
// for it, or when a saved DSA key is already on file (hostKeyAlgorithms keeps
// that key type through its known-key fallback).
func defaultHostKeys() []string {
	keys := slices.Concat(ssh.SupportedAlgorithms().HostKeys, ssh.InsecureAlgorithms().HostKeys)
	return slices.DeleteFunc(keys, func(algo string) bool { return algo == ssh.InsecureKeyAlgoDSA })
}
