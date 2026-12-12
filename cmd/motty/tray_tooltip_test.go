package main

import "testing"

func TestStatusTooltip(t *testing.T) {
	const tooltip = "Motty 0.4.59"
	tests := []struct {
		goos     string
		tooltip  string
		expected string
	}{
		{goos: "darwin", tooltip: tooltip, expected: ""},
		{goos: "windows", tooltip: tooltip, expected: tooltip},
		{goos: "linux", tooltip: tooltip, expected: tooltip},
	}
	for _, test := range tests {
		t.Run(test.goos, func(t *testing.T) {
			if got := statusTooltip(test.goos, test.tooltip); got != test.expected {
				t.Fatalf("statusTooltip(%q, %q) = %q, want %q", test.goos, test.tooltip, got, test.expected)
			}
		})
	}
}
