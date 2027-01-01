//go:build windows && mottywin7

package main

import "testing"

func TestWindows7PortableDoesNotOfferStandardWindowsPackages(t *testing.T) {
	if updater() != nil {
		t.Fatal("the Windows 7 portable build must use the release page for updates")
	}
}
