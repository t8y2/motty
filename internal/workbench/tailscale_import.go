package workbench

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/sshconn"
	"motty/internal/tailscale"
)

// Tailscale integration: discovering the other devices of the tailnet this
// computer is signed in to, either to import several as SSH hosts or to fill
// one device directly into the host editor. Discovery runs off the window
// thread and posts its result back through aiPost.

var (
	tailscaleHits          = tree.Feature("tailscale")
	hitImportTailscale     = tree.ID(tailscaleHits, "import")
	hitDialogTailscalePick = tree.ID(tailscaleHits, "pick-host")
	hitTailscaleQuery      = tree.ID(tailscaleHits, "query")
	hitTailscaleRefresh    = tree.ID(tailscaleHits, "refresh")
	hitTailscaleSelectAll  = tree.ID(tailscaleHits, "select-all")
	hitTailscaleImport     = tree.ID(tailscaleHits, "confirm")
	hitTailscaleCancel     = tree.ID(tailscaleHits, "cancel")
	hitTailscaleClose      = tree.ID(tailscaleHits, "close")
	hitTailscaleDismiss    = tree.ID(tailscaleHits, "dismiss")
	hitTailscalePeerList   = tree.Sub(tailscaleHits, tree.Name("peer"))
)

var tailscaleAddrChoices = [2]bool{false, true}

const tailscaleHostGroup = "Tailscale"

type tailscaleUI struct {
	// forHost is true when opened from the host editor to pick one device;
	// false when opened from Import to add one or more hosts.
	forHost        bool
	useMagicDNS    bool
	scanning       bool
	scanCancel     context.CancelFunc
	scanGeneration uint64
	errText        string
	isError        bool
	peers          []tailscale.Peer
	hasMagicDNS    bool
	selected       map[int]bool
	query          text.Editor
	queryField     ui.Field
	queryBound     bool
	list           ui.ListState
	listInit       bool
	filtered       []int
	filteredQuery  string
	filteredGen    uint64
	filteredReady  bool
}

func (state *State) openTailscaleImport() {
	if browserPlatform() {
		return
	}
	state.openTailscaleDialog(false)
}

func (state *State) openTailscalePicker() {
	if browserPlatform() {
		return
	}
	state.openTailscaleDialog(true)
}

func (state *State) openTailscaleDialog(forHost bool) {
	state.cancelTailscaleScan()
	gen := state.tailscale.scanGeneration
	useMagicDNS := state.tailscale.useMagicDNS
	state.tailscale = tailscaleUI{
		forHost:        forHost,
		useMagicDNS:    useMagicDNS,
		scanGeneration: gen,
	}
	state.modal = modalTailscale
	state.scanTailscalePeers()
}

func (state *State) cancelTailscaleScan() {
	ts := &state.tailscale
	ts.scanGeneration++
	if ts.scanCancel != nil {
		ts.scanCancel()
	}
	ts.scanCancel = nil
	ts.scanning = false
}

func (state *State) scanTailscalePeers() {
	ts := &state.tailscale
	if ts.scanning {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	ts.scanCancel = cancel
	ts.scanning = true
	ts.scanGeneration++
	generation := ts.scanGeneration
	ts.errText = ""
	ts.isError = false
	discover := state.options.TailscalePeers
	go func() {
		peers, err := discover(ctx)
		state.aiPost(func(state *State) {
			ts := &state.tailscale
			if generation != ts.scanGeneration || state.modal != modalTailscale {
				return
			}
			ts.scanning = false
			ts.scanCancel = nil
			ts.filteredReady = false
			if err != nil {
				ts.peers = nil
				ts.hasMagicDNS = false
				ts.selected = nil
				ts.errText = state.tailscaleError(err)
				ts.isError = true
				return
			}
			if len(peers) == 0 {
				ts.peers = nil
				ts.hasMagicDNS = false
				ts.selected = nil
				ts.errText = state.messages.Tools.TailscaleNoPeers
				ts.isError = false
				return
			}
			ts.peers = peers
			ts.hasMagicDNS = false
			for _, peer := range peers {
				if peer.MagicDNS() != "" {
					ts.hasMagicDNS = true
					break
				}
			}
			if !ts.hasMagicDNS {
				ts.useMagicDNS = false
			}
			if !ts.forHost {
				ts.selected = make(map[int]bool, len(peers))
				for index, peer := range peers {
					if !state.tailscalePeerExists(peer) {
						ts.selected[index] = true
					}
				}
			}
		})
	}()
}

func (state *State) tailscaleError(err error) string {
	m := state.messages.Tools
	switch {
	case errors.Is(err, tailscale.ErrNotFound):
		return m.TailscaleNotFound
	case errors.Is(err, tailscale.ErrNotConnected):
		return m.TailscaleNotConnected
	default:
		return m.TailscaleDiscoveryFailed
	}
}

func (state *State) tailscaleEditor(hit gfx.ID) *text.Editor {
	if state.modal == modalTailscale && hit == hitTailscaleQuery {
		state.tailscale.query.Restrict(sftpFilterRune, 256)
		return &state.tailscale.query
	}
	return nil
}

func (state *State) tailscaleScroll(event gfx.ScrollEvent) gfx.EventResult {
	if state.modal != modalTailscale {
		return gfx.EventResult{}
	}
	result := state.windowPage().Wheel(event)
	result.Handled = true
	return result
}

func (state *State) tailscaleKey(event gfx.KeyEvent) gfx.EventResult {
	if state.modal != modalTailscale || event.Release {
		return gfx.EventResult{}
	}
	ts := &state.tailscale
	if event.Key == gfx.KeyEscape {
		if _, composing := ts.query.Composition(); composing && event.Target == hitTailscaleQuery {
			return gfx.EventResult{Handled: true}
		}
		if event.Target == hitTailscaleQuery && ts.query.RuneCount() > 0 {
			ts.query = *text.NewEditor("")
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitTailscaleQuery}
		}
		forHost := ts.forHost
		state.closeModal()
		if forHost {
			return gfx.EventResult{Handled: true, Repaint: true, Focus: hitDialogTailscalePick, FocusVisible: true}
		}
		return gfx.EventResult{Handled: true, Repaint: true}
	}
	return gfx.EventResult{}
}

func (state *State) clickTailscale(id gfx.ID) {
	if state.modal != modalTailscale {
		return
	}
	ts := &state.tailscale
	switch {
	case id == hitTailscaleCancel || id == hitTailscaleClose || id == hitTailscaleDismiss:
		state.closeModal()
	case id == hitTailscaleRefresh:
		state.scanTailscalePeers()
	case id == hitTailscaleSelectAll && !ts.forHost:
		state.toggleTailscaleSelectAll()
	case id == hitTailscaleImport && !ts.forHost:
		state.importSelectedTailscalePeers()
	case id.Scope() == hitTailscalePeerList:
		index := item(id)
		if index < 0 || index >= len(ts.peers) {
			return
		}
		if ts.forHost {
			state.pickTailscalePeer(index)
		} else {
			if ts.selected == nil {
				ts.selected = make(map[int]bool, len(ts.peers))
			}
			if ts.selected[index] {
				delete(ts.selected, index)
			} else {
				ts.selected[index] = true
			}
		}
	}
}

func (state *State) ensureTailscaleFiltered() {
	ts := &state.tailscale
	query := strings.ToLower(strings.TrimSpace(ts.query.String()))
	if ts.filteredReady && ts.filteredQuery == query && ts.filteredGen == ts.scanGeneration {
		return
	}
	ts.filtered = ts.filtered[:0]
	for index, peer := range ts.peers {
		if query != "" {
			haystack := strings.ToLower(peer.Name() + " " + peer.Address() + " " + peer.MagicDNS() + " " + peer.OS)
			if !strings.Contains(haystack, query) {
				continue
			}
		}
		ts.filtered = append(ts.filtered, index)
	}
	ts.filteredQuery = query
	ts.filteredGen = ts.scanGeneration
	ts.filteredReady = true
	ts.list.ScrollTo(0, ui.ListStart)
}

func (state *State) toggleTailscaleSelectAll() {
	ts := &state.tailscale
	state.ensureTailscaleFiltered()
	if len(ts.filtered) == 0 {
		return
	}
	if ts.selected == nil {
		ts.selected = make(map[int]bool, len(ts.peers))
	}
	allSelected := true
	for _, index := range ts.filtered {
		if !ts.selected[index] {
			allSelected = false
			break
		}
	}
	if allSelected {
		for _, index := range ts.filtered {
			delete(ts.selected, index)
		}
		return
	}
	for _, index := range ts.filtered {
		ts.selected[index] = true
	}
}

func (state *State) tailscaleSelectedCount() int {
	count := 0
	for index, on := range state.tailscale.selected {
		if on && index >= 0 && index < len(state.tailscale.peers) {
			count++
		}
	}
	return count
}

func (state *State) tailscaleAllFilteredSelected() bool {
	ts := &state.tailscale
	if len(ts.filtered) == 0 {
		return false
	}
	for _, index := range ts.filtered {
		if !ts.selected[index] {
			return false
		}
	}
	return true
}

func tailscalePeerAddress(peer tailscale.Peer, useMagicDNS bool) string {
	if useMagicDNS {
		if magic := peer.MagicDNS(); magic != "" {
			return magic
		}
	}
	return peer.Address()
}

func tailscalePeerSecondary(peer tailscale.Peer, useMagicDNS bool) string {
	if useMagicDNS {
		if peer.MagicDNS() != "" {
			return peer.Address()
		}
		return ""
	}
	return peer.MagicDNS()
}

func tailscaleRemoteSystem(osName string) sshconn.RemoteSystem {
	switch strings.ToLower(strings.TrimSpace(osName)) {
	case "linux":
		return sshconn.SystemLinux
	case "macos", "darwin":
		return sshconn.SystemDarwin
	case "windows":
		return sshconn.SystemWindows
	case "freebsd":
		return sshconn.SystemFreeBSD
	case "openbsd":
		return sshconn.SystemOpenBSD
	case "netbsd":
		return sshconn.SystemNetBSD
	default:
		return sshconn.SystemUnknown
	}
}

func (state *State) tailscalePeerExists(peer tailscale.Peer) bool {
	ip := strings.ToLower(strings.TrimSpace(peer.Address()))
	magic := strings.ToLower(strings.TrimSpace(peer.MagicDNS()))
	for _, host := range state.hosts {
		if !host.isSSH() {
			continue
		}
		addr := strings.ToLower(strings.TrimSpace(host.Address))
		if addr == "" {
			continue
		}
		if ip != "" && addr == ip {
			return true
		}
		if magic != "" && addr == magic {
			return true
		}
	}
	return false
}

// pickTailscalePeer fills the host editor with the chosen tailnet device and
// returns to it without discarding the rest of the draft.
func (state *State) pickTailscalePeer(index int) {
	ts := &state.tailscale
	peer := ts.peers[index]
	address := tailscalePeerAddress(peer, ts.useMagicDNS)
	if address == "" {
		return
	}
	editor := &state.editor
	editor.address = text.Editor{}
	editor.address.Insert(address)
	if editor.value(fieldLabel) == "" {
		editor.label = text.Editor{}
		editor.label.Insert(peer.Name())
	}
	if editor.system == sshconn.SystemUnknown {
		if system := tailscaleRemoteSystem(peer.OS); system != sshconn.SystemUnknown {
			editor.system = system
		}
	}
	state.dialogError = ""
	state.cancelTailscaleScan()
	state.modal = modalNewHost
	state.pendingFocus = hitDialogAddress
}

func (state *State) importSelectedTailscalePeers() {
	ts := &state.tailscale
	if ts.scanning || state.tailscaleSelectedCount() == 0 {
		return
	}
	usedIDs := make(map[string]struct{}, len(state.hosts)+len(ts.peers))
	existingAddr := make(map[string]bool, len(state.hosts)+len(ts.peers))
	for _, host := range state.hosts {
		if host.CatalogID != "" {
			usedIDs[host.CatalogID] = struct{}{}
		}
		if host.isSSH() {
			if addr := strings.ToLower(strings.TrimSpace(host.Address)); addr != "" {
				existingAddr[addr] = true
			}
		}
	}

	var addedHosts []Host
	duplicates := 0
	nextHostID := state.nextHostID
	for index, peer := range ts.peers {
		if !ts.selected[index] {
			continue
		}
		address := tailscalePeerAddress(peer, ts.useMagicDNS)
		if !validImportedAddress(address) {
			continue
		}
		key := strings.ToLower(address)
		ipKey := strings.ToLower(peer.Address())
		magicKey := strings.ToLower(peer.MagicDNS())
		if existingAddr[key] || (ipKey != "" && existingAddr[ipKey]) || (magicKey != "" && existingAddr[magicKey]) {
			duplicates++
			continue
		}
		host := Host{
			ID:        nextHostID,
			CatalogID: freshCatalogID(usedIDs),
			Label:     peer.Name(),
			Address:   address,
			Port:      defaultPort,
			Group:     tailscaleHostGroup,
			System:    tailscaleRemoteSystem(peer.OS),
			Notes:     tailscalePeerSecondary(peer, ts.useMagicDNS),
		}
		host.finish()
		nextHostID++
		addedHosts = append(addedHosts, host)
		existingAddr[key] = true
		if ipKey != "" {
			existingAddr[ipKey] = true
		}
		if magicKey != "" {
			existingAddr[magicKey] = true
		}
	}

	if len(addedHosts) > 0 {
		prevHosts := slices.Clone(state.hosts)
		prevNextID := state.nextHostID
		prevSelected := state.selectedHostID
		state.hosts = append(state.hosts, addedHosts...)
		state.nextHostID = nextHostID
		state.selectedHostID = addedHosts[0].ID
		state.refreshHostGroups()
		if err := state.saveWithResult(); err != nil {
			state.hosts = prevHosts
			state.nextHostID = prevNextID
			state.selectedHostID = prevSelected
			state.refreshHostGroups()
			ts.errText = fmt.Sprintf(state.messages.Tools.ImportHostSaveFailedFmt, err)
			ts.isError = true
			return
		}
		state.hostDataChanged()
		state.sshSyncFlush()
		state.scheduleSync()
	}

	state.status = fmt.Sprintf(state.messages.Tools.TailscaleImportedFmt, len(addedHosts), duplicates)
	state.closeModal()
}

func (state *State) declareTailscaleDialog() {
	if state.modal != modalTailscale {
		return
	}
	ts, m, pal := &state.tailscale, state.messages.Tools, state.pal
	title := m.ImportTailscale
	if ts.forHost {
		title = m.TailscalePick
	}
	selectedCount := state.tailscaleSelectedCount()
	dialog := ui.Dialog(ui.DialogSpec{
		Title:          title,
		Width:          560,
		Height:         min(540, max(380, dialogViewport().Height-160)),
		Layer:          dialogLayer,
		Scope:          dialogScope,
		DismissID:      hitTailscaleDismiss,
		CloseID:        hitTailscaleClose,
		InitialFocusID: hitTailscaleQuery,
	})
	dialog.Body(func() {
		if len(ts.peers) > 0 {
			state.ensureTailscaleFiltered()
			if ts.hasMagicDNS || !ts.forHost {
				ui.Row().Height(32).Shrink(0).FillWidth().Gap(8).Items(ui.Center).Children(func() {
					if ts.hasMagicDNS {
						ui.Choice(&ts.useMagicDNS, tailscaleAddrChoices[:], func(magic bool) string {
							if magic {
								return m.TailscaleAddressMagicDNS
							}
							return m.TailscaleAddressIP
						}).Height(28).Shrink(0)
					}
					ui.Spacer().Grow(1)
					if !ts.forHost {
						ui.Text(fmt.Sprintf(m.TailscaleSelectedFmt, selectedCount)).
							FontSize(metrics.FontSizeS).Color(pal.muted).Shrink(0)
						toggleLabel := m.TailscaleSelectAll
						if state.tailscaleAllFilteredSelected() {
							toggleLabel = m.TailscaleClearSelection
						}
						ui.Button(toggleLabel).Link().Small().Shrink(0).
							Hit(hitTailscaleSelectAll, toggleLabel).Disabled(len(ts.filtered) == 0)
					}
				})
			}
			if !ts.queryBound {
				ts.queryField.Bind(&ts.query)
				ts.queryBound = true
			}
			ui.TextField(&ts.queryField, m.TailscaleSearch, m.TailscaleSearch, ui.WithID(hitTailscaleQuery)).
				Icon(lucideIcons[iconSearch]).Height(34).FillWidth().Shrink(0)
		}

		switch {
		case ts.scanning && len(ts.peers) == 0:
			ui.Column().Grow(1).Basis(0).MinHeight(0).Justify(ui.Center).Items(ui.Center).Children(func() {
				ui.Text(m.TailscaleLoading).FontSize(metrics.FontSizeS).Color(pal.muted)
			})
		case ts.errText != "":
			textColor := pal.muted
			if ts.isError {
				textColor = pal.danger
			}
			ui.Column().Grow(1).Basis(0).MinHeight(0).PadSides(8, 0, 0, 0).Children(func() {
				ui.Paragraph(ts.errText, 5).FontSize(metrics.FontSizeS).Color(textColor).LineHeight(20)
			})
		case len(ts.filtered) == 0:
			ui.Column().Grow(1).Basis(0).MinHeight(0).PadSides(8, 0, 0, 0).Children(func() {
				ui.Text(m.TailscaleSearchEmpty).FontSize(metrics.FontSizeS).Color(pal.muted)
			})
		default:
			list := &ts.list
			if !ts.listInit {
				ts.listInit = true
				list.Label = func(index int) string {
					if index < 0 || index >= len(ts.filtered) {
						return ""
					}
					peerIdx := ts.filtered[index]
					if peerIdx < 0 || peerIdx >= len(ts.peers) {
						return ""
					}
					return ts.peers[peerIdx].Name()
				}
			}
			ui.List(list, len(ts.filtered), func(row ui.ListRow) {
				state.declareTailscalePeerRow(row)
			}).Grow(1).Basis(0).MinHeight(0).Scrollbars().ScrollbarSize(catalogBarGutter).Label(title)
		}
	})
	dialog.Footer(func() {
		ui.Button(m.TailscaleRefresh).Outline().Shrink(0).
			Hit(hitTailscaleRefresh, m.TailscaleRefresh).Disabled(ts.scanning)
		ui.Spacer().Grow(1)
		ui.Button(state.messages.Cancel).Secondary().Shrink(0).
			Hit(hitTailscaleCancel, state.messages.Cancel)
		if !ts.forHost {
			ui.Button(m.TailscaleImportAction).Primary().Shrink(0).
				Hit(hitTailscaleImport, m.TailscaleImportAction).
				Disabled(ts.scanning || selectedCount == 0)
		}
	})
	if dialog.Dismissed() {
		state.closeModal()
	}
}

func (state *State) declareTailscalePeerRow(row ui.ListRow) {
	ts, m, pal := &state.tailscale, state.messages.Tools, state.pal
	if row.Index < 0 || row.Index >= len(ts.filtered) {
		return
	}
	peerIdx := ts.filtered[row.Index]
	if peerIdx < 0 || peerIdx >= len(ts.peers) {
		return
	}
	peer := ts.peers[peerIdx]
	selected := !ts.forHost && ts.selected[peerIdx]
	added := !ts.forHost && state.tailscalePeerExists(peer)

	background := pal.surface
	if selected {
		background = pal.accentSoft
	}
	opts := gfx.HitOptions{Role: gfx.RoleButton}
	if !ts.forHost {
		opts = gfx.HitOptions{Role: gfx.RoleCheckbox, Checked: selected}
	}
	address := tailscalePeerAddress(peer, ts.useMagicDNS)
	secondary := tailscalePeerSecondary(peer, ts.useMagicDNS)
	subtitle := address
	if secondary != "" {
		subtitle = address + "  " + secondary
	}
	dotColor := pal.muted
	statusText := m.TailscaleOffline
	if peer.Online {
		dotColor = pal.success
		statusText = m.TailscaleOnline
	}
	meta := statusText
	if osLabel := strings.TrimSpace(peer.OS); osLabel != "" {
		meta = osLabel + "  " + statusText
	}
	if added {
		meta = meta + "  " + m.TailscaleAdded
	}

	row.Element.Height(52).Items(ui.Center).Children(func() {
		card := ui.Row().Height(46).FillWidth().PadX(10).Gap(10).Items(ui.Center).
			Radius(radius.control).Border(1, pal.line).Background(background).
			Hover(ui.Look{}.Background(pal.surfaceSoft)).
			HitWith(hitTailscalePeerList.At(peerIdx), peer.Name(), opts)
		card.Children(func() {
			if !ts.forHost {
				ui.Slot().Size(16, 16).Shrink(0).Draw(func(d *ui.DrawContext) {
					paintDashboardCardCheck(d.Canvas, d.Rect, selected)
				})
			}
			ui.Row().Size(8, 8).Shrink(0).Radius(4).Background(dotColor)
			ui.Column().Grow(1).Gap(2).Children(func() {
				ui.Row().FillWidth().Gap(8).Items(ui.Center).Children(func() {
					ui.Text(peer.Name()).FontSize(13).Weight(gfx.WeightMedium).Color(pal.text).Ellipsis().Grow(1)
					ui.Text(meta).FontSize(11).Color(pal.muted).Shrink(0)
				})
				ui.Text(subtitle).FontSize(12).Color(pal.muted).Ellipsis().FillWidth()
			})
		})
	})
}

// declareHostAddressField declares the host editor's address field, adding a
// trailing Tailscale device picker button on desktop builds.
func (state *State) declareHostAddressField(parent ui.Box, height float32) {
	editor := &state.editor
	form := &editor.form
	m := state.messages
	spec := dialogFieldSpec{
		ID:          hitDialogAddress,
		Label:       m.FieldAddress,
		Placeholder: m.FieldAddressPlaceholder,
		Height:      height,
	}
	if !browserPlatform() {
		spec.Trailing = func() {
			ctrlH := ui.PageTheme().Metrics.ControlHeight
			ui.Button("Tailscale").Small().Outline().Height(ctrlH).Shrink(0).
				Tooltip(m.Tools.TailscalePick).
				Hit(hitDialogTailscalePick, "Tailscale")
		}
	}
	parent.Children(func() {
		form.fieldAddress.declare(state, &editor.address, spec)
	})
	form.body.addField(hitDialogAddress, &form.fieldAddress)
}
