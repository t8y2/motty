package sftpclient

import (
	"bufio"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// Only descriptions of files that leave the owner out are changed. All else a
// server sends reaches the library as it came, even what is no packet.
func TestOwnerReaderMarksUnreportedOwners(t *testing.T) {
	number := func(n int) string { return string(binary.BigEndian.AppendUint32(nil, uint32(n))) }
	text := func(s string) string { return number(len(s)) + s }
	id, size, mode, times := number(7), number(0)+number(42), number(0o100644), number(1)+number(2)
	root, none := number(0)+number(0), "\xff\xff\xff\xff\xff\xff\xff\xff"
	attrs := func(values string) string { return text("\x69" + id + values) }
	list := func(count int, entries ...string) string {
		return text("\x68" + id + number(count) + strings.Join(entries, ""))
	}
	entry := func(name, values string) string { return text(name) + text("-rw-r--r-- "+name) + values }
	bare, marked := number(13)+size+mode+times, number(15)+size+none+mode+times
	const more = 1 << 31
	extra := number(2) + text("a") + text("1") + text("b") + text("")

	for _, test := range []struct {
		name, sent, want string
		last             bool // the stream ends with it
	}{
		{name: "path", sent: attrs(bare), want: attrs(marked)},
		{name: "path of which nothing is told", sent: attrs(number(0)), want: attrs(number(2) + none)},
		{name: "path of root", sent: attrs(number(7) + size + root + mode)},
		{
			name: "listing",
			sent: list(4, entry("a", bare), entry("b", number(7)+size+root+mode), entry("c", number(more|4)+mode+extra), entry("d", bare)),
			want: list(4, entry("a", marked), entry("b", number(7)+size+root+mode), entry("c", number(more|6)+none+mode+extra), entry("d", marked)),
		},
		{name: "empty listing", sent: list(0)},
		{name: "listing of fewer than it says", sent: list(2, entry("a", bare))},
		{name: "listing with a name past its end", sent: list(1, number(1<<30)+"a")},
		{name: "other reply", sent: text("\x65" + id + number(0))},
		{name: "path without its size", sent: attrs(number(1) + "\x00")},
		{name: "short packet", sent: text("\x69")},
		{name: "empty packet", sent: text("")},
		{name: "cut off in a path", sent: attrs(bare)[:15], last: true},
		{name: "cut off in the length", sent: "\x00\x00", last: true},
		{name: "greeting", sent: "Welcome!\r\n", last: true},
	} {
		if test.want == "" {
			test.want = test.sent
		}
		// A packet read wrongly would put the ones after it out of step.
		sent, want := attrs(bare)+test.sent, attrs(marked)+test.want
		if !test.last {
			sent, want = sent+attrs(bare), want+attrs(marked)
		}
		for _, replies := range []io.Reader{strings.NewReader(sent), iotest.OneByteReader(strings.NewReader(sent))} {
			got, err := io.ReadAll(iotest.OneByteReader(&ownerReader{replies: bufio.NewReader(replies)}))
			if err != nil || string(got) != want {
				t.Errorf("%s: read %q, %v, want %q", test.name, got, err, want)
			}
		}
	}
}
