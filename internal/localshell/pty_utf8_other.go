//go:build !windows && !darwin && !linux

package localshell

import "os"

func enablePTYUTF8(*os.File) {}

func ptyHasIUTF8(*os.File) (bool, error) { return true, nil }
