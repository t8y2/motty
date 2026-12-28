// Package syncrelay transports encrypted backup files between the web workbench and relay.
package syncrelay

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"time"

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
	// ID and When name a version copy for the version operations.
	ID   string    `json:",omitempty"`
	When time.Time `json:",omitempty"`
	Keep int       `json:",omitempty"`
}

type Response struct {
	Data          []byte
	Tag, ID, Code string
	Branch        string              `json:",omitempty"`
	Detail        string              `json:",omitempty"`
	Versions      []cloudsync.Version `json:",omitempty"`
}

var codes = map[string]error{
	"unauthorized": cloudsync.ErrUnauthorized, "missing": cloudsync.ErrNotFound,
	"changed": cloudsync.ErrChanged, "insecure": cloudsync.ErrInsecure, "large": cloudsync.ErrTooLarge,
	"timeout": context.DeadlineExceeded, "cli": gist.ErrNoCLI,
}

func (r Request) Run(ctx context.Context) (out Response) {
	err := r.run(ctx, &out)
	if err != nil {
		out = Response{Code: "failed", Detail: safeDetail(err), Branch: out.Branch}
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
		if repo, ok := store.(*repofile.Client); ok && (err == nil || errors.Is(err, cloudsync.ErrNotFound)) {
			out.Branch = repo.ResolvedBranch()
		}
		return err
	case "put":
		// A write without a pinned branch could target a different default.
		if repo, ok := store.(*repofile.Client); ok && repo.ResolvedBranch() == "" {
			return errors.New("repository write requires the branch from get")
		}
		out.Tag, err = store.Put(ctx, r.Data, r.Tag)
		if g, ok := store.(*gist.Client); ok {
			out.ID = g.ID()
		}
		return err
	case "put_version":
		versioned, ok := store.(cloudsync.VersionedStore)
		if !ok {
			return errors.New("this sync service keeps no versions")
		}
		return versioned.PutVersion(ctx, r.When, r.Data)
	case "versions":
		versioned, ok := store.(cloudsync.VersionedStore)
		if !ok {
			return errors.New("this sync service keeps no versions")
		}
		out.Versions, err = versioned.Versions(ctx)
		return err
	case "get_version":
		versioned, ok := store.(cloudsync.VersionedStore)
		if !ok {
			return errors.New("this sync service keeps no versions")
		}
		out.Data, err = versioned.GetVersion(ctx, r.ID)
		return err
	case "prune_versions":
		if pruner, ok := store.(cloudsync.VersionPruner); ok {
			return pruner.PruneVersions(ctx, r.Keep)
		}
		return nil
	}
	return errors.New("invalid sync operation")
}

// Only forward known diagnostics. Raw network errors may contain signed URLs,
// and upstream status text and response bodies may echo credentials.
var storageStatus = regexp.MustCompile(`^(webdav|s3): (?:the server|the file properties request) answered ([1-5][0-9]{2})\b`)
var s3Reason = regexp.MustCompile(`^(?:s3: the server answered |` + regexp.QuoteMeta(cloudsync.ErrUnauthorized.Error()) + ` \()([1-5][0-9]{2}) (AccessDenied|InvalidAccessKeyId|SignatureDoesNotMatch|ExpiredToken|InvalidToken|NoSuchBucket|AuthorizationHeaderMalformed|RequestTimeTooSkewed|InvalidBucketName|PermanentRedirect)\b`)

func safeDetail(err error) string {
	if errors.Is(err, webdav.ErrDownloadVersion) {
		return webdav.ErrDownloadVersion.Error()
	}
	msg := err.Error()
	if strings.HasPrefix(msg, "webdav: the folder ") && strings.HasSuffix(msg, "create it on the server first") {
		return "webdav: the server refused to create the backup folder. Create it on the server first."
	}
	if strings.HasPrefix(msg, "webdav: invalid file properties") {
		return "webdav: the server returned invalid file properties"
	}
	if parts := s3Reason.FindStringSubmatch(msg); parts != nil {
		return parts[1] + " " + parts[2]
	}
	if parts := storageStatus.FindStringSubmatch(msg); parts != nil {
		return parts[1] + ": HTTP " + parts[2]
	}
	return networkDetail(err)
}
