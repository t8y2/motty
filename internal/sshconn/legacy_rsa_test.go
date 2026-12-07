package sshconn

import (
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

const (
	// RSA 1024 private key encrypted with OpenSSL -traditional -bf-cbc, passphrase "legacy".
	testLegacyPEMBlowfishRSA = `-----BEGIN RSA PRIVATE KEY-----
Proc-Type: 4,ENCRYPTED
DEK-Info: BF-CBC,E3FF3CF6F82FA227

vBUJlJJrO41qkY0v3DKgnkkGP27qv/azhHDBohXGWi8RE4a5ME5HqIh3j5OgyBLo
+UUd3e+GHkLfaH2ge4PgWoiUUqW+BIuBUOt1qN3H6T3rfkLxnhPubdusyi1tlwX5
3ZSwnq78ZJyJqT1Z0CaazoiTo+ZvIuTUpaIEBcBKmtRv3wgZQjsvQ/1ORHWE55rB
I0gjGP/JHaH8C9EhMToLTHDyH7YrCdflwaKVj5zRh+znEeaEC5Lu92CwinGCImSo
y5rauE9Sn3EhMFDWI5I7W0BvZ2G/mdI9xZvgQoWMptKIBcRDw/p+cGX9D9QvRol6
RyzJjrB65DXnWNvloncbi2gUl9VxYc0n6vUsGEBOaukIp774Rv2VwRiMTwhxSXCC
QtoVpPIR1qbViXnu9KzW5DC9pd0hPqKV4Ol+dHN6QrZzdNSZOTnBRqwB/7Tm1WVI
2xqfgCQZtUspypF+wdUIpF7HGQ80Ie6doAV8srcr3SONkuY0YttrSySRFWkDUPyL
cAziFfCETo3SxOFybKC1fNr18U1wHTyN+G1+XFpYK4a4rEPDmOunc+FZdtbUjn6o
q+SDOq7NiI9fAu9a3sNFskYtVgm5AEEnwgdZn/QGmG4rPA9jzk8VgJI1YKtVbBdU
jrQe15kKjZwMUMUgbw4+xwjwcvI74DmZ3OnGib2UX1qw/HtZnj7MI5uMcYAfs4It
Xy7n6CAu31NCewQE1jIXCQwP3FBRZa29aNdCoj3v2HTQLjWRTjdSFqDejMJPWvF7
hZ2IfqVa+kJ166TsBK8TxL86uD+2H+QkqggpBe/3bl9p7c70BPQU2g==
-----END RSA PRIVATE KEY-----`

	// RSA 1024 private key encrypted with OpenSSL PBES1 (PBE-MD5-DES), passphrase "legacy".
	testLegacyPKCS8PBES1RSA = `-----BEGIN ENCRYPTED PRIVATE KEY-----
MIICoTAbBgkqhkiG9w0BBQMwDgQIHoVkrw5B1iMCAggABIICgGrk/HGlL+Cemk/9
ZvChsV/+aLJsjgAZkIScO0ypZV8kTH5O3bAxAJaiOpp55CxdMLhyEzJDkqiADm73
amfFcI0SJ/46fNiYO6+zGPac35jdJgL7t7ECX3vu0aDg7Za4jiTk5WoTZXNu1Of4
6z1J5BN+gL3Tj5IYNovY4V2GPfLpjEkfuD6lNABaVetTRV7SGdd8XmJ5WL387oWh
k37TeILlw60zb3hxlg2CB1Q2hkFir7SWw3e8jVvTeTXqUGfnHLZBSrwAL+ESc6xm
6bsKqlkn6R4XhsFAhwipnWKfAEuQCxev4II6XVjmNdSBao0hSYbZHz9N6g4VtQQE
QC8KtCGr5kA8NSO0RRZ3B/svMyQhEHVGKkvdqSDPrLCQwA9xA/RpIuGlQ64EhASr
jtsAtrOSf4H6eczV7G/vKdG+kzm4Dka0JZeHAZIR/KhEfElnh8SZpVn+5gNT4wH8
UNfuXEWt9O9PkveM3OVC3R8BEvHWYI9fL4GCV375x4bhQTIZ5zdTWg43nLGYJ1ix
A172/c67Fkv3wA2cM/F5EuvCExOjdtfFAkUmaXuVLHbgtMFjvko0gV/nob8rkwN5
9Mm9CYlgq9u/8TImngYt2MLHRnplPKwlE6/NnVHzBkg6pMYxXMP+ukoLEOKsaHUS
V70Kq3EOrQTlehkRknACV458GOEQpn9pA5ZwFgPZcH+hlVByqUi6gT8LDzxsNvlP
bROXDhac35dy7ZFnuebq/D3WWFyL6OqXkmpz5HH9A43IV0JLoNb/76AO/Gv28GVk
CuWxJEF7qsk5ClRYU1jbe5vQKgaskZO32BSHXpkTI+1zAlWefsjNTnwMGs4Y8imK
N7XoZjI=
-----END ENCRYPTED PRIVATE KEY-----`

	// RSA 1024 private key encrypted with OpenSSH 3des-cbc, passphrase "legacy".
	testLegacyOpenSSH3DESRSA = `-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAACDNkZXMtY2JjAAAABmJjcnlwdAAAABgAAAAQqv0fnlAVQG
nc90qP8TbXLgAAABgAAAABAAAAlwAAAAdzc2gtcnNhAAAAAwEAAQAAAIEAthvjt66pvWeI
zNf3l582WspiMKSqEye3uKAqpmkwM53HENnigU6o7sDukKlGQFIqofD96iQopwDIe9ZZ0k
H/ug5/k7Tb7/fv6hhjkwyvA2dxJ7EdtmHNhX9OaZJjAE7mlD/D162wDB+DHbuCzMzLozI0
6S4MJjLDvVHHMztQN0UAAAIQtENVoGW8S0P/WLwvQPrXwcqbym45Wfc6l0zU74lyF4kV+D
FgRN11Q9UDh0uJ3uR6bdyT/uhpxNePNiYoO+ny7d02cstvFmPlKxyJHf/r3JCwQHdnWz3z
wrDcNuz0WgPUFfbTwinl7MRGa4nLb5bD4Gk55CEVozbe165bm2Eg6SnziUPRe7T/iE5SOv
Dbmu3zDAi7nipS+2+Ce3k3C8HkIDiR2CE6dFvfNvUGo2nu3BN6R0XHM+rYDNwMLgRJo3jg
P2Krkyf13sGDzprPG3rt2F62efFRkohb48qwlf0/PHiPiRTN6Q9WI0dPIIIExMV8EHEQYY
l12RVY1GlbgOdPeR2xE8fcWI3hWoMbxyixLM9tfJF84mVAHLnwHS4s4/pE7X2JgXPI7/VJ
q5fArcsiwNm/HQsKLsGpy0aEUjZl/UtqdLd5202Cxm62kv5bRsD7aj+ix5oQ00RLgdj8RP
x/4UrjEVv1G3HIO6coeMX1sN8s4saGzNSpBbaFok4Ad8GoosZ9yywlRUM89eA7xRs5Put4
UZhDXHdCcszP4J+rufs6JZJTjcdRQeKX71cgxn5FTfOZdJNCy7XtNBNC0X1+7Exrrs0RIc
jWoVpTxfqKGpFZkPQYcNcKJF8ay+9lDhwLcexdmBh2LDbcN/T7wwDbevUPp2Jd4kDAEG9R
pCxtrh0QJfK8yV4RiG0Agk+T/CM0
-----END OPENSSH PRIVATE KEY-----`
)

func TestLegacyEncryptedRSAKeysAuthenticate(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"pem-bf-cbc", testLegacyPEMBlowfishRSA},
		{"pkcs8-pbes1-md5-des", testLegacyPKCS8PBES1RSA},
		{"openssh-3des-cbc", testLegacyOpenSSH3DESRSA},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "id_rsa")
			if err := os.WriteFile(path, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			signer, err := (&Conn{}).loadKey(path, []byte("legacy"))
			if err != nil {
				t.Fatalf("loadKey(%s): %v", tc.name, err)
			}

			server := startServer(t, func(s *testServer) {
				s.authorized = []ssh.PublicKey{signer.PublicKey()}
			})
			h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
			h.phase(PhaseHostKeyPrompt)
			h.conn.TrustHostKey(false)
			h.phase(PhaseKeyPassphrasePrompt)
			h.conn.SubmitKeyPassphrase("legacy")
			connected := h.phase(PhaseConnected)
			if connected.Method != "publickey" {
				t.Fatalf("connected = %+v", connected)
			}
		})
	}
}

func TestLockedIdentityAlgorithmsUnwrapsCertificates(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ca := newSigner(t)
	cert := certificateFor(t, ca, signer.PublicKey(), ssh.UserCert, []string{"tester"})
	id := &lockedIdentity{public: cert}
	want := []string{ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSA}
	if got := id.Algorithms(); !slices.Equal(got, want) {
		t.Fatalf("lockedIdentity.Algorithms() for CertAlgoRSAv01 = %v, want %v", got, want)
	}
}

func TestEncryptedRSACertifiedIdentityAuthenticates(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(priv, "", []byte("locked"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "id_rsa")
	if err := os.WriteFile(path, pemEncode(block), 0o600); err != nil {
		t.Fatal(err)
	}
	plain, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	ca := newSigner(t)
	cert := certificateFor(t, ca, plain.PublicKey(), ssh.UserCert, []string{"tester"})
	writeCertificate(t, path+"-cert.pub", cert)

	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{cert}
	})
	for _, tc := range []struct {
		name        string
		pubKeyAuths []string
	}{
		{"default-sha2", nil},
		{"legacy-sha1-cert", []string{ssh.KeyAlgoRSA}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := server
			if tc.pubKeyAuths != nil {
				srv = startServer(t, func(s *testServer) {
					s.authorized = []ssh.PublicKey{cert}
					s.pubKeyAuths = tc.pubKeyAuths
				})
			}
			h := dial(t, srv, func(c *Config) { c.IdentityFiles = []string{path} })
			h.phase(PhaseHostKeyPrompt)
			h.conn.TrustHostKey(false)
			h.phase(PhaseKeyPassphrasePrompt)
			h.conn.SubmitKeyPassphrase("locked")
			connected := h.phase(PhaseConnected)
			if connected.Method != "publickey" {
				t.Fatalf("connected = %+v", connected)
			}
		})
	}
}

func TestLegacySHARSAHostAndUserAuth(t *testing.T) {
	hostRSA, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	hostSigner, err := ssh.NewSignerFromKey(hostRSA)
	if err != nil {
		t.Fatal(err)
	}
	userRSA, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	userSigner, err := ssh.NewSignerFromKey(userRSA)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(userRSA, "", []byte("locked"))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_rsa")
	if err := os.WriteFile(path, pemEncode(block), 0o600); err != nil {
		t.Fatal(err)
	}

	server := startServer(t, func(s *testServer) {
		s.hostKey = hostSigner
		s.authorized = []ssh.PublicKey{userSigner.PublicKey()}
		s.pubKeyAuths = []string{ssh.KeyAlgoRSA}
	})
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)
	h.phase(PhaseKeyPassphrasePrompt)
	h.conn.SubmitKeyPassphrase("locked")
	connected := h.phase(PhaseConnected)
	if connected.Method != "publickey" {
		t.Fatalf("connected = %+v", connected)
	}
}

func TestUnsupportedOpenSSHKeyCipherFailsFastWithReason(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	// Replace CipherName "none" with an unknown cipher while keeping the cleartext
	// public key intact so InspectData reads it and loadIdentities uses lockedIdentity.
	const magic = "openssh-key-v1\x00"
	var w struct {
		CipherName   string
		KdfName      string
		KdfOpts      string
		NumKeys      uint32
		PubKey       []byte
		PrivKeyBlock []byte
	}
	if err := ssh.Unmarshal(block.Bytes[len(magic):], &w); err != nil {
		t.Fatal(err)
	}
	w.CipherName = "unsupported-legacy-cipher"
	w.KdfName = "bcrypt"
	w.KdfOpts = string(ssh.Marshal(struct {
		Salt   string
		Rounds uint32
	}{"0123456789abcdef", 1}))
	block.Bytes = append([]byte(magic), ssh.Marshal(w)...)

	path := filepath.Join(t.TempDir(), "id_rsa")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	server := startServer(t, func(s *testServer) {
		s.authorized = []ssh.PublicKey{signer.PublicKey()}
		s.password = "pw"
	})
	h := dial(t, server, func(c *Config) { c.IdentityFiles = []string{path} })
	h.phase(PhaseHostKeyPrompt)
	h.conn.TrustHostKey(false)

	prompt := h.phase(PhaseKeyPassphrasePrompt)
	if prompt.Attempt != 1 {
		t.Fatalf("attempt = %d, want 1", prompt.Attempt)
	}
	h.conn.SubmitKeyPassphrase("anything")

	// Must not prompt a second time for a non-passphrase error; must fall back
	// to password and report the underlying cipher error in Skipped.
	status := h.phase(PhasePasswordPrompt)
	if len(status.Skipped) != 1 || !strings.Contains(status.Skipped[0], "unsupported-legacy-cipher") {
		t.Fatalf("skipped = %q, want path + cipher error", status.Skipped)
	}
	h.conn.SubmitPassword("pw")
	if connected := h.phase(PhaseConnected); connected.Method != "password" {
		t.Fatalf("connected = %+v", connected)
	}
}
