package rfb

import (
	"encoding/binary"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	securityTight = 16

	tightClipboardMessage = 0xfc000200
	tightClipboardEnable  = 0xfc000201

	tightCapabilitySize  = 16
	maxTightCapabilities = 4096
)

// Tight wraps an existing authentication method and extends ServerInit with
// message capabilities. It is independent of the Tight framebuffer encoding.
type tightCapabilities []byte

func (caps tightCapabilities) has(code uint32, vendorAndSignature string) bool {
	for offset := 0; offset < len(caps); offset += tightCapabilitySize {
		record := caps[offset : offset+tightCapabilitySize]
		if binary.BigEndian.Uint32(record) == code && string(record[4:]) == vendorAndSignature {
			return true
		}
	}
	return false
}

func (client *Client) readTightCapabilities(count uint32) (tightCapabilities, error) {
	if count > maxTightCapabilities {
		return nil, fmt.Errorf("%w: %d Tight capabilities", ErrProtocol, count)
	}
	caps := make(tightCapabilities, int(count)*tightCapabilitySize)
	_, err := io.ReadFull(client.r, caps)
	return caps, err
}

func (client *Client) tightSecurityCaps() (tightCapabilities, error) {
	var count uint32
	if err := binary.Read(client.r, binary.BigEndian, &count); err != nil {
		return nil, err
	}
	return client.readTightCapabilities(count)
}

// tightAuthentication selects the same authentication methods as ordinary RFB.
// When the outer security selection would require a VNC password, a Tight
// None offer cannot replace that authentication.
func (client *Client) tightAuthentication(config Config, requireVNC bool) (uint8, error) {
	tunnels, err := client.tightSecurityCaps()
	if err != nil {
		return 0, err
	}
	if len(tunnels) > 0 {
		if !tunnels.has(0, "TGHTNOTUNNEL") {
			return 0, fmt.Errorf("%w: Tight tunneling", ErrUnsupported)
		}
		if err := client.write([]byte{0, 0, 0, 0}); err != nil {
			return 0, err
		}
	}

	auth, err := client.tightSecurityCaps()
	if err != nil {
		return 0, err
	}
	if len(auth) == 0 && !requireVNC {
		return 1, nil
	}

	vnc := auth.has(2, "STDVVNCAUTH_")
	none := !requireVNC && auth.has(1, "STDVNOAUTH__")
	var selected uint8
	switch {
	case vnc && (!none || config.Password != "" || config.AskPassword != nil):
		selected = 2
	case none:
		selected = 1
	default:
		return 0, fmt.Errorf("%w: Tight authentication", ErrUnsupported)
	}
	return selected, client.write([]byte{0, 0, 0, selected})
}

// initTightInteraction reads the clipboard and update capabilities following
// ServerInit. TightVNC announces UTF-8 separately in each direction.
func (client *Client) initTightInteraction() error {
	var header [8]byte
	if _, err := io.ReadFull(client.r, header[:]); err != nil {
		return err
	}
	serverMessages, err := client.readTightCapabilities(uint32(binary.BigEndian.Uint16(header[0:2])))
	if err != nil {
		return err
	}
	clientMessages, err := client.readTightCapabilities(uint32(binary.BigEndian.Uint16(header[2:4])))
	if err != nil {
		return err
	}
	count := binary.BigEndian.Uint16(header[4:6])
	if count > maxTightCapabilities {
		return fmt.Errorf("%w: %d Tight encoding capabilities", ErrProtocol, count)
	}
	if _, err := io.CopyN(io.Discard, client.r, int64(count)*tightCapabilitySize); err != nil {
		return err
	}
	client.tightContinuous = clientMessages.has(uint32(messageContinuousUpdates), "TGHTCUC_ENCU") &&
		serverMessages.has(uint32(messageContinuousUpdates), "TGHTCUS_EOCU")
	client.supportsContinuous = client.tightContinuous
	client.tightClipboardSend = clientMessages.has(tightClipboardMessage, "TGHTUTF8CUTC")
	client.tightClipboardReceive = serverMessages.has(tightClipboardMessage, "TGHTUTF8CUTS") &&
		clientMessages.has(tightClipboardEnable, "TGHTUTF8CUTE")
	return nil
}

func (client *Client) sendTightClipboard(text string) error {
	const headerSize = 8
	message := make([]byte, headerSize, headerSize+min(len(text), MaxClipboard))
	// TightVNC uses LF on the wire and adds CR itself for the Windows clipboard.
	for index, r := range text {
		if r == '\r' && index+1 < len(text) && text[index+1] == '\n' {
			continue
		}
		if len(message)+utf8.RuneLen(r) > headerSize+MaxClipboard {
			break
		}
		message = utf8.AppendRune(message, r)
	}
	binary.BigEndian.PutUint32(message[:4], tightClipboardMessage)
	binary.BigEndian.PutUint32(message[4:8], uint32(len(message)-headerSize))
	return client.write(message)
}

func (client *Client) tightCutText(sink Sink, first byte) error {
	if !client.tightClipboardReceive {
		return fmt.Errorf("%w: message type %d", ErrProtocol, first)
	}
	var header [8]byte
	header[0] = first
	if _, err := io.ReadFull(client.r, header[1:4]); err != nil {
		return err
	}
	if code := binary.BigEndian.Uint32(header[:4]); code != tightClipboardMessage {
		return fmt.Errorf("%w: Tight server message %#x", ErrProtocol, code)
	}
	if _, err := io.ReadFull(client.r, header[4:]); err != nil {
		return err
	}
	data, err := client.readCutText(binary.BigEndian.Uint32(header[4:]))
	if err == nil && data != nil {
		text := strings.ReplaceAll(strings.ToValidUTF8(string(data), "\uFFFD"), "\r\n", "\n")
		sink.ServerText(text)
	}
	return err
}
