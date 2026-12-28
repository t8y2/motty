package workbench

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"motty/internal/ai/gate"
	"motty/internal/ai/tools"
	"motty/internal/ftpclient"
)

func TestAgentFTPPickerAndProtocolChange(t *testing.T) {
	_, options := newWorld(t)
	s := newTestState(t, options)
	defer s.Close()
	h := Host{ID: 17, CatalogID: "archive", Protocol: protocolFTP, Label: "archive", Address: "files.example.com", Port: 21}
	h.finish()
	s.hosts = []Host{h}
	s.hostDataChanged()
	s.setAgentHostMode(agentHostModeAll)
	s.openNewHostDialog()
	s.editor.setProtocol(protocolFTP)
	if s.editor.agentAccess || s.agentHosts[h.CatalogID] {
		t.Fatal("FTP inherited bulk SSH access")
	}
	s.editor.agentAccess = true
	s.editor.setProtocol(protocolSSH)
	if s.editor.agentAccess {
		t.Fatal("switching from FTP granted shell access")
	}
	s.closeModal()
	s.Click(hitSettings)
	s.selectSettingsCategory(settingsMCP)
	var settings gfx.Canvas
	s.Paint(&settings, gfx.Size{Width: 1280, Height: 2400})
	if button, ok := hitByID(&settings, hitAISetAgentHostsView); !ok || button.Disabled {
		t.Fatal("FTP-only catalog cannot open the picker")
	}
	s.Click(hitAISetAgentHostsView)
	var picker gfx.Canvas
	s.Paint(&picker, gfx.Size{Width: 1000, Height: 750})
	id := hitAgentHostsList.At(int(h.ID))
	if hit, ok := hitByID(&picker, id); !ok || hit.Checked {
		t.Fatal("FTP should be offered unchecked")
	}
	s.Click(id)
	read := func() hostCatalog {
		t.Helper()
		catalog, err := readAgentCatalog(options.StatePath)
		if err != nil {
			t.Fatal(err)
		}
		return catalog
	}
	if hosts := read(); len(hosts.agentHostList()) != 1 || !hosts.agentHosts[h.CatalogID] {
		t.Fatal("FTP authorization did not survive reload")
	}
	s.Click(id)
	if hosts := read(); len(hosts.agentHostList()) != 0 {
		t.Fatal("revoked FTP grant survived reload")
	}
}

// A real control socket verifies that a file tool uses the saved FTP account.
// MLST needs no passive data listener. An SSH handshake cannot pass this test.
func TestAgentFTPFileOnly(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(5 * time.Second))
		fmt.Fprint(conn, "220 files ready\r\n")
		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			reply := "500 unsupported"
			switch scanner.Text() {
			case "USER ops":
				reply = "331 password"
			case "PASS pw":
				reply = "230 accepted"
			case "FEAT":
				reply = "211-Features\r\n MLST type*;size*;\r\n211 end"
			case "TYPE I":
				reply = "200 ok"
			case "PWD":
				reply = "257 \"/\""
			case "MLST /note":
				reply = "250-Listing\r\n type=file;size=17; /note\r\n250 end"
			case "QUIT":
				return
			}
			fmt.Fprint(conn, reply+"\r\n")
		}
	}()
	w := newAgentWorld(t)
	b, call := testAgentDispatch(t, w)
	h := savedHost{ID: "host_web", Label: "files", Address: "127.0.0.1", Port: uint16(ln.Addr().(*net.TCPAddr).Port), User: "ops", savedTransport: savedTransport{Protocol: "ftp", FTPMode: ftpclient.TLSOff}}
	saved := savedState{Hosts: []savedHost{h}, AgentHosts: []string{h.ID}}
	ctx := gate.WithOutputOwner(t.Context(), "client")
	saveAgentCatalog(t, w, saved)
	if result := call(ctx, tools.NameListHosts, []byte("{}")); result.IsError || strings.Contains(result.Text, h.ID) {
		t.Fatalf("SSH grant followed protocol change: %+v", result)
	}
	saved.AgentHosts = nil
	saved.AgentFTPHosts = []string{h.ID}
	saveAgentCatalog(t, w, saved)
	if err := b.RefreshPermissions(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := b.acquire(ctx, h.ID); !errors.Is(err, errFTPTerminal) {
		t.Fatalf("FTP terminal: %v", err)
	}
	if _, err := b.JobStart(ctx, tools.TerminalStartArgs{Session: h.ID, Command: "pwd"}); !errors.Is(err, errFTPTerminal) {
		t.Fatalf("FTP command job: %v", err)
	}
	if _, err := b.ExecCommand(ctx, tools.HostExecArgs{Session: h.ID, Command: "pwd"}); !errors.Is(err, errFTPTerminal) {
		t.Fatalf("exec: %v", err)
	}
	if err := b.auditLog.SetSetting(agentModeSetting, AgentModeReadOnly); err != nil {
		t.Fatal(err)
	}
	if result := call(ctx, tools.NameSFTPRemove, []byte(`{"session":"host_web","path":"/note"}`)); !result.Denied {
		t.Fatalf("read-only removal: %+v", result)
	}
	if result := call(ctx, tools.NameSFTPStat, []byte(`{"session":"host_web","path":"/note"}`)); result.IsError || !strings.Contains(result.Text, `"size":17`) {
		t.Fatalf("stat: %+v", result)
	}
	saved.Hosts[0].Protocol = ""
	saveAgentCatalog(t, w, saved)
	if result := call(ctx, tools.NameListHosts, []byte("{}")); result.IsError || strings.Contains(result.Text, h.ID) {
		t.Fatalf("FTP grant became an SSH grant: %+v", result)
	}
}

// A revocation while a server is still greeting us must cancel login. This
// also covers a desktop transfer, which has no entry in the SSH pool.
func TestAgentFTPRevokeDuringLogin(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	w := newAgentWorld(t)
	h := savedHost{ID: "files", Label: "archive", Address: "127.0.0.1", Port: uint16(ln.Addr().(*net.TCPAddr).Port), savedTransport: savedTransport{Protocol: "ftp"}}
	saved := savedState{Hosts: []savedHost{h}, AgentFTPHosts: []string{h.ID}}
	saveAgentCatalog(t, w, saved)
	b := w.backend()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := b.RefreshPermissions(ctx); err != nil {
		t.Fatal(err)
	}
	target, err := b.resolve(h.ID)
	if err != nil {
		t.Fatal(err)
	}
	remote, err := b.openAgentFTP(ctx, target)
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	done := make(chan error, 1)
	go func() { _, err := remote.ReadDir("/"); done <- err }()
	if err := ln.(*net.TCPListener).SetDeadline(time.Now().Add(4 * time.Second)); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	saved.AgentFTPHosts = nil
	saveAgentCatalog(t, w, saved)
	if err := b.RefreshPermissions(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || ctx.Err() != nil {
			t.Fatalf("login was not interrupted on revocation: %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("login remained active after revocation")
	}
}
