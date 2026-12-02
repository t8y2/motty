package keyidentity

import (
	"crypto/cipher"
	"crypto/des"
	"crypto/rand"
	"crypto/rc4"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"hash"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/blowfish"
	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/crypto/ssh"
)

// Golden fixtures generated with OpenSSL 3.5.5 (-provider legacy) and OpenSSH 9.5p1 using passphrase "legacy".
const (
	opensslPBES1MD5DESKey = `-----BEGIN ENCRYPTED PRIVATE KEY-----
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

	opensslPBES2BlowfishKey = `-----BEGIN ENCRYPTED PRIVATE KEY-----
MIIC3TBXBgkqhkiG9w0BBQ0wSjAxBgkqhkiG9w0BBQwwJAQQXSz/Rosd7+W4IwlM
vTlZtgICCAAwDAYIKoZIhvcNAgkFADAVBgkrBgEEAZdVAQIECE1R781/qneyBIIC
gDonYNcVzhPzvaHvFG8MHS8kkONdmc60fL2DFzeK5+EW7mf3j6UlVdHDWR7guTQS
scSZ3sxWr7umjdaAAsTikMbwfrRLrzRNEGEANvVojgTBSky3mIeguYm7Qe/9Dg+m
2vH16aqGS8Fo3MHpNSOug579PYd5l9MS70OGUy/eqLY+ZW5zQtsfGBX78j8mXAqS
DRxCDgvyiCY9HJzz3vqk1WrbhTe4Na3qHF8VyM06LBLAXnYOt2U+4JlrLhwpXVm3
X1U+CKeurqOWBHC+ReQjOA18lsTGhcFzgUtauV80rLBgK/xgMi998SRW4X904Fxx
zoDOC0kOAzuDggVfK5OyBvfJ0pN4vU/rWoJ+D6qqUR9WxJv+PWfBBqBIcF8NA7ru
WmLA1ZdEc2csPr1EZRuXx78l6KE5lBQh1I3AnQ/O0riacWoJK+7TIaL5sZgbL+1q
opsvyI9AclUP9jVRyfUEetJ8fHjaJjFNP3zJIDOVWWBumAaS38ufr/y31Ib2ztvl
mEoLZlwfvHbuD19WiQ2CxkJycJYDQYdbcNeUCyBlOtUkt6MhqRSaZJDn275QazGn
jbv9D2R5CQphjHP1aPYGUlJFpsrLg2/qG2GIEINW1h/uV7cgI1XM8Mw7wWbdozVg
KXwRj5LXTKuFZsPhXjnxMpP+7GDcZjn2UOWuZ1zsgK5COfZTv8D0U6iAPlIsqaTr
0WZc96eFYlAJcBM868AJSFBL8JufXsDgwrVhfsu9i+duNSmLcR+U40LNvmHAgq0G
B2QSoJH1Xq2P3++fbx0X9wRc8ZNimXX2zPfHczE/XJlDS6BE5u9auhcoTgyu8s21
E2vCqD+1CUU50Uzxpl8+Jzo=
-----END ENCRYPTED PRIVATE KEY-----`

	opensslPEMBlowfishKey = `-----BEGIN RSA PRIVATE KEY-----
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

	openssh3DESRSAKey = `-----BEGIN OPENSSH PRIVATE KEY-----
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

func TestRC2RFC2268Vectors(t *testing.T) {
	vectors := []struct {
		keyHex  string
		effBits int
		ptHex   string
		ctHex   string
	}{
		{"0000000000000000", 63, "0000000000000000", "ebb773f993278eff"},
		{"ffffffffffffffff", 64, "ffffffffffffffff", "278b27e42e2f0d49"},
		{"3000000000000000", 64, "1000000000000001", "30649edf9be7d2c2"},
		{"88", 64, "0000000000000000", "61a8a244adacccf0"},
		{"88bca90e90875a", 64, "0000000000000000", "6ccf4308974c267f"},
		{"88bca90e90875a7f0f79c384627bafb2", 64, "0000000000000000", "1a807d272bbe5db1"},
		{"88bca90e90875a7f0f79c384627bafb2", 128, "0000000000000000", "2269552ab0f85ca6"},
		{"88bca90e90875a7f0f79c384627bafb216f80a6f85920584c42fceb0be255daf1e", 129, "0000000000000000", "5b78d3a43dfff1f1"},
	}
	for _, vec := range vectors {
		key, _ := hex.DecodeString(vec.keyHex)
		pt, _ := hex.DecodeString(vec.ptHex)
		wantCT, _ := hex.DecodeString(vec.ctHex)
		blk, err := newRC2Cipher(key, vec.effBits)
		if err != nil {
			t.Fatal(err)
		}
		gotCT := make([]byte, rc2BlockSize)
		blk.Encrypt(gotCT, pt)
		if hex.EncodeToString(gotCT) != vec.ctHex {
			t.Fatalf("Encrypt(%x) = %x, want %x", pt, gotCT, wantCT)
		}
		gotPT := make([]byte, rc2BlockSize)
		blk.Decrypt(gotPT, wantCT)
		if hex.EncodeToString(gotPT) != vec.ptHex {
			t.Fatalf("Decrypt(%x) = %x, want %x", wantCT, gotPT, pt)
		}
	}
}

func pkcs7Pad(data []byte, blockSize int) []byte {
	pad := blockSize - (len(data) % blockSize)
	out := make([]byte, len(data)+pad)
	copy(out, data)
	for i := len(data); i < len(out); i++ {
		out[i] = byte(pad)
	}
	return out
}

func mustSignAndVerify(t *testing.T, data, pass []byte, wantFP string) {
	t.Helper()
	info, err := InspectData("id_rsa", data)
	if err != nil {
		t.Fatalf("InspectData: %v", err)
	}
	if !info.Encrypted {
		t.Fatal("InspectData reported Encrypted=false")
	}
	if _, err := Parse(data, nil); err == nil {
		t.Fatal("Parse(nil) unexpectedly succeeded on encrypted key")
	} else {
		var missing *ssh.PassphraseMissingError
		if !errors.As(err, &missing) {
			t.Fatalf("Parse(nil) = %v, want PassphraseMissingError", err)
		}
	}
	if _, err := Parse(data, []byte("wrong-passphrase")); err != x509.IncorrectPasswordError {
		t.Fatalf("Parse(wrong) = %v, want x509.IncorrectPasswordError", err)
	}
	signer, err := Parse(data, pass)
	if err != nil {
		t.Fatalf("Parse(correct): %v", err)
	}
	if wantFP != "" && ssh.FingerprintSHA256(signer.PublicKey()) != wantFP {
		t.Fatalf("fingerprint = %s, want %s", ssh.FingerprintSHA256(signer.PublicKey()), wantFP)
	}
	sig, err := signer.Sign(rand.Reader, []byte("legacy-auth"))
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}
	if err := signer.PublicKey().Verify([]byte("legacy-auth"), sig); err != nil {
		t.Fatalf("Verify: %v", err)
	}
}

func TestGoldenLegacyRSAVectors(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  string
	}{
		{"pkcs8-pbes1-md5-des", opensslPBES1MD5DESKey},
		{"pkcs8-pbes2-bf-cbc", opensslPBES2BlowfishKey},
		{"pem-bf-cbc", opensslPEMBlowfishKey},
		{"openssh-3des-cbc", openssh3DESRSAKey},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mustSignAndVerify(t, []byte(tc.raw), []byte("legacy"), "")
		})
	}
}

func TestLegacyPKCS8PBEAndPBES2Schemes(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	wantSigner, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	wantFP := ssh.FingerprintSHA256(wantSigner.PublicKey())
	pkcs8Plain, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	encodeEncryptedPKCS8 := func(alg algorithmIdentifier, ciphertext []byte) []byte {
		der, err := asn1.Marshal(encryptedPrivateKeyInfo{
			Algorithm:     alg,
			EncryptedData: ciphertext,
		})
		if err != nil {
			t.Fatal(err)
		}
		return pem.EncodeToMemory(&pem.Block{Type: pkcs8EncryptedType, Bytes: der})
	}

	for _, spec := range legacyPKCS8Specs {
		t.Run("pbe-"+spec.oid.String(), func(t *testing.T) {
			for _, pass := range [][]byte{[]byte("secret"), []byte("pässwörd"), []byte("")} {
				if spec.kind == pbePBES1 && len(pass) == 0 {
					continue
				}
				salt := []byte{1, 2, 3, 4, 5, 6, 7, 8}
				iters := 7
				var key, iv []byte
				if spec.kind == pbePBES1 {
					dk := derivePBES1(pass, salt, iters, spec.pbes1Hash)
					key, iv = dk[:8], dk[8:16]
				} else {
					key = derivePKCS12SHA1(1, pass, salt, iters, spec.keyLen)
					if !spec.rc4 {
						iv = derivePKCS12SHA1(2, pass, salt, iters, 8)
					}
				}
				var ct []byte
				if spec.rc4 {
					c, err := rc4.NewCipher(key)
					if err != nil {
						t.Fatal(err)
					}
					ct = make([]byte, len(pkcs8Plain))
					c.XORKeyStream(ct, pkcs8Plain)
				} else {
					cipherKey := key
					if spec.expand2DES {
						cipherKey = expand2Key3DES(key)
					}
					var blk cipher.Block
					if spec.rc2Bits != 0 {
						blk, err = newRC2Cipher(cipherKey, spec.rc2Bits)
					} else {
						blk, err = spec.newBlock(cipherKey)
					}
					if err != nil {
						t.Fatal(err)
					}
					padded := pkcs7Pad(pkcs8Plain, blk.BlockSize())
					ct = make([]byte, len(padded))
					cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ct, padded)
				}

				paramBytes, err := asn1.Marshal(pbeParams{Salt: salt, Iterations: iters})
				if err != nil {
					t.Fatal(err)
				}
				data := encodeEncryptedPKCS8(algorithmIdentifier{
					Algorithm:  spec.oid,
					Parameters: asn1.RawValue{FullBytes: paramBytes},
				}, ct)
				mustSignAndVerify(t, data, pass, wantFP)
			}
		})
	}

	type pbes2TestCase struct {
		name       string
		cipherOID  asn1.ObjectIdentifier
		keyLen     int
		kdfKeyLen  int
		newBlock   func([]byte) (cipher.Block, error)
		encParamFn func(iv []byte) []byte
	}
	ivOnly := func(iv []byte) []byte {
		b, _ := asn1.Marshal(iv)
		return b
	}
	rc2SeqParam := func(version int) func([]byte) []byte {
		return func(iv []byte) []byte {
			if version == 0 {
				b, _ := asn1.Marshal(struct{ IV []byte }{iv})
				return b
			}
			b, _ := asn1.Marshal(struct {
				Version int
				IV      []byte
			}{version, iv})
			return b
		}
	}

	pbes2Cases := []pbes2TestCase{
		{
			name:       "des-cbc",
			cipherOID:  oidDESCBC,
			keyLen:     8,
			kdfKeyLen:  8,
			newBlock:   des.NewCipher,
			encParamFn: ivOnly,
		},
		{
			name:       "bf-cbc-omitted-keylen",
			cipherOID:  oidBlowfishCBC,
			keyLen:     16,
			kdfKeyLen:  0,
			newBlock:   func(k []byte) (cipher.Block, error) { return blowfish.NewCipher(k) },
			encParamFn: ivOnly,
		},
		{
			name:       "rc2-40",
			cipherOID:  oidRC2CBC,
			keyLen:     5,
			kdfKeyLen:  0,
			newBlock:   func(k []byte) (cipher.Block, error) { return newRC2Cipher(k, 40) },
			encParamFn: rc2SeqParam(160),
		},
		{
			name:       "rc2-64",
			cipherOID:  oidRC2CBC,
			keyLen:     8,
			kdfKeyLen:  8,
			newBlock:   func(k []byte) (cipher.Block, error) { return newRC2Cipher(k, 64) },
			encParamFn: rc2SeqParam(120),
		},
		{
			name:       "rc2-128",
			cipherOID:  oidRC2CBC,
			keyLen:     16,
			kdfKeyLen:  16,
			newBlock:   func(k []byte) (cipher.Block, error) { return newRC2Cipher(k, 128) },
			encParamFn: rc2SeqParam(58),
		},
		{
			name:       "rc2-omitted-version",
			cipherOID:  oidRC2CBC,
			keyLen:     4,
			kdfKeyLen:  0,
			newBlock:   func(k []byte) (cipher.Block, error) { return newRC2Cipher(k, 32) },
			encParamFn: rc2SeqParam(0),
		},
		{
			name:       "rc2-explicit-256",
			cipherOID:  oidRC2CBC,
			keyLen:     32,
			kdfKeyLen:  32,
			newBlock:   func(k []byte) (cipher.Block, error) { return newRC2Cipher(k, 256) },
			encParamFn: rc2SeqParam(256),
		},
	}

	for _, tc := range pbes2Cases {
		t.Run("pbes2-"+tc.name, func(t *testing.T) {
			pass := []byte("pbes2-pass")
			salt := []byte("0123456789abcdef")
			iv := []byte("12345678")
			iters := 11
			var newHash func() hash.Hash = sha256.New
			key := pbkdf2.Key(pass, salt, iters, tc.keyLen, newHash)
			blk, err := tc.newBlock(key)
			if err != nil {
				t.Fatal(err)
			}
			padded := pkcs7Pad(pkcs8Plain, blk.BlockSize())
			ct := make([]byte, len(padded))
			cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ct, padded)

			kdfParam, err := asn1.Marshal(pbkdf2Params{
				Salt:       salt,
				Iterations: iters,
				KeyLength:  tc.kdfKeyLen,
				PRF:        algorithmIdentifier{Algorithm: oidHMACSHA256},
			})
			if err != nil {
				t.Fatal(err)
			}
			pbes2Param, err := asn1.Marshal(pbes2Params{
				KeyDerivation: algorithmIdentifier{Algorithm: oidPBKDF2, Parameters: asn1.RawValue{FullBytes: kdfParam}},
				Encryption:    algorithmIdentifier{Algorithm: tc.cipherOID, Parameters: asn1.RawValue{FullBytes: tc.encParamFn(iv)}},
			})
			if err != nil {
				t.Fatal(err)
			}
			data := encodeEncryptedPKCS8(algorithmIdentifier{
				Algorithm:  oidPBES2,
				Parameters: asn1.RawValue{FullBytes: pbes2Param},
			}, ct)
			mustSignAndVerify(t, data, pass, wantFP)
		})
	}
}

func TestLegacyPEMDEKInfoCiphers(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		t.Fatal(err)
	}
	wantSigner, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	wantFP := ssh.FingerprintSHA256(wantSigner.PublicKey())
	pkcs1DER := x509.MarshalPKCS1PrivateKey(priv)
	pkcs8DER, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	pass := []byte("legacy-pem")
	for name, spec := range pemCiphers {
		for _, blockCase := range []struct {
			pemType string
			der     []byte
		}{
			{"RSA PRIVATE KEY", pkcs1DER},
			{"PRIVATE KEY", pkcs8DER},
		} {
			if blockCase.pemType == "PRIVATE KEY" && name != "BF-CBC" {
				continue
			}
			t.Run(name+"-"+blockCase.pemType, func(t *testing.T) {
				iv := make([]byte, spec.ivSize)
				for i := range iv {
					iv[i] = byte(0xa0 + i)
				}
				key := evpBytesToKeyMD5(pass, iv, spec.keyLen)
				cipherKey := key
				if spec.expand2DES {
					cipherKey = expand2Key3DES(key)
				}
				var blk cipher.Block
				if spec.rc2Bits != 0 {
					blk, err = newRC2Cipher(cipherKey, spec.rc2Bits)
				} else {
					blk, err = spec.newBlock(cipherKey)
				}
				if err != nil {
					t.Fatal(err)
				}
				padded := pkcs7Pad(blockCase.der, blk.BlockSize())
				ct := make([]byte, len(padded))
				cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ct, padded)
				pemBytes := pem.EncodeToMemory(&pem.Block{
					Type: blockCase.pemType,
					Headers: map[string]string{
						"Proc-Type": "4,ENCRYPTED",
						"DEK-Info":  name + "," + strings.ToUpper(hex.EncodeToString(iv)),
					},
					Bytes: ct,
				})
				mustSignAndVerify(t, pemBytes, pass, wantFP)
			})
		}
	}

	badPath := filepath.Join(t.TempDir(), "unsupported_pem")
	badPEM := pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY",
		Headers: map[string]string{
			"Proc-Type": "4,ENCRYPTED",
			"DEK-Info":  "CAST5-CBC,0102030405060708",
		},
		Bytes: make([]byte, 16),
	})
	if err := os.WriteFile(badPath, badPEM, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Inspect(badPath); err == nil || !strings.Contains(err.Error(), "CAST5-CBC") {
		t.Fatalf("Inspect unsupported PEM cipher = %v, want CAST5-CBC error", err)
	}
}
