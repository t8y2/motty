package main

import (
	"fmt"
	"io"
	"log"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
)

// deviceCLI stands in for a network device's command line, as a switch serves
// it over SSH: a prompt, one command line at a time, the device's own echo and
// line editing, and no shell syntax. A line it does not know is answered the
// way a VRP device answers it, with a caret under the first column and an
// error, which is what a POSIX command wrapper would get.
type deviceCLI struct {
	channel ssh.Channel
	view    deviceView
	input   deviceInput
	// readyAt is when the command line takes input again: what was typed
	// while it attached to a second one is lost, as on a console attach.
	readyAt time.Time
}

// deviceInput is the client's bytes in order, each with when it arrived.
type deviceInput struct {
	chunks  chan deviceChunk
	pending []byte
	at      time.Time
	err     error
}

type deviceChunk struct {
	data []byte
	at   time.Time
	err  error
}

func (input *deviceInput) start(channel ssh.Channel) {
	input.chunks = make(chan deviceChunk, 16)
	go func() {
		for {
			buf := make([]byte, 256)
			n, err := channel.Read(buf)
			input.chunks <- deviceChunk{data: buf[:n], at: time.Now(), err: err}
			if err != nil {
				return
			}
		}
	}()
}

// next is the next byte and when it arrived, or the read error once the
// client's bytes ran out.
func (input *deviceInput) next() (byte, time.Time, error) {
	for len(input.pending) == 0 {
		if input.err != nil {
			return 0, time.Time{}, input.err
		}
		chunk := <-input.chunks
		input.pending, input.at, input.err = chunk.data, chunk.at, chunk.err
	}
	b := input.pending[0]
	input.pending = input.pending[1:]
	return b, input.at, nil
}

type deviceView uint8

const (
	deviceUserView deviceView = iota
	deviceSystemView
	deviceInterfaceView
	// deviceAttachedView and deviceAttachedPrivView are a second command line the
	// first one attaches to with `connect asa`, the way a firewall chassis hands
	// over to its application CLI, before and after `enable`.
	deviceAttachedView
	deviceAttachedPrivView
)

func (view deviceView) prompt() string {
	switch view {
	case deviceSystemView:
		return "[switch]"
	case deviceInterfaceView:
		return "[switch-GigabitEthernet1/0/1]"
	case deviceAttachedView:
		return "asa> "
	case deviceAttachedPrivView:
		return "asa# "
	}
	return "<switch>"
}

func serveDeviceCLI(channel ssh.Channel) {
	device := &deviceCLI{channel: channel}
	device.input.start(channel)
	fmt.Fprint(channel, "\r\nInfo: The max number of VTY users is 5.\r\n"+device.view.prompt())
	var line []byte
	for {
		b, at, err := device.input.next()
		if err != nil {
			if err != io.EOF {
				log.Printf("device-cli read: %v", err)
			}
			return
		}
		if at.Before(device.readyAt) {
			log.Printf("device-cli dropped typeahead %q", b)
			continue
		}
		switch b {
		case '\r', '\n':
			if b == '\n' && len(line) == 0 {
				continue // the LF of a CRLF
			}
			command := strings.TrimSpace(string(line))
			line = line[:0]
			log.Printf("device-cli command=%q", command)
			fmt.Fprint(channel, "\r\n")
			if !device.run(command) {
				return
			}
			fmt.Fprint(channel, device.view.prompt())
		case 0x7f, 0x08:
			if len(line) > 0 {
				line = line[:len(line)-1]
				fmt.Fprint(channel, "\b \b")
			}
		case 3:
			log.Printf("device-cli interrupt")
		default:
			if b >= 0x20 {
				line = append(line, b)
				channel.Write([]byte{b})
			}
		}
	}
}

// run answers one command line and reports whether the session stays open.
func (device *deviceCLI) run(command string) bool {
	switch {
	case command == "":
	case command == "display clock":
		fmt.Fprint(device.channel, time.Date(2026, 11, 30, 10, 4, 5, 0, time.UTC).Format("2006-01-02 15:04:05")+"\r\nMonday\r\nTime Zone(Default Zone Name) : UTC+00:00\r\n")
	case command == "display interface brief":
		device.paginate(24)
	case command == "display hang":
		// A command that does not return in time. A device console must report
		// the timeout without sending Ctrl-C: on some devices that closes the
		// session, or steps back a view.
		fmt.Fprint(device.channel, "Waiting for a neighbour...\r\n")
		time.Sleep(1500 * time.Millisecond)
	case command == "connect asa" && device.view == deviceUserView:
		// The attach pauses in the middle of its banner, with text on the
		// cursor line that is not a prompt: quiet output alone is no sign the
		// next command can be typed.
		fmt.Fprint(device.channel, "Attaching to Diagnostic CLI ...")
		time.Sleep(1200 * time.Millisecond)
		device.readyAt = time.Now()
		fmt.Fprint(device.channel, " Press 'Ctrl+a then d' to detach.\r\nType help or '?' for a list of available commands.\r\n")
		device.view = deviceAttachedView
	case command == "enable" && device.view == deviceAttachedView:
		fmt.Fprint(device.channel, "Password: ")
		secret, ok := device.readSecret()
		fmt.Fprint(device.channel, "\r\n")
		if !ok {
			return false
		}
		log.Printf("device-cli enable accepted=%v", secret == "enablepw")
		if secret == "enablepw" {
			device.view = deviceAttachedPrivView
		} else {
			fmt.Fprint(device.channel, "Invalid password\r\n")
		}
	case command == "show privilege" && device.view == deviceAttachedPrivView:
		fmt.Fprint(device.channel, "PRIVILEGED_15\r\n")
	case command == "system-view" && device.view == deviceUserView:
		device.view = deviceSystemView
	case command == "interface GigabitEthernet1/0/1" && device.view == deviceSystemView:
		device.view = deviceInterfaceView
	case command == "quit":
		switch device.view {
		case deviceInterfaceView:
			device.view = deviceSystemView
		case deviceSystemView:
			device.view = deviceUserView
		default:
			device.channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			device.channel.Close()
			return false
		}
	default:
		device.errorAt()
	}
	return true
}

// paginate prints interfaces a page at a time, as a device does when paging is
// on. A space shows the next page; q stops before the rest.
func (device *deviceCLI) paginate(count int) {
	const perPage = 8
	for first := 0; first < count; first += perPage {
		last := min(first+perPage, count)
		for port := first + 1; port <= last; port++ {
			fmt.Fprintf(device.channel, "GigabitEthernet1/0/%d up up 1000\r\n", port)
		}
		if last == count {
			return
		}
		fmt.Fprint(device.channel, "  ---- More ----")
		if !device.nextPage() {
			return
		}
	}
}

// nextPage waits for the key that shows the next page. It reports false when
// the pager was left with q.
func (device *deviceCLI) nextPage() bool {
	for {
		b, _, err := device.input.next()
		if err != nil {
			return false
		}
		switch b {
		case ' ':
			fmt.Fprint(device.channel, "\r\x1b[K")
			return true
		case 'q', 'Q', 3:
			fmt.Fprint(device.channel, "\r\x1b[K")
			return false
		}
	}
}

// readSecret reads a line without echoing it, as a password prompt does. It
// reports false when the session ended first.
func (device *deviceCLI) readSecret() (string, bool) {
	var secret []byte
	for {
		b, _, err := device.input.next()
		if err != nil {
			return "", false
		}
		switch {
		case b == '\r' || b == '\n':
			return string(secret), true
		case b >= 0x20:
			secret = append(secret, b)
		}
	}
}

// errorAt is VRP's answer to a command it does not know: a caret under the
// first column of the command.
func (device *deviceCLI) errorAt() {
	fmt.Fprint(device.channel, strings.Repeat(" ", len(device.view.prompt()))+"^\r\nError: Unrecognized command found at '^' position.\r\n")
}
