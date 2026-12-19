package workbench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/vivaui/viva/components"
	"motty/internal/i18n"
	"motty/internal/netclient"
)

const (
	themeRegistryEnvVar        = "MOTTY_THEME_REGISTRY_URL"
	themeTemplateSchemaVersion = 1
	themeTemplateMaxBytes      = 64 * 1024
	themeFetchTimeout          = 15 * time.Second
)

var (
	defaultThemeRegistryURL    = "https://motty.page/themes"
	defaultThemeGalleryBaseURL = aboutDocsURL
)

var (
	errThemeCodeEmpty      = errors.New("theme code is empty")
	errThemeCodeInvalid    = errors.New("theme code is invalid")
	errThemeNotFound       = errors.New("theme template not found")
	errThemePayloadInvalid = errors.New("theme template payload is invalid")
)

type remoteThemeLocalizedText struct {
	En string `json:"en"`
	Zh string `json:"zh"`
}

func (text remoteThemeLocalizedText) forLanguage(lang i18n.Language, fallback string) string {
	switch lang {
	case i18n.Chinese, i18n.TraditionalChinese:
		if trimmed := strings.TrimSpace(text.Zh); trimmed != "" {
			return trimmed
		}
		if trimmed := strings.TrimSpace(text.En); trimmed != "" {
			return trimmed
		}
	default:
		if trimmed := strings.TrimSpace(text.En); trimmed != "" {
			return trimmed
		}
		if trimmed := strings.TrimSpace(text.Zh); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

type remoteThemeVariant struct {
	Colors  map[string]string `json:"colors"`
	Opacity *int              `json:"opacity,omitempty"`
}

type remoteThemeTemplate struct {
	SchemaVersion int                      `json:"schemaVersion"`
	Code          string                   `json:"code"`
	Name          remoteThemeLocalizedText `json:"name"`
	Description   remoteThemeLocalizedText `json:"description"`
	Dark          remoteThemeVariant       `json:"dark"`
	Light         remoteThemeVariant       `json:"light"`
}

func normalizeThemeCode(raw string) (string, error) {
	code := strings.ToLower(strings.TrimSpace(raw))
	if code == "" {
		return "", errThemeCodeEmpty
	}
	if len(code) > 64 {
		return "", errThemeCodeInvalid
	}
	for index := 0; index < len(code); index++ {
		ch := code[index]
		isDigit := ch >= '0' && ch <= '9'
		isLower := ch >= 'a' && ch <= 'z'
		isHyphen := ch == '-'
		if index == 0 && !isDigit && !isLower {
			return "", errThemeCodeInvalid
		}
		if !isDigit && !isLower && !isHyphen {
			return "", errThemeCodeInvalid
		}
	}
	return code, nil
}

func validateRemoteThemeVariant(variant remoteThemeVariant) (*applicationThemeVariant, error) {
	if len(variant.Colors) == 0 {
		return nil, errThemePayloadInvalid
	}
	known := make(map[string]struct{}, len(applicationColors))
	for _, token := range applicationColors {
		known[token.key] = struct{}{}
	}
	normalized := make(map[string]string, len(applicationColors))
	for key, raw := range variant.Colors {
		if _, ok := known[key]; !ok {
			continue
		}
		parsed, ok := components.ParseColorHex(strings.TrimSpace(raw), false)
		if !ok {
			return nil, fmt.Errorf("%w: invalid color %q for %s", errThemePayloadInvalid, raw, key)
		}
		normalized[key] = applicationColorHex(parsed)
	}
	for _, token := range applicationColors[:applicationPrimaryColors] {
		if _, ok := normalized[token.key]; !ok {
			return nil, fmt.Errorf("%w: missing primary color %s", errThemePayloadInvalid, token.key)
		}
	}
	result := &applicationThemeVariant{
		BaseColors: normalized,
	}
	if variant.Opacity != nil {
		if *variant.Opacity < 0 || *variant.Opacity > 100 {
			return nil, fmt.Errorf("%w: opacity out of range", errThemePayloadInvalid)
		}
		if *variant.Opacity < 100 {
			opacity := *variant.Opacity
			result.Opacity = &opacity
		}
	}
	return result, nil
}

func parseThemeTemplate(data []byte, expectedCode string) (*remoteThemeTemplate, *applicationThemeVariant, *applicationThemeVariant, error) {
	var tpl remoteThemeTemplate
	if err := json.Unmarshal(data, &tpl); err != nil {
		return nil, nil, nil, fmt.Errorf("%w: %v", errThemePayloadInvalid, err)
	}
	if tpl.SchemaVersion != themeTemplateSchemaVersion {
		return nil, nil, nil, fmt.Errorf("%w: unsupported schema version %d", errThemePayloadInvalid, tpl.SchemaVersion)
	}
	code := strings.ToLower(strings.TrimSpace(tpl.Code))
	if code == "" {
		code = expectedCode
	}
	if expectedCode != "" && code != expectedCode {
		return nil, nil, nil, fmt.Errorf("%w: code mismatch", errThemePayloadInvalid)
	}
	tpl.Code = code
	dark, err := validateRemoteThemeVariant(tpl.Dark)
	if err != nil {
		return nil, nil, nil, err
	}
	light, err := validateRemoteThemeVariant(tpl.Light)
	if err != nil {
		return nil, nil, nil, err
	}
	return &tpl, dark, light, nil
}

func fetchThemeTemplate(ctx context.Context, client *http.Client, baseURL, code string) (*remoteThemeTemplate, *applicationThemeVariant, *applicationThemeVariant, error) {
	if client == nil {
		client = netclient.Client(themeFetchTimeout)
	}
	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/" + code + ".json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, nil, nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil, nil, errThemeNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, themeTemplateMaxBytes+1))
	if err != nil {
		return nil, nil, nil, err
	}
	if len(body) > themeTemplateMaxBytes {
		return nil, nil, nil, errThemePayloadInvalid
	}
	return parseThemeTemplate(body, code)
}

func (state *State) themeRegistryBaseURL() string {
	if url := strings.TrimSpace(state.options.ThemeRegistryURL); url != "" {
		return url
	}
	if url := strings.TrimSpace(os.Getenv(themeRegistryEnvVar)); url != "" {
		return url
	}
	return defaultThemeRegistryURL
}

func (state *State) themeGalleryURL() string {
	lang := "en"
	if state.language == i18n.Chinese || state.language == i18n.TraditionalChinese {
		lang = "zh"
	}
	return strings.TrimRight(defaultThemeGalleryBaseURL, "/") + "/" + lang + "/themes"
}

func (state *State) applyRemoteThemeTemplate(tpl *remoteThemeTemplate, dark, light *applicationThemeVariant) {
	state.appearanceMode = appearanceCustom
	state.applicationTheme.Dark = dark.clone()
	state.applicationTheme.Light = light.clone()
	state.applicationTheme.TemplateID = tpl.Code
	state.refreshApplicationTheme()
	state.save()
}

func (state *State) importThemeByCode(rawCode string, direct bool) {
	uiState := &state.applicationThemeUI
	if uiState.importing {
		return
	}
	m := state.messages.Themes
	code, err := normalizeThemeCode(rawCode)
	if err != nil {
		uiState.importStatus = ""
		uiState.proxyFailed = false
		if errors.Is(err, errThemeCodeEmpty) {
			uiState.importError = m.ThemeCodeEmpty
		} else {
			uiState.importError = m.ThemeCodeInvalid
		}
		if invalidate := state.options.Invalidate; invalidate != nil {
			invalidate()
		}
		return
	}
	uiState.codeField.SetText(code)
	uiState.importing = true
	uiState.fetchSerial++
	serial := uiState.fetchSerial
	uiState.importError = ""
	uiState.proxyFailed = false
	uiState.importStatus = m.ThemeCodeImporting
	if invalidate := state.options.Invalidate; invalidate != nil {
		invalidate()
	}

	baseURL := state.themeRegistryBaseURL()
	client := state.options.ThemeHTTPClient
	if client == nil {
		if direct {
			client = netclient.DirectClient(themeFetchTimeout)
		} else {
			client = netclient.Client(themeFetchTimeout)
		}
	}

	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), themeFetchTimeout)
		defer cancel()
		tpl, dark, light, fetchErr := fetchThemeTemplate(ctx, client, baseURL, code)
		state.aiPost(func(state *State) {
			if state.closed || serial != state.applicationThemeUI.fetchSerial {
				return
			}
			ctl := &state.applicationThemeUI
			ctl.importing = false
			if state.appearanceMode != appearanceCustom {
				ctl.importStatus = ""
				return
			}
			messages := state.messages.Themes
			if fetchErr != nil {
				ctl.importStatus = ""
				ctl.proxyFailed = !direct && netclient.IsProxyFailure(fetchErr)
				switch {
				case errors.Is(fetchErr, errThemeNotFound):
					ctl.importError = fmt.Sprintf(messages.ThemeCodeNotFoundFmt, code)
				case errors.Is(fetchErr, errThemePayloadInvalid):
					ctl.importError = messages.ThemeCodePayloadInvalid
				default:
					ctl.importError = fmt.Sprintf(messages.ThemeCodeImportFailedFmt, fetchErr)
				}
				return
			}
			ctl.proxyFailed = false
			ctl.importError = ""
			state.applyRemoteThemeTemplate(tpl, dark, light)
			name := tpl.Name.forLanguage(state.language, tpl.Code)
			ctl.importStatus = fmt.Sprintf(messages.ThemeCodeImportedFmt, name)
			state.status = ctl.importStatus
		})
	}()
}
