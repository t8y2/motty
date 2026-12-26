package workbench

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/kvm"
)

type kvmSaveConn struct {
	*fakeConn
	domain string
	writes int
}

func (c *kvmSaveConn) RunCommandInput(_ context.Context, cmd string, data []byte, _ int) ([]byte, error) {
	if !strings.Contains(cmd, "virsh define --validate") {
		return nil, kvm.ErrUnsupported
	}
	c.domain = string(data)
	c.writes++
	return nil, nil
}

func TestKVMListSavePreservesMemoryAndConflicts(t *testing.T) {
	withRemoteWindowApplication(t, func(application *app.Application, host *remoteWindowHost) {
		state, _, fake, _ := liveSession(t)
		useTestApplication(state, application)
		s, _ := state.sessionByIDPointer(state.activeSessionID)
		conn := &kvmSaveConn{fakeConn: fake, domain: kvmResourceDomain}
		s.conn = conn
		fake.runCommand = func(_ context.Context, cmd string, _ int) ([]byte, error) {
			switch {
			case strings.Contains(cmd, "command -v"):
				return []byte("virsh"), nil
			case strings.Contains(cmd, "list --all"):
				return []byte(" - guest shut off 11111111-2222-3333-4444-555555555555"), nil
			case strings.Contains(cmd, "dumpxml"):
				return []byte(conn.domain), nil
			}
			return nil, kvm.ErrUnsupported
		}
		state.openKVMWindow(s)
		w := state.kvmWindows[0]
		host.until(t, func() bool { return !w.busy })
		if w.err != nil {
			t.Fatal(w.err)
		}
		w.list.Select(0)
		r := w.listResources(w.rows[0])
		r.cpu.SetText("8")
		w.saveListResources(w.rows[0], r.cpu.Text(), r.memory.Text(), r.note.Text())
		host.until(t, func() bool { return !w.busy })
		if w.err != nil || conn.writes != 1 || w.rows[0].VCPU != 8 {
			t.Fatalf("save: writes=%d rows=%+v err=%v", conn.writes, w.rows, w.err)
		}
		if !strings.Contains(conn.domain, `currentMemory unit="MiB">4096`) || !strings.Contains(conn.domain, `memory unit="MiB">8192`) {
			t.Fatalf("CPU save changed memory: %s", conn.domain)
		}
		// A change made outside Motty after the row was loaded must not be
		// silently overwritten by the next edit.
		conn.domain = strings.Replace(conn.domain, `<name>guest</name>`, `<name>guest</name><!-- external -->`, 1)
		r = w.listResources(w.rows[0])
		r.memory.SetText("2048")
		w.saveListResources(w.rows[0], r.cpu.Text(), r.memory.Text(), r.note.Text())
		host.until(t, func() bool { return !w.busy })
		if !errors.Is(w.err, kvm.ErrChanged) || conn.writes != 1 {
			t.Fatalf("external change: writes=%d err=%v", conn.writes, w.err)
		}
		if r.memory.Text() != "2048" {
			t.Fatalf("failed save cleared user input: %q", r.memory.Text())
		}
	})
}
