package workbench

import (
	"slices"
	"testing"
	"time"
)

// A page's Restore defaults names saved fields by their keys; a mistyped key
// would silently reset nothing, and a key on two pages would let one page undo
// another's choice.
func TestRestoreDefaultsNamesRealFieldsOnOnePage(t *testing.T) {
	index := savedFieldIndex()
	owner := map[string]settingsCategory{}
	for category := range settingsCategoryCount {
		defaults, ok := settingsDefaultsFor(category)
		if !ok {
			continue
		}
		for _, name := range defaults.fields {
			if _, known := index[name]; !known {
				t.Errorf("page %d resets %q, which is no saved field", category, name)
			}
			if other, taken := owner[name]; taken {
				t.Errorf("%q is reset by pages %d and %d", name, other, category)
			}
			owner[name] = category
		}
	}
}

func TestRestoreDefaultsResetsOnlyThePageShown(t *testing.T) {
	options := freshOptions(t)
	options.Invalidate = func() {}
	state := newTestState(t, options)
	state.hosts = append(state.hosts, Host{Label: "web", Address: "web.example.com", User: "deploy", Port: 22})
	state.terminalFontSize = 19
	state.terminalCopyOnSelect = true
	state.terminalScrollback = 4000
	state.connectionTimeout = 5 * time.Second
	state.connectionReconnect = reconnectThree
	state.setSSHDebugLog(true)
	state.sftpParallel = 1
	state.tabNumbers = true
	state.tabHoverDelayMS = 200
	state.terminalWordWrapOff = true
	state.terminalGutter = gutterNumbers
	state.numberDuplicateTabs = true
	state.sftpRenameOnClick = true
	state.closeWindowConfirmOff = true
	state.cornerStyle = cornersSquare
	state.save()
	hosts := len(state.hosts)

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsTerminal)
	state.Click(hitSettingsRestoreDefaults)
	if state.modal != modalForm || state.terminalFontSize != 19 {
		t.Fatalf("the page was reset without asking: modal %d, font size %v", state.modal, state.terminalFontSize)
	}
	state.Click(hitFormSubmit)

	pristine := newTestState(t, freshOptions(t))
	if state.terminalWordWrapOff || state.terminalGutter != pristine.terminalGutter || state.tabHoverDelayMS != 200 {
		t.Fatal("Terminal defaults must reset word wrap and the gutter without changing tab hover")
	}
	if state.terminalFontSize != pristine.terminalFontSize || state.terminalCopyOnSelect || state.terminalScrollback != pristine.terminalScrollback {
		t.Errorf("terminal options kept: size %v, copy on select %v, scrollback %d", state.terminalFontSize, state.terminalCopyOnSelect, state.terminalScrollback)
	}
	if state.connectionTimeout != 5*time.Second || state.connectionReconnect != reconnectThree || state.sftpParallel != 1 || !state.tabNumbers || state.cornerStyle != cornersSquare {
		t.Errorf("another page was reset: timeout %v, reconnect %v, parallel %d, tab numbers %v, corners %v",
			state.connectionTimeout, state.connectionReconnect, state.sftpParallel, state.tabNumbers, state.cornerStyle)
	}
	if len(state.hosts) != hosts || !slices.ContainsFunc(state.hosts, func(host Host) bool { return host.Label == "web" }) {
		t.Errorf("hosts after the reset: %+v", state.hosts)
	}

	state.selectSettingsCategory(settingsConnection)
	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)
	if state.connectionTimeout != pristine.connectionTimeout || state.connectionReconnect != pristine.connectionReconnect || state.sshDebugLog.Load() != pristine.sshDebugLog.Load() {
		t.Errorf("connection options kept: timeout %v, reconnect %v, ssh debug %v", state.connectionTimeout, state.connectionReconnect, state.sshDebugLog.Load())
	}
	state.selectSettingsCategory(settingsFiles)
	if !state.sftpRenameOnClick {
		t.Fatal("the file rename preference was reset before Files was restored")
	}
	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)
	if state.sftpRenameOnClick {
		t.Fatal("restoring Files did not reset the file rename preference")
	}
	state.selectSettingsCategory(settingsAppearance)
	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)
	state.selectSettingsCategory(settingsLayout)
	if !state.tabNumbers || !state.numberDuplicateTabs {
		t.Fatal("tab numbering preferences were reset before Layout & tabs was restored")
	}
	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)
	if state.tabNumbers != pristine.tabNumbers || state.numberDuplicateTabs != pristine.numberDuplicateTabs || state.tabHoverDelayMS != pristine.tabHoverDelayMS {
		t.Fatal("restoring Layout & tabs did not reset tab numbering and hover preferences")
	}
	state.selectSettingsCategory(settingsGeneral)
	if !state.closeWindowConfirmOff || !newTestState(t, options).closeWindowConfirmOff {
		t.Fatal("the close-window preference was not preserved on restart and other pages' resets")
	}
	state.Click(hitSettingsRestoreDefaults)
	state.Click(hitFormSubmit)
	if state.closeWindowConfirmOff {
		t.Fatal("restoring General did not reset the close-window preference")
	}
	if state.sftpParallel != pristine.sftpParallel || state.tabNumbers || state.cornerStyle != pristine.cornerStyle {
		t.Errorf("options kept: parallel %d, tab numbers %v, corners %v", state.sftpParallel, state.tabNumbers, state.cornerStyle)
	}

	// What the next start reads is the defaults, and the hosts still there.
	next := newTestState(t, options)
	if next.terminalFontSize != pristine.terminalFontSize || next.terminalCopyOnSelect || next.connectionTimeout != pristine.connectionTimeout || len(next.hosts) != hosts {
		t.Errorf("after a restart: size %v, copy on select %v, timeout %v, hosts %d", next.terminalFontSize, next.terminalCopyOnSelect, next.connectionTimeout, len(next.hosts))
	}
}
