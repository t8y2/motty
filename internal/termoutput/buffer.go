// Package termoutput manages scratch storage shared by terminal transports
// and the parser. Queue limits and producer backpressure stay with the owner.
package termoutput

// AfterDrain returns reusable storage after every byte in data has been
// consumed. Keep a normal read's worth of slack and full buffers during
// sustained output. A small subsequent drain releases the flood allocation,
// without an idle timer, extra wake, or changing the unread prefix.
func AfterDrain(data []byte) []byte {
	const readSize = 32 << 10
	if cap(data) > 4<<20 || cap(data)/4 > max(readSize, len(data)) {
		return nil
	}
	return data[:0]
}
