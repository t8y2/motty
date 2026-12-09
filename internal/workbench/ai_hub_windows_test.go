//go:build windows

package workbench

import "testing"

// hubFixture builds its shell through /bin/sh (see ai_hub_test.go, off Windows).
// Tests needing that shell skip here rather than fail the package's build.
func hubFixture(t *testing.T, mode string) (*State, *AIHub, string, string) {
	t.Helper()
	t.Skip("hubFixture needs /bin/sh")
	return nil, nil, "", ""
}
