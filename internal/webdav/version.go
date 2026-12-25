package webdav

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	"motty/internal/cloudsync"
)

var _ cloudsync.VersionedStore = (*Client)(nil)

// PutVersion stores data as a version copy of the backup beside it. The name is
// derived from when and data, so writing the same copy again is harmless. The
// folder already exists because the backup this copy replaces is in it.
func (client *Client) PutVersion(ctx context.Context, when time.Time, data []byte) error {
	if int64(len(data)) > client.MaxBytes {
		return ErrTooLarge
	}
	target := cloudsync.VersionPath(client.config.Path, when, data)
	header := map[string]string{"Content-Type": "application/octet-stream", "Expect": "100-continue", "If-None-Match": "*"}
	response, err := client.do(ctx, http.MethodPut, client.address(strings.Split(target, "/")...), data, header)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode <= 299:
		return nil
	case response.StatusCode == http.StatusPreconditionFailed:
		return nil // the same copy is already there
	}
	return fmt.Errorf("webdav: the server answered %s", response.Status)
}

// folderAddress is address plus the trailing slash a folder URL needs. Without
// it a server may answer a redirect, and a PROPFIND turned into a GET loses the
// listing entirely.
func (client *Client) folderAddress(parts []string) string {
	address := client.address(parts...)
	parsed, err := url.Parse(address)
	if err != nil {
		return address
	}
	if !strings.HasSuffix(parsed.Path, "/") {
		parsed.Path += "/"
		if parsed.RawPath != "" {
			parsed.RawPath += "/"
		}
	}
	return parsed.String()
}

// Versions lists the version copies kept beside the backup.
func (client *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	folder := path.Dir(client.config.Path)
	var parts []string
	if folder != "." && folder != "" {
		parts = strings.Split(folder, "/")
	}
	address := client.folderAddress(parts)
	body := []byte(`<d:propfind xmlns:d="DAV:"><d:prop><d:resourcetype/></d:prop></d:propfind>`)
	response, err := client.do(ctx, "PROPFIND", address, body, map[string]string{"Depth": "1", "Content-Type": "application/xml; charset=utf-8"})
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch response.StatusCode {
	case http.StatusMultiStatus, http.StatusOK:
	case http.StatusNotFound:
		return nil, nil
	default:
		return nil, fmt.Errorf("webdav: the file properties request answered %s", response.Status)
	}
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if len(data) > limit {
		return nil, ErrTooLarge
	}
	var properties struct {
		XMLName   xml.Name `xml:"DAV: multistatus"`
		Responses []struct {
			Href string `xml:"DAV: href"`
		} `xml:"DAV: response"`
	}
	if err := xml.Unmarshal(data, &properties); err != nil {
		return nil, fmt.Errorf("webdav: invalid file properties: %w", err)
	}
	requestURL, err := url.Parse(address)
	if err != nil {
		return nil, err
	}
	if response.Request != nil {
		requestURL = response.Request.URL
	}
	resolveBase := *requestURL
	if !strings.HasSuffix(resolveBase.Path, "/") {
		resolveBase.Path += "/"
		resolveBase.RawPath += "/"
	}
	basePrefix := strings.TrimSuffix(client.base.Path, "/") + "/"
	var versions []cloudsync.Version
	for _, resource := range properties.Responses {
		href := strings.TrimSpace(resource.Href)
		if href == "" {
			continue
		}
		parsed, err := url.Parse(href)
		if err != nil {
			continue
		}
		target := resolveBase.ResolveReference(parsed)
		if !sameOrigin(target, requestURL) || !strings.HasPrefix(target.Path, basePrefix) {
			continue
		}
		rel := target.Path[len(basePrefix):]
		when, ok := cloudsync.ParseVersionPath(client.config.Path, rel)
		if !ok {
			continue
		}
		versions = append(versions, cloudsync.Version{ID: rel, When: when})
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

// GetVersion downloads one version copy.
func (client *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	if _, ok := cloudsync.ParseVersionPath(client.config.Path, id); !ok {
		return nil, ErrNotFound
	}
	response, _, err := client.downloadPath(ctx, id, "")
	if errors.Is(err, ErrDownloadVersion) {
		// The redirect named no version. Read one for this file and retry, as
		// the newest backup's download does.
		var tag string
		if tag, err = client.fileETagPath(ctx, id); err == nil {
			response, _, err = client.downloadPath(ctx, id, tag)
		}
	}
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case response.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("webdav: the server answered %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, client.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > client.MaxBytes {
		return nil, ErrTooLarge
	}
	return data, nil
}

// PruneVersions keeps the newest keep copies and deletes the older ones. The
// main backup is not a version and is never touched.
func (client *Client) PruneVersions(ctx context.Context, keep int) error {
	if keep < 1 {
		keep = 1
	}
	versions, err := client.Versions(ctx)
	if err != nil {
		return err
	}
	if len(versions) <= keep {
		return nil
	}
	for _, version := range versions[keep:] {
		if err := client.deleteVersion(ctx, version.ID); err != nil {
			return err
		}
	}
	return nil
}

func (client *Client) deleteVersion(ctx context.Context, id string) error {
	if _, ok := cloudsync.ParseVersionPath(client.config.Path, id); !ok {
		return ErrNotFound
	}
	response, err := client.do(ctx, http.MethodDelete, client.address(strings.Split(id, "/")...), nil, nil)
	if err != nil {
		return err
	}
	response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode <= 299:
		return nil
	case response.StatusCode == http.StatusNotFound:
		return nil
	}
	return fmt.Errorf("webdav: the server answered %s", response.Status)
}
