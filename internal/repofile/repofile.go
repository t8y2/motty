// Package repofile keeps the encrypted backup as one file of a repository on a
// git service — Gitea (also Forgejo and Gogs, which share its API), GitLab or
// CNB — test the token, upload and download. Gitea and GitLab are reached
// through their REST API; CNB's has no call that makes a commit, so it is reached
// through git's own HTTP protocol (package gitsmart). Every upload is a commit,
// so the repository's history keeps the earlier versions of the backup. Gitea
// and GitLab list and restore those commits directly; CNB exposes no history
// here, and every fetch would download the whole HEAD tree, so it lists only
// the current backup.
package repofile

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"

	"motty/internal/cloudsync"
	"motty/internal/gitsmart"
)

// Provider is the service that holds the repository.
type Provider uint8

const (
	// Gitea is Gitea, Forgejo and Gogs: the GitHub-shaped contents API under
	// /api/v1.
	Gitea Provider = iota
	// GitLab is GitLab: the repository files API under /api/v4.
	GitLab
	// CNB is Cloud Native Build (cnb.cool): the repository is read and a commit
	// pushed over git's smart HTTP protocol, with the access token as the
	// password of the user "cnb".
	CNB
)

// String names the provider in the settings state and messages.
func (provider Provider) String() string {
	switch provider {
	case GitLab:
		return "GitLab"
	case CNB:
		return "CNB"
	}
	return "Gitea"
}

// Config says where the backup is and who may touch it.
type Config struct {
	// Provider is the service; the zero value is Gitea.
	Provider Provider
	// Server is where the service runs, as the user visits it: https://git.example.com;
	// the API address is made from it with the provider's prefix. A user who pasted
	// the API address itself loses that prefix harmlessly.
	Server string
	// Token is a personal access token that may read and write the repository (Gitea:
	// the write:repository scope; GitLab: write_repository; CNB: repo-code:rw), and
	// nothing else.
	Token string
	// Repository names it: owner/name on Gitea, or on GitLab and CNB the full path
	// (group/subgroup/name; GitLab also takes the numeric id).
	Repository string
	// Branch is the one the file lives on; empty is the repository's default branch.
	Branch string
	// Path is the file in the repository; empty is DefaultPath.
	Path string
	// AllowInsecureHTTP lets the server be reached over plain HTTP away from loopback.
	AllowInsecureHTTP bool
}

// DefaultPath is the file in the repository used when the user gives none.
const DefaultPath = "motty/backup.mottybak"

// CommitMessage is the message of the commit every upload makes.
const CommitMessage = "Motty encrypted backup"

// maxRawBytes bounds what one download may hold in memory.
const maxRawBytes = 100 << 20

// ErrNotServer says the server is not an address; ErrNotRepository that the
// repository is not in the owner/name form.
var (
	ErrNotServer     = errors.New("repofile: that is not a server address")
	ErrNotRepository = errors.New("repofile: that is not a repository (owner/name)")
)

// Client talks to one file of one repository.
type Client struct {
	config Config
	base   *url.URL
	http   *http.Client
	// smart reaches a CNB repository; nil for the other providers.
	smart *gitsmart.Repo
	// branchName is the branch to use: the configured one, or the repository's
	// default branch once it has been looked up.
	mu         sync.Mutex
	branchName string
}

var _ cloudsync.Store = (*Client)(nil)

var nameSegment = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// New checks the configuration. A nil http client does not follow redirects to
// another host. The caller controls the request deadline through its context.
func New(config Config, client *http.Client) (*Client, error) {
	if config.Provider != Gitea && config.Provider != GitLab && config.Provider != CNB {
		return nil, errors.New("repofile: unknown provider")
	}
	config.Token = strings.TrimSpace(config.Token)
	if config.Token == "" || strings.ContainsAny(config.Token, " \r\n\t\x00") {
		return nil, errors.New("repofile: an access token is required")
	}
	server := strings.TrimRight(strings.TrimSpace(config.Server), "/")
	server = strings.TrimSuffix(server, apiPrefix(config.Provider)) // the API address was pasted
	if server == "" {
		server = DefaultServerFor(config.Provider)
	}
	base, err := url.Parse(server)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, fmt.Errorf("%w: %q", ErrNotServer, config.Server)
	}
	if err := cloudsync.CheckAddress(base, config.AllowInsecureHTTP); err != nil {
		if errors.Is(err, cloudsync.ErrInsecure) {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %q", ErrNotServer, config.Server)
	}
	config.Repository = strings.TrimSpace(config.Repository)
	if err := validRepository(config.Provider, config.Repository); err != nil {
		return nil, err
	}
	config.Branch = strings.TrimSpace(config.Branch)
	if strings.ContainsAny(config.Branch, "\\\x00\r\n") || len(config.Branch) > 255 ||
		strings.HasPrefix(config.Branch, "/") || strings.HasSuffix(config.Branch, "/") || strings.Contains(config.Branch, "//") || strings.Contains(config.Branch, "..") {
		return nil, errors.New("repofile: that is not a branch name")
	}
	config.Path = strings.Trim(strings.TrimSpace(config.Path), "/")
	if config.Path == "" {
		config.Path = DefaultPath
	}
	if strings.ContainsAny(config.Path, "\x00\r\n") {
		return nil, errors.New("repofile: that is not a file path")
	}
	branch := config.Branch
	repo := &Client{config: config, base: base, http: cloudsync.HTTPClient(client, config.AllowInsecureHTTP), branchName: branch}
	if config.Provider == CNB {
		address := *base
		address.Path = strings.TrimRight(address.Path, "/") + "/" + config.Repository
		repo.smart = &gitsmart.Repo{URL: &address, User: cnbUser, Token: config.Token, HTTP: repo.http, Agent: "motty"}
	}
	return repo, nil
}

// DefaultServerFor is the provider's public service.
func DefaultServerFor(provider Provider) string {
	switch provider {
	case GitLab:
		return "https://gitlab.com"
	case CNB:
		return "https://cnb.cool"
	}
	return "https://gitea.com"
}

// apiPrefix is the path the provider's API lives under, on base.
func apiPrefix(provider Provider) string {
	switch provider {
	case GitLab:
		return "/api/v4"
	case CNB:
		return "" // not a REST service
	}
	return "/api/v1"
}

// validRepository keeps the repository to path segments a git service accepts,
// so it can go into the API route as it is: name segments only, on Gitea
// exactly owner and name, and on CNB at least an organization and a name.
func validRepository(provider Provider, repository string) error {
	segments := strings.Split(repository, "/")
	for _, segment := range segments {
		if !nameSegment.MatchString(segment) {
			return fmt.Errorf("%w: %q", ErrNotRepository, repository)
		}
	}
	if provider == Gitea && len(segments) != 2 || provider == CNB && len(segments) < 2 {
		return fmt.Errorf("%w: %q", ErrNotRepository, repository)
	}
	return nil
}

// encodePath escapes a path in the repository for a route that takes it as one
// segment (GitLab: the slash becomes %2F); Gitea's routes keep the slashes and
// escape each segment.
func encodePath(provider Provider, path string) string {
	if provider == GitLab {
		return url.PathEscape(path)
	}
	segments := strings.Split(path, "/")
	for index, segment := range segments {
		segments[index] = url.PathEscape(segment)
	}
	return strings.Join(segments, "/")
}

func (client *Client) do(ctx context.Context, method, route string, body any) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(encoded)
	}
	target := client.base.String() + apiPrefix(client.config.Provider) + route
	request, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return nil, err
	}
	if client.config.Provider == GitLab {
		request.Header.Set("Authorization", "Bearer "+client.config.Token)
	} else {
		// Gitea takes the token after the word "token", not "Bearer".
		request.Header.Set("Authorization", "token "+client.config.Token)
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", "motty")
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return client.http.Do(request)
}

// failure turns an error response into an error, with the service's own message.
func (client *Client) failure(response *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))
	var parsed struct {
		Message string `json:"message"`
	}
	message := response.Status
	if json.Unmarshal(data, &parsed) == nil && parsed.Message != "" {
		message = fmt.Sprintf("%d %s", response.StatusCode, strings.Join(strings.Fields(parsed.Message), " "))
	}
	switch {
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return fmt.Errorf("%w (%s)", cloudsync.ErrUnauthorized, message)
	}
	return fmt.Errorf("repofile: %s answered %s", client.config.Provider, message)
}

// conflict says whether a refused write means the file is not what this
// computer last saw: the status codes the services answer a stale update or a
// file that exists with, and the words they put in it.
func conflict(status int, message string) bool {
	switch status {
	case http.StatusConflict, http.StatusUnprocessableEntity:
		return true
	case http.StatusBadRequest:
		return strings.Contains(strings.ToLower(message), "sha") || strings.Contains(strings.ToLower(message), "changed") ||
			strings.Contains(strings.ToLower(message), "already exist")
	}
	return false
}

// refused is failure for a write that was refused: when it comes down to the
// file having changed, it is cloudsync.ErrChanged; otherwise the service's words.
func (client *Client) refused(response *http.Response) error {
	data, _ := io.ReadAll(io.LimitReader(response.Body, 8<<10))
	var parsed struct {
		Message string `json:"message"`
	}
	message := ""
	if json.Unmarshal(data, &parsed) == nil {
		message = parsed.Message
	}
	if conflict(response.StatusCode, message) {
		return fmt.Errorf("%w (%s)", cloudsync.ErrChanged, strings.Join(strings.Fields(message), " "))
	}
	response.Body = io.NopCloser(bytes.NewReader(data))
	return client.failure(response)
}

// file is the part of the file's description the program reads.
type file struct {
	// Content is base64.
	Content string `json:"content"`
	// SHA is the blob the file is at this revision (Gitea).
	SHA string `json:"sha"`
	// LastCommitID is the last commit that touched the file (GitLab).
	LastCommitID string `json:"last_commit_id"`
	Size         int64  `json:"size"`
}

func (f file) tag(provider Provider) string {
	if provider == GitLab {
		return f.LastCommitID
	}
	return f.SHA
}

// repository is the part of the project's description the program reads.
type repository struct {
	DefaultBranch string `json:"default_branch"`
}

// projectRoute is the route of the project: owner and name on Gitea, the
// URL-encoded path or the id on GitLab.
func (client *Client) projectRoute() string {
	if client.config.Provider == GitLab {
		return "/projects/" + url.PathEscape(client.config.Repository)
	}
	return "/repos/" + encodePath(Gitea, client.config.Repository)
}

// fileRoute is the route of a file under the project's API.
func (client *Client) fileRoute(filePath string) string {
	if client.config.Provider == GitLab {
		return client.projectRoute() + "/repository/files/" + encodePath(GitLab, filePath)
	}
	return client.projectRoute() + "/contents/" + encodePath(Gitea, filePath)
}

// branch is the branch to use: the configured one, or the repository's default
// branch, looked up once per client and kept.
func (client *Client) branch(ctx context.Context) (string, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.branchName != "" {
		return client.branchName, nil
	}
	response, err := client.do(ctx, http.MethodGet, client.projectRoute(), nil)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return "", fmt.Errorf("repofile: the repository %s was not found with this token", client.config.Repository)
	case response.StatusCode != http.StatusOK:
		return "", client.failure(response)
	}
	var repo repository
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&repo); err != nil {
		return "", fmt.Errorf("repofile: the answer could not be read: %w", err)
	}
	if client.branchName = strings.TrimSpace(repo.DefaultBranch); client.branchName == "" {
		return "", fmt.Errorf("repofile: %s did not say which branch is the default", client.config.Provider)
	}
	return client.branchName, nil
}

// ResolvedBranch returns the branch used by Get, including a missing file.
// It never queries the repository or follows a change of default branch.
func (client *Client) ResolvedBranch() string {
	client.mu.Lock()
	defer client.mu.Unlock()
	return client.branchName
}

// Test checks that the service answers, accepts the token and knows the
// repository. A file that is not there yet is fine.
func (client *Client) Test(ctx context.Context) error {
	if client.smart != nil {
		return client.cnbTest(ctx)
	}
	_, err := client.branch(ctx)
	return err
}

// Get downloads the backup. The tag identifies this revision of the file.
func (client *Client) Get(ctx context.Context) (data []byte, tag string, err error) {
	if client.smart != nil {
		return client.cnbGet(ctx)
	}
	return client.getPath(ctx, client.config.Path)
}

// getPath downloads one file of the repository at the branch.
func (client *Client) getPath(ctx context.Context, filePath string) (data []byte, tag string, err error) {
	branch, err := client.branch(ctx)
	if err != nil {
		return nil, "", err
	}
	return client.getPathAt(ctx, filePath, branch)
}

// getPathAt downloads one file at a branch or commit.
func (client *Client) getPathAt(ctx context.Context, filePath, ref string) (data []byte, tag string, err error) {
	response, err := client.do(ctx, http.MethodGet, client.fileRoute(filePath)+"?ref="+url.QueryEscape(ref), nil)
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, "", cloudsync.ErrNotFound
	case response.StatusCode != http.StatusOK:
		return nil, "", client.failure(response)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, maxRawBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(body) > maxRawBytes {
		return nil, "", cloudsync.ErrTooLarge
	}
	if bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) {
		// The path is a directory in that repository.
		return nil, "", errors.New("repofile: that path is a folder, not the file")
	}
	var f file
	if err := json.Unmarshal(body, &f); err != nil {
		return nil, "", fmt.Errorf("repofile: the answer could not be read: %w", err)
	}
	if tag = f.tag(client.config.Provider); tag == "" {
		return nil, "", errors.New("repofile: the answer did not say which revision the file is")
	}
	if f.Content == "" && f.Size > 0 {
		// Gitea leaves the content out of files above its blob limit; the raw
		// route has the whole file.
		if f.Content, err = client.raw(ctx, ref, filePath); err != nil {
			return nil, "", err
		}
	}
	if data, err = base64.StdEncoding.DecodeString(strings.TrimSpace(f.Content)); err != nil {
		return nil, "", errors.New("repofile: the file is not a Motty backup")
	}
	if f.Size > 0 && int64(len(data)) != f.Size {
		return nil, "", fmt.Errorf("repofile: the file came back %d bytes, the service says %d", len(data), f.Size)
	}
	return data, tag, nil
}

// raw downloads the file as it is, from the route that serves it whole.
func (client *Client) raw(ctx context.Context, branch, filePath string) (string, error) {
	route := client.projectRoute() + "/raw/" + encodePath(client.config.Provider, filePath) + "?ref=" + url.QueryEscape(branch)
	response, err := client.do(ctx, http.MethodGet, route, nil)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return "", client.failure(response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRawBytes+1))
	if err != nil {
		return "", err
	}
	if len(data) > maxRawBytes {
		return "", cloudsync.ErrTooLarge
	}
	return base64.StdEncoding.EncodeToString(data), nil
}

// Put uploads the backup as a commit, creating the file when there is none. It
// is first read: the file must still be at the revision previous names, or,
// when previous is empty, must not exist (cloudsync.ErrChanged otherwise). The
// commit then carries that revision too, so a write that lands between the read
// and the commit is refused by the service and is ErrChanged as well.
func (client *Client) Put(ctx context.Context, data []byte, previous string) (tag string, err error) {
	if client.smart != nil {
		return client.cnbPut(ctx, data, previous)
	}
	branch, err := client.branch(ctx)
	if err != nil {
		return "", err
	}
	content := base64.StdEncoding.EncodeToString(data)
	if len(content) > maxRawBytes {
		return "", cloudsync.ErrTooLarge
	}
	_, currentTag, err := client.getPath(ctx, client.config.Path)
	if err != nil && !errors.Is(err, cloudsync.ErrNotFound) {
		return "", err
	}
	switch {
	case err != nil && previous != "":
		// It existed when this computer saw it, and is gone now: someone
		// removed it, which is a change this upload must not undo.
		return "", cloudsync.ErrChanged
	case err == nil && currentTag != previous:
		return "", cloudsync.ErrChanged
	}
	method, route := http.MethodPost, client.fileRoute(client.config.Path)
	body := map[string]any{"branch": branch, "content": content, "commit_message": CommitMessage}
	if client.config.Provider == GitLab {
		body["encoding"] = "base64"
	}
	if err == nil {
		method = http.MethodPut
		// The commit carries the revision the read named, so the service
		// itself refuses a write that landed since: Gitea wants the blob the
		// update replaces as sha, GitLab the commit that last touched the file
		// as last_commit_id.
		if client.config.Provider == GitLab {
			body["last_commit_id"] = currentTag
		} else {
			body["sha"] = currentTag
		}
	}
	response, err := client.do(ctx, method, route, body)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		return "", client.refused(response)
	}
	// Gitea's answer names the blob it stored, which is the revision to name
	// next time. GitLab's names the commit in fields of its own; reading the
	// file back (what the caller does with an empty tag) is the same request.
	var answer struct {
		Content file `json:"content"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&answer); err != nil {
		return "", fmt.Errorf("repofile: the answer could not be read: %w", err)
	}
	if client.config.Provider == Gitea {
		return answer.Content.SHA, nil
	}
	return "", nil
}
