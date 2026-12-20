//go:build js && wasm

package knownhosts

import (
	"bytes"
	"testing"
)

func TestWebBackupMergeAndRead(t *testing.T) {
	initial := []byte("# preserved\nexisting key\n")
	var saved []byte
	saves := 0
	SetWebFile(func() ([]byte, error) { return initial, nil }, func(path string, data []byte) error {
		if path != "/motty/known_hosts" {
			t.Fatalf("path = %q", path)
		}
		saved = append([]byte(nil), data...)
		saves++
		return nil
	})
	file := New("/motty/known_hosts")
	if err := file.Merge("existing key\nnew key\nnew key\n"); err != nil {
		t.Fatal(err)
	}
	want := []byte("# preserved\nexisting key\nnew key\n")
	got, err := file.Read()
	if err != nil || !bytes.Equal(got, want) || !bytes.Equal(saved, want) {
		t.Fatalf("read = %q, saved = %q, error = %v", got, saved, err)
	}
	got[0] = '!'
	again, _ := file.Read()
	if !bytes.Equal(again, want) {
		t.Fatal("read aliases storage")
	}
	if err := file.Merge("new key\n"); err != nil {
		t.Fatal(err)
	}
	if saves != 1 {
		t.Fatalf("duplicate merge saved %d times", saves)
	}
}
