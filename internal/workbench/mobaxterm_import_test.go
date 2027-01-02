package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"motty/internal/sessionimport"
)

// A MobaXterm session behind an SSH gateway is saved with that gateway as its
// jump host. Without it the host would be reached directly.
func TestSessionImportKeepsMobaXtermGateway(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	path := filepath.Join(t.TempDir(), "s.mxtsessions")
	line := "db=#109#0%10.0.0.5%22%deploy%%-1%-1%%bastion.example.com%2222%jump%0%0%0%%%-1%0%0%0%%1080%%0%0%1#MobaFont%10#0#\r\n"
	if err := os.WriteFile(path, []byte("[Bookmarks]\r\nSubRep=\r\nImgNum=42\r\n"+line), 0o600); err != nil {
		t.Fatal(err)
	}
	result, err := sessionimport.ParseMobaXterm(path)
	if err != nil {
		t.Fatal(err)
	}
	plan := state.sessionImportPlan(result)
	if len(plan.hosts) != 2 || len(plan.proxies) != 1 {
		t.Fatalf("hosts = %+v, routes = %+v", plan.hosts, plan.proxies)
	}
	target, jump := plan.hosts[0], plan.hosts[1]
	if target.Address != "10.0.0.5" || jump.Address != "bastion.example.com" || jump.Port != 2222 || jump.User != "jump" {
		t.Fatalf("target = %+v, jump = %+v", target, jump)
	}
	if route := plan.proxies[0]; route.TargetID != target.ID || route.JumpID != jump.ID {
		t.Fatalf("route = %+v, target %d, jump %d", route, target.ID, jump.ID)
	}
}

// A session behind a chain of gateways is not saved at all, because its host
// would then be reached directly.
func TestSessionImportLeavesOutMobaXtermGatewayChain(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	result, err := sessionimport.ParseMobaXterm(filepath.Join("..", "sessionimport", "testdata", "mobaxterm_routes.mxtsessions"))
	if err != nil {
		t.Fatal(err)
	}
	plan := state.sessionImportPlan(result)
	if len(plan.hosts) != 3 || len(plan.proxies) != 1 {
		t.Fatalf("hosts = %+v, routes = %+v", plan.hosts, plan.proxies)
	}
	for _, host := range plan.hosts {
		if host.Address == "10.0.0.6" || host.Label == "gateway chain" {
			t.Errorf("saved %+v without its route", host)
		}
	}
}

// The encoding question shows the first session that the two encodings read
// differently, and is only asked when there is one. "\xc3\xa9" is an é in UTF-8
// and another character in GB18030.
func TestMobaXtermEncodingQuestionComparesValues(t *testing.T) {
	const (
		plain = "=#109#0%10.0.0.6%22%deploy%%-1%-1#MobaFont%10#0#\r\n"
		// The gateway login and the key file are filled in below.
		before, between, after = "=#109#0%10.0.0.5%22%deploy%%-1%-1%%bastion.example.com%2222%", "%0%0%0%", "%%-1%0%0%0%%1080%%0%0%1#MobaFont%10#0#\r\n"
	)
	routed := "routed" + before + "jump" + between + after
	for _, test := range []struct {
		name, lines, utf8, gb string
	}{
		{"routed session before the one that differs", routed + "Caf\xc3\xa9" + plain,
			"Café (deploy@10.0.0.6)", "Caf\u8305 (deploy@10.0.0.6)"},
		{"gateway login", "db" + before + "ren\xc3\xa9" + between + after,
			"db (deploy@10.0.0.5): rené@bastion.example.com", "db (deploy@10.0.0.5): ren\u8305@bastion.example.com"},
		{"key file", "db" + before + "jump" + between + `C:\ren` + "\xc3\xa9.ppk" + after,
			`db (deploy@10.0.0.5): C:\rené.ppk`, "db (deploy@10.0.0.5): C:\\ren\u8305.ppk"},
		{"no session differs", "; \xc3\xa9\r\n" + routed, "", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, options := newWorld(t)
			state := newTestState(t, options)
			t.Cleanup(state.Close)
			path := filepath.Join(t.TempDir(), "s.mxtsessions")
			if err := os.WriteFile(path, []byte("[Bookmarks]\r\nSubRep=\r\nImgNum=42\r\n"+test.lines), 0o600); err != nil {
				t.Fatal(err)
			}
			state.readSessionImport(sessionimport.MobaXterm, []string{path}, sessionimport.ParseOptions{}, false)
			if asked := state.modal == modalMobaEncoding; asked != (test.utf8 != "") {
				t.Fatalf("asked for the encoding = %v", asked)
			}
			if got := state.mobaEncoding; got.utf8 != test.utf8 || got.gb != test.gb {
				t.Fatalf("samples = %q and %q, want %q and %q", got.utf8, got.gb, test.utf8, test.gb)
			}
		})
	}
}
