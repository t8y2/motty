package s3

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"

	"motty/internal/cloudsync"
)

var _ cloudsync.VersionedStore = (*Client)(nil)

// PutVersion stores data as a version copy of the backup beside it. Its name is
// derived from when and data, so writing the same copy again is harmless.
func (client *Client) PutVersion(ctx context.Context, when time.Time, data []byte) error {
	if int64(len(data)) > client.MaxBytes {
		return cloudsync.ErrTooLarge
	}
	key := cloudsync.VersionPath(client.config.Key, when, data)
	response, err := client.doTarget(ctx, http.MethodPut, client.addressForKey(key), data, map[string]string{"Content-Type": "application/octet-stream"})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, err = check(response)
	return err
}

// Versions lists the version copies kept beside the backup.
func (client *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	prefix := cloudsync.VersionPrefix(client.config.Key)
	var versions []cloudsync.Version
	token := ""
	for pages := 0; pages < 100; pages++ {
		target := client.bucketAddress()
		query := map[string]string{"list-type": "2", "prefix": prefix}
		if token != "" {
			query["continuation-token"] = token
		}
		target.RawQuery = encodeQuery(query)
		response, err := client.doTarget(ctx, http.MethodGet, target, nil, nil)
		if err != nil {
			return nil, err
		}
		if _, err := check(response); err != nil {
			response.Body.Close()
			return nil, err
		}
		if response.StatusCode != http.StatusOK {
			response.Body.Close()
			return nil, fmt.Errorf("s3: the server answered %s", response.Status)
		}
		const limit = 8 << 20
		data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
		response.Body.Close()
		if err != nil {
			return nil, err
		}
		if len(data) > limit {
			return nil, cloudsync.ErrTooLarge
		}
		var result struct {
			XMLName               xml.Name `xml:"ListBucketResult"`
			IsTruncated           bool     `xml:"IsTruncated"`
			NextContinuationToken string   `xml:"NextContinuationToken"`
			Contents              []struct {
				Key  string `xml:"Key"`
				Size int64  `xml:"Size"`
			} `xml:"Contents"`
		}
		if err := xml.Unmarshal(data, &result); err != nil {
			return nil, fmt.Errorf("s3: the list could not be read: %w", err)
		}
		for _, entry := range result.Contents {
			when, ok := cloudsync.ParseVersionPath(client.config.Key, entry.Key)
			if !ok {
				continue
			}
			versions = append(versions, cloudsync.Version{ID: entry.Key, When: when, Size: entry.Size})
		}
		if !result.IsTruncated || result.NextContinuationToken == "" {
			break
		}
		token = result.NextContinuationToken
	}
	cloudsync.SortVersions(versions)
	return versions, nil
}

// GetVersion downloads one version copy.
func (client *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	if _, ok := cloudsync.ParseVersionPath(client.config.Key, id); !ok {
		return nil, cloudsync.ErrNotFound
	}
	data, _, err := client.getKey(ctx, id)
	if errors.Is(err, cloudsync.ErrNotFound) {
		return nil, err
	}
	return data, err
}

// encodeQuery writes the query the way SigV4 canonicalizes it: every name and
// value percent-encoded with spaces as %20, sorted.
func encodeQuery(values map[string]string) string {
	pairs := make([]string, 0, len(values))
	for name, value := range values {
		pairs = append(pairs, awsEscape(name)+"="+awsEscape(value))
	}
	sort.Strings(pairs)
	return strings.Join(pairs, "&")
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
	if _, ok := cloudsync.ParseVersionPath(client.config.Key, id); !ok {
		return cloudsync.ErrNotFound
	}
	response, err := client.doTarget(ctx, http.MethodDelete, client.addressForKey(id), nil, nil)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil
	}
	_, err = check(response)
	return err
}
