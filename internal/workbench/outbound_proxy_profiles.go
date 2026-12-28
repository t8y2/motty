package workbench

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/text"
	"github.com/vivaui/viva/ui"
	"motty/internal/configstore"
	"motty/internal/i18n"
	"motty/internal/sshconn"
	"motty/internal/vault"
)

// A proxy profile is one outbound route kept once and used by several hosts. A
// host names one (Host.ProxyProfile) instead of keeping its own proxy, so
// changing the profile changes every host that uses it. The route's password is
// kept in the vault for its profile ID, kind, address and user; a host
// keeps its own direct list (Host.ProxyBypass), because the profile is shared.
// Profiles are a setting, so they sync with the rest of the connection settings.

// proxyProfileAddChoice is the select's last item: make a new profile.
const proxyProfileAddChoice = "\x00add-proxy-profile"

const (
	maxProxyProfiles      = 256
	maxProxyProfileName   = 80
	proxyProfileTestLimit = 8 * time.Second
)

type proxyProfile struct {
	ID               string
	Name             string
	Kind             sshconn.ProxyKind
	Address          string
	User             string
	commandConfirmed bool // only for the command reviewed on this device
}

// Older profiles had one password per ID, with no record of which login it was
// for. Only the user's explicit confirmation in the profile editor may bind it.
func legacyProxyProfileSecretName(id string) string { return "proxy-profile:" + id + ":password" }

func (p proxyProfile) passwordSecretName() string {
	if p.ID == "" || p.User == "" || (p.Kind != sshconn.ProxySOCKS5 && p.Kind != sshconn.ProxyHTTPConnect) {
		return ""
	}
	sum := sha256.Sum256([]byte(proxyKindString(p.Kind) + "\x00" + p.Address + "\x00" + p.User))
	return fmt.Sprintf("proxy-profile:%s:%x:password", p.ID, sum)
}

func freshProxyProfileID(taken func(string) bool) string {
	for {
		var random [8]byte
		if _, err := rand.Read(random[:]); err != nil {
			panic("workbench: no randomness for a proxy profile id: " + err.Error())
		}
		if id := "prof_" + hex.EncodeToString(random[:]); !taken(id) {
			return id
		}
	}
}

func (catalog *hostCatalog) proxyProfileByID(id string) (proxyProfile, bool) {
	if id == "" {
		return proxyProfile{}, false
	}
	index := slices.IndexFunc(catalog.proxyProfiles, func(entry proxyProfile) bool { return entry.ID == id })
	if index < 0 {
		return proxyProfile{}, false
	}
	return catalog.proxyProfiles[index], true
}

// proxyProfileUses is how many hosts take their outbound route from a profile.
func (catalog *hostCatalog) proxyProfileUses(id string) int {
	count := 0
	for _, host := range catalog.hosts {
		if host.ProxyProfile == id {
			count++
		}
	}
	return count
}

// outboundProxy is the profile's route as a connection is given it; the host's
// own direct list is added by the caller.
func (profile proxyProfile) outboundProxy() outboundProxy {
	return outboundProxy{kind: profile.Kind, address: profile.Address, user: profile.User,
		unconfirmed: profile.Kind == sshconn.ProxyCommand && !profile.commandConfirmed}
}

// ---------------------------------------------------------------------------
// The state file

type savedProxyProfile struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Kind    string `json:"kind"`
	Address string `json:"address"`
	User    string `json:"user,omitempty"`
}

func (state *State) saveProxyProfiles(saved *savedState) {
	for _, entry := range state.proxyProfiles {
		saved.ProxyProfiles = append(saved.ProxyProfiles, savedProxyProfile{
			ID: entry.ID, Name: entry.Name, Kind: proxyKindString(entry.Kind), Address: entry.Address, User: entry.User,
		})
		if entry.Kind == sshconn.ProxyCommand && entry.commandConfirmed {
			if saved.ProxyCommandApprovals == nil {
				saved.ProxyCommandApprovals = make(map[string]string)
			}
			saved.ProxyCommandApprovals[entry.ID] = proxyCommandFingerprint(entry.Address)
		}
	}
}

func proxyCommandFingerprint(command string) string {
	sum := sha256.Sum256([]byte(command))
	return hex.EncodeToString(sum[:])
}

// decodeProxyProfiles turns saved records into profiles. An id that repeats
// keeps the first record.
func decodeProxyProfiles(saved []savedProxyProfile) []proxyProfile {
	var profiles []proxyProfile
	for _, entry := range saved {
		kind := proxyKindFromString(entry.Kind)
		name := cleanSnippetText(entry.Name, maxProxyProfileName)
		if entry.ID == "" || !validCatalogID(entry.ID) || name == "" || len(profiles) >= maxProxyProfiles ||
			slices.ContainsFunc(profiles, func(have proxyProfile) bool { return have.ID == entry.ID }) {
			continue
		}
		switch kind {
		case sshconn.ProxyCommand:
			// Keep the exact command, including invalid input. Its hosts must
			// report a blocked route until it is repaired, not connect directly.
			entry.User = ""
		case sshconn.ProxySOCKS5, sshconn.ProxyHTTPConnect:
			entry.Address = strings.TrimSpace(entry.Address)
			if !validProxyAddress(entry.Address) || len(entry.User) > 255 {
				continue
			}
			entry.User = strings.TrimSpace(entry.User)
		default:
			continue
		}
		profiles = append(profiles, proxyProfile{
			ID: entry.ID, Name: name, Kind: kind, Address: entry.Address, User: entry.User,
		})
	}
	return profiles
}

func (state *State) restoreProxyProfiles(saved savedState) {
	state.proxyProfiles = decodeProxyProfiles(saved.ProxyProfiles)
	for i := range state.proxyProfiles {
		p := &state.proxyProfiles[i]
		if p.Kind == sshconn.ProxyCommand {
			p.commandConfirmed = saved.ProxyCommandApprovals[p.ID] == proxyCommandFingerprint(p.Address)
		}
	}
}

// ---------------------------------------------------------------------------
// The dialog

var proxyProfileHits = tree.Feature("proxy-profiles")

var (
	hitProxyProfileAdd       = tree.ID(proxyProfileHits, "proxy-profile-add")
	hitProxyProfileName      = tree.ID(proxyProfileHits, "proxy-profile-name")
	hitProxyProfileAddress   = tree.ID(proxyProfileHits, "proxy-profile-address")
	hitProxyProfileUser      = tree.ID(proxyProfileHits, "proxy-profile-user")
	hitProxyProfilePassword  = tree.ID(proxyProfileHits, "proxy-profile-password")
	hitProxyProfileTarget    = tree.ID(proxyProfileHits, "proxy-profile-test-target")
	hitProxyProfileTest      = tree.ID(proxyProfileHits, "proxy-profile-test")
	hitProxyProfileSubmit    = tree.ID(proxyProfileHits, "proxy-profile-submit")
	hitProxyProfileUseLegacy = tree.ID(proxyProfileHits, "proxy-profile-use-legacy-password")
	hitProxyProfileCancel    = tree.ID(proxyProfileHits, "proxy-profile-cancel")
	hitProxyProfileClose     = tree.ID(proxyProfileHits, "proxy-profile-close")
)

var (
	hitProxyProfileEditList   = tree.Sub(proxyProfileHits, tree.Name("proxy-profile-edit"))   // + profile index
	hitProxyProfileDeleteList = tree.Sub(proxyProfileHits, tree.Name("proxy-profile-delete")) // + profile index
)

// proxyProfileUI is the dialog that adds or edits a proxy profile.
type proxyProfileUI struct {
	// editing is the id of the profile being edited; empty adds a new one.
	editing           string
	name, address     text.Editor
	user, password    text.Editor
	testTarget        text.Editor
	kind, kindChoice  sshconn.ProxyKind
	dialogError       string
	testMessage       string
	testOK            bool
	testRunning       bool
	testRun           uint64
	passwordShown     bool
	hasLegacyPassword bool
	nameField         ui.Field
	addressField      ui.Field
	userField         ui.Field
	passwordField     ui.Field
	testTargetField   ui.Field
}

func (state *State) openProxyProfileDialog(id string) {
	state.proxyProfileReturn = modalNone
	state.showProxyProfileDialog(id)
}

// openProxyProfileDialogOverHost opens the dialog over the host proxy dialog,
// so saving a new profile returns there with it chosen.
func (state *State) openProxyProfileDialogOverHost() {
	state.proxyProfileReturn = modalOutboundProxy
	state.showProxyProfileDialog("")
}

func (state *State) showProxyProfileDialog(id string) {
	form := &state.proxyProfileForm
	testRun := form.testRun + 1 // a test still in flight must not land in the reopened dialog
	*form = proxyProfileUI{editing: id, kind: sshconn.ProxySOCKS5, kindChoice: sshconn.ProxySOCKS5, testRun: testRun}
	form.nameField.Bind(&form.name)
	form.addressField.Bind(&form.address)
	form.userField.Bind(&form.user)
	form.passwordField.Bind(&form.password)
	form.testTargetField.Bind(&form.testTarget)
	if entry, ok := state.proxyProfileByID(id); ok {
		form.name.Insert(entry.Name)
		form.address.Insert(entry.Address)
		form.user.Insert(entry.User)
		form.kind, form.kindChoice = entry.Kind, entry.Kind
		// Never copy a stored password into the draft. Its route can still be edited.
		if v := state.secrets.vault; v != nil && v.Len() > 0 {
			_, form.hasLegacyPassword, _ = v.Get(legacyProxyProfileSecretName(id))
		}
	}
	state.modal = modalProxyProfile
}

func (state *State) clickProxyProfileDialog(id gfx.ID) {
	switch id {
	case hitProxyProfileSubmit:
		state.submitProxyProfile(false)
	case hitProxyProfileUseLegacy:
		state.submitProxyProfile(true)
	case hitProxyProfileTest:
		state.testProxyProfile()
	case hitProxyProfileCancel, hitProxyProfileClose:
		returning := state.proxyProfileReturn
		state.proxyProfileReturn = modalNone
		state.closeModal()
		if returning == modalOutboundProxy {
			state.proxyForm.profile = state.proxyForm.profileBeforeAdd
			state.modal = modalOutboundProxy
		}
	}
}

// proxyProfileFromForm reads the dialog's route, separate from its name and
// secret. It reports a user-visible problem and false when the route is invalid.
func (state *State) proxyProfileFromForm() (proxyProfile, bool) {
	form, m := &state.proxyProfileForm, state.messages.ProxyProfiles
	address := strings.TrimSpace(form.address.String())
	if form.kind == sshconn.ProxyCommand {
		if sshconn.CheckProxyCommand(address) != nil {
			form.dialogError = state.messages.Tools.ProxyErrorCommand
			return proxyProfile{}, false
		}
		return proxyProfile{ID: form.editing, Kind: form.kind, Address: address}, true
	}
	user := strings.TrimSpace(form.user.String())
	if form.kind != sshconn.ProxySOCKS5 && form.kind != sshconn.ProxyHTTPConnect {
		form.kind = sshconn.ProxySOCKS5
	}
	if !validProxyAddress(address) {
		form.dialogError = m.ErrorAddress
		return proxyProfile{}, false
	}
	if len(user) > 255 || len(form.password.String()) > 255 {
		form.dialogError = m.ErrorLogin
		return proxyProfile{}, false
	}
	return proxyProfile{ID: form.editing, Kind: form.kind, Address: address, User: user}, true
}

func (state *State) submitProxyProfile(useLegacy bool) {
	form, m := &state.proxyProfileForm, state.messages.ProxyProfiles
	name := cleanSnippetText(form.name.String(), maxProxyProfileName)
	switch {
	case name == "":
		form.dialogError = m.ErrorName
		return
	case slices.ContainsFunc(state.proxyProfiles, func(entry proxyProfile) bool {
		return entry.ID != form.editing && strings.EqualFold(entry.Name, name)
	}):
		form.dialogError = m.ErrorNameTaken
		return
	case form.editing == "" && len(state.proxyProfiles) >= maxProxyProfiles:
		form.dialogError = m.ErrorTooMany
		return
	}
	profile, ok := state.proxyProfileFromForm()
	if !ok {
		return
	}
	profile.Name = name
	profile.commandConfirmed = profile.Kind == sshconn.ProxyCommand
	id := form.editing
	if id == "" {
		id = freshProxyProfileID(func(candidate string) bool {
			_, taken := state.proxyProfileByID(candidate)
			return taken
		})
	}
	profile.ID = id
	previous, _ := state.proxyProfileByID(id)
	password := form.password.String()
	secretName := profile.passwordSecretName()
	var changes []vault.Change
	if useLegacy {
		if !form.hasLegacyPassword || form.editing == "" || secretName == "" || password != "" || state.secrets.vault == nil {
			return
		}
		legacy := legacyProxyProfileSecretName(id)
		value, found, err := state.secrets.vault.Get(legacy)
		if err != nil {
			form.dialogError = fmt.Sprintf(m.ErrorVaultFmt, state.vaultErrorText(err))
			return
		}
		if !found {
			form.hasLegacyPassword = false
			return
		}
		password = value
		changes = append(changes, vault.Change{Name: legacy, Delete: true})
	}
	if password != "" && secretName != "" {
		changes = append(changes, vault.Change{Name: secretName, Value: password})
	}
	if old := previous.passwordSecretName(); old != "" && old != secretName {
		changes = append(changes, vault.Change{Name: old, Delete: true})
	}
	if err := state.storeProxyProfile(profile, changes); err != nil {
		form.dialogError = fmt.Sprintf(m.ErrorVaultFmt, state.vaultErrorText(err))
		return
	}
	form.password = text.Editor{}
	returning := state.proxyProfileReturn
	state.proxyProfileReturn = modalNone
	state.closeModal()
	if returning == modalOutboundProxy {
		proxyForm := &state.proxyForm
		proxyForm.profile = id
		proxyForm.inherit = false
		state.loadProxyProfileIntoForm(profile)
		proxyForm.password = text.Editor{}
		state.modal = modalOutboundProxy
	}
}

// Commit the profile and its login together. Window reloads can read the
// vault, so defer them until ApplyWithCommit releases its lock.
func (state *State) storeProxyProfile(profile proxyProfile, changes []vault.Change) error {
	if len(changes) > 0 && state.secrets.vault == nil {
		return errors.New(state.messages.VaultUnavailable)
	}
	before, saved := state.proxyProfiles, *state.lastSaved()
	state.proxyProfiles = slices.Clone(before)
	if index := slices.IndexFunc(before, func(p proxyProfile) bool { return p.ID == profile.ID }); index >= 0 {
		state.proxyProfiles[index] = profile
	} else {
		state.proxyProfiles = append(state.proxyProfiles, profile)
	}
	var err error
	if len(changes) == 0 {
		err = state.saveWithResultWithoutRefresh()
	} else {
		err = state.secrets.vault.ApplyWithCommit(changes, state.saveWithResultWithoutRefresh)
	}
	if err != nil {
		state.proxyProfiles = before
		if errors.Is(err, configstore.ErrConflict) {
			err = errors.Join(err, state.refreshShared())
		}
		return err
	}
	fields := changedSavedFields(saved, *state.lastSaved())
	state.configurationSaved(fields, len(fields) > 0 || len(changes) > 0, true)
	state.sshSyncFlush()
	return nil
}

// deleteProxyProfile removes a profile and its secret. Hosts that used it keep
// their own direct list but name no profile any more, so they connect directly:
// deleting a route must not silently send them through the global proxy instead.
func (state *State) deleteProxyProfile(id string) {
	index := slices.IndexFunc(state.proxyProfiles, func(entry proxyProfile) bool { return entry.ID == id })
	if index < 0 {
		return
	}
	if state.secrets.vault != nil {
		// A restore can leave credentials for more than one login under this ID.
		names, err := state.secrets.vault.Names()
		if err != nil {
			state.status = state.hostPasswordSaveError(err)
			return
		}
		var changes []vault.Change
		for _, name := range names {
			if strings.HasPrefix(name, "proxy-profile:"+id+":") {
				changes = append(changes, vault.Change{Name: name, Delete: true})
			}
		}
		if err := state.secrets.vault.Apply(changes); err != nil {
			state.status = state.hostPasswordSaveError(err)
			return
		}
	}
	state.proxyProfiles = slices.Delete(state.proxyProfiles, index, index+1)
	for hostIndex := range state.hosts {
		previous := state.hosts[hostIndex]
		if previous.ProxyProfile != id {
			continue
		}
		updated := previous
		updated.ProxyProfile, updated.ProxyBypass = "", ""
		updated.Proxy = &outboundProxy{}
		state.replaceHost(hostIndex, previous, updated)
	}
	state.hostDataChanged()
	state.save()
}

// paintProxyProfileSettings is the page's row for the profiles: how many there
// are, and Manage, which lists them in a dialog. The profiles are the user's
// data, which Restore defaults leaves alone.
func (state *State) paintProxyProfileSettings(page *settingsPage) {
	m := state.messages.ProxyProfiles
	page.manageRow(m.Group, state.settingsManageSummary(len(state.proxyProfiles)), hitSettingsProxyProfilesManage)
}

// declareProxyProfileRows is the list the Manage dialog shows: each profile
// with Edit and Delete, and the way to add one.
func (state *State) declareProxyProfileRows(page *settingsPage) {
	m := state.messages.ProxyProfiles
	page.group("", func() {
		// The profiles are the user's own names, not settings to find.
		page.unanchored = true
		for index, entry := range state.proxyProfiles {
			uses := m.UsedByNone
			if count := state.proxyProfileUses(entry.ID); count > 0 {
				uses = fmt.Sprintf(m.UsedByFmt, count)
			}
			sep := " · "
			if state.language == i18n.Chinese || state.language == i18n.TraditionalChinese {
				sep = "，"
			}
			summary := fmt.Sprintf(m.RowFmt, state.proxyKindName(entry.Kind), entry.Address) + sep + uses
			page.actionRow(entry.Name, summary, false,
				components.ButtonAction{ID: hitProxyProfileEditList.At(index), Label: m.Edit, Variant: components.ButtonDefault},
				components.ButtonAction{ID: hitProxyProfileDeleteList.At(index), Label: m.Delete, Variant: components.ButtonDefault})
		}
		page.unanchored = false
		page.actionRow(m.Add, m.RowDescription, len(state.proxyProfiles) >= maxProxyProfiles,
			components.ButtonAction{ID: hitProxyProfileAdd, Label: m.Add, Variant: components.ButtonDefault})
		page.anchorAs = ""
	})
}

// clickProxyProfileSettings handles the Settings group's buttons.
func (state *State) clickProxyProfileSettings(id gfx.ID) bool {
	switch {
	case id == hitProxyProfileAdd:
		state.openProxyProfileDialog("")
	case id.Scope() == hitProxyProfileEditList:
		if index := item(id); index >= 0 && index < len(state.proxyProfiles) {
			state.openProxyProfileDialog(state.proxyProfiles[index].ID)
		}
	case id.Scope() == hitProxyProfileDeleteList:
		state.askDeleteProxyProfile(item(id))
	default:
		return false
	}
	return true
}

// declareProxyProfileDialog declares the profile dialog in the window page, as
// the identity dialog is declared: the page names its fields and buttons.
func (state *State) declareProxyProfileDialog() {
	if state.modal != modalProxyProfile {
		return
	}
	form, m := &state.proxyProfileForm, state.messages.ProxyProfiles
	title := m.DialogAddTitle
	if form.editing != "" {
		title = m.DialogEditTitle
	}
	bodyHeight := withError(420, form.dialogError)
	description := ""
	if form.kind == sshconn.ProxyCommand {
		bodyHeight = withError(210, form.dialogError)
		description = m.CommandReview
	} else if form.hasLegacyPassword {
		description = m.LegacyReview
	}
	dialog := ui.Dialog(ui.DialogSpec{
		Title: title, Description: description, Width: 560, Layer: dialogLayer, BodyHeight: bodyHeight,
		Scope: dialogScope, CloseID: hitProxyProfileClose, InitialFocusID: hitProxyProfileName,
	})
	dialog.Body(func() {
		ui.Column().Height(bodyHeight).PadSides(2, 4, 0, 4).Children(func() {
			ui.Column().Height(58).MarginSides(0, 0, 6, 0).Children(func() {
				ui.Text(m.Kind).FontSize(metrics.FontSizeM).Weight(gfx.WeightMedium).Color(ui.PageTheme().Foreground).
					LineHeight(metrics.FontSizeM + 4).Ellipsis()
				form.kindChoice = form.kind
				if ui.Choice(&form.kindChoice, []sshconn.ProxyKind{sshconn.ProxySOCKS5, sshconn.ProxyHTTPConnect, sshconn.ProxyCommand}, state.proxyKindName).Fill().Changed() {
					form.kind = form.kindChoice
					form.dialogError, form.testMessage = "", ""
					form.testRun++
					form.testRunning = false
				}
			})
			state.proxyProfileField(hitProxyProfileName, &form.nameField, m.Name, m.NamePlaceholder, 62, false)
			if form.kind == sshconn.ProxyCommand {
				state.proxyProfileField(hitProxyProfileAddress, &form.addressField, state.messages.Tools.ProxyCommandField, "cloudflared access ssh --hostname %h", 62, false)
			} else {
				state.proxyProfileField(hitProxyProfileAddress, &form.addressField, m.Address, m.AddressPlaceholder, 62, false)
				state.proxyProfileField(hitProxyProfileUser, &form.userField, m.User, m.UserPlaceholder, 62, false)
				state.proxyProfileField(hitProxyProfilePassword, &form.passwordField, m.Password, m.PasswordKeep, 62, true)
				state.proxyProfileField(hitProxyProfileTarget, &form.testTargetField, m.TestTarget, m.TestTargetPlaceholder, 62, false)
			}
			if form.dialogError != "" {
				state.problemLineC(form.dialogError)
			} else if form.testMessage != "" {
				color := state.pal.muted
				switch {
				case form.testRunning:
				case form.testOK:
					color = state.pal.success
				default:
					color = state.pal.danger
				}
				ui.Text(form.testMessage).FontSize(metrics.FontSizeS).Weight(gfx.WeightMedium).Color(color).LineHeight(18)
			}
		})
	})
	dialog.Footer(func() {
		if form.kind != sshconn.ProxyCommand && dialogButton(m.Test, components.ButtonDefault, form.testRunning).Clicked() {
			ui.After(func() { state.clickProxyProfileDialog(hitProxyProfileTest) })
		}
		if dialogButton(state.messages.Cancel, components.ButtonSecondary, false).Clicked() {
			ui.After(func() { state.clickProxyProfileDialog(hitProxyProfileCancel) })
		}
		if form.hasLegacyPassword && form.kind != sshconn.ProxyCommand && strings.TrimSpace(form.user.String()) != "" && form.password.String() == "" {
			if dialogButton(m.UseLegacy, components.ButtonDefault, false).Clicked() {
				ui.After(func() { state.clickProxyProfileDialog(hitProxyProfileUseLegacy) })
			}
		}
		if dialogButton(m.Save, components.ButtonPrimary, false).Clicked() {
			ui.After(func() { state.clickProxyProfileDialog(hitProxyProfileSubmit) })
		}
	})
	if dialog.Dismissed() {
		state.clickProxyProfileDialog(hitProxyProfileClose)
	}
}

// proxyProfileField declares one labelled field of the profile dialog. A secret
// field gets the eye button that swaps bullets for text.
func (state *State) proxyProfileField(id gfx.ID, field *ui.Field, title, placeholder string, height float32, secret bool) {
	theme := ui.PageTheme()
	m := theme.Metrics
	gap := m.GapItem / 2
	form := &state.proxyProfileForm
	field.Secure = secret && !form.passwordShown
	ui.Column().Height(height).MarginSides(0, 0, 6, 0).Children(func() {
		ui.Text(title).FontSize(m.FontSizeM).Weight(gfx.WeightMedium).Color(theme.Foreground).LineHeight(m.FontSizeM + 4).Ellipsis()
		box := ui.TextField(field, title, placeholder, ui.WithID(id)).Height(m.ControlHeight).MarginSides(gap, 0, 0, 0)
		if secret {
			icon, label := lucideIcons[iconEye], state.messages.ShowSecret
			if form.passwordShown {
				icon, label = lucideIcons[iconEyeOff], state.messages.HideSecret
			}
			box.Action(icon, label)
			if box.ActionClicked() {
				form.passwordShown = !form.passwordShown
				if state.options.Invalidate != nil {
					state.options.Invalidate()
				}
			}
		}
	})
}

// proxyProfileFormSignature digests what a test was run against, so a result is
// shown only while the dialog still says the same thing.
func (state *State) proxyProfileFormSignature() string {
	form := &state.proxyProfileForm
	return fmt.Sprint(form.kind, "\x00", form.address.String(), "\x00", form.user.String(), "\x00",
		form.password.String(), "\x00", form.testTarget.String())
}

// An empty password field refers only to the saved login for the draft route.
func (state *State) proxyProfileTestRoute(profile proxyProfile) *sshconn.Proxy {
	env := state.connectionEnv(nil)
	password := state.proxyProfileForm.password.String()
	if password != "" || profile.ID == "" {
		env.Passwords = nil
	}
	proxy := state.hostCatalog.proxyWithPassword(profile.outboundProxy(), profile.passwordSecretName(), env)
	if password != "" && profile.User != "" {
		proxy.Password = password
	}
	return proxy
}

// testProxyProfile dials the route the dialog describes, without saving it. A
// test target makes the proxy carry a real connection; without one only the
// proxy port is checked, because a SOCKS5 or HTTP CONNECT handshake needs a
// destination.
func (state *State) testProxyProfile() {
	form, m := &state.proxyProfileForm, state.messages.ProxyProfiles
	if form.testRunning || form.kind == sshconn.ProxyCommand {
		return
	}
	_ = state.loadVaultIdentities()
	profile, ok := state.proxyProfileFromForm()
	if !ok {
		return
	}
	target := strings.TrimSpace(form.testTarget.String())
	if target != "" && !validProxyAddress(target) {
		form.dialogError = m.ErrorTestTarget
		return
	}
	dial := state.proxyProfileTestRoute(profile)
	if dial.Err != nil {
		form.dialogError = fmt.Sprintf(m.TestFailedFmt, dial.Err)
		return
	}
	form.dialogError = ""
	testRun := form.testRun + 1
	signature := state.proxyProfileFormSignature()
	form.testRun, form.testRunning, form.testMessage, form.testOK = testRun, true, m.Testing, false
	go func() {
		message, ok := "", false
		ctx, cancel := context.WithTimeout(context.Background(), proxyProfileTestLimit)
		defer cancel()
		if target == "" {
			conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", profile.Address)
			if err != nil {
				message = fmt.Sprintf(m.TestFailedFmt, err.Error())
			} else {
				_ = conn.Close()
				message, ok = m.TestEndpointOK, true
			}
		} else {
			conn, err := dial.Dial(ctx, proxyProfileTestLimit, target)
			if err != nil {
				message = fmt.Sprintf(m.TestFailedFmt, err.Error())
			} else {
				_ = conn.Close()
				message, ok = fmt.Sprintf(m.TestOKFmt, target), true
			}
		}
		state.aiPost(func(current *State) {
			form := &current.proxyProfileForm
			if current.modal != modalProxyProfile || form.testRun != testRun || current.proxyProfileFormSignature() != signature {
				return
			}
			form.testRunning, form.testMessage, form.testOK = false, message, ok
		})
	}()
}

// proxyProfileChoiceLabel names one profile in the host form's select.
func (state *State) proxyProfileChoiceLabel(id string) string {
	m := state.messages.ProxyProfiles
	switch id {
	case "":
		return m.Manual
	case proxyProfileAddChoice:
		return m.Add
	}
	profile, ok := state.proxyProfileByID(id)
	if !ok {
		return ""
	}
	return fmt.Sprintf(m.ChoiceFmt, profile.Name, state.proxyKindName(profile.Kind), profile.Address)
}

// hostProxyProfileChoices fills the host form's select with the manual route
// first and then the saved profiles.
func (state *State) hostProxyProfileChoices() []string {
	form := &state.proxyForm
	form.profileChoices = append(form.profileChoices[:0], "")
	for _, entry := range state.proxyProfiles {
		form.profileChoices = append(form.profileChoices, entry.ID)
	}
	form.profileChoices = append(form.profileChoices, proxyProfileAddChoice)
	return form.profileChoices
}
