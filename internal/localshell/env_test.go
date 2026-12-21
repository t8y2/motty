package localshell

import (
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestParseEnvReadsOnePairPerLineLiterally(t *testing.T) {
	got, err := ParseEnv("\r\nMSYSTEM=UCRT64\r\nPATH_EXTRA=C:\\a b\r\nEMPTY=\r\nMOTTY=a=b c\\n\r\n\r\n")
	want := []string{"MSYSTEM=UCRT64", `PATH_EXTRA=C:\a b`, "EMPTY=", `MOTTY=a=b c\n`}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ParseEnv = %q, %v; want %q", got, err, want)
	}
	if got, err := ParseEnv("  \n"); err != nil || len(got) != 0 {
		t.Fatalf("blank block = %q, %v; want none", got, err)
	}
}

func TestParseEnvRefusesWhatItCannotRead(t *testing.T) {
	bad := []string{
		"NO_EQUALS",
		"1BAD=value",
		"BAD-NAME=value",
		"A=1\nA=2",
		"A=one\x00two",
		"A=one\rtwo",
		"A=one\x1btwo",
		strings.Repeat("A=1\n", MaxEnvLength/4+1),
	}
	for _, block := range bad {
		if got, err := ParseEnv(block); err == nil {
			t.Errorf("ParseEnv(%q) = %q, want an error", block, got)
		}
	}
	if (runtime.GOOS == "windows") != (func() bool {
		_, err := ParseEnv("http_proxy=a\nHTTP_PROXY=b")
		return err != nil
	}()) {
		t.Fatal("duplicate names must be refused only where the environment is case-insensitive")
	}
}
