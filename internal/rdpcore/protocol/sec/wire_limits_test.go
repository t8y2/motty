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

func TestNewRDPCryptoRejectsShortRandoms(t *testing.T) {
	if _, err := NewRDPCrypto(make([]byte, 32), nil, 0x02, nil); err == nil {
		t.Fatal("expected short server random to be rejected")
	}
}
