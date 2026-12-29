package workbench

import (
	"errors"
	"testing"

	"motty/internal/sshconn"
)

func TestSFTPHostFormAndCatalog(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.Click(hitAddHost)
	e := &state.editor
	for _, chooser := range []bool{false, true} {
		e.choosingType = chooser
		for query, want := range map[string]hostConnectionType{"ftp": connectionFTP, "sftp": connectionSFTP} {
			e.typeSearch.SetText(query)
			if specs := state.visibleHostTypeSpecs(); len(specs) == 0 || specs[0].kind != want {
				t.Fatalf("first match for %q in chooser=%v should be %v", query, chooser, want)
			}
		}
	}
	e.address.Insert("files.example.org")
	e.user.Insert("alice")
	e.password.Insert("draft")
	e.forwardX11, e.agentForward, e.interactiveOnly = true, true, true
	e.transfer = transferSCP
	e.loginCommand.Insert("pwd")
	chooseNewHostType(state, connectionSFTP)
	if e.port.String() != "22" || e.password.String() != "draft" || !e.showsStartFolders() {
		t.Fatal("SFTP should keep the SSH account and offer startup folders on port 22")
	}
	e.advancedOpen = true
	canvas, _ := paintedTexts(state)
	if _, ok := hitByID(canvas, hitDialogLoginCommand); ok {
		t.Fatal("SFTP offered a shell command")
	}
	e.remoteStart.Insert("/incoming")
	e.auth, e.identity, e.algoMode = authPrivateKey, "saved-key", algoCompatible
	host := e.host(state.nextHostID)
	if !host.fileEndpoint() || !host.isRouteTarget() || host.isSSH() || host.supportsAgent() ||
		host.ForwardX11 || host.AgentForward || host.interactiveOnly() || host.LoginCommand != "" {
		t.Fatal("file account inherited terminal settings or lost its file route")
	}
	if !connectionSFTP.matches(host) || connectionSSH.matches(host) || connectionFTP.matches(host) || state.hostProtocolTagLabel(host) != "SFTP" {
		t.Fatal("SFTP host is not independently labelled and filtered")
	}
	record := savedHost{ID: host.CatalogID, Label: "files", Address: host.Address, User: host.User, Port: host.Port, savedTransport: host.transport()}
	if record.Protocol != "sftp" {
		t.Fatalf("saved protocol = %q", record.Protocol)
	}
	hosts, _ := decodeHosts([]savedHost{record}, nil, 1)
	if len(hosts) != 1 || !sameEndpoint(host, hosts[0]) || hosts[0].Transfer != transferSFTP ||
		hosts[0].Identity != host.Identity || hosts[0].Auth != authPrivateKey || hosts[0].Algo == nil || hosts[0].Algo.mode != algoCompatible {
		t.Fatalf("lost SFTP settings on reload: %+v", hosts)
	}
	e.load(hosts[0])
	if e.connectionType() != connectionSFTP || e.remoteStart.String() != "/incoming" || e.identity != host.Identity {
		t.Fatal("editing a saved SFTP host lost its type, startup folder or key")
	}
	if sheet, ok := hostSheetTransport(hostSheetProtocolOf(host)); !ok || sheet.Protocol != "sftp" {
		t.Fatal("SFTP Excel round trip")
	}
}

func TestSFTPHostOpensOnlyFileWorkspace(t *testing.T) {
	world, options := newWorld(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	ssh := state.hosts[0]
	host := Host{ID: state.nextHostID, Protocol: protocolSFTP, Address: ssh.Address, Port: ssh.Port, User: ssh.User, Label: "files", Auth: authPassword}
	host.finish()
	state.hosts = append(state.hosts, host)
	if sameEndpoint(ssh, host) || catalogIDFor(ssh) == host.CatalogID {
		t.Fatal("SFTP shares its endpoint or secrets with a separate SSH host")
	}
	if state.openHostSession(host) != nil || len(state.sessions) != 0 || len(world.configs) != 1 || state.sftpWorkspace == nil {
		t.Fatal("SFTP should dial once in the file workspace without a terminal")
	}
	config := world.configs[0]
	auth := config.Authentication[sshconn.Endpoint{Host: host.Address, Port: host.Port, User: host.User}]
	if !config.NoProbes || config.PrimaryShell || config.InteractiveOnly || !config.KeepAlive.UseTCP ||
		auth.Methods != sshconn.AuthPassword|sshconn.AuthKeyboardInteractive {
		t.Fatal("file-only SSH policy or password authentication changed")
	}
	tab, _ := state.sftpWorkspace.findOpenTabForHost(host)
	if tab == nil || !tab.ownsConnection || tab.session.host.Transfer != transferSFTP {
		t.Fatal("missing dedicated SFTP tab")
	}
	conn := world.conns[0]
	conn.sftp = &workbenchSFTPRemote{cwd: "/incoming"}
	conn.set(func(status *sshconn.Status) { status.Phase = sshconn.PhaseConnected })
	waitSFTPWorkspace(t, state, func() bool { return !tab.view.busy && tab.view.path == "/incoming" })
	state.newHostSession(host)
	if len(world.configs) != 1 || len(state.sessions) != 0 {
		t.Fatal("opening the same account again should focus the existing file tab")
	}
	denied := errors.New("subsystem request failed")
	refusal := &fakeConn{sftpErr: denied}
	if _, err := openRemoteFiles(refusal, tab.session.host.Transfer); !errors.Is(err, denied) || refusal.scpOpens != 0 {
		t.Fatal("a refused SFTP subsystem must not result in an SCP command")
	}
}

func TestSFTPHostQuickConnect(t *testing.T) {
	state := newTestState(t, testOptions(t))
	address := "deploy@prod.example.com"
	bare, err := parseConnection(address)
	if err != nil {
		t.Fatal(err)
	}
	scope := quickConnectScope{kind: connectionSFTP}
	scope.applyProtocol(&bare)
	if bare.protocol != protocolSFTP || !bare.files || bare.port != 22 || !bare.explicitProtocol {
		t.Fatal("SFTP filter did not select file transfer")
	}
	link, err := parseConnection("sftp://" + address)
	if err != nil {
		t.Fatal(err)
	}
	if state.resolveFileTarget(link).protocol != protocolSSH {
		t.Fatal("existing SSH file links must continue to find the saved SSH host")
	}
	state.hosts = append(state.hosts, Host{Protocol: protocolSFTP, Address: bare.host, Port: bare.port, User: bare.user})
	if state.resolveFileTarget(link).protocol != protocolSFTP {
		t.Fatal("a file link should prefer the matching SFTP account")
	}
	link.files = false
	if state.resolveFileTarget(link).protocol != protocolSSH {
		t.Fatal("an SSH link must not open a file account")
	}
}
