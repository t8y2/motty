//go:build js && wasm

package sshconn

import (
	"testing"

	"golang.org/x/crypto/ssh/knownhosts"
)

func TestWebRememberReplacingKeepsOtherHostsInTheSameRecord(t *testing.T) {
	oldKey, newKey := newTestHostKey(t), newTestHostKey(t)
	keys := &hostKeys{
		lines: []string{knownhosts.Line([]string{"a.example", "b.example"}, oldKey)},
	}
	if err := keys.rememberReplacing("a.example:22", newKey); err != nil {
		t.Fatal(err)
	}
	if err := keys.check("b.example:22", oldKey); err != nil {
		t.Fatalf("the other host's key is no longer trusted: %v", err)
	}
	if err := keys.check("a.example:22", newKey); err != nil {
		t.Fatalf("the replacement key is not trusted: %v", err)
	}
	if err := keys.check("a.example:22", oldKey); err == nil {
		t.Fatal("the old key is still trusted after a replacement")
	}
	if err := keys.check("b.example:22", newKey); err == nil {
		t.Fatal("the replacement key is trusted for the other host")
	}
}
