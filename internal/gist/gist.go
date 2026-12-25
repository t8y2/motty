// Package gist keeps the encrypted backup in one file of a secret GitHub Gist
// or Gitee snippet, through their REST APIs: test the token, upload, and
// download. A snippet is text, so the sealed bytes are stored base64-encoded.
// GitHub's own revision history supplies older versions; Gitee keeps only the
// current backup. It does not delete files of the snippet.
package gist

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"motty/internal/cloudsync"
)

// Provider is the service that holds the snippet.
type Provider uint8

const (
	// GitHub is api.github.com and GitHub Enterprise.
	GitHub Provider = iota
	// Gitee is gitee.com.
	Gitee
)

// String names the provider in the settings state and messages.
func (provider Provider) String() string {
	if provider == Gitee {
		return "Gitee"
	}
	return "GitHub"
}

// Config says where the backup is and who may touch it.
type Config struct {
	// Provider is the service; the zero value is GitHub.
	Provider Provider
	// Token is a personal access token that may read and write snippets (a
	// fine-grained token with the Gists permission, or a classic one with the
	// gist scope), and nothing else.
	Token string
	// GitHubCLI takes the token from the GitHub CLI (`gh auth token`) instead
	// of Token, which must then be empty. It is read for every operation and
	// never kept. GitHub only; Gitee has no CLI.
	GitHubCLI bool
	// ID is the snippet that holds the backup; empty means none exists yet and
	// the first Put creates a secret one (see Client.ID).
	ID string
	// File is the file in the snippet.
	File string
	// APIBase overrides the provider's default, for GitHub Enterprise and tests.
	// https:// only, except for a loopback address.
	APIBase string
}

// DefaultFile is the file name used when the user gives none.
const DefaultFile = "motty-backup.mottybak.b64"

// DefaultAPIBase is where GitHub's gists live.
const DefaultAPIBase = "https://api.github.com"

// GiteeAPIBase is where Gitee's snippets live.
const GiteeAPIBase = "https://gitee.com/api/v5"

// DefaultAPIBaseFor is the provider's public API address.
func DefaultAPIBaseFor(provider Provider) string {
	if provider == Gitee {
		return GiteeAPIBase
	}
	return DefaultAPIBase
}

// MaxFileBytes is the historic 1 MB limit for a gist or snippet file. GitHub and
// Gitee both take larger files; when the API answers a truncated file, Get reads
// it back from its raw URL instead.
const MaxFileBytes = 1_000_000

// maxRawBytes bounds what one raw download may hold in memory.
const maxRawBytes = 100 << 20

// Client talks to one snippet.
type Client struct {
	config Config
	base   *url.URL
	http   *http.Client
}

var _ cloudsync.Store = (*Client)(nil)

// New checks the configuration. A nil http client does not follow redirects to
// another host. The caller controls the request deadline through its context.
func New(config Config, client *http.Client) (*Client, error) {
	if config.Provider != GitHub && config.Provider != Gitee {
		return nil, errors.New("gist: unknown provider")
	}
	if strings.TrimSpace(config.APIBase) == "" {
		config.APIBase = DefaultAPIBaseFor(config.Provider)
	}
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(config.APIBase), "/"))
	if err != nil || base.Host == "" || base.User != nil {
		return nil, fmt.Errorf("gist: %q is not a server address", config.APIBase)
	}
	if err := cloudsync.CheckAddress(base, false); err != nil {
		if errors.Is(err, cloudsync.ErrInsecure) {
			return nil, err
		}
		return nil, fmt.Errorf("gist: %q is not an http or https address", config.APIBase)
	}
	config.Token = strings.TrimSpace(config.Token)
	switch {
	case config.GitHubCLI && config.Provider != GitHub:
		return nil, errors.New("gist: only GitHub has a command-line login")
	case config.GitHubCLI && config.Token != "":
		return nil, errors.New("gist: give an access token or the GitHub CLI, not both")
	case !config.GitHubCLI && (config.Token == "" || strings.ContainsAny(config.Token, " \r\n\x00")):
		return nil, errors.New("gist: an access token is required")
	}
	config.ID = strings.TrimSpace(config.ID)
	if config.ID != "" && !validID(config.Provider, config.ID) {
		return nil, errors.New("gist: that is not a snippet id")
	}
	config.File = strings.TrimSpace(config.File)
	if config.File == "" {
		config.File = DefaultFile
	}
	if strings.ContainsAny(config.File, "/\\\x00\r\n") {
		return nil, errors.New("gist: a snippet file name cannot contain a slash")
	}
	return &Client{config: config, base: base, http: cloudsync.HTTPClient(client, false)}, nil
}

// ID is the snippet the backup is in. It is empty until the first Put created one.
func (client *Client) ID() string { return client.config.ID }

// validID keeps the id one path segment. GitHub ids are hex; Gitee's are
// alphanumeric, sometimes with a dash or underscore.
func validID(provider Provider, id string) bool {
	if provider != Gitee {
		return strings.Trim(id, "0123456789abcdefABCDEF") == ""
	}
	if id == "" || len(id) > 128 {
		return false
	}
	for _, char := range id {
		if char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' ||
			char >= '0' && char <= '9' || char == '-' || char == '_' {
			continue
		}
		return false
	}
	return true
}

// token is the credential for one operation: the configured token, or the one
// the GitHub CLI holds for the API's host right now.
func (client *Client) token(ctx context.Context) (string, error) {
	if !client.config.GitHubCLI {
		return client.config.Token, nil
	}
	return readCLIToken(ctx, CLIHost(client.base.String()))
}

func (client *Client) do(ctx context.Context, token, method, route string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	target := client.base.String() + route
	if client.config.Provider == Gitee {
		// Gitee API v5 takes the token as a query parameter rather than an
		// Authorization header.
		parsed, err := url.Parse(target)
		if err != nil {
			return nil, err
		}
		query := parsed.Query()
		query.Set("access_token", token)
		parsed.RawQuery = query.Encode()
		target = parsed.String()
	}
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	if client.config.Provider == GitHub {
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Accept", "application/vnd.github+json")
		request.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	} else {
		request.Header.Set("Accept", "application/json")
	}
	request.Header.Set("User-Agent", "motty")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return client.http.Do(request)
}

// gistFile is one file of a snippet.
type gistFile struct {
	Content   string `json:"content"`
	Truncated bool   `json:"truncated"`
	Size      int64  `json:"size"`
	RawURL    string `json:"raw_url"`
}

// gistFiles accepts both GitHub's object and Gitee's JSON-encoded string.
type gistFiles map[string]gistFile

func (files *gistFiles) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil
	}
	if data[0] == '"' {
		var encoded string
		if err := json.Unmarshal(data, &encoded); err != nil {
			return err
		}
		data = bytes.TrimSpace([]byte(encoded))
		if len(data) == 0 || bytes.Equal(data, []byte("null")) {
			return nil
		}
	}
	var parsed map[string]gistFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	*files = parsed
	return nil
}

// gistHistoryEntry is one revision GitHub lists in a snippet's history.
type gistHistoryEntry struct {
	Version     string `json:"version"`
	CommittedAt string `json:"committed_at"`
}

// gistHistory accepts GitHub's array and Gitee's opaque string.
type gistHistory []gistHistoryEntry

func (history *gistHistory) UnmarshalJSON(data []byte) error {
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil
	}
	if data[0] == '"' {
		var encoded string
		if err := json.Unmarshal(data, &encoded); err != nil {
			return err
		}
		data = bytes.TrimSpace([]byte(encoded))
		if len(data) == 0 || data[0] != '[' {
			// Gitee documents history as a string, and its commit history is a
			// different resource; the content hash identifies the revision.
			return nil
		}
	}
	if data[0] != '[' {
		return nil
	}
	var parsed []gistHistoryEntry
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}
	*history = parsed
	return nil
}

// apiGist is the part of a snippet the program reads.
type apiGist struct {
	ID        string      `json:"id"`
	UpdatedAt string      `json:"updated_at"`
	History   gistHistory `json:"history"`
	Files     gistFiles   `json:"files"`
	Truncated bool        `json:"truncated"`
}

func contentTag(content string) string {
	sum := sha256.Sum256([]byte(content))
	return "sha256:" + hex.EncodeToString(sum[:])
}

// tagFor names the revision an upload condition compares with. GitHub names
// the snippet's newest commit, which changes only when a file changes. Gitee
// has no revision field, so the content itself names it.
func (client *Client) tagFor(g apiGist, content string) string {
	if client.config.Provider == GitHub {
		if len(g.History) > 0 && g.History[0].Version != "" {
			return g.History[0].Version
		}
		return g.UpdatedAt
	}
	return contentTag(content)
}

// failure turns an error response into an error, with the service's own message.
func failure(provider Provider, response *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))
	var parsed struct {
		Message string `json:"message"`
	}
	message := response.Status
	if json.Unmarshal(data, &parsed) == nil && parsed.Message != "" {
		message = fmt.Sprintf("%d %s", response.StatusCode, strings.Join(strings.Fields(parsed.Message), " "))
	}
	switch {
	case response.StatusCode == http.StatusUnauthorized:
		return fmt.Errorf("%w (%s)", cloudsync.ErrUnauthorized, message)
	case provider == GitHub && response.StatusCode == http.StatusForbidden && response.Header.Get("X-RateLimit-Remaining") == "0":
		return fmt.Errorf("gist: GitHub's rate limit is used up, try again later (%s)", message)
	case response.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w (%s)", cloudsync.ErrUnauthorized, message)
	}
	return fmt.Errorf("gist: %s answered %s", provider, message)
}

// decodeGist accepts both GitHub's object and Gitee's one-element array.
func decodeGist(reader io.Reader) (apiGist, error) {
	return decodeGistLimit(reader, maxRawBytes)
}

// decodeGistLimit reads one answer, refusing it rather than silently decoding
// a truncated one when it is past limit.
func decodeGistLimit(reader io.Reader, limit int64) (apiGist, error) {
	data, err := io.ReadAll(io.LimitReader(reader, limit+1))
	if err != nil {
		return apiGist{}, err
	}
	if int64(len(data)) > limit {
		return apiGist{}, cloudsync.ErrTooLarge
	}
	data = bytes.TrimSpace(data)
	if len(data) > 0 && data[0] == '[' {
		var list []apiGist
		if err := json.Unmarshal(data, &list); err != nil {
			return apiGist{}, err
		}
		if len(list) == 0 {
			return apiGist{}, errors.New("the answer did not include the snippet")
		}
		return list[0], nil
	}
	var g apiGist
	if err := json.Unmarshal(data, &g); err != nil {
		return apiGist{}, err
	}
	return g, nil
}

// fetch reads the snippet. found is false when it does not exist.
func (client *Client) fetch(ctx context.Context, token string) (g apiGist, found bool, err error) {
	response, err := client.do(ctx, token, http.MethodGet, "/gists/"+client.config.ID, nil)
	if err != nil {
		return g, false, err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return g, false, nil
	case response.StatusCode != http.StatusOK:
		return g, false, failure(client.config.Provider, response)
	}
	g, err = decodeGist(response.Body)
	if err != nil {
		return g, false, fmt.Errorf("gist: the answer could not be read: %w", err)
	}
	return g, true, nil
}

// commits lists the snippet's revisions without reading any file's content.
func (client *Client) commits(ctx context.Context, token string) ([]gistHistoryEntry, error) {
	response, err := client.do(ctx, token, http.MethodGet, "/gists/"+client.config.ID+"/commits?per_page=50", nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, failure(client.config.Provider, response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRawBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxRawBytes {
		return nil, cloudsync.ErrTooLarge
	}
	var commits []gistHistoryEntry
	if err := json.Unmarshal(data, &commits); err != nil {
		return nil, fmt.Errorf("gist: the history could not be read: %w", err)
	}
	return commits, nil
}

// Test checks the token. With a snippet id it also checks that the snippet is there.
func (client *Client) Test(ctx context.Context) error {
	token, err := client.token(ctx)
	if err != nil {
		return err
	}
	if client.config.ID != "" {
		_, found, err := client.fetch(ctx, token)
		if err == nil && !found {
			return errors.New("gist: that snippet was not found with this token")
		}
		return err
	}
	response, err := client.do(ctx, token, http.MethodGet, "/gists?per_page=1", nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return failure(client.config.Provider, response)
	}
	return nil
}

// Get downloads the backup. The tag identifies this revision of the snippet.
func (client *Client) Get(ctx context.Context) (data []byte, tag string, err error) {
	if client.config.ID == "" {
		return nil, "", cloudsync.ErrNotFound
	}
	token, err := client.token(ctx)
	if err != nil {
		return nil, "", err
	}
	g, found, err := client.fetch(ctx, token)
	if err != nil {
		return nil, "", err
	}
	file, has := g.Files[client.config.File]
	if !found || !has {
		return nil, "", cloudsync.ErrNotFound
	}
	var content string
	if data, content, err = client.readFile(ctx, g, file); err != nil {
		return nil, "", err
	}
	return data, client.tagFor(g, content), nil
}

// readFile decodes one file of the snippet, reading it back through its raw URL
// when the API truncated it. content is the base64 text as stored.
func (client *Client) readFile(ctx context.Context, g apiGist, file gistFile) (data []byte, content string, err error) {
	content = file.Content
	if file.Truncated || g.Truncated && content == "" {
		if content, err = client.raw(ctx, file); err != nil {
			return nil, "", err
		}
	}
	data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(content))
	if err != nil {
		return nil, content, errors.New("gist: the file is not a Motty backup")
	}
	return data, content, nil
}

// raw downloads a file the API truncated, from the raw URL it names, which holds
// the whole file. For GitHub, the URL is a secret address on the file host, so
// the token is not sent with it. For Gitee, the token is sent as a query parameter
// when accessing Gitee's own domain.
func (client *Client) raw(ctx context.Context, file gistFile) (string, error) {
	if file.RawURL == "" {
		return "", cloudsync.ErrTooLarge
	}
	target, err := url.Parse(file.RawURL)
	if err != nil || target.Host == "" || target.User != nil {
		return "", errors.New("gist: the file's raw address is not valid")
	}
	if err := cloudsync.CheckAddress(target, false); err != nil {
		return "", err
	}
	if client.config.Provider == Gitee && target.Query().Get("access_token") == "" && (target.Host == client.base.Host || target.Host == "gitee.com") {
		token, _ := client.token(ctx)
		if token != "" {
			query := target.Query()
			query.Set("access_token", token)
			target.RawQuery = query.Encode()
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("User-Agent", "motty")
	response, err := client.http.Do(request)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", failure(client.config.Provider, response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRawBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxRawBytes {
		return "", cloudsync.ErrTooLarge
	}
	if file.Size > 0 && int64(len(data)) != file.Size {
		return "", fmt.Errorf("gist: the file came back %d bytes, the snippet says %d", len(data), file.Size)
	}
	return string(data), nil
}

// Put uploads the backup, creating a secret snippet when there is none. It is
// first read: it must still be at the revision previous names, or, when previous
// is empty, must not hold the file yet (cloudsync.ErrChanged otherwise). The API has no conditional update,
// so another computer that saves between that read and the PATCH is not
// noticed; the window is one round trip.
func (client *Client) Put(ctx context.Context, data []byte, previous string) (tag string, err error) {
	token, err := client.token(ctx)
	if err != nil {
		return "", err
	}
	content := base64.StdEncoding.EncodeToString(data)
	if len(content) > maxRawBytes {
		return "", cloudsync.ErrTooLarge
	}
	files := map[string]map[string]string{client.config.File: {"content": content}}
	method, route := http.MethodPatch, "/gists/"+client.config.ID
	var body any = map[string]any{"files": files}
	if client.config.ID == "" {
		method, route = http.MethodPost, "/gists"
		body = map[string]any{"description": "Motty encrypted backup", "public": false, "files": files}
	} else {
		if client.config.Provider == Gitee {
			body = map[string]any{"description": "Motty encrypted backup", "files": files}
		}
		switch {
		case client.config.Provider == GitHub && previous != "":
			// The newest snippet commit is the revision without reading the
			// backup's inline content.
			commits, err := client.commits(ctx, token)
			if err != nil {
				return "", err
			}
			if len(commits) == 0 || commits[0].Version != previous {
				return "", cloudsync.ErrChanged
			}
		case client.config.Provider == GitHub:
			// Creating the backup still needs to know whether a file with that
			// name is already there; other files in the snippet do not matter.
			g, found, err := client.fetch(ctx, token)
			if err != nil {
				return "", err
			}
			if found {
				if _, has := g.Files[client.config.File]; has {
					return "", cloudsync.ErrChanged
				}
			}
		default:
			g, found, err := client.fetch(ctx, token)
			if err != nil {
				return "", err
			}
			file, has := g.Files[client.config.File]
			if found && has {
				var current string
				if _, current, err = client.readFile(ctx, g, file); err != nil {
					return "", err
				}
				tag = contentTag(current)
			}
			if previous != "" && (!found || tag != previous) || previous == "" && found && has {
				return "", cloudsync.ErrChanged
			}
		}
	}
	response, err := client.do(ctx, token, method, route, body)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		return "", failure(client.config.Provider, response)
	}
	g, err := decodeGist(response.Body)
	if err != nil {
		return "", fmt.Errorf("gist: the answer could not be read: %w", err)
	}
	if client.config.ID == "" {
		client.config.ID = g.ID
	}
	return client.tagFor(g, content), nil
}
