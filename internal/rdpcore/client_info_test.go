package rdp

import (
	"encoding/binary"
	"log/slog"
	"net"
	"testing"
	"time"
	"unicode/utf16"

	"motty/internal/rdpcore/protocol/sec"
	"motty/internal/rdpcore/protocol/tpkt"
	"motty/internal/rdpcore/protocol/x224"
)

func TestValidAlternateShell(t *testing.T) {
	long := make([]byte, 32767)
	for i := range long {
		long[i] = 'a'
	}
	tests := []struct {
		name string
		in   string
		want bool
	}{
		{"empty", "", true},
		{"credentials", "user OTP:123456", true},
		{"at limit", string(long), true},
		{"over limit", string(long) + "a", false},
		{"astral rune counts twice", string(long) + "😀", false},
		{"newline", "cmd\r\n/t", false},
		{"carriage return", "cmd\r/t", false},
		{"line feed", "cmd\n/t", false},
		{"nul", "cmd\x00/t", false},
	}
	for _, tt := range tests {
		if got := ValidAlternateShell(tt.in); got != tt.want {
			t.Errorf("%s: ValidAlternateShell = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestValidateRejectsInvalidAlternateShell(t *testing.T) {
	opts := DefaultOptions()
	opts.Host = "127.0.0.1"
	opts.AlternateShell = "cmd\r\n"
	if err := opts.Validate(); err != ErrInvalidAlternateShell {
		t.Fatalf("Validate error = %v, want %v", err, ErrInvalidAlternateShell)
	}
}

func captureClientInfo(t *testing.T, opts *Options, protocol uint32) []byte {
	t.Helper()
	cConn, sConn := net.Pipe()
	defer cConn.Close()
	defer sConn.Close()
	_ = cConn.SetDeadline(time.Now().Add(3 * time.Second))
	_ = sConn.SetDeadline(time.Now().Add(3 * time.Second))

	client := &Client{
		opts:          opts,
		log:           slog.New(slog.DiscardHandler),
		userChannelID: 1002,
		ioChannelID:   1003,
		tpktConn:      tpkt.NewConn(cConn, slog.New(slog.DiscardHandler)),
	}
	client.selectedProtocol = protocol

	errCh := make(chan error, 1)
	go func() {
		errCh <- client.sendClientInfo()
	}()
	raw, err := tpkt.NewConn(sConn, slog.New(slog.DiscardHandler)).Read()
	if err != nil {
		t.Fatalf("read client info: %v", err)
	}
	if sendErr := <-errCh; sendErr != nil {
		t.Fatalf("sendClientInfo: %v", sendErr)
	}
	dt, err := x224.DecodeDataTPDU(raw)
	if err != nil {
		t.Fatalf("x224: %v", err)
	}
	if len(dt) < 12+18 {
		t.Fatalf("client info PDU too short: %d", len(dt))
	}
	return dt[8+4:]
}

func TestSendClientInfoAutologon(t *testing.T) {
	opts := DefaultOptions()
	opts.Host = "127.0.0.1"
	opts.Username, opts.Password = "alice", "sample"
	for _, tc := range []struct {
		protocol uint32
		want     uint32
	}{
		{x224.ProtocolHybrid, sec.InfoLogonNotify},
		{x224.ProtocolSSL, sec.InfoLogonNotify | sec.InfoAutologon},
		{x224.ProtocolRDP, sec.InfoLogonNotify | sec.InfoAutologon},
		{x224.ProtocolRDSTLS, sec.InfoLogonNotify | sec.InfoAutologon},
	} {
		t.Run(x224.ProtocolName(tc.protocol), func(t *testing.T) {
			info := captureClientInfo(t, opts, tc.protocol)
			flags := binary.LittleEndian.Uint32(info[4:8])
			if got := flags & (sec.InfoLogonNotify | sec.InfoAutologon); got != tc.want {
				t.Errorf("logon flags = %#x, want %#x", got, tc.want)
			}
		})
	}
}

func TestSendClientInfoCarriesAlternateShell(t *testing.T) {
	shell := "sso-user OTP:123456"
	opts := DefaultOptions()
	opts.Host = "127.0.0.1"
	opts.Username = "alice"
	opts.AlternateShell = shell
	info := captureClientInfo(t, opts, x224.ProtocolRDP)
	cbShell := int(binary.LittleEndian.Uint16(info[14:16]))
	want := utf16.Encode([]rune(shell))
	if cbShell != len(want)*2 {
		t.Fatalf("cbAlternateShell = %d, want %d", cbShell, len(want)*2)
	}
	off := 18 +
		int(binary.LittleEndian.Uint16(info[8:10])) + 2 +
		int(binary.LittleEndian.Uint16(info[10:12])) + 2 +
		int(binary.LittleEndian.Uint16(info[12:14])) + 2
	got := make([]uint16, cbShell/2)
	for i := range got {
		got[i] = binary.LittleEndian.Uint16(info[off+i*2:])
	}
	if string(utf16.Decode(got)) != shell {
		t.Errorf("alternate shell = %q, want %q", string(utf16.Decode(got)), shell)
	}
}
