package spice

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/net/webdav"

	"motty/internal/desktop"
	core "motty/internal/spice"
)

var _ desktop.GuestFiles = (*Session)(nil)

// selection is a closed set of local file identities. Guest paths are only
// map keys: neither a parent directory nor a live directory listing is shared.
type selection struct {
	entries map[string]*entry
	roots   []string
	files   []*entry
	size    int64
}

type entry struct {
	os.FileInfo
	local, relative string
	children        []os.FileInfo
}

// Avoid opening every file just to answer a PROPFIND.
func (*entry) ContentType(context.Context) (string, error) { return "application/octet-stream", nil }

func selectFiles(ctx context.Context, paths []string) (*selection, error) {
	root := &entry{FileInfo: virtualRoot{}}
	s := &selection{entries: map[string]*entry{"/": root}}
	for _, p := range paths {
		p = filepath.Clean(p)
		base := filepath.Base(p)
		if !filepath.IsAbs(p) || base == "." || base == string(filepath.Separator) {
			return nil, desktop.ErrNothingToOffer
		}
		if s.entries["/"+base] != nil {
			return nil, errors.New("spice: duplicate file name in selection")
		}
		s.roots = append(s.roots, base)
		err := filepath.WalkDir(p, func(local string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if len(s.entries) > desktop.MaxOfferFiles {
				return desktop.ErrTooManyFiles
			}
			if !utf8.ValidString(d.Name()) || strings.ContainsAny(d.Name(), "\\:\x00\r\n\t") || d.Type()&os.ModeSymlink != 0 {
				return desktop.ErrNothingToOffer
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if !info.IsDir() && !info.Mode().IsRegular() {
				return desktop.ErrNothingToOffer
			}
			// DirEntry.Info on Windows can defer loading a file ID until SameFile.
			// Pin the identity now and reject changes since the directory walk.
			if info.Mode().IsRegular() {
				current, err := os.Lstat(local)
				if err != nil || !current.Mode().IsRegular() || !os.SameFile(current, info) {
					return os.ErrNotExist
				}
			}
			rel, err := filepath.Rel(filepath.Dir(p), local)
			if err != nil {
				return err
			}
			name := filepath.ToSlash(rel)
			if !fs.ValidPath(name) || len(name) > 4096 {
				return desktop.ErrPathTooLong
			}
			e := &entry{FileInfo: info, local: local, relative: name}
			parent := s.entries[path.Dir("/"+name)]
			parent.children = append(parent.children, e)
			s.entries["/"+name] = e
			if !e.IsDir() {
				s.size += e.Size()
				if s.size < 0 {
					return desktop.ErrTooManyFiles
				}
				s.files = append(s.files, e)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	if len(s.roots) == 0 {
		return nil, desktop.ErrNothingToOffer
	}
	return s, nil
}

// Refuse replacement (including a link substituted after the user copied).
func (e *entry) open() (*os.File, error) {
	info, err := os.Lstat(e.local)
	if err != nil || !info.Mode().IsRegular() || !os.SameFile(info, e.FileInfo) {
		return nil, os.ErrNotExist
	}
	f, err := os.Open(e.local)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil || !os.SameFile(actual, e.FileInfo) || actual.Size() != e.Size() || !actual.ModTime().Equal(e.ModTime()) {
		f.Close()
		return nil, os.ErrNotExist
	}
	return f, nil
}

func (s *Session) OfferPasteFiles(ctx context.Context, paths []string) error {
	if !s.clipboardShared() {
		return desktop.ErrClipboardOff
	}
	selected, err := selectFiles(ctx, paths)
	if err != nil {
		return err
	}
	handler := &webdav.Handler{FileSystem: selected, LockSystem: webdav.NewMemLS()}
	err = s.client.OfferFiles(ctx, selected.roots, handler)
	if errors.Is(err, core.ErrWebDAVUnavailable) {
		return desktop.ErrFilesUnsupported
	}
	return err
}

func (s *Session) SendDroppedFiles(ctx context.Context, paths []string, progress func(desktop.FileProgress)) (int, error) {
	if !s.clipboardShared() {
		return 0, desktop.ErrClipboardOff
	}
	selected, err := selectFiles(ctx, paths)
	if err != nil {
		return 0, err
	}
	// FILE_XFER has no directory-only record. Never report an omitted
	// empty folder as a successful transfer.
	for _, e := range selected.entries {
		if e.IsDir() && len(e.children) == 0 {
			return 0, desktop.ErrNothingToOffer
		}
	}
	var done int64
	for i, e := range selected.files {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		f, err := e.open()
		if err != nil {
			return i, err
		}
		report := func(n int64) {
			if progress != nil {
				progress(desktop.FileProgress{Name: e.relative, Size: selected.size, Done: done + n})
			}
		}
		report(0)
		err = s.client.SendFile(ctx, e.relative, e.Size(), f, report)
		f.Close()
		if errors.Is(err, core.ErrTransferUnavailable) {
			return i, desktop.ErrFilesUnsupported
		}
		if err != nil {
			return i, err
		}
		done += e.Size()
	}
	return len(selected.files), nil
}

type virtualRoot struct{}

func (virtualRoot) Name() string       { return "/" }
func (virtualRoot) Size() int64        { return 0 }
func (virtualRoot) Mode() os.FileMode  { return os.ModeDir | 0555 }
func (virtualRoot) ModTime() time.Time { return time.Time{} }
func (virtualRoot) IsDir() bool        { return true }
func (virtualRoot) Sys() any           { return nil }

func (s *selection) lookup(ctx context.Context, name string) (*entry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if name != "/" {
		name = strings.TrimSuffix(name, "/")
	}
	e := s.entries[name]
	if e == nil {
		return nil, os.ErrNotExist
	}
	return e, nil
}

func (s *selection) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	return s.lookup(ctx, name)
}

func (s *selection) OpenFile(ctx context.Context, name string, flag int, _ os.FileMode) (webdav.File, error) {
	if flag != os.O_RDONLY {
		return nil, os.ErrPermission
	}
	e, err := s.lookup(ctx, name)
	if err != nil {
		return nil, err
	}
	f := &selectedFile{ctx: ctx, entry: e, children: e.children}
	if !e.IsDir() {
		f.data, err = e.open()
		if err != nil {
			return nil, err
		}
	}
	return f, nil
}
func (*selection) Mkdir(context.Context, string, os.FileMode) error { return os.ErrPermission }
func (*selection) RemoveAll(context.Context, string) error          { return os.ErrPermission }
func (*selection) Rename(context.Context, string, string) error     { return os.ErrPermission }

type selectedFile struct {
	ctx      context.Context
	entry    *entry
	children []os.FileInfo
	data     *os.File
}

func (f *selectedFile) Stat() (os.FileInfo, error) { return f.entry, f.ctx.Err() }

func (f *selectedFile) Close() error {
	if f.data != nil {
		return f.data.Close()
	}
	return nil
}

func (f *selectedFile) Read(p []byte) (int, error) {
	if err := f.ctx.Err(); err != nil {
		return 0, err
	}
	if f.data == nil {
		return 0, os.ErrInvalid
	}
	return f.data.Read(p)
}

func (f *selectedFile) Seek(n int64, whence int) (int64, error) {
	if f.data == nil {
		return 0, os.ErrInvalid
	}
	return f.data.Seek(n, whence)
}

func (f *selectedFile) Write([]byte) (int, error) { return 0, os.ErrPermission }

func (f *selectedFile) Readdir(n int) ([]os.FileInfo, error) {
	if err := f.ctx.Err(); err != nil {
		return nil, err
	}
	if !f.entry.IsDir() {
		return nil, os.ErrInvalid
	}
	if n > 0 && len(f.children) == 0 {
		return nil, io.EOF
	}
	if n <= 0 || n > len(f.children) {
		n = len(f.children)
	}
	result := f.children[:n]
	f.children = f.children[n:]
	return result, nil
}
