package workspace

import (
	"errors"
	"testing"
)

func TestDeckPaneLimitIsConfigurable(t *testing.T) {
	deck := &Deck{}
	if got := deck.PaneLimit(); got != DefaultMaxPanes {
		t.Fatalf("zero deck limit = %d, want %d", got, DefaultMaxPanes)
	}
	deck.SetPaneLimit(3)
	id, pane, err := deck.Create("A")
	if err != nil {
		t.Fatal(err)
	}
	for index := 1; index < 3; index++ {
		next, err := deck.Split(id, pane, Vertical)
		if err != nil {
			t.Fatalf("split %d: %v", index, err)
		}
		pane = next
	}
	if _, err := deck.Split(id, pane, Vertical); !errors.Is(err, ErrPaneLimit) {
		t.Fatalf("over the configured limit: %v", err)
	}
	if got := len(deck.Panes(id, nil)); got != 3 {
		t.Fatalf("panes = %d, want 3", got)
	}
}

func TestDeckPaneLimitClampsToWhatABuildHolds(t *testing.T) {
	deck := &Deck{}
	for _, test := range []struct {
		set  int
		want int
	}{
		{set: 1, want: MinMaxPanes},
		{set: 2, want: 2},
		{set: MaxPanes, want: MaxPanes},
		{set: MaxPanes + 40, want: MaxPanes},
	} {
		deck.SetPaneLimit(test.set)
		if got := deck.PaneLimit(); got != test.want {
			t.Fatalf("SetPaneLimit(%d) = %d, want %d", test.set, got, test.want)
		}
	}
}
