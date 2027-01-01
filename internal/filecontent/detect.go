package filecontent

import (
	"bytes"
	"errors"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/saintfish/chardet"
)

// DecodeDocument first looks for Unicode, then tries the configured host
// encoding, and finally uses statistical detection for unmarked legacy text.
func DecodeDocument(data []byte, preferred string, limit int) (Text, error) {
	text, err := Decode(data, "", limit)
	if !errors.Is(err, ErrChooseEncoding) {
		return text, err
	}
	if preferred != "" {
		if decoded, err := Decode(data, preferred, limit); err == nil {
			return decoded, nil
		}
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return Text{}, ErrChooseEncoding
	}
	return detectLegacyText(data, limit)
}

func detectLegacyText(data []byte, limit int) (Text, error) {
	// The detector ranks a bounded sample. Its scores are heuristic, so a
	// confident winner needs both a strong signal and a clear lead over
	// competing charsets.
	const (
		sampleBytes  = 32 << 10
		minScore     = 80
		minScoreLead = 15
	)
	candidates, err := chardet.NewTextDetector().DetectAll(detectionSample(data, sampleBytes))
	if err != nil {
		return Text{}, ErrChooseEncoding
	}
	if top := candidates[0]; top.Confidence >= minScore &&
		(len(candidates) == 1 || top.Confidence-candidates[1].Confidence >= minScoreLead) {
		decoded, err := decodeCandidate(data, top.Charset, limit)
		if err != nil {
			// A guess is only useful if the entire file is valid text and
			// saves back to its original bytes. Leave unsupported labels,
			// malformed bytes and disallowed control characters to the
			// existing chooser instead of guessing a different reading.
			return Text{}, ErrChooseEncoding
		}
		return decoded, nil
	}
	// Short or mixed samples routinely leave several charsets at similar
	// confidence, and tiny files score far below the confidence bar even
	// when one charset fits perfectly. Rather than refuse the file, try
	// the candidates that this package can decode in a ranked order and
	// keep the first whose full-file decode round-trips. Decode rejects
	// invalid bytes, disallowed control characters and anything that does
	// not save back unchanged, so a surviving guess is readable text whose
	// bytes are preserved.
	for _, name := range rankedCandidates(candidates) {
		if decoded, err := Decode(data, name, limit); err == nil {
			return decoded, nil
		}
	}
	return Text{}, ErrChooseEncoding
}

// rankedCandidates maps the detector's ranking onto decodable encodings.
// Multi-byte charsets come first because a sample worth ranking has multi-byte
// structure; ISO-8859-1 and Windows-1252 decode almost any byte sequence, so
// they only get a turn when no multi-byte candidate survives. Candidates tied
// at the detector's minimum score carry no ranking signal and fall back to the
// package's own preference order.
func rankedCandidates(candidates []chardet.Result) []string {
	const lowestSignal = 10
	type entry struct {
		name      string
		conf, ref int
	}
	var multibyte, single []entry
	seen := map[string]bool{}
	for i, candidate := range candidates {
		var name string
		switch strings.ToUpper(candidate.Charset) {
		case "GB-18030":
			name = "GBK"
		case "BIG5":
			name = "Big5"
		case "SHIFT_JIS":
			name = "Shift_JIS"
		case "EUC-JP", "EUC-KR", "KOI8-R":
			name = candidate.Charset
		case "WINDOWS-1252":
			name = "Windows-1252"
		case "ISO-8859-1":
			name = "ISO-8859-1"
		default:
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		ref := i
		if candidate.Confidence <= lowestSignal {
			ref = legacyPreference(name)
		}
		e := entry{name: name, conf: -candidate.Confidence, ref: ref}
		if name == "Windows-1252" || name == "ISO-8859-1" {
			single = append(single, e)
		} else {
			multibyte = append(multibyte, e)
		}
	}
	sort.SliceStable(multibyte, func(i, j int) bool {
		return multibyte[i].conf < multibyte[j].conf || multibyte[i].conf == multibyte[j].conf && multibyte[i].ref < multibyte[j].ref
	})
	sort.SliceStable(single, func(i, j int) bool {
		return single[i].conf < single[j].conf
	})
	var names []string
	for _, e := range append(multibyte, single...) {
		names = append(names, e.name)
	}
	return names
}

// legacyPreference orders charsets that the detector could not distinguish.
// GBK first serves the common simplified-Chinese file; GB18030 is reached
// through decodeCandidate's fallback, so it is not ranked separately.
func legacyPreference(name string) int {
	for i, preferred := range []string{"GBK", "Big5", "Shift_JIS", "EUC-JP", "EUC-KR", "KOI8-R"} {
		if name == preferred {
			return i
		}
	}
	return len(encodingsLegacyPreference)
}

var encodingsLegacyPreference = []string{"GBK", "Big5", "Shift_JIS", "EUC-JP", "EUC-KR", "KOI8-R"}

// decodeCandidate decodes the full file as the charset named by a detector
// label. The detector groups GBK and GB18030, so a GB-18030 sample keeps
// GBK's repertoire when possible and GB18030 covers its four-byte characters.
func decodeCandidate(data []byte, label string, limit int) (Text, error) {
	switch strings.ToUpper(label) {
	case "GB-18030":
		if decoded, err := Decode(data, "GBK", limit); err == nil {
			return decoded, nil
		}
		return Decode(data, "GB18030", limit)
	case "BIG5":
		return Decode(data, "Big5", limit)
	case "SHIFT_JIS":
		return Decode(data, "Shift_JIS", limit)
	case "WINDOWS-1252":
		return Decode(data, "Windows-1252", limit)
	case "EUC-JP", "EUC-KR", "ISO-8859-1", "KOI8-R":
		return Decode(data, label, limit)
	}
	return Text{}, ErrChooseEncoding
}

// detectionSample keeps the initial sample when it contains non-ASCII bytes,
// because the detector uses the surrounding language to score single-byte
// encodings. If plain ASCII fills the sample, collect lines with non-ASCII
// bytes from later in the file. Line feeds are safe boundaries in the
// supported encodings.
func detectionSample(data []byte, limit int) []byte {
	head := data[:min(len(data), limit)]
	nonASCII := func(b byte) bool { return b >= utf8.RuneSelf }
	if len(data) <= limit || slices.ContainsFunc(head, nonASCII) {
		return head
	}

	sample := make([]byte, 0, limit)
	for line := range bytes.Lines(data) {
		start := slices.IndexFunc(line, nonASCII)
		if start < 0 {
			continue
		}
		room := limit - len(sample)
		if len(line) > room {
			// The first byte above ASCII always starts a character, so the
			// plain start of a very long line can be left out.
			line = line[start:]
		}
		sample = append(sample, line[:min(len(line), room)]...)
		if len(sample) == limit {
			break
		}
	}
	return sample
}
