package workbench

import (
	"fmt"
	"testing"

	"github.com/vivaui/viva/gfx"

	"motty/internal/ai/store"
)

func providerDialogHit(hits []gfx.Hit, id gfx.ID) (gfx.Hit, bool) {
	for _, h := range hits {
		if h.ID == id && !h.IsLabel && !h.Backdrop {
			return h, true
		}
	}
	return gfx.Hit{}, false
}

func providerDialogButton(hits []gfx.Hit, label string) (gfx.Hit, bool) {
	for _, h := range hits {
		if h.Role == gfx.RoleButton && h.Label == label && !h.IsLabel && !h.Backdrop {
			return h, true
		}
	}
	return gfx.Hit{}, false
}

// TestAIProviderFormScrollsWithoutOverlappingFooter verifies that at both the
// previous (960x620) and current (720x465) minimum window sizes, the Add and
// Edit Provider dialogs clip and scroll their form body above the footer
// buttons instead of letting the last rows overflow behind Cancel/Add/Save
// (issue #4142).
func TestAIProviderFormScrollsWithoutOverlappingFooter(t *testing.T) {
	sizes := []gfx.Size{
		{Width: 960, Height: 620},
		{Width: MinimumWindowWidth, Height: MinimumWindowHeight},
	}
	for _, edit := range []bool{false, true} {
		for _, size := range sizes {
			name := fmt.Sprintf("add_%dx%d", int(size.Width), int(size.Height))
			if edit {
				name = fmt.Sprintf("edit_%dx%d", int(size.Width), int(size.Height))
			}
			t.Run(name, func(t *testing.T) {
				state, _ := panelState(t, quietModel{})
				db, err := state.aiStore()
				if err != nil {
					t.Fatal(err)
				}
				if edit {
					if err := db.SaveProvider(store.Provider{
						ID:      "p1",
						Name:    "Test",
						Kind:    store.KindOpenAI,
						Enabled: true,
					}); err != nil {
						t.Fatal(err)
					}
					state.reloadAI()
				}
				state.Click(hitSettings)
				state.selectSettingsCategory(settingsAssistant)
				if edit {
					state.aiOpenProviderForm("p1")
				} else {
					state.aiOpenProviderForm("")
				}
				driver := wheelDriver(t, state, size)
				hits := driver.Snapshot().Hits

				cancelHit, ok := providerDialogButton(hits, state.messages.Cancel)
				if !ok {
					t.Fatalf("cancel button not found at %v", size)
				}
				if keyHit, ok := providerDialogHit(hits, hitAISetFormKey); ok {
					if keyHit.Bounds.Y+keyHit.Bounds.Height > cancelHit.Bounds.Y {
						t.Fatalf("API key field %v overlaps footer button %v at %v", keyHit.Bounds, cancelHit.Bounds, size)
					}
				}

				// Scrolling down inside the form body brings the API key field
				// into view strictly above the footer buttons.
				nameHit, ok := providerDialogHit(hits, hitAISetFormName)
				if !ok {
					t.Fatalf("name field not found at %v", size)
				}
				if err := driver.Scroll(gfx.ScrollEvent{
					X: nameHit.Bounds.X + 20, Y: nameHit.Bounds.Y + 10,
					DeltaY: 600, Precise: true,
				}); err != nil {
					t.Fatal(err)
				}
				afterHits := driver.Snapshot().Hits
				cancelAfter, ok := providerDialogButton(afterHits, state.messages.Cancel)
				if !ok {
					t.Fatalf("cancel button not found after scroll at %v", size)
				}
				keyAfter, ok := providerDialogHit(afterHits, hitAISetFormKey)
				if !ok {
					t.Fatalf("API key field not visible after scrolling to bottom at %v", size)
				}
				if keyAfter.Bounds.Y+keyAfter.Bounds.Height > cancelAfter.Bounds.Y {
					t.Fatalf("after scroll, API key field %v overlaps footer button %v at %v", keyAfter.Bounds, cancelAfter.Bounds, size)
				}
			})
		}
	}
}
