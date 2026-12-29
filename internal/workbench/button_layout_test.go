package workbench

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/ai/risk"
	"motty/internal/i18n"
	"motty/internal/sessionimport"
)

// Check the painted label, including its clip, not the width the page requested.
// A button can have a perfectly good hit rectangle and still crop both ends of
// its text. Limit layout diagnostics to the controls under test (scroll views
// elsewhere in the frame may deliberately show only part of their content).
func checkButtonLabels(t *testing.T, driver *app.Driver, bounds gfx.Rect, buttons ...gfx.Hit) {
	t.Helper()
	frame := driver.Snapshot()
	problems := headless.CheckLayout(frame)
	for i, button := range buttons {
		if !rectContains(bounds, button.Bounds) {
			t.Errorf("%q at %v outside %v", button.Label, button.Bounds, bounds)
		}
		for _, other := range buttons[:i] {
			if rectsOverlap(button.Bounds, other.Bounds) {
				t.Errorf("%q overlaps %q", button.Label, other.Label)
			}
		}
		found := false
		for _, text := range frame.Texts {
			if text.Value == button.Label && rectsOverlap(button.Bounds, text.Bounds) &&
				(!text.HasClip || rectsOverlap(button.Bounds, text.ClipOf)) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("no full label %q painted in %v", button.Label, button.Bounds)
		}
		for _, problem := range problems {
			if rectsOverlap(button.Bounds, problem.Bounds) {
				t.Errorf("%q: %s %q %s", button.Label, problem.Kind, problem.Text, problem.Detail)
			}
		}
	}
}

func TestLocalizedButtonLayout(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
		for _, size := range []interfaceTextSize{interfaceTextSizeMin, interfaceTextSizeDefault, interfaceTextSizeMax} {
			t.Run(fmt.Sprintf("%s/%d", lang, size), func(t *testing.T) {
				state, _ := panelState(t, nil)
				state.setLanguage(lang)
				defer state.setInterfaceTextSize(state.interfaceTextSize)
				state.setInterfaceTextSize(size)
				state.setAIPanelOpen(true)
				driver := paneDriver(t, state, panelWide)
				paint := func() {
					t.Helper()
					if err := driver.Paint(); err != nil {
						t.Fatal(err)
					}
				}
				// Model setup and CLI sign-in share the card (#3606).
				for _, width := range []float32{aiPanelMin, aiPanelWidth, 480} {
					state.ai.panelWidth = width
					for _, login := range []string{"", "cli"} {
						state.ai.needLogin = login
						paint()
						card := paintedHit(t, driver, hitAISetup)
						checkButtonLabels(t, driver, state.ai.panel.rect, card)
					}
				}
				state.ai.needLogin = ""
				withModel(t, state)
				// A pending second question must yield space to both actions (#2502).
				first := approvalFixture(state, risk.Medium, false)
				for _, width := range []float32{aiPanelMin, aiPanelWidth} {
					state.ai.panelWidth = width
					for _, escalation := range []bool{false, true} {
						first.escalation = escalation
						state.ai.approvals = state.ai.approvals[:1]
						for queued := 1; queued <= 2; queued++ {
							if queued == 2 {
								approvalFixture(state, risk.Medium, false)
							}
							paint()
							checkButtonLabels(t, driver, state.ai.panel.rect, paintedHit(t, driver, hitAIDecline), paintedHit(t, driver, hitAIApprove))
						}
					}
				}
				// Losing the login during approval adds the setup card above
				// the question. Both actions and the composer must stay usable.
				state.ai.needLogin = "cli"
				state.ai.panelWidth = aiPanelMin
				state.ai.composerHeight = panelWide.Height
				paint()
				checkButtonLabels(t, driver, state.ai.panel.rect, paintedHit(t, driver, hitAISetup),
					paintedHit(t, driver, hitAIDecline), paintedHit(t, driver, hitAIApprove))
				if !rectContains(state.ai.panel.rect, state.ai.panel.composer) {
					t.Errorf("composer %v outside %v", state.ai.panel.composer, state.ai.panel.rect)
				}
			})
		}
	}
}

// Check the same constraint in dialogs that used fixed widths or equal shares
// even when one of the translated actions was much longer than its neighbors.
func TestLocalizedDialogButtons(t *testing.T) {
	for _, lang := range []i18n.Language{i18n.English, i18n.Chinese, i18n.TraditionalChinese, i18n.Russian} {
		t.Run(lang.String(), func(t *testing.T) {
			state := newTestState(t, testOptions(t))
			state.setLanguage(lang)
			defer state.setInterfaceTextSize(state.interfaceTextSize)
			state.setInterfaceTextSize(interfaceTextSizeMax)
			driver := modalEventDriverSize(t, state, 1000, 1200)
			paint := func() {
				t.Helper()
				if err := driver.Paint(); err != nil {
					t.Fatal(err)
				}
			}
			state.openHostDialog()
			state.editor.otpSaved = true
			state.Click(hitDialogOTPSection)
			for _, remove := range []bool{false, true} {
				state.editor.otpRemove = remove
				paint()
				checkButtonLabels(t, driver, state.editor.form.viewport, paintedHit(t, driver, hitDialogOTPScan),
					paintedHit(t, driver, hitDialogOTPPaste), paintedHit(t, driver, hitDialogOTPRemove))
			}
			state.editor.setProtocol(protocolRDP)
			state.editor.otpSaved = true
			state.editor.appendTOTP = true
			for _, remove := range []bool{false, true} {
				state.editor.otpRemove = remove
				paint()
				checkButtonLabels(t, driver, state.editor.form.viewport, paintedHit(t, driver, hitDialogOTPScan),
					paintedHit(t, driver, hitDialogOTPPaste), paintedHit(t, driver, hitDialogOTPRemove))
			}
			state.editor.setProtocol(protocolADB)
			for _, scanning := range []bool{false, true} {
				state.editor.adbScanning = scanning
				paint()
				checkButtonLabels(t, driver, state.editor.form.viewport, paintedHit(t, driver, hitDialogADBDetect))
			}
			state.modal = modalImportSessions
			paint()
			checkButtonLabels(t, driver, driver.Frame(), driverHit(t, driver, importClientName(sessionimport.RDM), gfx.RoleButton))
			state.modal = modalNone
			state.openSnippetPicker()
			paint()
			checkButtonLabels(t, driver, driver.Frame(), paintedHit(t, driver, hitSnippetSendButton))
			state.modal = modalNone
			state.Click(hitSettings)
			state.selectSettingsCategory(settingsTerminal)
			state.openSchemeBrowser()
			paint()
			if err := driver.Advance(time.Second); err != nil {
				t.Fatal(err)
			}
			checkButtonLabels(t, driver, state.scheme.body, driverHit(t, driver, state.messages.Themes.CommunityDark, gfx.RoleButton),
				driverHit(t, driver, state.messages.Themes.CommunityLight, gfx.RoleButton))
		})
	}
}

func TestLocalizedNarrowAssistant(t *testing.T) {
	state := newTestState(t, testOptions(t))
	state.setLanguage(i18n.English)
	defer state.setInterfaceTextSize(state.interfaceTextSize)
	state.setInterfaceTextSize(interfaceTextSizeMax)
	state.ai.panelWidth = aiPanelMin
	state.setAIPanelOpen(true)
	driver := modalEventDriverSize(t, state, 1400, 900)
	if err := driver.Advance(time.Second); err != nil {
		t.Fatal(err)
	}
	panel := &state.ai.panel
	checkButtonLabels(t, driver, panel.rect, paintedHit(t, driver, hitAISetup))
	frame := driver.Snapshot()
	for _, problem := range headless.CheckLayout(frame) {
		if rectsOverlap(problem.Bounds, panel.rect) {
			t.Errorf("%s %q %s", problem.Kind, problem.Text, problem.Detail)
		}
	}
	// Join wrapped lines so this checks the complete copy independently of
	// where the platform's font breaks a line.
	var lines []string
	for _, text := range frame.Texts {
		if rectsOverlap(text.Bounds, panel.rect) {
			lines = append(lines, text.Value)
		}
	}
	title, hint, examples := state.aiEmptyTexts()
	painted := strings.Join(strings.Fields(strings.Join(lines, " ")), " ")
	for _, want := range append(examples[:], title, hint, state.messages.AIPanel.SetupSummary, state.messages.AIPanel.TargetChoose) {
		if !strings.Contains(painted, want) {
			t.Errorf("missing %q in %q", want, painted)
		}
	}
	if err := driver.Resize(1400, 600); err != nil {
		t.Fatal(err)
	}
	if !rectContains(panel.rect, panel.composer) {
		t.Fatalf("composer %v outside short panel %v", panel.composer, panel.rect)
	}
	// Depending on the font the examples may already fit without scrolling.
	if panel.emptyScroll != nil {
		state.aiPanelScrollBy(panel.emptyScroll.Max())
	}
	if err := driver.Paint(); err != nil {
		t.Fatal(err)
	}
	last := paintedHit(t, driver, hitAIExamples.At(aiExamples-1))
	if !rectContains(panel.list, last.Bounds) {
		t.Fatalf("last example %v outside %v after scrolling", last.Bounds, panel.list)
	}
}

func TestLocalizedWorkspaceHeader(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.setLanguage(i18n.English)
	launchTemporaryWorkspace(t, state, 0, 1)
	driver := paneDriver(t, state, panelWide)
	checkButtonLabels(t, driver, state.workspaceHeaderPlan.bounds, paintedHit(t, driver, hitWorkspaceHeaderSave), paintedHit(t, driver, hitWorkspaceHeaderLayout))
}
