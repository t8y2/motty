package sftpclient

import (
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestLocalCopyNames(t *testing.T) {
	at := time.Date(2026, 12, 20, 16, 35, 20, 0, time.Local)
	for _, tc := range []struct{ remote, want, ext string }{
		{"/logs/catalina.out", "catalina_20261220_163520.out", "out"},
		{"README", "README_20261220_163520", ""},
		{"/project/.env", ".env_20261220_163520", ""},
		{"/logs/服务.2026.log", "服务.2026_20261220_163520.log", "log"},
	} {
		var names LocalCopyNames
		if got, ext := names.Suggest(tc.remote, at); got != tc.want || ext != tc.ext {
			t.Errorf("%q: got %q, %q, want %q, %q", tc.remote, got, ext, tc.want, tc.ext)
		}
	}
	var names LocalCopyNames
	for i, want := range []string{"a_20261220_163520.log", "a_20261220_163520_2.log", "a_20261220_163521.log"} {
		if got, _ := names.Suggest("a.log", at.Add(time.Duration(i)*500*time.Millisecond)); got != want {
			t.Errorf("copy %d: got %q, want %q", i, got, want)
		}
	}
}

func TestLocalCopyNamesReserveSpaceForStampAndExtension(t *testing.T) {
	at := time.Date(2026, 12, 20, 16, 35, 20, 0, time.Local)
	for _, remote := range []string{"a:b.log", "CON.log", strings.Repeat("界", 83) + ".log"} {
		var names LocalCopyNames
		got, ext := names.Suggest(remote, at)
		if ext != "log" || !strings.HasSuffix(got, "_20261220_163520.log") || !strings.Contains(got, "~") ||
			len(got) > localNameLimit || !utf8.ValidString(got) || SafeLocalComponent(got) != got {
			t.Errorf("unsafe or truncated suggestion %q, extension %q", got, ext)
		}
	}
}
