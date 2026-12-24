package workbench

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
)

func TestThemeButtonThreeStateCycleBuiltIn(t *testing.T) {
	options := freshOptions(t)
	options.SystemAppearance = func() app.Appearance { return app.AppearanceLight }
	state := newTestState(t, options)

	if state.appearanceMode != appearancePinnedDark {
		t.Fatalf("initial mode = %v, want pinned dark", state.appearanceMode)
	}
	if tool := state.windowDockTool(toolbarSpec{id: hitTheme}); tool.icon != iconSun {
		t.Fatalf("dark icon = %v, want iconSun", tool.icon)
	}

	state.Click(hitTheme)
	if state.appearanceMode != appearancePinnedLight || state.appearance != appearanceLight {
		t.Fatalf("after 1st click: mode=%v appearance=%v, want pinned light", state.appearanceMode, state.appearance)
	}
	if tool := state.windowDockTool(toolbarSpec{id: hitTheme}); tool.icon != iconDesktop {
		t.Fatalf("light icon = %v, want iconDesktop", tool.icon)
	}

	state.Click(hitTheme)
	if state.appearanceMode != appearanceFollowSystem || state.appearance != appearanceLight {
		t.Fatalf("after 2nd click: mode=%v appearance=%v, want follow system (light)", state.appearanceMode, state.appearance)
	}
	if tool := state.windowDockTool(toolbarSpec{id: hitTheme}); tool.icon != iconMoon {
		t.Fatalf("system icon = %v, want iconMoon", tool.icon)
	}

	state.Click(hitTheme)
	if state.appearanceMode != appearancePinnedDark || state.appearance != appearanceDark {
		t.Fatalf("after 3rd click: mode=%v appearance=%v, want pinned dark", state.appearanceMode, state.appearance)
	}
}

func TestThemeButtonThreeStateCycleCustom(t *testing.T) {
	systemLook := app.AppearanceDark
	var watchCallback func()
	options := freshOptions(t)
	options.SystemAppearance = func() app.Appearance { return systemLook }
	options.WatchSystemAppearance = func(cb func()) func() {
		watchCallback = cb
		return func() {}
	}
	state := newTestState(t, options)

	state.chooseAppearanceMode(appearanceCustom)
	state.setApplicationColor("workspace", gfx.RGB(0x11, 0x22, 0x33))
	if state.applicationTheme.customMode() != customModeDark {
		t.Fatalf("initial custom mode = %v, want dark", state.applicationTheme.customMode())
	}

	// 1st click: custom dark -> custom light (must stay in appearanceCustom!)
	state.Click(hitTheme)
	if state.appearanceMode != appearanceCustom {
		t.Fatalf("left custom mode: %v", state.appearanceMode)
	}
	if state.applicationTheme.customMode() != customModeLight || state.appearance != appearanceLight {
		t.Fatalf("after 1st click: customMode=%v appearance=%v", state.applicationTheme.customMode(), state.appearance)
	}
	state.setApplicationColor("workspace", gfx.RGB(0xF1, 0xF2, 0xF3))

	// 2nd click: custom light -> custom system
	state.Click(hitTheme)
	if state.appearanceMode != appearanceCustom || state.applicationTheme.customMode() != customModeSystem {
		t.Fatalf("after 2nd click: mode=%v customMode=%v", state.appearanceMode, state.applicationTheme.customMode())
	}
	// System is currently dark, so custom dark palette should be active.
	if got := applicationColorHex(state.pal.workspace); got != "#112233" {
		t.Fatalf("workspace in custom system (OS dark) = %s, want #112233", got)
	}
	if state.terminalSchemeAppearance() != appearanceDark {
		t.Fatalf("terminalSchemeAppearance = %v, want dark", state.terminalSchemeAppearance())
	}

	// OS switches to light: custom system must react and activate custom light palette.
	systemLook = app.AppearanceLight
	if watchCallback != nil {
		watchCallback()
	} else {
		state.systemAppearanceChanged()
	}
	if state.appearance != appearanceLight {
		t.Fatalf("appearance after OS light = %v, want light", state.appearance)
	}
	if got := applicationColorHex(state.pal.workspace); got != "#F1F2F3" {
		t.Fatalf("workspace in custom system (OS light) = %s, want #F1F2F3", got)
	}
	if state.terminalSchemeAppearance() != appearanceLight {
		t.Fatalf("terminalSchemeAppearance = %v, want light", state.terminalSchemeAppearance())
	}

	// 3rd click: custom system -> custom dark
	state.Click(hitTheme)
	if state.appearanceMode != appearanceCustom || state.applicationTheme.customMode() != customModeDark {
		t.Fatalf("after 3rd click: mode=%v customMode=%v", state.appearanceMode, state.applicationTheme.customMode())
	}
	if got := applicationColorHex(state.pal.workspace); got != "#112233" {
		t.Fatalf("workspace back in custom dark = %s, want #112233", got)
	}
}

// TestColorEditorEditsThePaletteNotInUse edits the dark palette while the
// custom light one is in use: the mode and the light palette stay, the dark
// palette starts from its seed, the editor opens on the palette in use and
// shows the one it edits, and its reset touches that palette alone.
func TestColorEditorEditsThePaletteNotInUse(t *testing.T) {
	state := newTestState(t, freshOptions(t))
	state.chooseAppearanceMode(appearancePinnedLight)
	state.chooseAppearanceMode(appearanceCustom)
	if state.applicationTheme.customMode() != customModeLight || state.applicationTheme.hasVariantColors(appearanceDark) {
		t.Fatalf("start: customMode=%v, dark seeded=%v", state.applicationTheme.customMode(), state.applicationTheme.hasVariantColors(appearanceDark))
	}
	lightWorkspace := applicationColorHex(state.pal.workspace)
	seedSurface := applicationColorHex(state.applicationEditPalette(appearanceDark).surface)

	state.setApplicationColorFor(appearanceDark, "workspace", gfx.RGB(0x10, 0x20, 0x30))
	if state.applicationTheme.customMode() != customModeLight || state.appearance != appearanceLight {
		t.Fatalf("editing dark changed the mode: customMode=%v appearance=%v", state.applicationTheme.customMode(), state.appearance)
	}
	if got := applicationColorHex(state.pal.workspace); got != lightWorkspace {
		t.Fatalf("light workspace = %s, want %s", got, lightWorkspace)
	}
	dark := state.applicationEditPalette(appearanceDark)
	if got := applicationColorHex(dark.workspace); got != "#102030" {
		t.Fatalf("dark workspace = %s, want #102030", got)
	}
	if got := applicationColorHex(dark.surface); got != seedSurface {
		t.Fatalf("dark surface = %s, want the seed's %s", got, seedSurface)
	}

	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAppearance)
	size := gfx.Size{Width: 1280, Height: 2400}
	paint := func() []string {
		var canvas gfx.Canvas
		state.Paint(&canvas, size)
		var texts []string
		for _, text := range canvas.Texts() {
			texts = append(texts, text.Value)
		}
		return texts
	}
	paint()
	clickInEventPass(t, state, size, hitApplicationThemeColors)
	ctl := &state.applicationThemeUI
	if !ctl.colorsOpen || ctl.colorsLook != appearanceLight {
		t.Fatalf("expanded: open=%v look=%v, want open on the light palette in use", ctl.colorsOpen, ctl.colorsLook)
	}
	if texts := paint(); hasText(texts, "#102030") || !hasText(texts, lightWorkspace) {
		t.Fatal("the editor does not open on the light palette in use")
	}
	ctl.colorsLook = appearanceDark
	if texts := paint(); !hasText(texts, "#102030") {
		t.Fatal("the editor does not show the dark palette it edits")
	}

	clickInEventPass(t, state, size, hitApplicationThemeReset)
	if got := applicationColorHex(state.applicationEditPalette(appearanceDark).workspace); got == "#102030" {
		t.Fatal("reset kept the dark edit")
	}
	if got := applicationColorHex(state.pal.workspace); got != lightWorkspace {
		t.Fatalf("light workspace after resetting dark = %s, want %s", got, lightWorkspace)
	}
}

func TestLegacyApplicationThemeMigratesToPairedVariant(t *testing.T) {
	options := freshOptions(t)
	options.StatePath = filepath.Join(filepath.Dir(options.KnownHostsPath), "config.db")
	opacity := 85
	saveReleaseState(t, options.StatePath, savedState{
		Version: stateFileVersion,
		Theme:   "custom",
		ApplicationTheme: &applicationTheme{
			Base:       "light",
			BaseColors: map[string]string{"workspace": "#ECEFF4"},
			Colors:     map[string]string{"workspace": "#FAF4ED", "accent": "#B4637A"},
			Opacity:    &opacity,
		},
	})

	state := newTestState(t, options)
	if state.appearanceMode != appearanceCustom {
		t.Fatalf("appearanceMode = %v, want custom", state.appearanceMode)
	}
	if state.applicationTheme.customMode() != customModeLight {
		t.Fatalf("migrated customMode = %v, want light", state.applicationTheme.customMode())
	}
	if state.applicationTheme.Light == nil || state.applicationTheme.Light.Colors["accent"] != "#B4637A" {
		t.Fatalf("migrated light variant = %+v", state.applicationTheme.Light)
	}
	if state.applicationOpacity() != 85 {
		t.Fatalf("migrated opacity = %d, want 85", state.applicationOpacity())
	}
	if state.applicationTheme.Base != "" || len(state.applicationTheme.Colors) != 0 || state.applicationTheme.Opacity != nil {
		t.Fatalf("legacy fields were not cleared: %+v", state.applicationTheme)
	}
}

func TestThemeCodeNormalization(t *testing.T) {
	cases := []struct {
		input   string
		want    string
		wantErr bool
	}{
		{" nord ", "nord", false},
		{"Tokyo-Night", "tokyo-night", false},
		{"", "", true},
		{"   ", "", true},
		{"../secret", "", true},
		{"nord/dark", "", true},
		{"-leading", "", true},
		{"bad_code", "", true},
		{strings.Repeat("a", 65), "", true},
	}
	for _, tc := range cases {
		got, err := normalizeThemeCode(tc.input)
		if (err != nil) != tc.wantErr {
			t.Errorf("normalizeThemeCode(%q) err=%v, wantErr=%v", tc.input, err, tc.wantErr)
			continue
		}
		if got != tc.want {
			t.Errorf("normalizeThemeCode(%q) = %q, want %q", tc.input, got, tc.want)
		}
	}
}

func TestImportThemeByCodeAndFineTune(t *testing.T) {
	validPayload := `{
		"schemaVersion": 1,
		"code": "nord",
		"name": {"en": "Nord", "zh": "北欧极光 Nord"},
		"description": {"en": "Arctic palette", "zh": "极光配色"},
		"dark": {
			"colors": {
				"shell": "#242933",
				"workspace": "#2E3440",
				"surface": "#3B4252",
				"text": "#ECEFF4",
				"muted": "#A5B1C2",
				"accent": "#88C0D0",
				"border": "#434C5E"
			}
		},
		"light": {
			"colors": {
				"shell": "#E5E9F0",
				"workspace": "#ECEFF4",
				"surface": "#F8FAFC",
				"text": "#2E3440",
				"muted": "#5E6B80",
				"accent": "#5E81AC",
				"border": "#D8DEE9"
			}
		}
	}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/themes/nord.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(validPayload))
		case "/themes/broken.json":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"schemaVersion":1,"code":"broken","dark":{"colors":{"shell":"not-a-color"}}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	options := freshOptions(t)
	options.ThemeRegistryURL = server.URL + "/themes"
	options.ThemeHTTPClient = server.Client()
	state := newTestState(t, options)
	state.chooseAppearanceMode(appearanceCustom)

	waitImport := func() {
		t.Helper()
		deadline := time.Now().Add(3 * time.Second)
		for time.Now().Before(deadline) {
			state.Wake()
			if !state.applicationThemeUI.importing {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatal("timed out waiting for theme import")
	}

	// 1. Successful import injects both dark and light palettes.
	state.importThemeByCode("  Nord ", false)
	waitImport()
	if state.applicationThemeUI.importError != "" {
		t.Fatalf("unexpected import error: %s", state.applicationThemeUI.importError)
	}
	if state.applicationTheme.TemplateID != "nord" {
		t.Fatalf("TemplateID = %q, want nord", state.applicationTheme.TemplateID)
	}
	if got := applicationColorHex(state.pal.workspace); got != "#2E3440" {
		t.Fatalf("imported dark workspace = %s, want #2E3440", got)
	}

	// Switch to custom light via top-right toggle and verify imported light colors.
	state.Click(hitTheme)
	if got := applicationColorHex(state.pal.workspace); got != "#ECEFF4" {
		t.Fatalf("imported light workspace = %s, want #ECEFF4", got)
	}
	if got := applicationColorHex(state.pal.accent); got != "#5E81AC" {
		t.Fatalf("imported light accent = %s, want #5E81AC", got)
	}

	// Fine-tune accent in light mode, verify persistence across restart, then reset restores template base.
	state.setApplicationColor("accent", gfx.RGB(0xD0, 0x87, 0x70))
	restarted := newTestState(t, options)
	if restarted.appearanceMode != appearanceCustom || restarted.applicationTheme.customMode() != customModeLight {
		t.Fatalf("after restart: mode=%v customMode=%v", restarted.appearanceMode, restarted.applicationTheme.customMode())
	}
	if got := applicationColorHex(restarted.pal.accent); got != "#D08770" {
		t.Fatalf("fine-tuned light accent after restart = %s, want #D08770", got)
	}
	restarted.resetApplicationColors()
	if got := applicationColorHex(restarted.pal.accent); got != "#5E81AC" {
		t.Fatalf("light accent after reset = %s, want template base #5E81AC", got)
	}

	// 2. 404 keeps existing imported theme intact and surfaces an error.
	state.importThemeByCode("missing", false)
	waitImport()
	if state.applicationThemeUI.importError == "" {
		t.Fatal("expected error for missing theme code")
	}
	if state.applicationTheme.TemplateID != "nord" {
		t.Fatalf("missing code overwrote TemplateID: %q", state.applicationTheme.TemplateID)
	}

	// 3. Invalid payload keeps existing theme intact and surfaces payload error.
	state.importThemeByCode("broken", false)
	waitImport()
	if state.applicationThemeUI.importError != state.messages.Themes.ThemeCodePayloadInvalid {
		t.Fatalf("broken error = %q, want %q", state.applicationThemeUI.importError, state.messages.Themes.ThemeCodePayloadInvalid)
	}
	if state.applicationTheme.TemplateID != "nord" {
		t.Fatalf("broken payload overwrote TemplateID: %q", state.applicationTheme.TemplateID)
	}
}

func TestImportThemeByCodeKeepsALaterAppearanceChoice(t *testing.T) {
	release := make(chan struct{})
	releaseOnce := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"schemaVersion": 1, "code": "nord",
			"dark": {"colors": {"shell": "#242933", "workspace": "#2E3440", "surface": "#3B4252", "text": "#ECEFF4", "muted": "#A5B1C2", "accent": "#88C0D0", "border": "#434C5E"}},
			"light": {"colors": {"shell": "#E5E9F0", "workspace": "#ECEFF4", "surface": "#F8FAFC", "text": "#2E3440", "muted": "#5E6B80", "accent": "#5E81AC", "border": "#D8DEE9"}}}`))
	}))
	defer server.Close()
	defer releaseOnce()

	options := freshOptions(t)
	options.ThemeRegistryURL = server.URL + "/themes"
	options.ThemeHTTPClient = server.Client()
	state := newTestState(t, options)
	state.chooseAppearanceMode(appearanceCustom)

	state.importThemeByCode("nord", false)
	state.chooseAppearanceMode(appearancePinnedDark)
	releaseOnce()
	waitFor(t, state, func() bool { return !state.applicationThemeUI.importing })

	if state.appearanceMode != appearancePinnedDark {
		t.Fatalf("appearanceMode = %v after the import landed, want pinned dark", state.appearanceMode)
	}
	if state.applicationTheme.TemplateID == "nord" {
		t.Fatal("an import that landed after leaving Custom applied its template")
	}
	if status := state.applicationThemeUI.importStatus; status != "" {
		t.Fatalf("importStatus = %q, want it cleared", status)
	}
}

func TestWebsiteThemeCatalogMatchesClientSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "website", "data", "themes.json"))
	if err != nil {
		t.Fatalf("read website/data/themes.json: %v", err)
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		t.Fatalf("unmarshal themes.json: %v", err)
	}
	if len(items) == 0 {
		t.Fatal("website/data/themes.json is empty")
	}
	for index, item := range items {
		tpl, dark, light, err := parseThemeTemplate(item, "")
		if err != nil {
			t.Fatalf("theme[%d] rejected by client parser: %v", index, err)
		}
		if _, err := normalizeThemeCode(tpl.Code); err != nil {
			t.Fatalf("theme[%d] invalid code %q: %v", index, tpl.Code, err)
		}
		if len(dark.BaseColors) < applicationPrimaryColors || len(light.BaseColors) < applicationPrimaryColors {
			t.Fatalf("theme %q missing colors", tpl.Code)
		}
	}
}
