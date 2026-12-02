package keyidentity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/md5"
	"crypto/rc4"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"crypto/x509"
	"encoding/asn1"
	"encoding/pem"
	"errors"
	"fmt"
	"hash"
	"math/big"
	"unicode/utf16"

	"golang.org/x/crypto/blowfish"
	"golang.org/x/crypto/pbkdf2"
	"golang.org/x/crypto/ssh"
)

// The "ENCRYPTED PRIVATE KEY" PEM form is an RFC 5208 PKCS#8 EncryptedPrivateKeyInfo
// protected by RFC 8018 PBES2, legacy PKCS#5 PBES1, or PKCS#12 PBE. OpenSSL 3
// writes PBES2 by default, while older OpenSSL / Java / SSH keychains often used
// PBES1 (PBE-MD5-DES, PBE-SHA1-DES), PKCS#12 (PBE-SHA1-3DES, RC2, RC4), or
// PBES2 with legacy ciphers (des-cbc, rc2-cbc, bf-cbc).
const pkcs8EncryptedType = "ENCRYPTED PRIVATE KEY"

var (
	oidPBES2  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}

	oidHMACSHA1   = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 7}
	oidHMACSHA224 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 8}
	oidHMACSHA256 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidHMACSHA384 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 10}
	oidHMACSHA512 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 11}

	oidAES128CBC   = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 2}
	oidAES192CBC   = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22}
	oidAES256CBC   = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidDESEDE3CBC  = asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 7}
	oidDESCBC      = asn1.ObjectIdentifier{1, 3, 14, 3, 2, 7}
	oidRC2CBC      = asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 2}
	oidBlowfishCBC = asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 3029, 1, 2}

	oidPBEWithMD5AndDES  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 3}
	oidPBEWithMD5AndRC2  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 6}
	oidPBEWithSHA1AndDES = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 10}
	oidPBEWithSHA1AndRC2 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 11}

	oidPKCS12PBE128RC4 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 1}
	oidPKCS12PBE40RC4  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 2}
	oidPKCS12PBE3DES   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 3}
	oidPKCS12PBE2DES   = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 4}
	oidPKCS12PBE128RC2 = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 5}
	oidPKCS12PBE40RC2  = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 12, 1, 6}
)

// maxPBKDF2Iters bounds a file that would otherwise stall the connection.
const maxPBKDF2Iters = 10_000_000

type algorithmIdentifier struct {
	Algorithm  asn1.ObjectIdentifier
	Parameters asn1.RawValue `asn1:"optional"`
}

type encryptedPrivateKeyInfo struct {
	Algorithm     algorithmIdentifier
	EncryptedData []byte
}

type pbes2Params struct {
	KeyDerivation algorithmIdentifier
	Encryption    algorithmIdentifier
}

type pbkdf2Params struct {
	Salt       []byte
	Iterations int
	KeyLength  int                 `asn1:"optional"`
	PRF        algorithmIdentifier `asn1:"optional"`
}

type pbeParams struct {
	Salt       []byte
	Iterations int
}

// pkcs8Scheme is a parsed, validated PKCS#8 encryption envelope ready to
// decrypt once a passphrase is supplied.
type pkcs8Scheme struct {
	decryptFn func(passphrase []byte) ([]byte, error)
}

type legacyPKCS8PBEKind int

const (
	pbePBES1 legacyPKCS8PBEKind = iota
	pbePKCS12
)

type legacyPKCS8Spec struct {
	oid        asn1.ObjectIdentifier
	kind       legacyPKCS8PBEKind
	keyLen     int
	expand2DES bool
	rc4        bool
	rc2Bits    int
	pbes1Hash  func() hash.Hash
	newBlock   func(key []byte) (cipher.Block, error)
}

var legacyPKCS8Specs = []legacyPKCS8Spec{
	{oid: oidPBEWithMD5AndDES, kind: pbePBES1, keyLen: 8, pbes1Hash: md5.New, newBlock: des.NewCipher},
	{oid: oidPBEWithMD5AndRC2, kind: pbePBES1, keyLen: 8, rc2Bits: 64, pbes1Hash: md5.New},
	{oid: oidPBEWithSHA1AndDES, kind: pbePBES1, keyLen: 8, pbes1Hash: sha1.New, newBlock: des.NewCipher},
	{oid: oidPBEWithSHA1AndRC2, kind: pbePBES1, keyLen: 8, rc2Bits: 64, pbes1Hash: sha1.New},

	{oid: oidPKCS12PBE128RC4, kind: pbePKCS12, keyLen: 16, rc4: true},
	{oid: oidPKCS12PBE40RC4, kind: pbePKCS12, keyLen: 5, rc4: true},
	{oid: oidPKCS12PBE3DES, kind: pbePKCS12, keyLen: 24, newBlock: des.NewTripleDESCipher},
	{oid: oidPKCS12PBE2DES, kind: pbePKCS12, keyLen: 16, expand2DES: true, newBlock: des.NewTripleDESCipher},
	{oid: oidPKCS12PBE128RC2, kind: pbePKCS12, keyLen: 16, rc2Bits: 128},
	{oid: oidPKCS12PBE40RC2, kind: pbePKCS12, keyLen: 5, rc2Bits: 40},
}

// encryptedPKCS8 returns the block of an "ENCRYPTED PRIVATE KEY" file, or nil
// for any other content.
func encryptedPKCS8(data []byte) *pem.Block {
	block, _ := pem.Decode(data)
	if block == nil || block.Type != pkcs8EncryptedType {
		return nil
	}
	return block
}

// parsePKCS8Scheme reads the encryption parameters of block. It fails for a
// malformed block and for schemes this reader does not implement, which is how
// Inspect refuses them at import instead of at the first connection.
func parsePKCS8Scheme(der []byte) (*pkcs8Scheme, error) {
	var info encryptedPrivateKeyInfo
	if rest, err := asn1.Unmarshal(der, &info); err != nil || len(rest) != 0 {
		return nil, errors.New("encrypted PKCS#8 key is malformed")
	}
	if info.Algorithm.Algorithm.Equal(oidPBES2) {
		return parsePBES2Scheme(info.Algorithm.Parameters.FullBytes, info.EncryptedData)
	}
	for _, spec := range legacyPKCS8Specs {
		if info.Algorithm.Algorithm.Equal(spec.oid) {
			return parseLegacyPKCS8Scheme(spec, info.Algorithm.Parameters.FullBytes, info.EncryptedData)
		}
	}
	return nil, fmt.Errorf("encrypted PKCS#8 key uses the legacy scheme %v; re-export it with PBES2 (AES) or as an OpenSSH key", info.Algorithm.Algorithm)
}

func parsePBES2Scheme(paramBytes, ciphertext []byte) (*pkcs8Scheme, error) {
	var params pbes2Params
	if rest, err := asn1.Unmarshal(paramBytes, &params); err != nil || len(rest) != 0 {
		return nil, errors.New("encrypted PKCS#8 key has malformed PBES2 parameters")
	}
	if !params.KeyDerivation.Algorithm.Equal(oidPBKDF2) {
		return nil, fmt.Errorf("encrypted PKCS#8 key derives its key with %v, which is not supported; only PBKDF2 is", params.KeyDerivation.Algorithm)
	}
	var kdf pbkdf2Params
	if rest, err := asn1.Unmarshal(params.KeyDerivation.Parameters.FullBytes, &kdf); err != nil || len(rest) != 0 {
		return nil, errors.New("encrypted PKCS#8 key has malformed PBKDF2 parameters")
	}
	if kdf.Iterations < 1 || kdf.Iterations > maxPBKDF2Iters {
		return nil, errors.New("encrypted PKCS#8 key has an unusable PBKDF2 iteration count")
	}

	prf, err := pbkdf2PRF(kdf.PRF.Algorithm)
	if err != nil {
		return nil, err
	}

	blockKeyLen, iv, newBlock, err := parsePBES2Cipher(params.Encryption, kdf.KeyLength)
	if err != nil {
		return nil, err
	}
	probeBlock, err := newBlock(make([]byte, blockKeyLen))
	if err != nil {
		return nil, err
	}
	if err := validateCBCPayload(probeBlock.BlockSize(), iv, ciphertext); err != nil {
		return nil, err
	}

	salt := kdf.Salt
	iterations := kdf.Iterations
	return &pkcs8Scheme{
		decryptFn: func(passphrase []byte) ([]byte, error) {
			key := pbkdf2.Key(passphrase, salt, iterations, blockKeyLen, prf)
			defer clear(key)
			block, err := newBlock(key)
			if err != nil {
				return nil, err
			}
			return cbcDecryptAndUnpad(block, iv, ciphertext)
		},
	}, nil
}

func pbkdf2PRF(oid asn1.ObjectIdentifier) (func() hash.Hash, error) {
	switch {
	case len(oid) == 0 || oid.Equal(oidHMACSHA1):
		return sha1.New, nil
	case oid.Equal(oidHMACSHA224):
		return sha256.New224, nil
	case oid.Equal(oidHMACSHA256):
		return sha256.New, nil
	case oid.Equal(oidHMACSHA384):
		return sha512.New384, nil
	case oid.Equal(oidHMACSHA512):
		return sha512.New, nil
	default:
		return nil, fmt.Errorf("encrypted PKCS#8 key uses the unsupported PBKDF2 hash %v", oid)
	}
}

func parsePBES2Cipher(enc algorithmIdentifier, requestedKeyLen int) (keyLen int, iv []byte, newBlock func([]byte) (cipher.Block, error), err error) {
	cipherOID := enc.Algorithm
	switch {
	case cipherOID.Equal(oidRC2CBC):
		var effBits int
		effBits, iv, err = parseRC2CBCParams(enc.Parameters.FullBytes)
		if err != nil {
			return 0, nil, nil, err
		}
		keyLen = requestedKeyLen
		if keyLen == 0 {
			keyLen = (effBits + 7) / 8
		}
		if keyLen < 1 || keyLen > 128 {
			return 0, nil, nil, errors.New("encrypted PKCS#8 key has a key length that does not fit its cipher")
		}
		newBlock = func(key []byte) (cipher.Block, error) {
			return newRC2Cipher(key, effBits)
		}
		return keyLen, iv, newBlock, nil

	case cipherOID.Equal(oidBlowfishCBC):
		if rest, err := asn1.Unmarshal(enc.Parameters.FullBytes, &iv); err != nil || len(rest) != 0 {
			return 0, nil, nil, errors.New("encrypted PKCS#8 key has a malformed initialization vector")
		}
		keyLen = requestedKeyLen
		if keyLen == 0 {
			keyLen = 16
		}
		if keyLen < 4 || keyLen > 56 {
			return 0, nil, nil, errors.New("encrypted PKCS#8 key has a key length that does not fit its cipher")
		}
		newBlock = func(key []byte) (cipher.Block, error) {
			return blowfish.NewCipher(key)
		}
		return keyLen, iv, newBlock, nil
	}

	switch {
	case cipherOID.Equal(oidAES128CBC):
		keyLen, newBlock = 16, aes.NewCipher
	case cipherOID.Equal(oidAES192CBC):
		keyLen, newBlock = 24, aes.NewCipher
	case cipherOID.Equal(oidAES256CBC):
		keyLen, newBlock = 32, aes.NewCipher
	case cipherOID.Equal(oidDESEDE3CBC):
		keyLen, newBlock = 24, des.NewTripleDESCipher
	case cipherOID.Equal(oidDESCBC):
		keyLen, newBlock = 8, des.NewCipher
	default:
		return 0, nil, nil, fmt.Errorf("encrypted PKCS#8 key uses the unsupported cipher %v", cipherOID)
	}
	if rest, err := asn1.Unmarshal(enc.Parameters.FullBytes, &iv); err != nil || len(rest) != 0 {
		return 0, nil, nil, errors.New("encrypted PKCS#8 key has a malformed initialization vector")
	}
	if requestedKeyLen != 0 && requestedKeyLen != keyLen {
		return 0, nil, nil, errors.New("encrypted PKCS#8 key has a key length that does not fit its cipher")
	}
	return keyLen, iv, newBlock, nil
}

// parseRC2CBCParams parses RFC 8018 B.2.3 RC2-CBC-Parameter, handling both
// SEQUENCE { rc2ParameterVersion OPTIONAL, iv } and a bare iv OCTET STRING.
func parseRC2CBCParams(raw []byte) (effectiveBits int, iv []byte, err error) {
	if len(raw) > 0 && raw[0] == 0x04 {
		if rest, err := asn1.Unmarshal(raw, &iv); err != nil || len(rest) != 0 {
			return 0, nil, errors.New("encrypted PKCS#8 key has a malformed initialization vector")
		}
		return 32, iv, nil
	}
	var seq asn1.RawValue
	if rest, err := asn1.Unmarshal(raw, &seq); err != nil || len(rest) != 0 || seq.Class != asn1.ClassUniversal || seq.Tag != asn1.TagSequence {
		return 0, nil, errors.New("encrypted PKCS#8 key has malformed RC2 parameters")
	}
	var first asn1.RawValue
	rest, err := asn1.Unmarshal(seq.Bytes, &first)
	if err != nil {
		return 0, nil, errors.New("encrypted PKCS#8 key has malformed RC2 parameters")
	}
	if first.Class != asn1.ClassUniversal || first.Tag != asn1.TagInteger {
		if len(rest) != 0 || first.Tag != asn1.TagOctetString {
			return 0, nil, errors.New("encrypted PKCS#8 key has malformed RC2 parameters")
		}
		if ivRest, err := asn1.Unmarshal(first.FullBytes, &iv); err != nil || len(ivRest) != 0 {
			return 0, nil, errors.New("encrypted PKCS#8 key has malformed RC2 parameters")
		}
		return 32, iv, nil
	}
	var version int
	if vRest, err := asn1.Unmarshal(first.FullBytes, &version); err != nil || len(vRest) != 0 {
		return 0, nil, errors.New("encrypted PKCS#8 key has malformed RC2 parameters")
	}
	if ivRest, err := asn1.Unmarshal(rest, &iv); err != nil || len(ivRest) != 0 {
		return 0, nil, errors.New("encrypted PKCS#8 key has malformed RC2 parameters")
	}
	switch {
	case version == 160:
		effectiveBits = 40
	case version == 120:
		effectiveBits = 64
	case version == 58:
		effectiveBits = 128
	case version >= 256 && version <= 1024:
		effectiveBits = version
	default:
		return 0, nil, fmt.Errorf("encrypted PKCS#8 key has unsupported RC2 parameter version %d", version)
	}
	return effectiveBits, iv, nil
}

func parseLegacyPKCS8Scheme(spec legacyPKCS8Spec, paramBytes, ciphertext []byte) (*pkcs8Scheme, error) {
	var p pbeParams
	if rest, err := asn1.Unmarshal(paramBytes, &p); err != nil || len(rest) != 0 {
		return nil, errors.New("encrypted PKCS#8 key has malformed PBE parameters")
	}
	if p.Iterations < 1 || p.Iterations > maxPBKDF2Iters {
		return nil, errors.New("encrypted PKCS#8 key has an unusable PBE iteration count")
	}
	if spec.kind == pbePBES1 && len(p.Salt) != 8 {
		return nil, errors.New("encrypted PKCS#8 key has a malformed PBES1 salt")
	}
	if len(ciphertext) == 0 {
		return nil, errors.New("encrypted PKCS#8 key has no ciphertext")
	}
	if !spec.rc4 && len(ciphertext)%8 != 0 {
		return nil, errors.New("encrypted PKCS#8 key has data that does not fit its cipher")
	}

	return &pkcs8Scheme{
		decryptFn: func(passphrase []byte) ([]byte, error) {
			var key, iv []byte
			if spec.kind == pbePBES1 {
				dk := derivePBES1(passphrase, p.Salt, p.Iterations, spec.pbes1Hash)
				defer clear(dk)
				key, iv = dk[:8], dk[8:16]
			} else {
				key = derivePKCS12SHA1(1, passphrase, p.Salt, p.Iterations, spec.keyLen)
				defer clear(key)
				if !spec.rc4 {
					iv = derivePKCS12SHA1(2, passphrase, p.Salt, p.Iterations, 8)
					defer clear(iv)
				}
			}

			if spec.rc4 {
				c, err := rc4.NewCipher(key)
				if err != nil {
					return nil, err
				}
				plain := make([]byte, len(ciphertext))
				c.XORKeyStream(plain, ciphertext)
				return plain, nil
			}

			cipherKey := key
			if spec.expand2DES {
				cipherKey = expand2Key3DES(key)
				defer clear(cipherKey)
			}
			var block cipher.Block
			var err error
			if spec.rc2Bits != 0 {
				block, err = newRC2Cipher(cipherKey, spec.rc2Bits)
			} else {
				block, err = spec.newBlock(cipherKey)
			}
			if err != nil {
				return nil, err
			}
			return cbcDecryptAndUnpad(block, iv, ciphertext)
		},
	}, nil
}

// derivePBES1 implements RFC 8018 Section 6.1 PBKDF1 using the given hash.
func derivePBES1(passphrase, salt []byte, iterations int, newHash func() hash.Hash) []byte {
	h := newHash()
	h.Write(passphrase)
	h.Write(salt)
	digest := h.Sum(nil)
	for range iterations - 1 {
		h.Reset()
		h.Write(digest)
		digest = h.Sum(digest[:0])
	}
	return digest
}

// derivePKCS12SHA1 implements RFC 7292 Appendix B key/IV derivation with SHA-1.
func derivePKCS12SHA1(id byte, passphrase, salt []byte, iterations, n int) []byte {
	const v = 64
	pass := encodePKCS12Password(passphrase)
	defer clear(pass)

	d := make([]byte, v)
	for i := range d {
		d[i] = id
	}
	s := repeatToBlockMultiple(salt, v)
	p := repeatToBlockMultiple(pass, v)
	iBuf := append(s, p...)
	defer clear(iBuf)

	out := make([]byte, 0, n)
	h := sha1.New()
	var sum [sha1.Size]byte
	for len(out) < n {
		h.Reset()
		h.Write(d)
		h.Write(iBuf)
		copy(sum[:], h.Sum(sum[:0]))
		for range iterations - 1 {
			h.Reset()
			h.Write(sum[:])
			copy(sum[:], h.Sum(sum[:0]))
		}
		need := min(n-len(out), len(sum))
		out = append(out, sum[:need]...)
		if len(out) >= n || len(iBuf) == 0 {
			break
		}
		addPKCS12Increment(iBuf, sum[:], v)
	}
	clear(sum[:])
	return out
}

func encodePKCS12Password(passphrase []byte) []byte {
	if len(passphrase) == 0 {
		// RFC 7292 Section B.1 represents an empty password as two NUL bytes
		// when treated as a zero-length string, matching OpenSSL's legacy PBE.
		return []byte{0, 0}
	}
	units := utf16.Encode([]rune(string(passphrase)))
	buf := make([]byte, (len(units)+1)*2)
	for i, u := range units {
		buf[2*i] = byte(u >> 8)
		buf[2*i+1] = byte(u)
	}
	clear(units)
	return buf
}

func repeatToBlockMultiple(src []byte, blockLen int) []byte {
	if len(src) == 0 {
		return nil
	}
	blocks := (len(src) + blockLen - 1) / blockLen
	out := make([]byte, blocks*blockLen)
	for i := range out {
		out[i] = src[i%len(src)]
	}
	return out
}

func addPKCS12Increment(iBuf, a []byte, v int) {
	b := repeatToBlockMultiple(a, v)
	bInt := new(big.Int).SetBytes(b[:v])
	bInt.Add(bInt, big.NewInt(1))
	mod := new(big.Int).Lsh(big.NewInt(1), uint(v*8))
	ijInt := new(big.Int)
	for off := 0; off < len(iBuf); off += v {
		ijInt.SetBytes(iBuf[off : off+v])
		ijInt.Add(ijInt, bInt)
		ijInt.Mod(ijInt, mod)
		ijInt.FillBytes(iBuf[off : off+v])
	}
}

func validateCBCPayload(blockSize int, iv, ciphertext []byte) error {
	if len(iv) != blockSize || len(ciphertext) == 0 || len(ciphertext)%blockSize != 0 {
		return errors.New("encrypted PKCS#8 key has data that does not fit its cipher")
	}
	return nil
}

func cbcDecryptAndUnpad(block cipher.Block, iv, ciphertext []byte) ([]byte, error) {
	size := block.BlockSize()
	if len(iv) != size || len(ciphertext) == 0 || len(ciphertext)%size != 0 {
		return nil, errors.New("encrypted private key has data that does not fit its cipher")
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(block, iv).CryptBlocks(plain, ciphertext)
	trimmed, ok := unpad(plain, size)
	if !ok {
		clear(plain)
		return nil, x509.IncorrectPasswordError
	}
	return trimmed, nil
}

func expand2Key3DES(key16 []byte) []byte {
	key24 := make([]byte, 24)
	copy(key24[:16], key16[:16])
	copy(key24[16:24], key16[:8])
	return key24
}

// decrypt returns the PKCS#8 PrivateKeyInfo, or x509.IncorrectPasswordError
// when the passphrase does not open it.
func (scheme *pkcs8Scheme) decrypt(passphrase []byte) ([]byte, error) {
	return scheme.decryptFn(passphrase)
}

// unpad removes PKCS#7 padding. A wrong passphrase yields garbage that
// usually fails here; the rare garbage that passes fails the key parse.
func unpad(data []byte, size int) ([]byte, bool) {
	if len(data) == 0 {
		return nil, false
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > size || pad > len(data) {
		return nil, false
	}
	var bad byte
	for _, b := range data[len(data)-pad:] {
		bad |= b ^ byte(pad)
	}
	if subtle.ConstantTimeByteEq(bad, 0) != 1 {
		return nil, false
	}
	return data[:len(data)-pad], true
}

// loadEncryptedPKCS8 opens one encrypted PKCS#8 block with passphrase. A nil
// passphrase reports ssh.PassphraseMissingError, as the other formats do, so
// callers prompt for it.
func loadEncryptedPKCS8(block *pem.Block, passphrase []byte) (ssh.Signer, error) {
	scheme, err := parsePKCS8Scheme(block.Bytes)
	if err != nil {
		return nil, err
	}
	if passphrase == nil {
		return nil, &ssh.PassphraseMissingError{}
	}
	plain, err := scheme.decrypt(passphrase)
	if err != nil {
		return nil, err
	}
	defer clear(plain)
	parsed, err := x509.ParsePKCS8PrivateKey(plain)
	if err != nil {
		return nil, x509.IncorrectPasswordError
	}
	return ssh.NewSignerFromKey(parsed)
}
