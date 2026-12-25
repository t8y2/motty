package gitsmart

import (
	"bytes"
	"context"
	"crypto/sha1"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

// Limits on what one answer may hold in memory.
const (
	maxAdvertisement = 16 << 20
	maxPack          = 256 << 20
)

// Services of the smart protocol.
const (
	UploadPack  = "git-upload-pack"
	ReceivePack = "git-receive-pack"
)

// ZeroID is the "no object" id: the old value of a branch that is being made.
const ZeroID = "0000000000000000000000000000000000000000"

// Errors callers act on; test with errors.Is.
var (
	// ErrUnauthorized means the server refused the login, or the login may not do this.
	ErrUnauthorized = errors.New("gitsmart: the server refused the login")
	// ErrNotFound means there is no such repository, or the login cannot see it.
	ErrNotFound = errors.New("gitsmart: the repository was not found")
	// ErrTooLarge means an answer is bigger than this package will hold.
	ErrTooLarge = errors.New("gitsmart: the answer is too large")
)

// RejectedError is a push the server took and then refused: a branch that moved
// since it was read, a protected branch, a hook.
type RejectedError struct {
	Ref    string
	Reason string
	// Remote is what the server printed alongside, if anything.
	Remote string
}

func (err *RejectedError) Error() string {
	message := err.Reason
	if err.Remote != "" {
		message += ": " + err.Remote
	}
	return fmt.Sprintf("gitsmart: the server refused %s (%s)", err.Ref, message)
}

// Repo is one repository on a git server that takes a user name and an access
// token as HTTP basic credentials.
type Repo struct {
	// URL is the repository's address, without a trailing slash.
	URL   *url.URL
	User  string
	Token string
	// HTTP is the client to use; it should not follow a redirect to another host.
	HTTP *http.Client
	// Agent names the program to the server.
	Agent string
}

// Advertisement is a server's list of refs and what it can do.
type Advertisement struct {
	refs []ref
	caps []string
}

type ref struct{ name, id string }

// Ref is the object a ref points at.
func (advert *Advertisement) Ref(name string) (id string, ok bool) {
	for _, r := range advert.refs {
		if r.name == name {
			return r.id, true
		}
	}
	return "", false
}

// Capability is the value of a capability the server named (the part after
// '='), and whether it named it.
func (advert *Advertisement) Capability(name string) (string, bool) {
	for _, c := range advert.caps {
		if c == name {
			return "", true
		}
		if value, ok := strings.CutPrefix(c, name+"="); ok {
			return value, true
		}
	}
	return "", false
}

// DefaultBranch is the branch HEAD points at, when the server says (upload-pack
// does, in a symref capability).
func (advert *Advertisement) DefaultBranch() (string, bool) {
	for _, c := range advert.caps {
		if target, ok := strings.CutPrefix(c, "symref=HEAD:refs/heads/"); ok && target != "" {
			return target, true
		}
	}
	return "", false
}

// Empty says the repository has no refs at all.
func (advert *Advertisement) Empty() bool { return len(advert.refs) == 0 }

func (repo *Repo) newRequest(ctx context.Context, method, route, contentType string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	request, err := http.NewRequestWithContext(ctx, method, strings.TrimRight(repo.URL.String(), "/")+route, reader)
	if err != nil {
		return nil, err
	}
	request.SetBasicAuth(repo.User, repo.Token)
	agent := repo.Agent
	if agent == "" {
		agent = "gitsmart"
	}
	request.Header.Set("User-Agent", agent)
	if contentType != "" {
		request.Header.Set("Content-Type", "application/x-"+contentType+"-request")
		request.Header.Set("Accept", "application/x-"+contentType+"-result")
	}
	return request, nil
}

// do sends the request and returns the answer's body, up to limit bytes.
func (repo *Repo) do(request *http.Request, limit int64) ([]byte, error) {
	response, err := repo.HTTP.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return nil, fmt.Errorf("%w (%s)", ErrUnauthorized, response.Status)
	case response.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case response.StatusCode != http.StatusOK:
		return nil, fmt.Errorf("gitsmart: the server answered %s", response.Status)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > limit {
		return nil, ErrTooLarge
	}
	return data, nil
}

// Advertise asks the server for its refs, for the service UploadPack (reading)
// or ReceivePack (writing). Asking for ReceivePack is also how a login that may
// write is told from one that may only read.
func (repo *Repo) Advertise(ctx context.Context, service string) (*Advertisement, error) {
	request, err := repo.newRequest(ctx, http.MethodGet, "/info/refs?service="+service, "", nil)
	if err != nil {
		return nil, err
	}
	data, err := repo.do(request, maxAdvertisement)
	if err != nil {
		return nil, err
	}
	line, rest, err := readPkt(data)
	if err != nil {
		return nil, err
	}
	if string(bytes.TrimSpace(line.data)) != "# service="+service {
		return nil, errors.New("gitsmart: the address is not a git repository that speaks smart HTTP")
	}
	if line, rest, err = readPkt(rest); err != nil || !line.flush {
		return nil, errors.New("gitsmart: the server's list of refs is malformed")
	}
	advert := &Advertisement{}
	first := true // the capabilities ride on the first ref
	for len(rest) > 0 {
		if line, rest, err = readPkt(rest); err != nil {
			return nil, err
		}
		if line.flush {
			break
		}
		text := strings.TrimRight(string(line.data), "\n")
		if text == "version 1" {
			continue
		}
		if message, ok := strings.CutPrefix(text, "ERR "); ok {
			return nil, fmt.Errorf("gitsmart: the server said: %s", message)
		}
		text, caps, _ := strings.Cut(text, "\x00")
		if first {
			advert.caps, first = strings.Fields(caps), false
		}
		id, name, ok := strings.Cut(text, " ")
		if !ok || len(id) != 2*sha1.Size {
			return nil, errors.New("gitsmart: the server's list of refs is malformed")
		}
		if name == "capabilities^{}" {
			continue // an empty repository: no refs, only the capabilities
		}
		advert.refs = append(advert.refs, ref{name: name, id: id})
	}
	if format, ok := advert.Capability("object-format"); ok && format != "sha1" {
		return nil, fmt.Errorf("gitsmart: %s repositories are not supported", format)
	}
	return advert, nil
}

// Objects are the objects a fetch brought.
type Objects struct {
	byID map[string]Object
}

func (objects *Objects) get(id string, kind Kind) (Object, error) {
	object, ok := objects.byID[id]
	if !ok || object.Kind != kind {
		return Object{}, fmt.Errorf("gitsmart: the server did not send %s %s", kind.name(), id)
	}
	return object, nil
}

func (objects *Objects) tree(id string) ([]Entry, error) {
	object, err := objects.get(id, Tree)
	if err != nil {
		return nil, err
	}
	return ParseTree(object.Data)
}

// Fetch downloads the commit with its tree and the files in it, without any
// history. The commit must be one a ref points at, as listed by Advertise; the
// server must support shallow fetches and the side band, which every git server
// from the last decade does (one that does not answers with an error).
func (repo *Repo) Fetch(ctx context.Context, commit string) (*Objects, error) {
	var body []byte
	body = appendPkt(body, "want "+commit+" side-band-64k agent="+repo.agentName()+"\n")
	body = appendPkt(body, "deepen 1\n")
	body = appendFlush(body)
	body = appendPkt(body, "done\n")
	request, err := repo.newRequest(ctx, http.MethodPost, "/"+UploadPack, UploadPack, body)
	if err != nil {
		return nil, err
	}
	answer, err := repo.do(request, maxPack+maxAdvertisement)
	if err != nil {
		return nil, err
	}
	pack, _, fatal, err := demux(answer)
	if err != nil {
		return nil, err
	}
	if fatal != "" {
		return nil, fmt.Errorf("gitsmart: the server said: %s", fatal)
	}
	if len(pack) > maxPack {
		return nil, ErrTooLarge
	}
	byID, err := ReadPack(pack)
	if err != nil {
		return nil, err
	}
	return &Objects{byID: byID}, nil
}

func (repo *Repo) agentName() string {
	if repo.Agent == "" {
		return "gitsmart"
	}
	return strings.Fields(repo.Agent)[0]
}

// ErrNotFile and ErrIsDirectory say what a path in a tree is not.
var (
	ErrNotFile     = errors.New("gitsmart: a folder of the repository is in the way")
	ErrIsDirectory = errors.New("gitsmart: that path is a folder")
)

// Lookup finds the file at path in the tree of commit. found is false when
// there is none.
func (objects *Objects) Lookup(commit, path string) (id string, data []byte, found bool, err error) {
	object, err := objects.get(commit, Commit)
	if err != nil {
		return "", nil, false, err
	}
	treeID, err := commitTree(object.Data)
	if err != nil {
		return "", nil, false, err
	}
	parts := strings.Split(path, "/")
	for index, name := range parts {
		entries, err := objects.tree(treeID)
		if err != nil {
			return "", nil, false, err
		}
		position := entryIndex(entries, name)
		if position < 0 {
			return "", nil, false, nil
		}
		entry := entries[position]
		if index < len(parts)-1 {
			if entry.Mode != Directory {
				return "", nil, false, ErrNotFile
			}
			treeID = entry.ID
			continue
		}
		if entry.Mode == Directory {
			return "", nil, false, ErrIsDirectory
		}
		blob, err := objects.get(entry.ID, Blob)
		if err != nil {
			return "", nil, false, err
		}
		return entry.ID, blob.Data, true, nil
	}
	return "", nil, false, nil
}

// List returns the entries of the tree at dir in commit. A folder that does not
// exist has no entries; ErrNotFile says a file is in the way of the folder.
func (objects *Objects) List(commit, dir string) ([]Entry, error) {
	object, err := objects.get(commit, Commit)
	if err != nil {
		return nil, err
	}
	treeID, err := commitTree(object.Data)
	if err != nil {
		return nil, err
	}
	if dir = strings.Trim(dir, "/"); dir != "" {
		for _, name := range strings.Split(dir, "/") {
			entries, err := objects.tree(treeID)
			if err != nil {
				return nil, err
			}
			position := entryIndex(entries, name)
			if position < 0 {
				return nil, nil
			}
			if entries[position].Mode != Directory {
				return nil, ErrNotFile
			}
			treeID = entries[position].ID
		}
	}
	return objects.tree(treeID)
}

func entryIndex(entries []Entry, name string) int {
	for index, entry := range entries {
		if entry.Name == name {
			return index
		}
	}
	return -1
}

// Replacement is a commit's worth of new objects: a file put at a path in a
// tree.
type Replacement struct {
	// Tree is the new root tree and Blob the new file.
	Tree, Blob string
	// Objects are the ones the server does not have yet: the file and every tree
	// from it up to the root.
	Objects []Object
}

// Replace puts data at path in the tree of commit (the empty tree when commit
// is empty), keeping everything else, including the mode of a file it replaces.
func (objects *Objects) Replace(commit, path string, data []byte) (Replacement, error) {
	rootID := ""
	if commit != "" {
		object, err := objects.get(commit, Commit)
		if err != nil {
			return Replacement{}, err
		}
		if rootID, err = commitTree(object.Data); err != nil {
			return Replacement{}, err
		}
	}
	blob := Object{Kind: Blob, Data: data}
	replacement := Replacement{Blob: blob.ID(), Objects: []Object{blob}}
	var err error
	if replacement.Tree, err = objects.replace(rootID, strings.Split(path, "/"), replacement.Blob, &replacement.Objects); err != nil {
		return Replacement{}, err
	}
	return replacement, nil
}

func (objects *Objects) replace(treeID string, parts []string, blob string, out *[]Object) (string, error) {
	var entries []Entry
	if treeID != "" {
		var err error
		if entries, err = objects.tree(treeID); err != nil {
			return "", err
		}
	}
	position := entryIndex(entries, parts[0])
	entry := Entry{Mode: File, Name: parts[0], ID: blob}
	if len(parts) == 1 {
		if position >= 0 {
			if entries[position].Mode == Directory {
				return "", ErrIsDirectory
			}
			entry.Mode = entries[position].Mode
		}
	} else {
		sub := ""
		if position >= 0 {
			if entries[position].Mode != Directory {
				return "", ErrNotFile
			}
			sub = entries[position].ID
		}
		id, err := objects.replace(sub, parts[1:], blob, out)
		if err != nil {
			return "", err
		}
		entry = Entry{Mode: Directory, Name: parts[0], ID: id}
	}
	if position >= 0 {
		entries[position] = entry
	} else {
		entries = append(entries, entry)
	}
	tree := Object{Kind: Tree, Data: FormatTree(entries)}
	*out = append(*out, tree)
	return tree.ID(), nil
}

// Push makes ref point at newID, which must be a commit among objects (or
// already on the server). oldID is what the ref pointed at when it was read, or
// ZeroID for a ref that does not exist: the server refuses the update if the ref
// has moved, which is the compare-and-swap. A refusal is a *RejectedError.
func (repo *Repo) Push(ctx context.Context, advert *Advertisement, refName, oldID, newID string, objects []Object) error {
	if _, ok := advert.Capability("report-status"); !ok {
		return errors.New("gitsmart: the server does not report the result of a push")
	}
	caps := "report-status agent=" + repo.agentName()
	_, sideBand := advert.Capability("side-band-64k")
	if sideBand {
		caps += " side-band-64k"
	}
	body := appendPkt(nil, oldID+" "+newID+" "+refName+"\x00 "+caps)
	body = appendFlush(body)
	body = append(body, WritePack(objects)...)
	request, err := repo.newRequest(ctx, http.MethodPost, "/"+ReceivePack, ReceivePack, body)
	if err != nil {
		return err
	}
	answer, err := repo.do(request, maxAdvertisement)
	if err != nil {
		return err
	}
	var remote string
	if sideBand {
		var progress []byte
		var fatal string
		if answer, progress, fatal, err = demux(answer); err != nil {
			return err
		}
		remote = strings.Join(strings.Fields(string(progress)+" "+fatal), " ")
	}
	return reportStatus(answer, refName, remote)
}

// reportStatus reads a push's answer: whether the pack unpacked and what became
// of the ref.
func reportStatus(answer []byte, refName, remote string) error {
	unpacked, updated := false, false
	for len(answer) > 0 {
		var line pkt
		var err error
		if line, answer, err = readPkt(answer); err != nil {
			return err
		}
		if line.flush || line.other {
			continue
		}
		text := strings.TrimRight(string(line.data), "\n")
		switch {
		case text == "unpack ok":
			unpacked = true
		case strings.HasPrefix(text, "unpack "):
			return fmt.Errorf("gitsmart: the server could not unpack the objects (%s)", text[len("unpack "):])
		case strings.HasPrefix(text, "ok "):
			updated = true
		case strings.HasPrefix(text, "ng "):
			_, reason, _ := strings.Cut(text[len("ng "):], " ")
			return &RejectedError{Ref: refName, Reason: reason, Remote: remote}
		}
	}
	if !unpacked || !updated {
		if remote != "" {
			return fmt.Errorf("gitsmart: the server did not confirm the push (%s)", remote)
		}
		return errors.New("gitsmart: the server did not confirm the push")
	}
	return nil
}
