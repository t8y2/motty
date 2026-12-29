package proxmox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// ErrNoDisplay indicates that a VM has no graphical display configured.
var ErrNoDisplay = errors.New("proxmox: VM has no graphical display")

type VM struct {
	ID                 int
	Name, Node, Status string
	Template           bool
}

// Console describes one session. Call Client.Console again on reconnect to
// rediscover the node and obtain a new password. Enable TLS only for spice.
type Console struct {
	Protocol, Address, Password string
	Dial                        func(context.Context, string, string) (net.Conn, error)
	Verify                      func(string, []byte) error
}

func (c *Client) List(ctx context.Context) ([]VM, error) {
	ctx, done := c.operation(ctx)
	defer done()
	var rows []struct {
		VMID                     json.Number
		Name, Node, Status, Type string
		Template                 json.RawMessage
	}
	if err := c.api(ctx, "/cluster/resources", nil, &rows); err != nil {
		return nil, err
	}
	vms := make([]VM, 0, len(rows))
	for _, r := range rows {
		if r.Type != "qemu" {
			continue
		}
		id, err := strconv.Atoi(string(r.VMID))
		if err != nil || id <= 0 || r.Node == "" || r.Node == "." || r.Node == ".." || strings.ContainsAny(r.Node, "/\\%?#\r\n") {
			return nil, errors.New("proxmox: invalid VM resource")
		}
		template := strings.Trim(string(r.Template), `"`)
		vms = append(vms, VM{id, r.Name, r.Node, r.Status, template == "1" || template == "true"})
	}
	sort.Slice(vms, func(i, j int) bool { return vms[i].ID < vms[j].ID })
	return vms, nil
}

// PreferredProtocol reports the console protocol for a VM from a recent List.
// It uses the VM's node directly. A SPICE status takes precedence; otherwise
// the display config is checked for ErrNoDisplay. If the status field is absent,
// older PVE display types are used to infer SPICE support.
func (c *Client) PreferredProtocol(ctx context.Context, vm VM) (string, error) {
	if vm.ID <= 0 || vm.Node == "" || vm.Node == "." || vm.Node == ".." ||
		strings.ContainsAny(vm.Node, "/\\%?#") || strings.ContainsFunc(vm.Node, unicode.IsControl) {
		return "", errors.New("proxmox: invalid VM resource")
	}
	ctx, done := c.operation(ctx)
	defer done()
	route := fmt.Sprintf("/nodes/%s/qemu/%d/", vm.Node, vm.ID)
	var status struct{ Spice json.RawMessage }
	if err := c.api(ctx, route+"status/current", nil, &status); err != nil {
		return "", err
	}
	var legacy bool
	switch string(status.Spice) {
	case "1", "true", `"1"`, `"true"`:
		return "spice", nil
	case "0", "false", `"0"`, `"false"`:
	case "":
		legacy = true
	default:
		return "", errors.New("proxmox: invalid SPICE status")
	}
	var cfg struct{ VGA string }
	if err := c.api(ctx, route+"config", nil, &cfg); err != nil {
		return "", err
	}
	display := displayType(cfg.VGA)
	if noDisplay(display) {
		return "", ErrNoDisplay
	}
	if legacy && (strings.HasPrefix(display, "qxl") || display == "virtio-gl") {
		return "spice", nil
	}
	return "vnc", nil
}

// displayType accepts both PVE's positional and named VGA property formats.
func displayType(vga string) string {
	var positional string
	for _, part := range strings.Split(vga, ",") {
		part = strings.TrimSpace(part)
		key, value, named := strings.Cut(part, "=")
		if named && strings.TrimSpace(key) == "type" {
			return strings.TrimSpace(value)
		}
		if !named && positional == "" {
			positional = part
		}
	}
	return positional
}

func noDisplay(display string) bool {
	return display == "none" || strings.HasPrefix(display, "serial")
}

// Console obtains credentials for the explicitly selected vnc or spice mode.
func (c *Client) Console(ctx context.Context, id int, mode string) (*Console, error) {
	if id <= 0 || (mode != "vnc" && mode != "spice") {
		return nil, errors.New("proxmox: invalid VM ID or console mode")
	}
	ctx, done := c.operation(ctx)
	defer done()
	vms, err := c.List(ctx)
	if err != nil {
		return nil, err
	}
	for _, vm := range vms {
		if vm.ID != id {
			continue
		}
		if vm.Template || vm.Status != "running" {
			return nil, fmt.Errorf("proxmox: VM %d is a template or is not running", id)
		}
		route := fmt.Sprintf("/nodes/%s/qemu/%d/", vm.Node, id)
		var cfg struct {
			VGA      string
			Template json.RawMessage
		}
		if err = c.api(ctx, route+"config", nil, &cfg); err != nil {
			return nil, err
		}
		if t := strings.Trim(string(cfg.Template), `"`); t == "1" || t == "true" {
			return nil, errors.New("proxmox: template has no console")
		}
		if noDisplay(displayType(cfg.VGA)) {
			return nil, ErrNoDisplay
		}
		if mode == "spice" {
			return c.spice(ctx, route)
		}
		return c.vnc(ctx, route)
	}
	return nil, fmt.Errorf("proxmox: VM %d not found", id)
}

func (c *Client) vnc(ctx context.Context, route string) (*Console, error) {
	var data struct {
		Port             json.Number
		Ticket, Password string
	}
	if err := c.api(ctx, route+"vncproxy", url.Values{"websocket": {"1"}}, &data); err != nil {
		return nil, err
	}
	if !validPort(data.Port.String()) || data.Ticket == "" {
		return nil, errors.New("proxmox: invalid VNC proxy response")
	}
	u := *c.base
	u.Scheme = "wss"
	u.Path = strings.TrimSuffix(u.Path, "/") + route + "vncwebsocket"
	u.RawQuery = url.Values{"port": {data.Port.String()}, "vncticket": {data.Ticket}}.Encode()
	if data.Password == "" {
		data.Password = data.Ticket
	}
	return &Console{Protocol: "vnc", Address: u.Host, Password: data.Password, Dial: func(ctx context.Context, _, _ string) (net.Conn, error) { return c.websocket(ctx, u.String()) }}, nil
}
