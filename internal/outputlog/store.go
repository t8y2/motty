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
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"motty/internal/sftpclient"
)

const (
	segmentSize   = 64 << 20
	directorySize = 1 << 30
	index         = ".motty-output"
)

var ErrFull = errors.New("terminal output log directory is full")

// Keep one budget for simultaneous sessions, including tabs in other windows.
// Disk operations only run on log writers, never on the terminal pump.
type budget struct {
	sync.Mutex
	refs int
	used int64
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
	root                     *os.Root
	dir                      string
	budget                   *budget
	prefix                   string
	part                     int
	file                     *os.File
	name                     string
	size                     int64
	sum                      hash.Hash
	days                     int
	nextSweep                time.Time
	segmentLimit, totalLimit int64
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
func Open(directory, host string, at time.Time, days int) (*Writer, error) {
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
	w := &Writer{
		root: root, dir: dir, budget: acquire(dir), days: days,
		segmentLimit: segmentSize, totalLimit: directorySize, sum: sha256.New(),
	}
	label := host[:strings.LastIndexByte(host, '~')]
	w.prefix = filepath.Join(host, fmt.Sprintf("%s-%s-%x", label, at.Format("2006-01-02_15-04-05"), randomID()))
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

// SetRetention changes the expiry policy on the writer's next pass.
func (w *Writer) SetRetention(days int) {
	if days != w.days {
		w.days = days
		w.nextSweep = time.Time{}
	}
}

func (w *Writer) startPart() error {
	if w.budget.used >= w.totalLimit {
		return ErrFull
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
	return nil
}

// splitText keeps a split UTF-8 character in the next part even when
// its final bytes have not arrived yet. Invalid input must make progress.
func splitText(p []byte, space int) int {
	n := min(len(p), space)
	if n == 0 || space-n >= utf8.UTFMax-1 {
		return n
	}
	for i := n - 1; i >= 0 && space-i < utf8.UTFMax; i-- {
		if !utf8.RuneStart(p[i]) {
			continue
		}
		if !utf8.FullRune(p[i:]) {
			return i
		}
		_, size := utf8.DecodeRune(p[i:])
		if i+size > space {
			return i
		}
		break
	}
	return n
}

// Write carries a line's original timestamp across file boundaries.
func (w *Writer) Write(p []byte) (int, error) {
	w.budget.Lock()
	defer w.budget.Unlock()
	if w.file == nil {
		return 0, fs.ErrClosed
	}
	if now := time.Now(); now.After(w.nextSweep) || w.budget.used+int64(len(p)) > w.totalLimit {
		if err := w.sweep(now); err != nil {
			return 0, err
		}
	}
	written := 0
	for len(p) > 0 {
		space := int(w.segmentLimit - w.size)
		remaining := int(w.totalLimit - w.budget.used)
		n := splitText(p, min(space, remaining))
		if n <= 0 {
			if remaining <= space {
				return written, ErrFull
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
	err := errors.Join(w.finishPart(), w.root.Close())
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

// Only inspect direct child directories. Never recurse into user folders or
// follow links. Unsealed parts (including those left by a crash) count toward
// the cap but are never candidates for removal.
func (w *Writer) sweep(now time.Time) error {
	var used int64
	hosts, err := fs.ReadDir(w.root.FS(), ".")
	if err != nil {
		return err
	}
	cutoff := now.AddDate(0, 0, -w.days)
	for _, host := range hosts {
		if !host.IsDir() || !hostName.MatchString(host.Name()) {
			continue
		}
		entries, err := fs.ReadDir(w.root.FS(), host.Name())
		if err != nil {
			return err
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
				return err
			}
			if !info.Mode().IsRegular() {
				continue
			}
			if w.days > 0 && info.ModTime().Before(cutoff) {
				removed, err := w.removeExpired(name, info)
				if err != nil {
					return err
				}
				if removed {
					continue
				}
			}
			used += info.Size()
		}
	}
	w.budget.used = used
	w.nextSweep = now.Add(24 * time.Hour)
	return nil
}

func (w *Writer) removeExpired(name string, info fs.FileInfo) (bool, error) {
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
