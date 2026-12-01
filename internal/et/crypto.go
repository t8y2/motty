package et

import (
	"bytes"
	"crypto/subtle"
	"errors"
	"strconv"

	"golang.org/x/crypto/blake2b"
	"golang.org/x/crypto/nacl/secretbox"
)

const (
	keyBytes   = 32
	nonceBytes = 24
	macBytes   = secretbox.Overhead
	// protocolVersion is the Eternal Terminal wire version this client speaks.
	protocolVersion = 6
	challengeBytes  = 32
	saltBytes       = 32

	// The last byte of a nonce says which way the packet travels.
	clientToServer = 0
	serverToClient = 1
)

var errAuthentication = errors.New("et: packet failed its authentication check")

// cipher is one direction of the session: XSalsa20-Poly1305 (libsodium's
// crypto_secretbox_easy) under the 32-character passkey used as the key itself.
// The nonce is a little-endian counter that moves on before each packet, so it
// is the packet's index in that direction, and its last byte is the direction.
type cipher struct {
	base, key [keyBytes]byte
	nonce     [nonceBytes]byte
	direction byte
}

func newCipher(passkey string, direction byte) (*cipher, error) {
	if len(passkey) != keyBytes {
		return nil, errors.New("et: the passkey is not 32 bytes")
	}
	c := &cipher{direction: direction}
	copy(c.base[:], passkey)
	c.key = c.base
	c.nonce[nonceBytes-1] = direction
	return c, nil
}

func advance(nonce *[nonceBytes]byte) {
	for i := 0; i < nonceBytes-1; i++ {
		nonce[i]++
		if nonce[i] != 0 {
			return
		}
	}
}

func (c *cipher) seal(plain []byte) []byte {
	advance(&c.nonce)
	return secretbox.Seal(nil, plain, &c.nonce, &c.key)
}

// open decrypts the next packet. A packet that fails leaves the nonce where it
// was, so the sender's retransmission of the same packet still opens.
func (c *cipher) open(sealed []byte) ([]byte, error) {
	if len(sealed) < macBytes {
		return nil, errAuthentication
	}
	next := c.nonce
	advance(&next)
	plain, ok := secretbox.Open(nil, sealed, &next, &c.key)
	if !ok {
		return nil, errAuthentication
	}
	c.nonce = next
	return plain, nil
}

// rekey starts a new epoch after both sides dropped their history: the key
// becomes a keyed hash of the agreed salt, and the counter starts over.
func (c *cipher) rekey(salt []byte) error {
	if len(salt) != saltBytes {
		return errors.New("et: invalid epoch salt")
	}
	hash, err := blake2b.New256(c.base[:])
	if err != nil {
		return err
	}
	hash.Write(salt)
	hash.Sum(c.key[:0])
	c.nonce = [nonceBytes]byte{}
	c.nonce[nonceBytes-1] = c.direction
	return nil
}

func keyedHash(key string, message []byte) []byte {
	hash, _ := blake2b.New256([]byte(key)) // a 32-byte key is always valid
	hash.Write(message)
	return hash.Sum(nil)
}

func connectionProof(key, id string, challenge []byte) []byte {
	var m bytes.Buffer
	m.WriteString("EternalTerminal connect auth v2\x00")
	m.WriteString(strconv.Itoa(protocolVersion))
	m.WriteByte(0)
	m.WriteString(strconv.Itoa(len(id)))
	m.WriteByte(0)
	m.WriteString(id)
	m.WriteByte(0)
	m.WriteString(strconv.Itoa(len(challenge)))
	m.WriteByte(0)
	m.Write(challenge)
	m.WriteByte(0)
	m.WriteString("0") // resetIntent
	return keyedHash(key, m.Bytes())
}

func resetDecisionProof(key, id string, challenge []byte, status int, resetRequired bool, salt []byte) []byte {
	var m bytes.Buffer
	m.WriteString("EternalTerminal reset decision v3\x00")
	m.WriteString(strconv.Itoa(protocolVersion))
	m.WriteByte(0)
	m.WriteString(id)
	m.WriteByte(0)
	m.WriteString(strconv.Itoa(len(challenge)))
	m.WriteByte(0)
	m.Write(challenge)
	m.WriteByte(0)
	m.WriteString(strconv.Itoa(status))
	m.WriteByte(0)
	if resetRequired {
		m.WriteString("1")
	} else {
		m.WriteString("0")
	}
	m.WriteByte(0)
	m.WriteString(strconv.Itoa(len(salt)))
	m.WriteByte(0)
	m.Write(salt)
	return keyedHash(key, m.Bytes())
}

func verifyResetDecision(proof []byte, key, id string, challenge []byte, status int, resetRequired bool, salt []byte) bool {
	if len(proof) != blake2b.Size256 || resetRequired != (len(salt) > 0) || resetRequired && len(salt) != saltBytes {
		return false
	}
	return subtle.ConstantTimeCompare(proof, resetDecisionProof(key, id, challenge, status, resetRequired, salt)) == 1
}
