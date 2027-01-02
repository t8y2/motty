package tsshd

import (
	"strings"
	"testing"
	"time"
)

func TestParseServerInfo(t *testing.T) {
	raw := "\x1b]0;title\a\x1b[32mWelcome banner\x1b[0m\r\n" +
		`{"ServerVer":"0.1.12","ProtoVer":4,"Port":61234,"Mode":"QUIC","ProxyKey":"0011","ServerID":42}` + "\r\n"
	info, err := ParseServerInfo(raw)
	if err != nil {
		t.Fatalf("ParseServerInfo failed: %v", err)
	}
	if info.ServerVer != "0.1.12" || info.ProtoVer != 4 || info.Port != 61234 || info.Mode != "QUIC" || info.ServerID != 42 {
		t.Fatalf("unexpected ServerInfo: %+v", info)
	}
}

func TestParseServerInfoRejectsInvalid(t *testing.T) {
	cases := []string{
		"",
		"tsshd: command not found",
		`{"ServerVer":"0.1.12","Port":0}`,
		`{"ServerVer":"0.1.12","Port":70000}`,
		`{not-json}`,
	}
	for _, tc := range cases {
		if _, err := ParseServerInfo(tc); err == nil {
			t.Errorf("expected error for %q", tc)
		}
	}
}

func TestNormalizePortRanges(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"61001", "61001"},
		{"61001-61999", "61001-61999"},
		{"61001 - 61010, 62000", "61001-61010,62000"},
		{"61001,61002-61005", "61001,61002-61005"},
	}
	for _, tc := range valid {
		got, ok := NormalizePortRanges(tc.in)
		if !ok || got != tc.want {
			t.Errorf("NormalizePortRanges(%q) = (%q, %v), want (%q, true)", tc.in, got, ok, tc.want)
		}
	}

	invalid := []string{
		"0",
		"65536",
		"62000-61000",
		"-61000",
		"61000-",
		"abc",
		"61001,,61002",
	}
	for _, tc := range invalid {
		if got, ok := NormalizePortRanges(tc); ok {
			t.Errorf("NormalizePortRanges(%q) unexpectedly succeeded with %q", tc, got)
		}
	}
}

func TestBuildCommand(t *testing.T) {
	cmd := BuildCommand(CommandOptions{
		Port:           "61001 - 61010",
		TCP:            true,
		ConnectTimeout: 15 * time.Second,
	})
	if !strings.Contains(cmd, `PATH="$PATH:/usr/local/bin:/opt/homebrew/bin:/usr/local/sbin"`) {
		t.Fatalf("expected Unix PATH prefix in %q", cmd)
	}
	if !strings.HasSuffix(cmd, "tsshd --tcp --port 61001-61010 --connect-timeout 15") {
		t.Fatalf("unexpected command: %q", cmd)
	}

	winCmd := BuildCommand(CommandOptions{
		Windows: true,
		Port:    "61500",
	})
	if winCmd != "tsshd --port 61500" {
		t.Fatalf("unexpected windows command: %q", winCmd)
	}
}
