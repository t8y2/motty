package spice

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"strings"
	"time"
	"unicode/utf8"
)

var (
	ErrTransferUnavailable = errors.New("spice: guest file transfer unavailable")
	ErrWebDAVUnavailable   = errors.New("spice: guest clipboard file sharing unavailable")
)

const (
	agentFileStart       = 10
	agentFileStatus      = 11
	agentFileData        = 12
	capFileDisabled      = 13
	capFileDetails       = 14
	transferReady        = 0
	transferCancelled    = 1
	transferSuccess      = 3
	transferNoSpace      = 4
	transferLocked       = 5
	transferDisconnected = 6
	transferDisabled     = 7
)

// Only one upload runs at a time. File data never joins the unlimited
// control-message queue. One complete data message consumes exactly one
// token, leaving control messages free to run between chunks.
type fileTransfer struct {
	id                             uint32
	started, ready, last, complete bool
	err                            error
	wake                           chan struct{}
}

func (t *fileTransfer) signal() {
	select {
	case t.wake <- struct{}{}:
	default:
	}
}

func (c *Client) failTransferLocked(err error) {
	if t := c.transfer; t != nil && !t.complete && t.err == nil {
		t.err = err
		t.signal()
	}
}

func (c *Client) fileStatusLocked(p []byte) {
	t := c.transfer
	if t == nil || !t.started || len(p) < 8 || binary.LittleEndian.Uint32(p) != t.id || t.complete || t.err != nil {
		return
	}
	status := binary.LittleEndian.Uint32(p[4:])
	switch status {
	case transferReady:
		t.ready = true
	case transferSuccess:
		if !t.last {
			t.err = protocolError("premature file transfer completion")
		} else {
			t.complete = true
		}
	case transferCancelled:
		t.err = context.Canceled
	case transferDisabled, transferDisconnected:
		t.err = ErrTransferUnavailable
	case transferNoSpace:
		t.err = errors.New("spice: not enough space in guest")
	case transferLocked:
		t.err = errors.New("spice: guest session locked")
	default:
		t.err = protocolError("guest refused file transfer (status %d)", status)
	}
	t.signal()
}

// transferStep waits for the guest's permission, available tokens or a
// terminal reply. The timeout measures inactivity, not the total file size.
func (c *Client) transferStep(ctx context.Context, t *fileTransfer, step func() (bool, error)) error {
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.agentMu.Lock()
		if t.err != nil {
			c.agentMu.Unlock()
			return t.err
		}
		done, err := step()
		c.agentMu.Unlock()
		if done || err != nil {
			return err
		}
		if timer == nil {
			timer = time.NewTimer(30 * time.Second)
		}
		select {
		case <-t.wake:
		case <-c.done:
			return io.ErrClosedPipe
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
			return context.DeadlineExceeded
		}
	}
}

// SendFile streams a single relative name using the guest agent's key-file
// metadata. Even a zero-length file needs a DATA message and final status.
func (c *Client) SendFile(ctx context.Context, name string, size int64, r io.Reader, progress func(int64)) (err error) {
	if !validFileName(name) || size < 0 {
		return errors.New("spice: invalid transfer name or size")
	}
	escaped := strings.ReplaceAll(name, " ", "\\s")
	meta := fmt.Sprintf("[vdagent-file-xfer]\nname=%s\nsize=%d\n\x00", escaped, size)
	if len(meta)+4+agentHeaderSize > vdAgentMaxDataSize {
		return errors.New("spice: transfer path too long")
	}
	c.agentMu.Lock()
	if c.transfer != nil || !c.sharing || !c.agentConnected || !c.agentCapsReady || c.hasAgentCap(capFileDisabled) {
		c.agentMu.Unlock()
		return ErrTransferUnavailable
	}
	c.nextTransfer++
	t := &fileTransfer{id: c.nextTransfer, wake: make(chan struct{}, 1)}
	c.transfer = t
	c.agentMu.Unlock()

	defer func() {
		c.agentMu.Lock()
		c.transfer = nil
		if t.started && !t.complete && t.err == nil && c.agentConnected {
			status := binary.LittleEndian.AppendUint32(nil, t.id)
			c.queueAgentMessageLocked(agentFileStatus, binary.LittleEndian.AppendUint32(status, transferCancelled))
			_ = c.flushAgentLocked()
		}
		c.agentMu.Unlock()
	}()
	if err = c.transferStep(ctx, t, func() (bool, error) {
		if c.agentTokens <= 0 {
			return false, nil
		}
		c.queueAgentMessageLocked(agentFileStart, append(binary.LittleEndian.AppendUint32(nil, t.id), meta...))
		t.started = true
		return true, c.flushAgentLocked()
	}); err != nil {
		return err
	}
	if err = c.transferStep(ctx, t, func() (bool, error) { return t.ready, nil }); err != nil {
		return err
	}
	var chunk [vdAgentMaxDataSize]byte
	binary.LittleEndian.PutUint32(chunk[:], vdAgentProtocol)
	binary.LittleEndian.PutUint32(chunk[4:], agentFileData)
	binary.LittleEndian.PutUint32(chunk[20:], t.id)
	var sent int64
	for {
		n := int(min(size-sent, int64(len(chunk)-32)))
		if _, err = io.ReadFull(r, chunk[32:32+n]); err != nil {
			return err
		}
		binary.LittleEndian.PutUint32(chunk[16:], uint32(n+12))
		binary.LittleEndian.PutUint64(chunk[24:], uint64(n))
		sent += int64(n)
		if err = c.transferStep(ctx, t, func() (bool, error) {
			if c.agentTokens <= 0 {
				return false, nil
			}
			c.agentTokens--
			t.last = sent == size
			return true, c.main.cc.writeFrame(msgcMainAgentData, chunk[:32+n])
		}); err != nil {
			return err
		}
		if progress != nil {
			progress(sent)
		}
		if sent == size {
			break
		}
	}
	return c.transferStep(ctx, t, func() (bool, error) { return t.complete, nil })
}

func validFileName(name string) bool {
	return name != "." && fs.ValidPath(name) && utf8.ValidString(name) && !strings.ContainsAny(name, "\\\x00\r\n\t:")
}

func (c *Client) cancelTransferLocked() {
	if t := c.transfer; t != nil && !t.complete && t.err == nil {
		c.failTransferLocked(ErrTransferUnavailable)
		if t.started && c.agentConnected {
			c.queueAgentMessageLocked(agentFileStatus, binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, t.id), transferCancelled))
		}
	}
}
