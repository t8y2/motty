package repofile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"motty/internal/cloudsync"
)

var _ cloudsync.VersionedStore = (*Client)(nil)

// PutVersion keeps nothing: every upload to a repository is already a commit,
// and the repository's history holds the earlier backups without adding a
// second blob to the current tree. CNB does not expose that history here, so
// it lists no versions either.
func (client *Client) PutVersion(context.Context, time.Time, []byte) error { return nil }

// commitHistory is one commit that touched the backup file. Gitea and GitLab
// spell its identity and date differently.
type commitHistory struct {
	SHA           string `json:"sha"`
	ID            string `json:"id"`
	CommittedDate string `json:"committed_date"`
	Commit        struct {
		Committer struct {
			Date string `json:"date"`
		} `json:"committer"`
	} `json:"commit"`
}

// Versions lists the commits that held an older backup. The newest commit is
// the current backup, which the restore picker names separately.
func (client *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	if client.smart != nil {
		return nil, nil
	}
	branch, err := client.branch(ctx)
	if err != nil {
		return nil, err
	}
	commits, err := client.history(ctx, branch)
	if err != nil {
		return nil, err
	}
	var versions []cloudsync.Version
	for index, commit := range commits {
		if index == 0 {
			continue
		}
		id := commit.SHA
		if client.config.Provider == GitLab {
			id = commit.ID
		}
		if id == "" {
			continue
		}
		when, _ := time.Parse(time.RFC3339Nano, commit.Commit.Committer.Date)
		if client.config.Provider == GitLab {
			when, _ = time.Parse(time.RFC3339Nano, commit.CommittedDate)
		}
		versions = append(versions, cloudsync.Version{ID: id, When: when})
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

// history reads the commits that touched the backup file, newest first.
func (client *Client) history(ctx context.Context, branch string) ([]commitHistory, error) {
	query := url.Values{}
	query.Set("path", client.config.Path)
	query.Set("page", "1")
	if client.config.Provider == GitLab {
		query.Set("ref_name", branch)
		query.Set("per_page", "50")
	} else {
		query.Set("sha", branch)
		query.Set("limit", "50")
	}
	route := client.projectRoute() + "/repository/commits?" + query.Encode()
	if client.config.Provider != GitLab {
		route = client.projectRoute() + "/commits?" + query.Encode()
	}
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
	var commits []commitHistory
	if err := json.Unmarshal(data, &commits); err != nil {
		return nil, fmt.Errorf("repofile: the history could not be read: %w", err)
	}
	return commits, nil
}

// GetVersion downloads the backup as it was at one of those commits.
func (client *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	if client.smart != nil || !validRevision(id) {
		return nil, cloudsync.ErrNotFound
	}
	data, _, err := client.getPathAt(ctx, client.config.Path, id)
	if errors.Is(err, cloudsync.ErrNotFound) {
		return nil, err
	}
	return data, err
}

// validRevision keeps a commit id to the hexadecimal form both APIs name.
func validRevision(id string) bool {
	if len(id) != 40 {
		return false
	}
	for _, char := range id {
		if (char < '0' || char > '9') && (char < 'a' || char > 'f') && (char < 'A' || char > 'F') {
			return false
		}
	}
	return true
}
