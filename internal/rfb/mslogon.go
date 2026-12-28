package rfb

import (
	"crypto/cipher"
	"crypto/des"
	"crypto/rand"
	"fmt"
	"io"
	"math/big"
	"strings"
	"unicode/utf8"
)

// MS-Logon II (security type 113 / 0x71) is UltraVNC's account authentication.
// Servers often advertise security type 17 (rfbUltra) alongside 113 as a server
// capability marker; 17 itself is not an authentication mechanism to select.
//
// Like ARD, the 64-bit Diffie-Hellman exchange and DES-CBC credential
// encryption protect the login only weakly and do not authenticate the server
// or encrypt the session that follows. Tunnel the connection through SSH when
// the network is not trusted.
const (
	securityMSLogonII = 113

	msLogonParamBytes    = 8
	msLogonUsernameBytes = 256
	msLogonPasswordBytes = 64
	msLogonMessageBytes  = msLogonParamBytes + msLogonUsernameBytes + msLogonPasswordBytes
)

type msLogonParameters struct {
	generator *big.Int
	modulus   *big.Int
	public    *big.Int
}

func readMSLogonParameters(reader io.Reader) (msLogonParameters, error) {
	var wire [3 * msLogonParamBytes]byte
	if _, err := io.ReadFull(reader, wire[:]); err != nil {
		return msLogonParameters{}, fmt.Errorf("rfb: reading MS-Logon II parameters: %w", err)
	}
	generator := new(big.Int).SetBytes(wire[0:8])
	modulus := new(big.Int).SetBytes(wire[8:16])
	public := new(big.Int).SetBytes(wire[16:24])
	if generator.Cmp(big.NewInt(2)) < 0 || modulus.Cmp(big.NewInt(3)) <= 0 || modulus.Bit(0) == 0 ||
		public.Cmp(big.NewInt(1)) <= 0 || public.Cmp(modulus) >= 0 {
		return msLogonParameters{}, fmt.Errorf("%w: invalid MS-Logon II Diffie-Hellman parameters", ErrProtocol)
	}
	return msLogonParameters{generator: generator, modulus: modulus, public: public}, nil
}

// encryptMSLogonField encrypts a zero-padded credential field using DES-CBC
// with the bit-reversed shared secret as key and the raw shared secret as IV,
// matching UltraVNC / libvncclient's rfbEncryptBytes2.
func encryptMSLogonField(dst []byte, rawKey [msLogonParamBytes]byte) error {
	var desKey [msLogonParamBytes]byte
	for i, b := range rawKey {
		desKey[i] = reverseByteBits(b)
	}
	defer clear(desKey[:])
	block, err := des.NewCipher(desKey[:])
	if err != nil {
		return err // unreachable: key is 8 bytes
	}
	cipher.NewCBCEncrypter(block, rawKey[:]).CryptBlocks(dst, dst)
	return nil
}

// authenticateMSLogonII answers UltraVNC's MS-Logon II challenge. The RFB
// stream after authentication remains unencrypted, so Encrypted stays false.
func (client *Client) authenticateMSLogonII(config Config) error {
	params, err := readMSLogonParameters(client.r)
	if err != nil {
		return err
	}
	username, password, err := client.ardCredentials(config)
	if err != nil {
		return err
	}
	if !utf8.ValidString(username) || len(username) >= msLogonUsernameBytes || strings.ContainsRune(username, 0) {
		return fmt.Errorf("%w: the MS-Logon II username must be UTF-8 and shorter than %d bytes", ErrProtocol, msLogonUsernameBytes)
	}
	if !utf8.ValidString(password) || len(password) >= msLogonPasswordBytes || strings.ContainsRune(password, 0) {
		return fmt.Errorf("%w: the MS-Logon II password must be UTF-8 and shorter than %d bytes", ErrProtocol, msLogonPasswordBytes)
	}

	maxPriv := new(big.Int).Sub(params.modulus, big.NewInt(3))
	if maxPriv.Sign() <= 0 {
		return fmt.Errorf("%w: invalid MS-Logon II Diffie-Hellman modulus", ErrProtocol)
	}
	private, err := rand.Int(rand.Reader, maxPriv)
	if err != nil {
		return err
	}
	private.Add(private, big.NewInt(2))
	clientPublic := new(big.Int).Exp(params.generator, private, params.modulus)
	shared := new(big.Int).Exp(params.public, private, params.modulus)

	var key [msLogonParamBytes]byte
	shared.FillBytes(key[:])
	defer clear(key[:])

	var message [msLogonMessageBytes]byte
	defer clear(message[:])
	clientPublic.FillBytes(message[:msLogonParamBytes])

	userField := message[msLogonParamBytes : msLogonParamBytes+msLogonUsernameBytes]
	passField := message[msLogonParamBytes+msLogonUsernameBytes:]
	copy(userField, username)
	copy(passField, password)

	if err := encryptMSLogonField(userField, key); err != nil {
		return err
	}
	if err := encryptMSLogonField(passField, key); err != nil {
		return err
	}
	if _, err := client.conn.Write(message[:]); err != nil {
		return err
	}
	return client.securityResult()
}
