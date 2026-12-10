package workbench

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"fmt"
	"io"
	"math"
	"strconv"

	"motty/internal/sshconn"
)

// runSFTPRemoteCompression reads GNU tar's own write checkpoints. Other tar
// implementations and existing user-supplied TAR_OPTIONS keep their defaults.
func runSFTPRemoteCompression(ctx context.Context, conn Connection, target, command string, report func(int64)) ([]byte, error) {
	stream, ok := conn.(interface {
		ExecStream(context.Context, string, io.Writer) (sshconn.ExecResult, error)
	})
	if suffix := compressSuffix(target); !ok || (suffix != ".tar.gz" && suffix != ".tgz") {
		return conn.RunCommand(ctx, command, maxExtractOutput)
	}
	// Probe once before running the original command. Its paths and quoting are
	// untouched, and no worker needs to walk the directory or poll the server.
	marker := "MOTTY_TAR_" + rand.Text() + "_"
	probe := "if [ -z \"${TAR_OPTIONS:-}\" ]; then case \"$(LC_ALL=C tar --checkpoint-action=echo --version 2>/dev/null)\" in " +
		"'tar (GNU tar) '*) export TAR_OPTIONS='--blocking-factor=20 --checkpoint=1024 --checkpoint-action=echo=" + marker + "%u';; esac; fi; "
	reader, writer := io.Pipe()
	drained := make(chan struct{})
	var output []byte
	var truncated bool
	go func() {
		defer close(drained)
		output, truncated = readArchiveCheckpoints(reader, marker, report)
	}()
	result, err := stream.ExecStream(ctx, probe+command, writer)
	writer.Close()
	<-drained
	if truncated {
		return output, fmt.Errorf("%w: limit %d bytes", sshconn.ErrCommandOutputTooLarge, maxExtractOutput)
	}
	if err == nil && result.ExitCode != 0 {
		err = fmt.Errorf("exit status %d", result.ExitCode)
	}
	return output, err
}

func readArchiveCheckpoints(input io.Reader, marker string, report func(int64)) (output []byte, truncated bool) {
	reader := bufio.NewReaderSize(input, maxExtractOutput)
	var continued bool
	for {
		line, err := reader.ReadSlice('\n')
		if err == nil && !continued {
			// The diagnostic prefix can be localized. Only the per-run marker
			// and the record number following it belong to our protocol.
			if _, suffix, ok := bytes.Cut(line, []byte(marker)); ok {
				record, parseErr := strconv.ParseUint(string(bytes.TrimSuffix(suffix, []byte("\n"))), 10, 63)
				const recordBytes = 20 * 512
				if parseErr == nil && record > 0 && record <= math.MaxInt64/recordBytes {
					// GNU tar calls the hook immediately before writing this record.
					report((int64(record) - 1) * recordBytes)
					continue
				}
			}
		}
		kept := min(len(line), maxExtractOutput-len(output))
		output = append(output, line[:kept]...)
		truncated = truncated || kept < len(line)
		continued = err == bufio.ErrBufferFull
		if err != nil && !continued {
			return output, truncated
		}
	}
}
