// Package applaunch starts the program a user chose to open a file or a folder
// with, and gives Motty's window thread nothing to wait for.
//
// A file manager hands a path to another application; it does not run it. The
// two things that made that go wrong before are both about whose time the start
// spends: a platform launcher that reports the handoff to an already running
// application only once that application answers, and a child whose standard
// streams point anywhere but the null device, so a program that writes to them
// waits for a reader that is busy painting. Open returns as soon as the program
// has been started, and the program is given the null device for its standard
// streams.
package applaunch

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"unicode"
)

// Open starts executable with path as its only argument and returns once it has
// started. Both must be absolute, and must exist; path may name a file or a
// folder, since editors commonly accept either. The program outlives this call:
// nothing here waits for it to exit, and it is reaped in the background so it
// never lingers as a zombie.
func Open(executable, path string) error {
	executable, err := absoluteTarget("executable", executable)
	if err != nil {
		return err
	}
	path, err = absoluteTarget("path", path)
	if err != nil {
		return err
	}
	if _, err := os.Stat(executable); err != nil {
		return fmt.Errorf("applaunch: inspect executable: %w", err)
	}
	if _, err := os.Stat(path); err != nil {
		return fmt.Errorf("applaunch: inspect path: %w", err)
	}
	return start(command(executable, path))
}

func absoluteTarget(kind, value string) (string, error) {
	if value == "" {
		return "", fmt.Errorf("applaunch: %s is empty", kind)
	}
	for _, char := range value {
		if char < ' ' || char == '\x7f' || unicode.IsControl(char) {
			return "", fmt.Errorf("applaunch: %s contains a control character", kind)
		}
	}
	if !filepath.IsAbs(value) {
		return "", fmt.Errorf("applaunch: %q is not an absolute %s", value, kind)
	}
	return filepath.Clean(value), nil
}

// start runs command with the null device for its standard streams and returns
// without waiting for it. The wait that reaps the child runs in the background,
// where the child's exit cannot hold the caller and the child cannot become a
// zombie; the null device is closed there too, once the child is done with it.
func start(command *exec.Cmd) error {
	devNull, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("applaunch: open %s: %w", os.DevNull, err)
	}
	command.Stdin, command.Stdout, command.Stderr = devNull, devNull, devNull
	if err := command.Start(); err != nil {
		_ = devNull.Close()
		return err
	}
	go func() {
		defer devNull.Close()
		_ = command.Wait()
	}()
	return nil
}

func looksLikeBundle(executable string) bool {
	return filepath.Ext(executable) == ".app"
}
