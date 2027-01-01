package adb

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseMDNSServices(t *testing.T) {
	output := "" +
		"* daemon not running; starting now at tcp:5037\r\n" +
		"* daemon started successfully\r\n" +
		"List of discovered mdns services\r\n" +
		"adb-R5CT123456-abcdef\t_adb-tls-connect._tcp.\t192.168.1.42:37123\r\n" +
		"studio-123456\t_adb-tls-pairing._tcp.\t192.168.1.42:41235\r\n" +
		"adb-R5CT123456-abcdef\t_adb-tls-connect._tcp\t192.168.1.42:37123\r\n" +
		"ipv6-phone\t_adb-tls-pairing._tcp\t[fe80::1]:43210\r\n" +
		"other-svc\t_adb._tcp.\t192.168.1.50:5555\r\n" +
		"malformed-line-without-address\t_adb-tls-connect._tcp.\tnot-a-host-port\r\n" +
		"adb: failed to check server version\r\n"

	got := ParseMDNSServices(output)
	if len(got) != 3 {
		t.Fatalf("ParseMDNSServices() returned %d services, want 4: %+v", len(got), got)
	}

	if got[0].Name != "adb-R5CT123456-abcdef" || got[0].Address != "192.168.1.42:37123" || !got[0].IsConnect || got[0].IsPairing {
		t.Fatalf("unexpected first service: %+v", got[0])
	}
	if got[1].Name != "studio-123456" || got[1].Address != "192.168.1.42:41235" || !got[1].IsPairing || got[1].IsConnect {
		t.Fatalf("unexpected second service: %+v", got[1])
	}
	if got[2].Name != "ipv6-phone" || got[2].Address != "[fe80::1]:43210" || !got[2].IsPairing || got[2].IsConnect {
		t.Fatalf("unexpected third service: %+v", got[2])
	}
}

func TestNormalizePairingCode(t *testing.T) {
	tests := []struct {
		input string
		want  string
		ok    bool
	}{
		{input: "123456", want: "123456", ok: true},
		{input: " 123-456 ", want: "123456", ok: true},
		{input: "12 34 56", want: "123456", ok: true},
		{input: "12345", ok: false},
		{input: "1234567", ok: false},
		{input: "12345a", ok: false},
		{input: "", ok: false},
	}

	for _, tc := range tests {
		got, ok := NormalizePairingCode(tc.input)
		if ok != tc.ok || got != tc.want {
			t.Errorf("NormalizePairingCode(%q) = (%q, %v), want (%q, %v)", tc.input, got, ok, tc.want, tc.ok)
		}
	}
}

func TestClientPairValidation(t *testing.T) {
	client := Client{ADB: "/nonexistent/adb"}

	if err := client.Pair(context.Background(), "not-a-host-port", "123456"); !errors.Is(err, ErrInvalidSelector) {
		t.Fatalf("Pair(invalid address) = %v, want ErrInvalidSelector", err)
	}
	if err := client.Pair(context.Background(), "192.168.1.42:41235", "12345"); !errors.Is(err, ErrInvalidPairingCode) {
		t.Fatalf("Pair(invalid code) = %v, want ErrInvalidPairingCode", err)
	}
	if err := client.Pair(context.Background(), "192.168.1.42:41235", "123456"); !errors.Is(err, ErrPairFailed) {
		t.Fatalf("Pair(missing binary) = %v, want ErrPairFailed", err)
	}
}

func TestClientPairReadsCodeFromStdinAndAcceptsSuccess(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "pair-args")
	t.Setenv("MOTTY_ADB_PAIR_MARKER", marker)
	t.Setenv("MOTTY_ADB_HELPER_PAIR_OUTPUT",
		"* daemon not running; starting now at tcp:5037\n"+
			"* daemon started successfully\n"+
			"Enter pairing code: Successfully paired to 192.168.1.50:41235 [guid=adb-pixel]\n")
	client := Client{ADB: helperExecutable(t)}
	if err := client.Pair(context.Background(), " 192.168.1.50:41235 ", " 123-456 "); err != nil {
		t.Fatalf("Pair() error = %v", err)
	}
	data, err := os.ReadFile(marker)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(data), "192.168.1.50:41235\n123456\n"; got != want {
		t.Fatalf("adb pair arguments = %q, want %q", got, want)
	}
}

func TestClientPairRedactsCode(t *testing.T) {
	t.Setenv("MOTTY_ADB_HELPER_PAIR_OUTPUT", "error: rejected 012345")
	err := (Client{ADB: helperExecutable(t)}).Pair(context.Background(), "192.0.2.1:41235", "012345")
	if !errors.Is(err, ErrPairFailed) || strings.Contains(err.Error(), "012345") {
		t.Fatal("expected redacted failure")
	}
}

func TestClientPairRejectsNonSuccessOutput(t *testing.T) {
	tests := []struct {
		name   string
		output string
		exit   string
	}{
		{name: "failed with exit 0", output: "* daemon started successfully\nFailed: Wrong password or connection was dropped.\n"},
		{name: "error prefix with exit 0", output: "error: protocol fault (couldn't read status message)\n"},
		{name: "negative result", output: "Enter pairing code: Failed: not successfully paired"},
		{name: "empty output", output: ""},
		{name: "exit 1", output: "error: protocol fault\n", exit: "1"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv("MOTTY_ADB_HELPER_PAIR_OUTPUT", test.output)
			t.Setenv("MOTTY_ADB_HELPER_PAIR_EXIT", test.exit)
			err := (Client{ADB: helperExecutable(t)}).Pair(context.Background(), "192.168.1.50:41235", "123456")
			if !errors.Is(err, ErrPairFailed) {
				t.Fatalf("Pair() error = %v, want ErrPairFailed", err)
			}
			if errors.Is(err, ErrPairTimedOut) {
				t.Fatalf("Pair() error = %v, must not be ErrPairTimedOut", err)
			}
		})
	}
}

func TestClientPairReportsTimeoutAndCancellation(t *testing.T) {
	t.Run("timeout", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_PAIR_SLEEP_MS", "2000")
		ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel()
		err := (Client{ADB: helperExecutable(t)}).Pair(ctx, "192.168.1.50:41235", "123456")
		if !errors.Is(err, ErrPairTimedOut) {
			t.Fatalf("Pair() error = %v, want ErrPairTimedOut", err)
		}
	})
	t.Run("canceled", func(t *testing.T) {
		t.Setenv("MOTTY_ADB_PAIR_SLEEP_MS", "2000")
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := (Client{ADB: helperExecutable(t)}).Pair(ctx, "192.168.1.50:41235", "123456")
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Pair() error = %v, want context.Canceled", err)
		}
	})
}

func TestClientMDNSServicesParsesAndReportsFailure(t *testing.T) {
	t.Setenv("MOTTY_ADB_HELPER_MDNS",
		"List of discovered mdns services\n"+
			"adb-pixel\t_adb-tls-connect._tcp.\t192.168.1.50:37123\n"+
			"studio-pair\t_adb-tls-pairing._tcp.\t192.168.1.50:41235\n")
	services, err := (Client{ADB: helperExecutable(t)}).MDNSServices(context.Background())
	if err != nil {
		t.Fatalf("MDNSServices() error = %v", err)
	}
	if len(services) != 2 || !services[0].IsConnect || !services[1].IsPairing {
		t.Fatalf("MDNSServices() = %+v", services)
	}
	t.Setenv("MOTTY_ADB_MDNS_EXIT", "1")
	if _, err := (Client{ADB: helperExecutable(t)}).MDNSServices(context.Background()); err == nil {
		t.Fatal("MDNSServices() error = nil, want command failure")
	}
}
