package main

import (
	"fmt"
	"io"
	"log"
	"os"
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
	// comware makes the fixture speak Comware's prompts and output; comwareV7
	// selects the V7 output layout (name and state on separate lines, rate
	// labels with "rate:"), as current S7506E software prints. The default
	// fixture remains Huawei VRP.
	comware   bool
	comwareV7 bool
	// readyAt is when the command line takes input again: what was typed
	// while it attached to a second one is lost, as on a console attach.
	readyAt time.Time
	// logs makes the device print an asynchronous kernel record after every
	// prompt, the way printk does on a board whose console is idle: the first
	// record continues the prompt's own line and the next one starts below it.
	// Off unless E2E_DEVICE_CLI_LOGS=1.
	logs bool
	// paging is the console's More pager, on until the vendor's screen-length
	// command turns it off for the session.
	paging bool
}

// deviceCPU and deviceMemory are the readings a VRP switch gives the resource
// monitor. They are fixed so a test can compare what the
// monitor shows with what the device reported.
const (
	deviceCPU = `CPU Usage Stat. Cycle: 60 (Second)
CPU Usage            : 23%  Max: 71%
CPU Usage Details:
  System CPU Usage : 15%
  User CPU Usage   : 8%`

	deviceMemory = `Memory utilization statistics at 2026-11-30 10:00:00+08:00
System Total Memory Is: 1598029824 bytes
Total Memory Used Is: 188593436 bytes
Memory Using Percentage Is: 12%`

	deviceInterfaceCount = 24

	comwareCPU = `Slot 0 CPU usage: 23% in last 5 seconds
Slot 0 CPU usage: 7% in last 1 minute
Slot 0 CPU usage: 5% in last 5 minutes
Slot 1 CPU 0 CPU usage:
  11% in last 5 seconds
Slot 1 CPU 0 CPU usage:
  3% in last 1 minute
Slot 1 CPU 0 CPU usage:
  2% in last 5 minutes`

	comwareMemory = `System Total Memory(bytes): 1598029824
Total Used Memory(bytes): 188593436`

	comwareV7CPU = `Slot 0 CPU 0 CPU usage:
    7% in last 1 minute
    5% in last 5 minutes
Slot 0 CPU 0 CPU usage:
    23% in last 5 seconds
    12% in last 1 minute
    9% in last 5 minutes
Slot 1 CPU 0 CPU usage:
    4% in last 5 seconds`

	comwareV7Memory = `Memory statistics are measured in KB:
Slot 0:
             Total      Used      Free    Shared   Buffers    Cached   FreeRatio
Mem:       1560576    184173   1376403         0      1752    227956       11.8%
LowMem:    1560576    184173   1376403         0      1752    227956       11.8%
`
)

// deviceInterfaceText is the switch's port listing, each port with the last
// 300 seconds' rates and its byte totals.
func deviceInterfaceText() string {
	var b strings.Builder
	for port := 1; port <= deviceInterfaceCount; port++ {
		fmt.Fprintf(&b, "GigabitEthernet1/0/%d current state : UP\r\n", port)
		fmt.Fprintf(&b, "Line protocol current state : UP\r\n")
		fmt.Fprintf(&b, "Switch Port, PVID : 1, TPID : 8100(Hex), The Maximum Frame Length is 9216\r\n")
		fmt.Fprintf(&b, "Last 300 seconds input rate %d bits/sec, %d packets/sec\r\n", port*1000000, port*100)
		fmt.Fprintf(&b, "Last 300 seconds output rate %d bits/sec, %d packets/sec\r\n", port*500000, port*50)
		fmt.Fprintf(&b, "Input peak rate %d bits/sec,Record time: 2026-11-30 10:00:00\r\n", port*1200000)
		fmt.Fprintf(&b, "Output peak rate %d bits/sec,Record time: 2026-11-30 10:00:00\r\n", port*600000)
		fmt.Fprintf(&b, "Input: %d packets, %d bytes\r\n", port*1000, port*1000000)
		fmt.Fprintf(&b, "Unicast: 0, Multicast: 0\r\n")
		fmt.Fprintf(&b, "Output: %d packets, %d bytes\r\n", port*500, port*2000000)
		fmt.Fprintf(&b, "Unicast: 0, Multicast: 0\r\n")
	}
	return b.String()
}

// comwareInterfaceText is the V5 S7506 listing. Its rates already carry
// bytes/sec, while logical interfaces carry the same traffic as their member
// ports and are left out by the monitor.
func comwareInterfaceText() string {
	var b strings.Builder
	for port := 1; port <= deviceInterfaceCount; port++ {
		fmt.Fprintf(&b, "GigabitEthernet1/0/%d current state: UP\r\n", port)
		fmt.Fprintf(&b, "Line protocol current state: UP\r\n")
		fmt.Fprintf(&b, "Last 300 seconds input: %d bytes/sec, %d bits/sec, %d packets/sec\r\n",
			port*125000, port*1000000, port*100)
		fmt.Fprintf(&b, "Last 300 seconds output: %d bytes/sec, %d bits/sec, %d packets/sec\r\n",
			port*62500, port*500000, port*50)
		fmt.Fprintf(&b, "%d packets input, %d bytes, 0 drops\r\n", port*1000, port*1000000)
		fmt.Fprintf(&b, "%d packets output, %d bytes, 0 drops\r\n", port*500, port*2000000)
	}
	fmt.Fprintf(&b, "Vlan-interface10 current state: UP\r\n")
	fmt.Fprintf(&b, "Last 300 seconds input: 9000000 bytes/sec, 72000000 bits/sec, 0 packets/sec\r\n")
	fmt.Fprintf(&b, "1 packets input, 2 bytes, 0 drops\r\n")
	return b.String()
}

// comwareV7InterfaceText is the Comware V7 listing: the name and state are on
// separate lines and the rates are labelled "input rate:" / "output rate:",
// with logical interfaces left for the monitor to exclude.
func comwareV7InterfaceText() string {
	var b strings.Builder
	for port := 1; port <= deviceInterfaceCount; port++ {
		fmt.Fprintf(&b, "GigabitEthernet1/0/%d\r\n", port)
		fmt.Fprintf(&b, "Current state: UP\r\n")
		fmt.Fprintf(&b, "Line protocol state: UP\r\n")
		fmt.Fprintf(&b, "Description: GigabitEthernet1/0/%d Interface\r\n", port)
		fmt.Fprintf(&b, "Last 300 seconds input rate: %d bytes/sec, %d bits/sec, %d packets/sec\r\n",
			port*125000, port*1000000, port*100)
		fmt.Fprintf(&b, "Last 300 seconds output rate: %d bytes/sec, %d bits/sec, %d packets/sec\r\n",
			port*62500, port*500000, port*50)
		fmt.Fprintf(&b, "Input: %d packets, %d bytes, 0 drops\r\n", port*1000, port*1000000)
		fmt.Fprintf(&b, "Output: %d packets, %d bytes, 0 drops\r\n", port*500, port*2000000)
	}
	fmt.Fprintf(&b, "Vlan-interface10\r\n")
	fmt.Fprintf(&b, "Current state: UP\r\n")
	fmt.Fprintf(&b, "Last 300 seconds input rate: 9000000 bytes/sec, 72000000 bits/sec, 0 packets/sec\r\n")
	fmt.Fprintf(&b, "Input: 1 packets, 2 bytes, 0 drops\r\n")
	return b.String()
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
	// deviceInitramfsView is the prompt after a reboot: a different host and a
	// different prompt in every character, which a console command must still
	// recognize as the device waiting again.
	deviceInitramfsView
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
	case deviceInitramfsView:
		return "localhost:/#"
	}
	return "<switch>"
}

func serveDeviceCLI(channel ssh.Channel) {
	vendor := strings.ToLower(strings.TrimSpace(os.Getenv("E2E_DEVICE_CLI_VENDOR")))
	comwareV7 := vendor == "comware7" || vendor == "h3c7"
	device := &deviceCLI{
		channel:   channel,
		comware:   comwareV7 || vendor == "comware" || vendor == "h3c",
		comwareV7: comwareV7,
		logs:      os.Getenv("E2E_DEVICE_CLI_LOGS") == "1",
		paging:    true,
	}
	device.input.start(channel)
	fmt.Fprint(channel, "\r\nInfo: The max number of VTY users is 5.\r\n")
	device.prompt()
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
			device.prompt()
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

// prompt draws the command line and, when logs are on, the asynchronous kernel
// records that keep arriving on an idle console. The first record starts on the
// prompt's own line, as printk does when it writes without a leading newline.
func (device *deviceCLI) prompt() {
	prompt := device.view.prompt()
	if device.comware {
		switch device.view {
		case deviceUserView:
			prompt = "<H3C>"
		case deviceSystemView:
			prompt = "[H3C]"
		case deviceInterfaceView:
			prompt = "[H3C-GigabitEthernet1/0/1]"
		}
	}
	fmt.Fprint(device.channel, prompt)
	if !device.logs {
		return
	}
	fmt.Fprint(device.channel, "[   48.035383] usb 1-1: new high-speed USB device number 2 using xhci_hcd\r\n")
	fmt.Fprint(device.channel, "[   48.041767] usb 1-1: New USB device found, idVendor=1d6b, idProduct=0002\r\n")
}

// run answers one command line and reports whether the session stays open.
func (device *deviceCLI) run(command string) bool {
	switch {
	case command == "":
	case command == "display clock":
		fmt.Fprint(device.channel, time.Date(2026, 11, 30, 10, 4, 5, 0, time.UTC).Format("2006-01-02 15:04:05")+"\r\nMonday\r\nTime Zone(Default Zone Name) : UTC+00:00\r\n")
	case command == "display interface brief":
		device.paginate(24)
	case command == "display cpu-usage":
		if device.comwareV7 {
			fmt.Fprint(device.channel, comwareV7CPU+"\r\n")
		} else if device.comware {
			fmt.Fprint(device.channel, comwareCPU+"\r\n")
		} else {
			fmt.Fprint(device.channel, deviceCPU+"\r\n")
		}
	case command == "display memory-usage":
		if !device.comware {
			fmt.Fprint(device.channel, deviceMemory+"\r\n")
		}
	case command == "display memory":
		if device.comwareV7 {
			fmt.Fprint(device.channel, comwareV7Memory+"\r\n")
		} else if device.comware {
			fmt.Fprint(device.channel, comwareMemory+"\r\n")
		} else {
			fmt.Fprint(device.channel, deviceMemory+"\r\n")
		}
	case command == "display interface":
		if device.comwareV7 {
			device.printPaged(comwareV7InterfaceText())
		} else if device.comware {
			device.printPaged(comwareInterfaceText())
		} else {
			device.printPaged(deviceInterfaceText())
		}
	case command == "screen-length 0 temporary" || command == "screen-length disable":
		// The per-session switch a monitor sends before a long listing; it
		// changes nothing that outlives the console.
		device.paging = false
	case command == "reboot":
		// A board that reboots: the console shows the shutdown and the kernel
		// coming up, then waits at a prompt that shares no text with the old
		// one.
		fmt.Fprint(device.channel, "The system is going down for reboot NOW!\r\n")
		fmt.Fprint(device.channel, "[    0.000000] Booting Linux on physical CPU 0x0\r\n")
		fmt.Fprint(device.channel, "[    0.000000] Linux version 5.15.0 (builder@board)\r\n")
		fmt.Fprint(device.channel, "[    1.234567] initramfs: mounted rootfs\r\n")
		device.view = deviceInitramfsView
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

// printPaged prints a command's text a page at a time, as a device does when
// paging is on. A space shows the next page; q stops before the rest.
func (device *deviceCLI) printPaged(text string) {
	text = strings.TrimSuffix(text, "\r\n")
	lines := strings.Split(text, "\r\n")
	if !device.paging {
		for _, line := range lines {
			fmt.Fprint(device.channel, line+"\r\n")
		}
		return
	}
	const perPage = 24
	for first := 0; first < len(lines); first += perPage {
		last := min(first+perPage, len(lines))
		for _, line := range lines[first:last] {
			fmt.Fprint(device.channel, line+"\r\n")
		}
		if last == len(lines) {
			return
		}
		fmt.Fprint(device.channel, "  ---- More ----")
		if !device.nextPage() {
			return
		}
	}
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
