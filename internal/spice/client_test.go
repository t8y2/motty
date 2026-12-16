package spice

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"motty/internal/spice/spicetest"
)

func dialLocal(ctx context.Context, network, address string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, network, address)
}

func openFake(t *testing.T, cfg spicetest.Config, opts Options) (*Client, *spicetest.Server) {
	t.Helper()
	server, err := spicetest.Start(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(server.Close)
	if opts.Address == "" {
		opts.Address = server.Addr()
	}
	if opts.Dialer == nil {
		opts.Dialer = dialLocal
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { client.Close() })
	return client, server
}

func TestOpenEmptyTicketDoesNotPrompt(t *testing.T) {
	openFake(t, spicetest.Config{AuthSelection: true, Cursor: true}, Options{
		AskPassword: func() (string, error) {
			return "", errors.New("unexpected password prompt for an empty ticket")
		},
	})
}

func TestOpenSASLOnlyFails(t *testing.T) {
	server, err := spicetest.Start(spicetest.Config{SASLOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_, err = Open(ctx, Options{Address: server.Addr(), Dialer: dialLocal})
	if !errors.Is(err, ErrSASLUnsupported) {
		t.Fatalf("Open SASL-only = %v, want ErrSASLUnsupported", err)
	}
}

func TestCommonPingAckAndDisconnect(t *testing.T) {
	client, server := openFake(t, spicetest.Config{DisplayWidth: 2, DisplayHeight: 2}, Options{})
	main, err := server.WaitChannel(1, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	send := func(typ uint16, data []byte) {
		t.Helper()
		if err := main.Send(typ, data); err != nil {
			t.Fatal(err)
		}
	}
	recv := func(want uint16) spicetest.Message {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case msg := <-main.Messages():
				if msg.Type == want {
					return msg
				}
			case <-deadline:
				t.Fatalf("did not receive type %d", want)
			}
		}
	}

	ping := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12}
	send(msgPing, ping)
	pong := recv(msgcPong)
	if !bytes.Equal(pong.Data, ping) {
		t.Fatalf("pong = %x, want %x", pong.Data, ping)
	}

	var ack [8]byte
	binary.LittleEndian.PutUint32(ack[0:4], 9)
	binary.LittleEndian.PutUint32(ack[4:8], 2)
	send(msgSetAck, ack[:])
	sync := recv(msgcAckSync)
	if len(sync.Data) != 4 || binary.LittleEndian.Uint32(sync.Data) != 9 {
		t.Fatalf("ack sync = %x", sync.Data)
	}
	// One more server message consumes the second message of the window and
	// sends the window acknowledgement.
	send(msgPing, ping)
	recv(msgcPong)
	recv(msgcAck)

	var disconnect [12]byte
	binary.LittleEndian.PutUint32(disconnect[8:12], linkOK)
	send(msgDisconnecting, disconnect[:])
	select {
	case <-client.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("client did not end after DISCONNECTING")
	}
	if err := client.Err(); err == nil {
		t.Fatal("client ended without an error")
	}
}
