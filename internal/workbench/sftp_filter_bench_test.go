package workbench

import (
	"fmt"
	"testing"

	"motty/internal/sftpclient"
)

// The worker delivers entries in name order. Size order deliberately differs.
// Measure the first display separately from edits of an already open folder.
func BenchmarkSFTPFolderFilter(b *testing.B) {
	for _, n := range []int{1000, 20000} {
		entries := make([]sftpclient.Entry, n)
		for i := range entries {
			entries[i] = sftpclient.Entry{Name: fmt.Sprintf("Report-%06d.log", i), Size: int64(i * 7919 % n)}
		}
		for _, tc := range []struct {
			name    string
			column  sftpColumnKey
			queries [2]string
		}{
			{"OpenName", sftpColumnName, [2]string{}},
			{"OpenSize", sftpColumnSize, [2]string{}},
			{"Name", sftpColumnName, [2]string{"r", "re"}},
			{"Size", sftpColumnSize, [2]string{"r", "re"}},
			{"SizeNarrow", sftpColumnSize, [2]string{"-0000", "-00000"}},
			{"SizeMiss", sftpColumnSize, [2]string{"missing", "missing1"}},
		} {
			b.Run(fmt.Sprintf("%d/%s", n, tc.name), func(b *testing.B) {
				state, view := &State{}, &sftpView{}
				folder := &view.sftpFolder
				order := sftpWindowSort{column: int(tc.column)}
				folder.sortOrder = order
				if tc.queries[0] != "" {
					folder.allRows = prepareSFTPRows(nil, entries)
					state.applySFTPFilter(view, folder, true)
				}
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					if tc.queries[0] == "" {
						*folder = sftpFolder{sortOrder: order, allRows: prepareSFTPRows(nil, entries)}
						state.applySFTPFilter(view, folder, true)
					} else {
						folder.setFilter(tc.queries[i%2])
						folder.rememberSelection()
						state.applySFTPFilter(view, folder, false)
						i++
					}
				}
			})
		}
	}
}
