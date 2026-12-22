// Package syncrelay transports encrypted backup files between the web workbench and relay.
package syncrelay

import (
	"context"
	"errors"
	"motty/internal/cloudsync"
	"motty/internal/gist"
	"motty/internal/repofile"
	"motty/internal/s3"
	"motty/internal/webdav"
)

type Config struct {
	DAV  *webdav.Config
	S3   *s3.Config
	Gist *gist.Config
	Repo *repofile.Config
}

func (c Config) Open() (cloudsync.Store, error) {
	switch {
	case c.DAV != nil:
		return webdav.New(*c.DAV, nil)
	case c.S3 != nil:
		return s3.New(*c.S3, nil)
	case c.Gist != nil:
		return gist.New(*c.Gist, nil)
	case c.Repo != nil:
		return repofile.New(*c.Repo, nil)
	}
	return nil, errors.New("missing sync backend")
}

type Request struct {
	Config Config
	Op     string
	Data   []byte
	Tag    string
}

type Response struct {
	Data          []byte
	Tag, ID, Code string
}

var codes = map[string]error{
	"unauthorized": cloudsync.ErrUnauthorized, "missing": cloudsync.ErrNotFound,
	"changed": cloudsync.ErrChanged, "insecure": cloudsync.ErrInsecure, "large": cloudsync.ErrTooLarge,
	"timeout": context.DeadlineExceeded, "cli": gist.ErrNoCLI,
}

func (r Request) Run(ctx context.Context) (out Response) {
	err := r.run(ctx, &out)
	if err != nil {
		out = Response{Code: "failed"}
		for code, cause := range codes {
			if errors.Is(err, cause) {
				out.Code = code
				break
			}
		}
	}
	return
}

func (r Request) run(ctx context.Context, out *Response) error {
	// Never use the relay host's CLI credentials for a browser request.
	if r.Config.Gist != nil && r.Config.Gist.GitHubCLI {
		return gist.ErrNoCLI
	}
	store, err := r.Config.Open()
	if err != nil {
		return err
	}
	switch r.Op {
	case "prepare":
		if dav, ok := store.(*webdav.Client); ok {
			return dav.Prepare(ctx)
		}
	case "test":
		return store.Test(ctx)
	case "get":
		out.Data, out.Tag, err = store.Get(ctx)
		return err
	case "put":
		out.Tag, err = store.Put(ctx, r.Data, r.Tag)
		if g, ok := store.(*gist.Client); ok {
			out.ID = g.ID()
		}
		return err
	}
	return errors.New("invalid sync operation")
}
