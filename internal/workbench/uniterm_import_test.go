package workbench

import (
	"slices"
	"testing"

	"motty/internal/sessionimport"
)

func TestSessionImportPlansUniTermAuthProtocolsAndJump(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	plan := state.sessionImportPlan(sessionimport.Result{Entries: []sessionimport.Entry{
		{Name: "kerberos", Protocol: sessionimport.SSH, Host: "kerb.example", Port: 22, User: "ops",
			SSHSettings: &sessionimport.SSHSettings{Auth: "kerberos"}},
		{Name: "tunneled", Protocol: sessionimport.SSH, Host: "target.example", Port: 22, User: "ops",
			SSHSettings: &sessionimport.SSHSettings{Auth: "password", Jump: &sessionimport.SSHJump{
				Host: "jump.example", User: "jumpuser", Port: 2200, KeyPath: "/keys/jump",
			}}},
		{Name: "serial", Protocol: sessionimport.Serial, Host: "/dev/ttyUSB0", Line: "9600 7E2"},
		{Name: "desktop", Protocol: sessionimport.RDP, Host: "rdp.example", Port: 3390, User: `CORP\alice`},
		{Name: "viewer", Protocol: sessionimport.VNC, Host: "vnc.example", Port: 5900},
	}})
	byLabel := map[string]Host{}
	for _, host := range plan.hosts {
		byLabel[host.Label] = host
	}
	if byLabel["kerberos"].Auth != authKerberos {
		t.Fatalf("kerberos auth = %v, want kerberos", byLabel["kerberos"].Auth)
	}
	if byLabel["serial"].Protocol != protocolSerial || byLabel["serial"].Line.String() != "9600 7E2" {
		t.Fatalf("serial host = %+v", byLabel["serial"])
	}
	if byLabel["desktop"].Protocol != protocolRDP || byLabel["desktop"].User != `CORP\alice` {
		t.Fatalf("rdp host = %+v", byLabel["desktop"])
	}
	if byLabel["viewer"].Protocol != protocolVNC {
		t.Fatalf("vnc host = %+v", byLabel["viewer"])
	}
	jump := byLabel["tunneled → jump.example"]
	if jump.Address != "jump.example" || jump.User != "jumpuser" || jump.Port != 2200 ||
		jump.SSHOptions == nil || !slices.Equal(jump.SSHOptions.IdentityFiles, []string{"/keys/jump"}) {
		t.Fatalf("jump host = %+v", jump)
	}
	if len(plan.proxies) != 1 || plan.proxies[0].TargetID != byLabel["tunneled"].ID || plan.proxies[0].JumpID != jump.ID {
		t.Fatalf("jump route = %+v, target %d jump %d", plan.proxies, byLabel["tunneled"].ID, jump.ID)
	}
}
