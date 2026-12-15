package sec

import (
	"encoding/binary"
	"testing"
)

func TestDecodeRSAPublicKeyBlobRejectsWrappedKeyLen(t *testing.T) {
	data := make([]byte, 20)
	binary.LittleEndian.PutUint32(data[0:4], rsaKeyMagic)
	binary.LittleEndian.PutUint32(data[4:8], 0xFFFFFFEC)
	binary.LittleEndian.PutUint32(data[8:12], 2048)
	binary.LittleEndian.PutUint32(data[16:20], 65537)
	if _, err := decodeRSAPublicKeyBlob(data); err == nil {
		t.Fatal("expected wrapped keyLen to be rejected")
	}
}

func TestDecodeRSAPublicKeyBlobRejectsZeroModulusAndHugeBitLen(t *testing.T) {
	// Zero modulus with valid sizes/exponent.
	zeroMod := make([]byte, 20+72)
	binary.LittleEndian.PutUint32(zeroMod[0:4], rsaKeyMagic)
	binary.LittleEndian.PutUint32(zeroMod[4:8], 72)
	binary.LittleEndian.PutUint32(zeroMod[8:12], 512)
	binary.LittleEndian.PutUint32(zeroMod[16:20], 65537)
	if _, err := decodeRSAPublicKeyBlob(zeroMod); err == nil {
		t.Fatal("expected zero modulus to be rejected")
	}

	// Huge bitLen mismatching modulus length.
	hugeBitLen := make([]byte, 20+72)
	binary.LittleEndian.PutUint32(hugeBitLen[0:4], rsaKeyMagic)
	binary.LittleEndian.PutUint32(hugeBitLen[4:8], 72)
	binary.LittleEndian.PutUint32(hugeBitLen[8:12], 0xFFFFFFFF)
	binary.LittleEndian.PutUint32(hugeBitLen[16:20], 65537)
	hugeBitLen[20] = 1
	if _, err := decodeRSAPublicKeyBlob(hugeBitLen); err == nil {
		t.Fatal("expected oversized bitLen to be rejected")
	}
}

func TestDecodeServerSecurityBlobRejectsShortServerRandom(t *testing.T) {
	modulus := make([]byte, 72)
	modulus[0] = 1
	certData := buildProprietaryCert(modulus, 65537)
	raw := buildServerSecurityBlob(make([]byte, 8), certData)
	if _, err := DecodeServerSecurityBlob(raw); err == nil {
		t.Fatal("expected short server random to be rejected")
	}
}

func TestNewRDPCryptoRejectsShortRandoms(t *testing.T) {
	if _, err := NewRDPCrypto(make([]byte, 32), nil, 0x02, nil); err == nil {
		t.Fatal("expected short server random to be rejected")
	}
}

func TestRSAEncryptZeroModulusReturnsBoundedOutput(t *testing.T) {
	key := &RSAPublicKey{
		BitLen:  512,
		PubExp:  65537,
		Modulus: make([]byte, 72),
	}
	out := RSAEncrypt([]byte{2}, key)
	if len(out) != 72 {
		t.Fatalf("len(out) = %d, want 72", len(out))
	}
}
