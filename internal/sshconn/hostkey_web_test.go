//go:build js && wasm

package sshconn

import (
	"strings"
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

func TestWebRememberReplacingExcludesHostFromMatchingPatterns(t *testing.T) {
	oldKey, newKey := newTestHostKey(t), newTestHostKey(t)
	cases := []struct {
		name      string
		lines     []string
		target    string
		sibling   string
		unchanged bool
	}{
		{
			name:    "same line wildcard",
			lines:   []string{knownhosts.Line([]string{"a.example", "*.example"}, oldKey)},
			target:  "a.example:22",
			sibling: "b.example:22",
		},
		{
			name:    "separate line wildcard",
			lines:   []string{knownhosts.Line([]string{"a.example"}, oldKey), knownhosts.Line([]string{"*.example"}, oldKey)},
			target:  "a.example:22",
			sibling: "b.example:22",
		},
		{
			name:      "already negated",
			lines:     []string{knownhosts.Line([]string{"*.example", "!a.example"}, oldKey)},
			target:    "a.example:22",
			sibling:   "b.example:22",
			unchanged: true,
		},
		{
			name:    "bracketed port",
			lines:   []string{knownhosts.Line([]string{"[a.example]:2222", "[*.example]:2222"}, oldKey)},
			target:  "a.example:2222",
			sibling: "b.example:2222",
		},
		{
			name:    "explicit default port",
			lines:   []string{"[a.example]:22,[*.example]:22 " + strings.TrimPrefix(knownhosts.Line([]string{"x"}, oldKey), "x ")},
			target:  "a.example:22",
			sibling: "b.example:22",
		},
		{
			name:    "hashed host",
			lines:   []string{knownhosts.Line([]string{knownhosts.HashHostname("a.example")}, oldKey), knownhosts.Line([]string{knownhosts.HashHostname("b.example")}, oldKey)},
			target:  "a.example:22",
			sibling: "b.example:22",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			original := tc.lines[0]
			keys := &hostKeys{lines: append([]string(nil), tc.lines...)}
			if err := keys.rememberReplacing(tc.target, newKey); err != nil {
				t.Fatal(err)
			}
			if tc.unchanged && keys.lines[0] != original {
				t.Fatalf("already-negated record was rewritten: %q", keys.lines[0])
			}
			if err := keys.check(tc.target, newKey); err != nil {
				t.Fatalf("the replacement key is not trusted: %v", err)
			}
			if err := keys.check(tc.target, oldKey); err == nil {
				t.Fatal("the old key is still trusted after a replacement")
			}
			if err := keys.check(tc.sibling, oldKey); err != nil {
				t.Fatalf("the sibling host's key is no longer trusted: %v", err)
			}
			if err := keys.check(tc.sibling, newKey); err == nil {
				t.Fatal("the replacement key is trusted for the sibling host")
			}
		})
	}
}
