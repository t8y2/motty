//go:build js && wasm

package workbench

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"sort"
	"syscall/js"
	"time"

	"motty/internal/knownhosts"
	"motty/internal/sshconn"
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
	ServerEpoch       string `json:"server_epoch,omitempty"`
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
	firstSync := !mgr.webRevisionSeen
	if err != nil {
		if state.sftpServer.Enabled {
			mgr.err = err.Error()
		}
	} else {
		mgr.running = status.Running
		mgr.addr = status.ListenAddr
		mgr.displayAddr = status.DisplayAddr
		mgr.copyAddr = status.CopyAddr
		mgr.fingerprint = status.Fingerprint
		mgr.err = status.Err
		if status.Fingerprint != "" && status.Fingerprint != mgr.webVaultFingerprint {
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
			mgr.webEpoch = status.ServerEpoch
			mgr.webRevision = status.Revision
			mgr.webRevisionSeen = true
		} else if status.ServerEpoch != mgr.webEpoch || status.Revision != mgr.webRevision {
			// Detect both forward revisions and relay restarts (new ServerEpoch
			// or revision reset). Do not advance markers until reloads succeed.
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

	vaultOK := true
	if needReload || needVaultReload {
		if state.secrets.vault != nil {
			if reloadErr := state.secrets.vault.Reload(); reloadErr != nil {
				vaultOK = false
			}
		}
	}
	reloadOK := vaultOK
	if needReload {
		if lines, khErr := knownhosts.ReloadWeb(); khErr != nil {
			reloadOK = false
		} else if state.options.KnownHostsPath != "" {
			sshconn.SetWebKnownHostLines(state.options.KnownHostsPath, lines)
		}
		if settingsErr := state.reloadSettings(); settingsErr != nil {
			reloadOK = false
		}
	}
	if err == nil {
		mgr.mu.Lock()
		if seq == mgr.webPollSeq {
			if needVaultReload && vaultOK {
				mgr.webVaultFingerprint = status.Fingerprint
			}
			if needReload && reloadOK {
				mgr.webEpoch = status.ServerEpoch
				mgr.webRevision = status.Revision
			}
		}
		mgr.mu.Unlock()
	}
	if (needReload && reloadOK) || firstSync {
		state.syncWebAgentHosts()
	}
	mgr.notifyAllWindows()
}

func (state *State) syncWebAgentHosts() {
	if state.closed {
		return
	}
	mode := state.effectiveAgentHostMode().saved()
	hosts := make([]string, 0, len(state.agentHosts))
	for id, allowed := range state.agentHosts {
		if allowed && id != "" {
			hosts = append(hosts, id)
		}
	}
	sort.Strings(hosts)
	body, err := json.Marshal(struct {
		AgentHostMode string   `json:"agent_host_mode,omitempty"`
		AgentHosts    []string `json:"agent_hosts,omitempty"`
	}{
		AgentHostMode: mode,
		AgentHosts:    hosts,
	})
	if err != nil {
		return
	}
	endpoint := webSFTPServerEndpoint("/mcp/agent-hosts")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("js.fetch:redirect", "error")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return
		}
		_ = res.Body.Close()
	}()
}
