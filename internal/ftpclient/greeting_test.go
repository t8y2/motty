package ftpclient

import (
	"context"
	"errors"
	"net"
	"strings"
	"testing"
	"time"
)

type deadlineConn struct {
	net.Conn
	deadlineSet chan struct{}
}

func (c *deadlineConn) SetDeadline(t time.Time) error {
	err := c.Conn.SetDeadline(t)
	if !t.IsZero() && t.Before(time.Now().Add(time.Second)) {
		select {
		case c.deadlineSet <- struct{}{}:
		default:
		}
	}
	return err
}

func TestDialGreetingNoNewlineBounded(t *testing.T) {
	srv, cli0 := net.Pipe()
	cli := &deadlineConn{Conn: cli0, deadlineSet: make(chan struct{}, 4)}
	defer srv.Close()
	defer cli.Close()
	go func() {
		_, _ = srv.Write([]byte("220 hello")) // no newline
		time.Sleep(2 * time.Second)
	}()

	_, err := Dial(context.Background(), Config{
		Address: "ignored:21",
		Timeout: 50 * time.Millisecond,
		Dialer:  func(context.Context, string) (net.Conn, error) { return cli, nil },
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "i/o timeout") && !strings.Contains(err.Error(), "deadline") {
		t.Fatalf("expected timeout/deadline error, got %v", err)
	}
}

func TestDialGreetingCanceled(t *testing.T) {
	srv, cli0 := net.Pipe()
	cli := &deadlineConn{Conn: cli0, deadlineSet: make(chan struct{}, 4)}
	defer srv.Close()
	defer cli.Close()
	go func() {
		_, _ = srv.Write([]byte("220 hello")) // no newline
		time.Sleep(2 * time.Second)
	}()

	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(30 * time.Millisecond)
		cancel()
	}()
	_, err := Dial(ctx, Config{
		Address: "ignored:21",
		Timeout: 5 * time.Second,
		Dialer:  func(context.Context, string) (net.Conn, error) { return cli, nil },
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	select {
	case <-cli.deadlineSet:
	default:
		t.Fatal("cancellation did not force a deadline")
	}
}

func TestReplyLineTooLong(t *testing.T) {
	srv, cli := net.Pipe()
	defer srv.Close()
	defer cli.Close()
	go func() {
		buf := make([]byte, maxReplyLine+10)
		for i := range buf {
			buf[i] = 'a'
		}
		_, _ = srv.Write(buf)
		time.Sleep(2 * time.Second)
	}()

	_, err := Dial(context.Background(), Config{
		Address: "ignored:21",
		Timeout: 2 * time.Second,
		Dialer:  func(context.Context, string) (net.Conn, error) { return cli, nil },
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "reply line too long") {
		t.Fatalf("expected line-too-long error, got %v", err)
	}
}

func TestReplyTotalTooLong(t *testing.T) {
	srv, cli := net.Pipe()
	defer srv.Close()
	defer cli.Close()
	go func() {
		buf := strings.Repeat("x", maxReplyLine/8) + "\r\n"
		_, _ = srv.Write([]byte("220-banner\r\n"))
		for i := 0; i < 40; i++ {
			_, _ = srv.Write([]byte(buf))
		}
		time.Sleep(2 * time.Second)
	}()

	_, err := Dial(context.Background(), Config{
		Address: "ignored:21",
		Timeout: 2 * time.Second,
		Dialer:  func(context.Context, string) (net.Conn, error) { return cli, nil },
	})
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "reply too long") {
		t.Fatalf("expected total-reply-too-long error, got %v", err)
	}
}
