package workbench

import (
	"testing"
	"time"

	"motty/internal/monitoring"
	"motty/internal/remotestats"
)

func TestDashboardSummaryAndChartRevisions(t *testing.T) {
	s := newTestState(t, testOptions(t))
	p := monitoring.Panel{ID: "p", Hosts: []string{"host"}, Retention: 60, Interval: 2}
	e := &s.dashboard.engine
	e.Set(p, true)
	now := time.Now()
	for i := range 360 {
		e.Publish("host", now.Add(time.Duration(i*2)*time.Second), remotestats.Sample{CPUPercent: float64(i % 100)})
	}
	summary := s.dashboardSummary(&p, "host")
	if !summary.snapshot.HasSample || len(summary.snapshot.Points) != 0 {
		t.Fatal("layout must get a sample without chart history")
	}
	r := s.dashboardRow(&p, "host", 160)
	if len(r.snapshot.Points) == 0 {
		t.Fatal("revealed row has no chart")
	}
	before := r.snapshot.Points
	s.dashboardSummary(&p, "host")
	r = s.dashboardRow(&p, "host", 161)
	if &r.snapshot.Points[0] != &before[0] {
		t.Fatal("same chart resolution reduced history again")
	}
	e.Publish("host", now.Add(720*time.Second), remotestats.Sample{CPUPercent: 99})
	s.dashboardSummary(&p, "host")
	r = s.dashboardRow(&p, "host", 161)
	if n := len(r.snapshot.Points); n == 0 || !r.snapshot.Points[n-1].At.Equal(now.Add(720*time.Second)) {
		t.Fatal("summary suppressed the next sample")
	}
}
