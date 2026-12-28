package rdp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"log/slog"
	"net"
	"testing"
	"testing/synctest"

	"motty/internal/rdpcore/protocol/disp"
	"motty/internal/rdpcore/protocol/dvc"
	"motty/internal/rdpcore/protocol/egfx"
	"motty/internal/rdpcore/protocol/lic"
	"motty/internal/rdpcore/protocol/mcs"
	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/sec"
	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
)

func sendLicensingRawPDU(conn net.Conn, channelID uint16, payload []byte) error {
	sdi := mcs.EncodeSendDataRequest(1002, channelID, payload)
	sdi[0] = mcs.DomainMCSPDUSendDataIndication
	return tpkt.NewConn(conn, slog.New(slog.DiscardHandler)).Write(x224.EncodeDataTPDU(sdi))
}

func TestReadLicensingPDUIgnoresNonZeroFlagsHi(t *testing.T) {
	// Windows Server 2019 (1809) can send non-zero/uninitialized FlagsHi bytes
	// in SEC_LICENSE_PKT. When (FlagsHi & 0x000F) is 5 or 10 (0xA), the
	// licensing reader must not misinterpret the PDU as a Server Redirection
	// PDU and read ServerRandom (e.g. 0x8FDA) as redirection packet flags.
	cases := []struct {
		name    string
		flagsHi uint16
	}{
		{name: "low_nibble_enhanced_redirect", flagsHi: 0x000A},
		{name: "high_bits_and_enhanced_redirect", flagsHi: 0x123A},
		{name: "low_nibble_standard_redirect", flagsHi: 0x0005},
		{name: "exact_enhanced_redirect_type", flagsHi: pdu.TypeEnhancedRedirect},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clientConn, serverConn := net.Pipe()
			defer clientConn.Close()
			defer serverConn.Close()

			log := slog.New(slog.DiscardHandler)
			c := &Client{
				tpktConn:    tpkt.NewConn(clientConn, log),
				ioChannelID: 1003,
				log:         log,
				logMcs:      log,
				logLic:      log,
				logPdu:      log,
			}

			// Construct a LICENSE_REQUEST with ServerRandom starting with 0xDA, 0x8F (0x8FDA LE).
			body := make([]byte, 32)
			body[0] = 0xDA
			body[1] = 0x8F
			licPayload := make([]byte, 4+len(body))
			licPayload[0] = lic.LicenseRequest
			licPayload[1] = lic.PreambleVersion30
			binary.LittleEndian.PutUint16(licPayload[2:4], uint16(len(licPayload)))
			copy(licPayload[4:], body)

			raw := append(sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{
				Flags:   sec.LicensePkt,
				FlagsHi: tc.flagsHi,
			}), licPayload...)

			done := make(chan error, 1)
			go func() {
				done <- sendLicensingRawPDU(serverConn, 1003, raw)
			}()

			preamble, gotBody, err := c.readLicensingPDU()
			if err != nil {
				t.Fatalf("readLicensingPDU() error = %v", err)
			}
			if err := <-done; err != nil {
				t.Fatalf("server write: %v", err)
			}
			if preamble.MsgType != lic.LicenseRequest {
				t.Fatalf("MsgType = 0x%02X, want 0x%02X", preamble.MsgType, lic.LicenseRequest)
			}
			if !bytes.Equal(gotBody, body) {
				t.Fatalf("body mismatch: got %x, want %x", gotBody, body)
			}
		})
	}
}

func TestReadLicensingPDULargeEnhancedRedirection(t *testing.T) {
	// An Enhanced Security Server Redirection PDU whose ShareControlHeader
	// TotalLength has bit 0x0400 set (e.g. 1024..2047 bytes with a certificate)
	// must be parsed as an Enhanced Security Redirection PDU, not mistaken for
	// a Standard Security SEC_REDIRECTION_PKT header.
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	log := slog.New(slog.DiscardHandler)
	c := &Client{
		tpktConn:    tpkt.NewConn(clientConn, log),
		ioChannelID: 1003,
		log:         log,
		logMcs:      log,
		logLic:      log,
		logPdu:      log,
	}

	// Build a large LoadBalanceInfo so the ShareControl PDU length has 0x0400 set.
	token := bytes.Repeat([]byte("A"), 1024)
	var redir bytes.Buffer
	redir.Write([]byte{0, 0}) // pad2Octets
	redir.Write(binary.LittleEndian.AppendUint16(nil, sec.RedirectionPkt))
	redir.Write(binary.LittleEndian.AppendUint16(nil, 0)) // length placeholder
	redir.Write(binary.LittleEndian.AppendUint32(nil, 42))
	redir.Write(binary.LittleEndian.AppendUint32(nil, pdu.LBLoadBalanceInfo))
	redir.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(token))))
	redir.Write(token)
	packet := redir.Bytes()
	binary.LittleEndian.PutUint16(packet[4:6], uint16(len(packet)-2))

	raw := shareControl(pdu.TypeEnhancedRedirect, packet)
	if binary.LittleEndian.Uint16(raw[0:2])&sec.RedirectionPkt == 0 {
		t.Fatalf("test setup: TotalLength 0x%04X does not have 0x0400 bit set", binary.LittleEndian.Uint16(raw[0:2]))
	}

	done := make(chan error, 1)
	go func() {
		done <- sendLicensingRawPDU(serverConn, 1003, raw)
	}()

	_, _, err := c.readLicensingPDU()
	if err := <-done; err != nil {
		t.Fatalf("server write: %v", err)
	}
	var redirErr *RedirectError
	if !errors.As(err, &redirErr) {
		t.Fatalf("readLicensingPDU() error = %v, want *RedirectError", err)
	}
	if redirErr.Info.SessionID != 42 || !bytes.Equal(redirErr.Info.LoadBalanceInfo, token) {
		t.Fatalf("unexpected RedirectInfo: %+v", redirErr.Info)
	}
}

func TestReadLicensingPDUStandardSecurityEncryptedRedirection(t *testing.T) {
	// Under Standard RDP Security, SEC_REDIRECTION_PKT arriving during
	// licensing is encrypted with an 8-byte MAC + RC4 payload and must be
	// decrypted before decoding the redirection packet.
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	log := slog.New(slog.DiscardHandler)
	clientRandom := bytes.Repeat([]byte{0x11}, 32)
	serverRandom := bytes.Repeat([]byte{0x22}, 32)
	clientCrypto, err := sec.NewRDPCrypto(clientRandom, serverRandom, sec.Method128Bit, log)
	if err != nil {
		t.Fatalf("NewRDPCrypto client: %v", err)
	}
	serverCrypto, err := sec.NewRDPCrypto(clientRandom, serverRandom, sec.Method128Bit, log)
	if err != nil {
		t.Fatalf("NewRDPCrypto server: %v", err)
	}

	c := &Client{
		tpktConn:    tpkt.NewConn(clientConn, log),
		ioChannelID: 1003,
		crypto:      clientCrypto,
		log:         log,
		logMcs:      log,
		logLic:      log,
		logPdu:      log,
	}

	// Build a Standard Security redirection packet (no 2-byte padding).
	var pkt bytes.Buffer
	pkt.Write(binary.LittleEndian.AppendUint16(nil, sec.RedirectionPkt))
	pkt.Write(binary.LittleEndian.AppendUint16(nil, 12))
	pkt.Write(binary.LittleEndian.AppendUint32(nil, 99))
	pkt.Write(binary.LittleEndian.AppendUint32(nil, pdu.LBLoadBalanceInfo))
	cookie := []byte("Cookie: msts=test\r\n")
	pkt.Write(binary.LittleEndian.AppendUint32(nil, uint32(len(cookie))))
	pkt.Write(cookie)
	plain := pkt.Bytes()
	binary.LittleEndian.PutUint16(plain[2:4], uint16(len(plain)))

	// Encrypt using the server->client RC4 stream (RC4 XOR is symmetric) and
	// prepend BasicSecurityHeader(SEC_REDIRECTION_PKT) + 8-byte MAC.
	macAndCipher := make([]byte, 8+len(plain))
	copy(macAndCipher[0:8], []byte{0xDA, 0x8F, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06})
	copy(macAndCipher[8:], plain)
	if _, err := serverCrypto.Decrypt(macAndCipher); err != nil {
		t.Fatalf("encrypting redirection packet: %v", err)
	}
	raw := append(sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{
		Flags: sec.RedirectionPkt,
	}), macAndCipher...)

	done := make(chan error, 1)
	go func() {
		done <- sendLicensingRawPDU(serverConn, 1003, raw)
	}()

	_, _, err = c.readLicensingPDU()
	if err := <-done; err != nil {
		t.Fatalf("server write: %v", err)
	}
	var redirErr *RedirectError
	if !errors.As(err, &redirErr) {
		t.Fatalf("readLicensingPDU() error = %v, want *RedirectError", err)
	}
	if redirErr.Info.SessionID != 99 || !bytes.Equal(redirErr.Info.LoadBalanceInfo, cookie) {
		t.Fatalf("unexpected RedirectInfo: %+v", redirErr.Info)
	}
}

func TestReadLicensingPDUSkipsInformationalRedirection(t *testing.T) {
	// An informational redirection (LB_NOREDIRECT) during licensing must be
	// ignored so readLicensingPDU continues reading the actual licensing PDU.
	clientConn, serverConn := net.Pipe()
	defer clientConn.Close()
	defer serverConn.Close()

	log := slog.New(slog.DiscardHandler)
	c := &Client{
		tpktConn:    tpkt.NewConn(clientConn, log),
		ioChannelID: 1003,
		log:         log,
		logMcs:      log,
		logLic:      log,
		logPdu:      log,
	}

	var redir bytes.Buffer
	redir.Write([]byte{0, 0}) // pad2Octets
	redir.Write(binary.LittleEndian.AppendUint16(nil, sec.RedirectionPkt))
	redir.Write(binary.LittleEndian.AppendUint16(nil, 12))
	redir.Write(binary.LittleEndian.AppendUint32(nil, 7))
	redir.Write(binary.LittleEndian.AppendUint32(nil, pdu.LBNoRedirect))
	redirRaw := shareControl(pdu.TypeEnhancedRedirect, redir.Bytes())

	// Followed by STATUS_VALID_CLIENT licensing error alert.
	licPayload := make([]byte, 16)
	licPayload[0] = lic.ErrorAlert
	licPayload[1] = lic.PreambleVersion30
	binary.LittleEndian.PutUint16(licPayload[2:4], uint16(len(licPayload)))
	binary.LittleEndian.PutUint32(licPayload[4:8], lic.StatusValidClient)
	licRaw := append(sec.EncodeBasicSecurityHeader(sec.BasicSecurityHeader{
		Flags: sec.LicensePkt,
	}), licPayload...)

	done := make(chan error, 1)
	go func() {
		if err := sendLicensingRawPDU(serverConn, 1003, redirRaw); err != nil {
			done <- err
			return
		}
		done <- sendLicensingRawPDU(serverConn, 1003, licRaw)
	}()

	preamble, _, err := c.readLicensingPDU()
	if err != nil {
		t.Fatalf("readLicensingPDU() error = %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("server write: %v", err)
	}
	if preamble.MsgType != lic.ErrorAlert {
		t.Fatalf("MsgType = 0x%02X, want ErrorAlert (0x%02X)", preamble.MsgType, lic.ErrorAlert)
	}
}

func makeDVCCreateReq(channelID byte, name string) []byte {
	buf := make([]byte, 2+len(name)+1)
	buf[0] = (dvc.CmdCreate << 4) | 0 // cbId=0 (1-byte channel ID)
	buf[1] = channelID
	copy(buf[2:], name)
	buf[2+len(name)] = 0
	return buf
}

func TestInitDVCRejectsUnhandledChannels(t *testing.T) {
	// Accepting unhandled dynamic virtual channels such as MS-RDPEI
	// ("Microsoft::Windows::RDS::Input") causes Windows Server 2019 to briefly
	// pop up the virtual/touch keyboard on RDP connect. Unhandled channels must
	// be rejected with STATUS_UNSUCCESSFUL (0xC0000001).
	const statusUnsuccessful uint32 = 0xC0000001

	log := slog.New(slog.DiscardHandler)
	c := &Client{
		opts: &Options{Logger: log, GFX: true},
		log:  log,
	}

	c.done = make(chan struct{})
	defer c.Close()
	var sent [][]byte
	c.initDVC(1600, func(data []byte) error {
		cp := make([]byte, len(data))
		copy(cp, data)
		sent = append(sent, cp)
		return nil
	})

	cases := []struct {
		id         byte
		name       string
		wantStatus uint32
	}{
		{id: 1, name: "Microsoft::Windows::RDS::Input", wantStatus: statusUnsuccessful},
		{id: 2, name: "Microsoft::Windows::RDS::Telemetry", wantStatus: statusUnsuccessful},
		{id: 3, name: "Microsoft::Windows::RDS::Video::Control::v08.01", wantStatus: statusUnsuccessful},
		{id: 4, name: "AUDIO_PLAYBACK_LOSSY_DVC", wantStatus: statusUnsuccessful},
		{id: 5, name: "AUDIO_PLAYBACK_DVC", wantStatus: statusUnsuccessful}, // Sound == nil
		{id: 6, name: "ECHO", wantStatus: 0},
		{id: 7, name: disp.ChannelName, wantStatus: 0},
		{id: 8, name: egfx.ChannelName, wantStatus: 0},
		{id: 10, name: egfx.ChannelName, wantStatus: statusUnsuccessful},
	}

	for _, tc := range cases {
		sent = nil
		c.dvc.ProcessPDU(makeDVCCreateReq(tc.id, tc.name))
		if len(sent) == 0 {
			t.Fatalf("channel %q: no create response sent", tc.name)
		}
		resp := sent[0]
		if len(resp) < 6 {
			t.Fatalf("channel %q: short create response (%d bytes)", tc.name, len(resp))
		}
		gotStatus := binary.LittleEndian.Uint32(resp[2:6])
		if gotStatus != tc.wantStatus {
			t.Errorf("channel %q: create status = 0x%08X, want 0x%08X", tc.name, gotStatus, tc.wantStatus)
		}
	}

	c.dvc.ProcessPDU([]byte{dvc.CmdClose << 4, 8})
	sent = nil
	c.dvc.ProcessPDU(makeDVCCreateReq(11, egfx.ChannelName))
	if len(sent) == 0 || len(sent[0]) < 6 || binary.LittleEndian.Uint32(sent[0][2:]) != 0 {
		t.Fatal("graphics channel could not reopen after server close")
	}

	// If a caller registers OnDynChannel, custom channels are delegated to it.
	c.OnDynChannel(func(name string, ch *dvc.DynChannel) {
		if name == "CustomChannel" {
			ch.SetHandler(func([]byte) {})
		}
	})
	sent = nil
	c.dvc.ProcessPDU(makeDVCCreateReq(9, "CustomChannel"))
	if len(sent) == 0 || len(sent[0]) < 6 {
		t.Fatal("CustomChannel: no create response sent")
	}
	if got := binary.LittleEndian.Uint32(sent[0][2:6]); got != 0 {
		t.Errorf("CustomChannel: create status = 0x%08X, want 0", got)
	}
	c.dvc.ProcessPDU([]byte{dvc.CmdClose << 4, 11})
	c.Close()
	sent = nil
	c.dvc.ProcessPDU(makeDVCCreateReq(12, egfx.ChannelName))
	if len(sent) == 0 || len(sent[0]) < 6 || binary.LittleEndian.Uint32(sent[0][2:]) != statusUnsuccessful || c.egfxHandler != nil {
		t.Fatal("late graphics channel survived client shutdown")
	}
}

// Motty: the server can reuse a channel ID as soon as it sees the close reply.
func TestEGFXPendingAckOnReusedChannel(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const id = 8
		log := slog.New(slog.DiscardHandler)
		c := &Client{opts: &Options{Logger: log, GFX: true}, log: log, done: make(chan struct{})}
		defer c.Close()
		// Single uncompressed ZGFX segment containing an EndFrame PDU.
		endFrame := func(frame byte) []byte {
			return []byte{0xe0, 0x04, egfx.CmdEndFrame, 0, 0, 0, 12, 0, 0, 0, frame, 0, 0, 0}
		}
		// Hold the first ACK at the transport, after the channel has admitted
		// it. A second ACK will be queued behind it when the server closes.
		started, release := make(chan struct{}), make(chan struct{})
		var sent [][]byte
		c.initDVC(1600, func(pdu []byte) error {
			if len(pdu) == 22 && binary.LittleEndian.Uint16(pdu[2:]) == egfx.CmdFrameAcknowledge && pdu[14] == 1 {
				close(started)
				<-release
			}
			sent = append(sent, pdu)
			return nil
		})
		open := func() {
			t.Helper()
			c.dvc.ProcessPDU(makeDVCCreateReq(id, egfx.ChannelName))
			if c.egfxHandler == nil || len(sent) != 2 || sent[0][0]>>4 != dvc.CmdCreate || sent[1][0]>>4 != dvc.CmdData {
				t.Fatalf("expected create and graphics capabilities, got %x", sent)
			}
			sent = nil
		}
		open()
		old := c.egfxHandler
		old.ProcessPDU(endFrame(1))
		<-started
		old.ProcessPDU(endFrame(2))
		go c.dvc.ProcessPDU([]byte{dvc.CmdClose << 4, id})
		synctest.Wait()
		if len(sent) != 0 {
			t.Errorf("close overtook an ACK waiting to write: %x", sent)
		}
		close(release)
		synctest.Wait()
		if len(sent) != 2 || len(sent[0]) != 22 || sent[0][14] != 1 || !bytes.Equal(sent[1], []byte{dvc.CmdClose << 4, id}) {
			t.Fatalf("want first ACK then close, got %x", sent)
		}
		sent = nil
		open()
		// A delayed call through the old send function must not reach the
		// replacement. The new sender must still deliver its own frame ACK.
		if err := old.SendCapsAdvertise(); err != nil {
			t.Fatal(err)
		}
		c.dvc.ProcessPDU(append([]byte{dvc.CmdData << 4, id}, endFrame(3)...))
		synctest.Wait()
		if len(sent) != 1 || len(sent[0]) != 22 || sent[0][0] != dvc.CmdData<<4 || sent[0][1] != id ||
			binary.LittleEndian.Uint16(sent[0][2:]) != egfx.CmdFrameAcknowledge || binary.LittleEndian.Uint32(sent[0][14:]) != 3 {
			t.Fatalf("expected only the replacement's ACK, got %x", sent)
		}
	})
}

// Motty: reconnect replaces the transport without a DVC close exchange.
func TestEGFXSenderCannotFollowReconnect(t *testing.T) {
	c := lifecycleClient(t, nil)
	defer c.Close()
	c.opts.GFX = true
	open := func() *captureConn {
		t.Helper()
		conn := &captureConn{}
		c.conn = conn
		c.tpktConn = tpkt.NewConn(conn, c.logTpkt)
		c.channelMap = map[uint16]string{1004: "drdynvc"}
		c.initDVC(1600, func(pdu []byte) error { return c.sendChannelData("drdynvc", pdu) })
		c.dvc.ProcessPDU(makeDVCCreateReq(8, egfx.ChannelName))
		if c.egfxHandler == nil || len(conn.takeOutput()) == 0 {
			t.Fatal("graphics channel did not open")
		}
		return conn
	}
	open()
	old := c.egfxHandler
	c.resetForReconnect()
	peer := open()
	// Exercise the same send callback as a late ACK, without relying on
	// the scheduler to keep a worker asleep across the reset.
	if err := old.SendCapsAdvertise(); err != nil {
		t.Fatal(err)
	}
	if got := peer.takeOutput(); len(got) != 0 {
		t.Fatalf("old graphics sender wrote %d bytes to the new peer", len(got))
	}
	if err := c.egfxHandler.SendCapsAdvertise(); err != nil || len(peer.takeOutput()) == 0 {
		t.Fatalf("replacement graphics sender did not write: %v", err)
	}
}

func TestBitmapSessionRejectsUnadvertisedGFXButKeepsDisplayControl(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	c := &Client{opts: &Options{Logger: log, GFX: false}, log: log}
	var response []byte
	c.initDVC(1600, func(data []byte) error {
		if response == nil {
			response = append([]byte(nil), data...)
		}
		return nil
	})
	for _, tc := range []struct {
		id     byte
		name   string
		status uint32
	}{
		{1, egfx.ChannelName, 0xc0000001}, // STATUS_UNSUCCESSFUL
		{2, disp.ChannelName, 0},
	} {
		response = nil
		c.dvc.ProcessPDU(makeDVCCreateReq(tc.id, tc.name))
		if len(response) < 6 || binary.LittleEndian.Uint32(response[2:6]) != tc.status {
			t.Fatalf("channel %q: create response %x, want status %08x", tc.name, response, tc.status)
		}
	}
	if c.egfxHandler != nil {
		t.Fatal("bitmap session created a graphics pipeline")
	}
}
