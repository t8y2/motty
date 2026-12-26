//go:build !unix && !windows

package netscan

import "strings"

func isConnectionRefused(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "connection refused")
}
