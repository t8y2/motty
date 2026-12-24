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
			name      string
			column    sftpColumnKey
			queries   [2]string
			mode      sftpFilterMode
			matchCase bool
		}{
			{"OpenName", sftpColumnName, [2]string{}, sftpFilterNormal, false},
			{"OpenSize", sftpColumnSize, [2]string{}, sftpFilterNormal, false},
			{"Name", sftpColumnName, [2]string{"r", "re"}, sftpFilterNormal, false},
			{"NameCase", sftpColumnName, [2]string{"Report", "report"}, sftpFilterNormal, true},
			{"Size", sftpColumnSize, [2]string{"r", "re"}, sftpFilterNormal, false},
			{"SizeNarrow", sftpColumnSize, [2]string{"-0000", "-00000"}, sftpFilterNormal, false},
			{"SizeMiss", sftpColumnSize, [2]string{"missing", "missing1"}, sftpFilterNormal, false},
			{"Wildcard", sftpColumnSize, [2]string{"*.log", "Report-*.log"}, sftpFilterWildcard, false},
			{"Regexp", sftpColumnSize, [2]string{`^Report-0[0-9]{5}\.log$`, `^Report-[0-9]{6}\.log$`}, sftpFilterRegexp, false},
		} {
			b.Run(fmt.Sprintf("%d/%s", n, tc.name), func(b *testing.B) {
				state, view := &State{}, &sftpView{}
				folder := &view.sftpFolder
				order := sftpWindowSort{column: int(tc.column)}
				folder.sortOrder = order
				folder.filterMode, folder.filterMatchCase = tc.mode, tc.matchCase
				if tc.queries[0] != "" {
					folder.allRows = prepareSFTPRows(nil, entries)
					state.applySFTPFilter(view, folder, true)
				}
				b.ReportAllocs()
				i := 0
				for b.Loop() {
					if tc.queries[0] == "" {
						*folder = sftpFolder{sortOrder: order, allRows: prepareSFTPRows(nil, entries), filterMode: tc.mode, filterMatchCase: tc.matchCase}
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
