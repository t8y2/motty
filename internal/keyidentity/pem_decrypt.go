package keyidentity

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/md5"
	"crypto/x509"
	"encoding/asn1"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/blowfish"
	"golang.org/x/crypto/ssh"
)

type pemCipherSpec struct {
	keyLen     int
	ivSize     int
	expand2DES bool
	rc2Bits    int
	newBlock   func(key []byte) (cipher.Block, error)
}

var pemCiphers = map[string]pemCipherSpec{
	"DES-CBC":      {keyLen: 8, ivSize: 8, newBlock: des.NewCipher},
	"DES-EDE-CBC":  {keyLen: 16, ivSize: 8, expand2DES: true, newBlock: des.NewTripleDESCipher},
	"DES-EDE3-CBC": {keyLen: 24, ivSize: 8, newBlock: des.NewTripleDESCipher},
	"AES-128-CBC":  {keyLen: 16, ivSize: 16, newBlock: aes.NewCipher},
	"AES-192-CBC":  {keyLen: 24, ivSize: 16, newBlock: aes.NewCipher},
	"AES-256-CBC":  {keyLen: 32, ivSize: 16, newBlock: aes.NewCipher},
	"BF-CBC":       {keyLen: 16, ivSize: 8, newBlock: func(k []byte) (cipher.Block, error) { return blowfish.NewCipher(k) }},
	"RC2-CBC":      {keyLen: 16, ivSize: 8, rc2Bits: 128},
	"RC2-64-CBC":   {keyLen: 8, ivSize: 8, rc2Bits: 64},
	"RC2-40-CBC":   {keyLen: 5, ivSize: 8, rc2Bits: 40},
}

type parsedPEMCipher struct {
	name string
	spec pemCipherSpec
	iv   []byte
}

// encryptedPEM returns the PEM block when it carries RFC 1421 / OpenSSL
// Proc-Type encryption headers, or nil otherwise.
func encryptedPEM(data []byte) *pem.Block {
	block, _ := pem.Decode(data)
	if block == nil || !strings.Contains(block.Headers["Proc-Type"], "ENCRYPTED") {
		return nil
	}
	return block
}

func parsePEMCipher(block *pem.Block) (*parsedPEMCipher, error) {
	dekInfo, ok := block.Headers["DEK-Info"]
	if !ok {
		return nil, errors.New("encrypted PEM key is missing DEK-Info header")
	}
	name, hexIV, ok := strings.Cut(dekInfo, ",")
	if !ok {
		return nil, errors.New("encrypted PEM key has malformed DEK-Info header")
	}
	spec, ok := pemCiphers[strings.TrimSpace(name)]
	if !ok {
		return nil, fmt.Errorf("encrypted PEM key uses unsupported cipher %q", strings.TrimSpace(name))
	}
	iv, err := hex.DecodeString(strings.TrimSpace(hexIV))
	if err != nil || len(iv) != spec.ivSize {
		return nil, errors.New("encrypted PEM key has invalid DEK-Info initialization vector")
	}
	switch block.Type {
	case "RSA PRIVATE KEY", "EC PRIVATE KEY", "PRIVATE KEY":
	case "DSA PRIVATE KEY":
		return nil, errors.New("ssh: DSA keys are not supported")
	default:
		return nil, fmt.Errorf("ssh: unsupported key type %q", block.Type)
	}
	return &parsedPEMCipher{name: name, spec: spec, iv: iv}, nil
}

// evpBytesToKeyMD5 derives OpenSSL legacy PEM keys using MD5 over passphrase
// and the first 8 bytes of the IV (PKCS5_SALT_LEN).
func evpBytesToKeyMD5(passphrase, salt []byte, keyLen int) []byte {
	salt8 := salt
	if len(salt8) > 8 {
		salt8 = salt8[:8]
	}
	out := make([]byte, 0, keyLen)
	h := md5.New()
	var prev []byte
	for len(out) < keyLen {
		h.Reset()
		h.Write(prev)
		h.Write(passphrase)
		h.Write(salt8)
		prev = h.Sum(prev[:0])
		need := min(keyLen-len(out), len(prev))
		out = append(out, prev[:need]...)
	}
	clear(prev)
	return out
}

func loadEncryptedPEM(block *pem.Block, passphrase []byte) (ssh.Signer, error) {
	info, err := parsePEMCipher(block)
	if err != nil {
		return nil, err
	}
	if passphrase == nil {
		return nil, &ssh.PassphraseMissingError{}
	}

	key := evpBytesToKeyMD5(passphrase, info.iv, info.spec.keyLen)
	defer clear(key)
	cipherKey := key
	if info.spec.expand2DES {
		cipherKey = expand2Key3DES(key)
		defer clear(cipherKey)
	}

	var blk cipher.Block
	if info.spec.rc2Bits != 0 {
		blk, err = newRC2Cipher(cipherKey, info.spec.rc2Bits)
	} else {
		blk, err = info.spec.newBlock(cipherKey)
	}
	if err != nil {
		return nil, err
	}

	plain, err := cbcDecryptAndUnpad(blk, info.iv, block.Bytes)
	if err != nil {
		return nil, err
	}
	defer clear(plain)

	var keyObj any
	switch block.Type {
	case "RSA PRIVATE KEY":
		keyObj, err = x509.ParsePKCS1PrivateKey(plain)
	case "EC PRIVATE KEY":
		keyObj, err = x509.ParseECPrivateKey(plain)
	case "PRIVATE KEY":
		keyObj, err = x509.ParsePKCS8PrivateKey(plain)
	default:
		return nil, fmt.Errorf("ssh: unsupported key type %q", block.Type)
	}
	if err != nil {
		var structural asn1.StructuralError
		var syntax asn1.SyntaxError
		if errors.As(err, &structural) || errors.As(err, &syntax) {
			return nil, x509.IncorrectPasswordError
		}
		return nil, err
	}
	return ssh.NewSignerFromKey(keyObj)
}
