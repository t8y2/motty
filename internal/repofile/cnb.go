package repofile

import (
	"context"
	"errors"
	"fmt"
	"time"

	"motty/internal/cloudsync"
	"motty/internal/gitsmart"
)

// CNB takes the access token as the password of this user name.
const cnbUser = "cnb"

// The identity of the commits an upload makes. The service does not look it up;
// it only has to be well formed.
const (
	commitName  = "Motty"
	commitEmail = "motty@localhost"
)

// cnbAttempts bounds how often an upload starts over when the branch moved
// under it for a reason that is not a change to the backup file.
const cnbAttempts = 3

// cnbError turns the protocol package's errors into the ones callers act on.
func (client *Client) cnbError(err error) error {
	switch {
	case errors.Is(err, gitsmart.ErrUnauthorized):
		return fmt.Errorf("%w (%v)", cloudsync.ErrUnauthorized, err)
	case errors.Is(err, gitsmart.ErrNotFound):
		return fmt.Errorf("repofile: the repository %s was not found with this token", client.config.Repository)
	case errors.Is(err, gitsmart.ErrTooLarge):
		return cloudsync.ErrTooLarge
	case errors.Is(err, gitsmart.ErrIsDirectory):
		return errors.New("repofile: that path is a folder, not the file")
	case errors.Is(err, gitsmart.ErrNotFile):
		return errors.New("repofile: a file of the repository is where the backup's folder would be")
	}
	return err
}

// cnbBranch is the branch to use: the configured one, or the repository's
// default branch, looked up once per client and kept. An empty repository has
// none yet, and the first upload makes main.
func (client *Client) cnbBranch(ctx context.Context) (string, error) {
	client.mu.Lock()
	defer client.mu.Unlock()
	if client.branchName != "" {
		return client.branchName, nil
	}
	advert, err := client.smart.Advertise(ctx, gitsmart.UploadPack)
	if err != nil {
		return "", client.cnbError(err)
	}
	if branch, ok := advert.DefaultBranch(); ok {
		client.branchName = branch
		return branch, nil
	}
	client.branchName = "main"
	if _, ok := advert.Ref("refs/heads/main"); !ok {
		if _, ok := advert.Ref("refs/heads/master"); ok {
			client.branchName = "master"
		}
	}
	return client.branchName, nil
}

// cnbTest asks for what only a login that may push is shown.
func (client *Client) cnbTest(ctx context.Context) error {
	if _, err := client.smart.Advertise(ctx, gitsmart.ReceivePack); err != nil {
		return client.cnbError(err)
	}
	return nil
}

// cnbGet downloads the backup at the tip of the branch. The tag is the file's
// blob id: it changes exactly when the content does.
func (client *Client) cnbGet(ctx context.Context) (data []byte, tag string, err error) {
	return client.cnbGetPath(ctx, client.config.Path)
}

func (client *Client) cnbGetPath(ctx context.Context, filePath string) (data []byte, tag string, err error) {
	branch, err := client.cnbBranch(ctx)
	if err != nil {
		return nil, "", err
	}
	advert, err := client.smart.Advertise(ctx, gitsmart.UploadPack)
	if err != nil {
		return nil, "", client.cnbError(err)
	}
	head, ok := advert.Ref("refs/heads/" + branch)
	if !ok {
		return nil, "", cloudsync.ErrNotFound
	}
	objects, err := client.smart.Fetch(ctx, head)
	if err != nil {
		return nil, "", client.cnbError(err)
	}
	id, data, found, err := objects.Lookup(head, filePath)
	switch {
	case err != nil:
		return nil, "", client.cnbError(err)
	case !found:
		return nil, "", cloudsync.ErrNotFound
	case len(data) > maxRawBytes:
		return nil, "", cloudsync.ErrTooLarge
	}
	return data, id, nil
}

// cnbPut adds a commit that puts the backup at the path. The file must still be
// at the revision previous names, or not exist when previous is empty
// (cloudsync.ErrChanged otherwise); the push then carries the branch's tip it
// was built on, so a commit that lands in between is refused by the server. When
// that commit left the backup alone it is not a conflict, and the upload starts
// over on the new tip.
func (client *Client) cnbPut(ctx context.Context, data []byte, previous string) (string, error) {
	if len(data) > maxRawBytes {
		return "", cloudsync.ErrTooLarge
	}
	branch, err := client.cnbBranch(ctx)
	if err != nil {
		return "", err
	}
	refName := "refs/heads/" + branch
	var refused error
	var refusedAt string
	for range cnbAttempts {
		advert, err := client.smart.Advertise(ctx, gitsmart.ReceivePack)
		if err != nil {
			return "", client.cnbError(err)
		}
		head, exists := advert.Ref(refName)
		if refused != nil && head == refusedAt {
			// The branch did not move: the server meant what it said.
			return "", fmt.Errorf("repofile: %w", refused)
		}
		objects, old := &gitsmart.Objects{}, gitsmart.ZeroID
		current, found := "", false
		if exists {
			old = head
			if objects, err = client.smart.Fetch(ctx, head); err != nil {
				return "", client.cnbError(err)
			}
			if current, _, found, err = objects.Lookup(head, client.config.Path); err != nil {
				return "", client.cnbError(err)
			}
		} else {
			head = ""
		}
		switch {
		case !found && previous != "":
			// It existed when this computer saw it, and is gone now: someone
			// removed it, which is a change this upload must not undo.
			return "", cloudsync.ErrChanged
		case found && current != previous:
			return "", cloudsync.ErrChanged
		}
		replacement, err := objects.Replace(head, client.config.Path, data)
		if err != nil {
			return "", client.cnbError(err)
		}
		if found && replacement.Blob == current {
			return current, nil // already what is stored
		}
		commit := gitsmart.NewCommit(replacement.Tree, head, commitName, commitEmail, CommitMessage, time.Now())
		err = client.smart.Push(ctx, advert, refName, old, commit.ID(), append(replacement.Objects, commit))
		if err == nil {
			return replacement.Blob, nil
		}
		var rejected *gitsmart.RejectedError
		if !errors.As(err, &rejected) {
			return "", client.cnbError(err)
		}
		refused, refusedAt = rejected, old
		if !exists {
			refusedAt = ""
		}
	}
	return "", cloudsync.ErrChanged
}
