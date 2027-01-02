//go:build js

package tsshd

import (
	"context"
	"io"
	"net"
	"time"
)

// Config describes one tsshd client connection.
type Config struct {
	Address          string
	ServerInfo       *ServerInfo
	DialTCP          func(ctx context.Context, network, addr string) (net.Conn, error)
	ConnectTimeout   time.Duration
	HeartbeatTimeout time.Duration
	AliveTimeout     time.Duration
	Notify           func()
}

// Client is unavailable on WebAssembly builds.
type Client struct{}

// Dial reports ErrUnsupported in the browser build.
func Dial(context.Context, Config) (*Client, error) { return nil, ErrUnsupported }

func (*Client) OpenSession(context.Context) (*Session, error) { return nil, ErrUnsupported }
func (*Client) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, ErrUnsupported
}
func (*Client) Listen(string, string) (net.Listener, error) { return nil, ErrUnsupported }
func (*Client) RTT() time.Duration                          { return 0 }
func (*Client) Lost() bool                                  { return false }
func (*Client) LastActive() time.Time                       { return time.Time{} }
func (*Client) Done() <-chan struct{}                       { return nil }
func (*Client) Err() error                                  { return ErrUnsupported }
func (*Client) Close() error                                { return nil }

// Session is unavailable on WebAssembly builds.
type Session struct{}

func (*Session) Setenv(string, string)              {}
func (*Session) RequestPty(string, int, int)        {}
func (*Session) StdinPipe() (io.WriteCloser, error) { return nil, ErrUnsupported }
func (*Session) StdoutPipe() (io.Reader, error)     { return nil, ErrUnsupported }
func (*Session) StderrPipe() (io.Reader, error)     { return nil, ErrUnsupported }
func (*Session) Shell() error                       { return ErrUnsupported }
func (*Session) Start(string) error                 { return ErrUnsupported }
func (*Session) RequestSubsystem(string) error      { return ErrUnsupported }
func (*Session) WindowChange(int, int) error        { return ErrUnsupported }
func (*Session) Wait() error                        { return ErrUnsupported }
func (*Session) ExitCode() int                      { return -1 }
func (*Session) Close() error                       { return nil }
