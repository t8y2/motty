// Package outputlog stores automatic, plain-text terminal logs. Manual exports
// never enter the rotation or retention policy.
package outputlog

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"motty/internal/sftpclient"
)

// The limits a new writer starts with and the bounds the settings page
// offers. The per-directory limit is MaxFiles parts, each capped at
// SegmentBytes, so the directory never holds more than their product.
const (
	DefaultSegmentMiB = 64
	MinSegmentMiB     = 1
	MaxSegmentMiB     = 1024
	DefaultMaxFiles   = 16
	MinMaxFiles       = 1
	MaxMaxFiles       = 1000
	index             = ".motty-output"
)

var ErrFull = errors.New("terminal output log directory is full")

// Config is the rotation and retention policy for one directory. Simultaneous
// writers in the same directory share the limits.
type Config struct {
	RetentionDays int
	SegmentBytes  int64
	MaxFiles      int
}

func (cfg Config) normalized() Config {
	if cfg.SegmentBytes <= 0 {
		cfg.SegmentBytes = DefaultSegmentMiB << 20
	}
	if cfg.MaxFiles <= 0 {
		cfg.MaxFiles = DefaultMaxFiles
	}
	return cfg
}

// Keep one budget for simultaneous sessions, including tabs in other windows.
// Disk operations only run on log writers, never on the terminal pump.
type budget struct {
	sync.Mutex
	refs  int
	used  int64
	files int
}

var directories = struct {
	sync.Mutex
	entries map[string]*budget
}{entries: make(map[string]*budget)}

func acquire(path string) *budget {
	directories.Lock()
	defer directories.Unlock()
	b := directories.entries[path]
	if b == nil {
		b = &budget{}
		directories.entries[path] = b
	}
	b.refs++
	return b
}

func release(path string) {
	directories.Lock()
	defer directories.Unlock()
	b := directories.entries[path]
	b.refs--
	if b.refs == 0 {
		delete(directories.entries, path)
	}
}

type Writer struct {
	root         *os.Root
	dir          string
	budget       *budget
	prefix       string
	part         int
	file         *os.File
	name         string
	size         int64
	sum          hash.Hash
	days         int
	nextSweep    time.Time
	segmentLimit int64
	maxFiles     int
	pending      [utf8.UTFMax - 1]byte
	pendingSize  int
}

func (w *Writer) totalLimit() int64 {
	return int64(w.maxFiles) * w.segmentLimit
}

// HostFolder keeps the visible asset name while separating homonyms. Leave
// room for the time, session ID and part number in the file name as well.
func HostFolder(label string, id [sha256.Size]byte) string {
	var name strings.Builder
	for _, r := range label {
		if name.Len() >= 96 {
			break
		}
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("._- ", r) {
			r = '_'
		}
		name.WriteRune(r)
	}
	value := strings.Trim(name.String(), ". ")
	if value == "" {
		value = "host"
	}
	return fmt.Sprintf("%s~%x", sftpclient.SafeLocalComponent(value), id[:5])
}

// Open requires an existing, explicitly chosen directory. Never recreate a
// missing volume or silently fall back to the working directory.
func Open(directory, host string, at time.Time, cfg Config) (*Writer, error) {
	if !filepath.IsAbs(directory) || filepath.Base(host) != host || !filepath.IsLocal(host) || !hostName.MatchString(host) {
		return nil, fs.ErrInvalid
	}
	dir, err := filepath.EvalSymlinks(directory)
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	cfg = cfg.normalized()
	w := &Writer{
		root: root, dir: dir, budget: acquire(dir), days: cfg.RetentionDays,
		segmentLimit: cfg.SegmentBytes, maxFiles: cfg.MaxFiles, sum: sha256.New(),
	}
	label := host[:strings.LastIndexByte(host, '~')]
	w.prefix = filepath.Join(host, fmt.Sprintf("motty-%s-%s-%x", label, at.Format("2006-01-02_15-04-05"), randomID()))
	w.budget.Lock()
	defer w.budget.Unlock()
	for _, name := range []string{index, host} {
		if err = w.ensureDirectory(name); err != nil {
			break
		}
	}
	if err == nil {
		err = w.sweep(time.Now())
	}
	if err == nil {
		err = w.startPart()
	}
	if err != nil {
		root.Close()
		release(dir)
		return nil, err
	}
	return w, nil
}

func randomID() [8]byte {
	var id [8]byte
	rand.Read(id[:])
	return id
}

func (w *Writer) ensureDirectory(name string) error {
	if err := w.root.Mkdir(name, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return err
	}
	info, err := w.root.Lstat(name)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fs.ErrInvalid
	}
	return nil
}

// SetPolicy changes retention and size limits on the writer's next pass. A
// changed limit triggers a sweep, which trims a directory that is now over.
func (w *Writer) SetPolicy(cfg Config) {
	cfg = cfg.normalized()
	w.budget.Lock()
	defer w.budget.Unlock()
	if cfg.RetentionDays != w.days || cfg.SegmentBytes != w.segmentLimit || cfg.MaxFiles != w.maxFiles {
		w.days, w.segmentLimit, w.maxFiles = cfg.RetentionDays, cfg.SegmentBytes, cfg.MaxFiles
		w.nextSweep = time.Time{}
	}
}

func (w *Writer) startPart() error {
	for w.budget.files >= w.maxFiles || w.budget.used > w.totalLimit() {
		removed, err := w.evictOldest()
		if err != nil {
			return err
		}
		if !removed {
			return ErrFull
		}
	}
	w.part++
	w.name = fmt.Sprintf("%s-%04d.txt", w.prefix, w.part)
	file, err := w.root.OpenFile(w.name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	w.file = file
	w.sum.Reset()
	w.size = 0
	w.budget.files++
	return nil
}

// splitText keeps complete UTF-8 characters together at a segment boundary.
// A truncated final sequence passed by Close is treated as raw bytes.
func splitText(p []byte, space int) int {
	n := min(len(p), space)
	if n == 0 || space-n >= utf8.UTFMax-1 {
		return n
	}
	for i := n - 1; i >= 0 && space-i < utf8.UTFMax; i-- {
		if !utf8.RuneStart(p[i]) {
			continue
		}
		_, size := utf8.DecodeRune(p[i:])
		if i+size > space {
			return i
		}
		break
	}
	return n
}

// Write buffers an incomplete UTF-8 character across calls so segment and
// directory limits can be applied once the character's full size is known.
func (w *Writer) Write(p []byte) (int, error) {
	w.budget.Lock()
	defer w.budget.Unlock()
	if w.file == nil {
		return 0, fs.ErrClosed
	}
	if len(p) == 0 {
		return 0, nil
	}

	carried := w.pendingSize
	if carried > 0 {
		p = append(append(make([]byte, 0, carried+len(p)), w.pending[:carried]...), p...)
	}
	end := len(p)
	for i := end - 1; i >= 0 && end-i < utf8.UTFMax; i-- {
		if utf8.RuneStart(p[i]) {
			if !utf8.FullRune(p[i:]) {
				end = i
			}
			break
		}
	}
	if end == 0 {
		w.pendingSize = copy(w.pending[:], p)
		return len(p) - carried, nil
	}

	n, err := w.writeText(p[:end])
	if err != nil {
		w.pendingSize = copy(w.pending[:], p[min(n, carried):carried])
		return max(n-carried, 0), err
	}
	w.pendingSize = copy(w.pending[:], p[end:])
	return len(p) - carried, nil
}

// writeText applies rotation and retention while the directory budget is locked.
func (w *Writer) writeText(p []byte) (int, error) {
	if w.size >= w.segmentLimit {
		if err := w.finishPart(); err != nil {
			return 0, err
		}
		if err := w.startPart(); err != nil {
			return 0, err
		}
	}
	if now := time.Now(); now.After(w.nextSweep) || w.budget.files > w.maxFiles || w.budget.used > w.totalLimit() {
		if err := w.sweep(now); err != nil {
			return 0, err
		}
	}
	if w.budget.files > w.maxFiles || w.budget.used > w.totalLimit() {
		return 0, ErrFull
	}
	written := 0
	for len(p) > 0 {
		if w.size >= w.segmentLimit {
			if err := w.finishPart(); err != nil {
				return written, err
			}
			if err := w.startPart(); err != nil {
				return written, err
			}
		}
		space := w.segmentLimit - w.size
		remaining := w.totalLimit() - w.budget.used
		if remaining <= 0 {
			removed, err := w.evictOldest()
			if err != nil {
				return written, err
			}
			if !removed {
				return written, ErrFull
			}
			continue
		}
		bound := min(space, remaining)
		n := splitText(p, int(min(bound, int64(len(p)+utf8.UTFMax))))
		if n <= 0 {
			if remaining <= space {
				removed, err := w.evictOldest()
				if err != nil {
					return written, err
				}
				if removed {
					continue
				}
				// Only the current part is left to remove: rotate it.
				if w.size == 0 {
					return written, ErrFull
				}
			}
			if err := w.finishPart(); err != nil {
				return written, err
			}
			if err := w.startPart(); err != nil {
				return written, err
			}
			continue
		}
		count, err := w.file.Write(p[:n])
		w.sum.Write(p[:count])
		w.size += int64(count)
		w.budget.used += int64(count)
		written += count
		if err != nil {
			return written, err
		}
		p = p[count:]
	}
	return written, nil
}

func (w *Writer) Close() error {
	w.budget.Lock()
	defer w.budget.Unlock()
	if w.root == nil {
		return nil
	}
	var writeErr error
	if w.pendingSize > 0 && w.file != nil {
		_, writeErr = w.writeText(w.pending[:w.pendingSize])
		w.pendingSize = 0
	}
	err := errors.Join(writeErr, w.finishPart(), w.root.Close())
	w.root = nil
	release(w.dir)
	return err
}

// Only a successfully closed part earns a receipt. Bind it to both the
// relative name and the contents so a replacement or edited file is spared.
func receipt(name string) string {
	return filepath.Join(index, fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.ToSlash(name)))))
}

func (w *Writer) finishPart() error {
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	if err != nil {
		return err
	}
	file, err := w.root.OpenFile(receipt(w.name), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	_, err = file.Write(w.sum.Sum(nil))
	return errors.Join(err, file.Close())
}

var hostName = regexp.MustCompile(`^.+~[a-f0-9]{10}$`)
var partName = regexp.MustCompile(`^.+-[0-9]{4}-[0-9]{2}-[0-9]{2}_[0-9]{2}-[0-9]{2}-[0-9]{2}-[a-f0-9]{16}-[0-9]{4,}\.txt$`)

type storedPart struct {
	name string
	info fs.FileInfo
}

// Only inspect direct child directories. Never recurse into user folders or
// follow links. Unsealed parts (including those left by a crash) count toward
// the limits but are never candidates for removal.
func (w *Writer) listParts() ([]storedPart, error) {
	var parts []storedPart
	hosts, err := fs.ReadDir(w.root.FS(), ".")
	if err != nil {
		return nil, err
	}
	for _, host := range hosts {
		if !host.IsDir() || !hostName.MatchString(host.Name()) {
			continue
		}
		entries, err := fs.ReadDir(w.root.FS(), host.Name())
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			if !entry.Type().IsRegular() || !partName.MatchString(entry.Name()) {
				continue
			}
			name := filepath.Join(host.Name(), entry.Name())
			info, err := w.root.Lstat(name)
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			if err != nil {
				return nil, err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			parts = append(parts, storedPart{name: name, info: info})
		}
	}
	return parts, nil
}

// candidates returns the sealed parts oldest first. A part whose receipt does
// not verify is still tried, and removeSealed declines it.
func (w *Writer) candidates(parts []storedPart) []storedPart {
	candidates := make([]storedPart, 0, len(parts))
	for _, part := range parts {
		key := receipt(part.name)
		stamp, err := w.root.Lstat(key)
		if err != nil || !stamp.Mode().IsRegular() || stamp.Size() != sha256.Size {
			continue
		}
		candidates = append(candidates, part)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].info.ModTime().Equal(candidates[j].info.ModTime()) {
			return candidates[i].info.ModTime().Before(candidates[j].info.ModTime())
		}
		return candidates[i].name < candidates[j].name
	})
	return candidates
}

func (w *Writer) evictOldest() (bool, error) {
	parts, err := w.listParts()
	if err != nil {
		return false, err
	}
	for _, candidate := range w.candidates(parts) {
		removed, err := w.removeSealed(candidate.name, candidate.info)
		if err != nil {
			return false, err
		}
		if removed {
			w.budget.files--
			w.budget.used -= candidate.info.Size()
			if w.budget.files < 0 {
				w.budget.files = 0
			}
			if w.budget.used < 0 {
				w.budget.used = 0
			}
			return true, nil
		}
	}
	return false, nil
}

func (w *Writer) sweep(now time.Time) error {
	parts, err := w.listParts()
	if err != nil {
		return err
	}
	cutoff := now.AddDate(0, 0, -w.days)
	kept := parts[:0]
	for _, part := range parts {
		if w.days > 0 && part.info.ModTime().Before(cutoff) {
			removed, err := w.removeSealed(part.name, part.info)
			if err != nil {
				return err
			}
			if removed {
				continue
			}
		}
		kept = append(kept, part)
	}
	var used int64
	for _, part := range kept {
		used += part.info.Size()
	}
	w.budget.used = used
	w.budget.files = len(kept)
	candidates := w.candidates(kept)
	for i := 0; i < len(candidates) && (w.budget.files > w.maxFiles || w.budget.used > w.totalLimit()); i++ {
		candidate := candidates[i]
		removed, err := w.removeSealed(candidate.name, candidate.info)
		if err != nil {
			return err
		}
		if removed {
			w.budget.files--
			w.budget.used -= candidate.info.Size()
		}
	}
	w.nextSweep = now.Add(24 * time.Hour)
	return nil
}

func (w *Writer) removeSealed(name string, info fs.FileInfo) (bool, error) {
	key := receipt(name)
	stamp, err := w.root.Lstat(key)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !stamp.Mode().IsRegular() || stamp.Size() != sha256.Size {
		return false, nil
	}
	want, err := w.root.ReadFile(key)
	if err != nil {
		return false, err
	}
	file, err := w.root.Open(name)
	if err != nil {
		return false, err
	}
	sum := sha256.New()
	_, err = io.Copy(sum, file)
	if err = errors.Join(err, file.Close()); err != nil {
		return false, err
	}
	if !bytes.Equal(want, sum.Sum(nil)) {
		return false, nil
	}
	current, err := w.root.Lstat(name)
	if err != nil {
		return false, err
	}
	if !os.SameFile(info, current) || info.Size() != current.Size() || !info.ModTime().Equal(current.ModTime()) {
		return false, nil
	}
	if err = w.root.Remove(name); err != nil {
		return false, err
	}
	return true, w.root.Remove(key)
}
