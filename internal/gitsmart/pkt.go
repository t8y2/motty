// Package gitsmart is the part of git's smart HTTP protocol that keeping one
// file in a repository needs: read the branch's tip and the files at it (a
// depth-1 fetch), and add one commit on top of it (a push of that commit's new
// objects only). It is for a service whose REST API cannot make a commit; one
// whose API can should be used through that API (package repofile).
//
// Nothing here runs git, reads a work tree or keeps a clone: every call is one
// or two HTTPS requests, bounded by the caller's context, and the objects live
// in memory. Only SHA-1 repositories are supported.
package gitsmart

import (
	"bytes"
	"errors"
	"fmt"
	"strconv"
)

// errShortPkt says the data ends inside a pkt-line.
var errShortPkt = errors.New("gitsmart: the server's answer ends in the middle of a line")

// appendPkt appends one pkt-line carrying data.
func appendPkt(buf []byte, data string) []byte {
	buf = append(buf, fmt.Sprintf("%04x", len(data)+4)...)
	return append(buf, data...)
}

// appendFlush appends the flush-pkt.
func appendFlush(buf []byte) []byte { return append(buf, "0000"...) }

// pkt is one pkt-line read from an answer.
type pkt struct {
	data  []byte
	flush bool // 0000
	other bool // 0001 delimiter or 0002 response end: no payload
}

// readPkt reads the pkt-line at the start of data and returns the rest.
func readPkt(data []byte) (pkt, []byte, error) {
	if len(data) < 4 {
		return pkt{}, nil, errShortPkt
	}
	length, err := strconv.ParseUint(string(data[:4]), 16, 16)
	if err != nil {
		return pkt{}, nil, fmt.Errorf("gitsmart: the server did not answer in git's protocol (%q)", sniff(data))
	}
	switch length {
	case 0:
		return pkt{flush: true}, data[4:], nil
	case 1, 2:
		return pkt{other: true}, data[4:], nil
	case 3:
		return pkt{}, nil, errors.New("gitsmart: the server sent a malformed line")
	}
	if int(length) > len(data) {
		return pkt{}, nil, errShortPkt
	}
	return pkt{data: data[4:length]}, data[length:], nil
}

// sniff is the start of an answer that is not pkt-lines, for the message.
func sniff(data []byte) []byte {
	data = bytes.TrimSpace(data)
	if len(data) > 60 {
		data = data[:60]
	}
	return data
}

// demux splits a side-band answer into the data of channel 1 and the text of
// channels 2 (progress) and 3 (error). A line that does not start with a channel
// byte is not part of the side-band: the lines before it starts (NAK, shallow)
// are skipped, and an ERR line is the server's refusal.
func demux(data []byte) (payload, progress []byte, fatal string, err error) {
	for len(data) > 0 {
		var line pkt
		if line, data, err = readPkt(data); err != nil {
			return nil, nil, "", err
		}
		if line.flush || line.other || len(line.data) == 0 {
			continue
		}
		switch line.data[0] {
		case 1:
			payload = append(payload, line.data[1:]...)
		case 2:
			progress = append(progress, line.data[1:]...)
		case 3:
			fatal = string(bytes.TrimSpace(line.data[1:]))
		default:
			if bytes.HasPrefix(line.data, []byte("ERR ")) {
				return nil, nil, "", fmt.Errorf("gitsmart: the server said: %s", bytes.TrimSpace(line.data[4:]))
			}
			// shallow, unshallow, NAK, ACK: nothing to keep.
		}
	}
	return payload, progress, fatal, nil
}
