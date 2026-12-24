package remotestats

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

const comwareV7CPU = `Slot 0 CPU 0 CPU usage:
    3% in last 5 seconds
    2% in last 1 minute
    2% in last 5 minutes
Slot 1 CPU 0 CPU usage:
    11% in last 5 seconds
    30% in last 1 minute
    4% in last 5 minutes`

const comwareV7Memory = `Memory statistics are measured in KB:
Slot 0:
             Total      Used      Free    Shared   Buffers    Cached   FreeRatio
Mem:       1028192    611416    416776         0      1752    227956       46.0%
LowMem:    1028192    611416    416776         0      1752    227956       46.0%
HighMem:   1028192    611416    416776         0      1752    227956       46.0%
Slot 1:
             Total      Used      Free    Shared   Buffers    Cached   FreeRatio
Mem:        506408    362496    143912         0      1376    123024       30.7%
LowMem:     506408    362496    143912         0      1376    123024       30.7%
`

const comwareV7Interfaces = `Vlan-interface2000
Current state: UP
Line protocol state: UP
Last 300 seconds input rate: 7 bytes/sec, 56 bits/sec, 0 packets/sec
Last 300 seconds output rate: 16 bytes/sec, 128 bits/sec, 0 packets/sec
Input: 9103 packets, 611444 bytes, 0 drops
Output: 18587 packets, 1143610 bytes, 0 drops

GigabitEthernet1/1/0/31
Current state: DOWN
Line protocol state: DOWN
Last 300 seconds input: 0 packets/sec 0 bytes/sec -%
Last 300 seconds output: 0 packets/sec 0 bytes/sec -%
Input (total):  80274398 packets, 24384580165 bytes
Output (total): 110103849 packets, 90115617821 bytes

Bridge-Aggregation20
Current state: UP
Line protocol state: UP
Last 300 seconds input:  3143 packets/sec 929430 bytes/sec 0%
Last 300 seconds output:  5674 packets/sec 5945156 bytes/sec 0%
Input (total):  80274398 packets, 24384580165 bytes
Output (total): 110103849 packets, 90115617821 bytes

Ten-GigabitEthernet1/0/1
Current state: UP
Line protocol state: UP
Last 300 seconds input rate 2000000 bytes/sec, 16000000 bits/sec, 0 packets/sec
Last 300 seconds output rate: 0 packets/sec, 1000000 bytes/sec
Input: 200 packets, 3000 bytes, 0 drops
Output: 200 packets, 4000 bytes, 0 drops

FortyGigE1/0/49
Current state: Administratively DOWN
Line protocol state: DOWN
Last 300 seconds input: 500000 bytes/sec, 4000000 bits/sec, 0 packets/sec
Last 300 seconds output: 250000 bytes/sec, 2000000 bits/sec, 0 packets/sec
100 packets input, 5000 bytes, 0 drops
100 packets output, 6000 bytes, 0 drops`

const comwareV5Interfaces = `GigabitEthernet1/0/1 current state: UP
Line protocol current state: UP
Last 300 seconds input: 1000000 bytes/sec, 8000000 bits/sec, 0 packets/sec
Last 300 seconds output: 500000 bytes/sec, 4000000 bits/sec, 0 packets/sec
Input: 100 packets, 1000 bytes, 0 drops
Output: 100 packets, 2000 bytes, 0 drops
M-GigabitEthernet0/0/0 current state: DOWN
Last 300 seconds input: 500000 bytes/sec, 4000000 bits/sec, 0 packets/sec
Last 300 seconds output: 250000 bytes/sec, 2000000 bits/sec, 0 packets/sec
100 packets input, 5000 bytes, 0 drops
100 packets output, 6000 bytes, 0 drops`

func TestParseComwareV7CPUAndMemory(t *testing.T) {
	percent, ok := parseDeviceCPU(DeviceComware, []byte(comwareV7CPU))
	if !ok || percent != 11 {
		t.Fatalf("Comware V7 CPU = %v, %v; want the busiest slot's 5-second rate 11", percent, ok)
	}
	used, total, ok := parseDeviceMemory(DeviceComware, []byte(comwareV7Memory))
	if !ok || used != (611416+362496)<<10 || total != (1028192+506408)<<10 {
		t.Fatalf("Comware V7 memory = %d/%d, %v", used, total, ok)
	}
}

func TestParseComwareV7Interfaces(t *testing.T) {
	networks := parseDeviceInterfaces(DeviceComware, []byte(comwareV7Interfaces))
	if len(networks) != 3 {
		t.Fatalf("Comware V7 ports = %d, want 3: %+v", len(networks), networks)
	}
	ge := networks[0]
	if ge.Name != "GigabitEthernet1/1/0/31" || !ge.HasRate ||
		ge.ReceivePerSecond != 0 || ge.SendPerSecond != 0 ||
		ge.Received != 24384580165 || ge.Sent != 90115617821 || ge.TotalsUnavailable {
		t.Fatalf("Comware V7 GigabitEthernet = %+v", ge)
	}
	ten := networks[1]
	if ten.Name != "Ten-GigabitEthernet1/0/1" || !ten.HasRate ||
		ten.ReceivePerSecond != 2000000 || ten.SendPerSecond != 1000000 ||
		ten.Received != 3000 || ten.Sent != 4000 {
		t.Fatalf("Comware V7 Ten-GigabitEthernet = %+v", ten)
	}
	forty := networks[2]
	if forty.Name != "FortyGigE1/0/49" || !forty.HasRate ||
		forty.ReceivePerSecond != 500000 || forty.SendPerSecond != 250000 ||
		forty.Received != 5000 || forty.Sent != 6000 {
		t.Fatalf("Comware V7 FortyGigE = %+v", forty)
	}
}

func TestParseComwareV5Interfaces(t *testing.T) {
	networks := parseDeviceInterfaces(DeviceComware, []byte(comwareV5Interfaces))
	if len(networks) != 2 {
		t.Fatalf("Comware V5 ports = %d, want 2: %+v", len(networks), networks)
	}
	if networks[0].Name != "GigabitEthernet1/0/1" || networks[0].ReceivePerSecond != 1000000 ||
		networks[0].SendPerSecond != 500000 || networks[0].Received != 1000 || networks[0].Sent != 2000 {
		t.Fatalf("Comware V5 first port = %+v", networks[0])
	}
	if networks[1].Name != "M-GigabitEthernet0/0/0" || networks[1].ReceivePerSecond != 500000 ||
		networks[1].SendPerSecond != 250000 || networks[1].Received != 5000 || networks[1].Sent != 6000 {
		t.Fatalf("Comware V5 management port = %+v", networks[1])
	}
}

// testConsole is a command line that answers the fixed probes until it is told
// to drop the connection on one of them, standing in for a probe that stalls
// or overruns its limit on a large chassis.
type testConsole struct {
	mu       sync.Mutex
	buf      []byte
	closed   bool
	cond     *sync.Cond
	commands []string
	answers  map[string]string
	dropAt   string
}

func newTestConsole(prompt string, answers map[string]string, dropAt string) *testConsole {
	console := &testConsole{buf: []byte(prompt), answers: answers, dropAt: dropAt}
	console.cond = sync.NewCond(&console.mu)
	return console
}

func (console *testConsole) Read(p []byte) (int, error) {
	console.mu.Lock()
	defer console.mu.Unlock()
	for len(console.buf) == 0 && !console.closed {
		console.cond.Wait()
	}
	if len(console.buf) == 0 {
		return 0, io.EOF
	}
	n := copy(p, console.buf)
	console.buf = console.buf[n:]
	return n, nil
}

func (console *testConsole) Write(p []byte) (int, error) {
	command := strings.TrimSuffix(string(p), "\r")
	console.mu.Lock()
	console.commands = append(console.commands, command)
	drop := command == console.dropAt
	if drop {
		console.closed = true
	} else if output, ok := console.answers[command]; ok {
		console.promptLocked(output, command)
	}
	console.mu.Unlock()
	if drop {
		console.cond.Broadcast()
	}
	return len(p), nil
}

func (console *testConsole) promptLocked(output, command string) {
	console.buf = append(console.buf, "\r\n"...)
	if output != "" {
		console.buf = append(console.buf, command+"\r\n"+output+"\r\n"...)
	}
	console.buf = append(console.buf, "<H3C>"...)
	console.cond.Broadcast()
}

func (console *testConsole) Close() error {
	console.mu.Lock()
	console.closed = true
	console.mu.Unlock()
	console.cond.Broadcast()
	return nil
}

type testOpener struct{ console *testConsole }

func (opener *testOpener) OpenConsole(context.Context) (io.ReadWriteCloser, error) {
	return opener.console, nil
}

func TestDeviceConsolePublishesPartialReadingWhenAProbeEnds(t *testing.T) {
	console := newTestConsole("\r\n<H3C>", map[string]string{
		"screen-length disable": "",
		"display cpu-usage":     comwareV7CPU,
		"display memory":        comwareV7Memory,
	}, "display interface")
	worker := StartDeviceConsole(&testOpener{console}, nil, DeviceComware, 1)
	if worker == nil {
		t.Fatal("no worker")
	}
	defer worker.Close()
	select {
	case result := <-worker.Results():
		if result.Err != nil {
			t.Fatal(result.Err)
		}
		if result.Sample.CPUUnavailable || result.Sample.CPUPercent != 11 {
			t.Fatalf("CPU = %+v", result.Sample)
		}
		if result.Sample.MemoryUsedBytes != (611416+362496)<<10 || result.Sample.MemoryTotalBytes != (1028192+506408)<<10 {
			t.Fatalf("memory = %d/%d", result.Sample.MemoryUsedBytes, result.Sample.MemoryTotalBytes)
		}
		if !result.Sample.NetworkUnavailable {
			t.Fatalf("network should be unavailable: %+v", result.Sample)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("no partial reading")
	}
}

type comwareOpener struct {
	prompt  string
	answers map[string]string
	dropAt  string
}

func (o comwareOpener) OpenConsole(context.Context) (io.ReadWriteCloser, error) {
	return newTestConsole(o.prompt, o.answers, o.dropAt), nil
}

func TestDeviceConsoleDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*comwareOpener)
		want   DeviceDiagnostics
		err    error
	}{
		{"complete", func(*comwareOpener) {}, DeviceDiagnostics{}, nil},
		{"prompt", func(o *comwareOpener) { o.prompt = "private banner" }, DeviceDiagnostics{Prompt: DeviceTimeout}, ErrUnsupported},
		{"paging", func(o *comwareOpener) { delete(o.answers, "screen-length disable") }, DeviceDiagnostics{Paging: DeviceTimeout}, ErrUnsupported},
		{"first command", func(o *comwareOpener) { delete(o.answers, "display cpu-usage") }, DeviceDiagnostics{CPU: DeviceTimeout}, ErrStalled},
		{"output limit", func(o *comwareOpener) {
			o.answers["display cpu-usage"] = strings.Repeat("x", deviceOutputLimit+1)
		}, DeviceDiagnostics{CPU: DeviceOutputLimit}, ErrMalformed},
		{"session ended", func(o *comwareOpener) { o.dropAt = "display cpu-usage" }, DeviceDiagnostics{CPU: DeviceEnded}, ErrEnded},
		{"empty and unrecognized", func(o *comwareOpener) {
			o.answers["display cpu-usage"] = "  "
			o.answers["display memory"] = "private response"
			o.answers["display interface"] = ""
		}, DeviceDiagnostics{CPU: DeviceEmpty, Memory: DeviceUnrecognized, Interfaces: DeviceEmpty}, ErrUnsupported},
		{"late timeout", func(o *comwareOpener) { delete(o.answers, "display interface") }, DeviceDiagnostics{Interfaces: DeviceTimeout}, nil},
		{"empty memory", func(o *comwareOpener) { o.answers["display memory"] = "" }, DeviceDiagnostics{Memory: DeviceEmpty}, nil},
		{"missing memory", func(o *comwareOpener) { o.answers["display memory"] = "private response" }, DeviceDiagnostics{Memory: DeviceUnrecognized}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				opener := comwareOpener{prompt: "\r\n<H3C>", answers: map[string]string{
					"screen-length disable": "",
					"display cpu-usage":     comwareV7CPU,
					"display memory":        comwareV7Memory,
					"display interface":     comwareV7Interfaces,
				}}
				tc.change(&opener)
				worker := StartDeviceConsole(opener, nil, DeviceComware, 1)
				defer worker.Close()
				got := <-worker.Results()
				if !errors.Is(got.Err, tc.err) || got.Device != tc.want {
					t.Fatalf("got %+v, %v; want %+v, %v", got.Device, got.Err, tc.want, tc.err)
				}
				if tc.err == nil && (got.Sample.CPUUnavailable || got.Sample.CPUPercent != 11 ||
					(got.Sample.MemoryTotalBytes == 0) != (tc.want.Memory != 0) ||
					got.Sample.NetworkUnavailable != (tc.want.Interfaces != 0)) {
					t.Fatalf("wrong available readings: %+v", got.Sample)
				}
			})
		})
	}
}
