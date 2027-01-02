package workbench

import "github.com/vivaui/viva/ui"

// Viva selections contain source row indexes. This list translates them to
// stable record IDs across a refresh, sort or deletion.
type keychainSelection struct {
	checked     ui.Selection
	rows        []string
	active      string
	initialized bool
}

func (s *keychainSelection) sync(table *ui.TableState, count int, seed string, idAt func(int) string) int {
	table.Selection = &s.checked
	rowsMatch := len(s.rows) == count
	if rowsMatch {
		same := true
		for i, id := range s.rows {
			if id != idAt(i) {
				same = false
				break
			}
		}
		if same && (seed == "" || seed == s.active) && s.initialized {
			return table.Selected()
		}
	}
	selected := make(map[string]bool, s.checked.Len())
	for row := range s.checked.All() {
		if row >= 0 && row < len(s.rows) {
			selected[s.rows[row]] = true
		}
	}
	cursor := s.active
	programmatic := !s.initialized || seed != "" && seed != s.active
	if programmatic {
		cursor = seed
	}
	s.checked.Clear()
	s.rows = s.rows[:0]
	nextCursor := -1
	for row := range count {
		id := idAt(row)
		s.rows = append(s.rows, id)
		if selected[id] {
			s.checked.Add(row)
		}
		if id == cursor {
			nextCursor = row
		}
	}
	if !s.initialized && count > 0 {
		if nextCursor < 0 {
			nextCursor = 0
		}
		s.initialized = true
	}
	if programmatic && nextCursor >= 0 {
		s.checked.Add(nextCursor)
	}
	if nextCursor < 0 && s.checked.Len() > 0 {
		for row := range count {
			if s.checked.Has(row) {
				nextCursor = row
				break
			}
		}
	}
	if nextCursor < 0 && count > 0 {
		nextCursor = 0
	}
	table.Select(-1)
	table.Select(nextCursor)
	if nextCursor >= 0 {
		s.active = s.rows[nextCursor]
	} else {
		s.active = ""
	}
	return nextCursor
}

func (s *keychainSelection) selectedIDs() []string {
	ids := make([]string, 0, s.checked.Len())
	for row, id := range s.rows {
		if s.checked.Has(row) {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *keychainSelection) selectIDs(ids []string) {
	s.checked.Clear()
	selected := make(map[string]bool, len(ids))
	for _, id := range ids {
		selected[id] = true
	}
	for row, id := range s.rows {
		if selected[id] {
			s.checked.Add(row)
		}
	}
}

func (s *keychainSelection) clear(table *ui.TableState) {
	s.checked.Clear()
	if row := table.Selected(); row >= 0 {
		table.Select(-1)
		table.Select(row)
	}
}

func (s *keychainSelection) rightClick(table *ui.TableState, row int) {
	if row < 0 || row >= len(s.rows) {
		return
	}
	if !s.checked.Has(row) {
		s.checked.Clear()
		s.checked.Add(row)
	}
	table.Select(row)
	s.active = s.rows[row]
}
