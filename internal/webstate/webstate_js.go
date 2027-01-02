//go:build js && wasm

// Package webstate connects the browser workbench to the relay that owns its
// persisted data. The relay keeps the configuration database, known_hosts, the
// vault files, the remote-desktop pin file and the command history; the page
// loads a snapshot into memory for synchronous reads and commits every
// mutation to the relay synchronously before reporting success.
package webstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"strings"
	"sync"
	"syscall/js"
	"time"

	"motty/internal/ai/store"
	"motty/internal/cmdhistory"
	"motty/internal/configstore"
	"motty/internal/desktop/pins"
	"motty/internal/knownhosts"
	"motty/internal/sessionlog"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// stateDocument is the body of GET /state: every record, tombstones included,
// so deletions reach the page too.
type stateDocument struct {
	Grants  configstore.WebGrants `json:"grants"`
	Records []configstore.Record  `json:"records"`
}

// stateCommitDocument is the answer of POST /state/commit.
type stateCommitDocument struct {
	Written int                  `json:"written"`
	Records []configstore.Record `json:"records"`
}

// Install wires the browser stores to the relay. The workbench calls it before
// it opens its configuration.
func Install() {
	token := js.Global().Get("mottyRelayToken").String()
	configstore.SetWebSync(relaySync{token: token})
	sshconn.SetWebKnownHosts(
		func() ([]string, error) { return loadKnownHosts(token) },
		func(lines []string) error {
			if err := saveKnownHosts(lines, token); err != nil {
				return err
			}
			knownhosts.SetWebLines(lines)
			return nil
		},
	)
	vault.SetWebFilesConditional(
		func(path string) ([]byte, error) { return loadVaultFile(path, token) },
		func(path string, opts vault.WebWriteOptions, data []byte) error {
			return saveVaultFile(path, opts, data, token)
		},
	)
	// These three independent reads run before the first frame, while Go can
	// yield to the browser. Finish seeding every cache before the workbench
	// can read or modify it.
	var seeds sync.WaitGroup
	seeds.Go(func() {
		knownhosts.SetWebFile(
			func() ([]byte, error) { return loadKnownHostsFile(token, true) },
			func(path string, data []byte) error {
				if err := saveKnownHostsData(data, token); err != nil {
					return err
				}
				sshconn.SetWebKnownHostLines(path, splitKnownHosts(data))
				return nil
			},
		)
	})
	seeds.Go(func() {
		pins.SetWebFile(
			func() ([]byte, error) { return loadStoredFile("/rdp-pins", token) },
			func(data []byte) error { return saveStoredFile("/rdp-pins", data, token) },
		)
	})
	history, executions, err := loadHistory(token)
	seeds.Wait()
	if err != nil {
		history, executions = nil, nil
	}
	cmdhistory.SetWebHistory(history, executions, func(op cmdhistory.WebOp, host, command string, at time.Time, id string) error {
		return applyHistory(op, host, command, at, id, token)
	})
	sessionlog.SetWebTransport(func(operation string, request any) ([]byte, error) {
		return callSessionLog(operation, request, token)
	})
	store.SetWebTransport(func(request store.SQLRequest) (store.SQLResult, error) {
		return callAISQL(request, token)
	})
}

// relaySync is the relay behind a browser store: its SQLite database owns the
// records, the stamps and the clock. Every method makes one synchronous request
// and reports the relay's answer.
type relaySync struct{ token string }

type stateMergeDocument struct {
	Records []configstore.Record `json:"records"`
}

type stateMergeReply struct {
	Applied []configstore.Record `json:"applied,omitempty"`
	Refused int                  `json:"refused,omitempty"`
	Records []configstore.Record `json:"records"`
}

type stateObserveDocument struct {
	Stamps []configstore.Stamp `json:"stamps"`
}

type statePruneDocument struct {
	KeepMillis int64 `json:"keep_millis"`
}

type statePruneReply struct {
	Pruned int `json:"pruned"`
}

type stateStampReply struct {
	Stamp configstore.Stamp `json:"stamp"`
}

func (relay relaySync) Load() ([]configstore.Record, configstore.WebGrants, error) {
	return loadRecords(relay.token)
}

func (relay relaySync) Commit(change configstore.ChangeDocument) (int, []configstore.Record, error) {
	return commitRecords("/state/commit", change, relay.token)
}

// A dedicated endpoint makes an older relay reject the restore instead of
// silently applying a normal commit without a recovery copy.
func (relay relaySync) Restore(change configstore.ChangeDocument) (int, []configstore.Record, error) {
	return commitRecords("/state/restore", change, relay.token)
}

func (relay relaySync) Merge(received []configstore.Record) (configstore.MergeResult, []configstore.Record, error) {
	body, err := json.Marshal(stateMergeDocument{Records: received})
	if err != nil {
		return configstore.MergeResult{}, nil, err
	}
	result := fetchSync("POST", endpoint("/state/merge", relay.token), "application/json", body)
	if result.err != nil {
		return configstore.MergeResult{}, nil, fmt.Errorf("merging the configuration: %w", result.err)
	}
	switch result.status {
	case 200:
	case 503:
		return configstore.MergeResult{}, nil, configstore.ErrBusy
	default:
		return configstore.MergeResult{}, nil, fmt.Errorf("merging the configuration: HTTP %d", result.status)
	}
	var reply stateMergeReply
	if err := json.Unmarshal(result.body, &reply); err != nil {
		return configstore.MergeResult{}, nil, fmt.Errorf("merging the configuration: %w", err)
	}
	return configstore.MergeResult{Applied: reply.Applied, Refused: reply.Refused}, reply.Records, nil
}

func (relay relaySync) Observe(stamps []configstore.Stamp) error {
	body, err := json.Marshal(stateObserveDocument{Stamps: stamps})
	if err != nil {
		return err
	}
	result := fetchSync("POST", endpoint("/state/observe", relay.token), "application/json", body)
	if result.err != nil {
		return fmt.Errorf("observing configuration stamps: %w", result.err)
	}
	switch result.status {
	case 200, 204:
		return nil
	case 503:
		return configstore.ErrBusy
	default:
		return fmt.Errorf("observing configuration stamps: HTTP %d", result.status)
	}
}

func (relay relaySync) Prune(keep time.Duration) (int, error) {
	body, err := json.Marshal(statePruneDocument{KeepMillis: keep.Milliseconds()})
	if err != nil {
		return 0, err
	}
	result := fetchSync("POST", endpoint("/state/prune", relay.token), "application/json", body)
	if result.err != nil {
		return 0, fmt.Errorf("pruning deleted configuration records: %w", result.err)
	}
	switch result.status {
	case 200:
	case 503:
		return 0, configstore.ErrBusy
	default:
		return 0, fmt.Errorf("pruning deleted configuration records: HTTP %d", result.status)
	}
	var reply statePruneReply
	if err := json.Unmarshal(result.body, &reply); err != nil {
		return 0, fmt.Errorf("pruning deleted configuration records: %w", err)
	}
	return reply.Pruned, nil
}

func (relay relaySync) NextStamp() (configstore.Stamp, error) {
	result := fetchSync("POST", endpoint("/state/stamp", relay.token), "application/json", nil)
	if result.err != nil {
		return "", fmt.Errorf("issuing a configuration stamp: %w", result.err)
	}
	switch result.status {
	case 200:
	case 503:
		return "", configstore.ErrBusy
	default:
		return "", fmt.Errorf("issuing a configuration stamp: HTTP %d", result.status)
	}
	var reply stateStampReply
	if err := json.Unmarshal(result.body, &reply); err != nil {
		return "", fmt.Errorf("issuing a configuration stamp: %w", err)
	}
	return reply.Stamp, nil
}

func loadRecords(token string) ([]configstore.Record, configstore.WebGrants, error) {
	result := fetchSync("GET", endpoint("/state", token), "application/json", nil)
	if result.err != nil {
		warn(fmt.Sprintf("reading the saved configuration: %v", result.err))
		return nil, configstore.WebGrants{}, result.err
	}
	if result.status != 200 {
		err := fmt.Errorf("state: HTTP %d", result.status)
		warn(err.Error())
		return nil, configstore.WebGrants{}, err
	}
	var document stateDocument
	if err := json.Unmarshal(result.body, &document); err != nil {
		warn(fmt.Sprintf("reading the saved configuration: %v", err))
		return nil, configstore.WebGrants{}, err
	}
	return document.Records, document.Grants, nil
}

func commitRecords(route string, change configstore.ChangeDocument, token string) (int, []configstore.Record, error) {
	body, err := json.Marshal(change)
	if err != nil {
		return 0, nil, err
	}
	result := fetchSync("POST", endpoint(route, token), "application/json", body)
	if result.err != nil {
		return 0, nil, fmt.Errorf("saving the configuration: %w", result.err)
	}
	switch result.status {
	case 200:
	case 409:
		return 0, nil, configstore.ErrConflict
	case 503:
		return 0, nil, configstore.ErrBusy
	default:
		return 0, nil, fmt.Errorf("saving the configuration: HTTP %d", result.status)
	}
	var reply stateCommitDocument
	if err := json.Unmarshal(result.body, &reply); err != nil {
		return 0, nil, fmt.Errorf("saving the configuration: %w", err)
	}
	return reply.Written, reply.Records, nil
}

func loadKnownHosts(token string) ([]string, error) {
	data, err := loadKnownHostsFile(token, false)
	if err != nil {
		return nil, err
	}
	return splitKnownHosts(data), nil
}

func loadKnownHostsFile(token string, async bool) ([]byte, error) {
	result := fetch("GET", endpoint("/known-hosts", token), "text/plain", nil, async)
	if result.err != nil {
		warn(fmt.Sprintf("reading known hosts: %v", result.err))
		return nil, result.err
	}
	if result.status != 200 {
		err := fmt.Errorf("known hosts: HTTP %d", result.status)
		warn(err.Error())
		return nil, err
	}
	return result.body, nil
}

func saveKnownHosts(lines []string, token string) error {
	body := strings.Join(lines, "\n")
	if body != "" {
		body += "\n"
	}
	return saveKnownHostsData([]byte(body), token)
}

func saveKnownHostsData(data []byte, token string) error {
	result := fetchSync("PUT", endpoint("/known-hosts", token), "text/plain", data)
	if result.err != nil {
		return fmt.Errorf("saving known hosts: %w", result.err)
	}
	if result.status != 200 && result.status != 204 {
		return fmt.Errorf("saving known hosts: HTTP %d", result.status)
	}
	return nil
}

func splitKnownHosts(data []byte) []string {
	text := strings.TrimSpace(string(data))
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

// loadStoredFile reads one small file the relay keeps for the page: a missing
// file is empty, not an error.
func loadStoredFile(address, token string) ([]byte, error) {
	result := fetch("GET", endpoint(address, token), "application/octet-stream", nil, true)
	if result.err != nil {
		warn(fmt.Sprintf("reading %s: %v", address, result.err))
		return nil, result.err
	}
	if result.status == 404 {
		return nil, nil
	}
	if result.status != 200 {
		err := fmt.Errorf("%s: HTTP %d", address, result.status)
		warn(err.Error())
		return nil, err
	}
	return result.body, nil
}

func saveStoredFile(address string, data []byte, token string) error {
	result := fetchSync("PUT", endpoint(address, token), "application/octet-stream", data)
	if result.err != nil {
		return fmt.Errorf("saving %s: %w", address, result.err)
	}
	if result.status != 200 && result.status != 204 {
		return fmt.Errorf("saving %s: HTTP %d", address, result.status)
	}
	return nil
}

// vaultEndpoint names the relay path that keeps one of the vault's files. The
// vault knows only its local filenames; the page maps them to the relay.
func vaultEndpoint(filePath string) string {
	switch path.Base(filePath) {
	case "vault.json":
		return "/vault"
	case "vault.key":
		return "/vault-key"
	}
	return ""
}

func loadVaultFile(filePath, token string) ([]byte, error) {
	address := vaultEndpoint(filePath)
	if address == "" {
		return nil, nil
	}
	result := fetchSync("GET", endpoint(address, token), "application/octet-stream", nil)
	if result.err != nil {
		warn(fmt.Sprintf("reading the saved passwords: %v", result.err))
		return nil, result.err
	}
	if result.status != 200 {
		return nil, fmt.Errorf("vault: HTTP %d", result.status)
	}
	if len(result.body) == 0 {
		return nil, nil
	}
	return result.body, nil
}

func saveVaultFile(filePath string, opts vault.WebWriteOptions, data []byte, token string) error {
	address := vaultEndpoint(filePath)
	if address == "" {
		return nil
	}
	var headers map[string]string
	setHeader := func(name, value string) {
		if headers == nil {
			headers = make(map[string]string)
		}
		headers[name] = value
	}
	if opts.Conditional {
		if opts.ExpectedDigest == "" {
			setHeader("If-None-Match", "*")
		} else {
			setHeader("If-Match", `"`+opts.ExpectedDigest+`"`)
		}
	}
	if opts.ExpectedKeyDigest != "" {
		setHeader("X-Motty-Key-Match", `"`+opts.ExpectedKeyDigest+`"`)
	}
	if opts.ClearKey {
		setHeader("X-Motty-Clear-Key", "1")
	}
	if data == nil {
		result := fetchSyncWithHeaders("DELETE", endpoint(address, token), "application/octet-stream", headers, nil)
		if result.err != nil {
			return fmt.Errorf("forgetting a saved password: %w", result.err)
		}
		if result.status == 412 {
			return vault.ErrConflict
		}
		if result.status != 200 && result.status != 204 {
			return fmt.Errorf("forgetting a saved password: HTTP %d", result.status)
		}
		return nil
	}
	result := fetchSyncWithHeaders("PUT", endpoint(address, token), "application/octet-stream", headers, data)
	if result.err != nil {
		return fmt.Errorf("saving the passwords: %w", result.err)
	}
	if result.status == 412 {
		return vault.ErrConflict
	}
	if result.status != 200 && result.status != 204 {
		return fmt.Errorf("saving the passwords: HTTP %d", result.status)
	}
	return nil
}

// historyDocument is the relay's snapshot of the command history: every host's
// commands, newest first.
type historyDocument struct {
	Hosts      map[string][]cmdhistory.Entry     `json:"hosts"`
	Executions map[string][]cmdhistory.Execution `json:"executions,omitempty"`
}

type historyRecord struct {
	ID      string    `json:"id,omitempty"`
	Host    string    `json:"host"`
	Command string    `json:"command"`
	Used    time.Time `json:"used"`
}

type historyBatch struct {
	Records []historyRecord `json:"records"`
}

func loadHistory(token string) (map[string][]cmdhistory.Entry, map[string][]cmdhistory.Execution, error) {
	result := fetch("GET", endpoint("/history", token), "application/json", nil, true)
	if result.err != nil {
		warn(fmt.Sprintf("reading the command history: %v", result.err))
		return nil, nil, result.err
	}
	if result.status != 200 {
		err := fmt.Errorf("history: HTTP %d", result.status)
		warn(err.Error())
		return nil, nil, err
	}
	var document historyDocument
	if err := json.Unmarshal(result.body, &document); err != nil {
		warn(fmt.Sprintf("reading the command history: %v", err))
		return nil, nil, err
	}
	return document.Hosts, document.Executions, nil
}

// applyHistory sends one mutation to the relay synchronously and reports
// whether it is durable before the store changes its cache.
func applyHistory(op cmdhistory.WebOp, host, command string, used time.Time, id string, token string) error {
	var result fetchResult
	switch op {
	case cmdhistory.WebRecord, cmdhistory.WebRecordExecution:
		body, err := json.Marshal(historyBatch{Records: []historyRecord{{ID: id, Host: host, Command: command, Used: used}}})
		if err != nil {
			return err
		}
		result = fetchSync("POST", endpoint("/history", token), "application/json", body)
	case cmdhistory.WebRemove:
		params := url.Values{}
		if host != "" {
			params.Set("host", host)
		}
		if command != "" {
			params.Set("command", command)
		}
		result = fetchSync("DELETE", historyAddress(token, params), "application/json", nil)
	case cmdhistory.WebForget:
		params := url.Values{}
		params.Set("host", host)
		result = fetchSync("DELETE", historyAddress(token, params), "application/json", nil)
	case cmdhistory.WebClear:
		result = fetchSync("DELETE", endpoint("/history", token), "application/json", nil)
	default:
		return errors.New("history: unknown operation")
	}
	if result.err != nil {
		return fmt.Errorf("saving the command history: %w", result.err)
	}
	if result.status != 200 && result.status != 204 {
		return fmt.Errorf("saving the command history: HTTP %d", result.status)
	}
	return nil
}

// historyAddress is the relay's history endpoint with the token and the
// deletion's parameters.
func historyAddress(token string, params url.Values) string {
	address := endpoint("/history", token)
	if len(params) == 0 {
		return address
	}
	if strings.Contains(address, "?") {
		address += "&"
	} else {
		address += "?"
	}
	return address + params.Encode()
}

// endpoint names a relay path on the page's own origin, carrying the token the
// page was opened with.
func endpoint(path, token string) string {
	origin := js.Global().Get("location").Get("origin").String()
	if origin == "null" {
		origin = ""
	}
	address := origin + path
	if token != "" {
		address += "?token=" + url.QueryEscape(token)
	}
	return address
}

// callSessionLog forwards one browser session-log call to the relay and maps
// its answer back to the store's errors.
func callSessionLog(operation string, request any, token string) ([]byte, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	result := fetchSync("POST", endpoint("/sessionlog/"+operation, token), "application/json", body)
	if result.err != nil {
		return nil, fmt.Errorf("sessionlog: %w", result.err)
	}
	switch result.status {
	case 200:
		return result.body, nil
	case 204:
		return nil, nil
	case 400:
		return nil, sessionlog.ErrInvalidRecord
	case 404:
		return nil, sessionlog.ErrNotFound
	case 503:
		return nil, sessionlog.ErrUnavailable
	default:
		return nil, fmt.Errorf("sessionlog: HTTP %d", result.status)
	}
}

func warn(message string) {
	js.Global().Get("console").Call("warn", "motty: "+message)
}

// callAISQL runs one statement of the browser's assistant store on the relay.
// The store's API is synchronous, the way a local database is, so this uses a
// synchronous request: the call blocks for one round trip (a local query's
// cost) and the assistant's code can keep reading its store on any goroutine.
func callAISQL(request store.SQLRequest, token string) (store.SQLResult, error) {
	body, err := json.Marshal(request)
	if err != nil {
		return store.SQLResult{}, err
	}
	result := fetchSync("POST", endpoint("/ai/sql", token), "application/json", body)
	if result.err != nil {
		return store.SQLResult{}, fmt.Errorf("ai store: %w", result.err)
	}
	if result.status != 200 {
		return store.SQLResult{}, fmt.Errorf("ai store: HTTP %d", result.status)
	}
	var reply store.SQLResult
	if err := json.Unmarshal(result.body, &reply); err != nil {
		return store.SQLResult{}, fmt.Errorf("ai store: %w", err)
	}
	return reply, nil
}

// fetchSync performs one request with a synchronous XMLHttpRequest, the only
// browser primitive a synchronous API can use without needing the event loop.
// It returns status 0 when the request never reached the relay.
func fetchSync(method, address, contentType string, body []byte) fetchResult {
	return fetchWithHeaders(method, address, contentType, nil, body, false)
}

func fetchSyncWithHeaders(method, address, contentType string, headers map[string]string, body []byte) fetchResult {
	return fetchWithHeaders(method, address, contentType, headers, body, false)
}

// Only startup reads may wait for loadend. A store called from a browser
// event handler must return before the browser can dispatch another event.
func fetch(method, address, contentType string, body []byte, async bool) fetchResult {
	return fetchWithHeaders(method, address, contentType, nil, body, async)
}

func fetchWithHeaders(method, address, contentType string, headers map[string]string, body []byte, async bool) (result fetchResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = fetchResult{err: fmt.Errorf("request failed: %v", recovered)}
		}
	}()
	xhr := js.Global().Get("XMLHttpRequest").New()
	xhr.Call("open", method, address, async)
	if contentType != "" {
		xhr.Call("setRequestHeader", "Content-Type", contentType)
	}
	for name, value := range headers {
		xhr.Call("setRequestHeader", name, value)
	}
	if async {
		done := make(chan struct{})
		onEnd := js.FuncOf(func(js.Value, []js.Value) any {
			close(done)
			return nil
		})
		defer onEnd.Release()
		xhr.Set("onloadend", onEnd)
		xhr.Call("send", string(body))
		<-done
	} else {
		xhr.Call("send", string(body))
	}
	status := xhr.Get("status").Int()
	if status == 0 {
		return fetchResult{err: errors.New("request failed")}
	}
	return fetchResult{status: status, body: []byte(xhr.Get("responseText").String())}
}

type fetchResult struct {
	status int
	body   []byte
	err    error
}
