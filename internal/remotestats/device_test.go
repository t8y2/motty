package remotestats

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeConsole is a device command line for tests: output is fed through a
// condition variable, and every line written to it is answered by handle.
type fakeConsole struct {
	mu       sync.Mutex
	cond     *sync.Cond
	data     []byte
	closed   bool
	commands []string
	handle   func(command string, console *fakeConsole) string
}

func newFakeConsole(banner string, handle func(string, *fakeConsole) string) *fakeConsole {
	console := &fakeConsole{data: []byte(banner), handle: handle}
	console.cond = sync.NewCond(&console.mu)
	return console
}

func (console *fakeConsole) feed(text string) {
	console.mu.Lock()
	console.data = append(console.data, text...)
	console.mu.Unlock()
	console.cond.Broadcast()
}

func (console *fakeConsole) Read(p []byte) (int, error) {
	console.mu.Lock()
	defer console.mu.Unlock()
	for len(console.data) == 0 && !console.closed {
		console.cond.Wait()
	}
	if len(console.data) == 0 {
		return 0, io.EOF
	}
	n := copy(p, console.data)
	console.data = console.data[n:]
	return n, nil
}

func (console *fakeConsole) Write(p []byte) (int, error) {
	command := strings.TrimSuffix(string(p), "\r")
	console.mu.Lock()
	console.commands = append(console.commands, command)
	console.mu.Unlock()
	if console.handle != nil {
		if response := console.handle(command, console); response != "" {
			console.feed(response)
		}
	}
	return len(p), nil
}

func (console *fakeConsole) Close() error {
	console.mu.Lock()
	console.closed = true
	console.mu.Unlock()
	console.cond.Broadcast()
	return nil
}

func (console *fakeConsole) written() []string {
	console.mu.Lock()
	defer console.mu.Unlock()
	return append([]string(nil), console.commands...)
}

type fakeOpener struct {
	mu       sync.Mutex
	open     func() *fakeConsole
	err      error
	opens    int
	consoles []*fakeConsole
}

func newFakeOpener(console *fakeConsole) *fakeOpener {
	return &fakeOpener{open: func() *fakeConsole { return console }}
}

func (opener *fakeOpener) OpenConsole(context.Context) (io.ReadWriteCloser, error) {
	opener.mu.Lock()
	defer opener.mu.Unlock()
	opener.opens++
	if opener.err != nil {
		return nil, opener.err
	}
	console := opener.open()
	opener.consoles = append(opener.consoles, console)
	return console, nil
}

func (opener *fakeOpener) openCount() int {
	opener.mu.Lock()
	defer opener.mu.Unlock()
	return opener.opens
}

func reply(prompt, output string) string {
	if output == "" {
		return "\r\n" + prompt
	}
	return "\r\n" + output + "\r\n" + prompt
}

// promptCommands answers the paging switch and the three probes with fixed
// output, echoing the command as a device does.
func promptCommands(prompt string, outputs map[string]string) func(string, *fakeConsole) string {
	return func(command string, _ *fakeConsole) string {
		output, ok := outputs[command]
		if !ok {
			return reply(prompt, "")
		}
		return reply(prompt, command+"\r\n"+output)
	}
}

const (
	vrpCPUOutput = `CPU Usage Stat. Cycle: 60 (Second)
CPU Usage            : 23%  Max: 71%
CPU Usage Details:
  System CPU Usage : 15%
  User CPU Usage   : 8%`

	vrpMemoryOutput = `Memory utilization statistics at 2026-11-30 10:00:00+08:00
System Total Memory Is: 1598029824 bytes
Total Memory Used Is: 188593436 bytes
Memory Using Percentage Is: 12%`

	vrpInterfaceOutput = `GigabitEthernet0/0/1 current state : UP
Line protocol current state : UP
Description:uplink
Last 300 seconds input rate 8000000 bits/sec, 1000 packets/sec
Last 300 seconds output rate 4000000 bits/sec, 500 packets/sec
Input peak rate 9000000 bits/sec,Record time: 2026-11-30 09:00:00
Output peak rate 5000000 bits/sec,Record time: 2026-11-30 09:00:00
Input: 123456 packets, 78901234 bytes
Unicast: 100, Multicast: 10
Output: 654321 packets, 98765432 bytes
GigabitEthernet0/0/2 current state : DOWN
Line protocol current state : DOWN
Last 300 seconds input rate 0 bits/sec, 0 packets/sec
Last 300 seconds output rate 0 bits/sec, 0 packets/sec
Input: 0 packets, 0 bytes
Output: 0 packets, 0 bytes
2.5GE0/0/8 current state : UP
Last 300 seconds input rate 2000000 bits/sec, 0 packets/sec
Input: 9 packets, 18 bytes
Vlanif10 current state : UP
Line protocol current state : UP
Last 300 seconds input rate 9000000 bits/sec, 0 packets/sec
Input: 1 packets, 2 bytes
Eth-Trunk1 current state : UP
Last 300 seconds input rate 7000000 bits/sec, 0 packets/sec
Input: 1 packets, 2 bytes`

	iosCPUOutput = `CPU utilization for five seconds: 8%/0%; one minute: 7%; five minutes: 8%`

	iosMemoryOutput = `                Head    Total(b)     Used(b)     Free(b)   Lowest(b)  Largest(b)
Processor  61A1C000   208565432   123456789    85108643   85000000   84000000
    I/O    4C00000    16777216     1234567    15542649   15542649   15530000`

	iosInterfaceOutput = `GigabitEthernet1/0/1 is up, line protocol is up (connected)
  Hardware is Gigabit Ethernet, address is 0011.2233.4455
  5 minute input rate 16000000 bits/sec, 2000 packets/sec
  5 minute output rate 8000000 bits/sec, 1000 packets/sec
     123456 packets input, 78901234 bytes, 0 no buffer
     Received 0 broadcasts (0 IP multicasts)
     654321 packets output, 98765432 bytes, 0 underruns
GigabitEthernet1/0/2 is administratively down, line protocol is down (disabled)
  5 minute input rate 0 bits/sec, 0 packets/sec
     0 packets input, 0 bytes
     0 packets output, 0 bytes
Vlan10 is up, line protocol is up
  5 minute input rate 99000000 bits/sec, 0 packets/sec
Loopback0 is up, line protocol is up
Serial0/0/0 is up, line protocol is up
  30 second input rate 800000 bits/sec, 100 packets/sec
  30 second output rate 400000 bits/sec, 50 packets/sec
     10 packets input, 1000 bytes
     20 packets output, 2000 bytes`

	comwareCPUOutput = `Slot 0 CPU usage: 23% in last 5 seconds
Slot 0 CPU usage: 99% in last 1 minute
Slot 1 CPU 0 CPU usage:
  7% in last 5 seconds
Slot 1 CPU 1 CPU usage:
  11% in last 5 seconds`

	comwareMemoryOutput = `System Total Memory(bytes): 1598029824
Total Used Memory(bytes): 188593436`

	comwareInterfaceOutput = `GigabitEthernet1/0/1 current state: UP
Line protocol current state: UP
Last 300 seconds input: 1000000 bytes/sec, 8000000 bits/sec, 0 packets/sec
Last 300 seconds output: 500000 bytes/sec, 4000000 bits/sec, 0 packets/sec
Input: 100 packets, 1000 bytes, 0 drops
Output: 100 packets, 2000 bytes, 0 drops
Ten-GigabitEthernet1/0/2 current state: UP
Line protocol current state: UP
Last 300 seconds input rate: 2000000 bytes/sec, 16000000 bits/sec, 0 packets/sec
Last 300 seconds output rate: 1000000 bytes/sec, 8000000 bits/sec, 0 packets/sec
Input: 200 packets, 3000 bytes, 0 drops
Output: 200 packets, 4000 bytes, 0 drops
M-GigabitEthernet0/0/0 current state: DOWN
Last 300 seconds input: 500000 bytes/sec, 4000000 bits/sec, 0 packets/sec
Last 300 seconds output: 250000 bytes/sec, 2000000 bits/sec, 0 packets/sec
100 packets input, 5000 bytes, 0 drops
100 packets output, 6000 bytes, 0 drops
Vlan-interface10 current state: UP
Last 300 seconds input: 9000000 bytes/sec, 72000000 bits/sec, 0 packets/sec
Input: 1 packets, 2 bytes, 0 drops
Bridge-Aggregation1 current state: UP
Last 300 seconds input: 8000000 bytes/sec, 64000000 bits/sec, 0 packets/sec
Input: 1 packets, 2 bytes, 0 drops`
)

func TestParseDeviceCPU(t *testing.T) {
	if got, ok := parseDeviceCPU(DeviceVRP, []byte(vrpCPUOutput)); !ok || got != 23 {
		t.Fatalf("VRP CPU = %v, %v; want 23", got, ok)
	}
	// A switch whose statistics line names a time before the usage line.
	vrp := "CPU Usage Stat. Cycle: 10 (Second)\nCPU Usage Stat. Time : 2012-04-27 11:34:05\nControl Plane\nCPU Usage: 7% Max: 100%\nData Plane\nCPU Usage: 1% Max: 5%\n"
	if got, ok := parseDeviceCPU(DeviceVRP, []byte(vrp)); !ok || got != 7 {
		t.Fatalf("VRP control-plane CPU = %v, %v; want 7", got, ok)
	}
	if got, ok := parseDeviceCPU(DeviceIOS, []byte(iosCPUOutput)); !ok || got != 8 {
		t.Fatalf("IOS CPU = %v, %v; want 8", got, ok)
	}
	if got, ok := parseDeviceCPU(DeviceComware, []byte(comwareCPUOutput)); !ok || got != 23 {
		t.Fatalf("Comware CPU = %v, %v; want the busiest slot at 23", got, ok)
	}
	if _, ok := parseDeviceCPU(DeviceVRP, []byte("Error: Unrecognized command found at '^' position.")); ok {
		t.Fatal("a rejected command reported a CPU figure")
	}
}

func TestParseDeviceMemory(t *testing.T) {
	used, total, ok := parseDeviceMemory(DeviceVRP, []byte(vrpMemoryOutput))
	if !ok || used != 188593436 || total != 1598029824 {
		t.Fatalf("VRP memory = %d/%d, %v", used, total, ok)
	}
	kb := "Memory utilization statistics at 2016-05-23 16:53:36\nSystem Total Memory Is: 66272 kbytes\nTotal Used Memory Is: 39476 kbytes\nMemory Using Percentage Is: 60%\n"
	used, total, ok = parseDeviceMemory(DeviceVRP, []byte(kb))
	if !ok || used != 39476*1024 || total != 66272*1024 {
		t.Fatalf("VRP kbytes memory = %d/%d, %v", used, total, ok)
	}
	used, total, ok = parseDeviceMemory(DeviceIOS, []byte(iosMemoryOutput))
	if !ok || used != 123456789+1234567 || total != 208565432+16777216 {
		t.Fatalf("IOS memory = %d/%d, %v", used, total, ok)
	}
	used, total, ok = parseDeviceMemory(DeviceComware, []byte(comwareMemoryOutput))
	if !ok || used != 188593436 || total != 1598029824 {
		t.Fatalf("Comware V5 memory = %d/%d, %v", used, total, ok)
	}
	v7Memory := `Memory statistics are measured in KB:
Slot 1:
Mem: 1048576 262144 786432 0 0 0 25%
LowMem: 1048576 262144 786432 0 0 0 25%
Slot 2:
Mem: 2097152 524288 1572864 0 0 0 25%
HighMem: 2097152 524288 1572864 0 0 0 25%`
	used, total, ok = parseDeviceMemory(DeviceComware, []byte(v7Memory))
	if !ok || used != 786432<<10 || total != 3145728<<10 {
		t.Fatalf("Comware V7 memory = %d/%d, %v", used, total, ok)
	}
	if _, _, ok := parseDeviceMemory(DeviceVRP, []byte("Error: Unrecognized command found at '^' position.")); ok {
		t.Fatal("a rejected command reported memory")
	}
}

func TestParseDeviceInterfaces(t *testing.T) {
	networks := parseDeviceInterfaces(DeviceVRP, []byte(vrpInterfaceOutput))
	if len(networks) != 3 {
		t.Fatalf("VRP ports = %d, want 3: %+v", len(networks), networks)
	}
	if networks[2].Name != "2.5GE0/0/8" || networks[2].ReceivePerSecond != 2000000/8 {
		t.Fatalf("VRP 2.5GE port = %+v", networks[2])
	}
	first := networks[0]
	if first.Name != "GigabitEthernet0/0/1" || !first.HasRate ||
		first.ReceivePerSecond != 8000000/8 || first.SendPerSecond != 4000000/8 ||
		first.Received != 78901234 || first.Sent != 98765432 || first.TotalsUnavailable {
		t.Fatalf("VRP first port = %+v", first)
	}
	if networks[1].Name != "GigabitEthernet0/0/2" || !networks[1].HasRate {
		t.Fatalf("VRP second port = %+v", networks[1])
	}

	networks = parseDeviceInterfaces(DeviceIOS, []byte(iosInterfaceOutput))
	if len(networks) != 3 {
		t.Fatalf("IOS ports = %d, want 3: %+v", len(networks), networks)
	}
	if networks[0].Name != "GigabitEthernet1/0/1" || networks[0].ReceivePerSecond != 16000000/8 ||
		networks[0].SendPerSecond != 8000000/8 || networks[0].Received != 78901234 {
		t.Fatalf("IOS first port = %+v", networks[0])
	}
	serial := networks[2]
	if serial.Name != "Serial0/0/0" || serial.ReceivePerSecond != 800000/8 || serial.SendPerSecond != 400000/8 {
		t.Fatalf("IOS serial port = %+v", serial)
	}

	networks = parseDeviceInterfaces(DeviceComware, []byte(comwareInterfaceOutput))
	if len(networks) != 3 {
		t.Fatalf("Comware ports = %d, want 3: %+v", len(networks), networks)
	}
	if networks[0].Name != "GigabitEthernet1/0/1" || networks[0].ReceivePerSecond != 1000000 ||
		networks[0].SendPerSecond != 500000 || networks[0].Received != 1000 || networks[0].Sent != 2000 {
		t.Fatalf("Comware first port = %+v", networks[0])
	}
	if networks[1].Name != "Ten-GigabitEthernet1/0/2" || networks[1].ReceivePerSecond != 2000000 ||
		networks[1].SendPerSecond != 1000000 {
		t.Fatalf("Comware ten-gigabit port = %+v", networks[1])
	}
	if networks[2].Name != "M-GigabitEthernet0/0/0" || networks[2].ReceivePerSecond != 500000 ||
		networks[2].SendPerSecond != 250000 || networks[2].Received != 5000 || networks[2].Sent != 6000 {
		t.Fatalf("Comware management port = %+v", networks[2])
	}
}

func TestDeviceConsolePromptSurvivesConsoleLogs(t *testing.T) {
	console := newFakeConsole("\r\nInfo: The max number of VTY users is 5.\r\n<switch>[   48.035383] usb 1-1: new high-speed USB device number 2 using xhci_hcd\r\n[   48.041767] New USB device found\r\n", promptCommands("<switch>", map[string]string{
		"display cpu-usage": vrpCPUOutput,
	}))
	opener := newFakeOpener(console)
	session, err := openDeviceConsole(context.Background(), opener, DeviceVRP)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	if session.prompt != "<switch>" {
		t.Fatalf("prompt = %q", session.prompt)
	}
	output, err := session.command(context.Background(), "display cpu-usage", time.Second, deviceOutputLimit)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), "CPU Usage            : 23%") {
		t.Fatalf("output = %q", output)
	}
}

func TestDeviceConsoleAnswersPager(t *testing.T) {
	page := 0
	handle := func(command string, console *fakeConsole) string {
		switch command {
		case "display interface":
			page = 1
			return "\r\nGigabitEthernet0/0/1 current state : UP\r\nLast 300 seconds input rate 8000000 bits/sec, 0 packets/sec\r\nInput: 1 packets, 2 bytes\r\n  ---- More ----"
		case "":
			return ""
		case " ":
			if page == 1 {
				page = 2
				return "\rGigabitEthernet0/0/2 current state : UP\r\nLast 300 seconds input rate 4000000 bits/sec, 0 packets/sec\r\nInput: 3 packets, 4 bytes\r\n<switch>"
			}
		}
		return "\r\n<switch>"
	}
	console := newFakeConsole("\r\n<switch>", handle)
	opener := newFakeOpener(console)
	session, err := openDeviceConsole(context.Background(), opener, DeviceVRP)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	output, err := session.command(context.Background(), "display interface", time.Second, deviceOutputLimit)
	if err != nil {
		t.Fatal(err)
	}
	networks := parseDeviceInterfaces(DeviceVRP, output)
	if len(networks) != 2 {
		t.Fatalf("ports after paging = %d: %q", len(networks), output)
	}
	if page != 2 {
		t.Fatalf("pager advanced to page %d", page)
	}
}

func TestStartDeviceConsoleVRP(t *testing.T) {
	console := newFakeConsole("\r\n<switch>", promptCommands("<switch>", map[string]string{
		"display cpu-usage":    vrpCPUOutput,
		"display memory-usage": vrpMemoryOutput,
		"display interface":    vrpInterfaceOutput,
	}))
	opener := newFakeOpener(console)
	worker := StartDeviceConsole(opener, nil, DeviceVRP, 1)
	if worker == nil {
		t.Fatal("no worker")
	}
	defer worker.Close()
	select {
	case result := <-worker.Results():
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		sample := result.Sample
		if sample.CPUUnavailable || sample.CPUPercent != 23 {
			t.Fatalf("CPU = %+v", sample)
		}
		if sample.MemoryUsedBytes != 188593436 || sample.MemoryTotalBytes != 1598029824 {
			t.Fatalf("memory = %d/%d", sample.MemoryUsedBytes, sample.MemoryTotalBytes)
		}
		if sample.NetworkUnavailable || sample.ReceiveBytesPerSecond != (8000000+2000000)/8 || sample.SendBytesPerSecond != 4000000/8 {
			t.Fatalf("network = %d/%d unavailable=%v", sample.ReceiveBytesPerSecond, sample.SendBytesPerSecond, sample.NetworkUnavailable)
		}
		if result.Details == nil || len(result.Details.Networks) != 3 {
			t.Fatalf("details = %+v", result.Details)
		}
		if got := console.written(); len(got) == 0 || got[0] != "screen-length 0 temporary" {
			t.Fatalf("first command = %q", got[0])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reading")
	}
}

func TestStartDeviceConsoleUnsupportedAnswers(t *testing.T) {
	opener := &fakeOpener{open: func() *fakeConsole {
		return newFakeConsole("\r\n<switch>", promptCommands("<switch>", nil))
	}}
	worker := StartDeviceConsole(opener, nil, DeviceVRP, 1)
	defer worker.Close()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case result, ok := <-worker.Results():
			if !ok {
				t.Fatal("results closed without a terminal error")
			}
			if result.Err != nil {
				if !errors.Is(result.Err, ErrUnsupported) {
					t.Fatalf("error = %v", result.Err)
				}
				return
			}
		case <-deadline:
			t.Fatal("no terminal error")
		}
	}
}

func TestDeviceConsoleIOSPromptAndWorker(t *testing.T) {
	if prompt, ok := findDevicePrompt([]byte("\r\nUser Access Verification\r\nswitch#"), DeviceIOS); !ok || prompt != "switch#" {
		t.Fatalf("IOS prompt = %q, %v", prompt, ok)
	}
	if _, ok := findDevicePrompt([]byte("\r\nUser Access Verification\r\nswitch#"), DeviceVRP); ok {
		t.Fatal("a VRP console accepted an IOS prompt")
	}
	console := newFakeConsole("\r\nswitch#", promptCommands("switch#", map[string]string{
		"terminal length 0":      "",
		"show processes cpu":     iosCPUOutput,
		"show memory statistics": iosMemoryOutput,
		"show interfaces":        iosInterfaceOutput,
	}))
	opener := newFakeOpener(console)
	worker := StartDeviceConsole(opener, nil, DeviceIOS, 1)
	if worker == nil {
		t.Fatal("no worker")
	}
	defer worker.Close()
	select {
	case result := <-worker.Results():
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		sample := result.Sample
		if sample.CPUUnavailable || sample.CPUPercent != 8 {
			t.Fatalf("CPU = %+v", sample)
		}
		if sample.MemoryUsedBytes != 123456789+1234567 || sample.MemoryTotalBytes != 208565432+16777216 {
			t.Fatalf("memory = %d/%d", sample.MemoryUsedBytes, sample.MemoryTotalBytes)
		}
		if sample.ReceiveBytesPerSecond != (16000000+800000)/8 || sample.SendBytesPerSecond != (8000000+400000)/8 {
			t.Fatalf("rates = %d/%d", sample.ReceiveBytesPerSecond, sample.SendBytesPerSecond)
		}
		if result.Details == nil || len(result.Details.Networks) != 3 {
			t.Fatalf("details = %+v", result.Details)
		}
		if got := console.written(); len(got) == 0 || got[0] != "terminal length 0" {
			t.Fatalf("first command = %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reading")
	}
}

func TestDeviceConsoleComwareS7506PromptAndWorker(t *testing.T) {
	if prompt, ok := findDevicePrompt([]byte("\r\nPress ENTER to get started.\r\n<H3C>"), DeviceComware); !ok || prompt != "<H3C>" {
		t.Fatalf("Comware prompt = %q, %v", prompt, ok)
	}
	console := newFakeConsole("\r\nPress ENTER to get started.\r\n<H3C>", promptCommands("<H3C>", map[string]string{
		"screen-length disable": "",
		"display cpu-usage":     comwareCPUOutput,
		"display memory":        comwareMemoryOutput,
		"display interface":     comwareInterfaceOutput,
	}))
	opener := newFakeOpener(console)
	worker := StartDeviceConsole(opener, nil, DeviceComware, 1)
	if worker == nil {
		t.Fatal("no worker")
	}
	defer worker.Close()
	select {
	case result := <-worker.Results():
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		sample := result.Sample
		if sample.CPUUnavailable || sample.CPUPercent != 23 {
			t.Fatalf("CPU = %+v", sample)
		}
		if sample.MemoryUsedBytes != 188593436 || sample.MemoryTotalBytes != 1598029824 {
			t.Fatalf("memory = %d/%d", sample.MemoryUsedBytes, sample.MemoryTotalBytes)
		}
		if sample.ReceiveBytesPerSecond != 3500000 || sample.SendBytesPerSecond != 1750000 {
			t.Fatalf("rates = %d/%d", sample.ReceiveBytesPerSecond, sample.SendBytesPerSecond)
		}
		if result.Details == nil || len(result.Details.Networks) != 3 {
			t.Fatalf("details = %+v", result.Details)
		}
		if got := console.written(); len(got) == 0 || got[0] != "screen-length disable" {
			t.Fatalf("first command = %q", got[0])
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no reading")
	}
}
