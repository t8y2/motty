package kvm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestAdjustCPU(t *testing.T) {
	base := func(xml string) Config {
		t.Helper()
		c, err := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, xml)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	const oneSocket = `<domain><name>vm</name><uuid>` + id + `</uuid><memory unit="MiB">1024</memory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="4" threads="1"/></cpu></domain>`
	c := base(oneSocket)
	for _, n := range []int{2, 4, 8} {
		s, err := AdjustCPU(c, c.Settings, n)
		if err != nil || s.VCPU != n || s.MaxVCPU != n || s.Sockets != 1 || s.Cores != n || s.Threads != 1 || !c.ValidCPU(s) {
			t.Fatalf("cpu %d: %+v err=%v", n, s, err)
		}
	}
	const multi = `<domain><name>vm</name><uuid>` + id + `</uuid><memory unit="MiB">1024</memory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="2" cores="2" threads="1"/></cpu></domain>`
	c = base(multi)
	s, err := AdjustCPU(c, c.Settings, 8)
	if err != nil || s.Sockets != 2 || s.Cores != 4 || s.Threads != 1 || s.MaxVCPU != 8 {
		t.Fatalf("preserve topology: %+v err=%v", s, err)
	}
	s, err = AdjustCPU(c, c.Settings, 3)
	if err != nil || s.Sockets != 1 || s.Cores != 3 || s.Threads != 1 || s.MaxVCPU != 3 {
		t.Fatalf("fallback topology: %+v err=%v", s, err)
	}
	const threads = `<domain><name>vm</name><uuid>` + id + `</uuid><memory unit="MiB">1024</memory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="2" threads="2"/></cpu></domain>`
	c = base(threads)
	s, err = AdjustCPU(c, c.Settings, 8)
	if err != nil || s.Sockets != 1 || s.Cores != 4 || s.Threads != 2 || s.MaxVCPU != 8 {
		t.Fatalf("threads: %+v err=%v", s, err)
	}
	const noTopology = `<domain><name>vm</name><uuid>` + id + `</uuid><memory unit="MiB">1024</memory><vcpu>4</vcpu></domain>`
	c = base(noTopology)
	s, err = AdjustCPU(c, c.Settings, 8)
	if err != nil || s.Sockets != 0 || s.Cores != 0 || s.Threads != 0 || s.MaxVCPU != 8 || !c.ValidCPU(s) {
		t.Fatalf("no topology: %+v err=%v", s, err)
	}
	for _, n := range []int{0, -1, 65536} {
		if _, err := AdjustCPU(c, c.Settings, n); !errors.Is(err, ErrInvalidCPU) {
			t.Fatalf("cpu %d: %v", n, err)
		}
	}
	pve, _ := parsePVE(VM{ID: "101", Source: Proxmox, State: "stopped"}, `{"name":"vm","digest":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","memory":1024,"cores":4,"scsi0":"local:vm-101-disk-0,size=8G"}`)
	s, err = AdjustCPU(pve, pve.Settings, 8)
	if err != nil || s.Sockets != 1 || s.Cores != 8 || s.Threads != 1 || s.VCPU != 8 || s.MaxVCPU != 8 || !pve.ValidCPU(s) {
		t.Fatalf("pve: %+v err=%v", s, err)
	}
}

func TestAdjustMemory(t *testing.T) {
	c, err := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, domain)
	if err != nil {
		t.Fatal(err)
	}
	s, err := AdjustMemory(c, c.Settings, 2048)
	if err != nil || s.MemoryKiB != 2<<20 || s.MaxMemoryKiB != 2<<20 || !c.ValidMemory(s) {
		t.Fatalf("memory: %+v err=%v", s, err)
	}
	for _, n := range []uint64{0} {
		if _, err := AdjustMemory(c, c.Settings, n); !errors.Is(err, ErrInvalidMemory) {
			t.Fatalf("memory %d: %v", n, err)
		}
	}
}

func TestSaveValidationErrors(t *testing.T) {
	c, err := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, domain)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeRunner{}
	s := c.Settings
	s.VCPU = 0
	if _, err := Save(t.Context(), f, c, s); !errors.Is(err, ErrInvalidCPU) {
		t.Fatalf("cpu: %v", err)
	}
	s = c.Settings
	s.MemoryKiB, s.MaxMemoryKiB = 0, 0
	if _, err := Save(t.Context(), f, c, s); !errors.Is(err, ErrInvalidMemory) {
		t.Fatalf("memory: %v", err)
	}
	s = c.Settings
	s.Name = "-bad"
	if _, err := Save(t.Context(), f, c, s); !errors.Is(err, ErrInvalidName) {
		t.Fatalf("name: %v", err)
	}
	if len(f.commands) != 0 {
		t.Fatalf("invalid save reached remote: %v", f.commands)
	}
}

type validationOnlyRunner struct{}

func (validationOnlyRunner) RunCommand(context.Context, string, int) ([]byte, error) {
	panic("unexpected remote command")
}

func TestSaveNoteValidation(t *testing.T) {
	long := strings.Repeat("汉", MaxNoteRunes+1)
	raw := `<domain><name>vm</name><uuid>` + id + `</uuid><description>` + long + `</description><memory unit="MiB">1024</memory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="4" threads="1"/></cpu></domain>`
	c, err := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, raw)
	if err != nil {
		t.Fatal(err)
	}
	if ValidNote(c.Settings.Description) {
		t.Fatal("overlong description accepted as a list note")
	}
	f := validationOnlyRunner{}
	s, err := AdjustCPU(c, c.Settings, 8)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Save(t.Context(), f, c, s); errors.Is(err, ErrInvalidNotes) || errors.Is(err, ErrNoteTooLong) {
		t.Fatalf("unchanged overlong description rejected: %v", err)
	} else if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("unchanged overlong description did not pass validation: %v", err)
	}
	s = c.Settings
	s.Description = long + "多"
	if _, err := Save(t.Context(), f, c, s); !errors.Is(err, ErrNoteTooLong) {
		t.Fatalf("changed overlong note: %v", err)
	}
	s.Description = strings.Repeat("汉", MaxNoteRunes)
	if _, err := Save(t.Context(), f, c, s); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("30-rune note did not pass validation: %v", err)
	}
}

func TestPatchXMLCPUPreservesCurrentMemory(t *testing.T) {
	raw := `<domain><name>vm</name><uuid>` + id + `</uuid><memory unit="MiB">8192</memory><currentMemory unit="MiB">4096</currentMemory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="4" threads="1"/></cpu></domain>`
	c, err := parseXML(VM{ID: id, State: "shut off", Source: Libvirt}, raw)
	if err != nil {
		t.Fatal(err)
	}
	s, err := AdjustCPU(c, c.Settings, 8)
	if err != nil {
		t.Fatal(err)
	}
	out, err := patchXML(c, s)
	if err != nil || !strings.Contains(out, `<currentMemory unit="MiB">4096</currentMemory>`) || !strings.Contains(out, `<memory unit="MiB">8192</memory>`) {
		t.Fatalf("memory changed: %s err=%v", out, err)
	}
}
