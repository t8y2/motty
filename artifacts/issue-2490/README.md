# Workspace layout presets: issue 2490

Issue: https://github.com/t8y2/motty/issues/2490
Captured: 2026-12-07 on macOS arm64.

These are unedited screenshots of real native Motty development windows,
captured through Computer Use. Both windows are 960×657 and run the same
workspace with four real local PTYs: the default zsh, explicit zsh, bash and sh.
The profiles are disposable `MOTTY_DATA_DIR` directories. Shell startup commands
clear the terminals and print the verification labels visible in the captures.
Both captures show all four terminals connected and the one-column preset selected.

| Before | After |
| --- | --- |
| ![Host cards obscure the second row of presets](layout-before.jpg) | ![All six layout presets are visible above the host cards](layout-after.jpg) |

The before executable uses Motty base
`a5d387376a8dc89b9eb998aebdd2b389546635cf`. The after executable uses the same
base with this fix. Both are built with `-tags vivahead,dev` and run without
`VIVA_HEADLESS`, opening native windows. The before build restores only
`internal/workbench/workspace_arrangement_ui.go` from the base through a Go
build overlay; the working tree is not reverted. Both use the CI-pinned Viva
revision `315b76a7aae4cb3c5703c2c3c2dd817c86aa0b35`.

To reach the captured state, open a workspace containing four local terminals,
open **布局** in its header, and select **1 列**. Before the fix, the strip height
is calculated for 640 pixels but its actual content width is 638 after borders.
The presets wrap into a second row that is covered by the host cards. After the
fix, the measured and rendered content widths agree and all six presets fit.

## Validation

- `VIVA_HEADLESS=1 go test -tags vivahead ./internal/workbench -run '^TestWorkspace' -count=1`: 218 tests passed.
- `VIVA_HEADLESS=1 go vet -tags vivahead ./internal/workbench`: passed.
- The new visibility test fails against the before build at widths 664, 689,
  690, 691, 700, 768 and 1400, reporting preset/card overlap.
- The regression tests cover widths 360–1400, including both sides of the new
  wrapping boundary. Headless interaction tests click every preset at widths 680
  and 1400 and verify that sessions are preserved without reconnecting.
- Both native application builds succeed; formatting and `git diff --check` pass.

The full workbench suite does not pass on this checkout: it reports the failures
below and reaches the default ten-minute timeout during
`TestSFTPHistorySidebarNarrowVisual`. The same nine failing test functions were
rerun with the before-build production UI, and all reproduce the same failures:

- `TestASaveThatCannotBeSentIsReportedAndItsCopyIsKept`
- `TestExternalEditRetriesAFailedSaveWithoutAnotherEdit`
- `TestDocumentAndComparisonWindowsUseTheContentTitlebar`
- `TestHostTestResultIsHiddenOnceTheFormChanges`
- `TestSameSavedHostNoticesEveryField`
- `TestEverySavedStateFieldIsSharedOrKeptOnThisDevice`
- `TestReconnectCountdownIsFullyVisible` (en and zh-TW)
- `TestRemoteToolsLoadingPlaceholderKeepsItsOldGeometry`
- `TestSFTPBrowseIntegratesWithIndependentFiltersAndHeaderMenus`
