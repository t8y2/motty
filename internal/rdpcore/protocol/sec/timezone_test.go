package sec

import (
	"encoding/binary"
	"testing"
	"time"
	_ "time/tzdata"
	"unicode/utf16"
)

type systemTime struct{ year, month, weekday, week, hour, minute int }

func readZone(buf [TimeZoneInfoSize]byte) (bias int32, stdName string, std systemTime, dstName string, dst systemTime, dstBias int32) {
	name := func(b []byte) string {
		var u []uint16
		for i := 0; i+1 < len(b); i += 2 {
			c := binary.LittleEndian.Uint16(b[i:])
			if c == 0 {
				break
			}
			u = append(u, c)
		}
		return string(utf16.Decode(u))
	}
	st := func(b []byte) systemTime {
		v := func(i int) int { return int(binary.LittleEndian.Uint16(b[2*i:])) }
		return systemTime{v(0), v(1), v(2), v(3), v(4), v(5)}
	}
	return int32(binary.LittleEndian.Uint32(buf[0:])), name(buf[4:68]), st(buf[68:84]),
		name(buf[88:152]), st(buf[152:168]), int32(binary.LittleEndian.Uint32(buf[168:]))
}

func TestTheTimeZoneIsDescribedAsWindowsDoes(t *testing.T) {
	cases := []struct {
		zone          string
		bias, dstBias int32
		std, dst      systemTime // the change to standard time, to daylight time
	}{
		// No daylight saving time: the bias alone.
		{zone: "Asia/Shanghai", bias: -480},
		{zone: "UTC"},
		{zone: "Asia/Kolkata", bias: -330},
		// The second Sunday of March at 2:00, the first of November at 2:00.
		{"America/New_York", 300, -60, systemTime{0, 11, 0, 1, 2, 0}, systemTime{0, 3, 0, 2, 2, 0}},
		// The last Sunday of March at 2:00, the last of October at 3:00.
		{"Europe/Berlin", -60, -60, systemTime{0, 10, 0, 5, 3, 0}, systemTime{0, 3, 0, 5, 2, 0}},
		// Daylight time in January: the first Sunday of April at 3:00, of
		// October at 2:00.
		{"Australia/Sydney", -600, -60, systemTime{0, 4, 0, 1, 3, 0}, systemTime{0, 10, 0, 1, 2, 0}},
	}
	now := time.Date(2026, time.December, 16, 12, 0, 0, 0, time.UTC)
	for _, c := range cases {
		loc, err := time.LoadLocation(c.zone)
		if err != nil {
			t.Fatal(err)
		}
		bias, stdName, std, dstName, dst, dstBias := readZone(EncodeTimeZone(loc, now))
		if bias != c.bias || dstBias != c.dstBias || std != c.std || dst != c.dst {
			t.Errorf("%s: bias %d, daylight bias %d, standard from %+v, daylight from %+v; want %d, %d, %+v, %+v",
				c.zone, bias, dstBias, std, dst, c.bias, c.dstBias, c.std, c.dst)
		}
		if stdName == "" || dstName == "" {
			t.Errorf("%s: names %q and %q", c.zone, stdName, dstName)
		}
	}
}

func TestTheClientInfoCarriesTheTimeZone(t *testing.T) {
	loc, _ := time.LoadLocation("America/New_York")
	zone := EncodeTimeZone(loc, time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC))
	pdu := EncodeClientInfo(&ClientInfo{Username: "u", TimeZone: zone[:]})
	// The time zone sits after the fixed header, the five strings, the
	// client address and the client directory.
	off := 18 + 2 + (1+1)*2 + 2 + 2 + 2
	off += 2 + 2 + len(encodeUTF16LENull("0.0.0.0"))
	off += 2 + len(encodeUTF16LENull("C:\\WINNT\\System32\\mstscax.dll"))
	if got := [TimeZoneInfoSize]byte(pdu[off : off+TimeZoneInfoSize]); got != zone {
		t.Fatalf("the client info does not carry the time zone at %d", off)
	}
}
