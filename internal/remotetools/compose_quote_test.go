package remotetools

import "testing"

func TestEscapePowerShellSingleQuotedDoublesSmartQuotes(t *testing.T) {
	got := escapePowerShellSingleQuoted("a'b\u2018c\u2019d\u201ae\u201bf")
	want := "a''b\u2018\u2018c\u2019\u2019d\u201a\u201ae\u201b\u201bf"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}
