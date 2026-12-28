package sshconn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

var ErrSudoPasswordRequired = errors.New("sshconn: sudo requires a password")

const sudoPrompt = "motty-sudo-password:"
const sudoReady = "motty-sudo-ready:"

type SudoSession struct {
	Session      *ssh.Session
	Stdin        io.WriteCloser
	Stdout       io.Reader
	Stderr       io.Reader
	sentPassword bool
}

func (channel *SudoSession) Close() error { return channel.Session.Close() }

// Match complete echoed lines before adding local error text, so a short
// password cannot change an unrelated diagnostic.
func redactSudoEcho(data []byte, password string) []byte {
	if password == "" || !bytes.Contains(data, []byte(password)) {
		return data
	}
	var out bytes.Buffer
	for line := range bytes.Lines(data) {
		content := bytes.TrimRight(line, "\r\n")
		if string(content) == password {
			out.WriteString("[redacted]")
			out.Write(line[len(content):])
		} else {
			out.Write(line)
		}
	}
	return out.Bytes()
}

func sudoCommand(command string) string {
	startup := "printf '%s' " + shellQuote(sudoReady) + " >&2; exec sh -c " + shellQuote(command)
	return "sudo -S -p " + shellQuote(sudoPrompt) + " -- sh -c " + shellQuote(startup)
}

func OpenSudo(ctx context.Context, client *ssh.Client, command, password string) (*SudoSession, error) {
	if client == nil {
		return nil, errors.New("sshconn: SSH client is not connected")
	}
	return OpenSudoWith(ctx, func(ctx context.Context) (*ssh.Session, error) {
		return openCommandSession(ctx, client)
	}, command, password)
}

// OpenSudoWith is OpenSudo on a session the caller opens itself.
func OpenSudoWith(ctx context.Context, open func(context.Context) (*ssh.Session, error), command, password string) (*SudoSession, error) {
	if command == "" {
		return nil, errors.New("sshconn: empty sudo command")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	readyCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	session, err := open(readyCtx)
	if err != nil {
		if readyCtx.Err() != nil {
			return nil, readyCtx.Err()
		}
		return nil, classifyCommandSessionError(err)
	}
	handedOff := false
	defer func() {
		if !handedOff {
			_ = session.Close()
		}
	}()
	stdin, err := session.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(readyCtx, func() { _ = session.Close() })
	defer stop()
	cmd := sudoCommand(command)
	started := make(chan error, 1)
	go func() { started <- session.Start(cmd) }()
	select {
	case err = <-started:
		if err != nil {
			return nil, classifyCommandStartError(cmd, err)
		}
	case <-readyCtx.Done():
		return nil, readyCtx.Err()
	}
	reader := bufio.NewReader(stderr)
	output := make([]byte, 0, 128)
	sentPassword := false
	for len(output) < 4096 {
		character, readErr := reader.ReadByte()
		if readErr != nil {
			if readyCtx.Err() != nil {
				return nil, readyCtx.Err()
			}
			if sentPassword {
				output = redactSudoEcho(output, password)
			}
			return nil, fmt.Errorf("sshconn: sudo could not start: %s: %w", output, readErr)
		}
		output = append(output, character)
		if bytes.HasSuffix(output, []byte(sudoReady)) {
			if readyCtx.Err() != nil {
				return nil, readyCtx.Err()
			}
			handedOff = true
			return &SudoSession{Session: session, Stdin: stdin, Stdout: stdout, Stderr: reader, sentPassword: sentPassword}, nil
		}
		if bytes.HasSuffix(output, []byte(sudoPrompt)) {
			if sentPassword {
				return nil, errors.New("sshconn: sudo password was refused")
			}
			if password == "" {
				return nil, ErrSudoPasswordRequired
			}
			if strings.ContainsAny(password, "\x00\r\n") {
				return nil, errors.New("sshconn: sudo password contains a control character")
			}
			if _, err = io.WriteString(stdin, password+"\n"); err != nil {
				return nil, err
			}
			sentPassword = true
			output = output[:0]
		}
	}
	return nil, errors.New("sshconn: sudo startup response too large")
}
