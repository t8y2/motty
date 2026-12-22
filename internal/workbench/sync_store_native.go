//go:build !js

package workbench

import (
	"motty/internal/cloudsync"
	"motty/internal/syncrelay"
)

func openSyncStore(config syncrelay.Config) (cloudsync.Store, error) { return config.Open() }
