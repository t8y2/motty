package sec

import (
	"encoding/binary"
	"time"
	"unicode/utf16"
)

// TimeZoneInfoSize is the size of TS_TIME_ZONE_INFORMATION
// (MS-RDPBCGR 2.2.1.11.1.1.1.1).
const TimeZoneInfoSize = 172

// EncodeTimeZone describes loc as a TS_TIME_ZONE_INFORMATION, the way
// Windows describes a time zone: the bias of standard time, and when there is
// daylight saving time its extra bias and the rules of the two changes, as
// they fall in the year of now. A server that redirects the client's time
// zone shows the session's clock and file times by it; one that does not
// ignores it.
func EncodeTimeZone(loc *time.Location, now time.Time) [TimeZoneInfoSize]byte {
	var buf [TimeZoneInfoSize]byte
	year := now.In(loc).Year()
	// The year's changes of offset, walked from its start: Jan 1 and Jul 1
	// alone miss daylight time that covers neither (Morocco's, in Ramadan).
	type change struct {
		at   time.Time
		name string
		off  int
	}
	var changes []change
	for t, n := time.Date(year, time.January, 1, 0, 0, 0, 0, loc), 0; n < 8; n++ {
		_, end := t.ZoneBounds()
		if end.IsZero() || end.Year() != year {
			break
		}
		name, off := end.Zone()
		changes = append(changes, change{end, name, off})
		t = end
	}
	// Two changes between two offsets are daylight time, the larger offset.
	// Otherwise (none, a zone that moved for good this year, a year of more
	// changes than a yearly rule holds) the offset in force now stands all
	// year round.
	stdName, stdOff := now.In(loc).Zone()
	dstName, dstOff := stdName, stdOff
	var toStd, toDST time.Time
	if len(changes) == 2 && changes[0].off != changes[1].off {
		std, dst := changes[0], changes[1]
		if std.off > dst.off {
			std, dst = dst, std
		}
		stdName, stdOff, toStd = std.name, std.off, std.at
		dstName, dstOff, toDST = dst.name, dst.off, dst.at
	}

	// Bias: UTC = local time + Bias, in minutes.
	binary.LittleEndian.PutUint32(buf[0:], uint32(int32(-stdOff/60)))
	putZoneName(buf[4:68], stdName)
	putZoneName(buf[88:152], dstName)
	if dstOff == stdOff {
		return buf
	}
	// Each change is given as the wall-clock time it happens at, read on the
	// clock it changes from: daylight time ends at its own hour, standard
	// time at its.
	putTransition(buf[68:84], toStd.In(time.FixedZone("", dstOff)))
	// StandardBias (84:88) stays 0.
	putTransition(buf[152:168], toDST.In(time.FixedZone("", stdOff)))
	binary.LittleEndian.PutUint32(buf[168:], uint32(int32(-(dstOff-stdOff)/60)))
	return buf
}

// putZoneName writes name as the 32 UTF-16 code units of a zone name, cut to
// leave room for the NUL.
func putZoneName(dst []byte, name string) {
	u16 := utf16.Encode([]rune(name))
	for i := 0; i < len(u16) && i < len(dst)/2-1; i++ {
		binary.LittleEndian.PutUint16(dst[2*i:], u16[i])
	}
}

// putTransition writes t as the SYSTEMTIME of a yearly rule: year 0, the
// month, the weekday, which of its weekdays in the month (5 for the last),
// and the time of day.
func putTransition(dst []byte, t time.Time) {
	week := (t.Day()-1)/7 + 1
	if t.Day()+7 > time.Date(t.Year(), t.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day() {
		week = 5
	}
	for i, v := range []int{0, int(t.Month()), int(t.Weekday()), week, t.Hour(), t.Minute(), t.Second(), 0} {
		binary.LittleEndian.PutUint16(dst[2*i:], uint16(v))
	}
}
