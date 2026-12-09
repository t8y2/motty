package zmodem

import (
	"bytes"
	"errors"
	"testing"
)

type pendingReceive struct {
	bytes.Buffer
	committed, closed bool
	commitErr         error
}

func (f *pendingReceive) Commit() error {
	f.committed = true
	return f.commitErr
}

func (f *pendingReceive) Close() error {
	f.closed = true
	return nil
}

func TestReceiverCommitsOnlyAtTheMatchingEndOfAFile(t *testing.T) {
	for _, stop := range []byte{zEOF, zFIN, zCAN, zFILE} {
		t.Run(frameName(stop), func(t *testing.T) {
			file := new(pendingReceive)
			r := &Receiver{file: file, position: 8}
			r.header(header{kind: zEOF, position: 7})
			if file.closed || file.committed {
				t.Fatal("a stale EOF finished the file")
			}
			r.header(header{kind: stop, position: 8})
			if want := stop == zEOF; file.committed != want || file.closed == want {
				t.Fatalf("committed=%v, closed=%v after %s", file.committed, file.closed, frameName(stop))
			}
		})
	}
	err := errors.New("publish failed")
	r := &Receiver{file: &pendingReceive{commitErr: err}}
	r.header(header{kind: zEOF})
	if !errors.Is(r.Err(), err) || r.Progress().Files != 0 {
		t.Fatalf("failed commit: files=%d, error=%v", r.Progress().Files, r.Err())
	}
}
