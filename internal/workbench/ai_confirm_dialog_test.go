package workbench

import (
	"fmt"
	"strings"
	"testing"
	"unicode"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"motty/internal/i18n"
)

func TestMCPAllowAllConfirmationShowsCompleteText(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.Russian, i18n.English, i18n.Chinese, i18n.TraditionalChinese} {
		for _, size := range []interfaceTextSize{interfaceTextSizeDefault, interfaceTextSizeMax} {
			for _, tc := range []struct {
				name   string
				kind   aiDialogKind
				notice bool
			}{
				{"http", aiDialogMCPAllowAll, false},
				{"http-with-notice", aiDialogMCPAllowAll, true},
				{"stdio", aiDialogAgentAllowAll, false},
				{"stdio-with-notice", aiDialogAgentAllowAll, true},
				{"cli-confirm", aiDialogCLIConfirm, false},
			} {
				t.Run(fmt.Sprintf("%s/%s/%d", tc.name, lang, size), func(t *testing.T) {
					state := newTestState(t, testOptions(t))
					state.setLanguage(lang)
					defer state.setInterfaceTextSize(state.interfaceTextSize)
					state.setInterfaceTextSize(size)
					state.activeSection = sectionSettings
					state.settingsCategory = settingsMCP
					state.modal = modalNone
					state.ai.cfg.dialog = tc.kind
					if tc.notice {
						state.ai.cfg.notice = state.messages.ActionFeedback.SaveFailed
					}
					title, wantBody, action := state.aiConfirmTexts()

					viewport := gfx.Rect{Width: 820, Height: 580}
					driver := modalEventDriverSize(t, state, 820, 580)
					if err := driver.Paint(); err != nil {
						t.Fatal(err)
					}
					frame := driver.Snapshot()
					cancel, confirm := confirmDialogButtons(t, frame, state.messages.Cancel, action)
					checkDialogButton(t, frame, viewport, cancel)
					checkDialogButton(t, frame, viewport, confirm)
					if rectsOverlap(cancel.Bounds, confirm.Bounds) {
						t.Fatalf("dialog buttons overlap: cancel=%v confirm=%v", cancel.Bounds, confirm.Bounds)
					}

					var titleBounds gfx.Rect
					for _, text := range frame.Texts {
						if text.Layer == dialogLayer && text.Value == title {
							titleBounds = text.Bounds
							break
						}
					}
					if titleBounds.Width == 0 {
						t.Fatalf("dialog title %q not painted on dialog layer", title)
					}

					var lines []string
					maxBottom := titleBounds.Y + titleBounds.Height
					for _, text := range frame.Texts {
						if text.Layer != dialogLayer {
							continue
						}
						if text.Bounds.Y <= titleBounds.Y || text.Bounds.Y >= cancel.Bounds.Y {
							continue
						}
						if text.Value == title || text.Value == cancel.Label || text.Value == confirm.Label {
							continue
						}
						if text.HasClip && (text.Bounds.Y < text.ClipOf.Y-0.5 || text.Bounds.Y+text.Bounds.Height > text.ClipOf.Y+text.ClipOf.Height+0.5) {
							t.Fatalf("confirmation line clipped vertically: %q bounds=%v clip=%v", text.Value, text.Bounds, text.ClipOf)
						}
						if text.Bounds.Y+text.Bounds.Height > maxBottom {
							maxBottom = text.Bounds.Y + text.Bounds.Height
						}
						lines = append(lines, text.Value)
					}
					if maxBottom > cancel.Bounds.Y+0.5 {
						t.Fatalf("confirmation text (%v) overlaps footer (%v)", maxBottom, cancel.Bounds.Y)
					}
					got := stripSpaces(strings.Join(lines, ""))
					want := stripSpaces(wantBody)
					if strings.Contains(got, "…") && !strings.Contains(want, "…") {
						t.Fatalf("confirmation truncated with ellipsis: lines (%d): %q", len(lines), lines)
					}
					if got != want {
						t.Fatalf("confirmation text mismatch:\n got:  %q\n want: %q\n lines (%d): %q", got, want, len(lines), lines)
					}
				})
			}
		}
	}
}

func TestMCPAllowAllConfirmationScrollsAtMinimumHeight(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.Russian)
	defer state.setInterfaceTextSize(state.interfaceTextSize)
	state.setInterfaceTextSize(interfaceTextSizeMax)
	state.activeSection = sectionSettings
	state.settingsCategory = settingsMCP
	state.modal = modalNone
	state.ai.cfg.dialog = aiDialogMCPAllowAll
	state.ai.cfg.notice = strings.Repeat(state.messages.ActionFeedback.SaveFailed+" ", 4)
	title, wantBody, action := state.aiConfirmTexts()

	viewport := gfx.Rect{Width: MinimumWindowWidth, Height: MinimumWindowHeight}
	driver := modalEventDriverSize(t, state, MinimumWindowWidth, MinimumWindowHeight)
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	frame := driver.Snapshot()
	cancel, confirm := confirmDialogButtons(t, frame, state.messages.Cancel, action)
	checkDialogButton(t, frame, viewport, cancel)
	checkDialogButton(t, frame, viewport, confirm)

	var titleBounds gfx.Rect
	for _, text := range frame.Texts {
		if text.Layer == dialogLayer && text.Value == title {
			titleBounds = text.Bounds
			break
		}
	}
	if titleBounds.Width == 0 {
		t.Fatalf("dialog title %q not painted on dialog layer", title)
	}

	collect := func(snap app.Snapshot) (string, float32) {
		var lines []string
		var maxBottom float32
		for _, text := range snap.Texts {
			if text.Layer != dialogLayer || text.Bounds.Y <= titleBounds.Y || text.Bounds.Y >= cancel.Bounds.Y {
				continue
			}
			if text.Value == title || text.Value == cancel.Label || text.Value == confirm.Label {
				continue
			}
			if text.HasClip && (text.Bounds.Y+text.Bounds.Height <= text.ClipOf.Y || text.Bounds.Y >= text.ClipOf.Y+text.ClipOf.Height) {
				continue
			}
			if text.Bounds.Y+text.Bounds.Height > maxBottom {
				maxBottom = text.Bounds.Y + text.Bounds.Height
			}
			lines = append(lines, text.Value)
		}
		return stripSpaces(strings.Join(lines, "")), maxBottom
	}

	topText, topBottom := collect(frame)
	if topBottom > cancel.Bounds.Y+0.5 {
		t.Fatalf("body overflows into footer before scroll: bodyBottom=%.1f footerTop=%.1f", topBottom, cancel.Bounds.Y)
	}
	if frame.Focused != cancel.ID {
		t.Fatalf("initial focus = %v, want Cancel (%v)", frame.Focused, cancel.ID)
	}
	wantSuffix := stripSpaces(state.messages.ActionFeedback.SaveFailed)
	if err := driver.Key(gfx.KeyPageDown, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	paged := driver.Snapshot()
	pagedText, _ := collect(paged)
	if pagedText == topText || !strings.HasSuffix(pagedText, wantSuffix) {
		t.Fatalf("Page Down did not reveal the end of the warning: %q", pagedText)
	}
	if paged.Focused != cancel.ID {
		t.Fatalf("Page Down moved focus to %v, want Cancel (%v)", paged.Focused, cancel.ID)
	}
	if err := driver.Key(gfx.KeyPageUp, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if reset, _ := collect(driver.Snapshot()); reset != topText {
		t.Fatalf("Page Up did not return to the start of the warning: %q", reset)
	}
	if err := driver.Scroll(gfx.ScrollEvent{
		X: titleBounds.X + 40, Y: titleBounds.Y + titleBounds.Height + 40,
		DeltaY: 1200, Precise: true,
	}); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	bottomText, bottomMax := collect(driver.Snapshot())
	if bottomMax > cancel.Bounds.Y+0.5 {
		t.Fatalf("body overflows into footer after scroll: bodyBottom=%.1f footerTop=%.1f", bottomMax, cancel.Bounds.Y)
	}
	if !strings.HasSuffix(bottomText, wantSuffix) {
		t.Fatalf("scrolled body did not reach the end of notice:\n top=%q\n bottom=%q\n wantBody=%q", topText, bottomText, wantBody)
	}
	if strings.Contains(bottomText, "…") && !strings.Contains(wantBody, "…") {
		t.Fatalf("scrolled body contains ellipsis: %q", bottomText)
	}
	if err := driver.Key(gfx.KeyEscape, 0); err != nil {
		t.Fatal(err)
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	if state.ai.cfg.dialog != aiDialogNone {
		t.Fatal("Escape did not dismiss the confirmation")
	}
}

func confirmDialogButtons(t *testing.T, frame app.Snapshot, cancelLabel, confirmLabel string) (cancel, confirm gfx.Hit) {
	t.Helper()
	for _, hit := range frame.Hits {
		if hit.Role != gfx.RoleButton || hit.IsLabel || hit.Backdrop {
			continue
		}
		switch hit.Label {
		case cancelLabel:
			cancel = hit
		case confirmLabel:
			confirm = hit
		}
	}
	if cancel.Bounds.Width == 0 || confirm.Bounds.Width == 0 {
		t.Fatalf("dialog buttons missing: cancel=%v confirm=%v (hits=%d)", cancel, confirm, len(frame.Hits))
	}
	return cancel, confirm
}

func checkDialogButton(t *testing.T, frame app.Snapshot, viewport gfx.Rect, button gfx.Hit) {
	t.Helper()
	if !rectContains(viewport, button.Bounds) {
		t.Errorf("%q at %v outside %v", button.Label, button.Bounds, viewport)
	}
	for _, text := range frame.Texts {
		if text.Layer == dialogLayer && text.Value == button.Label && rectsOverlap(button.Bounds, text.Bounds) &&
			(!text.HasClip || rectsOverlap(button.Bounds, text.ClipOf)) {
			return
		}
	}
	t.Errorf("no full label %q painted on dialog layer in %v", button.Label, button.Bounds)
}

func stripSpaces(s string) string {
	var b strings.Builder
	for _, r := range s {
		if !unicode.IsSpace(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}
