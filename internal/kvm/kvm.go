// Package kvm manages libvirt and Proxmox guests over an existing SSH session.
package kvm

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

type Runner interface {
	RunCommand(context.Context, string, int) ([]byte, error)
}

type InputRunner interface {
	RunCommandInput(context.Context, string, []byte, int) ([]byte, error)
}

type VM struct {
	ID, Name, State, Source string
	VCPU                    int
	MaxMemoryKiB            uint64
}

const (
	Libvirt   = "libvirt"
	Proxmox   = "Proxmox"
	maxOutput = 1 << 20
	virsh     = "LC_ALL=C virsh -q "
	probe     = "if command -v virsh >/dev/null 2>&1; then echo virsh; fi; if command -v qm >/dev/null 2>&1; then echo qm; fi"
)

// Avoid one SSH round trip per guest on legacy hosts. Each invocation
// receives just one quoted UUID produced by the local virsh binary.
const legacyList = `(
export LC_ALL=C
ids=$(virsh -q list --all --uuid) || exit 1
for id in $ids; do
    case "$id" in -*|*[!0-9a-fA-F-]*) exit 1;; esac
    name=$(virsh -q domname "$id") || exit 1
    state=$(virsh -q domstate "$id") || exit 1
    printf ' -   %s   %s   %s\n' "$name" "$state" "$id"
done
)`

var (
	ErrUnsupported    = errors.New("kvm: no supported manager")
	ErrPermission     = errors.New("kvm: permission denied")
	ErrMalformed      = errors.New("kvm: invalid response")
	ErrChanged        = errors.New("kvm: guest changed")
	ErrInvalid        = errors.New("kvm: invalid configuration")
	ErrInvalidName    = errors.New("kvm: invalid name")
	ErrInvalidCPU     = errors.New("kvm: invalid CPU configuration")
	ErrCPURequired    = fmt.Errorf("%w: missing CPU", ErrInvalidCPU)
	ErrCPUInteger     = fmt.Errorf("%w: non-integer CPU", ErrInvalidCPU)
	ErrCPURange       = fmt.Errorf("%w: CPU out of range", ErrInvalidCPU)
	ErrCPUTopology    = fmt.Errorf("%w: unsupported CPU topology", ErrInvalidCPU)
	ErrInvalidMemory  = errors.New("kvm: invalid memory configuration")
	ErrMemoryRequired = fmt.Errorf("%w: missing memory", ErrInvalidMemory)
	ErrMemoryNumber   = fmt.Errorf("%w: non-numeric memory", ErrInvalidMemory)
	ErrMemoryRange    = fmt.Errorf("%w: memory out of range", ErrInvalidMemory)
	ErrInvalidNotes   = errors.New("kvm: invalid description")
	ErrNoteTooLong    = fmt.Errorf("%w: note exceeds %d characters", ErrInvalidNotes, MaxNoteRunes)
	ErrInvalidModel   = errors.New("kvm: invalid CPU model")
	ErrVerify         = errors.New("kvm: could not verify changes")
	ErrPartial        = errors.New("kvm: renamed but definition not verified")
	ErrUnavailable    = errors.New("kvm: operation unavailable")
	uuid              = regexp.MustCompile("(?i)^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$")
	vmid              = regexp.MustCompile("^[1-9][0-9]{2,8}$")
)

func run(ctx context.Context, r Runner, op, cmd string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	out, err := r.RunCommand(ctx, cmd+" 2>&1", maxOutput)
	return checked(ctx, op, out, err)
}

func checked(ctx context.Context, op string, out []byte, err error) (string, error) {
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return "", commandError(op, out, err)
	}
	if len(out) > maxOutput {
		return "", ErrMalformed
	}
	return string(out), nil
}

// List prefers libvirt and tries qm when libvirt has no guests or cannot
// connect. A failed command must never be interpreted as an empty inventory.
func List(ctx context.Context, r Runner) ([]VM, error) {
	out, err := run(ctx, r, "detect virsh/qm", probe)
	if err != nil {
		return nil, err
	}
	var found, empty bool
	var failure error
	for _, manager := range strings.Fields(out) {
		var cmd, source string
		switch manager {
		case "virsh":
			cmd, source = virsh+"list --all --table --uuid", Libvirt
		case "qm":
			cmd, source = "LC_ALL=C qm list", Proxmox
		default:
			continue
		}
		found = true
		raw, e := run(ctx, r, manager+" list", cmd)
		// Older virsh versions reject --table with --uuid. Retry only
		// the read, and keep the UUID as the stable key in either case.
		var failed *CommandError
		first, _, _ := strings.Cut(raw, "\n")
		retry := errors.As(e, &failed) && failed.Exit > 0 && !errors.Is(e, ErrPermission)
		if source == Libvirt && (retry || uuid.MatchString(strings.TrimSpace(first))) {
			raw, e = run(ctx, r, "virsh list (compatibility)", legacyList)
		}
		if e == nil {
			var rows []VM
			rows, e = parseList(raw, source)
			if e == nil {
				if len(rows) > 0 {
					return rows, nil
				}
				empty = true
				continue
			}
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if failure == nil || errors.Is(e, ErrPermission) {
			failure = e
		}
	}
	if !found {
		return nil, ErrUnsupported
	}
	if empty && failure == nil {
		return nil, nil
	}
	return nil, failure
}

func parseList(raw, source string) ([]VM, error) {
	var rows []VM
	header := false
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if len(f) < 3 {
			return nil, ErrMalformed
		}
		vm := VM{Source: source}
		if source == Proxmox {
			if f[0] == "VMID" && f[1] == "NAME" && f[2] == "STATUS" {
				header = true
				continue
			}
			if !vmid.MatchString(f[0]) {
				return nil, ErrMalformed
			}
			vm.ID, vm.Name, vm.State = f[0], f[1], f[2]
		} else {
			if len(f) < 4 || !uuid.MatchString(f[len(f)-1]) {
				return nil, ErrMalformed
			}
			vm.ID = f[len(f)-1]
			end := len(f) - 2
			if end > 2 && (f[end-1] == "shut" && f[end] == "off" || f[end-1] == "in" && f[end] == "shutdown" || f[end-1] == "no" && f[end] == "state") {
				end--
			}
			vm.State = strings.Join(f[end:len(f)-1], " ")
			rest := strings.TrimPrefix(strings.TrimSpace(line), f[0])
			rest = strings.TrimSpace(strings.TrimSuffix(rest, vm.ID))
			vm.Name = strings.TrimSpace(strings.TrimSuffix(rest, vm.State))
			if vm.Name == "" {
				return nil, ErrMalformed
			}
		}
		rows = append(rows, vm)
	}
	if source == Proxmox && !header && len(rows) == 0 {
		return nil, ErrMalformed
	}
	return rows, nil
}

type Action string

const (
	Start     Action = "start"
	Shutdown  Action = "shutdown"
	Reboot    Action = "reboot"
	Pause     Action = "suspend"
	Resume    Action = "resume"
	ForceStop Action = "destroy"
)

func (a Action) Available(state string) bool {
	switch a {
	case Start:
		return state == "shut off" || state == "stopped"
	case Shutdown, Reboot, Pause:
		return state == "running"
	case Resume:
		return state == "paused" || state == "suspended"
	case ForceStop:
		return state == "running" || state == "paused" || state == "in shutdown" || state == "blocked"
	}
	return false
}

const powerPollInterval = 500 * time.Millisecond

func Power(ctx context.Context, r Runner, c Config, a Action) error {
	if !a.Available(c.State) {
		return ErrUnavailable
	}
	if _, err := unchanged(ctx, r, c); err != nil {
		return err
	}
	if a == Reboot {
		return restart(ctx, r, c)
	}
	cmd := virsh + string(a) + " " + c.ID
	if c.Source == Proxmox {
		verb := string(a)
		if a == ForceStop {
			verb = "stop"
		}
		cmd = "qm " + verb + " " + c.ID
	}
	_, err := run(ctx, r, c.Source+" "+string(a), cmd)
	return err
}

// restart performs a complete graceful stop followed by a start so persistent
// CPU/memory changes are reloaded. A guest-level reboot or qm reboot would not
// recreate the guest process or re-read its persistent definition.
func restart(ctx context.Context, r Runner, c Config) error {
	if c.Source == Proxmox {
		if _, err := run(ctx, r, "Proxmox reboot shutdown", "qm shutdown "+c.ID); err != nil {
			return err
		}
		if err := waitStopped(ctx, r, "Proxmox reboot status", "LC_ALL=C qm status "+c.ID, func(raw string) bool {
			for _, line := range strings.Split(raw, "\n") {
				key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
				if ok && strings.TrimSpace(key) == "status" && strings.TrimSpace(value) == "stopped" {
					return true
				}
			}
			return false
		}); err != nil {
			return err
		}
		_, err := run(ctx, r, "Proxmox reboot start", "qm start "+c.ID)
		return err
	}
	if _, err := run(ctx, r, "libvirt reboot shutdown", virsh+"shutdown "+c.ID); err != nil {
		return err
	}
	if err := waitStopped(ctx, r, "libvirt reboot status", virsh+"domstate "+c.ID, func(raw string) bool {
		return strings.TrimSpace(raw) == "shut off"
	}); err != nil {
		return err
	}
	_, err := run(ctx, r, "libvirt reboot start", virsh+"start "+c.ID)
	return err
}

func waitStopped(ctx context.Context, r Runner, op, cmd string, stopped func(string) bool) error {
	for {
		raw, err := run(ctx, r, op, cmd)
		if err != nil {
			return err
		}
		if stopped(raw) {
			return nil
		}
		timer := time.NewTimer(powerPollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("%s: %w", op, ctx.Err())
		case <-timer.C:
		}
	}
}
