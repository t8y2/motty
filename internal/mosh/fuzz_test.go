package mosh

import "testing"

// The fuzz targets guard the hand-rolled protobuf decoders against panics and
// out-of-range slices on corrupt or truncated input. The seeds are valid
// round-trip encodings plus the malformed shapes from TestUnmarshalMalformed.

func FuzzTransportInstructionUnmarshal(f *testing.F) {
	f.Add((&TransportInstruction{
		ProtocolVersion: 2,
		OldNum:          1,
		NewNum:          2,
		AckNum:          1,
		ThrowawayNum:    0,
		Diff:            []byte("hello"),
		Chaff:           []byte{1, 2, 3},
		LatchCaps:       []byte{CapSessionControl},
	}).Marshal())
	f.Add([]byte{0x9d, 0x06, 0x01})                                                 // truncated 32-bit unknown field
	f.Add([]byte{0x99, 0x06, 0x01})                                                 // truncated 64-bit unknown field
	f.Add([]byte{0x9a, 0x06, 0x64, 0x01})                                           // oversized unknown bytes field
	f.Add([]byte{0x32, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01}) // max-uint64 length varint
	f.Fuzz(func(t *testing.T, data []byte) {
		var ti TransportInstruction
		_ = ti.Unmarshal(data)
	})
}

func FuzzHostMessageUnmarshal(f *testing.F) {
	f.Add(marshalHostMessage([]HostInstruction{
		{Hoststring: []byte("\033[Hhello"), EchoAckNum: -1},
		{Width: 80, Height: 24, EchoAckNum: -1},
		{EchoAckNum: 42},
	}))
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01})
	f.Add([]byte{0x9d, 0x06, 0x01})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = UnmarshalHostMessage(data)
	})
}

func FuzzUserMessageUnmarshal(f *testing.F) {
	f.Add(marshalUserMessage([]UserInstruction{
		{Keys: []byte("ls\r")},
		{Width: 120, Height: 40},
	}))
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x01})
	f.Add([]byte{0x9d, 0x06, 0x01})
	f.Fuzz(func(t *testing.T, data []byte) {
		_, _ = unmarshalUserMessage(data)
	})
}
