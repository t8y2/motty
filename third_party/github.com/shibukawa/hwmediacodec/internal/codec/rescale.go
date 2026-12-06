package codec

import "math/bits"

// Rescale converts v from units of 1/from to units of 1/to, rounding to
// the nearest unit (halves away from zero).
// Results outside the int64 range saturate at its nearest endpoint.
func Rescale(v, from, to int64) int64 {
	return rescale(v, from, to, true)
}

// RescaleTrunc converts timestamp units like Rescale, truncating toward
// zero. Results outside the int64 range saturate at its nearest endpoint.
func RescaleTrunc(v, from, to int64) int64 {
	return rescale(v, from, to, false)
}

func rescale(v, from, to int64, round bool) int64 {
	if from == to || from <= 0 {
		return v
	}
	negative := (v < 0) != (to < 0)
	abs := func(n int64) uint64 {
		if n < 0 {
			return uint64(-(n + 1)) + 1
		}
		return uint64(n)
	}
	hi, lo := bits.Mul64(abs(v), abs(to))
	limit := uint64(1<<63 - 1)
	if negative {
		limit++
	}
	var q uint64
	if hi >= uint64(from) {
		q = limit
	} else {
		var rem uint64
		q, rem = bits.Div64(hi, lo, uint64(from))
		if q >= limit {
			q = limit
		} else if round && rem >= uint64(from)/2+uint64(from)%2 {
			q++
		}
	}
	if negative {
		return -int64(q)
	}
	return int64(q)
}
