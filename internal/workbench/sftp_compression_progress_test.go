package workbench

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestLocalCompressReportsInputBytesDuringPacking(t *testing.T) {
	const size = 100_000
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "data"), make([]byte, size), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, suffix := range []string{".zip", ".tar.gz"} {
		t.Run(suffix, func(t *testing.T) {
			var total int64
			var sawPartial bool
			err := localCompress(context.Background(), dir, []string{"data"}, filepath.Join(dir, "packed"+suffix), func(delta int64) {
				total += delta
				if total > 0 && total < size {
					sawPartial = true
				}
			})
			if err != nil {
				t.Fatal(err)
			}
			if !sawPartial || total != size {
				t.Fatalf("partial progress = %t, total input bytes = %d, want %d", sawPartial, total, size)
			}
		})
	}
}
