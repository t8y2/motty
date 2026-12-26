package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/kvm"
)

const (
	kvmSecondID = "22222222-3333-4444-5555-666666666666"
	kvmFirstID  = "11111111-2222-3333-4444-555555555555"
)

func TestKVMListPowerRefreshPreservesOtherDraft(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		useTestApplication(state, application)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		s.conn = fake
		xmlA := `<domain><name>guest-a</name><uuid>` + kvmFirstID + `</uuid><memory unit="MiB">4096</memory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="4" threads="1"/></cpu></domain>`
		xmlB := `<domain><name>guest-b</name><uuid>` + kvmSecondID + `</uuid><memory unit="MiB">4096</memory><vcpu>2</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="2" threads="1"/></cpu></domain>`
		list := " - guest-a shut off " + kvmFirstID + "\n - guest-b running " + kvmSecondID
		fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
			switch {
			case strings.Contains(cmd, "command -v"):
				return []byte("virsh"), nil
			case strings.Contains(cmd, "list --all"):
				return []byte(list), nil
			case strings.Contains(cmd, "dumpxml"):
				if strings.Contains(cmd, kvmFirstID) {
					return []byte(xmlA), nil
				}
				return []byte(xmlB), nil
			case strings.Contains(cmd, "shutdown "+kvmSecondID):
				return nil, nil
			}
			return nil, kvm.ErrUnsupported
		}
		state.openKVMWindow(s)
		w := state.kvmWindows[0]
		host.until(t, func() bool { return !w.busy })
		if w.err != nil {
			t.Fatal(w.err)
		}
		var a, b kvm.VM
		for _, vm := range w.rows {
			switch vm.ID {
			case kvmFirstID:
				a = vm
			case kvmSecondID:
				b = vm
			}
		}
		draft := w.listResources(a)
		draft.cpu.SetText("8")
		w.powerVM(b, kvm.Shutdown)
		host.until(t, func() bool { return !w.busy })
		if w.err != nil {
			t.Fatal(w.err)
		}
		if got := w.listResources(a); got != draft || got.cpu.Text() != "8" || !got.dirty() {
			t.Fatalf("power refresh lost draft: got=%p want=%p cpu=%q dirty=%t", got, draft, got.cpu.Text(), got.dirty())
		}
	})
}

func TestKVMListSaveWritesMissingBaseline(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		useTestApplication(state, application)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		xmlA := `<domain><name>guest-a</name><uuid>` + kvmFirstID + `</uuid><memory unit="MiB">4096</memory><vcpu>4</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="4" threads="1"/></cpu></domain>`
		xmlB := `<domain><name>guest-b</name><uuid>` + kvmSecondID + `</uuid><memory unit="MiB">4096</memory><vcpu>2</vcpu><cpu mode="host-passthrough"><topology sockets="1" cores="2" threads="1"/></cpu></domain>`
		conn := &kvmSaveConn{fakeConn: fake, domain: xmlB}
		s.conn = conn
		list := " - guest-a shut off " + kvmFirstID + "\n - guest-b shut off " + kvmSecondID
		badCalls := 0
		fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
			switch {
			case strings.Contains(cmd, "command -v"):
				return []byte("virsh"), nil
			case strings.Contains(cmd, "list --all"):
				return []byte(list), nil
			case strings.Contains(cmd, "dumpxml"):
				if strings.Contains(cmd, kvmSecondID) {
					badCalls++
					if badCalls == 1 {
						return []byte("transient error"), errors.New("exit 1")
					}
					return []byte(conn.domain), nil
				}
				return []byte(xmlA), nil
			}
			return nil, kvm.ErrUnsupported
		}
		state.openKVMWindow(s)
		w := state.kvmWindows[0]
		host.until(t, func() bool { return !w.busy })
		if w.err != nil {
			t.Fatal(w.err)
		}
		var a, b kvm.VM
		for _, vm := range w.rows {
			switch vm.ID {
			case kvmFirstID:
				a = vm
			case kvmSecondID:
				b = vm
			}
		}
		if _, ok := w.info[kvmRowKey(b)]; ok {
			t.Fatal("test setup expected guest-b Inspect to fail")
		}
		otherDraft := w.listResources(a)
		otherDraft.cpu.SetText("2")
		r := w.listResources(b)
		r.cpu.SetText("8")
		r.note.SetText("clone note")
		w.saveListResources(b, r.cpu.Text(), r.memory.Text(), r.note.Text())
		host.until(t, func() bool { return !w.busy })
		if w.err != nil || conn.writes != 1 {
			t.Fatalf("save: writes=%d err=%v", conn.writes, w.err)
		}
		info, ok := w.info[kvmRowKey(b)]
		if !ok || info.baseline.Settings.VCPU != 8 || info.baseline.Settings.Description != "clone note" {
			t.Fatalf("saved baseline not written back: ok=%t info=%+v", ok, info)
		}
		after := w.listResources(b)
		if after.originalCPU != "8" || after.originalNote != "clone note" || after.dirty() || w.vmNote(b) != "clone note" {
			t.Fatalf("saved row not refreshed: cpu=%q note=%q dirty=%t display=%q", after.originalCPU, after.originalNote, after.dirty(), w.vmNote(b))
		}
		if got := w.listResources(a); got != otherDraft || !got.dirty() || got.cpu.Text() != "2" {
			t.Fatalf("save lost another draft: got=%p want=%p cpu=%q dirty=%t", got, otherDraft, got.cpu.Text(), got.dirty())
		}
	})
}
