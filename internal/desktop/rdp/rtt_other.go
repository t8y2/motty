//go:build !windows && !linux && !darwin

package rdp

import "time"

func socketRTT(uintptr) time.Duration { return 0 }
