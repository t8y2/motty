package sftpclient

import (
	"bufio"
	"encoding/binary"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

// Only the description of one path that leaves the owner out is changed. All
// else a server sends reaches the library as it came, even what is no packet.
func TestOwnerReaderMarksAnUnreportedOwner(t *testing.T) {
	const (
		id    = "\x00\x00\x00\x07"
		size  = "\x00\x00\x00\x00\x00\x00\x00\x2a"
		root  = "\x00\x00\x00\x00\x00\x00\x00\x00"
		none  = "\xff\xff\xff\xff\xff\xff\xff\xff"
		mode  = "\x00\x00\x81\xa4"
		times = "\x00\x00\x00\x01\x00\x00\x00\x02"
	)
	packet := func(body string) string {
		return string(binary.BigEndian.AppendUint32(nil, uint32(len(body)))) + body
	}
	attrs := func(flags, values string) string { return packet("\x69" + id + "\x00\x00\x00" + flags + values) }
	for _, test := range []struct {
		name, sent, want string
		last             bool // the stream ends with it
	}{
		{name: "all but the owner", sent: attrs("\x0d", size+mode+times), want: attrs("\x0f", size+none+mode+times)},
		{name: "mode", sent: attrs("\x04", mode), want: attrs("\x06", none+mode)},
		{name: "nothing", sent: attrs("\x00", ""), want: attrs("\x02", none)},
		{name: "root", sent: attrs("\x07", size+root+mode)},
		{name: "listing", sent: packet("\x68" + id + "\x00\x00\x00\x04" + mode)},
		{name: "short packet", sent: packet("\x69")},
		{name: "empty packet", sent: packet("")},
		{name: "size left out", sent: attrs("\x01", "\x00")},
		{name: "cut off in the size", sent: attrs("\x05", size+mode)[:15], last: true},
		{name: "cut off in the length", sent: "\x00\x00", last: true},
		{name: "greeting", sent: "Welcome!\r\n", last: true},
	} {
		if test.want == "" {
			test.want = test.sent
		}
		// A packet read wrongly would put the ones after it out of step.
		sent, want := attrs("\x04", mode)+test.sent, attrs("\x06", none+mode)+test.want
		if !test.last {
			sent, want = sent+attrs("\x04", mode), want+attrs("\x06", none+mode)
		}
		for _, replies := range []io.Reader{strings.NewReader(sent), iotest.OneByteReader(strings.NewReader(sent))} {
			got, err := io.ReadAll(iotest.OneByteReader(&ownerReader{replies: bufio.NewReader(replies)}))
			if err != nil || string(got) != want {
				t.Errorf("%s: read %q, %v, want %q", test.name, got, err, want)
			}
		}
	}
}
