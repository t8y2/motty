package et

import (
	"bytes"
	"testing"
)

func TestProtobufRoundTrips(t *testing.T) {
	entries := [][]byte{[]byte("abc"), {}, bytes.Repeat([]byte{7}, 300)}
	got, err := unmarshalCatchup(marshalCatchup(entries))
	if err != nil || len(got) != len(entries) {
		t.Fatalf("catchup: %v, %d entries", err, len(got))
	}
	for i := range entries {
		if !bytes.Equal(got[i], entries[i]) {
			t.Fatalf("entry %d differs", i)
		}
	}
	var header sequenceHeader
	if err := header.unmarshal(sequenceHeader{sequence: 12345, reset: true, salt: bytes.Repeat([]byte{1}, 32)}.marshal()); err != nil {
		t.Fatal(err)
	}
	if header.sequence != 12345 || !header.reset || len(header.salt) != 32 {
		t.Fatalf("sequence header = %+v", header)
	}
}

// A newer server may add fields; they are skipped, whatever their wire type.
func TestUnknownFieldsAreSkipped(t *testing.T) {
	message := appendUint(nil, 1, statusReturningClient)
	message = appendUint(message, 99, 5)
	message = appendString(message, 98, "future")
	message = appendVarint(message, 97<<3|wire64) // a fixed64 field
	message = append(message, make([]byte, 8)...)
	var response connectResponse
	if err := response.unmarshal(message); err != nil {
		t.Fatal(err)
	}
	if response.status != statusReturningClient {
		t.Fatalf("status = %d", response.status)
	}
}

func FuzzMessages(f *testing.F) {
	f.Add(connectRequest{clientID: "id", version: 6}.marshal())
	f.Add(sequenceHeader{sequence: 3}.marshal())
	f.Add(marshalCatchup([][]byte{[]byte("x")}))
	f.Add(marshalInitialPayload([]Environment{{"A", "B"}}))
	f.Fuzz(func(t *testing.T, data []byte) {
		var response connectResponse
		_ = response.unmarshal(data)
		var header sequenceHeader
		_ = header.unmarshal(data)
		_, _ = unmarshalCatchup(data)
		_, _ = parseTerminalBuffer(data)
		_, _ = parseInitialResponse(data)
	})
}

// The handshake reader has to be fed by a stream that arrives in pieces.
func TestReadProtoAcrossSplitReads(t *testing.T) {
	var wire bytes.Buffer
	if err := writeProto(&wire, []byte("hello"), 100); err != nil {
		t.Fatal(err)
	}
	got, err := readProto(&oneByteReader{wire.Bytes()}, 100)
	if err != nil || string(got) != "hello" {
		t.Fatalf("got %q, %v", got, err)
	}
	if _, err := readProto(bytes.NewReader(wire.Bytes()), 3); err == nil {
		t.Fatal("a message over the limit was read")
	}
}

type oneByteReader struct{ data []byte }

func (r *oneByteReader) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		return 0, bytes.ErrTooLarge
	}
	p[0] = r.data[0]
	r.data = r.data[1:]
	return 1, nil
}
