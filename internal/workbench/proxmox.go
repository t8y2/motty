package workbench

import (
	"cmp"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"motty/internal/proxmox"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
)

const proxmoxTitle = "Proxmox VE"

var (
	proxmoxHits     = tree.Feature("proxmox")
	hitProxmox      = tree.ID(proxmoxHits, "open")
	hitProxmoxClose = tree.ID(proxmoxHits, "close")
	proxmoxFields   = [...]gfx.ID{tree.ID(proxmoxHits, "name"), tree.ID(proxmoxHits, "url"), tree.ID(proxmoxHits, "user"), tree.ID(proxmoxHits, "proxy"), tree.ID(proxmoxHits, "token"), tree.ID(proxmoxHits, "fingerprint")}
)

type proxmoxProbeState uint8

const (
	proxmoxProbePending proxmoxProbeState = iota
	proxmoxProbeReady
	proxmoxProbeFailed
	proxmoxProbeNoDisplay
)

const proxmoxProbeConcurrency = 4

type proxmoxRow struct {
	vm       proxmox.VM
	header   string
	protocol string
	manual   bool
	probe    proxmoxProbeState
}

type proxmoxUI struct {
	draft             proxmoxServer
	editing, deleting bool
	editors           [len(proxmoxFields)]text.Editor
	fields            [len(proxmoxFields)]dialogField
	rows              []proxmoxRow
	rowIndex          map[int]int
	list              ui.ListState
	cancel            context.CancelFunc
	probeCancel       context.CancelFunc
	generation        uint64
	message           string
	messageSelection  ui.TextSelectionState
	pendingPin        string
	tested            proxmoxServer
	failed            bool
}

func (p *proxmoxUI) reset() {
	if p.cancel != nil {
		p.cancel()
	}
	if p.probeCancel != nil {
		p.probeCancel()
	}
	*p = proxmoxUI{generation: p.generation + 1}
}

func (p *proxmoxUI) editor(hit gfx.ID) *text.Editor {
	if i := slices.Index(proxmoxFields[:], hit); p.editing && i >= 0 {
		return &p.editors[i]
	}
	return nil
}

func (state *State) proxmoxPassword(server proxmoxServer) (string, bool) {
	c, ok := state.credentialByID(server.Credential)
	if !ok || c.usesKey() || state.secrets.vault == nil {
		return "", false
	}
	value, found, err := state.secrets.vault.Get(credentialSecretName(c.ID))
	if err != nil || !found || value == "" {
		return "", false
	}
	return value, true
}

func (state *State) openProxmox() {
	state.modal = modalProxmox
	if len(state.proxmoxServers) == 0 {
		state.proxmox.edit(proxmoxServer{})
		return
	}
	state.browseProxmox(state.proxmoxServers[0])
}

func (p *proxmoxUI) edit(server proxmoxServer) {
	p.reset()
	p.editing, p.draft = true, server
	for i, value := range []string{server.Name, server.URL, server.User, server.SPICEProxy, server.TokenID, server.Fingerprint} {
		p.editors[i].Insert(value)
	}
}

func (p *proxmoxUI) form() proxmoxServer {
	s := p.draft
	for i, dst := range []*string{&s.Name, &s.URL, &s.User, &s.SPICEProxy, &s.TokenID, &s.Fingerprint} {
		*dst = strings.TrimSpace(p.editors[i].String())
	}
	return s
}

var proxmoxTokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_.-]+$`)

func validProxmoxPort(port string) bool {
	n, err := strconv.ParseUint(port, 10, 16)
	return err == nil && n > 0
}

func (state *State) validateProxmox(s *proxmoxServer) string {
	m := state.messages.Proxmox
	if !strings.Contains(s.URL, "://") {
		s.URL = "https://" + s.URL
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || strings.ContainsAny(s.URL, "?#\\\r\n") || strings.ContainsAny(u.Path, "?#\\%\r\n\x00") || slices.Contains(strings.Split(u.Path, "/"), "..") || strings.HasSuffix(u.Host, ":") || u.Port() != "" && !validProxmoxPort(u.Port()) {
		return m.InvalidURL
	}
	if s.TokenID != "" && !proxmoxTokenPattern.MatchString(s.TokenID) {
		return m.InvalidToken
	}
	if s.Fingerprint != "" {
		fingerprint := strings.ToLower(s.Fingerprint)
		fingerprint = strings.TrimSpace(strings.TrimPrefix(fingerprint, "sha256:"))
		fingerprint = strings.ReplaceAll(fingerprint, ":", "")
		if _, err := hex.DecodeString(fingerprint); err != nil || len(fingerprint) != 64 {
			return m.InvalidFingerprint
		}
		s.Fingerprint = fingerprint
	}
	if s.Name == "" {
		s.Name = u.Host
	}
	if s.SPICEProxy != "" {
		proxy, err := url.Parse("http://" + strings.TrimPrefix(s.SPICEProxy, "http://"))
		if err != nil || proxy.User != nil || proxy.Hostname() == "" || !validProxmoxPort(proxy.Port()) || strings.Trim(proxy.Path, "/") != "" || strings.ContainsAny(s.SPICEProxy, "?#\\\r\n") {
			return m.InvalidProxy
		}
		s.SPICEProxy = proxy.Host
	}
	c, ok := state.credentialByID(s.Credential)
	if !ok || c.usesKey() {
		return m.Missing
	}
	if s.User == "" {
		s.User = c.User
	}
	user, realm, _ := strings.Cut(s.User, "@")
	if user == "" || realm == "" || strings.Contains(realm, "@") || strings.ContainsAny(s.User, " \t\r\n!;=") {
		return m.InvalidUser
	}
	return ""
}

func (state *State) browseProxmox(server proxmoxServer) {
	state.proxmox.reset()
	state.proxmox.draft = server
	state.loadProxmox(server, nil)
}

func (p *proxmoxUI) fail(message string) {
	p.pendingPin = ""
	if p.editing {
		p.tested = p.form()
	}
	p.message, p.failed = message, true
}

func (state *State) loadProxmox(server proxmoxServer, list func(context.Context, proxmoxServer, string) ([]proxmox.VM, error)) {
	state.loadProxmoxWithProber(server, list, nil)
}

func (state *State) loadProxmoxWithProber(server proxmoxServer, list func(context.Context, proxmoxServer, string) ([]proxmox.VM, error), open proxmoxProbeFactory) {
	p, m := &state.proxmox, state.messages.Proxmox
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	if p.probeCancel != nil {
		p.probeCancel()
		p.probeCancel = nil
	}
	// Invalidate callbacks even if validation fails before a new request starts.
	p.generation++
	if problem := state.validateProxmox(&server); problem != "" {
		p.fail(problem)
		return
	}
	password, ok := state.proxmoxPassword(server)
	if !ok {
		p.fail(m.Missing)
		return
	}
	// Resolve the proxy after loading the credential, which may unlock the vault.
	// Both closures capture the route and proxy credentials before workers start.
	if list == nil {
		list = state.proxmoxVMList()
	}
	if open == nil && !p.editing {
		open = state.proxmoxVMProber()
	}
	ctx, cancel := context.WithTimeout(context.Background(), hostTestLimit)
	if p.editing {
		p.tested = p.form()
	}
	p.pendingPin = ""
	p.cancel, p.message, p.failed = cancel, m.Loading, false
	generation, invalidate := p.generation, state.options.Invalidate
	go func() {
		defer cancel()
		vms, err := list(ctx, server, password)

		state.aiPostWithInvalidator(func(state *State) {
			p := &state.proxmox
			if state.modal != modalProxmox || p.generation != generation {
				return
			}
			p.cancel = nil
			if p.editing && p.tested != p.form() {
				p.message = ""
				return
			}
			if err != nil {
				var certErr *proxmoxFingerprintError
				if errors.As(err, &certErr) {
					if server.Fingerprint != "" {
						p.fail(m.ChangedCert + "\n" + certErr.Error())
					} else {
						p.fail(m.VerifyFirst + "\n" + certErr.Error())
						p.pendingPin = certErr.fingerprint
					}
				} else {
					p.fail(m.Failed)
				}
				return
			}
			p.message = fmt.Sprintf(m.Success, len(vms))
			if !p.editing {
				p.populate(vms)
				state.probeProxmoxRows(server, password, open, generation, invalidate)
			}
		}, invalidate)
	}()
}

// probeProxmoxRows keeps network work off the UI thread and bounds both active
// requests and worker goroutines, even for a large cluster.
func (state *State) probeProxmoxRows(server proxmoxServer, password string, open proxmoxProbeFactory, generation uint64, invalidate func()) {
	p := &state.proxmox
	vms := make([]proxmox.VM, 0, len(p.rows))
	for _, row := range p.rows {
		if row.available() {
			vms = append(vms, row.vm)
		}
	}
	if len(vms) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	p.probeCancel = cancel
	go func() {
		defer cancel()
		probe, closeClient, err := open(server, password)
		if err != nil {
			for _, vm := range vms {
				state.postProxmoxProbe(ctx, generation, vm, "", err, invalidate)
			}
			return
		}
		defer closeClient()
		jobs := make(chan proxmox.VM)
		var workers sync.WaitGroup
		for range min(proxmoxProbeConcurrency, len(vms)) {
			workers.Go(func() {
				for vm := range jobs {
					request, done := context.WithTimeout(ctx, hostTestLimit)
					protocol, err := probe(request, vm)
					done()
					state.postProxmoxProbe(ctx, generation, vm, protocol, err, invalidate)
				}
			})
		}
		for _, vm := range vms {
			select {
			case jobs <- vm:
			case <-ctx.Done():
				close(jobs)
				workers.Wait()
				return
			}
		}
		close(jobs)
		workers.Wait()
	}()
}

func (state *State) postProxmoxProbe(ctx context.Context, generation uint64, vm proxmox.VM, protocol string, err error, invalidate func()) {
	if ctx.Err() != nil {
		return
	}
	state.aiPostWithInvalidator(func(state *State) {
		p := &state.proxmox
		if state.modal != modalProxmox || p.editing || p.deleting || p.generation != generation {
			return
		}
		i, ok := p.rowIndex[vm.ID]
		if !ok || p.rows[i].vm.Node != vm.Node {
			return
		}
		r := &p.rows[i]
		switch {
		case errors.Is(err, proxmox.ErrNoDisplay):
			r.probe = proxmoxProbeNoDisplay
		case err != nil || (protocol != "spice" && protocol != "vnc"):
			r.probe = proxmoxProbeFailed
		default:
			r.probe = proxmoxProbeReady
			if !r.manual {
				r.protocol = protocol
			}
		}
	}, invalidate)
}

// Bind consent to the exact request that produced the displayed fingerprint.
func (state *State) trustProxmox(generation uint64) {
	p := &state.proxmox
	if state.modal != modalProxmox || p.generation != generation || p.cancel != nil || p.pendingPin == "" || p.deleting {
		return
	}
	s := p.draft
	editing := p.editing
	if editing {
		s = p.form()
		if s != p.tested {
			return
		}
	} else if !slices.Contains(state.proxmoxServers, s) {
		return
	}
	if s.Fingerprint != "" {
		return
	}
	s.Fingerprint = p.pendingPin
	p.edit(s)
	if editing {
		state.loadProxmox(s, nil)
	} else {
		state.saveProxmox(false)
	}
}

func (p *proxmoxUI) populate(vms []proxmox.VM) {
	slices.SortFunc(vms, func(a, b proxmox.VM) int { return cmp.Or(strings.Compare(a.Node, b.Node), cmp.Compare(a.ID, b.ID)) })
	previous := make(map[int]string)
	for _, row := range p.rows {
		if row.manual && (row.protocol == "spice" || row.protocol == "vnc") {
			previous[row.vm.ID] = row.protocol
		}
	}
	p.rows = nil
	p.rowIndex = make(map[int]int, len(vms))
	for i, vm := range vms {
		if i == 0 || vms[i-1].Node != vm.Node {
			p.rows = append(p.rows, proxmoxRow{header: vm.Node})
		}
		protocol := previous[vm.ID]
		p.rowIndex[vm.ID] = len(p.rows)
		p.rows = append(p.rows, proxmoxRow{vm: vm, protocol: protocol, manual: protocol != ""})
	}
}

func (state *State) saveProxmox(remove bool) {
	p := &state.proxmox
	s := p.draft
	if !remove {
		s = p.form()
		if problem := state.validateProxmox(&s); problem != "" {
			p.fail(problem)
			return
		}
	}
	old := state.proxmoxServers
	next := slices.Clone(old)
	i := slices.IndexFunc(next, func(entry proxmoxServer) bool { return entry.ID == s.ID })
	switch {
	case s.ID == "" && !remove:
		s.ID = freshCatalogID(make(map[string]struct{}))
		next = append(next, s)
	case i < 0:
		p.fail(state.messages.Proxmox.SaveFailed)
		return
	case remove:
		next = slices.Delete(next, i, i+1)
	default:
		next[i] = s
	}
	state.proxmoxServers = next
	if !state.saveResult() {
		state.proxmoxServers = old
		p.fail(state.messages.Proxmox.SaveFailed)
		return
	}
	if remove {
		state.openProxmox()
	} else {
		state.browseProxmox(s)
	}
}

func (row proxmoxRow) available() bool {
	return row.vm.ID > 0 && row.vm.Status == "running" && !row.vm.Template
}

func (row proxmoxRow) canSelect() bool {
	return row.available() && row.probe != proxmoxProbeNoDisplay
}

func (row proxmoxRow) canConnect() bool {
	return row.canSelect() && row.probe != proxmoxProbePending && (row.protocol == "spice" || row.protocol == "vnc")
}

func (state *State) startProxmox(row proxmoxRow) {
	p := &state.proxmox
	if p.cancel != nil || p.failed || p.editing || p.deleting || state.modal != modalProxmox {
		return
	}
	// A queued click must not use a row invalidated by a later probe or refresh.
	i, ok := p.rowIndex[row.vm.ID]
	if !ok || p.rows[i].vm.Node != row.vm.Node || !p.rows[i].canConnect() {
		return
	}
	row = p.rows[i]
	server := p.draft
	if !slices.Contains(state.proxmoxServers, server) {
		p.fail(state.messages.Proxmox.SaveFailed)
		return
	}
	var protocol hostProtocol
	switch row.protocol {
	case "spice":
		protocol = protocolSPICE
	case "vnc":
		protocol = protocolVNC
	default:
		return
	}
	state.closeModal()
	state.connectProxmoxVM(server, row.vm, protocol)
}
