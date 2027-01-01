//go:build !unix && !js

package sftpsync

// syncDir is a no-op on non-Unix platforms (such as Windows) where opening a
// directory for fsync is not supported.
func syncDir(string) error {
	return nil
}
