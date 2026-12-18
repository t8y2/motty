package workbench

import (
	"testing"

	"motty/internal/sessionimport"
)

func TestSessionImportCarriesNotesToHosts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	plan := state.sessionImportPlan(sessionimport.Result{Entries: []sessionimport.Entry{
		{Name: "import-ssh", Protocol: sessionimport.SSH, Host: "ssh.example", Port: 22, Notes: "line one\nline two"},
		{Name: "import-rdp", Protocol: sessionimport.RDP, Host: "rdp.example", Port: 3389, Notes: "rdp note"},
	}})
	byLabel := map[string]Host{}
	for _, host := range plan.hosts {
		byLabel[host.Label] = host
	}
	if got := byLabel["import-ssh"].Notes; got != "line one\nline two" {
		t.Errorf("SSH host notes = %q, want two lines", got)
	}
	if got := byLabel["import-rdp"].Notes; got != "rdp note" {
		t.Errorf("RDP host notes = %q, want %q", got, "rdp note")
	}
}
