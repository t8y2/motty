package term

import (
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vivaui/viva/text/find"
)

// BufferPosition is one cell position in the retained terminal buffer. Line 0
// is the oldest scrollback line; screen lines follow the history.
type BufferPosition struct {
	Line   int
	Column int
}

// SearchMatch is one match. End is exclusive. A match
// may cross rows only where the terminal soft-wrapped them.
type SearchMatch struct {
	Start BufferPosition
	End   BufferPosition
}

// SearchRange limits a search to the cells of one selection in the retained
// buffer. Start and End are inclusive buffer positions. Block selects the
// rectangle of columns between them on every line; otherwise every cell from
// Start to End belongs to the range. A match is kept only when all its cells
// fall inside the range.
type SearchRange struct {
	Start, End BufferPosition
	Block      bool
}

func (r SearchRange) contains(match SearchMatch) bool {
	if r.Block {
		if match.Start.Line != match.End.Line {
			return false
		}
		return match.Start.Line >= r.Start.Line && match.Start.Line <= r.End.Line &&
			match.Start.Column >= r.Start.Column && match.End.Column-1 <= r.End.Column
	}
	if searchPositionLess(match.Start, r.Start) {
		return false
	}
	end := BufferPosition{Line: match.End.Line, Column: match.End.Column - 1}
	return !searchPositionLess(r.End, end)
}

func searchPositionLess(left, right BufferPosition) bool {
	return left.Line < right.Line || left.Line == right.Line && left.Column < right.Column
}

// lines is the retained-buffer line span a search can match inside the range.
func (r SearchRange) lines(count int) (first, last int) {
	first = clampInt(r.Start.Line, 0, count)
	last = clampInt(r.End.Line+1, first, count)
	return first, last
}

// SearchOptions says how a search reads its query: whether case matters, whether
// a match must stand as a whole word, whether the query is a regular
// expression, and an optional selection the matches must lie in. The zero
// value is the default a plain find bar uses: a case-insensitive literal
// search over the whole retained buffer.
type SearchOptions struct {
	MatchCase bool
	WholeWord bool
	Regexp    bool
	Range     *SearchRange
}

// filtered returns add with the range checked when there is one.
func (o SearchOptions) filtered(add func(SearchMatch)) func(SearchMatch) {
	if o.Range == nil {
		return add
	}
	r := *o.Range
	return func(match SearchMatch) {
		if r.contains(match) {
			add(match)
		}
	}
}

// Search finds case-insensitive matches in retained terminal text, reusing dst.
// At most limit matches are retained; truncated reports that more existed. Empty queries,
// nonpositive limits and queries containing a line break return no matches.
func (t *Terminal) Search(dst []SearchMatch, query string, limit int) ([]SearchMatch, bool) {
	return t.SearchWith(dst, query, SearchOptions{}, limit)
}

// SearchWith is Search reading the query through options.
func (t *Terminal) SearchWith(dst []SearchMatch, query string, options SearchOptions, limit int) ([]SearchMatch, bool) {
	dst = dst[:0]
	if limit <= 0 {
		return dst, false
	}
	truncated := false
	searchFirst, searchLast := 0, t.bufferLineCount()
	if options.Range != nil {
		searchFirst, searchLast = options.Range.lines(searchLast)
	}
	t.search(query, options, searchFirst, searchLast, options.filtered(func(match SearchMatch) {
		if len(dst) < limit {
			dst = append(dst, match)
		} else {
			truncated = true
		}
	}))
	return dst, truncated
}

// SearchFrom retains up to limit case-insensitive matches in search order from
// line, wrapping once. Results are returned in buffer order with the first index.
// A match that spans the starting line is eligible in either direction.
func (t *Terminal) SearchFrom(dst []SearchMatch, query string, limit, line int, backward bool) ([]SearchMatch, int, bool) {
	return t.SearchFromWith(dst, query, SearchOptions{}, limit, line, backward)
}

// SearchFromWith is SearchFrom reading the query through options.
func (t *Terminal) SearchFromWith(dst []SearchMatch, query string, options SearchOptions, limit, line int, backward bool) ([]SearchMatch, int, bool) {
	var scan SearchScan
	scan.begin(t, dst, query, options, limit, line, backward, false)
	scan.Advance(t, t.bufferLineCount())
	return scan.Results()
}

// SearchScan incrementally searches on the terminal owner's thread. It
// retains no cells. A negative cache lets successive scans skip unchanged
// logical lines even as output slides through the history ring.
type SearchScan struct {
	query                          string
	options                        SearchOptions
	compiled                       *find.Query
	scratch                        compiledSearchScratch
	limit, line, next, last, total int
	generation, epoch, base        uint64
	backward                       bool
	before, after                  searchWindow
	miss                           []searchStamp
	owner                          *Terminal
}

type searchStamp struct {
	id      uint64
	version uint32
}

// Begin replaces a previous scan. dst may be reused once the previous
// results are no longer displayed.
func (s *SearchScan) Begin(t *Terminal, dst []SearchMatch, query string, options SearchOptions, limit, line int, backward bool) {
	s.begin(t, dst, query, options, limit, line, backward, true)
}

func (s *SearchScan) begin(t *Terminal, dst []SearchMatch, query string, options SearchOptions, limit, line int, backward, cache bool) {
	same := s.owner == t && s.generation == t.generation && query == s.query && options == s.options && options.Range == nil
	miss := s.miss
	if !same {
		clear(miss)
	}
	*s = SearchScan{owner: t, query: query, options: options, limit: limit, line: line, backward: backward,
		generation: t.generation, epoch: t.reflowEpoch, base: t.lineBase(), last: t.bufferLineCount(), before: searchWindow{matches: dst[:0]}}
	if query == "" || limit <= 0 || strings.ContainsAny(query, "\r\n") {
		s.last = 0
		return
	}
	if options.Range != nil {
		s.next, s.last = options.Range.lines(s.last)
	}
	if options.Regexp || options.WholeWord {
		s.compiled, _ = find.Compile(query, find.Options{CaseSensitive: options.MatchCase, WholeWord: options.WholeWord, Regexp: options.Regexp})
		if s.compiled == nil {
			s.last = 0
			return
		}
	}
	if cache && options.Range == nil && t.histCount > 0 {
		// Bound per-open-bar metadata to one MiB, including for unbounded history.
		n := min(65536, max(1024, t.histCount+t.rows))
		if len(miss) < n {
			miss = make([]searchStamp, min(65536, n+n/4))
		}
		s.miss = miss
	}
}

func (s *SearchScan) add(match SearchMatch) {
	s.total++
	earlier := match.End.Line < s.line
	if s.backward {
		earlier = match.Start.Line <= s.line
	}
	if earlier {
		s.before.add(match, s.limit, s.backward)
	} else {
		s.after.add(match, s.limit, s.backward)
	}
}

// Advance scans at most rows plus the remainder of the final soft-wrapped
// line. Live rows are scanned together. A reflow invalidates all positions.
func (s *SearchScan) Advance(t *Terminal, rows int) bool {
	if s.owner != t || s.generation != t.generation || s.epoch != t.reflowEpoch || s.base > t.lineBase() || s.last > t.bufferLineCount() || (s.options.Range != nil && t.lineBase() != s.base) {
		s.Begin(t, s.before.matches[:0], s.query, s.options, s.limit, s.line, s.backward)
	}
	if s.base < t.lineBase() {
		// Keep making progress while the ring drops old rows. Only history
		// was scanned so far. A following refresh includes later arrivals.
		d := int(t.lineBase() - s.base)
		s.base = t.lineBase()
		s.next = max(0, s.next-d)
		s.line = max(0, s.line-d)
		s.total -= s.before.discard(d) + s.after.discard(d)
	}
	if s.next >= s.last {
		return true
	}
	if s.options.Range == nil {
		s.last = t.bufferLineCount()
	}
	last := min(s.last, s.next+max(1, rows))
	for last < s.last && t.bufferLine(last-1).wrapped {
		last++
	}
	if last >= t.histCount {
		last = s.last
	}
	start := s.next
	s.next = last
	if len(s.miss) == 0 {
		t.searchPrepared(s.query, s.options, start, last, s.options.filtered(s.add), s.compiled, &s.scratch)
		return last == s.last
	}
	// Scan contiguous dirty runs, recording a miss only when the whole run
	// was empty. Never rely on a partial or wrapped row without its neighbors.
	for start < last {
		end := start
		for end < last {
			l := t.bufferLine(end)
			stamp := s.miss[l.id%uint64(len(s.miss))]
			if l.id != 0 && stamp.id == l.id && stamp.version == l.version && !l.wrapped && (end == start || !t.bufferLine(end-1).wrapped) {
				break
			}
			end++
		}
		if end > start {
			before := s.total
			t.searchPrepared(s.query, s.options, start, end, s.add, s.compiled, &s.scratch)
			if s.total == before {
				for i := start; i < end; i++ {
					l := t.bufferLine(i)
					if !l.wrapped && (i == start || !t.bufferLine(i-1).wrapped) {
						s.miss[l.id%uint64(len(s.miss))] = searchStamp{id: l.id, version: l.version}
					}
				}
			}
		}
		start = end + 1
	}
	return last == s.last
}

// Preview searches the visible rows without changing the scan's position,
// count or navigation order. Extend to complete logical lines so word and
// regexp boundaries are real. Leave exceptionally long edge lines to Advance.
func (s *SearchScan) Preview(dst []SearchMatch) []SearchMatch {
	dst = dst[:0]
	t := s.owner
	if t == nil || s.last == 0 || s.generation != t.generation || s.epoch != t.reflowEpoch {
		return dst
	}
	top, bottom := t.ViewLine(0), t.ViewLine(t.ViewRows()-1)+1
	start, end := top, bottom
	const context = 128
	for start > 0 && t.bufferLine(start-1).wrapped && top-start < context {
		start--
	}
	if start > 0 && t.bufferLine(start-1).wrapped {
		start = top
		for start < bottom && t.bufferLine(start).wrapped {
			start++
		}
		start++
	}
	for end < t.bufferLineCount() && t.bufferLine(end-1).wrapped && end-bottom < context {
		end++
	}
	if end < t.bufferLineCount() && t.bufferLine(end-1).wrapped {
		end = bottom
		for end > start && t.bufferLine(end-1).wrapped {
			end--
		}
	}
	if start >= end {
		return dst
	}
	if r := s.options.Range; r != nil {
		// Match the range boundaries used by the full search.
		lo, hi := r.lines(t.bufferLineCount())
		start, end = max(lo, start), min(hi, end)
		if start >= end {
			return dst
		}
	}
	t.searchPrepared(s.query, s.options, start, end, s.options.filtered(func(m SearchMatch) {
		if m.Start.Line < bottom && m.End.Line >= top && len(dst) < s.limit {
			dst = append(dst, m)
		}
	}), s.compiled, &s.scratch)
	return dst
}

// Results returns the completed scan once, in buffer order.
func (s *SearchScan) Results() ([]SearchMatch, int, bool) {
	before, after, limit, total, backward := s.before, s.after, s.limit, s.total, s.backward
	lo, hi := before.ordered(), after.ordered()
	if total == 0 {
		return lo, -1, false
	}
	if backward {
		hi = hi[max(0, len(hi)-(limit-len(lo))):]
		first := len(lo) - 1
		if first < 0 {
			first = len(hi) - 1
		}
		return append(lo, hi...), first, total > limit
	}
	lo = lo[:min(len(lo), limit-len(hi))]
	first := 0
	if len(hi) != 0 {
		first = len(lo)
	}
	return append(lo, hi...), first, total > limit
}

// SearchView finds case-sensitive matches in the visible rows, reusing dst.
func (t *Terminal) SearchView(dst []SearchMatch, query string) []SearchMatch {
	dst = dst[:0]
	t.search(query, SearchOptions{MatchCase: true}, t.ViewLine(0), t.ViewLine(t.ViewRows()-1)+1, func(match SearchMatch) {
		dst = append(dst, match)
	})
	return dst
}

// ValidateSearch reports whether query can be searched with options. Only a
// regular expression can be invalid; a literal query always parses, and an empty
// one is not an error.
func ValidateSearch(query string, options SearchOptions) error {
	if query == "" || !options.Regexp {
		return nil
	}
	_, err := find.Compile(query, find.Options{CaseSensitive: options.MatchCase, WholeWord: options.WholeWord, Regexp: true})
	return err
}

type searchWindow struct {
	matches []SearchMatch
	next    int
}

func (w *searchWindow) add(match SearchMatch, limit int, keepLast bool) {
	if len(w.matches) < limit {
		w.matches = append(w.matches, match)
	} else if keepLast {
		w.matches[w.next] = match
		w.next = (w.next + 1) % limit
	}
}

func (w *searchWindow) discard(n int) int {
	old := w.ordered()
	w.next = 0
	first := 0
	for first < len(old) && old[first].Start.Line < n {
		first++
	}
	w.matches = old[:copy(old, old[first:])]
	for i := range w.matches {
		w.matches[i].Start.Line -= n
		w.matches[i].End.Line -= n
	}
	return first
}

func (w searchWindow) ordered() []SearchMatch {
	if w.next == 0 {
		return w.matches
	}
	slices.Reverse(w.matches[:w.next])
	slices.Reverse(w.matches[w.next:])
	slices.Reverse(w.matches)
	return w.matches
}

// search scans a half-open buffer line range. The default literal path runs the
// terminal's own KMP over the cell stream; a regexp or whole-word query is read
// by text/find over each logical line's text, so expression syntax and word
// boundaries mean the same here as in the editor's find.
func (t *Terminal) search(query string, options SearchOptions, first, last int, add func(SearchMatch)) {
	t.searchPrepared(query, options, first, last, add, nil, &compiledSearchScratch{})
}

func (t *Terminal) searchPrepared(query string, options SearchOptions, first, last int, add func(SearchMatch), compiled *find.Query, buf *compiledSearchScratch) {
	if query == "" || strings.ContainsAny(query, "\r\n") {
		return
	}
	if options.Regexp || options.WholeWord {
		if compiled == nil {
			compiled, _ = find.Compile(query, find.Options{CaseSensitive: options.MatchCase, WholeWord: options.WholeWord, Regexp: options.Regexp})
		}
		if compiled != nil && !compiled.Empty() {
			t.searchCompiled(compiled, first, last, add, buf)
		}
		return
	}
	matchCase := options.MatchCase
	needle := []rune(query)
	for index, value := range needle {
		if !matchCase {
			needle[index] = unicode.ToLower(value)
		}
	}
	prefix := searchPrefix(needle)
	starts := make([]BufferPosition, len(needle))
	matched, next := 0, 0

	emit := func(value rune, start, end BufferPosition) {
		if !matchCase {
			value = unicode.ToLower(value)
		}
		for matched > 0 && needle[matched] != value {
			matched = prefix[matched-1]
		}
		if needle[matched] == value {
			matched++
		}
		if matched == 0 {
			return
		}
		// The last len(needle) positions are contiguous whenever KMP
		// completes a match, even if we skipped an unmatched prefix.
		starts[next] = start
		next++
		if next == len(starts) {
			next = 0
		}
		if matched != len(needle) {
			return
		}
		add(SearchMatch{Start: starts[next], End: end})
		matched = prefix[matched-1]
	}

	// Reject ordinary ASCII cells before constructing positions. A mark
	// can start a match on a different base, and hidden text reads as space.
	initial, alternate := needle[0], needle[0]
	if !matchCase && initial >= 'a' && initial <= 'z' {
		alternate = initial - ('a' - 'A')
	}
	for lineIndex := first; lineIndex < last; lineIndex++ {
		line := t.bufferLine(lineIndex)
		used := retainedLineUsedCells(line)
		mark := 0
		for column := 0; column < used; column++ {
			var cell Cell
			if line.packed != nil {
				cell = line.packed.chars[column].cell()
			} else {
				cell = line.cells[column]
			}
			if matched == 0 && len(line.marks) == 0 && initial != ' ' && cell.R < utf8.RuneSelf && cell.R != initial && cell.R != alternate {
				continue
			}
			if cell.Attr&WideTail != 0 {
				continue
			}
			width := 1
			if cell.Attr&WideHead != 0 {
				width = 2
			}
			value := cell.R
			if value == 0 || value < 0x20 || value >= 0x7f && value < 0xa0 || cell.Attr&Hidden != 0 {
				value = ' '
			}
			position := BufferPosition{Line: lineIndex, Column: column}
			end := BufferPosition{Line: lineIndex, Column: min(column+width, t.cols)}
			emit(value, position, end)
			for mark < len(line.marks) && int(line.marks[mark].Col) < column {
				mark++
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) == column {
				emit(line.marks[mark].R, position, end)
				mark++
			}
		}
		if !line.wrapped {
			matched = 0
		}
	}
}

type compiledSearchScratch struct {
	builder      []byte
	offsets      []int
	starts, ends []BufferPosition
	matches      []find.Match
}

// searchCompiled reads each logical line (a run of soft-wrapped rows) as text and
// asks text/find for its matches, then maps the byte ranges back onto the buffer
// cells. It keeps the cell grid's meaning: wide heads take two columns, combining
// marks ride on their base cell, control and hidden cells read as a space, and a
// match may cross a soft wrap but not a hard line break.
func (t *Terminal) searchCompiled(compiled *find.Query, first, last int, add func(SearchMatch), buf *compiledSearchScratch) {
	builder, byteStarts, starts, ends, scratch := buf.builder, buf.offsets, buf.starts, buf.ends, buf.matches

	// flush searches the logical line built so far and maps each match's byte
	// range back to the cells it covers: the first matched rune's start to the
	// last matched rune's end. Empty matches paint nothing and are left out.
	flush := func() {
		if len(byteStarts) > 0 {
			found, _ := compiled.Matches(scratch[:0], string(builder), 0)
			for _, match := range found {
				if match.Start >= match.End {
					continue
				}
				start := sort.Search(len(byteStarts), func(i int) bool { return byteStarts[i] > match.Start }) - 1
				if start < 0 {
					start = 0
				}
				end := sort.Search(len(byteStarts), func(i int) bool { return byteStarts[i] >= match.End }) - 1
				if end < start {
					continue
				}
				add(SearchMatch{Start: starts[start], End: ends[end]})
			}
			scratch = found
		}
		builder, byteStarts, starts, ends = builder[:0], byteStarts[:0], starts[:0], ends[:0]
	}
	appendRune := func(value rune, start, end BufferPosition) {
		byteStarts = append(byteStarts, len(builder))
		builder = utf8.AppendRune(builder, value)
		starts = append(starts, start)
		ends = append(ends, end)
	}

	for lineIndex := first; lineIndex < last; lineIndex++ {
		line := t.bufferLine(lineIndex)
		used := retainedLineUsedCells(line)
		mark := 0
		for column := 0; column < used; column++ {
			var cell Cell
			if line.packed != nil {
				cell = line.packed.chars[column].cell()
			} else {
				cell = line.cells[column]
			}
			if cell.Attr&WideTail != 0 {
				continue
			}
			width := 1
			if cell.Attr&WideHead != 0 {
				width = 2
			}
			value := cell.R
			if value == 0 || value < 0x20 || value >= 0x7f && value < 0xa0 || cell.Attr&Hidden != 0 {
				value = ' '
			}
			position := BufferPosition{Line: lineIndex, Column: column}
			end := BufferPosition{Line: lineIndex, Column: min(column+width, t.cols)}
			appendRune(value, position, end)
			for mark < len(line.marks) && int(line.marks[mark].Col) < column {
				mark++
			}
			for mark < len(line.marks) && int(line.marks[mark].Col) == column {
				appendRune(line.marks[mark].R, position, end)
				mark++
			}
		}
		if !line.wrapped {
			flush()
		}
	}
	flush()
	if cap(builder) <= 65536 && cap(byteStarts) <= 16384 {
		*buf = compiledSearchScratch{builder, byteStarts, starts, ends, scratch[:0]}
	}
}

func searchPrefix(needle []rune) []int {
	prefix := make([]int, len(needle))
	for index, matched := 1, 0; index < len(needle); index++ {
		for matched > 0 && needle[index] != needle[matched] {
			matched = prefix[matched-1]
		}
		if needle[index] == needle[matched] {
			matched++
		}
		prefix[index] = matched
	}
	return prefix
}

func (l *line) searchCell(i int) Cell {
	if l.packed != nil {
		return l.packed.chars[i].cell()
	}
	return l.cells[i]
}

func retainedLineUsedCells(line *line) int {
	used := line.cellCount()
	lastMark := -1
	if len(line.marks) > 0 {
		lastMark = int(line.marks[len(line.marks)-1].Col)
	}
	for used > lastMark+1 {
		cell := line.searchCell(used - 1)
		if cell.R != 0 && cell.R != ' ' || cell.Attr&WideTail != 0 {
			break
		}
		used--
	}
	return used
}

func (t *Terminal) bufferLineCount() int {
	if t.onAlt {
		return len(t.alt.lines)
	}
	return t.histCount + len(t.main.lines)
}

func (t *Terminal) bufferLine(index int) *line {
	if t.onAlt {
		return t.alt.lines[index]
	}
	if index < t.histCount {
		return t.histAt(index)
	}
	return t.main.lines[index-t.histCount]
}

// ViewLine returns the retained-buffer line displayed at view row, or -1 when
// row lies outside the screen.
func (t *Terminal) ViewLine(row int) int {
	if row < 0 || row >= t.ViewRows() {
		return -1
	}
	if t.onAlt {
		return row
	}
	return t.histCount - t.view + row
}

// RevealLine scrolls the main-screen view to include line, centered when the
// retained history permits it. The alternate screen cannot scroll.
func (t *Terminal) RevealLine(line int) bool {
	if line < 0 || line >= t.bufferLineCount() || t.onAlt {
		return false
	}
	top := clampInt(line-t.rows/2, 0, t.histCount)
	view := t.histCount - top
	return t.Scroll(view - t.view)
}
