package gist

import (
	"context"
	"net/http"
	"time"

	"motty/internal/cloudsync"
)

var _ cloudsync.VersionedStore = (*Client)(nil)

// PutVersion keeps nothing: every upload already makes a revision in the
// snippet's own history, which Versions reads and GetVersion fetches. Keeping a
// second copy as a file would make every later read download it again.
func (client *Client) PutVersion(context.Context, time.Time, []byte) error { return nil }

// Versions lists the snippet revisions older than the current backup.
func (client *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	if client.config.ID == "" || client.config.Provider != GitHub {
		return nil, nil
	}
	token, err := client.token(ctx)
	if err != nil {
		return nil, err
	}
	g, found, err := client.fetch(ctx, token)
	if err != nil {
		return nil, err
	}
	if !found || len(g.History) < 2 {
		return nil, nil
	}
	var versions []cloudsync.Version
	// The first revision is the backup itself; the restore picker names that
	// one separately, so only older revisions are version copies.
	for _, entry := range g.History[1:] {
		if entry.Version == "" {
			continue
		}
		when, _ := time.Parse(time.RFC3339, entry.CommittedAt)
		versions = append(versions, cloudsync.Version{ID: entry.Version, When: when})
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

// GetVersion downloads one past revision of the snippet.
func (client *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	if client.config.ID == "" || client.config.Provider != GitHub || !validRevision(id) {
		return nil, cloudsync.ErrNotFound
	}
	token, err := client.token(ctx)
	if err != nil {
		return nil, err
	}
	response, err := client.do(ctx, token, http.MethodGet, "/gists/"+client.config.ID+"/"+id, nil)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, cloudsync.ErrNotFound
	case response.StatusCode != http.StatusOK:
		return nil, failure(client.config.Provider, response)
	}
	g, err := decodeGist(response.Body)
	if err != nil {
		return nil, err
	}
	file, has := g.Files[client.config.File]
	if !has {
		return nil, cloudsync.ErrNotFound
	}
	data, _, err := client.readFile(ctx, g, file)
	if err != nil {
		return nil, err
	}
	return data, nil
}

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
