package kvm

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const id = "11111111-2222-3333-4444-555555555555"
const table = " -   test VM   shut off   " + id + "\n"

type fakeRunner struct {
	output   []string
	commands []string
	input    string
	err      error
}

func (f *fakeRunner) RunCommand(ctx context.Context, command string, limit int) ([]byte, error) {
	if limit != maxOutput || len(f.output) == 0 {
		panic(command)
	}
	f.commands = append(f.commands, command)
	s := f.output[0]
	f.output = f.output[1:]
	if len(f.output) == 0 {
		return []byte(s), f.err
	}
	return []byte(s), nil
}
func (f *fakeRunner) RunCommandInput(ctx context.Context, command string, data []byte, limit int) ([]byte, error) {
	f.input = string(data)
	return f.RunCommand(ctx, command, limit)
}

func TestList(t *testing.T) {
	for _, tc := range []struct {
		out       []string
		want      VM
		err, fail error
	}{
		{[]string{"virsh", table}, VM{ID: id, Name: "test VM", State: "shut off", Source: Libvirt}, nil, nil},
		{[]string{"virsh\nqm", "", "VMID NAME STATUS MEM(MB) BOOTDISK(GB) PID\n100 test running 128 0 123"}, VM{ID: "100", Name: "test", State: "running", Source: Proxmox}, nil, nil},
		{[]string{"virsh", ""}, VM{}, nil, nil},
		{[]string{"qm", "VMID NAME STATUS"}, VM{}, nil, nil},
		{[]string{""}, VM{}, ErrUnsupported, nil},
		{[]string{"virsh", "permission denied"}, VM{}, ErrPermission, errors.New("exit 1")},
		{[]string{"virsh", "malformed"}, VM{}, ErrMalformed, nil},
		{[]string{"qm", "garbage"}, VM{}, ErrMalformed, nil},
		{[]string{"virsh", strings.Repeat(" ", maxOutput+1)}, VM{}, ErrMalformed, nil},
	} {
		rows, err := List(t.Context(), &fakeRunner{output: tc.out, err: tc.fail})
		if !errors.Is(err, tc.err) || tc.want.ID == "" && len(rows) != 0 || tc.want.ID != "" && (len(rows) != 1 || rows[0] != tc.want) {
			t.Fatalf("rows=%v err=%v", rows, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := List(ctx, &fakeRunner{}); err != context.Canceled {
		t.Fatal(err)
	}
}

type exitError int

func (e exitError) ExitStatus() int { return int(e) }
func (e exitError) Error() string   { return "remote error" }

type legacyRunner struct{ fakeRunner }

func (f *legacyRunner) RunCommand(ctx context.Context, cmd string, n int) ([]byte, error) {
	if strings.Contains(cmd, "--table") {
		return []byte("error: options are mutually exclusive"), exitError(1)
	}
	return f.fakeRunner.RunCommand(ctx, cmd, n)
}
func TestLegacyList(t *testing.T) {
	r := &legacyRunner{fakeRunner{output: []string{"virsh", table}}}
	rows, err := List(t.Context(), r)
	if err != nil || len(rows) != 1 || rows[0].Name != "test VM" || !strings.Contains(r.commands[1], "domstate") {
		t.Fatalf("%+v %v", rows, err)
	}
}
func TestSanitizedDiagnostics(t *testing.T) {
	f := &fakeRunner{output: []string{"virsh", "error: Permission denied /private/path sensitive-data"}, err: exitError(1)}
	_, err := List(t.Context(), f)
	if !errors.Is(err, ErrPermission) || err.Error() != "virsh list (exit=1): permission denied" {
		t.Fatal(err)
	}
}
