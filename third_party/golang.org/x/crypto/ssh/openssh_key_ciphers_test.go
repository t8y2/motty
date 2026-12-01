package ssh

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"

	"golang.org/x/crypto/chacha20"
	"golang.org/x/crypto/internal/poly1305"
	"golang.org/x/crypto/ssh/internal/bcrypt_pbkdf"
)

// Test vectors generated with OpenSSH_for_Windows_9.5p1 ssh-keygen -N legacy.
const (
	openSSH3DESRSAVector = `-----BEGIN OPENSSH PRIVATE KEY-----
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

	openSSHGCMVector = `-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAAFmFlczEyOC1nY21Ab3BlbnNzaC5jb20AAAAGYmNyeXB0AA
AAGAAAABB9rMtby4O0d2X1AdMkEWfWAAAAGAAAAAEAAAAzAAAAC3NzaC1lZDI1NTE5AAAA
IJmuRTqOqFWHGd2PSAv2LwolwrtR9mid/Xi4oOWEugc2AAAAoNx8yaRuJAo86AXTbuiTey
HP2y4CgyWdCeVaSX+OWWZMzGocFqmty5Hv2AqjNXC9TU0r2EiKkHkf1XWaWBijNub5yhj6
/d2B9/nLYERcaJPAFJwRx7qbbR92PEZsCuQYxDSv3VuiVsWs0OcKnGL4eQn0foqLUdTAbV
JnqpJ/Z3PwaDIWQc7rjjW1U2xDpPKfb9ODk85bCYKkhgaHySVs3xahTjXYBMcsX0FW7D4s
Wck7
-----END OPENSSH PRIVATE KEY-----`

	openSSHChaChaVector = `-----BEGIN OPENSSH PRIVATE KEY-----
b3BlbnNzaC1rZXktdjEAAAAAHWNoYWNoYTIwLXBvbHkxMzA1QG9wZW5zc2guY29tAAAABm
JjcnlwdAAAABgAAAAQXQxqxgQzavdDQsWTUZPhVwAAABgAAAABAAAAMwAAAAtzc2gtZWQy
NTUxOQAAACDngz08L2C4A2GVFzE/dWzotxLkDuhKuHAVahBBVYG3wQAAAJjrBA1clcx0fc
hNPowDkYgaA58Wby/rB5E9cpWjxAvQ2R7IrwGGa/bJpna2wuFtGFhO36XinF7iQJtb50mn
5VtBxe7MrAotyqR2OxN756X5drA33+84Xy/k/KNuK//PBbmmnwOKqUB8QOAP0svpK6u5Ua
p1nxg95EEfHPG+6puk82WtFNrjo7v6erhHSbxF756dVAgPPwZ/9KXAUQ9OInW/0t574S6K
yhc=
-----END OPENSSH PRIVATE KEY-----`
)

func TestOpenSSHRealVectors(t *testing.T) {
	for _, tc := range []struct {
		name string
		pem  string
	}{
		{"3des-cbc", openSSH3DESRSAVector},
		{"aes128-gcm", openSSHGCMVector},
		{"chacha20-poly1305", openSSHChaChaVector},
	} {
		t.Run(tc.name, func(t *testing.T) {
			signer, err := ParsePrivateKeyWithPassphrase([]byte(tc.pem), []byte("legacy"))
			if err != nil {
				t.Fatalf("ParsePrivateKeyWithPassphrase: %v", err)
			}
			sig, err := signer.Sign(rand.Reader, []byte("probe"))
			if err != nil {
				t.Fatalf("Sign: %v", err)
			}
			if err := signer.PublicKey().Verify([]byte("probe"), sig); err != nil {
				t.Fatalf("Verify: %v", err)
			}
			if _, err := ParsePrivateKeyWithPassphrase([]byte(tc.pem), []byte("wrong")); err != x509.IncorrectPasswordError {
				t.Fatalf("wrong passphrase = %v, want IncorrectPasswordError", err)
			}
		})
	}
}

func encryptTestOpenSSHKey(t *testing.T, priv *rsa.PrivateKey, cipherName string, passphrase []byte) []byte {
	t.Helper()
	block, err := marshalOpenSSHPrivateKey(priv, "test", func(privKeyBlock []byte) ([]byte, string, string, string, error) {
		salt := []byte("0123456789abcdef")
		opts := struct {
			Salt   []byte
			Rounds uint32
		}{salt, 2}

		if spec, ok := openSSHBlockCiphers[cipherName]; ok {
			k, err := bcrypt_pbkdf.Key(passphrase, salt, int(opts.Rounds), spec.keySize+spec.ivSize)
			if err != nil {
				return nil, "", "", "", err
			}
			c, err := spec.newCipher(k[:spec.keySize])
			if err != nil {
				return nil, "", "", "", err
			}
			padded := generateOpenSSHPadding(privKeyBlock, c.BlockSize())
			dst := make([]byte, len(padded))
			if spec.ctr {
				cipher.NewCTR(c, k[spec.keySize:]).XORKeyStream(dst, padded)
			} else {
				cipher.NewCBCEncrypter(c, k[spec.keySize:]).CryptBlocks(dst, padded)
			}
			return dst, cipherName, "bcrypt", string(Marshal(opts)), nil
		}

		padded := generateOpenSSHPadding(privKeyBlock, 8)
		switch cipherName {
		case "aes128-gcm@openssh.com", "aes256-gcm@openssh.com":
			keySize := 16
			if cipherName == "aes256-gcm@openssh.com" {
				keySize = 32
			}
			k, err := bcrypt_pbkdf.Key(passphrase, salt, int(opts.Rounds), keySize+12)
			if err != nil {
				return nil, "", "", "", err
			}
			c, err := aes.NewCipher(k[:keySize])
			if err != nil {
				return nil, "", "", "", err
			}
			gcm, err := cipher.NewGCM(c)
			if err != nil {
				return nil, "", "", "", err
			}
			// Return ciphertext only; caller appends 16-byte tag outside string length.
			sealed := gcm.Seal(nil, k[keySize:], padded, nil)
			return sealed, cipherName, "bcrypt", string(Marshal(opts)), nil
		case "chacha20-poly1305@openssh.com":
			k, err := bcrypt_pbkdf.Key(passphrase, salt, int(opts.Rounds), 64)
			if err != nil {
				return nil, "", "", "", err
			}
			var nonce [12]byte
			s, err := chacha20.NewUnauthenticatedCipher(k[:32], nonce[:])
			if err != nil {
				return nil, "", "", "", err
			}
			var polyKey [32]byte
			s.XORKeyStream(polyKey[:], polyKey[:])
			s.SetCounter(1)
			ct := make([]byte, len(padded))
			s.XORKeyStream(ct, padded)
			var mac [poly1305.TagSize]byte
			poly1305.Sum(&mac, ct, &polyKey)
			return append(ct, mac[:]...), cipherName, "bcrypt", string(Marshal(opts)), nil
		default:
			t.Fatalf("unexpected test cipher %q", cipherName)
			return nil, "", "", "", nil
		}
	})
	if err != nil {
		t.Fatal(err)
	}

	// AEAD formats store the 16-byte tag in w.Rest rather than inside the
	// PrivKeyBlock string. Split those 16 bytes back out into Rest.
	if strings.HasSuffix(cipherName, "-gcm@openssh.com") || cipherName == "chacha20-poly1305@openssh.com" {
		var w openSSHEncryptedPrivateKey
		if err := Unmarshal(block.Bytes[len(privateKeyAuthMagic):], &w); err != nil {
			t.Fatal(err)
		}
		split := len(w.PrivKeyBlock) - 16
		w.Rest = append([]byte(nil), w.PrivKeyBlock[split:]...)
		w.PrivKeyBlock = w.PrivKeyBlock[:split]
		block.Bytes = append([]byte(privateKeyAuthMagic), Marshal(w)...)
	}

	return pem.EncodeToMemory(block)
}

func TestOpenSSHCiphersRoundTrip(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	wantSigner, err := NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	wantFP := FingerprintSHA256(wantSigner.PublicKey())

	ciphers := []string{
		"3des-cbc",
		"blowfish-cbc",
		"aes128-cbc",
		"aes192-cbc",
		"aes256-cbc",
		"rijndael-cbc@lysator.liu.se",
		"aes128-ctr",
		"aes192-ctr",
		"aes256-ctr",
		"aes128-gcm@openssh.com",
		"aes256-gcm@openssh.com",
		"chacha20-poly1305@openssh.com",
	}

	pass := []byte("open-sesame")
	for _, name := range ciphers {
		t.Run(name, func(t *testing.T) {
			pemBytes := encryptTestOpenSSHKey(t, priv, name, pass)
			signer, err := ParsePrivateKeyWithPassphrase(pemBytes, pass)
			if err != nil {
				t.Fatalf("ParsePrivateKeyWithPassphrase(%s): %v", name, err)
			}
			if got := FingerprintSHA256(signer.PublicKey()); got != wantFP {
				t.Fatalf("fingerprint = %s, want %s", got, wantFP)
			}
			if _, err := ParsePrivateKeyWithPassphrase(pemBytes, []byte("wrong")); err != x509.IncorrectPasswordError {
				t.Fatalf("wrong passphrase = %v, want IncorrectPasswordError", err)
			}
		})
	}
}

func TestOpenSSHTamperedAEADTagAndUnknownCipher(t *testing.T) {
	for _, raw := range []string{openSSHGCMVector, openSSHChaChaVector} {
		block, _ := pem.Decode([]byte(raw))
		var w openSSHEncryptedPrivateKey
		if err := Unmarshal(block.Bytes[len(privateKeyAuthMagic):], &w); err != nil {
			t.Fatal(err)
		}
		w.Rest[0] ^= 0xff
		block.Bytes = append([]byte(privateKeyAuthMagic), Marshal(w)...)
		if _, err := ParsePrivateKeyWithPassphrase(pem.EncodeToMemory(block), []byte("legacy")); err != x509.IncorrectPasswordError {
			t.Fatalf("%s tampered tag = %v, want IncorrectPasswordError", w.CipherName, err)
		}
	}

	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	block, err := marshalOpenSSHPrivateKey(priv, "", func(privKeyBlock []byte) ([]byte, string, string, string, error) {
		opts := struct {
			Salt   []byte
			Rounds uint32
		}{[]byte("0123456789abcdef"), 1}
		return make([]byte, 32), "unknown-cipher@example", "bcrypt", string(Marshal(opts)), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ParsePrivateKeyWithPassphrase(pem.EncodeToMemory(block), []byte("pw")); err == nil || !strings.Contains(err.Error(), "unknown cipher") {
		t.Fatalf("unknown cipher err = %v, want unknown cipher error", err)
	}
}
