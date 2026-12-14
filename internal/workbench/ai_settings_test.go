package workbench

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/style"
	"github.com/vivaui/viva/text"
	"motty/internal/ai/agent"
	"motty/internal/ai/attach"
	"motty/internal/ai/gate"
	"motty/internal/ai/llm"
	"motty/internal/ai/risk"
	"motty/internal/ai/store"
	"motty/internal/i18n"
)

const testSecretKey = "sk-test-SECRET-0123456789"

// lister is a provider that only lists models. It records the key it was made
// with and can be held until released.
type lister struct {
	mu        sync.Mutex
	models    []llm.ModelInfo
	err       error
	hold      chan struct{} // when set, Models waits for it or for cancellation
	calls     int
	key       string
	cancelled chan struct{}
}

// newLister creates a test provider for the supplied model IDs.
func newLister(names ...string) *lister {
	models := make([]llm.ModelInfo, 0, len(names))
	for _, name := range names {
		models = append(models, llm.ModelInfo{ID: name})
	}
	return &lister{models: models, cancelled: make(chan struct{}, 4)}
}

func (l *lister) Stream(context.Context, llm.Request) (<-chan llm.Event, error) {
	return nil, errors.New("not used")
}

// Models returns the configured model list after any test-controlled wait.
func (l *lister) Models(ctx context.Context) ([]llm.ModelInfo, error) {
	l.mu.Lock()
	l.calls++
	hold, models, err := l.hold, l.models, l.err
	l.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			l.cancelled <- struct{}{}
			return nil, ctx.Err()
		}
	}
	return models, err
}

// settingsWorld is a window on the Settings page with the assistant pointed at
// a temporary database and a fake provider.
type settingsWorld struct {
	state   *State
	options Options
	lister  *lister
	changed int
	clip    []string
}

func newSettingsWorld(t *testing.T, fake *lister) *settingsWorld {
	t.Helper()
	return newSettingsWorldWith(t, fake, nil)
}

// newSettingsWorldWith is newSettingsWorld with the options adjusted before the
// window is created, which is where a test installs a seam.
func newSettingsWorldWith(t *testing.T, fake *lister, adjust func(*Options)) *settingsWorld {
	t.Helper()
	world := &settingsWorld{lister: fake}
	world.options = freshOptions(t)
	world.options.AIStorePath = filepath.Join(t.TempDir(), "ai.db")
	world.options.Invalidate = func() {}
	world.options.Keystore = &memKeys{} // never the real keychain
	world.options.AISettingsChanged = func() { world.changed++ }
	world.options.SetClipboardText = func(text string) error {
		world.clip = append(world.clip, text)
		return nil
	}
	world.options.AIProvider = func(provider store.Provider) llm.Provider {
		fake.mu.Lock()
		fake.key = provider.APIKey
		fake.mu.Unlock()
		return fake
	}
	if adjust != nil {
		adjust(&world.options)
	}
	world.state = world.open(t)
	return world
}

// open makes a window on the same database.
func (world *settingsWorld) open(t *testing.T) *State {
	t.Helper()
	state := New(world.options)
	t.Cleanup(state.Close)
	state.Click(hitSettings)
	state.selectSettingsCategory(settingsAssistant)
	return state
}

func (world *settingsWorld) paint() (*gfx.Canvas, []string) {
	var canvas gfx.Canvas
	world.state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	return &canvas, texts
}

// setAISteps types a step count into the field and commits it, as the runtime
// does when a person edits the number.
func setAISteps(t *testing.T, state *State, steps int) {
	t.Helper()
	state.Click(hitAISetStepsValue)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: hitAISetStepsValue})
	if input == nil {
		t.Fatalf("the step field has no page editor")
	}
	input.Editor.Insert(strconv.Itoa(steps))
	state.Key(gfx.KeyEvent{Target: hitAISetStepsValue, Key: gfx.KeyEnter})
}

// type puts text into the field behind a hit the way the runtime does: the
// provider form's page owns its editors, so it is painted first.
func (world *settingsWorld) typeInto(t *testing.T, hit gfx.ID, value string) {
	t.Helper()
	world.paint()
	config := world.state.WindowConfig(app.Config{})
	if input := config.TextInput(app.TextInputContext{ID: hit}); input != nil {
		input.Editor.Insert(value)
		return
	}
	editor := world.state.EditorFor(hit)
	if editor == nil {
		t.Fatalf("hit %d has no editor", hit)
	}
	editor.Insert(value)
}

// addOpenAI walks through the dialog and returns the stored provider.
func (world *settingsWorld) addOpenAI(t *testing.T, name, baseURL, key string) store.Provider {
	t.Helper()
	state := world.state
	state.Click(hitAISetProviderAdd)
	if state.ai.cfg.dialog != aiDialogProvider {
		t.Fatal("the provider dialog did not open")
	}
	world.typeInto(t, hitAISetFormName, name)
	world.typeInto(t, hitAISetFormURL, baseURL)
	world.typeInto(t, hitAISetFormKey, key)
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.dialog != aiDialogNone {
		t.Fatalf("the dialog stayed open: %q", state.ai.cfg.formErr)
	}
	state.cancelAIFetch() // saving lists the models by itself; these tests press the button
	for _, provider := range state.ai.providers {
		if provider.Name == name {
			return provider
		}
	}
	t.Fatalf("provider %q was not stored: %v", name, state.ai.providers)
	return store.Provider{}
}

func (world *settingsWorld) db(t *testing.T) *store.Store {
	t.Helper()
	db, err := world.state.aiStore()
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func settingValue(t *testing.T, db *store.Store, key string) string {
	t.Helper()
	value, _, err := db.Setting(key)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func TestAIProviderIsAddedStoredAndItsKeyNeverPainted(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.Click(hitAISetProviderAdd)
	world.typeInto(t, hitAISetFormName, "Work")
	clickSettingsChoice(t, state, state.messages.AISettings.ProviderKindClaude)
	world.typeInto(t, hitAISetFormKey, testSecretKey)

	// While the key is typed the dialog shows bullets, and the hit holds no value.
	canvas, texts := world.paint()
	for _, text := range texts {
		if strings.Contains(text, testSecretKey) {
			t.Fatalf("the key is painted: %q", text)
		}
	}
	hit, ok := hitByID(canvas, hitAISetFormKey)
	if !ok || !hit.Secure || hit.Value != "" {
		t.Fatalf("key field hit = %+v, ok=%v, want a secure hit with no value", hit, ok)
	}
	if !contains(texts, state.messages.AISettings.FormBaseURLClaude) {
		t.Fatalf("the Anthropic default URL is not the placeholder: %v", texts)
	}

	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.dialog != aiDialogNone || len(state.ai.providers) != 1 {
		t.Fatalf("dialog=%d providers=%v err=%q", state.ai.cfg.dialog, state.ai.providers, state.ai.cfg.formErr)
	}
	saved := state.ai.providers[0]
	if saved.Name != "Work" || saved.Kind != store.KindAnthropic || state.aiKeyOf(saved) != testSecretKey || !saved.Enabled || saved.BaseURL != "" {
		t.Fatalf("stored provider = %#v", saved)
	}
	if world.changed != 1 {
		t.Fatalf("the application was told %d times, want 1", world.changed)
	}
	// The key left the editor, and it is on disk.
	if state.ai.cfg.apiKey.String() != "" {
		t.Fatal("the key is still in the editor")
	}
	fromDisk, err := world.db(t).Providers()
	if err != nil || len(fromDisk) != 1 || !fromDisk[0].HasKey || fromDisk[0].APIKey != "" {
		t.Fatalf("providers on disk = %v err=%v", fromDisk, err)
	}
	if key, found, err := state.secrets.vault.Get(aiKeySecretName(saved.ID)); err != nil || !found || key != testSecretKey {
		t.Fatalf("the vault holds %q found=%v err=%v", key, found, err)
	}
	_, texts = world.paint()
	for _, text := range texts {
		if strings.Contains(text, testSecretKey) {
			t.Fatalf("the saved key is painted: %q", text)
		}
	}
	if !contains(texts, "Work") || !contains(texts, state.messages.AISettings.ProviderKeySaved) {
		t.Fatalf("the provider row is missing: %v", texts)
	}
	// A new window sees it too.
	again := world.open(t)
	again.Wake()
	if len(again.ai.providers) != 1 {
		t.Fatalf("a new window has providers %v", again.ai.providers)
	}
}

func TestAIProviderAuthStyleChoiceKeepsTheSavedKey(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings
	state.Click(hitAISetProviderAdd)
	world.typeInto(t, hitAISetFormName, "Relay")
	clickSettingsChoice(t, state, m.ProviderKindClaude)
	clickSettingsChoice(t, state, m.FormAuthBearer)
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	state.Click(hitAISetFormSubmit)
	if len(state.ai.providers) != 1 {
		t.Fatalf("providers = %v", state.ai.providers)
	}
	provider := state.ai.providers[0]
	if provider.AuthStyle != store.AuthStyleBearer || state.aiKeyOf(provider) != testSecretKey {
		t.Fatalf("stored provider = %#v, key %q", provider, state.aiKeyOf(provider))
	}
	_, texts := world.paint()
	if !contains(texts, m.ProviderAuthBearer) {
		t.Fatalf("the provider row does not show the bearer style: %v", texts)
	}
	for _, value := range texts {
		if strings.Contains(value, testSecretKey) {
			t.Fatalf("the saved key is painted: %q", value)
		}
	}

	state.Click(hitAISetProviderEdit.At(0))
	if state.ai.cfg.authStyle != store.AuthStyleBearer {
		t.Fatalf("edit form style = %q", state.ai.cfg.authStyle)
	}
	canvas, texts := world.paint()
	if _, ok := settingsChoiceIn(canvas, m.FormAuthBearer); !ok {
		t.Fatalf("the edit form has no bearer choice: %v", texts)
	}
	for _, value := range texts {
		if strings.Contains(value, testSecretKey) {
			t.Fatalf("the saved key is painted in the edit form: %q", value)
		}
	}
	// Switching the header does not require re-entering the credential.
	clickSettingsChoice(t, state, m.FormAuthAPIKey)
	state.Click(hitAISetFormSubmit)
	provider = state.ai.providers[0]
	if provider.AuthStyle != store.AuthStyleAPIKey || state.aiKeyOf(provider) != testSecretKey {
		t.Fatalf("after switching style: %#v, key %q", provider, state.aiKeyOf(provider))
	}

	// An OpenAI-compatible provider has no choice of header.
	state.Click(hitAISetProviderAdd)
	canvas, _ = world.paint()
	if _, ok := settingsChoiceIn(canvas, m.FormAuthBearer); ok {
		t.Fatal("the OpenAI form offers a bearer/API-key choice")
	}
}

func TestAIProviderPassesTheAuthenticationStyleToTheRequest(t *testing.T) {
	var header http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header = r.Header.Clone()
		w.Write([]byte(`{"data":[{"id":"m"}],"has_more":false}`))
	}))
	defer srv.Close()

	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.AIProvider = nil // exercise the real wire client
	state := newTestState(t, options)
	for _, test := range []struct {
		style  string
		apiKey string
		bearer string
	}{
		{store.AuthStyleAPIKey, "key", ""},
		{store.AuthStyleBearer, "", "Bearer key"},
	} {
		header = nil
		provider := state.aiProvider(store.Provider{
			Kind: store.KindAnthropic, BaseURL: srv.URL, APIKey: "key", AuthStyle: test.style,
		})
		if _, err := provider.Models(context.Background()); err != nil {
			t.Fatal(err)
		}
		if header.Get("x-api-key") != test.apiKey || header.Get("Authorization") != test.bearer {
			t.Fatalf("style %q sent %v", test.style, header)
		}
	}
}

func TestAIProviderRequestFormatChoice(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings

	// The choice belongs to OpenAI-compatible providers only.
	state.Click(hitAISetProviderAdd)
	clickSettingsChoice(t, state, m.ProviderKindClaude)
	canvas, _ := world.paint()
	if _, ok := settingsChoiceIn(canvas, m.FormFormatResponses); ok {
		t.Fatal("the Anthropic form offers a request format")
	}
	clickSettingsChoice(t, state, m.ProviderKindOpenAI)
	canvas, texts := world.paint()
	if _, ok := settingsChoiceIn(canvas, m.FormFormatResponses); !ok || helpHint(canvas, hitAISetFormFormatHelp) != m.FormFormatChatRoute {
		t.Fatalf("the OpenAI form has no request format: %v", texts)
	}

	world.typeInto(t, hitAISetFormName, "Relay")
	world.typeInto(t, hitAISetFormURL, "https://relay.example.com/v1")
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	clickSettingsChoice(t, state, m.FormFormatResponses)
	if canvas, _ := world.paint(); helpHint(canvas, hitAISetFormFormatHelp) != m.FormFormatResponsesRoute {
		t.Fatalf("the route the format's help icon shows does not follow the choice")
	}
	state.Click(hitAISetFormSubmit)
	if len(state.ai.providers) != 1 || state.ai.providers[0].APIFormat != store.APIFormatResponses {
		t.Fatalf("stored providers = %v", state.ai.providers)
	}
	if _, texts = world.paint(); !contains(texts, "OpenAI-compatible  ·  "+m.ProviderFormatResponses+"  ·  https://relay.example.com/v1  ·  key saved") {
		t.Fatalf("the provider row does not name the protocol: %v", texts)
	}

	// Editing shows the stored choice, and a new window sees it as well.
	state.Click(hitAISetProviderEdit.At(0))
	if state.ai.cfg.apiFormat != store.APIFormatResponses {
		t.Fatalf("edit form format = %q", state.ai.cfg.apiFormat)
	}
	clickSettingsChoice(t, state, m.FormFormatChat)
	state.Click(hitAISetFormSubmit)
	if got := state.ai.providers[0]; got.APIFormat != "" || state.aiKeyOf(got) != testSecretKey {
		t.Fatalf("after switching back: %#v", got)
	}
}

func TestAIProviderFormatSelectsTheRequestRoute(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		w.Header().Set("Content-Type", "text/event-stream")
		w.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{}}\n\ndata: {\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	options := freshOptions(t)
	options.Keystore = &memKeys{}
	options.AIProvider = nil // exercise the real wire client
	state := newTestState(t, options)
	for format, want := range map[string]string{"": "/chat/completions", store.APIFormatResponses: "/responses"} {
		path = ""
		provider := state.aiProvider(store.Provider{Kind: store.KindOpenAI, BaseURL: srv.URL + "/gw", APIKey: "key", APIFormat: format})
		events, err := provider.Stream(context.Background(), llm.Request{Model: "m", Messages: []llm.Message{{Role: llm.RoleUser, Text: "hi"}}})
		if err != nil {
			t.Fatal(err)
		}
		for range events {
		}
		if path != "/gw"+want {
			t.Fatalf("format %q sent to %q, want %q", format, path, "/gw"+want)
		}
	}
}

func TestAIProviderFormValidates(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings
	state.Click(hitAISetProviderAdd)
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.formErr != m.ErrFormName || state.ai.cfg.dialog != aiDialogProvider {
		t.Fatalf("empty name: err=%q dialog=%d", state.ai.cfg.formErr, state.ai.cfg.dialog)
	}
	if state.ai.cfg.formFocus != aiFormFocusName {
		t.Fatalf("empty name focused %d, want the name field", state.ai.cfg.formFocus)
	}
	world.typeInto(t, hitAISetFormName, "x")
	world.typeInto(t, hitAISetFormURL, "ftp://host")
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.formErr != m.ErrFormBaseURL {
		t.Fatalf("bad URL: err=%q", state.ai.cfg.formErr)
	}
	if state.ai.cfg.formFocus != aiFormFocusURL {
		t.Fatalf("bad URL focused %d, want the URL field", state.ai.cfg.formFocus)
	}
	canvas, texts := world.paint()
	if got := canvas.FocusRequest(); got != hitAISetFormURL {
		t.Fatalf("bad URL requested focus %v, want the URL field", got)
	}
	for range "ftp://host" {
		state.EditorFor(hitAISetFormURL).DeleteBackward()
	}
	world.typeInto(t, hitAISetFormProxy, "ftp://proxy")
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.formErr != m.ErrFormProxyURL {
		t.Fatalf("bad proxy: err=%q", state.ai.cfg.formErr)
	}
	if state.ai.cfg.formFocus != aiFormFocusProxy {
		t.Fatalf("bad proxy focused %d, want the proxy field", state.ai.cfg.formFocus)
	}
	canvas, texts = world.paint()
	if got := canvas.FocusRequest(); got != hitAISetFormProxy {
		t.Fatalf("bad proxy requested focus %v, want the proxy field", got)
	}
	for range "ftp://proxy" {
		state.EditorFor(hitAISetFormProxy).DeleteBackward()
	}
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.formErr != m.ErrFormKey {
		t.Fatalf("official endpoint without key: err=%q", state.ai.cfg.formErr)
	}
	if state.ai.cfg.formFocus != aiFormFocusKey {
		t.Fatalf("missing key focused %d, want the key field", state.ai.cfg.formFocus)
	}
	canvas, texts = world.paint()
	if got := canvas.FocusRequest(); got != hitAISetFormKey {
		t.Fatalf("missing key requested focus %v, want the key field", got)
	}
	if !contains(texts, m.ErrFormKey) {
		t.Fatalf("the error is not painted: %v", texts)
	}
	if len(state.ai.providers) != 0 {
		t.Fatal("an invalid form stored a provider")
	}
	// A local server needs no key.
	world.typeInto(t, hitAISetFormURL, "http://127.0.0.1:11434/v1")
	state.Click(hitAISetFormSubmit)
	if len(state.ai.providers) != 1 || state.ai.providers[0].APIKey != "" {
		t.Fatalf("providers = %v", state.ai.providers)
	}
	// Cancel stores nothing and forgets what was typed.
	state.Click(hitAISetProviderAdd)
	world.typeInto(t, hitAISetFormName, "gone")
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	state.Click(hitAISetFormCancel)
	if state.ai.cfg.dialog != aiDialogNone || state.ai.cfg.name.String() != "" || state.ai.cfg.apiKey.String() != "" || len(state.ai.providers) != 1 {
		t.Fatalf("cancel left dialog=%d name=%q providers=%d", state.ai.cfg.dialog, state.ai.cfg.name.String(), len(state.ai.providers))
	}
}

func TestAIProviderFormModelsURL(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings

	state.Click(hitAISetProviderAdd)
	world.typeInto(t, hitAISetFormName, "OpenCode")
	world.typeInto(t, hitAISetFormURL, "https://opencode.ai/inference/go/openai/v1")
	world.typeInto(t, hitAISetFormModelsURL, "ftp://invalid-models-url")
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.formErr != m.ErrFormModelsURL {
		t.Fatalf("formErr = %q; want %q", state.ai.cfg.formErr, m.ErrFormModelsURL)
	}

	for range "ftp://invalid-models-url" {
		state.EditorFor(hitAISetFormModelsURL).DeleteBackward()
	}
	world.typeInto(t, hitAISetFormModelsURL, "https://opencode.ai/inference/go/v1")
	state.Click(hitAISetFormSubmit)
	if len(state.ai.providers) != 1 {
		t.Fatalf("providers len = %d; want 1", len(state.ai.providers))
	}
	p := state.ai.providers[0]
	if p.BaseURL != "https://opencode.ai/inference/go/openai/v1" {
		t.Errorf("BaseURL = %q", p.BaseURL)
	}
	if p.ModelsURL != "https://opencode.ai/inference/go/v1" {
		t.Errorf("ModelsURL = %q, want https://opencode.ai/inference/go/v1", p.ModelsURL)
	}

	// Reopen form for edit and verify ModelsURL is populated
	state.aiOpenProviderForm(p.ID)
	if got := state.ai.cfg.modelsURL.String(); got != "https://opencode.ai/inference/go/v1" {
		t.Errorf("cfg.modelsURL = %q; want https://opencode.ai/inference/go/v1", got)
	}
	state.Click(hitAISetFormCancel)
}

func TestAIEditShowsTheSavedKeyAndSavesWhatTheFieldHolds(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Work", "https://api.example.com/v1", testSecretKey)

	state.Click(hitAISetProviderEdit.At(0))
	if state.ai.cfg.editID != provider.ID || !state.ai.cfg.hadKey || !state.ai.cfg.keySaved || state.ai.cfg.apiKey.String() != testSecretKey {
		t.Fatalf("edit form: id=%q hadKey=%v keySaved=%v key=%q", state.ai.cfg.editID, state.ai.cfg.hadKey, state.ai.cfg.keySaved, state.ai.cfg.apiKey.String())
	}
	if state.ai.cfg.name.String() != "Work" {
		t.Fatalf("the name field holds %q", state.ai.cfg.name.String())
	}
	canvas, texts := world.paint()
	if contains(texts, state.messages.AISettings.FormKeySaved) {
		t.Fatalf("the saved-key hint is painted while the key is in the field: %v", texts)
	}
	for _, text := range texts {
		if strings.Contains(text, testSecretKey) {
			t.Fatalf("the saved key is painted before its eye button is pressed: %q", text)
		}
	}

	// The field's eye button shows the saved key, so it can be copied.
	eye, ok := hitByLabel(canvas, state.messages.ShowSecret)
	if !ok {
		t.Fatalf("the key field has no eye button: %v", texts)
	}
	// The runtime paints an action's press as the pass that delivers its click.
	var pressed gfx.Canvas
	pressed.BeginEventPass(eye.ID, gfx.ClickInfo{})
	state.Paint(&pressed, gfx.Size{Width: 1400, Height: 3200})
	pressed.EndEventPass()
	if !state.ai.cfg.formKeyShown {
		t.Fatal("the eye button did not show the saved key")
	}
	if _, texts = world.paint(); !contains(texts, testSecretKey) {
		t.Fatalf("the shown key is not painted: %v", texts)
	}
	world.typeInto(t, hitAISetFormName, " B")
	state.Click(hitAISetFormSubmit)
	got := state.ai.providers[0]
	if got.ID != provider.ID || got.Name != "Work B" || state.aiKeyOf(got) != testSecretKey {
		t.Fatalf("after editing with the key untouched: %#v", got)
	}

	// Emptying the field removes the key: the form saves what it shows.
	state.Click(hitAISetProviderEdit.At(0))
	if state.ai.cfg.apiKey.String() != testSecretKey {
		t.Fatalf("the reopened form holds %q", state.ai.cfg.apiKey.String())
	}
	editor := state.EditorFor(hitAISetFormKey)
	for editor.RuneCount() > 0 {
		editor.DeleteBackward()
	}
	state.Click(hitAISetFormSubmit)
	if got := state.ai.providers[0]; got.HasKey || state.aiKeyOf(got) != "" {
		t.Fatalf("after clearing the key: %#v, key %q", got, state.aiKeyOf(got))
	}
	if _, found, err := state.secrets.vault.Get(aiKeySecretName(provider.ID)); err != nil || found {
		t.Fatalf("the cleared key is still in the vault: found=%v err=%v", found, err)
	}

	// A key typed over the saved one replaces it.
	state.Click(hitAISetProviderEdit.At(0))
	world.typeInto(t, hitAISetFormKey, "sk-new-key-9999")
	state.Click(hitAISetFormSubmit)
	if got := state.ai.providers[0]; state.aiKeyOf(got) != "sk-new-key-9999" || got.ID != provider.ID || len(state.ai.providers) != 1 {
		t.Fatalf("after replacing the key: %#v (%d providers)", got, len(state.ai.providers))
	}
}

func TestAIProviderSwitchAndDelete(t *testing.T) {
	world := newSettingsWorld(t, newLister("m1"))
	state := world.state
	first := world.addOpenAI(t, "A", "", "k1")
	second := world.addOpenAI(t, "B", "", "k2")
	db := world.db(t)
	for _, provider := range []store.Provider{first, second} {
		if err := db.SaveModels(provider.ID, []store.Model{{ProviderID: provider.ID, Name: "m", Enabled: true}}); err != nil {
			t.Fatal(err)
		}
	}
	state.reloadAI()

	state.Click(hitAISetProviderSwitch.At(0)) // A, the first by name
	if state.ai.providers[0].Enabled || state.aiKeyOf(state.ai.providers[0]) != "k1" {
		t.Fatalf("after the switch: %#v", state.ai.providers[0])
	}

	// Cancelling the question keeps the provider.
	state.Click(hitAISetProviderDelete.At(0))
	if state.ai.cfg.dialog != aiDialogDelete {
		t.Fatal("no delete question")
	}
	_, texts := world.paint()
	if !contains(texts, state.messages.AISettings.DeleteTitle) || !contains(texts, `"A"`) {
		t.Fatalf("the question is not painted: %v", texts)
	}
	state.Click(hitAISetConfirmCancel)
	if len(state.ai.providers) != 2 {
		t.Fatalf("cancel deleted: %v", state.ai.providers)
	}
	state.Click(hitAISetProviderDelete.At(0))
	state.Click(hitAISetConfirmAction)
	if len(state.ai.providers) != 1 || state.ai.providers[0].ID != second.ID {
		t.Fatalf("providers after delete = %v", state.ai.providers)
	}
	models, _ := db.Models()
	if len(models) != 1 || models[0].ProviderID != second.ID {
		t.Fatalf("models after the delete = %v, want only the other provider's", models)
	}
}

func TestAIFetchModelsListsThemAndKeepsChoices(t *testing.T) {
	fake := newLister("gpt-b", "gpt-a", "gpt-a", "gpt-stale", " ")
	fake.hold = make(chan struct{})
	world := newSettingsWorld(t, fake)
	state := world.state
	provider := world.addOpenAI(t, "Work", "", testSecretKey)

	state.Click(hitAISetFetchModels)
	if state.ai.cfg.fetch == nil {
		t.Fatal("no fetch started")
	}
	_, texts := world.paint()
	if !contains(texts, state.messages.AISettings.ModelsFetching) || !contains(texts, state.messages.AISettings.ModelsCancel) {
		t.Fatalf("progress is not shown: %v", texts)
	}
	close(fake.hold)
	pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
	if fake.key != testSecretKey {
		t.Fatalf("the provider client was made with key %q", fake.key)
	}
	models := state.aiModelList(provider.ID)
	if len(models) != 3 || models[0].Name != "gpt-a" || models[1].Name != "gpt-b" || models[0].Enabled ||
		models[2].Name != "gpt-stale" || models[2].Enabled || !models[2].Discovered {
		t.Fatalf("models = %v, want gpt-a, gpt-b, and a disabled discovery gpt-stale", models)
	}
	_, texts = world.paint()
	if !contains(texts, "gpt-a") || !contains(texts, "3 models found.") {
		t.Fatalf("the models are not listed: %v", texts)
	}

	// Enable one, choose the other as default, fetch again: choices stay.
	state.Click(hitAISetModelSwitch.At(0)) // gpt-a
	state.Click(hitAISetModelUse.At(1))
	world.typeInto(t, hitAISetModelInput, "gpt-manual")
	state.Click(hitAISetModelAdd)
	state.Click(hitAISetModelSwitch.At(2)) // gpt-manual
	legacy := store.Model{ProviderID: provider.ID, Name: "gpt-legacy"}
	if err := world.db(t).SaveModels(provider.ID, append(state.aiModelList(provider.ID), legacy)); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	fake.mu.Lock()
	fake.hold, fake.models = nil, []llm.ModelInfo{{ID: "gpt-b"}, {ID: "gpt-c"}}
	fake.mu.Unlock()
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "the second fetch", func() bool { return state.ai.cfg.fetch == nil })
	got := map[string]store.Model{}
	for _, model := range state.aiModelList(provider.ID) {
		got[model.Name] = model
	}
	if len(got) != 5 || !got["gpt-a"].Enabled || !got["gpt-b"].Enabled || !got["gpt-c"].Discovered || got["gpt-c"].Enabled {
		t.Fatalf("models after refetch = %v, want a and b enabled, c discovered and disabled", got)
	}
	if manual := got["gpt-manual"]; !manual.Manual || manual.Enabled {
		t.Fatalf("manual model after refetch = %+v, want it kept and disabled", manual)
	}
	if model := got[legacy.Name]; model.Name == "" || model.Discovered || model.Enabled {
		t.Fatalf("legacy model after refetch = %+v, want it kept without a source", model)
	}
	if _, ok := got["gpt-stale"]; ok {
		t.Fatal("stale directory model survived refetch")
	}
}

func TestAIFetchModelsFailureShowsAScrubbedError(t *testing.T) {
	fake := newLister()
	fake.err = errors.New("401 for key " + testSecretKey)
	world := newSettingsWorld(t, fake)
	state := world.state
	world.addOpenAI(t, "Work", "", testSecretKey)
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
	_, texts := world.paint()
	if !contains(texts, "Could not fetch models: 401 for key ***") {
		t.Fatalf("the error is not shown scrubbed: %v", texts)
	}
	for _, text := range texts {
		if strings.Contains(text, testSecretKey) {
			t.Fatalf("the key leaked into %q", text)
		}
	}
}

func TestAIFetchModelsCanBeCancelledAndEndsWithTheWindow(t *testing.T) {
	fake := newLister("m")
	fake.hold = make(chan struct{})
	world := newSettingsWorld(t, fake)
	state := world.state
	world.addOpenAI(t, "Work", "", "k")

	state.Click(hitAISetFetchModels)
	state.Click(hitAISetFetchModels) // the button now says Cancel
	if state.ai.cfg.fetch != nil {
		t.Fatal("the fetch is still pending after cancel")
	}
	select {
	case <-fake.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the request was not cancelled")
	}
	state.Wake()
	if models, _ := world.db(t).Models(); len(models) != 0 || state.ai.cfg.fetched {
		t.Fatalf("a cancelled fetch changed things: %v fetched=%v", models, state.ai.cfg.fetched)
	}

	state.Click(hitAISetFetchModels)
	state.Close()
	select {
	case <-fake.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("closing the window did not cancel the request")
	}
}

// TestAIFetchModelsSurvivesEditingAnotherProvider checks that saving a different
// provider's connection leaves the current panel and its pending fetch intact.
func TestAIFetchModelsSurvivesEditingAnotherProvider(t *testing.T) {
	fake := newLister("gpt-current")
	fake.hold = make(chan struct{})
	world := newSettingsWorld(t, fake)
	state := world.state
	db := world.db(t)
	current := store.Provider{ID: "current", Name: "Current", Kind: store.KindOpenAI, Enabled: true}
	other := store.Provider{ID: "other", Name: "Other", Kind: store.KindOpenAI, Enabled: true, BaseURL: "https://old.example", HasKey: true}
	for _, provider := range []store.Provider{current, other} {
		if err := db.SaveProvider(provider); err != nil {
			t.Fatal(err)
		}
	}
	if err := state.secrets.vault.Set(aiKeySecretName(other.ID), testSecretKey); err != nil {
		t.Fatal(err)
	}
	if err := db.SaveModelCatalog(other.ID, []store.Model{{Name: "old-model", Enabled: true}}, time.Now()); err != nil {
		t.Fatal(err)
	}
	otherAttempt := state.aiAutoRefreshKey(other.ID)
	aiAutoRefreshAttempted.Store(otherAttempt, struct{}{})
	t.Cleanup(func() { aiAutoRefreshAttempted.Delete(otherAttempt) })
	state.reloadAI()
	// The panel opens on the provider with a model to use, which is the other
	// one here: the current provider is the one the user picks to refresh.
	state.aiInspectProvider(current.ID)
	state.Click(hitAISetFetchModels)
	fetch := state.ai.cfg.fetch
	if fetch == nil || fetch.providerID != current.ID {
		t.Fatal("refresh did not start for the current provider")
	}

	state.Click(hitAISetProviderEdit.At(1))
	world.typeInto(t, hitAISetFormURL, "/new")
	state.Click(hitAISetFormSubmit)
	selected, _ := state.aiSelectedProvider()
	if selected.ID != current.ID || state.ai.cfg.fetch != fetch {
		t.Fatal("saving another provider changed the selection or interrupted the fetch")
	}
	saved, _ := state.aiProviderByID(other.ID)
	_, attempted := aiAutoRefreshAttempted.Load(otherAttempt)
	if saved.BaseURL != "https://old.example/new" || !saved.ModelsRefreshedAt.IsZero() || !saved.ModelsInvalidated || attempted {
		t.Fatal("saving the other connection did not invalidate its catalog refresh")
	}

	close(fake.hold)
	pumpSettings(t, state, "the current provider's refresh", func() bool { return state.ai.cfg.fetch == nil })
	models := state.aiModelList(current.ID)
	if len(models) != 1 || models[0].Name != "gpt-current" {
		t.Fatalf("the pending refresh stored %v, want gpt-current", models)
	}
	state.aiSelectProvider(1)
	if state.ai.cfg.fetch == nil || state.ai.cfg.fetch.providerID != other.ID {
		t.Fatal("selecting the edited provider did not refresh its cached catalog")
	}
	pumpSettings(t, state, "the edited provider's refresh", func() bool { return state.ai.cfg.fetch == nil })
	saved, _ = state.aiProviderByID(other.ID)
	if saved.ModelsInvalidated || saved.ModelsRefreshedAt.IsZero() {
		t.Fatal("a successful refresh did not clear the catalog invalidation")
	}
	found := false
	for _, model := range state.aiModelList(other.ID) {
		found = found || model.Name == "gpt-current"
	}
	if !found {
		t.Fatal("the edited provider did not receive its refreshed catalog")
	}
}

func TestAIFetchModelsOutlivedByADeletedProviderStoresNothing(t *testing.T) {
	fake := newLister("m")
	fake.hold = make(chan struct{})
	world := newSettingsWorld(t, fake)
	state := world.state
	world.addOpenAI(t, "Work", "", "k")
	state.Click(hitAISetFetchModels)
	state.Click(hitAISetProviderDelete.At(0))
	state.Click(hitAISetConfirmAction)
	if state.ai.cfg.fetch != nil || len(state.ai.providers) != 0 {
		t.Fatalf("fetch=%v providers=%v", state.ai.cfg.fetch, state.ai.providers)
	}
	select {
	case <-fake.cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("deleting the provider did not cancel the request")
	}
	state.Wake()
	if models, _ := world.db(t).Models(); len(models) != 0 {
		t.Fatalf("models = %v", models)
	}
}

func TestAIDefaultModelIsWhatTheEngineUses(t *testing.T) {
	fake := newLister("big", "small")
	world := newSettingsWorld(t, fake)
	state := world.state
	provider := world.addOpenAI(t, "Work", "", "k")
	if _, _, err := state.aiModel(); !errors.Is(err, errNoAIModel) {
		t.Fatalf("aiModel before any choice: %v", err)
	}
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
	if _, model, err := state.aiModel(); err != nil || model != "big" {
		t.Fatalf("with no default, the first model listed becomes it: %q %v", model, err)
	}

	// "small" is the second row. Using it enables it and makes it the default.
	state.Click(hitAISetModelUse.At(1))
	chosen, model, err := state.aiModel()
	if err != nil || model != "small" || chosen.ID != provider.ID {
		t.Fatalf("aiModel = %v %q %v", chosen, model, err)
	}
	if enabled := state.aiModelList(provider.ID)[1].Enabled; !enabled {
		t.Fatal("the default model is not enabled")
	}
	// Using "small" leaves it in row 1 and "big" in row 0.
	// The default's switch cannot turn it off; the other model's can.
	state.Click(hitAISetModelSwitch.At(1))
	if !state.aiModelList(provider.ID)[1].Enabled {
		t.Fatal("the default model was disabled")
	}
	state.Click(hitAISetModelSwitch.At(0))
	if state.aiModelList(provider.ID)[0].Enabled {
		t.Fatal("big, no longer the default, should switch off")
	}
	canvas, _ := world.paint()
	if hit, ok := hitByID(canvas, hitAISetModelUse.At(1)); !ok || !hit.Selected || !hit.Disabled || hit.Label != state.messages.AISettings.ModelDefault {
		t.Fatalf("the default model's use button = %+v", hit)
	}
	if hit, ok := hitByID(canvas, hitAISetModelSwitch.At(1)); !ok || !hit.Disabled || !hit.Checked {
		t.Fatalf("the default model's switch = %+v", hit)
	}

	// Switching the provider off takes the model away.
	state.Click(hitAISetProviderSwitch.At(0))
	if _, _, err := state.aiModel(); !errors.Is(err, errNoAIModel) {
		t.Fatalf("aiModel with the provider off: %v", err)
	}
}

func TestAIDefaultModelPickerSwitchesBetweenProviderSelections(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	db := world.db(t)
	for _, id := range []string{"alpha", "beta"} {
		if err := db.SaveProvider(store.Provider{ID: id, Name: id, Kind: store.KindOpenAI, Enabled: true}); err != nil {
			t.Fatal(err)
		}
		if err := db.SaveModels(id, []store.Model{{Name: "chat", Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		if err := db.SetProviderModel(id, "chat"); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.SetPreferredProvider("alpha"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	world.paint()
	if got := state.ai.cfg.defaultModelChoice; got != "alpha\x00chat" {
		t.Fatalf("initial default = %q, want alpha's chat model", got)
	}
	state.aiSetGlobalDefaultModel("beta", "chat")
	world.paint()
	if got := state.ai.cfg.defaultModelChoice; got != "beta\x00chat" || !state.aiIsDefault("alpha", "chat") {
		t.Fatalf("default = %q, provider selections = %v", got, state.ai.providerModels)
	}
}

func TestAIModelsThatAreNotForChatCannotBeAddedByName(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Local", "http://127.0.0.1:11434/v1", "")
	world.typeInto(t, hitAISetModelInput, "text-embedding-3-small")
	state.Click(hitAISetModelAdd)
	if want := state.messages.AISettings.ErrModelNotChat; state.ai.cfg.modelErr != want {
		t.Fatalf("modelErr = %q, want %q", state.ai.cfg.modelErr, want)
	}
	if got := state.aiModelList(provider.ID); len(got) != 0 {
		t.Fatalf("a model the list hides was stored anyway: %v", got)
	}
}

func TestAIModelsCanBeAddedByNameAndExpanded(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	provider := world.addOpenAI(t, "Local", "http://127.0.0.1:11434/v1", "")

	world.typeInto(t, hitAISetModelInput, "llama 3")
	state.Click(hitAISetModelAdd)
	if state.ai.cfg.modelErr != "" {
		t.Fatalf("a model name has no spaces, but the editor accepts them: %q", state.ai.cfg.modelErr)
	}
	if got := state.aiModelList(provider.ID); len(got) != 1 || got[0].Name != "llama3" || !got[0].Enabled {
		t.Fatalf("models = %v", got)
	}
	// The first model becomes the default when there was none.
	if _, model, err := state.aiModel(); err != nil || model != "llama3" {
		t.Fatalf("aiModel = %q %v", model, err)
	}
	if state.ai.cfg.modelInput.String() != "" {
		t.Fatal("the field was not cleared")
	}
	for index := 0; index < 11; index++ {
		world.typeInto(t, hitAISetModelInput, "model-"+string(rune('a'+index)))
		state.Click(hitAISetModelAdd)
	}
	_, texts := world.paint()
	if !contains(texts, state.messages.AISettings.ModelExpandAll) || contains(texts, "model-k") {
		t.Fatalf("collapsed model list = %v", texts)
	}
	state.Click(hitAISetModelsExpand)
	_, texts = world.paint()
	if !contains(texts, state.messages.AISettings.ModelCollapse) || !contains(texts, "model-k") {
		t.Fatalf("expanded model list = %v", texts)
	}
	state.Click(hitAISetModelsExpand)
	_, texts = world.paint()
	if contains(texts, "model-k") {
		t.Fatal("collapsing left the last model visible")
	}
}

// TestAIModelDeleteAction removes only a manually added model outside of use.
func TestAIModelDeleteAction(t *testing.T) {
	world := newSettingsWorld(t, newLister("alpha"))
	state := world.state
	provider := world.addOpenAI(t, "Work", "", "k")
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
	world.typeInto(t, hitAISetModelInput, "zeta")
	state.Click(hitAISetModelAdd)
	state.Click(hitAISetModelUse.At(1))
	state.Click(hitAISetModelDelete.At(0))
	state.Click(hitAISetModelDelete.At(1))
	if got := state.aiModelList(provider.ID); len(got) != 2 {
		t.Fatalf("deleting protected models changed the list: %v", got)
	}
	driver := modalEventDriverSize(t, state, 1400, 900)
	for row := range 2 {
		found := false
		for _, hit := range driver.Snapshot().Hits {
			if hit.ID == hitAISetModelDelete.At(row) {
				found = hit.Disabled
				break
			}
		}
		if !found {
			t.Fatalf("row %d has no disabled delete button", row)
		}
	}
	clickPaintedHit(t, driver, hitAISetModelUse.At(0))
	state.ai.cfg.probeErrModel = "zeta"
	clickPaintedHit(t, driver, hitAISetModelDelete.At(1))
	if state.ai.cfg.probeErrModel != "" {
		t.Fatal("deleted model retained its probe error")
	}
	if got := state.aiModelList(provider.ID); len(got) != 1 || got[0].Name != "alpha" {
		t.Fatalf("models after removing zeta = %v, want only alpha", got)
	}
}

// The step field is a stepper: − and + move the count, the number itself takes
// a typed value, and both ends stay inside the range the field accepts.
func TestAIStepsFieldAdjustsAndAcceptsTypedCounts(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	if got := state.ai.settings.maxSteps; got != 30 {
		t.Fatalf("default steps = %d, want 30", got)
	}
	state.Click(hitAISetStepsPlus)
	if got := state.ai.settings.maxSteps; got != 31 {
		t.Fatalf("after + steps = %d, want 31", got)
	}
	state.Click(hitAISetStepsMinus)
	if got := state.ai.settings.maxSteps; got != 30 {
		t.Fatalf("after − steps = %d, want 30", got)
	}
	setAISteps(t, state, 999)
	if got := state.ai.settings.maxSteps; got != aiStepsMax {
		t.Fatalf("typed 999 steps = %d, want %d", got, aiStepsMax)
	}
	setAISteps(t, state, 0)
	if got := state.ai.settings.maxSteps; got != aiStepsMin {
		t.Fatalf("typed 0 steps = %d, want %d", got, aiStepsMin)
	}
	// At the lower end, − is a no-op rather than a way below the range.
	state.Click(hitAISetStepsMinus)
	if got := state.ai.settings.maxSteps; got != aiStepsMin {
		t.Fatalf("− at the minimum steps = %d, want %d", got, aiStepsMin)
	}
}

func TestAIBehaviourChoicesPersistAndSurviveANewWindow(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings
	for _, label := range []string{m.RiskHigh, "120", "8 MiB"} {
		clickSettingsChoice(t, state, label)
	}
	setAISteps(t, state, 50)
	state.Click(hitAISetRedact)
	state.Click(hitAISetHistory)
	db := world.db(t)
	for key, want := range map[string]string{
		"ai.auto_up_to": "high", "ai.max_steps": "50", "ai.context_lines": "120", "ai.attachment_text_mib": "8", "ai.redact": "off", "ai.history": "off",
	} {
		if got := settingValue(t, db, key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}
	want := aiSettings{autoUpTo: risk.High, maxSteps: 50, maxTargets: defaultAITargetLimit, contextLines: 120, maxTextBytes: 8 << 20, redact: false, keepHistory: false, mcpMode: gate.ModeObserve, agentMode: gate.ModeObserve}
	if state.ai.settings != want {
		t.Fatalf("settings = %+v, want %+v", state.ai.settings, want)
	}
	if world.changed != 6 {
		t.Fatalf("the application was told %d times, want 6", world.changed)
	}
	state.Close()
	again := world.open(t)
	if again.ai.settings != want {
		t.Fatalf("a new window has %+v, want %+v", again.ai.settings, want)
	}
	canvas, _ := paintedSettings(again)
	for _, id := range []gfx.ID{hitAISetRedact, hitAISetHistory} {
		if hit, ok := hitByID(canvas, id); !ok || hit.Checked {
			t.Errorf("switch %d should be off: %+v", id, hit)
		}
	}
	// And back.
	clickSettingsChoice(t, again, m.RiskLow)
	setAISteps(t, again, 12)
	clickSettingsChoice(t, again, m.ContextOff)
	clickSettingsChoice(t, again, "4 MiB")
	again.Click(hitAISetRedact)
	again.Click(hitAISetHistory)
	if got, want := again.ai.settings, (aiSettings{autoUpTo: risk.Low, maxSteps: 12, maxTargets: defaultAITargetLimit, contextLines: 0, maxTextBytes: attach.MaxTextBytes, redact: true, keepHistory: true, mcpMode: gate.ModeObserve, agentMode: gate.ModeObserve}); got != want {
		t.Fatalf("settings = %+v, want %+v", got, want)
	}
}

func paintedSettings(state *State) (*gfx.Canvas, []string) {
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	var texts []string
	for _, text := range canvas.Texts() {
		texts = append(texts, text.Value)
	}
	return &canvas, texts
}

func TestAIBehaviourChoiceMovesWithArrowKeys(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	current := settingsChoiceHit(t, state, state.messages.AISettings.RiskLow)
	result := windowKeyRoutes(state, gfx.KeyEvent{Target: current.ID, Key: gfx.KeyRight})
	if !result.Handled || !result.FocusVisible || result.Focus.IsZero() || result.Activate != result.Focus {
		t.Fatalf("Right in the risk choice = %+v", result)
	}
	// The rove carries out the choice as a click: the event pass applies it.
	var canvas gfx.Canvas
	canvas.BeginEventPass(result.Activate, gfx.ClickInfo{})
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3400})
	canvas.EndEventPass()
	if state.ai.settings.autoUpTo != risk.Medium {
		t.Fatalf("risk after Right = %v, want medium", state.ai.settings.autoUpTo)
	}
	if got := settingValue(t, world.db(t), "ai.auto_up_to"); got != "medium" {
		t.Fatalf("stored risk = %q, want medium", got)
	}
}

func TestAIClearHistoryAsksFirst(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	db := world.db(t)
	conversation, err := db.CreateConversation("hello", "")
	if err != nil {
		t.Fatal(err)
	}
	state.ai.conv = conversation.ID
	state.ai.items = []aiItem{{kind: aiUser, text: "hello"}}
	state.ai.history = []llm.Message{{Role: llm.RoleUser, Text: "hello"}}

	state.Click(hitAISetClearHistory)
	_, texts := world.paint()
	if state.ai.cfg.dialog != aiDialogClear || !contains(texts, state.messages.AISettings.ClearTitle) {
		t.Fatalf("no confirmation: dialog=%d texts=%v", state.ai.cfg.dialog, texts)
	}
	state.Click(hitAISetConfirmCancel)
	if list, _ := db.Conversations("", 0); len(list) != 1 || len(state.ai.items) != 1 {
		t.Fatalf("cancel changed things: %v items=%d", list, len(state.ai.items))
	}

	state.Click(hitAISetClearHistory)
	state.Click(hitAISetConfirmAction)
	if list, _ := db.Conversations("", 0); len(list) != 0 {
		t.Fatalf("conversations after clearing: %v", list)
	}
	if len(state.ai.items) != 0 || len(state.ai.history) != 0 || state.ai.conv != 0 {
		t.Fatalf("the panel was not reset: items=%d history=%d conv=%d", len(state.ai.items), len(state.ai.history), state.ai.conv)
	}
	_, texts = world.paint()
	if !contains(texts, state.messages.AISettings.ClearHistoryDone) {
		t.Fatalf("no confirmation text: %v", texts)
	}
	// While a request runs the button is inert.
	state.ai.run = &aiRun{cancel: func() {}}
	state.Click(hitAISetClearHistory)
	if state.ai.cfg.dialog != aiDialogNone {
		t.Fatal("the question opened during a request")
	}
	state.ai.run = nil
}

func TestAIExternalAccessSettingsPersistAndCopy(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.selectSettingsCategory(settingsMCP)
	db := world.db(t)
	_, texts := world.paint()
	if !contains(texts, state.messages.AISettings.MCPOff) {
		t.Fatalf("the endpoint should say it is off: %v", texts)
	}
	state.Click(hitAISetMCPEnabled)
	clickSettingsChoice(t, state, state.messages.AISettings.MCPModeAsk)
	if settingValue(t, db, "ai.mcp.enabled") != "on" || settingValue(t, db, "ai.mcp.mode") != "ask" {
		t.Fatal("the MCP choices are not stored")
	}
	if !state.ai.settings.mcpEnabled || state.ai.settings.mcpMode != gate.ModeAsk || world.changed != 2 {
		t.Fatalf("settings=%+v changed=%d", state.ai.settings, world.changed)
	}
	_, texts = world.paint()
	if !contains(texts, state.messages.AISettings.MCPNotRunning) {
		t.Fatalf("not running is not said: %v", texts)
	}
	// Nothing to copy until the server runs.
	canvas, _ := world.paint()
	if hit, ok := hitByID(canvas, hitAISetMCPCopy); !ok || !hit.Disabled {
		t.Fatalf("copy should be disabled: %+v", hit)
	}
	state.Click(hitAISetMCPCopy)
	if len(world.clip) != 0 {
		t.Fatalf("copied %v with no server", world.clip)
	}

	state.ai.mcpAddr, state.ai.mcpToken = "127.0.0.1:4455", "tok-"+strings.Repeat("x", 30)
	canvas, texts = world.paint()
	if !contains(texts, "http://127.0.0.1:4455/mcp") {
		t.Fatalf("the endpoint is not shown: %v", texts)
	}
	for _, text := range texts {
		if strings.Contains(text, state.ai.mcpToken) {
			t.Fatalf("the token is painted: %q", text)
		}
	}
	if hit, ok := hitByID(canvas, hitAISetMCPCopy); !ok || hit.Disabled {
		t.Fatalf("copy should be enabled: %+v", hit)
	}
	state.Click(hitAISetMCPCopy)
	want := `claude mcp add --transport http motty http://127.0.0.1:4455/mcp --header "Authorization: Bearer ` + state.ai.mcpToken + `"`
	if len(world.clip) != 1 || world.clip[0] != want {
		t.Fatalf("clipboard = %q, want %q", world.clip, want)
	}
	_, texts = world.paint()
	if !contains(texts, state.messages.AISettings.MCPCopied) {
		t.Fatalf("no confirmation: %v", texts)
	}

	// Resetting the token clears it, so the application makes a new one.
	if err := db.SetSetting("ai.mcp.token", "old-token"); err != nil {
		t.Fatal(err)
	}
	before := world.changed
	state.Click(hitAISetMCPReset)
	if settingValue(t, db, "ai.mcp.token") != "" || world.changed != before+1 {
		t.Fatalf("token=%q changed=%d", settingValue(t, db, "ai.mcp.token"), world.changed)
	}
	clickSettingsChoice(t, state, state.messages.AISettings.MCPModeObserve)
	if settingValue(t, db, "ai.mcp.mode") != "observe" || state.ai.settings.mcpMode != gate.ModeObserve {
		t.Fatal("observe was not stored")
	}
	state.Close()
	if again := world.open(t); !again.ai.settings.mcpEnabled || again.ai.settings.mcpMode != gate.ModeObserve {
		t.Fatalf("a new window has %+v", again.ai.settings)
	}
}

func TestAISettingsPaintInBothLanguages(t *testing.T) {
	for _, language := range []i18n.Language{i18n.English, i18n.Chinese} {
		world := newSettingsWorld(t, newLister("m"))
		state := world.state
		state.setLanguage(language)
		world.addOpenAI(t, "Work", "", "k")
		state.Click(hitAISetFetchModels)
		pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })

		check := func(what string) {
			canvas, texts := world.paint()
			for _, text := range canvas.Texts() {
				if strings.TrimSpace(text.Value) == "" {
					t.Errorf("%v %s: an empty label at %+v", language, what, text.Bounds)
				}
			}
			for _, hit := range canvas.Hits() {
				if tree.Within(hit.ID.Scope(), aiSettingsHits) && hit.Label == "" && hit.Role != 0 {
					t.Errorf("%v %s: hit %d has no accessible name", language, what, hit.ID)
				}
			}
			_ = texts
		}
		check("page")
		if want := state.messages.AISettings.Title; language == i18n.Chinese && want != "AI 助手" {
			t.Fatalf("title = %q", want)
		}
		state.Click(hitAISetProviderEdit.At(0))
		check("provider dialog")
		state.Click(hitAISetFormCancel)
		state.Click(hitAISetProviderDelete.At(0))
		check("delete question")
		state.Click(hitAISetConfirmCancel)
		state.Click(hitAISetClearHistory)
		check("clear question")
		state.Click(hitAISetConfirmCancel)
		state.Close()
	}
}

// A provider row is a pointer target for choosing the provider, and it holds a
// switch and its own buttons. A press on one of them belongs to that control,
// not to the row around it; a press on the rest of the row still chooses the
// provider. The driver delivers real pointer events, so a hit painted over the
// controls, or a row that stopped taking presses, fails this.
func TestAIProviderRowPressesReachItsOwnControls(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	world.addOpenAI(t, "Alpha", "", "k")
	world.addOpenAI(t, "Beta", "", "k")
	state := world.state
	provider := state.ai.providers[1]
	driver := modalEventDriverSize(t, state, 1400, 900)

	clickPaintedHit(t, driver, hitAISetProviderRow.At(1))
	if state.ai.cfg.selected != provider.ID {
		t.Fatalf("a press on the row chose %q, want %q", state.ai.cfg.selected, provider.ID)
	}

	wasEnabled := state.ai.providers[1].Enabled
	clickPaintedHit(t, driver, hitAISetProviderSwitch.At(1))
	if state.ai.providers[1].Enabled == wasEnabled {
		t.Fatal("a press on the switch did not toggle the provider")
	}

	clickPaintedHit(t, driver, hitAISetProviderEdit.At(1))
	if state.ai.cfg.dialog != aiDialogProvider || state.ai.cfg.editID != provider.ID {
		t.Fatalf("a press on Edit opened dialog %v for %q, want the provider dialog for %q",
			state.ai.cfg.dialog, state.ai.cfg.editID, provider.ID)
	}
	state.Click(hitAISetFormCancel)
	driver.Paint()

	clickPaintedHit(t, driver, hitAISetProviderDelete.At(1))
	if state.ai.cfg.dialog != aiDialogDelete || state.ai.cfg.deleteID != provider.ID {
		t.Fatalf("a press on Delete opened dialog %v for %q, want the delete question for %q",
			state.ai.cfg.dialog, state.ai.cfg.deleteID, provider.ID)
	}
}

func TestAISettingsFocusOrderFollowsThePage(t *testing.T) {
	world := newSettingsWorld(t, newLister("chat-a", "chat-b")) // the first is the default, the second stays switchable
	state := world.state
	world.addOpenAI(t, "Work", "", "k")
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
	state.ai.settings.defaultProvider = "" // Keep the fallback provider's Use button focusable.
	canvas, _ := world.paint()
	// The page's Choices are named in the settings workspace page, not in the
	// application's own block of hit identities.
	workspace := tree.Sub(tree.Feature(shellPageRoot), tree.Name(settingsWorkspacePart))
	stops := func(canvas *gfx.Canvas) []gfx.ID {
		var order []gfx.ID
		for _, hit := range canvas.Hits() {
			onPage := tree.Within(hit.ID.Scope(), aiSettingsHits) || tree.Within(hit.ID.Scope(), workspace)
			if hit.Focusable && onPage && !hit.Disabled {
				order = append(order, hit.ID)
			}
		}
		return order
	}
	choice := func(label string) gfx.ID {
		hit, ok := settingsChoiceIn(canvas, label)
		if !ok {
			t.Fatalf("no settings choice labeled %q", label)
		}
		return hit.ID
	}
	order := stops(canvas)
	// Every control of the category is a page element, so the keyboard visits them
	// as the page reads: top to bottom, left to right. The provider rows, the model-name
	// field and the step count's value are still painted after the page, and are stops too.
	want := []gfx.ID{
		hitAISetProviderEdit.At(0), hitAISetProviderUse.At(0), hitAISetProviderDelete.At(0), hitAISetProviderSwitch.At(0), hitAISetProviderAdd,
		hitAISetFetchModels, hitAISetModelUse.At(1), hitAISetModelSwitch.At(1), hitAISetModelAdd,
		choice(state.messages.AISettings.RiskLow), hitAISetStepsMinus, hitAISetStepsPlus, choice("60"), choice("4 MiB"),
		hitAISetRedact, hitAISetHistory, hitAISetClearHistory,
	}
	for _, id := range []gfx.ID{hitAISetProviderRow.At(0), hitAISetModelInput, hitAISetStepsValue} {
		if !slices.Contains(order, id) {
			t.Errorf("hit %d is not a focus stop; stops: %v", id, order)
		}
	}
	position := -1
	for _, id := range want {
		found := -1
		for index, got := range order {
			if got == id {
				found = index
			}
		}
		if found < 0 {
			// A segmented control is one stop at its selected segment; the
			// unselected ones may not be focusable.
			t.Errorf("hit %d is not a focus stop; stops: %v", id, order)
			continue
		}
		if found <= position {
			t.Errorf("hit %d comes out of order in %v", id, order)
		}
		position = found
	}

	state.selectSettingsCategory(settingsMCP)
	canvas, _ = world.paint()
	order = stops(canvas)
	mcpObserve, ok := settingsChoiceIn(canvas, state.messages.AISettings.MCPModeObserve)
	if !ok {
		t.Fatalf("the external access page has no mode choice: %v", order)
	}
	agentObserve, ok := settingsChoiceIn(canvas, state.messages.AISettings.AgentModeObserve)
	if !ok {
		t.Fatalf("the external access page has no stdio mode choice: %v", order)
	}
	next := 0
	for _, got := range order {
		if next < 4 && got == []gfx.ID{hitAISetMCPEnabled, mcpObserve.ID, hitAISetMCPReset, agentObserve.ID}[next] {
			next++
		}
	}
	if next != 4 {
		t.Fatalf("the external access page's focus stops are %v", order)
	}
}

func TestSettingsPageScrollsToTheAssistantSection(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.selectSettingsCategory(settingsAssistant)
	var canvas gfx.Canvas
	size := gfx.Size{Width: 1200, Height: 700}
	state.Paint(&canvas, size)
	if state.settingsContent <= size.Height {
		t.Fatalf("the page (%v) is not taller than the window", state.settingsContent)
	}
	for range 80 {
		state.scrollSettings(gfx.ScrollEvent{DeltaY: 200, Precise: true})
	}
	canvas = gfx.Canvas{}
	state.Paint(&canvas, size)
	var visible bool
	for _, text := range canvas.Texts() {
		if text.Value == state.messages.AISettings.Instructions && text.Bounds.Y > 0 && text.Bounds.Y < size.Height {
			visible = true
		}
	}
	if !visible {
		t.Fatalf("the last group is not reachable by scrolling (scroll %v of %v)", state.settingsScroll, state.settingsContent)
	}
}

func TestAISettingsDialogBlocksThePageBehindIt(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.Click(hitAISetProviderAdd)
	state.selectSettingsCategory(settingsGeneral)
	driver := modalEventDriver(t, state)
	find := func(label string, role gfx.Role) (gfx.Hit, bool) {
		for _, hit := range driver.Snapshot().Hits {
			if hit.Label == label && hit.Role == role {
				return hit, true
			}
		}
		return gfx.Hit{}, false
	}
	choice, ok := find(state.messages.SettingsLanguageChinese, gfx.RoleRadio)
	if !ok {
		t.Fatal("the General page painted no language choice behind the dialog")
	}
	cancel, ok := find(state.messages.Cancel, gfx.RoleButton)
	if !ok {
		t.Fatal("the dialog painted no Cancel button")
	}
	click := func(hit gfx.Hit) {
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
	}
	before := state.language
	click(choice)
	if state.language != before {
		t.Fatal("a click reached the page behind the dialog")
	}
	click(cancel)
	if state.ai.cfg.dialog != aiDialogNone {
		t.Fatal("cancel did not close the dialog")
	}
	if choice, ok = find(state.messages.SettingsLanguageChinese, gfx.RoleRadio); !ok {
		t.Fatal("the page did not come back after the dialog")
	}
	click(choice)
	if state.language != i18n.Chinese {
		t.Fatal("the page does not work after the dialog")
	}
}

func TestAIStoreFailureIsShownNotHidden(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	// A file where a directory is needed makes the open fail.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	world.options.AIStorePath = filepath.Join(blocker, "ai.db")
	state := world.open(t)
	world.state = state
	_, texts := world.paint()
	if !contains(texts, "could not be opened") && !contains(texts, "无法打开") {
		t.Fatalf("the failure is not shown: %v", texts)
	}
	state.Click(hitAISetProviderAdd)
	if state.ai.cfg.dialog != aiDialogNone {
		t.Fatal("the dialog opened with no database")
	}
}

// pumpSettings runs the window thread's wake-ups until the condition holds.
func pumpSettings(t *testing.T, state *State, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		state.Wake()
		time.Sleep(2 * time.Millisecond)
	}
}

func TestAISavingAProviderListsItsModelsAndPicksAUsableDefault(t *testing.T) {
	fake := newLister("text-embedding-3", "chat-a", "chat-b")
	world := newSettingsWorld(t, fake)
	state := world.state
	state.Click(hitAISetProviderAdd)
	world.typeInto(t, hitAISetFormName, "Work")
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	state.Click(hitAISetFormSubmit)
	pumpSettings(t, state, "the automatic fetch", func() bool { return state.ai.cfg.fetch == nil && state.ai.cfg.fetched })

	provider, model, err := state.aiModel()
	if err != nil || model != "chat-a" || provider.Name != "Work" {
		t.Fatalf("assistant model after saving = %q %v, want chat-a", model, err)
	}
	// The embedding model the provider lists is not one to chat with: it stays
	// out of the list, so two models are offered and only the default is on.
	if total, enabled := state.aiModelsOf(provider.ID); total != 2 || enabled != 1 {
		t.Fatalf("models = %d, enabled = %d, want 2 and only the default", total, enabled)
	}

	// Saving again with nothing that changes how the provider is reached lists nothing.
	calls := fake.calls
	state.Click(hitAISetProviderEdit.At(0))
	world.typeInto(t, hitAISetFormName, " 2")
	state.Click(hitAISetFormSubmit)
	if fake.calls != calls || state.ai.cfg.fetch != nil {
		t.Fatalf("a rename fetched models again (%d -> %d calls)", calls, fake.calls)
	}

	// A new key invalidates the timestamp and refreshes even with a cached catalog.
	state.Click(hitAISetProviderEdit.At(0))
	world.typeInto(t, hitAISetFormKey, "sk-another-key-123")
	state.Click(hitAISetFormSubmit)
	if selected, _ := state.aiSelectedProvider(); state.ai.cfg.fetch == nil || !selected.ModelsRefreshedAt.IsZero() {
		t.Fatal("changing credentials did not invalidate and refresh the catalog")
	}
	pumpSettings(t, state, "the automatic refresh with the new key", func() bool { return state.ai.cfg.fetch == nil })
	if selected, _ := state.aiSelectedProvider(); fake.calls != calls+1 || selected.ModelsRefreshedAt.IsZero() {
		t.Fatal("the new catalog was not recorded")
	}
}

// TestAIAutoFetchModelsRetriesAfterKeyChange verifies that saving the correct
// key retries an automatic request that failed with the previous key.
func TestAIAutoFetchModelsRetriesAfterKeyChange(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testSecretKey {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"gpt-retry"}]}`))
	}))
	defer server.Close()
	world := newSettingsWorldWith(t, nil, func(opts *Options) { opts.AIProvider = nil })
	state := world.state
	state.Click(hitAISetProviderAdd)
	world.typeInto(t, hitAISetFormName, "Work")
	world.typeInto(t, hitAISetFormURL, server.URL)
	world.typeInto(t, hitAISetFormKey, "sk-test-wrong")
	state.Click(hitAISetFormSubmit)
	pumpSettings(t, state, "the failed automatic fetch", func() bool { return state.ai.cfg.fetch == nil })
	if !strings.Contains(state.ai.cfg.fetchErr, "401") {
		t.Fatalf("initial fetch error = %q, want a 401", state.ai.cfg.fetchErr)
	}

	state.Click(hitAISetProviderEdit.At(0))
	editor := state.EditorFor(hitAISetFormKey)
	for editor.RuneCount() > 0 {
		editor.DeleteBackward()
	}
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	state.Click(hitAISetFormSubmit)
	if state.ai.cfg.fetch == nil {
		t.Fatal("saving the corrected key did not retry the fetch")
	}
	pumpSettings(t, state, "the retried automatic fetch", func() bool { return state.ai.cfg.fetch == nil })
	provider, _ := state.aiSelectedProvider()
	models := state.aiModelList(provider.ID)
	if state.ai.cfg.fetchErr != "" || provider.ModelsRefreshedAt.IsZero() || len(models) != 1 || models[0].Name != "gpt-retry" {
		t.Fatalf("retry error = %q, refresh = %v, models = %v", state.ai.cfg.fetchErr, provider.ModelsRefreshedAt, models)
	}
}

// TestAIAutoFetchModelsLeavesVaultUnlockToManualRefresh verifies that opening the
// settings with a locked vault neither starts a fetch nor consumes an attempt.
func TestAIAutoFetchModelsLeavesVaultUnlockToManualRefresh(t *testing.T) {
	world := newSettingsWorld(t, newLister("gpt-test"))
	state := world.state
	provider := store.Provider{ID: "work", Name: "Work", Kind: store.KindOpenAI, HasKey: true, Enabled: true}
	if err := world.db(t).SaveProvider(provider); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.Set(aiKeySecretName(provider.ID), testSecretKey); err != nil {
		t.Fatal(err)
	}
	if err := state.secrets.vault.LegacyForTests("master password"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	state.aiSettingsOpened()
	_, attempted := aiAutoRefreshAttempted.Load(state.aiAutoRefreshKey(provider.ID))
	if state.modal != modalNone || state.ai.cfg.fetch != nil || attempted {
		t.Fatal("opening settings prompted, fetched, or consumed an automatic attempt")
	}
	state.Click(hitAISetFetchModels)
	if state.modal != modalVaultUnlock || state.ai.cfg.fetch != nil {
		t.Fatal("manual refresh did not prompt to unlock the vault")
	}
}

func TestAProviderCanStartFromAPresetAndKeepsAnyNameTypedByHand(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.Click(hitAISetProviderAdd)
	m := state.messages.AISettings
	deepseek := 3
	chooseSelectOption(t, state, m.FormPreset, state.aiPresetLabel(deepseek))
	cfg := &state.ai.cfg
	if cfg.baseURL.String() != aiPresets[deepseek].url || cfg.name.String() != "DeepSeek" || cfg.kind != store.KindOpenAI {
		t.Fatalf("form after choosing DeepSeek: url=%q name=%q kind=%q", cfg.baseURL.String(), cfg.name.String(), cfg.kind)
	}
	// Choosing another preset replaces what the first one put there, and Claude speaks the other API.
	chooseSelectOption(t, state, m.FormPreset, state.aiPresetLabel(0))
	if cfg.name.String() != "Claude" || cfg.kind != store.KindAnthropic || cfg.baseURL.String() != aiPresets[0].url {
		t.Fatalf("form after choosing Claude: url=%q name=%q kind=%q", cfg.baseURL.String(), cfg.name.String(), cfg.kind)
	}
	// A name the user typed is not overwritten.
	cfg.name.SetSelection(text.Range{Start: 0, End: cfg.name.RuneCount()})
	cfg.name.Insert("Work")
	chooseSelectOption(t, state, m.FormPreset, state.aiPresetLabel(1))
	if cfg.name.String() != "Work" || cfg.baseURL.String() != aiPresets[1].url {
		t.Fatalf("form after choosing OpenAI: url=%q name=%q", cfg.baseURL.String(), cfg.name.String())
	}
	world.typeInto(t, hitAISetFormKey, testSecretKey)
	state.Click(hitAISetFormSubmit)
	state.cancelAIFetch()
	var saved store.Provider
	for _, provider := range state.ai.providers {
		if provider.Name == "Work" {
			saved = provider
		}
	}
	if saved.BaseURL != aiPresets[1].url || saved.Kind != store.KindOpenAI {
		t.Fatalf("stored provider %+v", saved)
	}
}

// TestTheProviderPickerIsAsWideAsItsField checks that the picker opens under the
// provider field with the field's two edges, alone and with a sponsor's column beside
// it, in a window the dialog fits and in one too narrow for it: the panel takes its
// width from the field, so it neither hangs past the field nor stops short of it, and
// its columns stay inside it and share it equally.
func TestTheProviderPickerIsAsWideAsItsField(t *testing.T) {
	for _, columns := range []string{"one", "two"} {
		t.Run(columns+" columns", func(t *testing.T) {
			// The picker's columns follow the table: whichever case the shipped
			// table is not, a stand-in makes it.
			saved := aiSponsorPresets
			if columns == "one" {
				aiSponsorPresets = nil
			} else if len(saved) == 0 {
				aiSponsorPresets = []int{aiPresetCustom}
			}
			t.Cleanup(func() { aiSponsorPresets = saved })
			world := newSettingsWorld(t, newLister())
			state := world.state
			state.Click(hitAISetProviderAdd)
			world.paint()
			state.Click(hitAISetFormPreset)
			want := 1
			if columns == "two" {
				want = 2
			}
			for _, size := range []gfx.Size{{Width: 1400, Height: 900}, {Width: 720, Height: 900}} {
				var canvas gfx.Canvas
				state.Paint(&canvas, size)
				field, ok := hitByID(&canvas, hitAISetFormPreset)
				if !ok {
					t.Fatalf("the provider field is not painted at %v", size)
				}
				entry, ok := hitByID(&canvas, hitAISetPresetRow.At(aiSupportedPresets[0]))
				if !ok {
					t.Fatalf("the picker's first entry is not painted at %v", size)
				}
				// The panel is the opaque surface the entry sits in: the smallest
				// one that holds it, under the dialog's own.
				hits, panel := canvas.Hits(), gfx.Rect{}
				for i := range hits {
					if hit := &hits[i]; hit.Block && holds(hit.Bounds, entry.Bounds) &&
						(panel.Width == 0 || hit.Bounds.Width < panel.Width) {
						panel = hit.Bounds
					}
				}
				if panel.Width == 0 {
					t.Fatalf("the picker's panel is not painted at %v", size)
				}
				if panel.X != field.Bounds.X || panel.X+panel.Width != field.Bounds.X+field.Bounds.Width {
					t.Fatalf("at %v the picker %v does not line up with its field %v", size, panel, field.Bounds)
				}
				m := state.messages.AISettings
				widths := map[string]float32{}
				for _, hit := range hits {
					if hit.Role != gfx.RoleListBox || hit.Layer <= field.Layer {
						continue
					}
					if hit.Bounds.X < panel.X || hit.Bounds.X+hit.Bounds.Width > panel.X+panel.Width {
						t.Fatalf("at %v the column %q %v runs outside the panel %v", size, hit.Label, hit.Bounds, panel)
					}
					if hit.Label == m.FormPresetSupported || hit.Label == m.FormPresetSponsors {
						widths[hit.Label] = hit.Bounds.Width
					}
				}
				if len(widths) != want {
					t.Fatalf("at %v the picker's columns are %v, not %d", size, widths, want)
				}
				for _, width := range widths {
					if width != widths[m.FormPresetSupported] {
						t.Fatalf("at %v the picker's columns are not as wide as each other: %v", size, widths)
					}
				}
			}
		})
	}
}

// holds says whether outer contains inner.
func holds(outer, inner gfx.Rect) bool {
	return inner.X >= outer.X && inner.Y >= outer.Y && inner.X+inner.Width <= outer.X+outer.Width &&
		inner.Y+inner.Height <= outer.Y+outer.Height
}

// helpHint is the note a field's help icon shows, or empty when there is none.
func helpHint(canvas *gfx.Canvas, id gfx.ID) string {
	hit, ok := hitByID(canvas, id)
	if !ok {
		return ""
	}
	return hit.Hint
}

// TestASponsorEntryFillsTheFormAndOffersWhereToGetAKey checks what a sponsor's
// entry promises: choosing it fills the form with the sponsor's name and address,
// the key row then ends with the button that opens where the sponsor's readers
// get a key, and a provider that is not a sponsor has no such button.
func TestASponsorEntryFillsTheFormAndOffersWhereToGetAKey(t *testing.T) {
	if len(aiSponsorPresets) == 0 {
		t.Skip("no sponsor entry in the preset table")
	}
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings
	var opened []string
	state.options.OpenURL = func(url string) error { opened = append(opened, url); return nil }
	state.Click(hitAISetProviderAdd)
	world.paint()
	index := aiSponsorPresets[0]
	sponsor := aiPresets[index]
	state.Click(hitAISetFormPreset)
	world.paint()
	// The picker's row is picked as a list is: its press chooses it and the form
	// closes the picker after filling.
	clickPageLabel(t, state, gfx.RoleOption, state.aiPresetLabel(index))
	cfg := &state.ai.cfg
	if cfg.baseURL.String() != sponsor.address(state.language) || cfg.name.String() != sponsor.labelIn(state.language) || cfg.kind != sponsor.kind {
		t.Fatalf("form after choosing the sponsor: url=%q name=%q kind=%q", cfg.baseURL.String(), cfg.name.String(), cfg.kind)
	}
	canvas, _ := world.paint()
	if _, ok := hitByID(canvas, hitAISetFormGetKey); !ok {
		t.Fatal("the form filled from a sponsor offers no way to get a key")
	}
	clickPageLabel(t, state, gfx.RoleButton, m.FormGetKey)
	if len(opened) != 1 || opened[0] != sponsor.apiKeyURL {
		t.Fatalf("the button opened %q, not where the sponsor's readers get a key (%q)", opened, sponsor.apiKeyURL)
	}
	// Choosing a provider that is not a sponsor takes the button away.
	state.Click(hitAISetFormPreset)
	world.paint()
	builtin := aiSupportedPresets[0]
	clickPageLabel(t, state, gfx.RoleOption, state.aiPresetLabel(builtin))
	canvas, _ = world.paint()
	if _, ok := hitByID(canvas, hitAISetFormGetKey); ok {
		t.Fatalf("the form filled from %q offers a way to get a key", state.aiPresetLabel(builtin))
	}
}

// TestTheProviderFormKeepsItsFieldNotesInAHelpIcon checks where the notes that
// explain a field went: the proxy's protocols and the route a request format
// sends to are the tip of the help icon beside the title, not a line on the form.
func TestTheProviderFormKeepsItsFieldNotesInAHelpIcon(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	m := state.messages.AISettings
	state.Click(hitAISetProviderAdd)
	canvas, texts := world.paint()
	if hint := helpHint(canvas, hitAISetFormProxyHelp); hint != m.FormProxyHelp {
		t.Fatalf("the proxy title's help icon shows %q, not the proxy note", hint)
	}
	if hint := helpHint(canvas, hitAISetFormFormatHelp); hint != m.FormFormatChatRoute {
		t.Fatalf("the format title's help icon shows %q, not the route of the chosen format", hint)
	}
	if contains(texts, m.FormProxyHelp) || contains(texts, m.FormFormatChatRoute) {
		t.Fatalf("the notes are still painted as lines on the form: %v", texts)
	}
}

func TestEditingAProviderOffersNoPresets(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	provider := world.addOpenAI(t, "Mine", "https://example.test/v1", "k")
	world.state.aiOpenProviderForm(provider.ID)
	canvas, _ := world.paint()
	if hasLabel(canvas, world.state.messages.AISettings.FormPreset, gfx.RoleCombobox) {
		t.Fatal("the preset list is offered while editing")
	}
}

func TestAskAgentModeSurvivesAReload(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.setAIMode(agent.ModeAgent)
	if got := settingValue(t, world.db(t), "ai.mode"); got != "agent" {
		t.Fatalf("stored ai.mode = %q", got)
	}
	state.ai.mode = agent.ModeAsk // as a fresh window starts
	state.reloadAI()
	if state.ai.mode != agent.ModeAgent {
		t.Fatalf("reloaded mode = %v, want Agent", state.ai.mode)
	}
	state.setAIMode(agent.ModeAsk)
	if got := settingValue(t, world.db(t), "ai.mode"); got != "ask" {
		t.Fatalf("stored ai.mode = %q, want ask", got)
	}
}

// The step field keeps its digits-only restriction after an edit ends. The editor
// is made anew each time the edit opens, and a restriction set once on another
// editor would not follow it.
func TestAIStepsFieldKeepsItsRestrictionAfterAnEdit(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	setAISteps(t, state, 7)
	state.Click(hitAISetStepsValue)
	var canvas gfx.Canvas
	state.Paint(&canvas, gfx.Size{Width: 1400, Height: 3200})
	input := state.WindowConfig(app.Config{}).TextInput(app.TextInputContext{ID: hitAISetStepsValue})
	if input == nil {
		t.Fatal("the step field has no page editor")
	}
	input.Editor.Insert("abc12x3")
	if got := input.Editor.String(); got != "123" {
		t.Fatalf("the step field accepted %q, want the digits only", got)
	}
	state.Key(gfx.KeyEvent{Target: hitAISetStepsValue, Key: gfx.KeyEnter})
	if got := state.ai.settings.maxSteps; got != 123 {
		t.Fatalf("typed 123 steps = %d", got)
	}
}

func TestMCPPortSettingAcceptsFixedAndAutomaticModes(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	state.selectSettingsCategory(settingsMCP)

	state.Click(hitAISetMCPPort)
	world.typeInto(t, hitAISetMCPPort, "45678")
	state.Key(gfx.KeyEvent{Target: hitAISetMCPPort, Key: gfx.KeyEnter})
	if got := state.ai.settings.mcpPort; got != 45678 || settingValue(t, world.db(t), "ai.mcp.fixed_port") != "45678" {
		t.Fatalf("fixed MCP port = %d, stored %q", got, settingValue(t, world.db(t), "ai.mcp.fixed_port"))
	}

	state.Click(hitAISetMCPPort)
	world.typeInto(t, hitAISetMCPPort, "65536")
	state.Key(gfx.KeyEvent{Target: hitAISetMCPPort, Key: gfx.KeyEnter})
	if state.ai.settings.mcpPort != 45678 || state.ai.cfg.notice != state.messages.AISettings.MCPPortInvalid {
		t.Fatalf("invalid port changed the setting or was not reported: port=%d notice=%q", state.ai.settings.mcpPort, state.ai.cfg.notice)
	}

	state.Click(hitAISetMCPPort)
	editor := state.EditorFor(hitAISetMCPPort)
	if editor == nil {
		t.Fatal("the MCP port field has no editor")
	}
	for editor.RuneCount() > 0 {
		editor.DeleteBackward()
	}
	state.Key(gfx.KeyEvent{Target: hitAISetMCPPort, Key: gfx.KeyEnter})
	if state.ai.settings.mcpPort != 0 || settingValue(t, world.db(t), "ai.mcp.fixed_port") != "" {
		t.Fatalf("clearing the MCP port did not restore automatic selection: port=%d stored=%q", state.ai.settings.mcpPort, settingValue(t, world.db(t), "ai.mcp.fixed_port"))
	}
}

// TestAIModelInUseFilter clicks the filter and checks that it keeps only the active model.
func TestAIModelInUseFilter(t *testing.T) {
	world := newSettingsWorld(t, newLister("gpt-4o", "gpt-4o-mini"))
	state := world.state
	provider := world.addOpenAI(t, "Work", "", "k")
	state.Click(hitAISetFetchModels)
	pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
	if err := world.db(t).SetDefaultModel(provider.ID, "gpt-4o-mini"); err != nil {
		t.Fatal(err)
	}
	state.reloadAI()
	driver := modalEventDriver(t, state)
	for _, hit := range driver.Snapshot().Hits {
		if hit.Role != gfx.RoleRadio || hit.Label != state.messages.AISettings.ModelDefault {
			continue
		}
		if err := driver.Click(hit.Bounds.X+hit.Bounds.Width/2, hit.Bounds.Y+hit.Bounds.Height/2); err != nil {
			t.Fatal(err)
		}
		models := state.aiFilteredModels(provider.ID)
		if len(models) != 1 || models[0].Name != "gpt-4o-mini" {
			t.Fatalf("in-use filter returned %v, want only gpt-4o-mini", models)
		}
		return
	}
	t.Fatal("in-use filter button not found")
}

// TestAIModelFilterAndSortLayout verifies that the model filter choice and the
// sort select never overlap or leave the settings workspace, and that neither is
// squeezed away, at every tested width and language. When the card is too
// narrow for both on one row the sort select moves to the row below.
func TestAIModelFilterAndSortLayout(t *testing.T) {
	for _, language := range []i18n.Language{i18n.Chinese, i18n.TraditionalChinese, i18n.English} {
		world := newSettingsWorld(t, newLister("gpt-4o", "gpt-4o-mini"))
		state := world.state
		state.setLanguage(language)
		world.addOpenAI(t, "Work", "", "k")
		state.Click(hitAISetFetchModels)
		pumpSettings(t, state, "the fetch", func() bool { return state.ai.cfg.fetch == nil })
		m := state.messages.AISettings
		wantSortLabel := "模型排序"
		if language == i18n.English {
			wantSortLabel = "Sort models"
		}

		for _, winWidth := range []float32{800, 960, 1024, 1200, 1400} {
			var canvas gfx.Canvas
			state.Paint(&canvas, gfx.Size{Width: winWidth, Height: 900})
			workspace := state.settingsWorkspaceBounds(gfx.Rect{Width: winWidth, Height: 900})
			if !slices.ContainsFunc(canvas.Texts(), func(painted gfx.Text) bool { return painted.Value == wantSortLabel }) {
				t.Errorf("[%v w=%.0f] sort text %q is missing", language, winWidth, wantSortLabel)
			}

			var filterRight, filterY, sortLeft, sortRight, sortY float32 = 0, -1, 0, 0, -1
			var sortLabels, sortControls int
			for _, hit := range canvas.Hits() {
				switch {
				case hit.Role == gfx.RoleRadio && strings.HasPrefix(hit.Label, m.ModelFilterAll):
					filterY = hit.Bounds.Y
				case hit.ID == hitAISetModelSort && hit.IsLabel:
					sortLabels++
					if hit.Label != wantSortLabel {
						t.Errorf("[%v w=%.0f] sort label = %q, want %q", language, winWidth, hit.Label, wantSortLabel)
					}
				case hit.ID == hitAISetModelSort && hit.Role == gfx.RoleCombobox:
					sortControls++
					if hit.Label != wantSortLabel {
						t.Errorf("[%v w=%.0f] sort combobox name = %q, want %q", language, winWidth, hit.Label, wantSortLabel)
					}
					sortLeft, sortRight, sortY = hit.Bounds.X, hit.Bounds.X+hit.Bounds.Width, hit.Bounds.Y
				}
			}
			if sortLabels != 1 || sortControls != 1 {
				t.Fatalf("[%v w=%.0f] expected one sort control and its associated label, got %d controls and %d labels", language, winWidth, sortControls, sortLabels)
			}
			if filterY < 0 || sortY < 0 {
				t.Fatalf("[%v w=%.0f] filter or sort control not found (filterY=%.1f, sortY=%.1f)", language, winWidth, filterY, sortY)
			}
			// The filter is a Choice whose options are separate hits on the row of
			// the first one; its right edge is the last of them.
			for _, hit := range canvas.Hits() {
				if hit.Role == gfx.RoleRadio && hit.Bounds.Y == filterY {
					filterRight = max(filterRight, hit.Bounds.X+hit.Bounds.Width)
				}
			}
			sameRow := filterY == sortY
			if sameRow && filterRight > sortLeft {
				t.Errorf("[%v w=%.0f] filter right=%.1f overlaps sort left=%.1f", language, winWidth, filterRight, sortLeft)
			}
			if !sameRow && sortY < filterY {
				t.Errorf("[%v w=%.0f] sort row %.1f is above the filter row %.1f", language, winWidth, sortY, filterY)
			}
			if sortRight-sortLeft < style.SelectDefaultWidth(state.Theme().Metrics) {
				t.Errorf("[%v w=%.0f] sort select is squeezed to %.1f, below its own chrome", language, winWidth, sortRight-sortLeft)
			}
			if sortRight > workspace.X+workspace.Width {
				t.Errorf("[%v w=%.0f] sort right=%.1f leaves the workspace edge %.1f", language, winWidth, sortRight, workspace.X+workspace.Width)
			}
		}
	}
}

// TestCustomInstructions verifies the local draft, save and clear flow and prompt boundaries.
func TestCustomInstructions(t *testing.T) {
	world := newSettingsWorld(t, newLister())
	state := world.state
	canvas, _ := world.paint()
	if hit, ok := hitByID(canvas, hitAIInstructions); !ok || !hit.Multiline {
		t.Fatal("missing multiline instructions field")
	}
	const draft = "Use short replies.\n先确认主机。"
	state.ai.cfg.instructions = draft
	state.reloadAISettings()
	if state.ai.settings.instructions != "" || state.ai.cfg.instructions != draft {
		t.Fatal("reload published or discarded the draft")
	}
	state.Click(hitAISaveInstructions)
	again := world.open(t)
	if again.ai.cfg.instructions != draft || again.ai.settings.instructions != draft {
		t.Fatal("instructions did not survive reopening")
	}
	system := agent.DefaultSystem("host", again.ai.settings.instructions)
	if !strings.Contains(system, "Security:") || !strings.Contains(system, draft+"\n\nOpen sessions:\nhost") {
		t.Fatal("expected preferences between the built-in rules and session data")
	}
	limit := strings.Repeat("中", agent.MaxInstructionRunes-1) + "a"
	again.ai.cfg.instructions = limit
	again.Click(hitAISaveInstructions)
	if again.ai.settings.instructions != limit || !strings.Contains(agent.DefaultSystem("", limit), limit) {
		t.Fatal("expected 256 characters to be saved and sent")
	}
	tooLong := limit + "文"
	again.ai.cfg.instructions = tooLong
	again.Click(hitAISaveInstructions)
	if again.ai.settings.instructions != limit || again.ai.cfg.instructions != tooLong {
		t.Fatal("oversized draft changed saved instructions or was truncated")
	}
	if agent.DefaultSystem("", tooLong) != agent.DefaultSystem("", "") {
		t.Fatal("oversized instructions reached the system prompt")
	}
	again.ai.cfg.instructions = ""
	again.Click(hitAISaveInstructions)
	if again.ai.settings.instructions != "" || agent.DefaultSystem("", "  ") != agent.DefaultSystem("", "") {
		t.Fatal("clearing instructions should restore the default prompt")
	}
}
