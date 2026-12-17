package workbench

import (
	"fmt"
	"math/big"
	"strconv"
	"strings"
	"time"
	"unicode"

	"motty/internal/sftpclient"
)

// sftpFilterQuery is the parsed form of the file panel's single filter text.
// It is immutable after parsing. A query with no recognised condition token is
// the legacy form: its original text is one literal name substring.
type sftpFilterQuery struct {
	legacy     bool
	name       string
	foldedName string
	kinds      sftpFilterKindMask
	types      sftpFilterTypeMask
	exts       []string
	sizes      []sftpFilterSizeConstraint
	ages       []sftpFilterAgeConstraint
	dates      []sftpFilterDateConstraint
}

type sftpFilterKindMask uint8

const (
	sftpKindFile sftpFilterKindMask = 1 << iota
	sftpKindFolder
	sftpKindLink
)

type sftpFileCategory uint8

const (
	sftpCategoryImage sftpFileCategory = iota
	sftpCategoryDocument
	sftpCategorySpreadsheet
	sftpCategoryPresentation
	sftpCategoryArchive
	sftpCategoryAudio
	sftpCategoryVideo
	sftpCategoryCode
	sftpCategoryOther
	sftpCategoryCount
)

type sftpFilterTypeMask uint16

var sftpFilterCategoryNames = [...]string{
	"image", "document", "spreadsheet", "presentation", "archive", "audio", "video", "code", "other",
}

func (category sftpFileCategory) bit() sftpFilterTypeMask {
	return 1 << category
}

func (category sftpFileCategory) String() string {
	if int(category) >= len(sftpFilterCategoryNames) {
		return ""
	}
	return sftpFilterCategoryNames[category]
}

type sftpFilterErrorKind uint8

const (
	sftpFilterErrMissingValue sftpFilterErrorKind = iota + 1
	sftpFilterErrUnknownKind
	sftpFilterErrUnknownType
	sftpFilterErrBadExtension
	sftpFilterErrBadSize
	sftpFilterErrBadAge
	sftpFilterErrBadDate
	sftpFilterErrBadRange
)

type sftpFilterError struct {
	Kind  sftpFilterErrorKind
	Token string
}

func (err *sftpFilterError) Error() string {
	return fmt.Sprintf("invalid file filter %q", err.Token)
}

type sftpSizeOp uint8

const (
	sftpSizeEQ sftpSizeOp = iota
	sftpSizeGT
	sftpSizeGE
	sftpSizeLT
	sftpSizeLE
)

type sftpFilterSizeConstraint struct {
	op    sftpSizeOp
	bytes int64
}

type sftpFilterAgeConstraint struct {
	op  sftpSizeOp
	age time.Duration
}

type sftpFilterDateOp uint8

const (
	sftpDateExact sftpFilterDateOp = iota
	sftpDateRange
	sftpDateGT
	sftpDateGE
	sftpDateLT
	sftpDateLE
)

type sftpFilterDateConstraint struct {
	op       sftpFilterDateOp
	from, to time.Time
}

var sftpFilterCategoryExtensions = func() map[string]sftpFileCategory {
	groups := map[sftpFileCategory]string{
		sftpCategoryImage:        "jpg jpeg png gif bmp webp svg ico tif tiff heic heif avif",
		sftpCategoryDocument:     "pdf doc docx odt rtf txt rst tex md markdown log",
		sftpCategorySpreadsheet:  "csv tsv xls xlsx ods",
		sftpCategoryPresentation: "ppt pptx odp",
		sftpCategoryArchive:      "zip tar gz tgz bz2 tbz2 xz txz zst zstd 7z rar jar war deb rpm dmg iso",
		sftpCategoryAudio:        "mp3 wav flac aac ogg m4a opus wma",
		sftpCategoryVideo:        "mp4 mov mkv avi webm m4v flv mpg mpeg m2ts wmv",
		sftpCategoryCode:         "sh bash zsh fish bat cmd ps1 json jsonc json5 ndjson yaml yml toml xml plist ini conf cfg env properties lock html htm xhtml css scss sass less js mjs cjs ts jsx tsx vue svelte py pyi pyw go rs java kt kts scala c h cc cpp cxx hpp hh cs php rb swift lua gradle sql proto dart",
	}
	byExtension := make(map[string]sftpFileCategory)
	for category, list := range groups {
		for _, ext := range strings.Fields(list) {
			byExtension[ext] = category
		}
	}
	return byExtension
}()

// sftpFilterFileExtension returns the lower-case final extension without its
// dot. A name ending in a dot has no extension; a leading dot counts as the
// extension separator, which is why .env is env and .gitignore is gitignore.
func sftpFilterFileExtension(label string) string {
	dot := strings.LastIndexByte(label, '.')
	if dot < 0 || dot == len(label)-1 {
		return ""
	}
	return strings.ToLower(label[dot+1:])
}

func classifySFTPFile(label string) (sftpFileCategory, bool) {
	if label == "" {
		return sftpCategoryOther, false
	}
	ext := sftpFilterFileExtension(label)
	if category, ok := sftpFilterCategoryExtensions[ext]; ok {
		return category, true
	}
	return sftpCategoryOther, true
}

func filterTokenError(kind sftpFilterErrorKind, token string) *sftpFilterError {
	return &sftpFilterError{Kind: kind, Token: token}
}

// parseSFTPFilterQuery splits on unescaped whitespace and recognises only the
// six condition keys. Unknown keys remain literal name text.
func parseSFTPFilterQuery(raw string) (sftpFilterQuery, *sftpFilterError) {
	tokens := strings.Fields(raw)
	recognised := false
	for _, token := range tokens {
		key, _, found := strings.Cut(token, ":")
		if found && isSFTPFilterKey(strings.ToLower(key)) {
			recognised = true
			break
		}
	}
	if !recognised {
		return sftpFilterQuery{legacy: true, name: raw, foldedName: strings.ToLower(raw)}, nil
	}

	query := sftpFilterQuery{}
	var nameParts []string
	for _, token := range tokens {
		key, value, found := strings.Cut(token, ":")
		lowerKey := strings.ToLower(key)
		if !found || !isSFTPFilterKey(lowerKey) {
			nameParts = append(nameParts, token)
			continue
		}
		if value == "" {
			return sftpFilterQuery{}, filterTokenError(sftpFilterErrMissingValue, token)
		}
		var kind sftpFilterErrorKind
		switch lowerKey {
		case "kind":
			kind = parseSFTPFilterKinds(&query, value)
		case "type":
			kind = parseSFTPFilterTypes(&query, value)
		case "ext":
			kind = parseSFTPFilterExtensions(&query, value)
		case "size":
			kind = parseSFTPFilterSizes(&query, value)
		case "age":
			kind = parseSFTPFilterAges(&query, value)
		case "mtime":
			kind = parseSFTPFilterDates(&query, value)
		}
		if kind != 0 {
			return sftpFilterQuery{}, filterTokenError(kind, token)
		}
	}
	query.name = strings.Join(nameParts, " ")
	query.foldedName = strings.ToLower(query.name)
	return query, nil
}

func isSFTPFilterKey(key string) bool {
	switch key {
	case "kind", "type", "ext", "size", "age", "mtime":
		return true
	}
	return false
}

func parseSFTPFilterKinds(query *sftpFilterQuery, value string) sftpFilterErrorKind {
	var mask sftpFilterKindMask
	for _, part := range strings.Split(strings.ToLower(value), ",") {
		switch part {
		case "file":
			mask |= sftpKindFile
		case "folder":
			mask |= sftpKindFolder
		case "link":
			mask |= sftpKindLink
		default:
			return sftpFilterErrUnknownKind
		}
	}
	query.kinds |= mask
	return 0
}

func parseSFTPFilterTypes(query *sftpFilterQuery, value string) sftpFilterErrorKind {
	var mask sftpFilterTypeMask
	for _, part := range strings.Split(strings.ToLower(value), ",") {
		matched := false
		for category, name := range sftpFilterCategoryNames {
			if part == name {
				mask |= sftpFileCategory(category).bit()
				matched = true
				break
			}
		}
		if !matched {
			return sftpFilterErrUnknownType
		}
	}
	query.types |= mask
	return 0
}

func normalizeSFTPFilterExtension(value string) (string, bool) {
	value = strings.ToLower(value)
	if strings.IndexFunc(value, func(r rune) bool { return unicode.IsSpace(r) || r == '/' || r == '\\' }) >= 0 {
		return "", false
	}
	value = strings.TrimPrefix(value, ".")
	if value == "" || strings.HasSuffix(value, ".") {
		return "", false
	}
	for _, label := range strings.Split(value, ".") {
		if label == "" {
			return "", false
		}
	}
	return value, true
}

func appendSFTPFilterExtension(query *sftpFilterQuery, value string) bool {
	normalized, ok := normalizeSFTPFilterExtension(value)
	if !ok {
		return false
	}
	for _, existing := range query.exts {
		if existing == normalized {
			return true
		}
	}
	query.exts = append(query.exts, normalized)
	return true
}

func parseSFTPFilterExtensions(query *sftpFilterQuery, value string) sftpFilterErrorKind {
	for _, part := range strings.Split(value, ",") {
		if !appendSFTPFilterExtension(query, part) {
			return sftpFilterErrBadExtension
		}
	}
	return 0
}

func sftpCompareOp(value string) (sftpSizeOp, string, bool) {
	for _, prefix := range []struct {
		text string
		op   sftpSizeOp
	}{{">=", sftpSizeGE}, {"<=", sftpSizeLE}, {">", sftpSizeGT}, {"<", sftpSizeLT}} {
		if strings.HasPrefix(value, prefix.text) {
			return prefix.op, value[len(prefix.text):], true
		}
	}
	return 0, value, false
}

func compareSFTPFilterInt64(value, operand int64, op sftpSizeOp) bool {
	switch op {
	case sftpSizeEQ:
		return value == operand
	case sftpSizeGT:
		return value > operand
	case sftpSizeGE:
		return value >= operand
	case sftpSizeLT:
		return value < operand
	case sftpSizeLE:
		return value <= operand
	}
	return false
}

func parseSFTPFilterSizes(query *sftpFilterQuery, value string) sftpFilterErrorKind {
	if op, rest, hasOp := sftpCompareOp(value); hasOp {
		bytes, ok := parseSFTPFilterSizeBytes(rest)
		if !ok {
			return sftpFilterErrBadSize
		}
		query.sizes = append(query.sizes, sftpFilterSizeConstraint{op: op, bytes: bytes})
		return 0
	}
	if strings.Contains(value, "..") {
		if strings.Count(value, "..") != 1 {
			return sftpFilterErrBadSize
		}
		lowText, highText, _ := strings.Cut(value, "..")
		low, lowOK := parseSFTPFilterSizeBytes(lowText)
		high, highOK := parseSFTPFilterSizeBytes(highText)
		if !lowOK || !highOK {
			return sftpFilterErrBadSize
		}
		if low > high {
			return sftpFilterErrBadRange
		}
		query.sizes = append(query.sizes, sftpFilterSizeConstraint{op: sftpSizeGE, bytes: low}, sftpFilterSizeConstraint{op: sftpSizeLE, bytes: high})
		return 0
	}
	bytes, ok := parseSFTPFilterSizeBytes(value)
	if !ok {
		return sftpFilterErrBadSize
	}
	query.sizes = append(query.sizes, sftpFilterSizeConstraint{op: sftpSizeEQ, bytes: bytes})
	return 0
}

// splitPositiveDecimal accepts digits with an optional fractional part written
// after a decimal point. Signs, exponents and a missing integer digit are not
// part of the filter grammar.
func splitPositiveDecimal(value string) (number, unit string, ok bool) {
	index := 0
	for index < len(value) && value[index] >= '0' && value[index] <= '9' {
		index++
	}
	if index == 0 {
		return "", "", false
	}
	if index < len(value) && value[index] == '.' {
		index++
		start := index
		for index < len(value) && value[index] >= '0' && value[index] <= '9' {
			index++
		}
		if index == start {
			return "", "", false
		}
	}
	return value[:index], value[index:], true
}

// scaledPositiveInt rounds number*scale to the nearest integer, halves away
// from zero. It never passes through float64, so large byte counts stay exact.
func scaledPositiveInt(number string, scale int64) (int64, bool) {
	rational, ok := new(big.Rat).SetString(number)
	if !ok || rational.Sign() < 0 {
		return 0, false
	}
	rational.Mul(rational, big.NewRat(scale, 1))
	quotient, remainder := new(big.Int).QuoRem(rational.Num(), rational.Denom(), new(big.Int))
	if remainder.Sign() != 0 && new(big.Int).Lsh(remainder, 1).Cmp(rational.Denom()) >= 0 {
		quotient.Add(quotient, big.NewInt(1))
	}
	if !quotient.IsInt64() {
		return 0, false
	}
	return quotient.Int64(), true
}

func parseSFTPFilterSizeBytes(value string) (int64, bool) {
	number, unit, ok := splitPositiveDecimal(value)
	if !ok {
		return 0, false
	}
	var multiplier int64
	switch strings.ToLower(unit) {
	case "", "b":
		multiplier = 1
	case "k", "kb", "kib":
		multiplier = 1 << 10
	case "m", "mb", "mib":
		multiplier = 1 << 20
	case "g", "gb", "gib":
		multiplier = 1 << 30
	case "t", "tb", "tib":
		multiplier = 1 << 40
	default:
		return 0, false
	}
	return scaledPositiveInt(number, multiplier)
}

func formatSFTPFilterSizeBytes(bytes int64) string {
	for _, unit := range []struct {
		size int64
		name string
	}{{1 << 40, "TB"}, {1 << 30, "GB"}, {1 << 20, "MB"}, {1 << 10, "KB"}} {
		if bytes != 0 && bytes%unit.size == 0 {
			return strconv.FormatInt(bytes/unit.size, 10) + unit.name
		}
	}
	return strconv.FormatInt(bytes, 10) + "B"
}

func formatSFTPFilterSizeOp(op sftpSizeOp) string {
	switch op {
	case sftpSizeGT:
		return ">"
	case sftpSizeGE:
		return ">="
	case sftpSizeLT:
		return "<"
	case sftpSizeLE:
		return "<="
	}
	return ""
}

func parseSFTPFilterAges(query *sftpFilterQuery, value string) sftpFilterErrorKind {
	op, rest, ok := sftpCompareOp(value)
	if !ok {
		return sftpFilterErrBadAge
	}
	age, ok := parseSFTPFilterAgeDuration(rest)
	if !ok {
		return sftpFilterErrBadAge
	}
	query.ages = append(query.ages, sftpFilterAgeConstraint{op: op, age: age})
	return 0
}

func parseSFTPFilterAgeDuration(value string) (time.Duration, bool) {
	number, unit, ok := splitPositiveDecimal(value)
	if !ok {
		return 0, false
	}
	var nanos int64
	switch unit {
	case "s", "sec":
		nanos = int64(time.Second)
	case "min":
		nanos = int64(time.Minute)
	case "h":
		nanos = int64(time.Hour)
	case "d":
		nanos = int64(24 * time.Hour)
	case "w":
		nanos = int64(7 * 24 * time.Hour)
	default:
		return 0, false
	}
	scaled, ok := scaledPositiveInt(number, nanos)
	if !ok || scaled <= 0 {
		return 0, false
	}
	return time.Duration(scaled), true
}

func formatSFTPFilterAge(age time.Duration) string {
	switch {
	case age >= 48*time.Hour && age%(24*time.Hour) == 0:
		return strconv.FormatInt(int64(age/(24*time.Hour)), 10) + "d"
	case age%time.Hour == 0:
		return strconv.FormatInt(int64(age/time.Hour), 10) + "h"
	case age%time.Minute == 0:
		return strconv.FormatInt(int64(age/time.Minute), 10) + "min"
	case age%time.Second == 0:
		return strconv.FormatInt(int64(age/time.Second), 10) + "s"
	}
	seconds := age / time.Second
	nanos := age % time.Second
	fraction := strings.TrimRight(fmt.Sprintf("%09d", int64(nanos)), "0")
	return strconv.FormatInt(int64(seconds), 10) + "." + fraction + "s"
}

func parseSFTPFilterDates(query *sftpFilterQuery, value string) sftpFilterErrorKind {
	if op, rest, hasOp := sftpCompareOp(value); hasOp {
		if strings.Contains(rest, "..") {
			return sftpFilterErrBadDate
		}
		date, ok := parseSFTPFilterDate(rest)
		if !ok {
			return sftpFilterErrBadDate
		}
		var dateOp sftpFilterDateOp
		switch op {
		case sftpSizeGT:
			dateOp = sftpDateGT
		case sftpSizeGE:
			dateOp = sftpDateGE
		case sftpSizeLT:
			dateOp = sftpDateLT
		case sftpSizeLE:
			dateOp = sftpDateLE
		}
		query.dates = append(query.dates, sftpFilterDateConstraint{op: dateOp, from: date})
		return 0
	}
	if strings.Contains(value, "..") {
		if strings.Count(value, "..") != 1 {
			return sftpFilterErrBadDate
		}
		fromText, toText, _ := strings.Cut(value, "..")
		from, fromOK := parseSFTPFilterDate(fromText)
		to, toOK := parseSFTPFilterDate(toText)
		if !fromOK || !toOK {
			return sftpFilterErrBadDate
		}
		if from.After(to) {
			return sftpFilterErrBadRange
		}
		query.dates = append(query.dates, sftpFilterDateConstraint{op: sftpDateRange, from: from, to: to})
		return 0
	}
	date, ok := parseSFTPFilterDate(value)
	if !ok {
		return sftpFilterErrBadDate
	}
	query.dates = append(query.dates, sftpFilterDateConstraint{op: sftpDateExact, from: date})
	return 0
}

func parseSFTPFilterDate(value string) (time.Time, bool) {
	if len(value) != len("2006-01-02") || value[4] != '-' || value[7] != '-' {
		return time.Time{}, false
	}
	date, err := time.ParseInLocation("2006-01-02", value, time.Local)
	if err != nil || date.Format("2006-01-02") != value {
		return time.Time{}, false
	}
	return date, true
}

func (constraint sftpFilterDateConstraint) contains(modTime time.Time) bool {
	nextDay := func(date time.Time) time.Time { return date.AddDate(0, 0, 1) }
	var from, until time.Time
	hasFrom, hasUntil := false, false
	switch constraint.op {
	case sftpDateExact:
		from, until, hasFrom, hasUntil = constraint.from, nextDay(constraint.from), true, true
	case sftpDateRange:
		from, until, hasFrom, hasUntil = constraint.from, nextDay(constraint.to), true, true
	case sftpDateGE:
		from, hasFrom = constraint.from, true
	case sftpDateGT:
		from, hasFrom = nextDay(constraint.from), true
	case sftpDateLT:
		until, hasUntil = constraint.from, true
	case sftpDateLE:
		until, hasUntil = nextDay(constraint.from), true
	}
	return (!hasFrom || !modTime.Before(from)) && (!hasUntil || modTime.Before(until))
}

func (q sftpFilterQuery) advanced() bool {
	return q.kinds != 0 || q.types != 0 || len(q.exts) > 0 || len(q.sizes) > 0 || len(q.ages) > 0 || len(q.dates) > 0
}

func (q sftpFilterQuery) nameHighlight() string {
	if q.legacy {
		return q.name
	}
	return q.name
}

func sftpFilterEntryKind(entry sftpclient.Entry) sftpFilterKindMask {
	if entry.IsLink() {
		return sftpKindLink
	}
	if entry.Mode.IsDir() {
		return sftpKindFolder
	}
	return sftpKindFile
}

func (q sftpFilterQuery) match(entry sftpclient.Entry, label string, now time.Time) bool {
	foldedLabel := strings.ToLower(label)
	if q.foldedName != "" && !strings.Contains(foldedLabel, q.foldedName) {
		return false
	}
	if q.kinds != 0 && sftpFilterEntryKind(entry)&q.kinds == 0 {
		return false
	}
	regular := entry.Mode.IsRegular()
	if q.types != 0 {
		if !regular {
			return false
		}
		category, _ := classifySFTPFile(label)
		if q.types&category.bit() == 0 {
			return false
		}
	}
	if len(q.exts) > 0 {
		if !regular {
			return false
		}
		matched := false
		for _, ext := range q.exts {
			if strings.Contains(ext, ".") {
				if strings.HasSuffix(foldedLabel, "."+ext) {
					matched = true
					break
				}
			} else if sftpFilterFileExtension(label) == ext {
				matched = true
				break
			}
		}
		if !matched {
			return false
		}
	}
	if len(q.sizes) > 0 {
		if !regular {
			return false
		}
		for _, constraint := range q.sizes {
			if !compareSFTPFilterInt64(entry.Size, constraint.bytes, constraint.op) {
				return false
			}
		}
	}
	if len(q.ages) > 0 {
		if entry.ModTime.IsZero() {
			return false
		}
		age := now.Sub(entry.ModTime)
		for _, constraint := range q.ages {
			if !compareSFTPFilterInt64(int64(age), int64(constraint.age), constraint.op) {
				return false
			}
		}
	}
	if len(q.dates) > 0 {
		if entry.ModTime.IsZero() {
			return false
		}
		for _, constraint := range q.dates {
			if !constraint.contains(entry.ModTime) {
				return false
			}
		}
	}
	return true
}

func (q sftpFilterQuery) render() string {
	if q.legacy {
		return q.name
	}
	var parts []string
	if q.name != "" {
		parts = append(parts, q.name)
	}
	if q.kinds != 0 {
		var values []string
		for _, item := range []struct {
			bit  sftpFilterKindMask
			name string
		}{{sftpKindFile, "file"}, {sftpKindFolder, "folder"}, {sftpKindLink, "link"}} {
			if q.kinds&item.bit != 0 {
				values = append(values, item.name)
			}
		}
		parts = append(parts, "kind:"+strings.Join(values, ","))
	}
	if q.types != 0 {
		var values []string
		for category := sftpFileCategory(0); category < sftpCategoryCount; category++ {
			if q.types&category.bit() != 0 {
				values = append(values, category.String())
			}
		}
		parts = append(parts, "type:"+strings.Join(values, ","))
	}
	if len(q.exts) > 0 {
		parts = append(parts, "ext:"+strings.Join(q.exts, ","))
	}
	for _, constraint := range q.sizes {
		parts = append(parts, "size:"+formatSFTPFilterSizeOp(constraint.op)+formatSFTPFilterSizeBytes(constraint.bytes))
	}
	for _, constraint := range q.ages {
		parts = append(parts, "age:"+formatSFTPFilterSizeOp(constraint.op)+formatSFTPFilterAge(constraint.age))
	}
	for _, constraint := range q.dates {
		prefix := "mtime:"
		switch constraint.op {
		case sftpDateRange:
			parts = append(parts, prefix+constraint.from.Format("2006-01-02")+".."+constraint.to.Format("2006-01-02"))
			continue
		case sftpDateGT:
			prefix += ">"
		case sftpDateGE:
			prefix += ">="
		case sftpDateLT:
			prefix += "<"
		case sftpDateLE:
			prefix += "<="
		}
		parts = append(parts, prefix+constraint.from.Format("2006-01-02"))
	}
	return strings.Join(parts, " ")
}
