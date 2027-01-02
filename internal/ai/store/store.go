// Package store persists the AI assistant's configuration and conversation
// history in a single sqlite file, using the pure-Go modernc.org/sqlite driver
// (no CGO).
//
// Security notes: provider API keys are not stored here any more. They live in
// the encrypted saved-passwords vault; the store only remembers whether a
// provider has one (Provider.HasKey). Provider proxy passwords are kept the
// same way (Provider.HasProxyPassword), as are custom header values. The proxy
// URL keeps only the address and user name. The legacy api_key column of schema v1
// is kept so old databases can be migrated, but nothing writes it, and
// LegacyKeys/ClearLegacyKey let the caller move and wipe what is left. The
// file and its parent directory are created with owner-only permissions
// (0600 / 0700). Keys are never included in error strings or in the fmt
// output of Provider.
//
// Journal mode: the store uses journal_mode=DELETE rather than WAL. The
// workload is tiny and single-process, DELETE leaves no -wal/-shm side files
// whose permissions would need separate care, and the rollback journal sqlite
// creates inherits the database file's mode.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/http/httpguts"
)

// Sentinel errors.
var (
	// ErrTooNew means the file was written by a newer schema version. The file
	// is left untouched.
	ErrTooNew = errors.New("ai store: database schema is newer than this build")
	// ErrCorrupt means the file is not a usable sqlite database. The file is
	// never modified or deleted.
	ErrCorrupt = errors.New("ai store: database is corrupt or not a sqlite database")
	// ErrNotFound means a referenced row does not exist.
	ErrNotFound = errors.New("ai store: not found")
	// ErrInvalid means an argument failed validation.
	ErrInvalid = errors.New("ai store: invalid argument")
	// ErrTooLarge is matched (errors.Is) by *LimitError.
	ErrTooLarge = errors.New("ai store: value too large")
	// ErrClosed means the store was closed.
	ErrClosed = errors.New("ai store: closed")
	// ErrDiscoveryOff means a catalog write arrived after discovery was turned
	// off, so the catalog it carries is no longer wanted.
	ErrDiscoveryOff = errors.New("ai store: model discovery is off")
	// ErrCatalogSuperseded means the catalog was cleared or invalidated after
	// the discovery read its revision, so the rows it carries are stale.
	ErrCatalogSuperseded = errors.New("ai store: model catalog changed during discovery")
)

// Limits.
const (
	MaxTextBytes  = 16 << 20 // per message text, reasoning and tool JSON
	MaxTitleBytes = 256
	// DefaultListLimit applies when Conversations gets limit <= 0.
	DefaultListLimit = 200
	// MaxListLimit caps the number of conversations returned.
	MaxListLimit = 1000
)

// LimitError reports a value that exceeds a size bound.
type LimitError struct {
	Field string
	Size  int
	Max   int
}

func (e *LimitError) Error() string {
	return fmt.Sprintf("ai store: %s is %d bytes, limit is %d", e.Field, e.Size, e.Max)
}

// Is makes errors.Is(err, ErrTooLarge) true.
func (e *LimitError) Is(target error) bool { return target == ErrTooLarge }

const schemaVersion = 19

var migrations = [...]string{
	// version 1
	`CREATE TABLE providers (
		id       TEXT PRIMARY KEY,
		name     TEXT NOT NULL,
		kind     TEXT NOT NULL,
		base_url TEXT NOT NULL,
		api_key  TEXT NOT NULL,
		enabled  INTEGER NOT NULL
	);
	CREATE TABLE models (
		provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
		name        TEXT NOT NULL,
		enabled     INTEGER NOT NULL,
		PRIMARY KEY (provider_id, name)
	);
	CREATE TABLE settings (
		key   TEXT PRIMARY KEY,
		value TEXT NOT NULL
	);
	CREATE TABLE conversations (
		id            INTEGER PRIMARY KEY AUTOINCREMENT,
		title         TEXT NOT NULL,
		session_label TEXT NOT NULL,
		created       INTEGER NOT NULL,
		updated       INTEGER NOT NULL
	);
	CREATE INDEX conversations_updated ON conversations(updated DESC, id DESC);
	CREATE TABLE messages (
		id              INTEGER PRIMARY KEY AUTOINCREMENT,
		conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
		role            TEXT NOT NULL,
		text            TEXT NOT NULL,
		reasoning       TEXT NOT NULL,
		tool_json       BLOB,
		created         INTEGER NOT NULL
	);
	CREATE INDEX messages_conversation ON messages(conversation_id, id);`,
	// version 2: API keys move to the vault; has_key records that one exists.
	// The legacy api_key column stays until its value has been moved.
	`ALTER TABLE providers ADD COLUMN has_key INTEGER NOT NULL DEFAULT 0;
	UPDATE providers SET has_key = (api_key <> '');`,
	// Executable paths belong to this machine, not provider sync records.
	`ALTER TABLE providers ADD COLUMN cli_path TEXT NOT NULL DEFAULT '';`,
	// version 4: an Anthropic provider may send its key as a bearer token
	// instead of x-api-key. The empty value keeps the pre-existing behavior.
	`ALTER TABLE providers ADD COLUMN auth_style TEXT NOT NULL DEFAULT '';`,
	// version 5: what an agent did through the stdio MCP server, which runs no
	// window to show it in. A summary of each call, never its output.
	`CREATE TABLE agent_audit (
		id         INTEGER PRIMARY KEY AUTOINCREMENT,
		at         INTEGER NOT NULL,
		host_id    TEXT NOT NULL,
		host_label TEXT NOT NULL,
		tool       TEXT NOT NULL,
		summary    TEXT NOT NULL,
		outcome    TEXT NOT NULL
	);
	CREATE INDEX agent_audit_at ON agent_audit(at DESC, id DESC);`,
	// version 6: an OpenAI-compatible provider may speak the Responses API
	// instead of Chat Completions. The empty value keeps Chat Completions.
	`ALTER TABLE providers ADD COLUMN api_format TEXT NOT NULL DEFAULT '';`,
	// version 7: an optional models_url for providers where model listing is at
	// a different path than completion requests.
	`ALTER TABLE providers ADD COLUMN models_url TEXT NOT NULL DEFAULT '';`,
	// version 8: reasoning effort configuration per model.
	`ALTER TABLE models ADD COLUMN reasoning_enabled INTEGER NOT NULL DEFAULT 0;
	ALTER TABLE models ADD COLUMN reasoning_levels TEXT NOT NULL DEFAULT '';
	ALTER TABLE models ADD COLUMN reasoning_default TEXT NOT NULL DEFAULT '';`,
	// version 9: an HTTP or SOCKS proxy for one provider's requests. The URL
	// never carries a password; has_proxy_password says the vault holds one.
	`ALTER TABLE providers ADD COLUMN proxy_url TEXT NOT NULL DEFAULT '';
	ALTER TABLE providers ADD COLUMN has_proxy_password INTEGER NOT NULL DEFAULT 0;`,
	// version 10: metadata for models discovered from the Codex catalog.
	`ALTER TABLE models ADD COLUMN display_name TEXT NOT NULL DEFAULT '';
	ALTER TABLE models ADD COLUMN discovered INTEGER NOT NULL DEFAULT 0;`,
	// version 11: models explicitly added by the user.
	`ALTER TABLE models ADD COLUMN manual INTEGER NOT NULL DEFAULT 0;`,
	// version 12: remember each provider's selection and keep the built-in CLI option.
	`ALTER TABLE providers ADD COLUMN selected_model TEXT NOT NULL DEFAULT '';
	UPDATE providers SET selected_model=COALESCE((SELECT value FROM settings WHERE key='default_model.name'), '')
		WHERE id=(SELECT value FROM settings WHERE key='default_model.provider');
	INSERT OR IGNORE INTO models(provider_id,name,enabled)
		SELECT id,'default',1 FROM providers WHERE kind LIKE '%-cli';`,
	// version 13: last successful model catalog refresh.
	`ALTER TABLE providers ADD COLUMN models_refreshed_at INTEGER NOT NULL DEFAULT 0;`,
	// version 14: a connection edit invalidates even a nonempty cached catalog.
	`ALTER TABLE providers ADD COLUMN models_invalidated INTEGER NOT NULL DEFAULT 0;`,
	// version 15: provider-side sessions created while answering a conversation,
	// so renaming the conversation can rename them in the provider's own history.
	`CREATE TABLE conversation_sessions (
		conversation_id INTEGER NOT NULL REFERENCES conversations(id) ON DELETE CASCADE,
		provider_id     TEXT NOT NULL,
		provider_kind   TEXT NOT NULL,
		session_id      TEXT NOT NULL,
		created         INTEGER NOT NULL,
		PRIMARY KEY (conversation_id, session_id)
	);
	CREATE INDEX conversation_sessions_conversation ON conversation_sessions(conversation_id, created);`,
	// version 16: the provider's extra request headers. The store keeps the
	// names only, JSON-encoded as ["X-Custom-Header", ...]; has_header_values
	// says the vault holds the values. A gateway's tenant header is config,
	// but its value authenticates the request and is a secret like the key.
	`ALTER TABLE providers ADD COLUMN headers TEXT NOT NULL DEFAULT '';
	ALTER TABLE providers ADD COLUMN has_header_values INTEGER NOT NULL DEFAULT 0;`,
	// version 17: a provider can keep model catalog discovery off, so an
	// aggregator endpoint whose /models returns hundreds of entries never
	// floods the list.
	`ALTER TABLE providers ADD COLUMN auto_models INTEGER NOT NULL DEFAULT 1;`,
	// version 18: a model the user removed from a discovered catalog stays
	// removed across refreshes; the exclusion is a tombstone, not a row.
	`CREATE TABLE model_exclusions (
		provider_id TEXT NOT NULL REFERENCES providers(id) ON DELETE CASCADE,
		name        TEXT NOT NULL,
		PRIMARY KEY (provider_id, name)
	);`,
	// version 19: a catalog revision fences a discovery result against a clear
	// or connection edit another window made while the request ran.
	`ALTER TABLE providers ADD COLUMN catalog_revision INTEGER NOT NULL DEFAULT 0;`,
}

// Store is a handle to the sqlite file. It is safe for concurrent use.
type Store struct {
	db *sql.DB

	stAppend *sql.Stmt
	stBump   *sql.Stmt
	stMsgs   *sql.Stmt
}

func (s *Store) init() error {
	ctx := context.Background()
	var ver int
	if err := s.db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&ver); err != nil {
		return fmt.Errorf("ai store: read schema: %w", err)
	}
	if uint32(ver) > schemaVersion {
		return ErrTooNew
	}
	if err := checkDatabase(ctx, s.db); err != nil {
		return err
	}
	for v := ver; v < schemaVersion; v++ {
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("ai store: migrate: %w", err)
		}
		if _, err := tx.ExecContext(ctx, migrations[v]); err != nil {
			tx.Rollback()
			return fmt.Errorf("ai store: migrate to v%d: %w", v+1, err)
		}
		if _, err := tx.ExecContext(ctx, fmt.Sprintf("PRAGMA user_version = %d", v+1)); err != nil {
			tx.Rollback()
			return fmt.Errorf("ai store: migrate to v%d: %w", v+1, err)
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("ai store: migrate to v%d: %w", v+1, err)
		}
	}
	var err error
	if s.stAppend, err = s.db.PrepareContext(ctx,
		`INSERT INTO messages(conversation_id, role, text, reasoning, tool_json, created) VALUES(?,?,?,?,?,?)`); err != nil {
		return fmt.Errorf("ai store: prepare: %w", err)
	}
	if s.stBump, err = s.db.PrepareContext(ctx, `UPDATE conversations SET updated=? WHERE id=?`); err != nil {
		return fmt.Errorf("ai store: prepare: %w", err)
	}
	if s.stMsgs, err = s.db.PrepareContext(ctx,
		`SELECT id, role, text, reasoning, tool_json, created FROM messages WHERE conversation_id=? ORDER BY id`); err != nil {
		return fmt.Errorf("ai store: prepare: %w", err)
	}
	return nil
}

// Close releases the database. Subsequent calls fail.
func (s *Store) Close() error {
	for _, st := range []*sql.Stmt{s.stAppend, s.stBump, s.stMsgs} {
		if st != nil {
			st.Close()
		}
	}
	return s.db.Close()
}

// Executor returns the database itself, for the relay that answers the browser
// build's statements (see driver_web.go). It is not part of the store's API:
// callers use the store's methods, never SQL of their own.
func (s *Store) Executor() *sql.DB { return s.db }

func (s *Store) tx(fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return wrapDB(err)
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return wrapDB(tx.Commit())
}

func wrapDB(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if strings.Contains(err.Error(), "database is closed") {
		return ErrClosed
	}
	return fmt.Errorf("ai store: %w", err)
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func toTime(ns int64) time.Time { return time.Unix(0, ns) }

// ---- providers ----

// Provider kinds.
const (
	KindOpenAI         = "openai"
	KindAnthropic      = "anthropic"
	KindClaudeCLI      = "claude-code-cli"
	KindCodexCLI       = "codex-cli"
	KindOpenCodeCLI    = "opencode-cli"
	KindPiCLI          = "pi-cli"
	KindQoderCLI       = "qoder-cli"
	KindCursorCLI      = "cursor-cli"
	KindCodeBuddyCLI   = "codebuddy-cli"
	KindAntigravityCLI = "antigravity-cli"
	KindKiroCLI        = "kiro-cli"
	KindOmpCLI         = "omp-cli"
)

// Authentication styles of an Anthropic provider. The empty value means the
// kind's historical default, which is an API key for Anthropic and a bearer
// token for OpenAI-compatible endpoints.
const (
	AuthStyleAPIKey = "api_key"
	AuthStyleBearer = "bearer"
)

// ValidAuthStyle reports whether style is one a provider may store.
func ValidAuthStyle(style string) bool {
	return style == "" || style == AuthStyleAPIKey || style == AuthStyleBearer
}

// API formats of an OpenAI-compatible provider. The empty value means Chat
// Completions, which nearly every compatible endpoint implements.
const (
	APIFormatChat      = "chat"
	APIFormatResponses = "responses"
)

// ValidAPIFormat reports whether format is one a provider may store.
func ValidAPIFormat(format string) bool {
	return format == "" || format == APIFormatChat || format == APIFormatResponses
}

func IsCLIKind(kind string) bool {
	return kind == KindClaudeCLI || kind == KindCodexCLI || kind == KindOpenCodeCLI || kind == KindPiCLI || kind == KindQoderCLI || kind == KindCursorCLI || kind == KindCodeBuddyCLI || kind == KindAntigravityCLI || kind == KindKiroCLI || kind == KindOmpCLI
}

func ValidProviderKind(kind string) bool {
	return kind == KindOpenAI || kind == KindAnthropic || IsCLIKind(kind)
}

// Provider is a configured model endpoint. The API key and proxy password are
// not persisted by the store: HasKey and HasProxyPassword say a secret exists in
// the vault, and APIKey/ProxyPassword are in-memory fields the caller fills from
// the vault (Providers always leaves them empty).
type Provider struct {
	ID        string
	Name      string
	Kind      string
	BaseURL   string
	ModelsURL string
	// ProxyURL is the provider's own outbound proxy: http, https, socks5 or
	// socks5h. Empty keeps the existing environment/system proxy behavior. A
	// password in the URL is moved to the vault, so it never reaches the
	// database or a sync record; HasProxyPassword says the vault holds one.
	ProxyURL         string
	CLIPath          string // Machine-local; never included in provider sync records.
	APIKey           string
	HasKey           bool
	ProxyPassword    string // In-memory only; filled from the vault when needed.
	HasProxyPassword bool
	Enabled          bool
	// AuthStyle selects the Anthropic request header. Empty has the historical
	// meaning: x-api-key for Anthropic, bearer for OpenAI-compatible endpoints.
	AuthStyle string
	// APIFormat selects the OpenAI-compatible request protocol. Empty has the
	// historical meaning: Chat Completions. Anthropic providers have none.
	APIFormat string
	// Headers are the extra request headers every request to this provider
	// carries, on top of the authentication and content headers. The store
	// keeps the names; the values authenticate the request and are secrets
	// like the API key, so they live in the vault and reach the provider in
	// memory only (HasHeaderValues says they exist).
	Headers           []ProviderHeader
	HasHeaderValues   bool
	ModelsRefreshedAt time.Time
	ModelsInvalidated bool
	// AutoModels says the provider's model catalog may be fetched: once
	// automatically and then by the refresh button. Aggregator endpoints can
	// return hundreds of models, so a provider may keep discovery off and a
	// hand-picked list instead. Machine-local like CLIPath; the sync records
	// never carry it, so a restore cannot turn it back on by accident.
	AutoModels bool
}

// ProviderHeader is one extra request header: a bare-token name and the value
// it carries. The store fills the name; the value is vault-backed and is
// filled in memory, never persisted here.
type ProviderHeader struct {
	Name  string
	Value string
}

func (p Provider) redacted() string {
	key := ""
	if p.APIKey != "" {
		key = "<redacted>"
	}
	names := make([]string, 0, len(p.Headers))
	for _, h := range p.Headers {
		names = append(names, h.Name)
	}
	return fmt.Sprintf("Provider{ID:%q Name:%q Kind:%q BaseURL:%q ModelsURL:%q ProxyURL:%q AuthStyle:%q APIFormat:%q Headers:%v HasHeaderValues:%t APIKey:%q HasKey:%t HasProxyPassword:%t Enabled:%t}",
		p.ID, p.Name, p.Kind, p.BaseURL, p.ModelsURL, p.ProxyURL, p.AuthStyle, p.APIFormat, names, p.HasHeaderValues, key, p.HasKey, p.HasProxyPassword, p.Enabled)
}

// String implements fmt.Stringer and hides the API key.
func (p Provider) String() string { return p.redacted() }

// GoString implements fmt.GoStringer and hides the API key.
func (p Provider) GoString() string { return p.redacted() }

// SaveProvider inserts or updates a provider by ID. It never writes the API
// key or proxy password; a legacy plaintext key already in the row is left for
// ClearLegacyKey.
func (s *Store) SaveProvider(p Provider) error {
	return s.saveProvider(p, false)
}

// UpdateProviderConnection saves a provider and invalidates its cached catalog.
func (s *Store) UpdateProviderConnection(p Provider) error {
	return s.saveProvider(p, true)
}

// saveProvider writes the provider and any catalog invalidation atomically.
func (s *Store) saveProvider(p Provider, invalidateCatalog bool) error {
	if p.ID == "" || !ValidProviderKind(p.Kind) {
		return fmt.Errorf("%w: provider needs an id and a supported kind", ErrInvalid)
	}
	if IsCLIKind(p.Kind) && (p.BaseURL != "" || p.ModelsURL != "" || p.ProxyURL != "" || p.APIKey != "" || p.HasKey || p.ProxyPassword != "" || p.HasProxyPassword || p.AuthStyle != "" || p.APIFormat != "" || len(p.Headers) > 0) {
		return fmt.Errorf("%w: CLI providers use their own authentication", ErrInvalid)
	}
	if p.HasProxyPassword && p.ProxyURL == "" {
		return fmt.Errorf("%w: a proxy password needs a proxy URL", ErrInvalid)
	}
	if !ValidAuthStyle(p.AuthStyle) {
		return fmt.Errorf("%w: unsupported authentication style", ErrInvalid)
	}
	if !ValidAPIFormat(p.APIFormat) {
		return fmt.Errorf("%w: unsupported API format", ErrInvalid)
	}
	// Use the HTTP field-name syntax. A pair with an empty name is dropped, and the same name
	// twice is an error: which value would a request carry? The values are
	// vault-backed and never reach the store; they are stripped here, so a
	// caller passing them in memory cannot leak them into the database.
	headers := make([]ProviderHeader, 0, len(p.Headers))
	seen := map[string]bool{}
	for _, h := range p.Headers {
		name := strings.TrimSpace(h.Name)
		if name == "" {
			continue
		}
		if !httpguts.ValidHeaderFieldName(name) {
			return fmt.Errorf("%w: the header name %q is not a bare token", ErrInvalid, name)
		}
		if !httpguts.ValidHeaderFieldValue(h.Value) {
			return fmt.Errorf("%w: the header %q has an invalid value", ErrInvalid, name)
		}
		canonical := strings.ToLower(name)
		if seen[canonical] {
			return fmt.Errorf("%w: the header %q appears twice", ErrInvalid, name)
		}
		seen[canonical] = true
		headers = append(headers, ProviderHeader{Name: name})
	}
	if p.HasHeaderValues && len(headers) == 0 {
		p.HasHeaderValues = false
	}
	// Only Anthropic has a choice of header. OpenAI-compatible requests always
	// use bearer authentication, so keeping a style there would be misleading.
	// The API format is the mirror image: only OpenAI-compatible providers
	// have one. The default is stored as the empty value, never as "chat", so
	// there is exactly one spelling of it.
	authStyle, apiFormat := p.AuthStyle, p.APIFormat
	if p.Kind != KindAnthropic {
		authStyle = ""
	}
	if p.Kind != KindOpenAI || apiFormat == APIFormatChat {
		apiFormat = ""
	}
	names := make([]string, 0, len(headers))
	for _, h := range headers {
		names = append(names, h.Name)
	}
	encodedHeaders, err := json.Marshal(names)
	if err != nil {
		return fmt.Errorf("ai store: encode headers: %w", err)
	}
	if len(headers) == 0 {
		encodedHeaders = []byte("")
	}
	return s.tx(func(tx *sql.Tx) error {
		_, err := tx.Exec(`INSERT INTO providers(id,name,kind,base_url,models_url,proxy_url,api_key,has_key,has_proxy_password,enabled,cli_path,auth_style,api_format,headers,has_header_values) VALUES(?,?,?,?,?,?,'',?,?,?,?,?,?,?,?)
		ON CONFLICT(id) DO UPDATE SET name=excluded.name, kind=excluded.kind,
		base_url=excluded.base_url, models_url=excluded.models_url, proxy_url=excluded.proxy_url,
		has_key=excluded.has_key, has_proxy_password=excluded.has_proxy_password, enabled=excluded.enabled,
		cli_path=excluded.cli_path, auth_style=excluded.auth_style, api_format=excluded.api_format,
		headers=excluded.headers, has_header_values=excluded.has_header_values,
		auto_models=providers.auto_models,
		models_refreshed_at=CASE WHEN ? THEN 0 ELSE providers.models_refreshed_at END,
		models_invalidated=CASE WHEN ? THEN 1 ELSE providers.models_invalidated END,
		catalog_revision=CASE WHEN ? THEN providers.catalog_revision+1 ELSE providers.catalog_revision END`,
			p.ID, p.Name, p.Kind, p.BaseURL, p.ModelsURL, p.ProxyURL, b2i(p.HasKey), b2i(p.HasProxyPassword), b2i(p.Enabled), p.CLIPath, authStyle, apiFormat, encodedHeaders, b2i(p.HasHeaderValues), invalidateCatalog, invalidateCatalog, invalidateCatalog)
		if err == nil && IsCLIKind(p.Kind) {
			_, err = tx.Exec(insertCLIDefaultSQL, p.ID)
		}
		return wrapDB(err)
	})
}

// Providers lists all providers ordered by name then ID.
func (s *Store) Providers() ([]Provider, error) {
	rows, err := s.db.Query(`SELECT id,name,kind,base_url,models_url,proxy_url,has_key,has_proxy_password,enabled,cli_path,auth_style,api_format,headers,has_header_values,models_refreshed_at,models_invalidated,auto_models FROM providers ORDER BY name, id`)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	var out []Provider
	for rows.Next() {
		var p Provider
		var hk, hpk, en, hhv, invalidated, autoModels int
		var refreshedAt int64
		var encodedHeaders []byte
		if err := rows.Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.ModelsURL, &p.ProxyURL, &hk, &hpk, &en, &p.CLIPath, &p.AuthStyle, &p.APIFormat, &encodedHeaders, &hhv, &refreshedAt, &invalidated, &autoModels); err != nil {
			return nil, wrapDB(err)
		}
		if len(encodedHeaders) > 0 {
			var names []string
			if err := json.Unmarshal(encodedHeaders, &names); err != nil {
				return nil, fmt.Errorf("ai store: decode headers of %q: %w", p.ID, err)
			}
			for _, name := range names {
				p.Headers = append(p.Headers, ProviderHeader{Name: name})
			}
		}
		if refreshedAt != 0 {
			p.ModelsRefreshedAt = toTime(refreshedAt)
		}
		p.HasKey = hk != 0
		p.HasProxyPassword = hpk != 0
		p.HasHeaderValues = hhv != 0
		p.Enabled = en != 0
		p.ModelsInvalidated = invalidated != 0
		p.AutoModels = autoModels != 0
		out = append(out, p)
	}
	return out, wrapDB(rows.Err())
}

// EnabledModelProvider reads the connection and both enable flags in one
// snapshot. A selected model name alone cannot authorize a deleted model.
func (s *Store) EnabledModelProvider(cached Provider, model string) (Provider, bool, error) {
	var p Provider
	var legacy bool
	var encodedHeaders []byte
	err := s.db.QueryRow(`SELECT p.id,p.name,p.kind,p.base_url,p.models_url,p.proxy_url,
		p.has_key,p.has_proxy_password,p.auth_style,p.api_format,p.headers,p.has_header_values,p.api_key<>''
		FROM providers p JOIN models m ON m.provider_id=p.id
		WHERE p.id=? AND m.name=? AND p.enabled=1 AND m.enabled=1`, cached.ID, model).
		Scan(&p.ID, &p.Name, &p.Kind, &p.BaseURL, &p.ModelsURL, &p.ProxyURL,
			&p.HasKey, &p.HasProxyPassword, &p.AuthStyle, &p.APIFormat, &encodedHeaders, &p.HasHeaderValues, &legacy)
	if len(encodedHeaders) > 0 {
		var names []string
		if err := json.Unmarshal(encodedHeaders, &names); err != nil {
			return Provider{}, false, fmt.Errorf("ai store: decode headers of %q: %w", p.ID, err)
		}
		for _, name := range names {
			p.Headers = append(p.Headers, ProviderHeader{Name: name})
		}
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Provider{}, false, nil
	}
	if err != nil {
		return Provider{}, false, wrapDB(err)
	}
	// Only v1 databases can have a legacy key. Migration clears it, so
	// check its presence without reading or transmitting the secret again.
	if legacy {
		if !p.HasKey || cached.APIKey == "" || cached.Kind != p.Kind || cached.BaseURL != p.BaseURL ||
			cached.ModelsURL != p.ModelsURL || cached.ProxyURL != p.ProxyURL ||
			cached.AuthStyle != p.AuthStyle || cached.APIFormat != p.APIFormat ||
			cached.HasHeaderValues != p.HasHeaderValues ||
			!slices.EqualFunc(cached.Headers, p.Headers, func(a, b ProviderHeader) bool { return a.Name == b.Name }) {
			return Provider{}, false, nil
		}
		p.APIKey = cached.APIKey
	}
	p.Enabled = true
	return p, true, nil
}

// LegacyKeys returns the plaintext API keys that schema v1 left in the
// database, by provider ID. Rows without one are omitted.
func (s *Store) LegacyKeys() (map[string]string, error) {
	rows, err := s.db.Query(`SELECT id, api_key FROM providers WHERE api_key <> ''`)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	out := map[string]string{}
	for rows.Next() {
		var id, key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, wrapDB(err)
		}
		out[id] = key
	}
	return out, wrapDB(rows.Err())
}

// ClearLegacyKey wipes the legacy plaintext key of one provider once it has
// been moved to the vault.
func (s *Store) ClearLegacyKey(id string) error {
	_, err := s.db.Exec(`UPDATE providers SET api_key='' WHERE id=?`, id)
	return wrapDB(err)
}

// DeleteProvider removes a provider and its models.
func (s *Store) DeleteProvider(id string) error {
	_, err := s.db.Exec(`DELETE FROM providers WHERE id=?`, id)
	return wrapDB(err)
}

// ---- models ----

// ReasoningConfig defines the reasoning effort levels supported by a model.
type ReasoningConfig struct {
	Levels  []string `json:"levels"`
	Default string   `json:"default"`
}

func (rc *ReasoningConfig) validate() error {
	if rc == nil {
		return nil
	}
	if len(rc.Levels) == 0 {
		return fmt.Errorf("%w: reasoning levels cannot be empty when enabled", ErrInvalid)
	}
	for _, l := range rc.Levels {
		if l == "" {
			return fmt.Errorf("%w: reasoning level cannot be empty", ErrInvalid)
		}
	}
	if rc.Default != "" && !slices.Contains(rc.Levels, rc.Default) {
		return fmt.Errorf("%w: default reasoning level %q not in levels", ErrInvalid, rc.Default)
	}
	return nil
}

// EffectiveLevel resolves the reasoning level given an optional user override.
func (rc *ReasoningConfig) EffectiveLevel(override string) (string, bool) {
	if rc == nil || len(rc.Levels) == 0 {
		return "", false
	}
	if override != "" && slices.Contains(rc.Levels, override) {
		return override, true
	}
	if rc.Default != "" {
		return rc.Default, true
	}
	return rc.Levels[0], true
}

func decodeReasoningConfig(levels, def string) (*ReasoningConfig, error) {
	if levels == "" {
		return nil, nil
	}
	parts := strings.Split(levels, ",")
	var cleaned []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			cleaned = append(cleaned, p)
		}
	}
	if len(cleaned) == 0 {
		return nil, nil
	}
	cfg := &ReasoningConfig{
		Levels:  cleaned,
		Default: strings.TrimSpace(def),
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Model is a model offered by a provider.
type Model struct {
	ProviderID        string
	Name              string
	DisplayName       string
	Enabled           bool
	Discovered        bool
	Manual            bool
	Reasoning         *ReasoningConfig
	ReasoningDisabled bool
	// ReasoningDefaultOverride is the default level chosen for a model that
	// uses auto-detected reasoning levels. Empty keeps the inferred default.
	ReasoningDefaultOverride string
}

const insertCLIDefaultSQL = `INSERT OR IGNORE INTO models(provider_id,name,enabled) VALUES(?,'default',1)`

// SaveModels replaces the model set of a provider and retains its built-in CLI option.
func (s *Store) SaveModels(providerID string, models []Model) error {
	return s.SaveModelCatalog(providerID, models, time.Time{})
}

// SaveModelCatalog records a successful refresh together with the replacement models.
// A zero timestamp keeps the previous refresh time.
func (s *Store) SaveModelCatalog(providerID string, models []Model, refreshedAt time.Time) error {
	return s.saveModelCatalog(providerID, models, refreshedAt, nil)
}

// SaveModelCatalogAtRevision writes a discovered catalog only while discovery
// is still on for the provider and its catalog revision is the one the fetch
// started from. A clear or connection edit made meanwhile — in another window
// that does not share this window's cache — wins over the late result: the
// write is dropped and reports ErrDiscoveryOff or ErrCatalogSuperseded.
func (s *Store) SaveModelCatalogAtRevision(providerID string, models []Model, refreshedAt time.Time, revision int64) error {
	return s.saveModelCatalog(providerID, models, refreshedAt, &revision)
}

// DiscoveryFence is the stored state a discovery is checked against: whether
// the provider has discovery on and the catalog revision a request starts
// from. ClearModels and a connection edit advance the revision.
type DiscoveryFence struct {
	On       bool
	Revision int64
}

// DiscoveryFence reads the provider's discovery switch and catalog revision
// together in one query. A discovery checks both before its request leaves,
// so a switch another window turned off stops the request instead of only
// discarding its result, and again when the result is written. A missing
// provider is ErrNotFound.
func (s *Store) DiscoveryFence(providerID string) (DiscoveryFence, error) {
	var autoModels int
	var fence DiscoveryFence
	if err := s.db.QueryRow(`SELECT auto_models, catalog_revision FROM providers WHERE id=?`, providerID).Scan(&autoModels, &fence.Revision); err != nil {
		return DiscoveryFence{}, wrapDB(err)
	}
	fence.On = autoModels != 0
	return fence, nil
}

func (s *Store) saveModelCatalog(providerID string, models []Model, refreshedAt time.Time, revision *int64) error {
	return s.tx(func(tx *sql.Tx) error {
		var kind string
		var autoModels int
		var current int64
		if err := tx.QueryRow(`SELECT kind, auto_models, catalog_revision FROM providers WHERE id=?`, providerID).Scan(&kind, &autoModels, &current); err != nil {
			return wrapDB(err)
		}
		// Checked inside the transaction so the setting and the revision the
		// rows are written under cannot change between the check and the write.
		if revision != nil {
			if autoModels == 0 {
				return ErrDiscoveryOff
			}
			if current != *revision {
				return ErrCatalogSuperseded
			}
		}
		return writeModelCatalog(tx, providerID, kind, models, refreshedAt)
	})
}

// DiscoveredCatalog is a provider's stored catalog as a discovery merge finds
// it inside the write transaction: its rows, the names the user excluded and
// the model its provider has selected.
type DiscoveredCatalog struct {
	Rows     []Model
	Excluded map[string]bool
	Selected string
}

// SaveDiscoveredCatalog merges a discovery result into the stored catalog in
// one transaction and returns the rows it wrote. merge sees the rows,
// exclusions and selection as they are stored right now and returns the
// replacement, so an edit made while the request ran — a switch flipped, a
// model added or removed, another model selected, in this window or another —
// is merged with instead of overwritten and does not fence the result off.
// Discovery off, a clear and a connection edit do: the write is refused with
// ErrDiscoveryOff or ErrCatalogSuperseded and nothing is written.
func (s *Store) SaveDiscoveredCatalog(providerID string, revision int64, refreshedAt time.Time, merge func(DiscoveredCatalog) []Model) ([]Model, error) {
	var merged []Model
	err := s.tx(func(tx *sql.Tx) error {
		var kind string
		var autoModels int
		var current int64
		var selected string
		if err := tx.QueryRow(`SELECT kind, auto_models, catalog_revision, selected_model FROM providers WHERE id=?`, providerID).Scan(&kind, &autoModels, &current, &selected); err != nil {
			return wrapDB(err)
		}
		if autoModels == 0 {
			return ErrDiscoveryOff
		}
		if current != revision {
			return ErrCatalogSuperseded
		}
		rows, err := modelsInTx(tx, providerID)
		if err != nil {
			return err
		}
		excluded, err := exclusionsInTx(tx, providerID)
		if err != nil {
			return err
		}
		merged = merge(DiscoveredCatalog{Rows: rows, Excluded: excluded, Selected: selected})
		return writeModelCatalog(tx, providerID, kind, merged, refreshedAt)
	})
	if err != nil {
		return nil, err
	}
	return merged, nil
}

// modelsInTx lists one provider's rows inside tx, in Models' column order.
func modelsInTx(tx *sql.Tx, providerID string) ([]Model, error) {
	rows, err := tx.Query(`SELECT provider_id,name,enabled,reasoning_enabled,reasoning_levels,reasoning_default,display_name,discovered,manual FROM models WHERE provider_id=? ORDER BY name`, providerID)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	var out []Model
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, wrapDB(rows.Err())
}

// exclusionsInTx lists the model names excluded for a provider inside tx.
func exclusionsInTx(tx *sql.Tx, providerID string) (map[string]bool, error) {
	rows, err := tx.Query(`SELECT name FROM model_exclusions WHERE provider_id=?`, providerID)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, wrapDB(err)
		}
		out[name] = true
	}
	return out, wrapDB(rows.Err())
}

// writeModelCatalog replaces a provider's rows inside tx: each model keeps its
// reasoning declaration, a CLI provider keeps its built-in option, a selection
// the replacement removed is cleared, and the refresh time is stamped.
func writeModelCatalog(tx *sql.Tx, providerID, kind string, models []Model, refreshedAt time.Time) error {
	// Older databases can have a selected model without a catalog row.
	// Only clear a selection when this replacement actually removed it.
	var selectedExisted bool
	if err := tx.QueryRow(`SELECT EXISTS(
		SELECT 1 FROM models JOIN providers ON providers.id=models.provider_id
		WHERE providers.id=? AND models.name=providers.selected_model
	)`, providerID).Scan(&selectedExisted); err != nil {
		return wrapDB(err)
	}
	// The reasoning declaration belongs to the user or cached configuration,
	// keep it for every model still in the new set if not explicitly passed.
	type oldReasoning struct {
		cfg         *ReasoningConfig
		autoDefault string
		disabled    bool
	}
	old := map[string]oldReasoning{}
	rows, rerr := tx.Query(`SELECT name, reasoning_enabled, reasoning_levels, reasoning_default
		FROM models WHERE provider_id=? AND (reasoning_enabled<>0 OR reasoning_default<>'')`, providerID)
	if rerr != nil {
		return wrapDB(rerr)
	}
	for rows.Next() {
		var name, levels, def string
		var rEn int
		if err := rows.Scan(&name, &rEn, &levels, &def); err != nil {
			rows.Close()
			return wrapDB(err)
		}
		if rEn == -1 {
			old[name] = oldReasoning{disabled: true}
		} else if rEn == 1 {
			cfg, err := decodeReasoningConfig(levels, def)
			if err != nil {
				rows.Close()
				return err
			}
			old[name] = oldReasoning{cfg: cfg}
		} else if def != "" {
			old[name] = oldReasoning{autoDefault: def}
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return wrapDB(err)
	}

	if _, err := tx.Exec(`DELETE FROM models WHERE provider_id=?`, providerID); err != nil {
		return wrapDB(err)
	}
	for _, m := range models {
		if m.Name == "" {
			return fmt.Errorf("%w: empty model name", ErrInvalid)
		}
		if r, ok := old[m.Name]; ok && m.Reasoning == nil && !m.ReasoningDisabled {
			m.Reasoning = r.cfg
			m.ReasoningDisabled = r.disabled
			if m.Reasoning == nil && m.ReasoningDefaultOverride == "" {
				m.ReasoningDefaultOverride = r.autoDefault
			}
		}
		reasoningEnabled, levels, def := 0, "", ""
		if m.ReasoningDisabled {
			reasoningEnabled = -1
		} else if m.Reasoning != nil {
			if err := m.Reasoning.validate(); err != nil {
				return err
			}
			reasoningEnabled, levels, def = 1, strings.Join(m.Reasoning.Levels, ","), m.Reasoning.Default
		} else {
			def = m.ReasoningDefaultOverride
		}
		if _, err := tx.Exec(`INSERT OR REPLACE INTO models(provider_id,name,enabled,reasoning_enabled,reasoning_levels,reasoning_default,display_name,discovered,manual) VALUES(?,?,?,?,?,?,?,?,?)`,
			providerID, m.Name, b2i(m.Enabled), reasoningEnabled, levels, def, m.DisplayName, b2i(m.Discovered), b2i(m.Manual)); err != nil {
			return wrapDB(err)
		}
	}
	if IsCLIKind(kind) {
		if _, err := tx.Exec(insertCLIDefaultSQL, providerID); err != nil {
			return wrapDB(err)
		}
	}
	if selectedExisted {
		_, err := tx.Exec(`UPDATE providers SET selected_model=''
			WHERE id=? AND NOT EXISTS (
				SELECT 1 FROM models WHERE provider_id=providers.id AND name=providers.selected_model
			)`, providerID)
		if err != nil {
			return wrapDB(err)
		}
	}
	if !refreshedAt.IsZero() {
		_, err := tx.Exec(`UPDATE providers SET models_refreshed_at=?, models_invalidated=0 WHERE id=?`, refreshedAt.UnixNano(), providerID)
		return wrapDB(err)
	}
	return nil
}

// Models lists all models ordered by provider then name.
func (s *Store) Models() ([]Model, error) {
	rows, err := s.db.Query(`SELECT provider_id,name,enabled,reasoning_enabled,reasoning_levels,reasoning_default,display_name,discovered,manual FROM models ORDER BY provider_id, name`)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	var out []Model
	for rows.Next() {
		m, err := scanModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, wrapDB(rows.Err())
}

// scanModel reads one models row, in the column order Models selects.
func scanModel(rows *sql.Rows) (Model, error) {
	var m Model
	var en, rEn, discovered, manual int
	var levels, def string
	if err := rows.Scan(&m.ProviderID, &m.Name, &en, &rEn, &levels, &def, &m.DisplayName, &discovered, &manual); err != nil {
		return Model{}, wrapDB(err)
	}
	m.Enabled = en != 0
	m.Discovered, m.Manual = discovered != 0, manual != 0
	if rEn == 1 {
		m.Reasoning, _ = decodeReasoningConfig(levels, def)
	} else if rEn == -1 {
		m.ReasoningDisabled = true
	} else {
		m.ReasoningDefaultOverride = def
	}
	return m, nil
}

// ExcludeModel removes one model row (whether the user added it by hand or
// discovery found it) and records its name as an exclusion, so a later
// catalog refresh does not bring it back. ErrNotFound if the row does not
// exist.
func (s *Store) ExcludeModel(providerID, name string) error {
	return s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM models WHERE provider_id=? AND name=?`, providerID, name)
		if err != nil {
			return wrapDB(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO model_exclusions(provider_id,name) VALUES(?,?)`, providerID, name); err != nil {
			return wrapDB(err)
		}
		return nil
	})
}

// UnexcludeModel forgets a name's exclusion, so a model the user adds back
// by hand may also be discovered again.
func (s *Store) UnexcludeModel(providerID, name string) error {
	_, err := s.db.Exec(`DELETE FROM model_exclusions WHERE provider_id=? AND name=?`, providerID, name)
	return wrapDB(err)
}

// ModelExclusions lists the model names the user removed from a provider's
// discovered catalog; the fetch merge skips them.
func (s *Store) ModelExclusions(providerID string) (map[string]bool, error) {
	rows, err := s.db.Query(`SELECT name FROM model_exclusions WHERE provider_id=?`, providerID)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, wrapDB(err)
		}
		out[name] = true
	}
	return out, wrapDB(rows.Err())
}

// ClearModels empties one provider's catalog: the rows, the exclusion
// tombstones and the selection all go, and the refresh time is stamped so the
// list stays empty until a manual refresh. A CLI provider keeps its built-in
// default row, as after any catalog replacement. It reports how many model
// rows were removed.
func (s *Store) ClearModels(providerID string) (int, error) {
	var removed int
	err := s.tx(func(tx *sql.Tx) error {
		var kind string
		if err := tx.QueryRow(`SELECT kind FROM providers WHERE id=?`, providerID).Scan(&kind); err != nil {
			return wrapDB(err)
		}
		res, err := tx.Exec(`DELETE FROM models WHERE provider_id=?`, providerID)
		if err != nil {
			return wrapDB(err)
		}
		n, _ := res.RowsAffected()
		removed = int(n)
		if _, err := tx.Exec(`DELETE FROM model_exclusions WHERE provider_id=?`, providerID); err != nil {
			return wrapDB(err)
		}
		if IsCLIKind(kind) {
			if _, err := tx.Exec(insertCLIDefaultSQL, providerID); err != nil {
				return wrapDB(err)
			}
		}
		// The revision moves so a discovery another window started earlier
		// cannot refill the list it just emptied.
		_, err = tx.Exec(`UPDATE providers SET selected_model='', models_refreshed_at=?,
			models_invalidated=0, catalog_revision=catalog_revision+1 WHERE id=?`,
			time.Now().UnixNano(), providerID)
		return wrapDB(err)
	})
	return removed, err
}

// SetModelEnabled toggles one model; ErrNotFound if it does not exist.
func (s *Store) SetModelEnabled(providerID, name string, enabled bool) error {
	res, err := s.db.Exec(`UPDATE models SET enabled=? WHERE provider_id=? AND name=?`, b2i(enabled), providerID, name)
	if err != nil {
		return wrapDB(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetProviderAutoModels turns one provider's model catalog discovery on or
// off; ErrNotFound if the provider does not exist. This is the only write of
// auto_models: SaveProvider keeps the column, so edits, imports and sync
// restores never disturb the user's choice.
func (s *Store) SetProviderAutoModels(providerID string, on bool) error {
	res, err := s.db.Exec(`UPDATE providers SET auto_models=? WHERE id=?`, b2i(on), providerID)
	if err != nil {
		return wrapDB(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SetModelReasoning updates reasoning configuration for one model; ErrNotFound if it does not exist.
// disabled=true forces the model not to use reasoning.
// disabled=false and cfg!=nil sets custom reasoning levels.
// disabled=false and cfg==nil uses auto detection, with autoDefault overriding
// the inferred default level when non-empty.
func (s *Store) SetModelReasoning(providerID, name string, cfg *ReasoningConfig, autoDefault string, disabled bool) error {
	if !disabled && cfg != nil {
		if err := cfg.validate(); err != nil {
			return err
		}
	}
	enabled, levels, def := 0, "", ""
	if disabled {
		enabled = -1
	} else if cfg != nil {
		enabled = 1
		levels = strings.Join(cfg.Levels, ",")
		def = cfg.Default
	} else {
		def = autoDefault
	}
	res, err := s.db.Exec(`UPDATE models SET reasoning_enabled=?, reasoning_levels=?, reasoning_default=? WHERE provider_id=? AND name=?`,
		enabled, levels, def, providerID, name)
	if err != nil {
		return wrapDB(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// Keep the existing settings key so saved provider choices carry over.
const keyDefaultProvider = "default_model.provider"

// DefaultModel returns the preferred provider's explicit model selection.
func (s *Store) DefaultModel() (providerID, name string, ok bool, err error) {
	providerID, selections, err := s.ModelSelections()
	if err != nil {
		return "", "", false, err
	}
	name = selections[providerID]
	if name == "" {
		return "", "", false, nil
	}
	return providerID, name, true, nil
}

// ModelSelections reads the conversation's default provider and every provider's
// explicit model selection in one snapshot.
func (s *Store) ModelSelections() (string, map[string]string, error) {
	rows, err := s.db.Query(`SELECT COALESCE((SELECT value FROM settings WHERE key=?), ''), id, selected_model FROM providers`, keyDefaultProvider)
	if err != nil {
		return "", nil, wrapDB(err)
	}
	defer rows.Close()
	var active string
	selections := make(map[string]string)
	for rows.Next() {
		var id, model string
		if err := rows.Scan(&active, &id, &model); err != nil {
			return "", nil, wrapDB(err)
		}
		if model != "" {
			selections[id] = model
		}
	}
	return active, selections, wrapDB(rows.Err())
}

// SetPreferredProvider saves the provider to use for new conversations.
func (s *Store) SetPreferredProvider(providerID string) error {
	return s.SetSetting(keyDefaultProvider, providerID)
}

// SetProviderModel selects and enables a model within its provider.
func (s *Store) SetProviderModel(providerID, name string) error {
	return s.tx(func(tx *sql.Tx) error {
		return setProviderModel(tx, providerID, name)
	})
}

// SetDefaultModel initializes the preferred provider and its model atomically.
func (s *Store) SetDefaultModel(providerID, name string) error {
	return s.tx(func(tx *sql.Tx) error {
		if err := setProviderModel(tx, providerID, name); err != nil {
			return err
		}
		_, err := tx.Exec(setSettingSQL, keyDefaultProvider, providerID)
		return wrapDB(err)
	})
}

// setProviderModel selects a model and enables it in the same transaction.
func setProviderModel(tx *sql.Tx, providerID, name string) error {
	if _, err := tx.Exec(`UPDATE providers SET selected_model=? WHERE id=?`, name, providerID); err != nil {
		return wrapDB(err)
	}
	_, err := tx.Exec(`UPDATE models SET enabled=1 WHERE provider_id=? AND name=?`, providerID, name)
	return wrapDB(err)
}

// ---- settings ----

const setSettingSQL = `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`

// Setting returns a setting value.
func (s *Store) Setting(key string) (string, bool, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, wrapDB(err)
	}
	return v, true, nil
}

// ReadSettingsFrom reads the requested keys in one query.
func ReadSettingsFrom(s *Store, keys ...string) (map[string]string, error) {
	values := make(map[string]string, len(keys))
	if len(keys) == 0 {
		return values, nil
	}
	args := make([]any, len(keys))
	for i, key := range keys {
		args[i] = key
	}
	query := "SELECT key, value FROM settings WHERE key IN (" + strings.TrimSuffix(strings.Repeat("?,", len(keys)), ",") + ")"
	rows, err := s.db.Query(query, args...)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, wrapDB(err)
		}
		values[key] = value
	}
	return values, wrapDB(rows.Err())
}

// ReadSettings reads an existing store without creating or migrating it.
func ReadSettings(path string, keys ...string) (map[string]string, error) {
	db, err := openReadOnly(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	return ReadSettingsFrom(db, keys...)
}

// SetSetting stores a setting value.
func (s *Store) SetSetting(key, value string) error {
	_, err := s.db.Exec(setSettingSQL, key, value)
	return wrapDB(err)
}

// ---- conversations ----

// Conversation is a chat thread.
type Conversation struct {
	ID           int64
	Title        string
	SessionLabel string
	Created      time.Time
	Updated      time.Time
}

// ConversationSession records one provider-side session created for a
// conversation. ProviderID and ProviderKind locate the CLI that owns it;
// SessionID is the provider's own identifier, used to update its title.
type ConversationSession struct {
	ConversationID int64
	ProviderID     string
	ProviderKind   string
	SessionID      string
	Created        time.Time
}

// StoredMessage is one persisted message. ToolJSON is opaque and stored
// verbatim.
type StoredMessage struct {
	ID        int64
	Role      string
	Text      string
	Reasoning string
	ToolJSON  []byte
	Created   time.Time
}

func checkTitle(t string) error {
	if len(t) > MaxTitleBytes {
		return &LimitError{Field: "title", Size: len(t), Max: MaxTitleBytes}
	}
	return nil
}

// CreateConversation creates an empty conversation.
func (s *Store) CreateConversation(title, sessionLabel string) (Conversation, error) {
	return createConversation(s.db, title, sessionLabel)
}

type executor interface {
	Exec(query string, args ...any) (sql.Result, error)
}

func createConversation(db executor, title, sessionLabel string) (Conversation, error) {
	if err := checkTitle(title); err != nil {
		return Conversation{}, err
	}
	if err := checkTitle(sessionLabel); err != nil {
		return Conversation{}, err
	}
	now := time.Now()
	res, err := db.Exec(`INSERT INTO conversations(title,session_label,created,updated) VALUES(?,?,?,?)`,
		title, sessionLabel, now.UnixNano(), now.UnixNano())
	if err != nil {
		return Conversation{}, wrapDB(err)
	}
	id, err := res.LastInsertId()
	if err != nil {
		return Conversation{}, wrapDB(err)
	}
	return Conversation{ID: id, Title: title, SessionLabel: sessionLabel, Created: toTime(now.UnixNano()), Updated: toTime(now.UnixNano())}, nil
}

// Conversation returns one saved conversation.
func (s *Store) Conversation(id int64) (Conversation, error) {
	var c Conversation
	var created, updated int64
	err := s.db.QueryRow(`SELECT id,title,session_label,created,updated FROM conversations WHERE id=?`, id).
		Scan(&c.ID, &c.Title, &c.SessionLabel, &created, &updated)
	if err != nil {
		return Conversation{}, wrapDB(err)
	}
	c.Created, c.Updated = toTime(created), toTime(updated)
	return c, nil
}

// RenameConversation changes a title without touching Updated.
func (s *Store) RenameConversation(id int64, title string) error {
	if err := checkTitle(title); err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE conversations SET title=? WHERE id=?`, title, id)
	if err != nil {
		return wrapDB(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// AddConversationSession records a provider-side session for a conversation.
// Repeating the same conversation and session is harmless.
func (s *Store) AddConversationSession(conversationID int64, providerID, providerKind, sessionID string) error {
	return addConversationSession(s.db, conversationID, providerID, providerKind, sessionID)
}
func addConversationSession(db executor, conversationID int64, providerID, providerKind, sessionID string) error {
	if strings.TrimSpace(providerKind) == "" || strings.TrimSpace(sessionID) == "" {
		return ErrInvalid
	}
	_, err := db.Exec(`INSERT OR IGNORE INTO conversation_sessions(conversation_id,provider_id,provider_kind,session_id,created) VALUES(?,?,?,?,?)`,
		conversationID, providerID, providerKind, sessionID, time.Now().UnixNano())
	return wrapDB(err)
}

// ConversationSessions lists the provider-side sessions recorded for a
// conversation, oldest first.
func (s *Store) ConversationSessions(conversationID int64) ([]ConversationSession, error) {
	rows, err := s.db.Query(`SELECT conversation_id,provider_id,provider_kind,session_id,created
		FROM conversation_sessions WHERE conversation_id=? ORDER BY created, session_id`, conversationID)
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	var out []ConversationSession
	for rows.Next() {
		var session ConversationSession
		var created int64
		if err := rows.Scan(&session.ConversationID, &session.ProviderID, &session.ProviderKind, &session.SessionID, &created); err != nil {
			return nil, wrapDB(err)
		}
		session.Created = toTime(created)
		out = append(out, session)
	}
	return out, wrapDB(rows.Err())
}

// DeleteConversation removes a conversation and its messages.
func (s *Store) DeleteConversation(id int64) error {
	_, err := s.db.Exec(`DELETE FROM conversations WHERE id=?`, id)
	return wrapDB(err)
}

// DeleteAllConversations clears the whole history.
func (s *Store) DeleteAllConversations() error {
	_, err := s.db.Exec(`DELETE FROM conversations`)
	return wrapDB(err)
}

// Conversations lists conversations, most recently updated first. A non-empty
// query keeps those whose title or any message text contains it as a literal
// substring, using Unicode lowercase matching (strings.ToLower) to match live
// history. limit <= 0 means DefaultListLimit; it is capped at MaxListLimit.
func (s *Store) Conversations(query string, limit int) ([]Conversation, error) {
	return s.ConversationsContext(context.Background(), query, limit)
}

// ConversationsContext lets interactive search cancel a superseded scan.
func (s *Store) ConversationsContext(ctx context.Context, query string, limit int) ([]Conversation, error) {
	if limit <= 0 {
		limit = DefaultListLimit
	}
	if limit > MaxListLimit {
		limit = MaxListLimit
	}
	var rows *sql.Rows
	var err error
	if query == "" {
		rows, err = s.db.QueryContext(ctx, `SELECT id,title,session_label,created,updated FROM conversations
			ORDER BY updated DESC, id DESC LIMIT ?`, limit)
	} else {
		needle := strings.ToLower(query)
		rows, err = s.db.QueryContext(ctx, `SELECT id,title,session_label,created,updated FROM conversations c
			WHERE motty_ai_contains(c.title, ?1) OR EXISTS (
				SELECT 1 FROM messages m WHERE m.conversation_id=c.id AND motty_ai_contains(m.text, ?1))
			ORDER BY updated DESC, id DESC LIMIT ?2`, needle, limit)
	}
	return readConversations(rows, err)
}

func readConversations(rows *sql.Rows, err error) ([]Conversation, error) {
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	var out []Conversation
	for rows.Next() {
		var c Conversation
		var cr, up int64
		if err := rows.Scan(&c.ID, &c.Title, &c.SessionLabel, &cr, &up); err != nil {
			return nil, wrapDB(err)
		}
		c.Created, c.Updated = toTime(cr), toTime(up)
		out = append(out, c)
	}
	return out, wrapDB(rows.Err())
}

// Messages returns a conversation's messages in insertion order.
func (s *Store) Messages(conversationID int64) ([]StoredMessage, error) {
	return readMessages(s.stMsgs.Query(conversationID))
}

func readMessages(rows *sql.Rows, err error) ([]StoredMessage, error) {
	if err != nil {
		return nil, wrapDB(err)
	}
	defer rows.Close()
	var out []StoredMessage
	for rows.Next() {
		var m StoredMessage
		var cr int64
		if err := rows.Scan(&m.ID, &m.Role, &m.Text, &m.Reasoning, &m.ToolJSON, &cr); err != nil {
			return nil, wrapDB(err)
		}
		m.Created = toTime(cr)
		out = append(out, m)
	}
	return out, wrapDB(rows.Err())
}

// VisitConversationHistory visits a saved conversation, or all saved conversations
// when id is zero, in most-recently-updated order. The read transaction keeps the
// list and each conversation's messages on the same snapshot. The visitor must
// not call back into the store and only needs to hold one conversation at a time.
func (s *Store) VisitConversationHistory(id int64, visit func(Conversation, []StoredMessage) error) error {
	return s.tx(func(tx *sql.Tx) error {
		var rows *sql.Rows
		var err error
		if id == 0 {
			rows, err = tx.Query("SELECT id,title,session_label,created,updated FROM conversations ORDER BY updated DESC,id DESC")
		} else {
			rows, err = tx.Query("SELECT id,title,session_label,created,updated FROM conversations WHERE id=?", id)
		}
		conversations, err := readConversations(rows, err)
		if err != nil {
			return err
		}
		if id != 0 && len(conversations) == 0 {
			return ErrNotFound
		}
		query := tx.Stmt(s.stMsgs)
		for _, conversation := range conversations {
			messages, err := readMessages(query.Query(conversation.ID))
			if err != nil {
				return err
			}
			if err := visit(conversation, messages); err != nil {
				return err
			}
		}
		return nil
	})
}

// AppendMessage adds a message and bumps the conversation's Updated time. The
// stored message (with ID and Created filled in) is returned.
func (s *Store) AppendMessage(conversationID int64, m StoredMessage) (StoredMessage, error) {
	if conversationID <= 0 {
		return StoredMessage{}, ErrNotFound
	}
	_, saved, err := s.AppendTurn(Conversation{ID: conversationID}, []StoredMessage{m}, nil)
	if err != nil {
		return StoredMessage{}, err
	}
	return saved[0], nil
}

// AppendTurn records a completed turn atomically, including the initial
// conversation and any new provider sessions. ID zero starts a conversation.
// Returned messages are in input order and include their assigned IDs.
func (s *Store) AppendTurn(c Conversation, messages []StoredMessage, sessions []ConversationSession) (Conversation, []StoredMessage, error) {
	for _, m := range messages {
		for _, f := range []struct {
			name string
			n    int
		}{{"text", len(m.Text)}, {"reasoning", len(m.Reasoning)}, {"tool json", len(m.ToolJSON)}} {
			if f.n > MaxTextBytes {
				return Conversation{}, nil, &LimitError{Field: f.name, Size: f.n, Max: MaxTextBytes}
			}
		}
	}
	saved := slices.Clone(messages)
	err := s.tx(func(tx *sql.Tx) error {
		var err error
		if c.ID == 0 {
			c, err = createConversation(tx, c.Title, c.SessionLabel)
			if err != nil {
				return err
			}
		}
		for _, session := range sessions {
			if err := addConversationSession(tx, c.ID, session.ProviderID, session.ProviderKind, session.SessionID); err != nil {
				return err
			}
		}
		if len(saved) == 0 {
			return nil
		}
		now := time.Now().UnixNano()
		res, err := tx.Stmt(s.stBump).Exec(now, c.ID)
		if err != nil {
			return wrapDB(err)
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return ErrNotFound
		}
		c.Updated = toTime(now)
		stmt := tx.Stmt(s.stAppend)
		for i := range saved {
			m := &saved[i]
			var tj any
			if m.ToolJSON != nil {
				tj = m.ToolJSON
			}
			res, err = stmt.Exec(c.ID, m.Role, m.Text, m.Reasoning, tj, now)
			if err != nil {
				return wrapDB(err)
			}
			m.ID, err = res.LastInsertId()
			if err != nil {
				return wrapDB(err)
			}
			m.Created = c.Updated
		}
		return nil
	})
	if err != nil {
		return Conversation{}, nil, err
	}
	return c, saved, nil
}

// DeleteMessagesFrom removes messageID and every later message of the
// conversation, in insertion order. It bumps the conversation's Updated time
// when anything was removed and returns how many messages left. An absent
// conversation or a message ID past the newest message removes nothing and is
// not an error, so a retried truncation is harmless.
func (s *Store) DeleteMessagesFrom(conversationID, messageID int64) (int64, error) {
	if conversationID <= 0 || messageID <= 0 {
		return 0, ErrInvalid
	}
	var deleted int64
	err := s.tx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`DELETE FROM messages WHERE conversation_id=? AND id>=?`, conversationID, messageID)
		if err != nil {
			return wrapDB(err)
		}
		deleted, err = res.RowsAffected()
		if err != nil {
			return wrapDB(err)
		}
		if deleted == 0 {
			return nil
		}
		now := time.Now().UnixNano()
		if _, err := tx.Stmt(s.stBump).Exec(now, conversationID); err != nil {
			return wrapDB(err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}
