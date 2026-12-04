package sshconn

import (
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestCompatibleKeepsTheDefaultsFirstAndAddsTheWeakOnesAfter(t *testing.T) {
	compatible := CompatibleAlgorithms()
	defaults := ssh.SupportedAlgorithms()
	if compatible.Ciphers[0] != defaults.Ciphers[0] || compatible.KeyExchanges[0] != defaults.KeyExchanges[0] {
		t.Fatalf("the preferred algorithm changed: %q / %q", compatible.Ciphers[0], compatible.KeyExchanges[0])
	}
	for _, want := range []string{ssh.InsecureCipherTripleDESCBC, ssh.InsecureKeyExchangeDH1SHA1, ssh.InsecureHMACSHA196, ssh.KeyAlgoRSA} {
		found := slices.Contains(compatible.Ciphers, want) || slices.Contains(compatible.KeyExchanges, want) ||
			slices.Contains(compatible.MACs, want) || slices.Contains(compatible.HostKeys, want)
		if !found {
			t.Errorf("compatible mode lacks %s", want)
		}
	}
	if weak := compatible.Weak(); len(weak) < 4 {
		t.Fatalf("weak = %v", weak)
	}
	if (Algorithms{}).Weak() != nil || !(Algorithms{}).IsZero() {
		t.Fatal("the defaults offer nothing weak")
	}
}

func TestParseSortsNamesIntoTheirKindsInOrder(t *testing.T) {
	parsed, err := ParseAlgorithms("aes256-ctr, hmac-sha2-256  curve25519-sha256,aes128-ctr")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(parsed.Ciphers, []string{"aes256-ctr", "aes128-ctr"}) ||
		!slices.Equal(parsed.MACs, []string{"hmac-sha2-256"}) ||
		!slices.Equal(parsed.KeyExchanges, []string{"curve25519-sha256"}) || parsed.HostKeys != nil {
		t.Fatalf("parsed %+v", parsed)
	}
	again, _ := ParseAlgorithms("aes256-ctr,aes256-ctr")
	if len(again.Ciphers) != 1 {
		t.Fatalf("a repeated name was kept twice: %v", again.Ciphers)
	}
}

func TestParseRefusesWhatItDoesNotKnow(t *testing.T) {
	_, err := ParseAlgorithms("aes256-ctr, aes-999-xyz")
	var unknown *UnknownAlgorithmError
	if !errors.As(err, &unknown) || unknown.Name != "aes-999-xyz" {
		t.Fatalf("err = %v", err)
	}
	if empty, err := ParseAlgorithms("  "); err != nil || !empty.IsZero() {
		t.Fatalf("blank list: %+v, %v", empty, err)
	}
}

// The trusted key comes first, so a server with several key types is checked
// against it; everything else stays offered, so a server that lost that key
// type can still be reached.
func TestHostKeyAlgorithmsPreferTheKnownKeyAndKeepTheRest(t *testing.T) {
	known := algorithmsFor(ssh.KeyAlgoRSA)
	if got := hostKeyAlgorithms(nil, nil); got != nil {
		t.Fatalf("new host, defaults: %v", got)
	}
	wanted := []string{ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	if got := hostKeyAlgorithms(nil, wanted); !slices.Equal(got, wanted) {
		t.Fatalf("new host, wanted: %v", got)
	}

	check := func(name string, got, offered []string) {
		t.Helper()
		seenOther := false
		for _, a := range got {
			if !slices.Contains(known, a) {
				seenOther = true
			} else if seenOther {
				t.Fatalf("%s: a key that is not on file precedes one that is: %v", name, got)
			}
		}
		for _, a := range offered {
			if !slices.Contains(got, a) {
				t.Fatalf("%s: %q was dropped: %v", name, a, got)
			}
		}
		for i, a := range got {
			if slices.Contains(got[:i], a) {
				t.Fatalf("%s: %q is offered twice: %v", name, a, got)
			}
		}
	}
	defaults := hostKeyAlgorithms(known, nil)
	check("known host, defaults", defaults, defaultHostKeys())
	if !slices.Contains(defaults, ssh.KeyAlgoED25519) {
		t.Fatalf("a server without the saved key type is unreachable: %v", defaults)
	}
	check("known and wanted", hostKeyAlgorithms(known, wanted), wanted)
	// A list that leaves the trusted key out does not hide it.
	check("no overlap", hostKeyAlgorithms(known, []string{ssh.KeyAlgoED25519}), known)
	// A list that leaves ssh-rsa out keeps it out when the key on file is not RSA.
	if got := hostKeyAlgorithms([]string{ssh.KeyAlgoED25519}, []string{ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA256}); slices.Contains(got, ssh.KeyAlgoRSA) {
		t.Fatalf("ssh-rsa offered although the list left it out: %v", got)
	}
}

// A router that can only sign its RSA key as ssh-rsa connects the first time
// because the library offers ssh-rsa last; once the key is saved, the second
// connection must still offer it or the handshake finds nothing in common.
func TestAKnownRSAKeyStillAllowsAServerThatOnlySignsWithSHA1(t *testing.T) {
	private, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	public, err := ssh.NewPublicKey(&private.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	keys, err := newHostKeys(filepath.Join(t.TempDir(), "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	if err := keys.remember("192.168.0.1:22", public); err != nil {
		t.Fatal(err)
	}
	offer := hostKeyAlgorithms(keys.algorithms("192.168.0.1:22"), nil)
	if !slices.Contains(offer, ssh.KeyAlgoRSA) {
		t.Fatalf("a trusted RSA key leaves out ssh-rsa: %v", offer)
	}
	if offer[0] != ssh.KeyAlgoRSASHA512 {
		t.Fatalf("the SHA-2 variants should stay preferred: %v", offer)
	}
}

// An old device offers only a weak cipher: the defaults cannot reach it, a
// compatible connection can, and says what it agreed on. The AES-CBC key sizes
// are all covered because a device that names only one of them cannot fall back
// to another: a controller that offers just aes256-cbc was unreachable while the
// library implemented only aes128-cbc.
func TestACompatibleConnectionReachesAServerThatOnlyOffersAWeakCipher(t *testing.T) {
	for _, cipher := range []string{ssh.InsecureCipherAES128CBC, ssh.InsecureCipherAES192CBC, ssh.InsecureCipherAES256CBC} {
		t.Run(cipher, func(t *testing.T) {
			legacy := &ssh.Config{Ciphers: []string{cipher}}
			server := startServer(t, func(s *testServer) { s.password = "pw"; s.algorithms = legacy })

			refused := dial(t, server, nil)
			failed := refused.until("the default connection to fail", func(s Status) bool { return s.Phase == PhaseFailed || s.Phase == PhaseHostKeyPrompt })
			if failed.Phase != PhaseFailed {
				t.Fatalf("the defaults negotiated with a cipher they exclude: %+v", failed)
			}

			host, port := server.host()
			allowed := dial(t, server, func(c *Config) {
				c.Algorithms = map[string]Algorithms{EndpointKey(host, port): CompatibleAlgorithms()}
			})
			allowed.phase(PhaseHostKeyPrompt)
			allowed.conn.TrustHostKey(true)
			allowed.phase(PhasePasswordPrompt)
			allowed.conn.SubmitPassword("pw")
			connected := allowed.phase(PhaseConnected)
			if connected.Negotiated.Cipher != cipher {
				t.Fatalf("negotiated %+v", connected.Negotiated)
			}
			if weak := connected.Negotiated.Weak(); !slices.Contains(weak, cipher) {
				t.Fatalf("weak = %v", weak)
			}
			if !strings.Contains(connected.Negotiated.String(), cipher) {
				t.Fatalf("description %q", connected.Negotiated)
			}
		})
	}
}

func TestACustomListLimitsWhatIsOffered(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.password = "pw"
		s.algorithms = &ssh.Config{Ciphers: []string{"aes256-ctr", "aes128-ctr"}}
	})
	host, port := server.host()
	custom, err := ParseAlgorithms("aes128-ctr")
	if err != nil {
		t.Fatal(err)
	}
	h := dial(t, server, func(c *Config) { c.Algorithms = map[string]Algorithms{EndpointKey(host, port): custom} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(true)
	h.phase(PhasePasswordPrompt)
	h.conn.SubmitPassword("pw")
	connected := h.phase(PhaseConnected)
	if connected.Negotiated.Cipher != "aes128-ctr" || len(connected.Negotiated.Weak()) != 0 {
		t.Fatalf("negotiated %+v", connected.Negotiated)
	}
}

func TestCustomAlgorithmCategoriesDuringHandshake(t *testing.T) {
	server := startServer(t, func(s *testServer) {
		s.password = "pw"
		// CTR negotiates a separate MAC. Offer two of each so both client
		// preferences are observable in the same handshake.
		s.algorithms = &ssh.Config{
			Ciphers: []string{ssh.CipherAES128CTR, ssh.CipherAES256CTR},
			MACs:    []string{ssh.HMACSHA256, ssh.HMACSHA512},
		}
	})
	host, port := server.host()
	for _, tc := range []struct {
		name, list, wantCipher, wantMAC string
	}{
		{"defaults", "", ssh.CipherAES128CTR, ssh.HMACSHA256},
		{"custom order", "aes256-ctr,aes128-ctr,hmac-sha2-512,hmac-sha2-256", ssh.CipherAES256CTR, ssh.HMACSHA512},
		{"ciphers cleared", "hmac-sha2-512,hmac-sha2-256", ssh.CipherAES128CTR, ssh.HMACSHA512},
		{"MACs cleared", "aes256-ctr,aes128-ctr", ssh.CipherAES256CTR, ssh.HMACSHA256},
		{"only an unavailable cipher selected", "aes192-ctr", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			custom, err := ParseAlgorithms(tc.list)
			if err != nil {
				t.Fatal(err)
			}
			h := dial(t, server, func(c *Config) {
				if tc.list != "" {
					c.Algorithms = map[string]Algorithms{EndpointKey(host, port): custom}
				}
			})
			first := h.until("the algorithm negotiation result", func(s Status) bool {
				return s.Phase == PhaseFailed || s.Phase == PhaseHostKeyPrompt
			})
			if tc.wantCipher == "" {
				var mismatch *ssh.AlgorithmNegotiationError
				if !errors.As(first.Err, &mismatch) || !slices.Equal(mismatch.SupportedAlgorithms, custom.Ciphers) {
					t.Fatalf("expected a cipher mismatch offering only %v, got %v", custom.Ciphers, first.Err)
				}
				return
			}
			if first.Phase != PhaseHostKeyPrompt {
				t.Fatalf("handshake failed: %v", first.Err)
			}
			h.conn.TrustHostKey(false)
			h.phase(PhasePasswordPrompt)
			h.conn.SubmitPassword("pw")
			got := h.phase(PhaseConnected).Negotiated
			if got.Cipher != tc.wantCipher || got.MAC != tc.wantMAC {
				t.Fatalf("negotiated %s / %s, want %s / %s", got.Cipher, got.MAC, tc.wantCipher, tc.wantMAC)
			}
			if tc.list == "" {
				defaults := DefaultAlgorithms()
				firstOffered := func(preferences, offered []string) string {
					for _, name := range preferences {
						if slices.Contains(offered, name) {
							return name
						}
					}
					return ""
				}
				cipher := firstOffered(defaults.Ciphers, server.algorithms.Ciphers)
				mac := firstOffered(defaults.MACs, server.algorithms.MACs)
				if cipher != got.Cipher || mac != got.MAC {
					t.Errorf("displayed defaults prefer %s / %s, negotiated %s / %s", cipher, mac, got.Cipher, got.MAC)
				}
			}
		})
	}
}
