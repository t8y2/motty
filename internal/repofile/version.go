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
	"path"
	"strings"
	"time"

	"motty/internal/cloudsync"
	"motty/internal/gitsmart"
)

var _ cloudsync.VersionedStore = (*Client)(nil)

// versionCommitMessage is the message of the commit that adds or removes a
// version copy in a repository.
const versionCommitMessage = "Motty backup version"

type treeEntry struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Type string `json:"type"`
	Size int64  `json:"size"`
}

// PutVersion stores data as a version copy of the backup beside it.
func (client *Client) PutVersion(ctx context.Context, when time.Time, data []byte) error {
	if client.smart != nil {
		return client.cnbPutVersion(ctx, when, data)
	}
	target := cloudsync.VersionPath(client.config.Path, when, data)
	existing, _, err := client.getPath(ctx, target)
	switch {
	case err == nil:
		if bytes.Equal(existing, data) {
			return nil
		}
		return cloudsync.ErrChanged
	case !errors.Is(err, cloudsync.ErrNotFound):
		return err
	}
	branch, err := client.branch(ctx)
	if err != nil {
		return err
	}
	content := base64.StdEncoding.EncodeToString(data)
	if len(content) > maxRawBytes {
		return cloudsync.ErrTooLarge
	}
	body := map[string]any{"branch": branch, "content": content, "commit_message": versionCommitMessage}
	if client.config.Provider == GitLab {
		body["encoding"] = "base64"
	}
	response, err := client.do(ctx, http.MethodPost, client.fileRoute(target), body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusOK || response.StatusCode == http.StatusCreated {
		return nil
	}
	err = client.refused(response)
	if errors.Is(err, cloudsync.ErrChanged) {
		// Another computer created the same version between the read and the
		// write. It is the content that matters, not which of us wrote it.
		if existing, _, readErr := client.getPath(ctx, target); readErr == nil && bytes.Equal(existing, data) {
			return nil
		}
	}
	return err
}

// Versions lists the version copies kept beside the backup.
func (client *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	if client.smart != nil {
		return client.cnbVersions(ctx)
	}
	branch, err := client.branch(ctx)
	if err != nil {
		return nil, err
	}
	folder := path.Dir(client.config.Path)
	if folder == "." {
		folder = ""
	}
	var entries []treeEntry
	if client.config.Provider == GitLab {
		entries, err = client.gitlabEntries(ctx, branch, folder)
	} else {
		entries, err = client.giteaEntries(ctx, branch, folder)
	}
	if err != nil {
		return nil, err
	}
	var versions []cloudsync.Version
	for _, entry := range entries {
		if entry.Type != "" && entry.Type != "file" && entry.Type != "blob" {
			continue
		}
		rel := entry.Path
		if rel == "" {
			rel = path.Join(folder, entry.Name)
		}
		when, ok := cloudsync.ParseVersionPath(client.config.Path, rel)
		if !ok {
			continue
		}
		versions = append(versions, cloudsync.Version{ID: rel, When: when, Size: entry.Size})
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

func (client *Client) giteaEntries(ctx context.Context, branch, folder string) ([]treeEntry, error) {
	route := client.projectRoute() + "/contents"
	if folder != "" {
		route += "/" + encodePath(Gitea, folder)
	}
	route += "?ref=" + url.QueryEscape(branch)
	response, err := client.do(ctx, http.MethodGet, route, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, client.failure(response)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	var entries []treeEntry
	if err := json.Unmarshal(data, &entries); err != nil {
		return nil, fmt.Errorf("repofile: the answer could not be read: %w", err)
	}
	return entries, nil
}

func (client *Client) gitlabEntries(ctx context.Context, branch, folder string) ([]treeEntry, error) {
	var entries []treeEntry
	page := "1"
	for range 100 {
		query := url.Values{}
		if folder != "" {
			query.Set("path", folder)
		}
		query.Set("ref", branch)
		query.Set("per_page", "100")
		query.Set("page", page)
		route := client.projectRoute() + "/repository/tree?" + query.Encode()
		response, err := client.do(ctx, http.MethodGet, route, nil)
		if err != nil {
			return nil, err
		}
		if response.StatusCode == http.StatusNotFound {
			response.Body.Close()
			return entries, nil
		}
		if response.StatusCode != http.StatusOK {
			err := client.failure(response)
			response.Body.Close()
			return nil, err
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
		next := strings.TrimSpace(response.Header.Get("X-Next-Page"))
		response.Body.Close()
		if err != nil {
			return nil, err
		}
		var pageEntries []treeEntry
		if err := json.Unmarshal(data, &pageEntries); err != nil {
			return nil, fmt.Errorf("repofile: the answer could not be read: %w", err)
		}
		entries = append(entries, pageEntries...)
		if next == "" || next == page {
			break
		}
		page = next
	}
	return entries, nil
}

// GetVersion downloads one version copy.
func (client *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	if _, ok := cloudsync.ParseVersionPath(client.config.Path, id); !ok {
		return nil, cloudsync.ErrNotFound
	}
	if client.smart != nil {
		return client.cnbGetVersion(ctx, id)
	}
	data, _, err := client.getPath(ctx, id)
	return data, err
}

// cnbPutVersion adds a commit that creates a version copy, leaving the backup
// file itself untouched.
func (client *Client) cnbPutVersion(ctx context.Context, when time.Time, data []byte) error {
	if len(data) > maxRawBytes {
		return cloudsync.ErrTooLarge
	}
	target := cloudsync.VersionPath(client.config.Path, when, data)
	branch, err := client.cnbBranch(ctx)
	if err != nil {
		return err
	}
	refName := "refs/heads/" + branch
	for range cnbAttempts {
		advert, err := client.smart.Advertise(ctx, gitsmart.ReceivePack)
		if err != nil {
			return client.cnbError(err)
		}
		head, exists := advert.Ref(refName)
		if !exists {
			return cloudsync.ErrNotFound
		}
		objects, err := client.smart.Fetch(ctx, head)
		if err != nil {
			return client.cnbError(err)
		}
		_, existing, found, err := objects.Lookup(head, target)
		if err != nil {
			return client.cnbError(err)
		}
		if found {
			if bytes.Equal(existing, data) {
				return nil
			}
			return cloudsync.ErrChanged
		}
		replacement, err := objects.Replace(head, target, data)
		if err != nil {
			return client.cnbError(err)
		}
		commit := gitsmart.NewCommit(replacement.Tree, head, commitName, commitEmail, versionCommitMessage, time.Now())
		err = client.smart.Push(ctx, advert, refName, head, commit.ID(), append(replacement.Objects, commit))
		if err == nil {
			return nil
		}
		var rejected *gitsmart.RejectedError
		if !errors.As(err, &rejected) {
			return client.cnbError(err)
		}
	}
	return cloudsync.ErrChanged
}

// cnbVersions lists the version copies in the backup's folder.
func (client *Client) cnbVersions(ctx context.Context) ([]cloudsync.Version, error) {
	branch, err := client.cnbBranch(ctx)
	if err != nil {
		return nil, err
	}
	advert, err := client.smart.Advertise(ctx, gitsmart.UploadPack)
	if err != nil {
		return nil, client.cnbError(err)
	}
	head, ok := advert.Ref("refs/heads/" + branch)
	if !ok {
		return nil, nil
	}
	objects, err := client.smart.Fetch(ctx, head)
	if err != nil {
		return nil, client.cnbError(err)
	}
	folder := path.Dir(client.config.Path)
	if folder == "." {
		folder = ""
	}
	entries, err := objects.List(head, folder)
	if errors.Is(err, gitsmart.ErrNotFile) {
		return nil, nil
	}
	if err != nil {
		return nil, client.cnbError(err)
	}
	var versions []cloudsync.Version
	for _, entry := range entries {
		if entry.Mode == gitsmart.Directory {
			continue
		}
		rel := path.Join(folder, entry.Name)
		when, ok := cloudsync.ParseVersionPath(client.config.Path, rel)
		if !ok {
			continue
		}
		versions = append(versions, cloudsync.Version{ID: rel, When: when})
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

// cnbGetVersion downloads one version copy.
func (client *Client) cnbGetVersion(ctx context.Context, id string) ([]byte, error) {
	data, _, err := client.cnbGetPath(ctx, id)
	return data, err
}
