//go:build !windows

package selfupdate

func authenticodeSubject(string) (string, error) { return "", ErrUnsupported }
