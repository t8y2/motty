package sshconn

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"

	"golang.org/x/crypto/ssh"
)

func (conn *Conn) RunSudoCommand(ctx context.Context, command, password string, maxOutputBytes int) ([]byte, error) {
	result, err := conn.runSudoCommand(ctx, command, nil, password, maxOutputBytes, false)
	if result.Truncated {
		return result.Output, fmt.Errorf("%w: limit %d bytes", ErrCommandOutputTooLarge, maxOutputBytes)
	}
	return result.Output, err
}

// RunSudoCommandInput runs one privileged command like RunSudoCommand while
// feeding input to its stdin after sudo finishes its startup handshake. The
// payload stays off the SSH exec command line so long scripts work on servers
// with strict command length limits such as Dropbear.
func (conn *Conn) RunSudoCommandInput(ctx context.Context, command string, input []byte, password string, maxOutputBytes int) ([]byte, error) {
	result, err := conn.runSudoCommand(ctx, command, input, password, maxOutputBytes, false)
	if result.Truncated {
		return result.Output, fmt.Errorf("%w: limit %d bytes", ErrCommandOutputTooLarge, maxOutputBytes)
	}
	return result.Output, err
}

func (conn *Conn) ExecSudo(ctx context.Context, command, password string, maxOutputBytes int) (ExecResult, error) {
	result, err := conn.runSudoCommand(ctx, command, nil, password, maxOutputBytes, true)
	var exit *ssh.ExitError
	if errors.As(err, &exit) && exit.Signal() == "" {
		result.ExitCode = exit.ExitStatus()
		return result, nil
	}
	return result, err
}

// ExecStreamSudo runs one command under sudo the way ExecStream does: it
// hands the command's combined stdout and stderr to write as the server
// delivers them, reports a non-zero exit status as a result, and canceling
// ctx closes only this command session.
func (conn *Conn) ExecStreamSudo(ctx context.Context, command, password string, write io.Writer) (ExecResult, error) {
	if err := ctx.Err(); err != nil {
		return ExecResult{}, err
	}
	if conn.commandSessionsDisabled() {
		return ExecResult{}, ErrCommandRefused
	}
	client, err := conn.SessionClient(ctx)
	if err != nil {
		return ExecResult{}, err
	}
	operationCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if conn.ctx != nil {
		stop := context.AfterFunc(conn.ctx, cancel)
		defer stop()
	}
	channel, err := OpenSudo(operationCtx, client, command, password)
	if err != nil {
		return ExecResult{}, err
	}
	defer channel.Close()
	stop := context.AfterFunc(operationCtx, func() { _ = channel.Close() })
	defer stop()
	_ = channel.Stdin.Close()
	stdoutDone := make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(write, channel.Stdout)
		close(stdoutDone)
	}()
	go func() {
		_, _ = io.Copy(write, channel.Stderr)
		close(stderrDone)
	}()
	err = channel.Session.Wait()
	<-stdoutDone
	<-stderrDone
	if ctx.Err() != nil {
		return ExecResult{}, ctx.Err()
	}
	if conn.ctx != nil && conn.ctx.Err() != nil {
		return ExecResult{}, ErrCanceled
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) && exit.Signal() == "" {
		return ExecResult{ExitCode: exit.ExitStatus()}, nil
	}
	return ExecResult{}, err
}

func writeSudoStdin(stdin io.WriteCloser, input []byte) {
	if len(input) == 0 {
		_ = stdin.Close()
		return
	}
	go func() {
		_, _ = io.Copy(stdin, bytes.NewReader(input))
		_ = stdin.Close()
	}()
}

func (conn *Conn) runSudoCommand(ctx context.Context, command string, input []byte, password string, limit int, withStderr bool) (ExecResult, error) {
	if limit <= 0 {
		return ExecResult{}, errors.New("sshconn: command output limit must be positive")
	}
	if err := ctx.Err(); err != nil {
		return ExecResult{}, err
	}
	if conn.commandSessionsDisabled() {
		return ExecResult{}, ErrCommandRefused
	}
	client, err := conn.SessionClient(ctx)
	if err != nil {
		return ExecResult{}, err
	}
	operationCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if conn.ctx != nil {
		stop := context.AfterFunc(conn.ctx, cancel)
		defer stop()
	}
	channel, err := OpenSudo(operationCtx, client, command, password)
	if err != nil {
		return ExecResult{}, err
	}
	defer channel.Close()
	stop := context.AfterFunc(operationCtx, func() { _ = channel.Close() })
	defer stop()
	writeSudoStdin(channel.Stdin, input)
	output := commandOutput{limit: limit, separate: withStderr}
	stdoutDone := make(chan struct{})
	stderrDone := make(chan struct{})
	go func() {
		_, _ = io.Copy(&output, channel.Stdout)
		close(stdoutDone)
	}()
	go func() {
		if withStderr {
			_, _ = io.Copy(commandErrorOutput{&output}, channel.Stderr)
		} else {
			_, _ = io.Copy(io.Discard, channel.Stderr)
		}
		close(stderrDone)
	}()
	err = channel.Session.Wait()
	<-stdoutDone
	<-stderrDone
	result := output.execResult()
	if ctx.Err() != nil {
		return ExecResult{Truncated: result.Truncated}, ctx.Err()
	}
	if conn.ctx != nil && conn.ctx.Err() != nil {
		return ExecResult{Truncated: result.Truncated}, ErrCanceled
	}
	if withStderr && channel.sentPassword {
		stdout := redactSudoEcho(result.Stdout, password)
		stderr := redactSudoEcho(result.Stderr, password)
		// Interleaved writes can split an echo in the combined transcript.
		if !bytes.Equal(stdout, result.Stdout) || !bytes.Equal(stderr, result.Stderr) {
			result.Stdout, result.Stderr = stdout, stderr
			result.Output = bytes.Join([][]byte{stdout, stderr}, nil)
		}
	}
	return result, err
}

// StreamSudoCommand runs one long-lived privileged command and calls line with
// each stdout line, as StreamCommand does. A line longer than maxLineBytes ends
// it with ErrCommandOutputTooLarge; StreamSudoCommandSkippingLongLines drains
// such a line instead so a noisy log does not end the stream.
func (conn *Conn) StreamSudoCommand(ctx context.Context, command, password string, maxLineBytes int, line func([]byte) bool) error {
	return conn.streamSudoCommand(ctx, command, nil, password, maxLineBytes, false, line)
}

// StreamSudoCommandInput runs one long-lived privileged command like
// StreamSudoCommand while feeding input to its stdin after sudo finishes its
// startup handshake and closing stdin after the last byte.
func (conn *Conn) StreamSudoCommandInput(ctx context.Context, command string, input []byte, password string, maxLineBytes int, line func([]byte) bool) error {
	return conn.streamSudoCommand(ctx, command, input, password, maxLineBytes, false, line)
}

// StreamSudoCommandSkippingLongLines is StreamSudoCommand for a stream that
// must survive log lines longer than maxLineBytes.
func (conn *Conn) StreamSudoCommandSkippingLongLines(ctx context.Context, command, password string, maxLineBytes int, line func([]byte) bool) error {
	return conn.streamSudoCommand(ctx, command, nil, password, maxLineBytes, true, line)
}

func (conn *Conn) streamSudoCommand(ctx context.Context, command string, input []byte, password string, maxLineBytes int, skipLongLines bool, line func([]byte) bool) error {
	if maxLineBytes <= 0 {
		return errors.New("sshconn: command line limit must be positive")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if conn.commandSessionsDisabled() {
		return ErrCommandRefused
	}
	client, err := conn.SessionClient(ctx)
	if err != nil {
		return err
	}
	operationCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	if conn.ctx != nil {
		stop := context.AfterFunc(conn.ctx, cancel)
		defer stop()
	}
	channel, err := OpenSudo(operationCtx, client, command, password)
	if err != nil {
		return err
	}
	defer channel.Close()
	stop := context.AfterFunc(operationCtx, func() { _ = channel.Close() })
	defer stop()
	writeSudoStdin(channel.Stdin, input)
	go io.Copy(io.Discard, channel.Stderr)
	reader := bufio.NewReaderSize(channel.Stdout, max(maxLineBytes, 16))
	stopped, err := streamLines(reader, maxLineBytes, skipLongLines, line)
	if err != nil {
		return err
	}
	if stopped {
		return nil
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if conn.ctx != nil && conn.ctx.Err() != nil {
		return ErrCanceled
	}
	return channel.Session.Wait()
}
