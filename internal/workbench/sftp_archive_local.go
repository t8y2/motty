package workbench

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
)

// localArchiveEntry is one name a local pack stores: the entry itself and,
// inside a folder, everything under it.
type localArchiveEntry struct {
	name string // slash separated, relative to the packed folder
	path string
	info fs.FileInfo
}

// localCompress packs names, all of them inside directory, into destination on
// this machine. The archive keeps the shape the server's tools produce: every
// name is stored as the folder lists it, so one entry and a whole selection
// pack the same way, and the archive's root holds the selection and nothing
// else.
//
// A symbolic link is left out rather than followed. Following one would store
// another folder's bytes under this folder's names, and a dangling link has
// nothing to store; the server-side rule leaves links out of a selection for
// the same reason.
func localCompress(ctx context.Context, directory string, names []string, destination string) error {
	if len(names) == 0 {
		return errors.New("no entries to pack")
	}
	// O_EXCL keeps the publishing rule the server-side pack keeps with link(2):
	// an archive never replaces a file, a folder or a dangling link.
	file, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	packed := false
	defer func() {
		closeErr := file.Close()
		if packed && closeErr != nil {
			// The bytes never reached the disk whole, so the archive is not an
			// archive: it is removed rather than reported as one.
			os.Remove(destination)
		}
		if !packed {
			// A pack that failed or was canceled leaves no half archive behind.
			os.Remove(destination)
		}
	}()
	add, finish, err := localArchiveWriter(ctx, file, compressSuffix(destination))
	if err != nil {
		return err
	}
	if err := walkLocalArchive(ctx, directory, names, add); err != nil {
		return err
	}
	if err := finish(); err != nil {
		return err
	}
	packed = true
	return nil
}

// localArchiveWriter returns the callback that stores one entry and the one
// that closes the archive, for the format the destination names.
func localArchiveWriter(ctx context.Context, file *os.File, suffix string) (func(localArchiveEntry) error, func() error, error) {
	switch suffix {
	case ".zip":
		writer := zip.NewWriter(file)
		return func(entry localArchiveEntry) error {
			header := &zip.FileHeader{Name: entry.name, Method: zip.Deflate, Modified: entry.info.ModTime()}
			header.SetMode(entry.info.Mode())
			if entry.info.IsDir() {
				header.Name += "/"
			}
			target, err := writer.CreateHeader(header)
			if err != nil || !entry.info.Mode().IsRegular() {
				return err
			}
			return copyLocalArchiveEntry(ctx, target, entry.path)
		}, writer.Close, nil
	case ".tar.gz", ".tgz":
		compressed := gzip.NewWriter(file)
		writer := tar.NewWriter(compressed)
		return func(entry localArchiveEntry) error {
				header, err := tar.FileInfoHeader(entry.info, "")
				if err != nil {
					return err
				}
				header.Name = entry.name
				if entry.info.IsDir() {
					header.Name += "/"
				}
				if err := writer.WriteHeader(header); err != nil || !entry.info.Mode().IsRegular() {
					return err
				}
				return copyLocalArchiveEntry(ctx, writer, entry.path)
			}, func() error {
				if err := writer.Close(); err != nil {
					return err
				}
				return compressed.Close()
			}, nil
	}
	return nil, nil, errors.New("unsupported archive name")
}

func copyLocalArchiveEntry(ctx context.Context, target io.Writer, name string) error {
	content, err := os.Open(name)
	if err != nil {
		return err
	}
	defer content.Close()
	buffer := make([]byte, 32<<10)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		read, err := content.Read(buffer)
		if read > 0 {
			if _, writeErr := target.Write(buffer[:read]); writeErr != nil {
				return writeErr
			}
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

// walkLocalArchive visits every name the selection stores: the entry itself and
// everything under it, in name order, named from the packed folder.
func walkLocalArchive(ctx context.Context, directory string, names []string, visit func(localArchiveEntry) error) error {
	for _, name := range names {
		root := filepath.Join(directory, name)
		err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if entry.Type()&fs.ModeSymlink != 0 {
				return nil
			}
			relative, err := filepath.Rel(directory, current)
			if err != nil {
				return err
			}
			info, err := entry.Info()
			if err != nil {
				return err
			}
			return visit(localArchiveEntry{name: filepath.ToSlash(relative), path: current, info: info})
		})
		if err != nil {
			return err
		}
	}
	return nil
}
