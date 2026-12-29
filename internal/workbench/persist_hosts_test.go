package workbench

import (
	"fmt"
	"reflect"
	"testing"

	"motty/internal/desktop"
	"motty/internal/ftpclient"
)

func TestSavedHostReusePreservesEdits(t *testing.T) {
	s := new(State)
	s.hosts = []Host{
		{CatalogID: "ssh", Tags: "a, b", RemoteLogPaths: []remoteLogPath{{Name: "log", Path: "/a"}}},
		{CatalogID: "ftp", Protocol: protocolFTP},
		{CatalogID: "vnc", Protocol: protocolVNC},
	}
	old, _ := s.snapshotHosts(nil)
	s.hosts[0].loginSteps.Draft = "draft"
	current, steps := s.snapshotHosts(old)
	if &current[0] != &old[0] || steps["ssh"].Draft != "draft" {
		t.Fatal("independent login steps rebuilt the catalog or were lost")
	}
	check := func() {
		t.Helper()
		got, _ := s.snapshotHosts(old)
		want, _ := s.snapshotHosts(nil)
		if !reflect.DeepEqual(got, want) || reflect.DeepEqual(got, old) {
			t.Fatal("edit missed by the incremental host snapshot")
		}
		old = got
	}
	s.hosts[0].RemoteLogPaths[0].Path = "/b"
	if old[0].RemoteLogPaths[0].Path != "/a" {
		t.Fatal("saved paths alias the editor")
	}
	check()
	s.hosts[0].Tags = "a, c"
	check()
	s.hosts[1].FTPMode = ftpclient.TLSImplicit
	check()
	s.hosts[2].DesktopScreen = 2
	check()
	s.hosts[2].DesktopScreen = 0
	s.hosts[2].DesktopRegion = desktop.Rect{Width: 80, Height: 60}
	check()
	s.hosts[2].DesktopRegion.X++
	check()
	s.hosts[0], s.hosts[2] = s.hosts[2], s.hosts[0]
	check()
	s.hosts = s.hosts[:2]
	check()
	s.hosts = append(s.hosts, Host{CatalogID: "new"})
	check()
}

func BenchmarkHostSnapshot(b *testing.B) {
	s := new(State)
	s.hosts = make([]Host, 10000)
	for i := range s.hosts {
		s.hosts[i] = Host{CatalogID: fmt.Sprint(i), Label: "test", Address: "example.org", Tags: "lab, servers"}
	}
	old, _ := s.snapshotHosts(nil)
	for _, tc := range []struct {
		name string
		base []savedHost
	}{{"Full", nil}, {"Unchanged", old}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				s.snapshotHosts(tc.base)
			}
		})
	}
}
