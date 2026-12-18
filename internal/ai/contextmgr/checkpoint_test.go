package contextmgr

import "testing"

func TestCompactionEventsSurviveCheckpointAdvances(t *testing.T) {
	legacy := Checkpoint{Count: 2, Summary: "old", Times: 3, Before: 300, After: 100}
	events := legacy.CompactionEvents()
	if len(events) != 1 || events[0].At != 2 || events[0].Before != 0 {
		t.Fatalf("legacy marker: %+v", events)
	}
	next := (Checkpoint{Count: 4, Summary: "new", Before: 120, After: 60}).WithCompactionEvent(legacy, 7, true)
	last := (Checkpoint{Count: 6, Summary: "last", Before: 80, After: 40}).WithCompactionEvent(next, 10, false)
	if len(last.Events) != 3 || !last.Events[1].Automatic || last.Events[1].At != 7 || last.Events[2].Automatic || last.Events[2].Before != 80 {
		t.Fatalf("events: %+v", last.Events)
	}
	if len(next.Events) != 2 || len(legacy.Events) != 0 {
		t.Fatal("advancing a checkpoint mutated earlier events")
	}
}
