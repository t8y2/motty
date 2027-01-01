// Command motty-relay serves the browser workbench, its persistent data and
// the SSH sessions it opens on the server.
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"

	"motty/internal/ai/store"
	"motty/internal/appconfig"
	"motty/internal/cmdhistory"
	"motty/internal/configstore"
	"motty/internal/sessionlog"
	"motty/internal/websession"
	"motty/internal/workbench"
)

func (a *auth) upgrader() *websocket.Upgrader {
	return &websocket.Upgrader{
		ReadBufferSize:  32 * 1024,
		WriteBufferSize: 32 * 1024,
		CheckOrigin:     a.sameOrigin,
	}
}

// envOr returns the value of name, or of the longer name used before it was
// shortened, so an existing container's environment keeps working.
func envOr(name, legacy string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return os.Getenv(legacy)
}

func main() {
	listen := flag.String("listen", "127.0.0.1:8090", "address to serve on")
	static := flag.String("static", "build/web", "directory holding the WebAssembly build")
	token := flag.String("token", "", "shared secret required in the token query (required unless MOTTY_PASSWORD is set)")
	allow := flag.String("allow", "", "comma-separated host:port allowlist; empty allows any target")
	shell := flag.Bool("shell", true, "serve a shell on this machine at /shell")
	data := flag.String("data", "build/web-data", "directory holding the browser build's state (configuration, known hosts)")
	flag.Parse()

	tokenValue := *token
	if tokenValue == "" {
		// A container passes its token through the environment; the flag stays
		// for a local run.
		tokenValue = envOr("MOTTY_TOKEN", "MOTTY_RELAY_TOKEN")
	}
	password := envOr("MOTTY_PASSWORD", "MOTTY_RELAY_PASSWORD")
	login, err := newAuth(*listen, password, tokenValue)
	if err != nil {
		log.Fatal(err)
	}
	upgrader := login.upgrader()

	if err := os.MkdirAll(*data, 0o700); err != nil {
		log.Fatalf("data: %v", err)
	}
	statePath := filepath.Join(*data, "config.db")
	knownHosts := filepath.Join(*data, "known_hosts")
	state, err := configstore.Open(statePath, appconfig.ConfigFormat)
	if err != nil {
		log.Fatalf("state: %v", err)
	}
	history, historyErr := cmdhistory.Open(filepath.Join(*data, "history.db"))
	if historyErr != nil {
		// A history that cannot be opened costs completion, not the session.
		log.Printf("history: %v (command history is off)", historyErr)
		history = nil
	}
	sessions, sessionErr := sessionlog.Open(filepath.Join(*data, "session-logs.db"))
	if sessionErr != nil {
		// The page shows the journal unavailable and connections keep working.
		log.Printf("session log: %v (the page will show it unavailable)", sessionErr)
		sessions = nil
	}
	registerSessionLog(sessions, tokenValue)

	// The assistant's database runs here; the page's store package sends its
	// statements (see internal/ai/store/driver_web.go). A broken file costs the
	// assistant, not SSH.
	var aiSQL *aiSQLService
	var agents http.Handler
	if aiStore, aiErr := store.Open(filepath.Join(*data, "ai.db")); aiErr != nil {
		log.Printf("ai store: %v (the assistant will report it unavailable)", aiErr)
	} else {
		aiSQL = newAISQLService(aiStore.Executor())
		approvals := &webApprovals{auth: login, token: tokenValue}
		http.Handle("/mcp/approvals", approvals)
		agents = workbench.NewWebMCP(*data, aiStore, approvals.ask)
	}
	http.HandleFunc("/sync", syncHandler(tokenValue))
	aiHTTP := newAIHTTPProxy()
	aiRun := &aiRunServer{Upgrader: upgrader}

	sessionService := &websession.Service{
		Upgrader:       upgrader,
		KnownHostsPath: knownHosts,
	}
	if *allow != "" {
		sessionService.AllowDial = func(_, address string) bool { return allowed(address, *allow) }
	}
	registerVault(http.DefaultServeMux, sessionService, *data, tokenValue)

	http.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		if !login.enabled() {
			http.Redirect(w, r, "/full.html", http.StatusSeeOther)
			return
		}
		if r.Method == http.MethodPost {
			login.login(w, r)
			return
		}
		login.loginPage(w, r)
	})
	http.HandleFunc("/login/logo.png", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, filepath.Join(*static, "lockup-dark.png"))
	})
	http.HandleFunc("/login/captcha", login.captchaImage)
	http.HandleFunc("/logout", login.logout)
	http.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})

	desktopService := &desktopService{Upgrader: upgrader, Tunnels: sessionService}
	http.HandleFunc("/desktop", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		desktopService.ServeHTTP(w, r)
	})

	http.HandleFunc("/session", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		sessionService.ServeHTTP(w, r)
	})

	http.HandleFunc("/shell", func(w http.ResponseWriter, r *http.Request) {
		if !*shell {
			http.Error(w, "shell disabled", http.StatusNotFound)
			return
		}
		if !authorize(w, r, tokenValue) {
			return
		}
		cols := atoiDefault(r.URL.Query().Get("cols"), 80)
		rows := atoiDefault(r.URL.Query().Get("rows"), 24)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		log.Printf("shell for %s", r.RemoteAddr)
		serveShell(conn, cols, rows)
	})

	http.HandleFunc("/forward", forwardHandler(upgrader, tokenValue))

	registerState(http.DefaultServeMux, state, tokenValue)

	http.HandleFunc("/known-hosts", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			data, err := os.ReadFile(knownHosts)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("known hosts: read: %v", err)
				http.Error(w, "cannot read known hosts", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			_, _ = w.Write(data)
		case http.MethodPut, http.MethodPost:
			body := http.MaxBytesReader(w, r.Body, 4<<20)
			data, err := io.ReadAll(body)
			if err != nil {
				http.Error(w, "bad known hosts", http.StatusBadRequest)
				return
			}
			if err := writeFileAtomic(knownHosts, data); err != nil {
				log.Printf("known hosts: write: %v", err)
				http.Error(w, "cannot save known hosts", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	http.HandleFunc("/rdp-pins", serveStoredFile(filepath.Join(*data, "rdp_certificates"), 1<<20, tokenValue, nil))

	http.HandleFunc("/ai/sql", func(w http.ResponseWriter, r *http.Request) {
		if aiSQL == nil {
			http.Error(w, "ai store unavailable", http.StatusServiceUnavailable)
			return
		}
		aiSQL.serveOne(w, r, tokenValue)
	})
	// The provider requests themselves: a browser page cannot reach them
	// directly, so the relay performs them and streams the answer back.
	http.HandleFunc("/ai/http", func(w http.ResponseWriter, r *http.Request) {
		aiHTTP.serveOne(w, r, tokenValue)
	})
	// The assistant's agent loop and provider requests run here; tool calls
	// and approvals are answered by the browser page over this socket.
	http.HandleFunc("/ai/run", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		aiRun.ServeHTTP(w, r)
	})

	http.HandleFunc("/history", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		if history == nil {
			http.Error(w, "command history is off", http.StatusServiceUnavailable)
			return
		}
		switch r.Method {
		case http.MethodGet:
			all, err := history.All()
			if err != nil {
				log.Printf("history: read: %v", err)
				http.Error(w, "cannot read the command history", http.StatusInternalServerError)
				return
			}
			executions, err := history.AllExecutions()
			if err != nil {
				log.Printf("history: read: %v", err)
				http.Error(w, "cannot read the command history", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(historyDocument{Hosts: all, Executions: executions})
		case http.MethodPost:
			body := http.MaxBytesReader(w, r.Body, 8<<20)
			var document historyBatchDocument
			if err := json.NewDecoder(body).Decode(&document); err != nil {
				http.Error(w, "bad command history", http.StatusBadRequest)
				return
			}
			for _, record := range document.Records {
				if record.Host == "" || record.Command == "" || record.Used.IsZero() {
					http.Error(w, "bad command history", http.StatusBadRequest)
					return
				}
				var err error
				if record.ID != "" {
					err = history.RecordExecution(cmdhistory.Execution{ID: record.ID, Host: record.Host, Command: record.Command, At: record.Used})
				} else {
					err = history.Record(record.Host, record.Command, record.Used)
				}
				if err != nil {
					log.Printf("history: record: %v", err)
					http.Error(w, "cannot save the command history", http.StatusInternalServerError)
					return
				}
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			host := r.URL.Query().Get("host")
			command := r.URL.Query().Get("command")
			var err error
			switch {
			case command != "":
				err = history.Delete(host, command)
			case host != "":
				err = history.ForgetHost(host)
			default:
				err = history.Clear()
			}
			if err != nil {
				log.Printf("history: forget: %v", err)
				http.Error(w, "cannot forget the command history", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, POST, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	})

	http.Handle("/", staticHandler(*static))
	log.Printf("listening on %s, serving %s", *listen, *static)
	if login.enabled() {
		log.Printf("browser login is on")
	}
	log.Fatal(http.ListenAndServe(*listen, login.routes(http.DefaultServeMux, agents)))
}

func forwardHandler(upgrader *websocket.Upgrader, token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, token) {
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serveForward(conn, r.RemoteAddr)
	}
}

// serveStoredFile acknowledges a mutation only after readers have been
// notified of the new file (or its removal). Callers that send If-Match or
// If-None-Match: * get 412 Precondition Failed instead of clobbering a newer
// revision written by another tab.
func serveStoredFile(filename string, limit int64, token string, changed func()) http.HandlerFunc {
	return serveStoredFileWithKey(filename, "", limit, token, changed)
}

// serveStoredFileWithKey pairs filename with an optional companion keyPath so
// vault Clear (X-Motty-Clear-Key: 1) can remove both atomically and initial
// vault creation (X-Motty-Key-Match) can verify the key still exists.
func serveStoredFileWithKey(filename, keyPath string, limit int64, token string, changed func()) http.HandlerFunc {
	var mu sync.Mutex
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, token) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			mu.Lock()
			data, err := os.ReadFile(filename)
			mu.Unlock()
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("stored file: read: %v", err)
				http.Error(w, "cannot read the stored file", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			if len(data) > 0 {
				w.Header().Set("ETag", `"`+storedFileDigest(data)+`"`)
			}
			_, _ = w.Write(data)
			return
		case http.MethodPut:
			body := http.MaxBytesReader(w, r.Body, limit)
			data, err := io.ReadAll(body)
			if err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			mu.Lock()
			unlockFile, lockErr := lockStoredFile(filename)
			if lockErr != nil {
				mu.Unlock()
				log.Printf("stored file: lock: %v", lockErr)
				http.Error(w, "cannot lock the stored file", http.StatusInternalServerError)
				return
			}
			var unlockKey func()
			keyMatch := strings.Trim(strings.TrimSpace(r.Header.Get("X-Motty-Key-Match")), `"`)
			if keyPath != "" && keyMatch != "" {
				var keyLockErr error
				unlockKey, keyLockErr = lockStoredFile(keyPath)
				if keyLockErr != nil {
					unlockFile()
					mu.Unlock()
					log.Printf("stored file: key lock: %v", keyLockErr)
					http.Error(w, "cannot lock the stored key", http.StatusInternalServerError)
					return
				}
			}
			release := func() {
				if unlockKey != nil {
					unlockKey()
				}
				unlockFile()
				mu.Unlock()
			}
			ok, checkErr := checkStoredFilePrecondition(filename, r)
			if checkErr != nil {
				release()
				log.Printf("stored file: precondition read: %v", checkErr)
				http.Error(w, "cannot read the stored file", http.StatusInternalServerError)
				return
			}
			if !ok {
				release()
				http.Error(w, "stored file changed", http.StatusPreconditionFailed)
				return
			}
			if keyPath != "" && keyMatch != "" {
				keyData, keyErr := os.ReadFile(keyPath)
				if keyErr != nil && !errors.Is(keyErr, os.ErrNotExist) {
					release()
					log.Printf("stored file: key read: %v", keyErr)
					http.Error(w, "cannot read the stored key", http.StatusInternalServerError)
					return
				}
				if actualKey := storedFileDigest(keyData); actualKey == "" || actualKey != keyMatch {
					release()
					http.Error(w, "stored key changed", http.StatusPreconditionFailed)
					return
				}
			}
			if err := writeFileAtomic(filename, data); err != nil {
				release()
				log.Printf("stored file: write: %v", err)
				http.Error(w, "cannot save the stored file", http.StatusInternalServerError)
				return
			}
			if changed != nil {
				changed()
			}
			release()
			if len(data) > 0 {
				w.Header().Set("ETag", `"`+storedFileDigest(data)+`"`)
			}
		case http.MethodDelete:
			mu.Lock()
			unlockFile, lockErr := lockStoredFile(filename)
			if lockErr != nil {
				mu.Unlock()
				log.Printf("stored file: lock: %v", lockErr)
				http.Error(w, "cannot lock the stored file", http.StatusInternalServerError)
				return
			}
			clearKey := keyPath != "" && strings.TrimSpace(r.Header.Get("X-Motty-Clear-Key")) == "1"
			var unlockKey func()
			if clearKey {
				var keyLockErr error
				unlockKey, keyLockErr = lockStoredFile(keyPath)
				if keyLockErr != nil {
					unlockFile()
					mu.Unlock()
					log.Printf("stored file: key lock: %v", keyLockErr)
					http.Error(w, "cannot lock the stored key", http.StatusInternalServerError)
					return
				}
			}
			release := func() {
				if unlockKey != nil {
					unlockKey()
				}
				unlockFile()
				mu.Unlock()
			}
			ok, checkErr := checkStoredFilePrecondition(filename, r)
			if checkErr != nil {
				release()
				log.Printf("stored file: precondition read: %v", checkErr)
				http.Error(w, "cannot read the stored file", http.StatusInternalServerError)
				return
			}
			if !ok {
				release()
				http.Error(w, "stored file changed", http.StatusPreconditionFailed)
				return
			}
			if err := os.Remove(filename); err != nil && !errors.Is(err, os.ErrNotExist) {
				release()
				log.Printf("stored file: delete: %v", err)
				http.Error(w, "cannot forget the stored file", http.StatusInternalServerError)
				return
			}
			if clearKey {
				if err := os.Remove(keyPath); err != nil && !errors.Is(err, os.ErrNotExist) {
					release()
					log.Printf("stored file: key delete: %v", err)
					http.Error(w, "cannot forget the stored key", http.StatusInternalServerError)
					return
				}
			}
			if changed != nil {
				changed()
			}
			release()
		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

func storedFileDigest(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func checkStoredFilePrecondition(filename string, r *http.Request) (bool, error) {
	ifNoneMatch := strings.TrimSpace(r.Header.Get("If-None-Match"))
	ifMatch := strings.TrimSpace(r.Header.Get("If-Match"))
	if ifNoneMatch == "" && ifMatch == "" {
		return true, nil
	}
	current, err := os.ReadFile(filename)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	actual := storedFileDigest(current)
	if ifNoneMatch == "*" && actual != "" {
		return false, nil
	}
	if ifMatch != "" {
		want := strings.Trim(ifMatch, `"`)
		if actual == "" || actual != want {
			return false, nil
		}
	}
	return true, nil
}

// historyDocument is GET /history: every host's commands, newest first.
type historyDocument struct {
	Hosts      map[string][]cmdhistory.Entry     `json:"hosts"`
	Executions map[string][]cmdhistory.Execution `json:"executions,omitempty"`
}

// historyBatchDocument is POST /history: the commands typed since the last
// upload.
type historyBatchDocument struct {
	Records []historyRecord `json:"records"`
}

type historyRecord struct {
	ID      string    `json:"id,omitempty"`
	Host    string    `json:"host"`
	Command string    `json:"command"`
	Used    time.Time `json:"used"`
}

// authorize checks the shared token when configured. Password login is handled by auth.wrap.
func authorize(w http.ResponseWriter, r *http.Request, token string) bool {
	if token != "" && r.URL.Query().Get("token") != token {
		http.Error(w, "forbidden", http.StatusForbidden)
		return false
	}
	return true
}

// writeFileAtomic replaces path with data, so a reader never sees half a file.
func writeFileAtomic(path string, data []byte) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err := file.Chmod(0o600); err != nil {
		file.Close()
		return err
	}
	if _, err := file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

// staticHandler serves the build. The WebAssembly module is the whole page's
// weight, so a precompressed copy is delivered when the client accepts gzip and
// the module is cached by a strong validator: a reload revalidates instead of
// fetching the module again.
func staticHandler(root string) http.HandlerFunc {
	files := http.FileServer(http.Dir(root))
	return func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			http.Redirect(w, r, "/full.html", http.StatusSeeOther)
			return
		}
		if strings.HasSuffix(r.URL.Path, ".wasm") {
			serveWasm(w, r, root)
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		files.ServeHTTP(w, r)
	}
}

// serveWasm writes the module, choosing the Brotli or gzip copy when both the
// client and the build offer it. The ETag names the file actually sent, so a
// client that switches encodings does not reuse the other copy.
func serveWasm(w http.ResponseWriter, r *http.Request, root string) {
	relative := strings.TrimPrefix(r.URL.Path, "/")
	if relative == "" || strings.Contains(relative, "..") {
		http.NotFound(w, r)
		return
	}
	plain := filepath.Join(root, filepath.FromSlash(relative))
	chosen, encoding := plain, ""
	if acceptsEncoding(r, "br") {
		if _, err := os.Stat(plain + ".br"); err == nil {
			chosen, encoding = plain+".br", "br"
		}
	} else if acceptsEncoding(r, "gzip") {
		if _, err := os.Stat(plain + ".gz"); err == nil {
			chosen, encoding = plain+".gz", "gzip"
		}
	}
	file, err := os.Open(chosen)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		http.Error(w, "cannot stat module", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Vary", "Accept-Encoding")
	w.Header().Set("Content-Type", "application/wasm")
	w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
	w.Header().Set("ETag", fmt.Sprintf(`"%x-%x-%s"`, info.Size(), info.ModTime().UnixNano(), encoding))
	if encoding != "" {
		w.Header().Set("Content-Encoding", encoding)
	}
	http.ServeContent(w, r, "motty-full.wasm", info.ModTime(), file)
}

func acceptsEncoding(r *http.Request, name string) bool {
	for _, part := range strings.Split(r.Header.Get("Accept-Encoding"), ",") {
		fields := strings.Split(part, ";")
		if strings.TrimSpace(fields[0]) != name {
			continue
		}
		for _, field := range fields[1:] {
			if strings.TrimSpace(field) == "q=0" || strings.TrimSpace(field) == "q=0.0" {
				return false
			}
		}
		return true
	}
	return false
}

func allowed(target, list string) bool {
	if list == "" {
		return true
	}
	for _, entry := range strings.Split(list, ",") {
		if strings.TrimSpace(entry) == target {
			return true
		}
	}
	return false
}

func copyWebSocketToTCP(conn *websocket.Conn, tcp net.Conn) {
	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return
		}
		if kind != websocket.BinaryMessage && kind != websocket.TextMessage {
			continue
		}
		if _, err := tcp.Write(data); err != nil {
			return
		}
	}
}

func copyTCPToWebSocket(conn *websocket.Conn, tcp net.Conn) {
	buf := make([]byte, 32*1024)
	for {
		n, err := tcp.Read(buf)
		if n > 0 {
			if werr := conn.WriteMessage(websocket.BinaryMessage, buf[:n]); werr != nil {
				io.Copy(io.Discard, tcp)
				return
			}
		}
		if err != nil {
			return
		}
	}
}

func atoiDefault(text string, fallback int) int {
	value, err := strconv.Atoi(text)
	if err != nil || value <= 0 {
		return fallback
	}
	return value
}

// serveShell runs one login shell on this machine and copies its pty to the
// page. Binary frames are terminal bytes; a text frame is a resize request.
func serveShell(conn *websocket.Conn, cols, rows int) {
	defer conn.Close()
	program := os.Getenv("SHELL")
	if program == "" {
		program = "/bin/sh"
	}
	command := exec.Command(program, "-l")
	command.Env = os.Environ()
	terminal, err := pty.StartWithSize(command, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows)})
	if err != nil {
		log.Printf("shell: %v", err)
		return
	}
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		buffer := make([]byte, 32*1024)
		for {
			n, readErr := terminal.Read(buffer)
			if n > 0 {
				if writeErr := conn.WriteMessage(websocket.BinaryMessage, buffer[:n]); writeErr != nil {
					return
				}
			}
			if readErr != nil {
				return
			}
		}
	}()
	for {
		kind, data, readErr := conn.ReadMessage()
		if readErr != nil {
			break
		}
		switch kind {
		case websocket.BinaryMessage:
			_, _ = terminal.Write(data)
		case websocket.TextMessage:
			var message struct {
				Type string `json:"type"`
				Cols int    `json:"cols"`
				Rows int    `json:"rows"`
			}
			if json.Unmarshal(data, &message) == nil && message.Type == "resize" && message.Cols > 0 && message.Rows > 0 {
				_ = pty.Setsize(terminal, &pty.Winsize{Cols: uint16(message.Cols), Rows: uint16(message.Rows)})
			}
		}
	}
	_ = command.Process.Kill()
	_ = terminal.Close()
	<-finished
}
