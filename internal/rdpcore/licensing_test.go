package rdp

import (
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"motty/internal/rdpcore/protocol/lic"
	"motty/internal/rdpcore/protocol/sec"
	"motty/internal/rdpcore/protocol/tpkt"
)

func TestLicensingProcessesEarlyEncryptedSaveSessionInfo(t *testing.T) {
	tests := []struct {
		name      string
		early     []byte
		wantError bool
		rejected  bool
	}{
		{name: "plain licensing response"},
		{name: "early session info", early: saveSessionInfoPDU()},
		{name: "unexpected capabilities", early: demandActivePDU(), wantError: true},
		{name: "truncated session info", early: saveSessionInfoPDU()[:18], wantError: true},
		{name: "license rejected after session info", early: saveSessionInfoPDU(), rejected: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			client := capabilitiesClient(t)
			reader, writer := net.Pipe()
			t.Cleanup(func() { reader.Close(); writer.Close() })
			reader.SetDeadline(time.Now().Add(3 * time.Second))
			writer.SetDeadline(time.Now().Add(3 * time.Second))
			client.tpktConn = tpkt.NewConn(reader, discardLogger)

			var clientRandom, serverRandom [32]byte
			serverRandom[0] = 1
			crypto, err := sec.NewRDPCrypto(clientRandom[:], serverRandom[:], sec.Method128Bit, discardLogger)
			if err != nil {
				t.Fatal(err)
			}
			client.crypto = crypto
			peerCipher, err := sec.NewRDPCrypto(clientRandom[:], serverRandom[:], sec.Method128Bit, discardLogger)
			if err != nil {
				t.Fatal(err)
			}
			serverError := make(chan error, 1)
			go func() {
				if test.early != nil {
					header := sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{Flags: sec.Encrypt})
					// RC4 uses the same operation in both directions. Use the
					// client read cipher to produce server-to-client test data.
					signedBody := append(make([]byte, 8), test.early...)
					if _, err := peerCipher.Decrypt(signedBody); err != nil {
						serverError <- err
						return
					}
					if err := sendDataIndication(writer, client.ioChannelID, append(header, signedBody...)); err != nil || test.wantError {
						serverError <- err
						return
					}
				}
				header := sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{Flags: sec.LicensePkt})
				validClient := []byte{lic.ErrorAlert, lic.PreambleVersion30, 16, 0, 7, 0, 0, 0, 2, 0, 0, 0, 0, 0, 0, 0}
				if test.rejected {
					validClient[4] = 6
				}
				serverError <- sendDataIndication(writer, client.ioChannelID, append(header, validClient...))
			}()
			err = client.handleLicensing()
			if test.wantError {
				if !errors.Is(err, ErrLicensingFailed) || !strings.Contains(err.Error(), "expected SEC_LICENSE_PKT flag, got 0x0008") {
					t.Fatalf("handleLicensing() = %v, want missing license flag error", err)
				}
			} else if test.rejected {
				if !errors.Is(err, ErrLicensingFailed) || !strings.Contains(err.Error(), "server error alert: code=0x00000006") {
					t.Fatalf("expected the server's licensing error, got %v", err)
				}
			} else if err != nil {
				t.Fatalf("handleLicensing() = %v", err)
			}
			if err := <-serverError; err != nil {
				t.Fatal(err)
			}
		})
	}
}
