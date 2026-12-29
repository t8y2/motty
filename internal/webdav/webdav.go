// Package webdav is the small part of WebDAV needed to keep the backup on a
// server: test the connection, upload and download it, list the dated copies
// kept beside it, and read one of those copies. It does not delete.
package webdav

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"

	"motty/internal/cloudsync"
)

// Config says where the file is and who may touch it.
type Config struct {
	// URL is the folder's address on the server. Remote HTTP requires explicit
	// consent because the password travels with every request.
	URL      string
	User     string
	Password string
	// Path is the file under URL, such as motty/backup.mottybak. Folders on the
	// way are created on upload.
	Path string
	// AllowInsecureHTTP is the user's consent to HTTP outside loopback.
	AllowInsecureHTTP bool
}

// Errors callers act on; test with errors.Is. They are the ones every cloud
// sync backend shares (package cloudsync).
var (
	ErrUnauthorized = cloudsync.ErrUnauthorized
	ErrNotFound     = cloudsync.ErrNotFound
	ErrChanged      = cloudsync.ErrChanged
	ErrInsecure     = cloudsync.ErrInsecure
	ErrTooLarge     = cloudsync.ErrTooLarge
)

var _ cloudsync.Store = (*Client)(nil)

// Client talks to one server.
type Client struct {
	config Config
	base   *url.URL
	http   *http.Client
	// MaxBytes limits a download.
	MaxBytes int64
}

const defaultMaxBytes = 64 << 20

// New checks the configuration. Downloads may follow redirects to another origin
// without credentials; other requests stay on the configured host. The caller
// controls the request deadline through its context.
func New(config Config, client *http.Client) (*Client, error) {
	base, err := url.Parse(strings.TrimSpace(config.URL))
	if err != nil || base.Host == "" || base.User != nil {
		return nil, fmt.Errorf("webdav: %q is not a server address", config.URL)
	}
	if err := cloudsync.CheckAddress(base, config.AllowInsecureHTTP); err != nil {
		if errors.Is(err, ErrInsecure) {
			return nil, err
		}
		return nil, fmt.Errorf("webdav: %q is not an http or https address", config.URL)
	}
	clean := path.Clean("/" + strings.TrimSpace(config.Path))
	if clean == "/" || strings.ContainsAny(config.Path, "\x00\r\n") {
		return nil, errors.New("webdav: a file name is required")
	}
	config.Path = strings.TrimPrefix(clean, "/")
	return &Client{config: config, base: base, http: cloudsync.HTTPClient(client, config.AllowInsecureHTTP), MaxBytes: defaultMaxBytes}, nil
}

func (client *Client) address(parts ...string) string {
	target := *client.base
	target.Path = strings.TrimSuffix(target.Path, "/") + "/" + strings.Join(parts, "/")
	return target.String()
}

func (client *Client) do(ctx context.Context, method, address string, body []byte, header map[string]string) (*http.Response, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, address, reader)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(client.config.User, client.config.Password)
	request.Header.Set("User-Agent", "motty")
	for key, value := range header {
		request.Header.Set(key, value)
	}
	// A request the server may answer before the body (Expect: 100-continue)
	// closes the connection afterwards. The transport otherwise sends the body
	// even after a final answer, into a server that has already closed without
	// reading it, and the write error hides what the server said.
	if request.Header.Get("Expect") == "100-continue" {
		request.Close = true
	}
	response, err := client.http.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
		response.Body.Close()
		return nil, ErrUnauthorized
	}
	return response, nil
}

// Test checks that the server answers and accepts the user. A folder that does
// not exist yet is fine: the first upload makes it.
func (client *Client) Test(ctx context.Context) error {
	response, err := client.do(ctx, "PROPFIND", client.base.String(), nil, map[string]string{"Depth": "0"})
	if err != nil {
		return err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusMultiStatus, response.StatusCode == http.StatusOK, response.StatusCode == http.StatusNotFound:
		return nil
	}
	return fmt.Errorf("webdav: the server answered %s", response.Status)
}

// Prepare is Test plus an attempt to make the folders above the file, so a
// server that will not make one, Jianguoyun among them, is found before the
// first sync and not behind an upload conflict. It is a best effort and no
// stricter than an upload: it fails only where the upload would, on a folder the
// server refuses to make and then reports as not there. A server that answers
// neither way (no PROPFIND, say) gets the benefit of the doubt.
func (client *Client) Prepare(ctx context.Context) error {
	if err := client.Test(ctx); err != nil {
		return err
	}
	refused, refusal, err := client.makeFolders(ctx)
	if err != nil || refused == "" {
		return err
	}
	check, err := client.do(ctx, "PROPFIND", client.address(strings.Split(refused, "/")...), nil, map[string]string{"Depth": "0"})
	if errors.Is(err, ErrUnauthorized) {
		return nil
	}
	if err != nil {
		return err
	}
	check.Body.Close()
	if check.StatusCode == http.StatusNotFound {
		return missingFolder(refused, refusal)
	}
	return nil
}

// Get downloads the file. The returned tag identifies this version of it.
func (client *Client) Get(ctx context.Context) (data []byte, tag string, err error) {
	response, tag, err := client.download(ctx, "")
	metadataTag := ""
	if errors.Is(err, ErrDownloadVersion) {
		metadataTag, err = client.fileETag(ctx)
		if err == nil {
			response, tag, err = client.download(ctx, metadataTag)
		}
	}
	if err != nil {
		return nil, "", err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusNotFound:
		return nil, "", ErrNotFound
	case response.StatusCode != http.StatusOK:
		return nil, "", fmt.Errorf("webdav: the server answered %s", response.Status)
	}
	limit := client.MaxBytes
	data, err = io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, "", err
	}
	if int64(len(data)) > limit {
		return nil, "", ErrTooLarge
	}
	if metadataTag != "" {
		after, err := client.fileETag(ctx)
		if err != nil {
			return nil, "", err
		}
		if after != metadataTag || tag != metadataTag {
			return nil, "", ErrChanged
		}
	}
	if tag == "" {
		// The server keeps the file but names no version for it. Saying so keeps
		// the next upload from trying to create a file that is already there.
		tag = cloudsync.NoVersion
	}
	return data, tag, nil
}

// Put uploads the file, making the folders above it first. The upload only
// replaces the version previous names, or creates the file when previous is empty,
// so a file another computer uploaded in the meantime is not overwritten without
// the caller knowing (ErrChanged). It returns the tag of what it stored, when the
// server says.
func (client *Client) Put(ctx context.Context, data []byte, previous string) (tag string, err error) {
	if int64(len(data)) > client.MaxBytes {
		return "", ErrTooLarge
	}
	// refused is the first folder the server would neither make nor report as
	// existing, so a PUT into it can say what is missing.
	refused, refusal, err := client.makeFolders(ctx)
	if err != nil {
		return "", err
	}
	parts := strings.Split(client.config.Path, "/")
	// The upload waits for the server's 100 Continue before sending the file. A
	// server or firewall that refuses the upload from the request headers alone
	// (no PUT, a body size limit, a rule) answers without reading the body, and
	// the unread bytes turn its close into a TCP reset that hides the answer:
	// "connection reset by peer" instead of the 405, 413 or 403 that says why.
	// A server that ignores Expect costs one ExpectContinueTimeout, then gets
	// the file anyway.
	header := map[string]string{"Content-Type": "application/octet-stream", "Expect": "100-continue"}
	switch {
	case previous == "":
		header["If-None-Match"] = "*"
	case previous == cloudsync.NoVersion:
		// The server gave no version for the file it served, so there is nothing
		// to make the upload conditional on: replacing what is there is the only
		// way forward, and a write another computer made in between is not
		// something this server can report.
	case strings.HasPrefix(previous, "W/"):
		// If-Match compares strongly, and a weak entity tag can never satisfy a
		// strong comparison (RFC 9110 section 13.1.1), so a server answering 412
		// to every such upload is following the specification. WebDAV's If header
		// leaves the comparison to the server (RFC 4918 section 10.4.4), which is
		// what Apache's mod_dav needs: it marks the ETag of a file weak until the
		// clock has moved past the write.
		header["If"] = "([" + previous + "])"
	default:
		header["If-Match"] = previous
	}
	response, err := client.do(ctx, http.MethodPut, client.address(parts...), data, header)
	if err != nil {
		return "", err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusPreconditionFailed:
		return "", ErrChanged
	case response.StatusCode == http.StatusConflict && refused != "":
		return "", missingFolder(refused, refusal)
	case response.StatusCode < 200 || response.StatusCode > 299:
		return "", fmt.Errorf("webdav: the server answered %s", response.Status)
	}
	return response.Header.Get("ETag"), nil
}

// makeFolders asks the server to make every folder above the file. It returns
// the first folder the server neither made nor said was already there, with its
// answer; whether that matters is for the caller to find out.
func (client *Client) makeFolders(ctx context.Context) (refused, refusal string, err error) {
	parts := strings.Split(client.config.Path, "/")
	for depth := 1; depth < len(parts); depth++ {
		response, err := client.do(ctx, "MKCOL", client.address(parts[:depth]...), nil, nil)
		if err != nil {
			return "", "", err
		}
		response.Body.Close()
		// 201 made it, 405 is "already there"; anything else surfaces at the PUT.
		if response.StatusCode != http.StatusCreated && response.StatusCode != http.StatusMethodNotAllowed && refused == "" {
			refused, refusal = strings.Join(parts[:depth], "/"), response.Status
		}
	}
	return refused, refusal, nil
}

func missingFolder(folder, refusal string) error {
	return fmt.Errorf("webdav: the folder %q does not exist and the server refused to create it (%s); create it on the server first", folder, refusal)
}
