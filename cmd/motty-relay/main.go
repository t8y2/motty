// Command motty-relay is the server half of the browser spike: it serves the
// WebAssembly build and turns one WebSocket into one TCP stream. It keeps no
// credentials and reads no SSH bytes; it only moves frames.
package main

import (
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
	"time"

	"github.com/creack/pty"
	"github.com/gorilla/websocket"

	"motty/internal/ai/store"
	"motty/internal/appconfig"
	"motty/internal/cmdhistory"
	"motty/internal/configstore"
	"motty/internal/sessionlog"
	"motty/internal/storedkeys"
	"motty/internal/vault"
	"motty/internal/websession"
)

var upgrader = websocket.Upgrader{
	ReadBufferSize:  32 * 1024,
	WriteBufferSize: 32 * 1024,
	// The spike serves the page that opens the socket; a deployment behind a
	// reverse proxy should list its own origins here.
	CheckOrigin: func(*http.Request) bool { return true },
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
	token := flag.String("token", "", "shared secret required in the token query; empty allows any client on a loopback listener")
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
	// The browser login: a deployment exposed on a network requires it, or the
	// shared token of the development mode. The state holds the user's hosts and
	// settings, and the shell is remote execution.
	password := envOr("MOTTY_PASSWORD", "MOTTY_RELAY_PASSWORD")
	if password == "" && tokenValue == "" && !loopback(*listen) {
		log.Fatal("refusing to serve without a login on a non-loopback listener; set MOTTY_PASSWORD (browser login) or -token/MOTTY_TOKEN, or bind to loopback")
	}
	login := newAuth(password)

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
	if aiStore, aiErr := store.Open(filepath.Join(*data, "ai.db")); aiErr != nil {
		log.Printf("ai store: %v (the assistant will report it unavailable)", aiErr)
	} else {
		aiSQL = newAISQLService(aiStore.Executor())
	}
	aiHTTP := newAIHTTPProxy()
	aiRun := &aiRunServer{Upgrader: &upgrader}

	sessionService := &websession.Service{
		Upgrader:       &upgrader,
		KnownHostsPath: knownHosts,
	}
	if *allow != "" {
		sessionService.AllowDial = func(_, address string) bool { return allowed(address, *allow) }
	}
	if vaultFile, vaultErr := vault.Open(filepath.Join(*data, "vault.json"), vault.FileKeystore{Path: filepath.Join(*data, "vault.key")}); vaultErr != nil {
		log.Printf("vault: %v (stored keys are unavailable)", vaultErr)
	} else {
		if prepareErr := vaultFile.PrepareIfUnlocked(); prepareErr != nil {
			log.Printf("vault: %v (stored keys wait for the key file)", prepareErr)
		}
		sessionService.StoredKey = storedkeys.KeyReader(vaultFile)
		sessionService.StoredCertificate = storedkeys.CertificateReader(vaultFile)
	}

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

	desktopService := &desktopService{Upgrader: &upgrader, Tunnels: sessionService}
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
		if tokenValue != "" && r.URL.Query().Get("token") != tokenValue {
			http.Error(w, "forbidden", http.StatusForbidden)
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

	http.HandleFunc("/forward", func(w http.ResponseWriter, r *http.Request) {
		if tokenValue != "" && r.URL.Query().Get("token") != tokenValue {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serveForward(conn, r.RemoteAddr)
	})

	http.HandleFunc("/state", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		records, err := state.Records()
		if err != nil {
			log.Printf("state: read: %v", err)
			http.Error(w, "cannot read state", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(stateDocument{Records: records})
	})

	// /state/commit applies one change from the browser workbench to the
	// relay's SQLite database and answers with the records after the commit.
	// The browser keeps only a read-through cache; every edit is durable here
	// before the page is told it succeeded.
	http.HandleFunc("/state/commit", func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, tokenValue) {
			return
		}
		if r.Method != http.MethodPost {
			w.Header().Set("Allow", "POST")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		body := http.MaxBytesReader(w, r.Body, 16<<20)
		var document configstore.ChangeDocument
		if err := json.NewDecoder(body).Decode(&document); err != nil {
			http.Error(w, "bad state change", http.StatusBadRequest)
			return
		}
		if err := document.ValidateBasic(); err != nil {
			http.Error(w, "bad state change", http.StatusBadRequest)
			return
		}
		written, err := state.Commit(document.Change())
		if err != nil {
			log.Printf("state: commit: %v", err)
			switch {
			case errors.Is(err, configstore.ErrConflict):
				http.Error(w, "conflict", http.StatusConflict)
			case errors.Is(err, configstore.ErrBusy):
				http.Error(w, "busy", http.StatusServiceUnavailable)
			default:
				http.Error(w, "cannot commit state", http.StatusInternalServerError)
			}
			return
		}
		records, err := state.Records()
		if err != nil {
			log.Printf("state: read after commit: %v", err)
			http.Error(w, "cannot read state", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(stateCommitDocument{Written: written, Records: records})
	})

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

	http.HandleFunc("/vault", serveStoredFile(filepath.Join(*data, "vault.json"), 8<<20, tokenValue))
	http.HandleFunc("/vault-key", serveStoredFile(filepath.Join(*data, "vault.key"), 4096, tokenValue))
	http.HandleFunc("/rdp-pins", serveStoredFile(filepath.Join(*data, "rdp_certificates"), 1<<20, tokenValue))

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
	log.Fatal(http.ListenAndServe(*listen, login.wrap(http.DefaultServeMux)))
}

// serveVaultFile keeps one of the browser vault's files. The vault and its key
// file both live in the data volume: encryption at rest protects copies of the
// volume, and a host that is compromised sees both, as the trusted-server model
// allows. The page receives the file only through the authenticated token.
func serveStoredFile(filename string, limit int64, token string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !authorize(w, r, token) {
			return
		}
		switch r.Method {
		case http.MethodGet:
			data, err := os.ReadFile(filename)
			if err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("stored file: read: %v", err)
				http.Error(w, "cannot read the stored file", http.StatusInternalServerError)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(data)
		case http.MethodPut:
			body := http.MaxBytesReader(w, r.Body, limit)
			data, err := io.ReadAll(body)
			if err != nil {
				http.Error(w, "bad body", http.StatusBadRequest)
				return
			}
			if err := writeFileAtomic(filename, data); err != nil {
				log.Printf("stored file: write: %v", err)
				http.Error(w, "cannot save the stored file", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		case http.MethodDelete:
			if err := os.Remove(filename); err != nil && !errors.Is(err, os.ErrNotExist) {
				log.Printf("stored file: delete: %v", err)
				http.Error(w, "cannot forget the stored file", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			w.Header().Set("Allow", "GET, PUT, DELETE")
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		}
	}
}

// stateDocument is the body of GET /state.
type stateDocument struct {
	Records []configstore.Record `json:"records"`
}

// stateCommitDocument is the answer of POST /state/commit.
type stateCommitDocument struct {
	Written int                  `json:"written"`
	Records []configstore.Record `json:"records"`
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

// authorize applies the relay's shared token to the state endpoints.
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

// loopback reports whether listen names only this machine. A shell exposed to
// anything else must be protected by a token.
func loopback(listen string) bool {
	host, _, err := net.SplitHostPort(listen)
	if err != nil {
		return false
	}
	if host == "" || host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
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
