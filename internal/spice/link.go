package spice

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"time"
)

const maxLinkSize = 1 << 20

// Errors returned while opening a connection. Callers compare with errors.Is.
var (
	// ErrAuthFailed means the server refused the ticket or password.
	ErrAuthFailed = errors.New("spice: authentication failed")
	// ErrNeedTLS means the server refused a plaintext link and requires TLS.
	ErrNeedTLS = errors.New("spice: the server requires TLS; enable Use TLS and connect to its TLS port")
	// ErrSASLUnsupported means the server offers only SASL authentication.
	ErrSASLUnsupported = errors.New("spice: the server requires SASL authentication, which Motty does not support")
)

// LinkError is a link reply error code other than OK.
type LinkError struct {
	Code uint32
}

func (e *LinkError) Error() string {
	return fmt.Sprintf("spice: link refused: %s", linkErrorText(e.Code))
}

// Unwrap lets errors.Is match ErrNeedTLS and ErrAuthFailed.
func (e *LinkError) Unwrap() error {
	switch e.Code {
	case linkNeedSecured:
		return ErrNeedTLS
	case linkPermissionDenied:
		return ErrAuthFailed
	}
	return nil
}

type linkReply struct {
	commonCaps  []uint32
	channelCaps []uint32
	pubKey      []byte
	mini        bool
}

func (r *linkReply) hasCommon(bit int) bool { return capBit(r.commonCaps, bit) }
func (r *linkReply) hasChannel(bit int) bool {
	return capBit(r.channelCaps, bit)
}

func capBit(words []uint32, bit int) bool {
	if bit < 0 {
		return false
	}
	index := bit / 32
	if index >= len(words) {
		return false
	}
	return words[index]&(1<<uint(bit%32)) != 0
}

// capWords builds the capability word array from a list of bit numbers.
func capWords(bits ...int) []uint32 {
	n := 0
	for _, bit := range bits {
		if bit >= 0 {
			n = max(n, bit/32+1)
		}
	}
	words := make([]uint32, n)
	for _, bit := range bits {
		if bit >= 0 {
			words[bit/32] |= 1 << uint(bit%32)
		}
	}
	return words
}

// clientCommonCaps are the common capabilities we advertise on every channel.
func clientCommonCaps() []int {
	return []int{commonCapAuthSelection, commonCapAuthSpice, commonCapMiniHeader}
}

// dialLink connects one channel: dial, optional TLS from the first byte, link
// message exchange and authentication. It returns the framed connection ready
// for channel traffic.
func (c *Client) dialLink(ctx context.Context, connectionID uint32, kind channelType, id uint8, channelCapBits []int, password string) (*channelConn, *linkReply, error) {
	dial := c.opts.Dialer
	if dial == nil {
		var d net.Dialer
		dial = d.DialContext
	}
	raw, err := dial(ctx, "tcp", c.opts.Address)
	if err != nil {
		return nil, nil, err
	}
	conn := raw
	if c.opts.TLS {
		tlsConn, err := c.wrapTLS(ctx, raw)
		if err != nil {
			_ = raw.Close()
			return nil, nil, err
		}
		conn = tlsConn
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	reply, err := exchangeLink(conn, connectionID, kind, id, channelCapBits, password)
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	// The deadline covered the handshake only; the channel lives longer.
	_ = conn.SetDeadline(time.Time{})
	cc := newChannelConn(c, kind, id, conn)
	cc.mini = reply.mini
	return cc, reply, nil
}

// wrapTLS runs a TLS handshake over raw. SPICE negotiates TLS by connecting
// straight to the server's TLS port, so the handshake is the first thing on
// the connection, before any SPICE bytes. The server certificate is checked
// before the link message and therefore before any password is sent.
func (c *Client) wrapTLS(ctx context.Context, raw net.Conn) (*tls.Conn, error) {
	host, _, _ := net.SplitHostPort(c.opts.Address)
	config := &tls.Config{
		InsecureSkipVerify: true, // checked in VerifyPeerCertificate below
		VerifyPeerCertificate: func(rawCerts [][]byte, _ [][]*x509.Certificate) error {
			if len(rawCerts) == 0 {
				return errors.New("spice: the server presented no TLS certificate")
			}
			leaf, err := x509.ParseCertificate(rawCerts[0])
			if err != nil {
				return fmt.Errorf("spice: the server's TLS certificate is invalid: %w", err)
			}
			if c.opts.VerifyCertificate != nil {
				return c.opts.VerifyCertificate(c.opts.Address, leaf.Raw)
			}
			intermediates := x509.NewCertPool()
			for _, der := range rawCerts[1:] {
				if cert, err := x509.ParseCertificate(der); err == nil {
					intermediates.AddCert(cert)
				}
			}
			_, err = leaf.Verify(x509.VerifyOptions{DNSName: host, Intermediates: intermediates})
			return err
		},
	}
	tlsConn := tls.Client(raw, config)
	if err := tlsConn.HandshakeContext(ctx); err != nil {
		return nil, fmt.Errorf("spice: TLS handshake: %w", err)
	}
	return tlsConn, nil
}

func exchangeLink(conn net.Conn, connectionID uint32, kind channelType, id uint8, channelCapBits []int, password string) (*linkReply, error) {
	commonCaps := capWords(clientCommonCaps()...)
	chanCaps := capWords(channelCapBits...)
	body := make([]byte, 18+4*(len(commonCaps)+len(chanCaps)))
	binary.LittleEndian.PutUint32(body[0:4], connectionID)
	body[4] = byte(kind)
	body[5] = id
	binary.LittleEndian.PutUint32(body[6:10], uint32(len(commonCaps)))
	binary.LittleEndian.PutUint32(body[10:14], uint32(len(chanCaps)))
	binary.LittleEndian.PutUint32(body[14:18], 18)
	offset := 18
	for _, word := range commonCaps {
		binary.LittleEndian.PutUint32(body[offset:offset+4], word)
		offset += 4
	}
	for _, word := range chanCaps {
		binary.LittleEndian.PutUint32(body[offset:offset+4], word)
		offset += 4
	}
	var header [16]byte
	copy(header[0:4], spiceMagic)
	binary.LittleEndian.PutUint32(header[4:8], spiceMajor)
	binary.LittleEndian.PutUint32(header[8:12], spiceMinor)
	binary.LittleEndian.PutUint32(header[12:16], uint32(len(body)))
	if err := writeFull(conn, header[:]); err != nil {
		return nil, err
	}
	if err := writeFull(conn, body); err != nil {
		return nil, err
	}

	var replyHeader [16]byte
	if _, err := io.ReadFull(conn, replyHeader[:]); err != nil {
		return nil, fmt.Errorf("spice: reading link reply: %w", err)
	}
	if string(replyHeader[0:4]) != spiceMagic {
		return nil, protocolError("bad link reply magic")
	}
	replyMajor := binary.LittleEndian.Uint32(replyHeader[4:8])
	replyMinor := binary.LittleEndian.Uint32(replyHeader[8:12])
	if replyMajor != spiceMajor || replyMinor < 2 {
		return nil, protocolError("server protocol version %d.%d is not supported", replyMajor, replyMinor)
	}
	size := binary.LittleEndian.Uint32(replyHeader[12:16])
	if size < 178 || size > maxLinkSize {
		return nil, protocolError("bad link reply size %d", size)
	}
	replyBody := make([]byte, size)
	if _, err := io.ReadFull(conn, replyBody); err != nil {
		return nil, fmt.Errorf("spice: reading link reply: %w", err)
	}
	linkErr := binary.LittleEndian.Uint32(replyBody[0:4])
	if linkErr != linkOK {
		return nil, &LinkError{Code: linkErr}
	}
	reply := &linkReply{pubKey: append([]byte(nil), replyBody[4:4+ticketPubKeyBytes]...)}
	numCommon := binary.LittleEndian.Uint32(replyBody[166:170])
	numChannel := binary.LittleEndian.Uint32(replyBody[170:174])
	capsOffset := binary.LittleEndian.Uint32(replyBody[174:178])
	if numCommon > maxSubMessages || numChannel > maxSubMessages {
		return nil, protocolError("too many capabilities in link reply")
	}
	total := uint64(numCommon) + uint64(numChannel)
	if uint64(capsOffset) > uint64(len(replyBody)) || total*4 > uint64(len(replyBody))-uint64(capsOffset) {
		return nil, protocolError("link reply capabilities out of bounds")
	}
	pos := int(capsOffset)
	for i := uint32(0); i < numCommon; i++ {
		reply.commonCaps = append(reply.commonCaps, binary.LittleEndian.Uint32(replyBody[pos:pos+4]))
		pos += 4
	}
	for i := uint32(0); i < numChannel; i++ {
		reply.channelCaps = append(reply.channelCaps, binary.LittleEndian.Uint32(replyBody[pos:pos+4]))
		pos += 4
	}
	reply.mini = reply.hasCommon(commonCapMiniHeader)

	if err := authenticate(conn, reply, password); err != nil {
		return nil, err
	}
	return reply, nil
}

func authenticate(conn net.Conn, reply *linkReply, password string) error {
	if reply.hasCommon(commonCapAuthSelection) {
		var mechanism uint32
		switch {
		case reply.hasCommon(commonCapAuthSpice):
			mechanism = commonCapAuthSpice
		case reply.hasCommon(commonCapAuthSASL):
			return ErrSASLUnsupported
		default:
			return protocolError("server offers no supported authentication mechanism")
		}
		var buf [4]byte
		binary.LittleEndian.PutUint32(buf[:], mechanism)
		if err := writeFull(conn, buf[:]); err != nil {
			return err
		}
	}
	ticket, err := makeTicket(reply.pubKey, password)
	if err != nil {
		return err
	}
	if err := writeFull(conn, ticket); err != nil {
		return err
	}
	var result [4]byte
	if _, err := io.ReadFull(conn, result[:]); err != nil {
		return fmt.Errorf("spice: reading auth result: %w", err)
	}
	if code := binary.LittleEndian.Uint32(result[:]); code != linkOK {
		if code == linkPermissionDenied || code == linkError {
			return ErrAuthFailed
		}
		return &LinkError{Code: code}
	}
	return nil
}

// makeTicket encrypts the password as the SPICE ticket: RSA-OAEP (SHA-1) over
// password plus its NUL terminator. With no password it sends an all-zero
// ticket, which a server with ticketing disabled accepts and a ticketing
// server rejects, so a password is only asked for when one is needed.
func makeTicket(pubKeyBytes []byte, password string) ([]byte, error) {
	if password == "" {
		ticket := make([]byte, ticketBytes)
		return ticket, nil
	}
	if len(password) > spiceMaxPassLen {
		return nil, fmt.Errorf("spice: password is longer than %d bytes", spiceMaxPassLen)
	}
	if len(pubKeyBytes) != ticketPubKeyBytes {
		return nil, protocolError("server public key has size %d", len(pubKeyBytes))
	}
	key, err := x509.ParsePKIXPublicKey(pubKeyBytes)
	if err != nil {
		return nil, fmt.Errorf("spice: server ticket key: %w", err)
	}
	rsaKey, ok := key.(*rsa.PublicKey)
	if !ok {
		return nil, protocolError("server ticket key is not RSA")
	}
	plain := make([]byte, len(password)+1)
	copy(plain, password)
	encrypted, err := rsa.EncryptOAEP(sha1.New(), rand.Reader, rsaKey, plain, nil)
	if err != nil {
		return nil, fmt.Errorf("spice: encrypting ticket: %w", err)
	}
	if len(encrypted) != ticketBytes {
		return nil, protocolError("server ticket key has size %d bytes", len(encrypted))
	}
	return encrypted, nil
}
