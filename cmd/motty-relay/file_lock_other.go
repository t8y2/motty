//go:build !unix && !windows

package main

func lockStoredFile(string) (func(), error) {
	return func() {}, nil
}
