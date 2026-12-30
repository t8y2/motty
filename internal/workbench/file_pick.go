package workbench

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/vivaui/viva/app"
)

// pickedFileReadError marks a failure to read a file the user already chose,
// as opposed to the picker itself failing. The two read differently to a user:
// one is "choose another file", the other is "that file could not be read".
type pickedFileReadError struct{ err error }

func (e *pickedFileReadError) Error() string { return e.err.Error() }
func (e *pickedFileReadError) Unwrap() error { return e.err }

func isPickedFileReadError(err error) bool {
	var readErr *pickedFileReadError
	return errors.As(err, &readErr)
}

// pickFileContent asks for one file and hands back its name and contents, so a
// flow that imports a file need not know where its bytes came from. A page
// answers through its own picker and grants the contents; the desktop answers
// at once with a path, which is read here. done runs on the window thread,
// possibly later on a page.
func (state *State) pickFileContent(options app.OpenFileOptions, done func(name string, data []byte, err error)) {
	if state.options.PickFiles != nil {
		err := state.options.PickFiles(options, func(files []app.FileRef, err error) {
			state.aiPost(func(*State) {
				switch {
				case err != nil:
					done("", nil, err)
				case len(files) == 0:
					done("", nil, app.ErrCanceled)
				case files[0].IsDir():
					done(files[0].Name(), nil, fmt.Errorf("%q is a folder", files[0].Name()))
				default:
					file := files[0]
					file.ReadAll(func(data []byte, readErr error) {
						if readErr != nil {
							readErr = &pickedFileReadError{err: readErr}
						}
						done(file.Name(), data, readErr)
					})
				}
			})
		})
		if err != nil {
			done("", nil, err)
		}
		return
	}
	paths, err := state.options.OpenFiles(options)
	if err != nil {
		done("", nil, err)
		return
	}
	if len(paths) == 0 {
		done("", nil, app.ErrCanceled)
		return
	}
	data, err := os.ReadFile(paths[0])
	if err != nil {
		err = &pickedFileReadError{err: err}
	}
	done(filepath.Base(paths[0]), data, err)
}

// pickFileContentLimited is pickFileContent for a flow with a bound: tooLarge
// says the chosen file exceeds limit, and its bytes are then neither read nor
// delivered. A page knows the size before reading, so a mis-picked large file
// costs nothing; the desktop reads one byte past the bound.
func (state *State) pickFileContentLimited(options app.OpenFileOptions, limit int64, done func(name string, data []byte, tooLarge bool, err error)) {
	if state.options.PickFiles != nil {
		err := state.options.PickFiles(options, func(files []app.FileRef, err error) {
			state.aiPost(func(*State) {
				switch {
				case err != nil:
					done("", nil, false, err)
				case len(files) == 0:
					done("", nil, false, app.ErrCanceled)
				case files[0].IsDir():
					done(files[0].Name(), nil, false, fmt.Errorf("%q is a folder", files[0].Name()))
				case files[0].Size() > limit:
					done(files[0].Name(), nil, true, nil)
				default:
					file := files[0]
					file.ReadAll(func(data []byte, readErr error) {
						if readErr == nil && int64(len(data)) > limit {
							done(file.Name(), nil, true, nil)
							return
						}
						if readErr != nil {
							readErr = &pickedFileReadError{err: readErr}
						}
						done(file.Name(), data, false, readErr)
					})
				}
			})
		})
		if err != nil {
			done("", nil, false, err)
		}
		return
	}
	paths, err := state.options.OpenFiles(options)
	if err != nil {
		done("", nil, false, err)
		return
	}
	if len(paths) == 0 {
		done("", nil, false, app.ErrCanceled)
		return
	}
	file, err := os.Open(paths[0])
	if err != nil {
		done(filepath.Base(paths[0]), nil, false, &pickedFileReadError{err: err})
		return
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err != nil {
		done(filepath.Base(paths[0]), nil, false, &pickedFileReadError{err: err})
		return
	}
	done(filepath.Base(paths[0]), data, int64(len(data)) > limit, nil)
}

// saveFileContent asks where to save data and writes it there. done runs on
// the window thread with the destination name (the path on the desktop, the
// chosen file name in a page) or "" when the dialog was canceled, and any
// write error. A page's save dialog answers through a Promise, so a caller
// must not assume done has run when this returns.
func (state *State) saveFileContent(options app.SaveFileOptions, data []byte, done func(name string, err error)) {
	state.chooseFileSave(options, func(path string, sink *app.FileSink, err error) {
		switch {
		case err != nil:
			done("", err)
		case sink != nil:
			state.writeFileSink(sink, data, done)
		case path != "":
			if err := writePrivateAtomic(path, data); err != nil {
				done("", err)
				return
			}
			done(path, nil)
		default:
			done("", nil)
		}
	})
}

// chooseFileSave returns either a native path or a browser sink. A canceled
// picker returns neither, and the callback runs on the window thread.
func (state *State) chooseFileSave(options app.SaveFileOptions, done func(string, *app.FileSink, error)) {
	if state.options.SaveTo != nil {
		err := state.options.SaveTo(options, func(sink *app.FileSink, err error) {
			posted := state.aiPost(func(*State) {
				switch {
				case errors.Is(err, app.ErrCanceled):
					done("", nil, nil)
				case err != nil:
					done("", nil, err)
				case sink == nil:
					done("", nil, errors.New("the save dialog gave no file"))
				default:
					done("", sink, nil)
				}
			})
			if !posted && sink != nil {
				_ = sink.Abort(func(error) {})
			}
		})
		if err != nil {
			state.aiPost(func(*State) { done("", nil, err) })
		}
		return
	}
	path, err := state.options.SaveFile(options)
	if errors.Is(err, app.ErrCanceled) {
		done("", nil, nil)
		return
	}
	done(path, nil, err)
}

// saveGeneratedFile selects the destination before starting the work. The
// generator runs off the window thread and streams into the chosen file.
func (state *State) saveGeneratedFile(options app.SaveFileOptions, generate func(io.Writer) error, done func(string, error)) {
	invalidate := state.options.Invalidate
	state.chooseFileSave(options, func(path string, sink *app.FileSink, err error) {
		if err != nil || path == "" && sink == nil {
			done("", err)
			return
		}
		go func() {
			var err error
			if sink != nil {
				path, err = sink.Name(), generateFileSink(sink, generate)
			} else {
				err = writePrivateAtomicWith(path, generate)
			}
			state.aiPostWithInvalidator(func(*State) { done(path, err) }, invalidate)
		}()
	})
}

// fileSinkWriter waits on a browser file operation from the generator
// goroutine. Writes are serialized and the file is committed after generation.
type fileSinkWriter struct {
	sink *app.FileSink
}

func (w fileSinkWriter) Write(data []byte) (int, error) {
	done := make(chan error, 1)
	if err := w.sink.Write(data, func(err error) { done <- err }); err != nil {
		return 0, err
	}
	if err := <-done; err != nil {
		return 0, err
	}
	return len(data), nil
}

func generateFileSink(sink *app.FileSink, generate func(io.Writer) error) (err error) {
	defer func() {
		if err != nil {
			_ = sink.Abort(func(error) {})
		}
	}()
	writer := bufio.NewWriterSize(fileSinkWriter{sink}, 64<<10)
	if err = generate(writer); err != nil {
		return err
	}
	if err = writer.Flush(); err != nil {
		return err
	}
	done := make(chan error, 1)
	if err = sink.Close(func(err error) { done <- err }); err != nil {
		return err
	}
	return <-done
}

// writeFileSink writes data into a page's file sink and commits it.
func (state *State) writeFileSink(sink *app.FileSink, data []byte, done func(name string, err error)) {
	fail := func(err error) {
		_ = sink.Abort(func(error) {})
		done("", err)
	}
	if err := sink.Write(data, func(writeErr error) {
		state.aiPost(func(*State) {
			if writeErr != nil {
				fail(writeErr)
				return
			}
			if err := sink.Close(func(closeErr error) {
				state.aiPost(func(*State) {
					if closeErr != nil {
						done("", closeErr)
						return
					}
					done(sink.Name(), nil)
				})
			}); err != nil {
				fail(err)
			}
		})
	}); err != nil {
		fail(err)
	}
}
