package workbench

import (
	"motty/internal/cloudsync"
	"motty/internal/syncrelay"
	"net/url"
	"syscall/js"
)

func openSyncStore(config syncrelay.Config) (cloudsync.Store, error) {
	if _, err := config.Open(); err != nil {
		return nil, err
	}
	origin := js.Global().Get("location").Get("origin").String()
	token := js.Global().Get("mottyRelayToken").String()
	return &syncrelay.Client{Config: config, URL: origin + "/sync?token=" + url.QueryEscape(token)}, nil
}
