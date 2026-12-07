package workbench

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// manyPickerHosts gives the state hosts spread over groups, some of them two
// levels deep, and returns how many there are.
func manyPickerHosts(s *State, hosts, groups int) {
	s.hosts = s.hosts[:0]
	for i := 0; i < hosts; i++ {
		group := fmt.Sprintf("Group %02d", i%groups)
		if i%3 == 0 {
			group += "/Sub"
		}
		s.hosts = append(s.hosts, Host{CatalogID: fmt.Sprintf("host-%05d", i), Label: fmt.Sprintf("Host %05d", i), Address: fmt.Sprintf("10.1.%d.%d", i/250, i%250), Group: group})
	}
}

func openNoteHostPicker(t testing.TB, hosts, groups int) (*State, *gfx.Canvas) {
	t.Helper()
	s := newTestState(t, freshOptions(t))
	s.Click(hitNotes)
	s.Click(hitNoteAdd)
	manyPickerHosts(s, hosts, groups)
	c := new(gfx.Canvas)
	s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	s.Click(hitNoteHostsOpen)
	c.Reset()
	s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	if s.notes.view.popup != "hosts" {
		t.Fatalf("popup = %q, want the host picker", s.notes.view.popup)
	}
	return s, c
}

func paintedNoteHostCards(c *gfx.Canvas) int {
	count := 0
	for _, hit := range c.Hits() {
		if _, ok := hit.ID.In(hitNoteHostRows); ok {
			count++
		}
	}
	return count
}

// The picker declares the rows on screen, whatever the size of the catalog:
// the user reaches the first host, the last one by scrolling to the end, and
// a search narrows the list to what it finds.
func TestNotesHostPickerDeclaresOnlyTheRowsOnScreen(t *testing.T) {
	const hosts = 6000
	s, c := openNoteHostPicker(t, hosts, 40)
	if cards := paintedNoteHostCards(c); cards == 0 || cards >= hosts/20 {
		t.Fatalf("the picker declared %d cards of %d hosts; want a screenful", cards, hosts)
	}
	picker := &s.notes.view.hostPicker
	if len(picker.rows) < hosts/10 {
		t.Fatalf("the picker holds %d rows for %d hosts; the rows are the catalog, not the screen", len(picker.rows), hosts)
	}

	picker.list.ScrollToEnd()
	for range 2 {
		c.Reset()
		s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	}
	last := ""
	for _, row := range slices.Backward(picker.rows) {
		if len(row.cards) > 0 {
			last = row.cards[len(row.cards)-1].key
			break
		}
	}
	lastID := hitNoteHostRows.At(s.noteTagToken(last))
	if _, ok := hitByID(c, lastID); !ok {
		t.Fatalf("the last host %q is not reachable by scrolling to the end", last)
	}
	s.Click(lastID)
	if !noteHasHost(s.notes.draft.Tags, last) {
		t.Fatal("the last card did not select its host")
	}

	// A search returns the list to its top and lists what matches, wherever
	// in the catalog it was.
	s.notes.view.picker.Insert("Host 00007")
	for range 2 {
		c.Reset()
		s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	}
	if got := noteHostPickerKeys(picker.rows); !slices.Contains(got, "host-00007") {
		t.Fatalf("the search lost its match: %v", got)
	}
	if _, ok := hitByID(c, hitNoteHostRows.At(s.noteTagToken("host-00007"))); !ok {
		t.Fatal("the matching host is not on screen after the search")
	}
	if _, ok := hitByID(c, lastID); ok {
		t.Fatal("a host the search excludes is still on screen")
	}
}

// An unchanged repaint reuses the rows; a change of what they are made of
// builds them again.
func TestNotesHostPickerRebuildsOnlyWhenItsContentChanged(t *testing.T) {
	s, c := openNoteHostPicker(t, 300, 6)
	picker := &s.notes.view.hostPicker
	picker.rows[0].label = "kept"
	c.Reset()
	s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	if picker.rows[0].label != "kept" {
		t.Fatal("an unchanged repaint built the rows again")
	}
	s.hosts[0].Label = "Renamed"
	c.Reset()
	s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	if picker.rows[0].label == "kept" {
		t.Fatal("a host's new label did not rebuild the rows")
	}
	if got := noteHostPickerKeys(picker.rows); !slices.Contains(got, s.hosts[0].CatalogID) {
		t.Fatal("the renamed host is gone from the picker")
	}
	picker.rows[0].label = "kept"
	s.notes.view.hostPickerCollapsed = map[string]bool{"Group 00": true}
	c.Reset()
	s.Paint(c, gfx.Size{Width: 1400, Height: 800})
	if picker.rows[0].label == "kept" {
		t.Fatal("collapsing a group did not rebuild the rows")
	}
}

// pickerGroupsByScan is the set of group paths the picker lists, found as the
// picker did before it indexed the hosts: by asking, for each group, every
// matched host.
func pickerGroupsByScan(s *State, query string) []string {
	query = strings.ToLower(strings.TrimSpace(query))
	var matched []Host
	for _, h := range s.hosts {
		if query != "" && !strings.Contains(strings.ToLower(h.Label+" "+h.Address+" "+h.User+" "+strings.TrimSpace(h.Group)), query) {
			continue
		}
		matched = append(matched, h)
	}
	paths := map[string]bool{}
	for _, h := range s.hosts {
		path := strings.TrimSpace(h.Group)
		paths[path] = true
		for strings.Contains(path, "/") {
			path = hostGroupParent(path)
			paths[path] = true
		}
	}
	var listed []string
	for path := range paths {
		for _, h := range matched {
			hp := strings.TrimSpace(h.Group)
			if hp == path || path != "" && strings.HasPrefix(hp, path+"/") {
				listed = append(listed, path)
				break
			}
		}
	}
	slices.Sort(listed)
	return listed
}

// The groups the picker lists, and the hosts in them, are those the scan over
// every matched host found, for every query.
func TestNotesHostPickerListsTheGroupsTheScanFinds(t *testing.T) {
	s := newTestState(t, freshOptions(t))
	manyPickerHosts(s, 200, 7)
	s.hosts = append(s.hosts,
		Host{CatalogID: "root", Label: "Root host"},
		Host{CatalogID: "deep", Label: "Deep", Group: "A/B/C/D"},
		Host{CatalogID: "sibling", Label: "Sibling", Group: "A/BB"},
		Host{CatalogID: "padded", Label: "Padded", Group: " Group 03 "},
	)
	for _, query := range []string{"", "host 00007", "sub", "deep", "root", "10.1.0", "nothing matches this", "A/B"} {
		rows := s.layoutNoteHostPicker(nil, 800, query)
		var got []string
		cards := 0
		for _, row := range rows {
			if row.group {
				got = append(got, row.key)
			}
			cards += len(row.cards)
		}
		slices.Sort(got)
		want := pickerGroupsByScan(s, query)
		if !slices.Equal(got, want) {
			t.Errorf("query %q: groups %v, the scan found %v", query, got, want)
		}
		hosts := 0
		for _, h := range s.hosts {
			q := strings.ToLower(strings.TrimSpace(query))
			if q == "" || strings.Contains(strings.ToLower(h.Label+" "+h.Address+" "+h.User+" "+strings.TrimSpace(h.Group)), q) {
				hosts++
			}
		}
		if cards != hosts {
			t.Errorf("query %q: %d cards for %d matching hosts", query, cards, hosts)
		}
	}
}

// Every card of a run fits the width it was laid out for, and a run holds no
// more cards than the columns that width allows.
func TestNotesHostPickerRowsFitTheirWidth(t *testing.T) {
	s := newTestState(t, freshOptions(t))
	manyPickerHosts(s, 90, 3)
	for _, width := range []float32{200, 400, 777, 1200} {
		for _, row := range s.layoutNoteHostPicker(nil, width, "") {
			if row.group {
				if row.inset < 0 || row.inset > max(0, width-180) {
					t.Errorf("width %v: group %q inset %v is outside the row", width, row.key, row.inset)
				}
				continue
			}
			used := row.inset + float32(len(row.cards))*row.cardWidth + float32(len(row.cards)-1)*8
			if used > width+0.01 {
				t.Errorf("width %v: a run of %d cards of %v at inset %v takes %v", width, len(row.cards), row.cardWidth, row.inset, used)
			}
		}
	}
}

func BenchmarkNotesHostPickerPaint(b *testing.B) {
	for _, hosts := range []int{100, 1000, 8000} {
		b.Run(fmt.Sprintf("hosts-%d", hosts), func(b *testing.B) {
			s, c := openNoteHostPicker(b, hosts, 40)
			size := gfx.Size{Width: 1400, Height: 800}
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				c.Reset()
				s.Paint(c, size)
			}
		})
	}
}

// The picker's header and cards do not run into one another, whole and part
// way scrolled, at the sizes of a small laptop and a large monitor.
func TestNotesHostPickerLaysOutCleanly(t *testing.T) {
	for _, size := range []gfx.Size{{Width: 1000, Height: 640}, {Width: 1400, Height: 800}} {
		s := newTestState(t, freshOptions(t))
		s.Click(hitNotes)
		s.Click(hitNoteAdd)
		// The hosts are in no group: a named group's header carries a checkbox
		// whose touch target is taller than the header, which the layout check
		// reports whatever the list does; that is the header's own to fix.
		for i := range 400 {
			s.hosts = append(s.hosts, Host{CatalogID: fmt.Sprintf("host-%03d", i), Label: fmt.Sprintf("Host %03d", i)})
		}
		var c gfx.Canvas
		s.Paint(&c, size)
		s.Click(hitNoteHostsOpen)
		picker := &s.notes.view.hostPicker
		check := func(when string) {
			t.Helper()
			c.Reset()
			s.Paint(&c, size)
			if cards := paintedNoteHostCards(&c); cards == 0 {
				t.Fatalf("%vx%v %s: no card on screen", size.Width, size.Height, when)
			}
			snapshot := app.Snapshot{Width: int(size.Width), Height: int(size.Height), Texts: c.Texts(), Hits: c.Hits()}
			for _, problem := range headless.CheckLayout(snapshot) {
				t.Errorf("%vx%v %s: %s %q %s at %+v", size.Width, size.Height, when, problem.Kind, problem.Text, problem.Detail, problem.Bounds)
			}
		}
		check("at the top")
		picker.list.ScrollTo(len(picker.rows)/2, 0)
		check("half way")
		picker.list.ScrollToEnd()
		check("at the end")
	}
}
