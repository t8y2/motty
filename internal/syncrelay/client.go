package syncrelay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"runtime"
	"time"

	"motty/internal/cloudsync"
)

type Client struct {
	Config Config
	URL    string
}

func (c *Client) call(ctx context.Context, op string, data []byte, tag string) (Response, error) {
	return c.send(ctx, Request{Config: c.Config, Op: op, Data: data, Tag: tag})
}

func (c *Client) send(ctx context.Context, request Request) (Response, error) {
	var out Response
	body, err := json.Marshal(request)
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.URL, bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Content-Type", "application/json")
	// Never replay storage credentials to a redirected endpoint.
	if runtime.GOOS == "js" {
		req.Header.Set("js.fetch:redirect", "error")
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		return out, errors.New("sync relay unavailable")
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return out, cloudsync.ErrUnauthorized
	}
	if res.StatusCode == http.StatusRequestEntityTooLarge {
		return out, cloudsync.ErrTooLarge
	}
	if res.StatusCode != http.StatusOK {
		return out, errors.New("sync relay: " + res.Status)
	}
	if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
		return out, err
	}
	if out.Code != "" {
		if cause := codes[out.Code]; cause != nil {
			if out.Detail != "" {
				return out, fmt.Errorf("%w (%s)", cause, out.Detail)
			}
			return out, cause
		}
		if out.Detail != "" {
			return out, errors.New(out.Detail)
		}
		return out, errors.New("sync relay: remote operation failed")
	}
	return out, nil
}

func (c *Client) Test(ctx context.Context) error { _, err := c.call(ctx, "test", nil, ""); return err }
func (c *Client) Prepare(ctx context.Context) error {
	_, err := c.call(ctx, "prepare", nil, "")
	return err
}
func (c *Client) Get(ctx context.Context) ([]byte, string, error) {
	r, err := c.call(ctx, "get", nil, "")
	// Keep the resolved branch local to this sync client, including first uploads.
	if c.Config.Repo != nil && (err == nil || errors.Is(err, cloudsync.ErrNotFound)) {
		if r.Branch == "" {
			return nil, "", errors.New("sync relay omitted the repository branch")
		}
		repo := *c.Config.Repo
		repo.Branch = r.Branch
		c.Config.Repo = &repo
	}
	return r.Data, r.Tag, err
}
func (c *Client) Put(ctx context.Context, data []byte, tag string) (string, error) {
	r, err := c.call(ctx, "put", data, tag)
	if err == nil && c.Config.Gist != nil && r.ID != "" {
		c.Config.Gist.ID = r.ID
	}
	return r.Tag, err
}
func (c *Client) ID() string {
	if c.Config.Gist != nil {
		return c.Config.Gist.ID
	}
	return ""
}
func (c *Client) PutVersion(ctx context.Context, when time.Time, data []byte) error {
	_, err := c.send(ctx, Request{Config: c.Config, Op: "put_version", Data: data, When: when})
	return err
}
func (c *Client) Versions(ctx context.Context) ([]cloudsync.Version, error) {
	r, err := c.send(ctx, Request{Config: c.Config, Op: "versions"})
	if err != nil {
		return nil, err
	}
	return r.Versions, nil
}
func (c *Client) GetVersion(ctx context.Context, id string) ([]byte, error) {
	r, err := c.send(ctx, Request{Config: c.Config, Op: "get_version", ID: id})
	if err != nil {
		return nil, err
	}
	return r.Data, nil
}
func (c *Client) PruneVersions(ctx context.Context, keep int) error {
	if c.Config.DAV == nil && c.Config.S3 == nil {
		return nil // Gist and repositories keep their own history.
	}
	_, err := c.send(ctx, Request{Config: c.Config, Op: "prune_versions", Keep: keep})
	return err
}
