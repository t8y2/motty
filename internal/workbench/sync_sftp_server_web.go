//go:build js && wasm

package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"syscall/js"
	"time"
)

type webSFTPServerStatus struct {
	Enabled           bool   `json:"enabled"`
	Running           bool   `json:"running"`
	ListenAddr        string `json:"listen_addr,omitempty"`
	DisplayAddr       string `json:"display_addr,omitempty"`
	CopyAddr          string `json:"copy_addr,omitempty"`
	DefaultListenAddr string `json:"default_listen_addr,omitempty"`
	User              string `json:"user,omitempty"`
	Fingerprint       string `json:"fingerprint,omitempty"`
	Err               string `json:"err,omitempty"`
	LastSync          string `json:"last_sync,omitempty"`
	Revision          uint64 `json:"revision"`
}

func webSFTPServerEndpoint(path string) string {
	origin := js.Global().Get("location").Get("origin").String()
	token := js.Global().Get("mottyRelayToken").String()
	if token == "" {
		return origin + path
	}
	return origin + path + "?token=" + url.QueryEscape(token)
}

func fetchWebSFTPServerStatus(ctx context.Context, method, path string) (webSFTPServerStatus, error) {
	var out webSFTPServerStatus
	req, err := http.NewRequestWithContext(ctx, method, webSFTPServerEndpoint(path), nil)
	if err != nil {
		return out, err
	}
	req.Header.Set("js.fetch:redirect", "error")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return out, errors.New("sftp server relay: " + res.Status)
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return out, err
	}
	return out, nil
}

func (state *State) reconcileWebSFTPServer() {
	if state.closed {
		return
	}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	mgr.webPollSeq++
	seq := mgr.webPollSeq
	if mgr.webPollTimer != nil {
		mgr.webPollTimer.Stop()
		mgr.webPollTimer = nil
	}
	mgr.webPolling = true
	mgr.mu.Unlock()

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		status, err := fetchWebSFTPServerStatus(ctx, http.MethodPost, "/sftp-server/reconcile")
		state.aiPost(func(s *State) {
			s.applyWebSFTPServerStatus(seq, status, err)
		})
	}()
}

func (state *State) pollWebSFTPServer(seq uint64) {
	if state.closed {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		status, err := fetchWebSFTPServerStatus(ctx, http.MethodGet, "/sftp-server/status")
		state.aiPost(func(s *State) {
			s.applyWebSFTPServerStatus(seq, status, err)
		})
	}()
}

func (state *State) applyWebSFTPServerStatus(seq uint64, status webSFTPServerStatus, err error) {
	if state.closed {
		return
	}
	mgr := state.sftpServerManager()
	mgr.mu.Lock()
	if seq != mgr.webPollSeq {
		mgr.mu.Unlock()
		return
	}
	mgr.webPolling = false
	needReload := false
	needVaultReload := false
	if err != nil {
		if state.sftpServer.Enabled {
			mgr.err = err.Error()
		}
	} else {
		prevFingerprint := mgr.fingerprint
		mgr.running = status.Running
		mgr.addr = status.ListenAddr
		mgr.displayAddr = status.DisplayAddr
		mgr.copyAddr = status.CopyAddr
		mgr.fingerprint = status.Fingerprint
		mgr.err = status.Err
		if status.Fingerprint != "" && status.Fingerprint != prevFingerprint {
			needVaultReload = true
		}
		if status.DefaultListenAddr != "" {
			mgr.webDefaultListenAddr = status.DefaultListenAddr
		}
		if status.LastSync != "" {
			if when, parseErr := time.Parse(time.RFC3339, status.LastSync); parseErr == nil {
				mgr.lastSync = when
			}
		}
		if !mgr.webRevisionSeen {
			mgr.webRevision = status.Revision
			mgr.webRevisionSeen = true
		} else if status.Revision > mgr.webRevision {
			mgr.webRevision = status.Revision
			needReload = true
		}
	}
	shouldPoll := state.sftpServer.Enabled || mgr.running
	if shouldPoll && mgr.webPollTimer == nil {
		nextSeq := mgr.webPollSeq
		mgr.webPollTimer = time.AfterFunc(3*time.Second, func() {
			mgr.mu.Lock()
			mgr.webPollTimer = nil
			if nextSeq != mgr.webPollSeq {
				mgr.mu.Unlock()
				return
			}
			mgr.webPolling = true
			mgr.mu.Unlock()
			state.aiPost(func(s *State) {
				s.pollWebSFTPServer(nextSeq)
			})
		})
	}
	mgr.mu.Unlock()

	if needReload || needVaultReload {
		if state.secrets.vault != nil {
			_ = state.secrets.vault.Reload()
		}
	}
	if needReload {
		_ = state.reloadSettings()
	}
	mgr.notifyAllWindows()
}
