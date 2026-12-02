//go:build darwin || windows || linux

package workbench

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
)

// TestCopyInfoHeadless verifies top-level quick copy actions, the
// "Copy Connection Info (with Password)" item, and its confirmation dialog
// end-to-end through the headless driver on both the host card menu and the
// session tab menu.
func TestCopyInfoHeadless(t *testing.T) {
	dir := os.Getenv("MOTTY_COPY_INFO_SCREENSHOTS")
	_, options := newWorld(t)
	clip := &fakeClipboard{}
	clip.bind(&options)
	state := newTestState(t, options)
	useChinese(t, state)
	state.setAppearance(appearanceDark)
	state.hostView = hostViewGrid

	target := state.hosts[0]
	secretName, ok := hostPasswordSecretName(target)
	if !ok {
		t.Fatal("default host does not support password secrets")
	}
	if err := state.secrets.vault.Set(secretName, "Prod@2026!"); err != nil {
		t.Fatal(err)
	}

	view, err := headless.Open(app.Config{
		Title: "Copy Connection Info", Width: 1400, Height: 900,
		Tree:      Tree(),
		Paint:     state.Paint,
		OnResize:  state.Resize,
		OnPointer: state.Pointer,
		OnKey:     state.Key,
	}, nil, headless.Options{Scale: 1.25})
	if err != nil {
		t.Fatal(err)
	}
	defer view.Close()

	center := func(hit gfx.Hit) (float32, float32) {
		return hit.Bounds.X + hit.Bounds.Width/2, hit.Bounds.Y + hit.Bounds.Height/2
	}
	menuRow := func(label string) gfx.Hit {
		t.Helper()
		for _, hit := range view.Snapshot().Hits {
			if hit.Role == gfx.RoleMenuItem && hit.Label == label {
				return hit
			}
		}
		t.Fatalf("menu row %q not found in snapshot", label)
		return gfx.Hit{}
	}

	// 1. Host card right-click menu -> one-click Copy IP:PORT stays at top level.
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	hostCard, ok := hitByIDSnapshot(view.Snapshot().Hits, hitHostList.At(int(target.ID)))
	if !ok {
		t.Fatal("host card hit not found")
	}
	if err := view.RightClick(hostCard.Bounds.X+80, hostCard.Bounds.Y+hostCard.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if !state.hostMenu.open {
		t.Fatal("host card context menu did not open")
	}
	wantAddr := net.JoinHostPort(target.Address, strconv.Itoa(int(target.Port)))
	if err := view.Click(center(menuRow(state.messages.CopyAddressAndPort))); err != nil {
		t.Fatal(err)
	}
	if state.hostMenu.open || clip.text != wantAddr {
		t.Fatalf("host top-level Copy IP:PORT: open=%v copied=%q want=%q", state.hostMenu.open, clip.text, wantAddr)
	}

	// 2. Host card right-click menu -> Copy Connection Info (with Password) -> confirm.
	if err := view.RightClick(hostCard.Bounds.X+80, hostCard.Bounds.Y+hostCard.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	credRow := menuRow(state.messages.CopyConnectionInfoWithPassword)
	if credRow.Disabled {
		t.Fatalf("host menu row disabled: %+v", credRow)
	}
	if dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := view.Screenshot(filepath.Join(dir, "host-card-copy-info.png")); err != nil {
			t.Fatal(err)
		}
	}
	clip.text = ""
	if err := view.Click(center(credRow)); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	if state.hostMenu.open || state.modal != modalCopyCredentialConfirm || clip.text != "" {
		t.Fatalf("host card credential confirm: open=%v modal=%v copied=%q", state.hostMenu.open, state.modal, clip.text)
	}
	if dir != "" {
		if err := view.Screenshot(filepath.Join(dir, "copy-credential-confirm.png")); err != nil {
			t.Fatal(err)
		}
	}
	confirmBtn, ok := hitByIDSnapshot(view.Snapshot().Hits, hitCopyCredentialConfirmOK)
	if !ok {
		t.Fatal("credential confirmation button missing")
	}
	if err := view.Click(center(confirmBtn)); err != nil {
		t.Fatal(err)
	}
	if state.modal != modalNone || !strings.Contains(clip.text, "Prod@2026!") {
		t.Fatalf("host card copy with password after confirm: modal=%v copied=%q", state.modal, clip.text)
	}

	// 3. Session tab right-click menu -> Copy Connection Info (with Password) -> confirm.
	if err := view.RightClick(hostCard.Bounds.X+80, hostCard.Bounds.Y+hostCard.Bounds.Height/2); err != nil {
		t.Fatal(err)
	}
	if err := view.Click(center(menuRow(state.messages.Connect))); err != nil {
		t.Fatal(err)
	}
	workspace := state.deck.ActiveWorkspace()
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	tabHit, ok := hitByIDSnapshot(view.Snapshot().Hits, hitTabList.At(int(workspace)))
	if !ok {
		t.Fatal("session tab hit not found")
	}
	if err := view.RightClick(center(tabHit)); err != nil {
		t.Fatal(err)
	}
	if !state.tabMenu.open {
		t.Fatal("session tab context menu did not open")
	}
	credRow = menuRow(state.messages.CopyConnectionInfoWithPassword)
	if credRow.Disabled {
		t.Fatalf("tab menu row disabled: %+v", credRow)
	}
	if dir != "" {
		if err := view.Screenshot(filepath.Join(dir, "tab-menu-copy-info.png")); err != nil {
			t.Fatal(err)
		}
	}
	clip.text = ""
	if err := view.Click(center(credRow)); err != nil {
		t.Fatal(err)
	}
	if err := view.Rest(); err != nil {
		t.Fatal(err)
	}
	confirmBtn, ok = hitByIDSnapshot(view.Snapshot().Hits, hitCopyCredentialConfirmOK)
	if !ok {
		t.Fatal("tab credential confirmation button missing")
	}
	if err := view.Click(center(confirmBtn)); err != nil {
		t.Fatal(err)
	}
	if state.tabMenu.open || state.modal != modalNone || !strings.Contains(clip.text, "Prod@2026!") {
		t.Fatalf("tab menu copy with password: open=%v modal=%v copied=%q", state.tabMenu.open, state.modal, clip.text)
	}
}
