package gist

import (
	"context"
	"encoding/base64"
	"net/http"
	"time"

	"motty/internal/cloudsync"
)

var _ cloudsync.VersionedStore = (*Client)(nil)

// PutVersion stores data as a version copy of the backup file beside it in the
// same snippet. The name is derived from when and data, so writing the same
// copy again is harmless.
func (client *Client) PutVersion(ctx context.Context, when time.Time, data []byte) error {
	if client.config.ID == "" {
		return cloudsync.ErrNotFound
	}
	token, err := client.token(ctx)
	if err != nil {
		return err
	}
	content := base64.StdEncoding.EncodeToString(data)
	if len(content) > maxRawBytes {
		return cloudsync.ErrTooLarge
	}
	name := cloudsync.VersionPath(client.config.File, when, data)
	files := map[string]map[string]string{name: {"content": content}}
	var body any = map[string]any{"files": files}
	if client.config.Provider == Gitee {
		body = map[string]any{"description": "Motty encrypted backup", "files": files}
	}
	response, err := client.do(ctx, token, http.MethodPatch, "/gists/"+client.config.ID, body)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK && response.StatusCode != http.StatusCreated {
		return failure(client.config.Provider, response)
	}
	return nil
}

// Versions lists the version copies kept in the snippet.
func (client *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	if client.config.ID == "" {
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
	if !found {
		return nil, nil
	}
	var versions []cloudsync.Version
	for name := range g.Files {
		when, ok := cloudsync.ParseVersionPath(client.config.File, name)
		if !ok {
			continue
		}
		versions = append(versions, cloudsync.Version{ID: name, When: when})
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

// GetVersion downloads one version copy.
func (client *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	if _, ok := cloudsync.ParseVersionPath(client.config.File, id); !ok || client.config.ID == "" {
		return nil, cloudsync.ErrNotFound
	}
	token, err := client.token(ctx)
	if err != nil {
		return nil, err
	}
	g, found, err := client.fetch(ctx, token)
	if err != nil {
		return nil, err
	}
	file, has := g.Files[id]
	if !found || !has {
		return nil, cloudsync.ErrNotFound
	}
	data, _, err := client.readFile(ctx, g, file)
	if err != nil {
		return nil, err
	}
	return data, nil
}
