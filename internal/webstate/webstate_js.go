//go:build js && wasm

// Package webstate persists the browser workbench's configuration and known
// hosts on the relay that serves the page. The page keeps its store in memory
// (a browser has no SQLite driver); this package seeds that store when the
// page opens and sends its records back after a change.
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

// stateDocument is the body of GET and PUT /state: every record, tombstones
// included, so a deletion reaches the relay too.
type stateDocument struct {
	Records []configstore.Record `json:"records"`
}

// Install wires the browser store's seed and change hooks to the relay. The
// workbench calls it before it opens its configuration.
func Install() {
	token := js.Global().Get("mottyRelayToken").String()
	configstore.SetWebSync(
		func() ([]configstore.Record, error) { return loadRecords(token) },
		func(store *configstore.Store) { queueConfig(store) },
	)
	sshconn.SetWebKnownHosts(
		func() ([]string, error) { return loadKnownHosts(token) },
		func(lines []string) {
			queueKnownHosts(lines)
			knownhosts.SetWebLines(lines)
		},
	)
	// The known-hosts management page reads and rewrites the same document; a
	// rewrite reaches the relay and the connections' in-memory records.
	knownhosts.SetWebFile(
		func() ([]byte, error) { return loadKnownHostsFile(token) },
		func(path string, data []byte) error {
			lines := splitKnownHosts(data)
			queueKnownHosts(lines)
			sshconn.SetWebKnownHostLines(path, lines)
			return nil
		},
	)
	vault.SetWebFiles(
		func(path string) ([]byte, error) { return loadVaultFile(path, token) },
		func(path string, data []byte) { queueVaultFile(path, data) },
	)
	pins.SetWebFile(
		func() ([]byte, error) { return loadStoredFile("/rdp-pins", token) },
		queuePins,
	)
	history, err := loadHistory(token)
	if err != nil {
		history = nil
	}
	cmdhistory.SetWebHistory(history, queueHistoryRecord, queueHistoryRemove, queueHistoryForget, queueHistoryClear)
	sessionlog.SetWebTransport(func(operation string, request any) ([]byte, error) {
		return callSessionLog(operation, request, token)
	})
	store.SetWebTransport(func(request store.SQLRequest) (store.SQLResult, error) {
		return callAISQL(request, token)
	})
	go configPusher(token)
	go knownHostsPusher(token)
	go vaultPusher(token)
	go pinsPusher(token)
	go historyPusher(token)
}

func loadRecords(token string) ([]configstore.Record, error) {
	result := fetchSync("GET", endpoint("/state", token), "application/json", nil)
	if result.err != nil {
		warn(fmt.Sprintf("reading the saved configuration: %v", result.err))
		return nil, result.err
	}
	if result.status != 200 {
		err := fmt.Errorf("state: HTTP %d", result.status)
		warn(err.Error())
		return nil, err
	}
	var document stateDocument
	if err := json.Unmarshal(result.body, &document); err != nil {
		warn(fmt.Sprintf("reading the saved configuration: %v", err))
		return nil, err
	}
	return document.Records, nil
}

func loadKnownHosts(token string) ([]string, error) {
	data, err := loadKnownHostsFile(token)
	if err != nil {
		return nil, err
	}
	return splitKnownHosts(data), nil
}

func loadKnownHostsFile(token string) ([]byte, error) {
	result := fetchSync("GET", endpoint("/known-hosts", token), "text/plain", nil)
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
	result := fetchSync("GET", endpoint(address, token), "application/octet-stream", nil)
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

// pinsWake coalesces the trusted remote-desktop identities into one upload.
var pinsWake = make(chan struct{}, 1)

var (
	pinsMu    sync.Mutex
	pinsData  []byte
	pinsDirty bool
)

func queuePins(data []byte) error {
	pinsMu.Lock()
	pinsData = append([]byte(nil), data...)
	pinsDirty = true
	pinsMu.Unlock()
	select {
	case pinsWake <- struct{}{}:
	default:
	}
	return nil
}

func pinsPusher(token string) {
	for range pinsWake {
		time.Sleep(250 * time.Millisecond)
		select {
		case <-pinsWake:
		default:
		}
		pinsMu.Lock()
		if !pinsDirty {
			pinsMu.Unlock()
			continue
		}
		data := pinsData
		pinsDirty = false
		pinsMu.Unlock()
		result := fetch("PUT", endpoint("/rdp-pins", token), "application/octet-stream", data)
		if result.err != nil {
			warn(fmt.Sprintf("saving the trusted server identities: %v", result.err))
			continue
		}
		if result.status != 200 && result.status != 204 {
			warn(fmt.Sprintf("saving the trusted server identities: HTTP %d", result.status))
		}
	}
}

// configWake coalesces the store's changes into one upload. The store commits
// from the window's thread, so the hook only signals.
var configWake = make(chan struct{}, 1)

var (
	configMu    sync.Mutex
	configStore *configstore.Store
)

func queueConfig(store *configstore.Store) {
	configMu.Lock()
	configStore = store
	configMu.Unlock()
	select {
	case configWake <- struct{}{}:
	default:
	}
}

func configPusher(token string) {
	for range configWake {
		// Let a burst of edits (dragging a window, typing in a form) become one
		// write instead of one write per commit.
		time.Sleep(250 * time.Millisecond)
		select {
		case <-configWake:
		default:
		}
		configMu.Lock()
		store := configStore
		configMu.Unlock()
		if store == nil {
			continue
		}
		records, err := store.Records()
		if err != nil {
			warn(fmt.Sprintf("saving the configuration: %v", err))
			continue
		}
		body, err := json.Marshal(stateDocument{Records: records})
		if err != nil {
			continue
		}
		result := fetch("PUT", endpoint("/state", token), "application/json", body)
		if result.err != nil {
			warn(fmt.Sprintf("saving the configuration: %v", result.err))
			continue
		}
		if result.status != 200 && result.status != 204 {
			warn(fmt.Sprintf("saving the configuration: HTTP %d", result.status))
		}
	}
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

// vaultPending coalesces the vault's writes. The vault writes under its own
// lock, so the hook copies and signals instead of uploading in place.
var vaultWake = make(chan struct{}, 1)

var (
	vaultMu      sync.Mutex
	vaultWrites  = map[string][]byte{}
	vaultDeletes = map[string]bool{}
)

func queueVaultFile(filePath string, data []byte) {
	address := vaultEndpoint(filePath)
	if address == "" {
		return
	}
	vaultMu.Lock()
	if data == nil {
		delete(vaultWrites, address)
		vaultDeletes[address] = true
	} else {
		delete(vaultDeletes, address)
		vaultWrites[address] = append([]byte(nil), data...)
	}
	vaultMu.Unlock()
	select {
	case vaultWake <- struct{}{}:
	default:
	}
}

func vaultPusher(token string) {
	for range vaultWake {
		time.Sleep(250 * time.Millisecond)
		select {
		case <-vaultWake:
		default:
		}
		vaultMu.Lock()
		writes := vaultWrites
		deletes := vaultDeletes
		vaultWrites = map[string][]byte{}
		vaultDeletes = map[string]bool{}
		vaultMu.Unlock()
		for address := range deletes {
			result := fetch("DELETE", endpoint(address, token), "application/octet-stream", nil)
			if result.err != nil {
				warn(fmt.Sprintf("forgetting a saved password: %v", result.err))
			}
		}
		for address, data := range writes {
			result := fetch("PUT", endpoint(address, token), "application/octet-stream", data)
			if result.err != nil {
				warn(fmt.Sprintf("saving the passwords: %v", result.err))
				continue
			}
			if result.status != 200 && result.status != 204 {
				warn(fmt.Sprintf("saving the passwords: HTTP %d", result.status))
			}
		}
	}
}

// historyDocument is the relay's snapshot of the command history: every host's
// commands, newest first.
type historyDocument struct {
	Hosts map[string][]cmdhistory.Entry `json:"hosts"`
}

type historyRecord struct {
	Host    string    `json:"host"`
	Command string    `json:"command"`
	Used    time.Time `json:"used"`
}

type historyBatch struct {
	Records []historyRecord `json:"records"`
}

func loadHistory(token string) (map[string][]cmdhistory.Entry, error) {
	result := fetchSync("GET", endpoint("/history", token), "application/json", nil)
	if result.err != nil {
		warn(fmt.Sprintf("reading the command history: %v", result.err))
		return nil, result.err
	}
	if result.status != 200 {
		err := fmt.Errorf("history: HTTP %d", result.status)
		warn(err.Error())
		return nil, err
	}
	var document historyDocument
	if err := json.Unmarshal(result.body, &document); err != nil {
		warn(fmt.Sprintf("reading the command history: %v", err))
		return nil, err
	}
	return document.Hosts, nil
}

const (
	historyRecordOp = iota
	historyRemoveOp
	historyForgetOp
	historyClearOp
)

type historyOp struct {
	kind    int
	host    string
	command string
	used    time.Time
}

var (
	historyOpsMu sync.Mutex
	historyOps   []historyOp
	historyWake  = make(chan struct{}, 1)
)

func queueHistory(op historyOp) {
	historyOpsMu.Lock()
	historyOps = append(historyOps, op)
	historyOpsMu.Unlock()
	select {
	case historyWake <- struct{}{}:
	default:
	}
}

func queueHistoryRecord(host, command string, used time.Time) {
	queueHistory(historyOp{kind: historyRecordOp, host: host, command: command, used: used})
}

func queueHistoryRemove(host, command string) {
	queueHistory(historyOp{kind: historyRemoveOp, host: host, command: command})
}

func queueHistoryForget(host string) {
	queueHistory(historyOp{kind: historyForgetOp, host: host})
}

func queueHistoryClear() {
	queueHistory(historyOp{kind: historyClearOp})
}

// historyPusher sends the typed commands to the relay in order: consecutive
// records become one batch, and a removal waits for the records before it.
func historyPusher(token string) {
	for range historyWake {
		time.Sleep(200 * time.Millisecond)
		select {
		case <-historyWake:
		default:
		}
		historyOpsMu.Lock()
		ops := historyOps
		historyOps = nil
		historyOpsMu.Unlock()
		var batch []historyRecord
		flush := func() {
			if len(batch) == 0 {
				return
			}
			body, err := json.Marshal(historyBatch{Records: batch})
			batch = nil
			if err != nil {
				return
			}
			result := fetch("POST", endpoint("/history", token), "application/json", body)
			if result.err != nil {
				warn(fmt.Sprintf("saving the command history: %v", result.err))
				return
			}
			if result.status != 200 && result.status != 204 {
				warn(fmt.Sprintf("saving the command history: HTTP %d", result.status))
			}
		}
		for _, op := range ops {
			if op.kind == historyRecordOp {
				batch = append(batch, historyRecord{Host: op.host, Command: op.command, Used: op.used})
				continue
			}
			flush()
			params := url.Values{}
			if op.host != "" {
				params.Set("host", op.host)
			}
			if op.command != "" {
				params.Set("command", op.command)
			}
			result := fetch("DELETE", historyAddress(token, params), "application/json", nil)
			if result.err != nil {
				warn(fmt.Sprintf("forgetting a command: %v", result.err))
				continue
			}
			if result.status != 200 && result.status != 204 {
				warn(fmt.Sprintf("forgetting a command: HTTP %d", result.status))
			}
		}
		flush()
	}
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

// knownHostsWake coalesces trust decisions (a host, then a jump host, then the
// target) into one upload of the whole file.
var knownHostsWake = make(chan struct{}, 1)

var (
	knownHostsMu    sync.Mutex
	knownHostsLines []string
)

func queueKnownHosts(lines []string) {
	knownHostsMu.Lock()
	knownHostsLines = lines
	knownHostsMu.Unlock()
	select {
	case knownHostsWake <- struct{}{}:
	default:
	}
}

func knownHostsPusher(token string) {
	for range knownHostsWake {
		time.Sleep(250 * time.Millisecond)
		select {
		case <-knownHostsWake:
		default:
		}
		knownHostsMu.Lock()
		lines := knownHostsLines
		knownHostsMu.Unlock()
		body := strings.Join(lines, "\n")
		if body != "" {
			body += "\n"
		}
		result := fetch("PUT", endpoint("/known-hosts", token), "text/plain", []byte(body))
		if result.err != nil {
			warn(fmt.Sprintf("saving known hosts: %v", result.err))
			continue
		}
		if result.status != 200 && result.status != 204 {
			warn(fmt.Sprintf("saving known hosts: HTTP %d", result.status))
		}
	}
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
func fetchSync(method, address, contentType string, body []byte) (result fetchResult) {
	defer func() {
		if recovered := recover(); recovered != nil {
			result = fetchResult{err: fmt.Errorf("request failed: %v", recovered)}
		}
	}()
	xhr := js.Global().Get("XMLHttpRequest").New()
	xhr.Call("open", method, address, false)
	if contentType != "" {
		xhr.Call("setRequestHeader", "Content-Type", contentType)
	}
	xhr.Call("send", string(body))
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

// fetch performs one request and waits for it. It blocks its caller, not the
// page: the promise settles on the browser's event loop while the caller waits.
func fetch(method, address, contentType string, body []byte) fetchResult {
	results := make(chan fetchResult, 1)
	options := js.Global().Get("Object").New()
	options.Set("method", method)
	if body != nil {
		headers := js.Global().Get("Object").New()
		headers.Set("Content-Type", contentType)
		options.Set("headers", headers)
		options.Set("body", string(body))
	}
	var onResponse, onError js.Func
	onError = js.FuncOf(func(_ js.Value, args []js.Value) any {
		message := "fetch failed"
		if len(args) > 0 && args[0].Type() == js.TypeObject {
			message = args[0].Get("message").String()
		}
		onResponse.Release()
		onError.Release()
		results <- fetchResult{err: errors.New(message)}
		return nil
	})
	onResponse = js.FuncOf(func(_ js.Value, args []js.Value) any {
		response := args[0]
		status := response.Get("status").Int()
		var onBody js.Func
		onBody = js.FuncOf(func(_ js.Value, values []js.Value) any {
			onBody.Release()
			onResponse.Release()
			onError.Release()
			text := ""
			if len(values) > 0 {
				text = values[0].String()
			}
			results <- fetchResult{status: status, body: []byte(text)}
			return nil
		})
		response.Call("text").Call("then", onBody)
		return nil
	})
	js.Global().Call("fetch", address, options).Call("then", onResponse).Call("catch", onError)
	select {
	case result := <-results:
		return result
	case <-time.After(10 * time.Second):
		// The promise may still settle; leave its callbacks allocated rather than
		// releasing them under a pending promise.
		return fetchResult{err: errors.New("fetch timed out")}
	}
}
