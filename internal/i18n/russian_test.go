package i18n

import (
	"fmt"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// Keep the full directive, not just its last letter: indexes, flags, width,
// precision and escaped percent signs are part of the caller's contract.
// A bare percent is also significant in labels like "100%".
var ruDirective = regexp.MustCompile(`%(?:%|[-+# 0]*(?:\[\d+\])?(?:\d+|\*)?(?:\.(?:\[\d+\])?(?:\d+|\*)?)?(?:\[\d+\])?[a-zA-Z])?`)

func TestRussianCatalog(t *testing.T) {
	seen := make(map[string]bool)
	var walk func(string, reflect.Value, reflect.Value)
	walk = func(path string, en, ru reflect.Value) {
		switch en.Kind() {
		case reflect.Struct:
			for i := range en.NumField() {
				name := en.Type().Field(i).Name
				if path != "" {
					name = path + "." + name
				}
				walk(name, en.Field(i), ru.Field(i))
			}
		case reflect.Array:
			for i := range en.Len() {
				walk(fmt.Sprintf("%s[%d]", path, i), en.Index(i), ru.Index(i))
			}
		case reflect.String:
			a, b := en.String(), ru.String()
			if literal, ok := ruLiteral[path]; ok {
				seen[path] = true
				if a != literal || b != literal {
					t.Errorf("%s: expected literal %q, got %q / %q", path, literal, a, b)
				}
			} else {
				plain := ruDirective.ReplaceAllString(b, "")
				if hasHan(b) || (strings.IndexFunc(plain, unicode.IsLetter) >= 0 && !strings.ContainsFunc(plain, func(r rune) bool { return unicode.Is(unicode.Cyrillic, r) })) {
					t.Errorf("%s: review untranslated text %q", path, b)
				}
				if !strings.ContainsFunc(plain, unicode.IsLetter) && a != b {
					t.Errorf("%s: review symbol-only translation %q / %q", path, a, b)
				}
			}
			if strings.Count(a, "\n") != strings.Count(b, "\n") || !slices.Equal(ruDirective.FindAllString(a, -1), ruDirective.FindAllString(b, -1)) {
				t.Errorf("%s: format mismatch %q / %q", path, a, b)
				return
			}
			checkRussianFormat(t, path, b)
		default:
			t.Errorf("%s: unhandled catalog type %s", path, en.Type())
		}
	}
	walk("", reflect.ValueOf(For(English)), reflect.ValueOf(For(Russian)))
	for name := range ruLiteral {
		if !seen[name] {
			t.Errorf("obsolete literal: %s", name)
		}
	}
}

func TestRussianWebMCPWarnings(t *testing.T) {
	m := For(Russian).AISettings
	if runtime.GOOS != "js" {
		// Exercise the browser catalog on native CI too.
		m.webMCP(Russian)
	}
	for _, risk := range []string{"после закрытия страницы", "потере данных", "повреждению системы"} {
		if !strings.Contains(m.MCPAllowAllBody, risk) {
			t.Errorf("full access confirmation omits %q: %s", risk, m.MCPAllowAllBody)
		}
	}
	if !strings.Contains(m.MCPAllowAllWarning, "повторном включении службы") || !strings.Contains(m.MCPAllowAllWarning, "сохранится") {
		t.Errorf("full access warning must explain what persists when re-enabled: %s", m.MCPAllowAllWarning)
	}
}

// Quoted navigation labels must match the titles shown in the UI.
func TestRussianNavigationLabels(t *testing.T) {
	m := For(Russian)
	for _, tc := range []struct {
		field, message, label string
	}{
		{"SSHConfigProxyCommandFmt", m.SSHConfigProxyCommandFmt, m.EditHostTitle + " › " + m.Tools.HostProxyRow},
		{"ProxyProfiles.RowDescription", m.ProxyProfiles.RowDescription, m.Tools.HostProxyRow},
		{"SSHConfigWarningHostKeyCheckingFmt", m.SSHConfigWarningHostKeyCheckingFmt, m.SettingsSSHAcceptNewHostKeys},
	} {
		if !strings.Contains(tc.message, "«"+tc.label+"»") {
			t.Errorf("%s: %q does not reference %q", tc.field, tc.message, tc.label)
		}
	}
}

// Render real catalog formats, including verbs outside fields named *Fmt.
// Proxy command substitutions (%h, %p, %r) belong to SSH, not fmt.
func checkRussianFormat(t *testing.T, path, text string) {
	if !strings.Contains(text, "%") {
		return
	}
	var args []any
	next := 0
	for _, token := range ruDirective.FindAllString(text, -1) {
		switch token {
		case "%h", "%p", "%r", "%":
			return
		case "%%":
			continue
		}
		if token[1] == '[' {
			index, err := strconv.Atoi(token[2:strings.IndexByte(token, ']')])
			if err != nil || index < 1 || index > 100 {
				t.Fatalf("%s: invalid index %s", path, token)
			}
			next = index - 1
		}
		for len(args) <= next {
			args = append(args, nil)
		}
		switch token[len(token)-1] {
		case 's', 'q', 'v':
			args[next] = "host.example"
		case 'd', 'o':
			args[next] = 25
		case 'f':
			args[next] = 1.25
		default:
			t.Fatalf("%s: supply a sample for %q", path, token)
		}
		next++
	}
	if rendered := fmt.Sprintf(text, args...); strings.Contains(rendered, "%!") || strings.Contains(rendered, "MISSING") {
		t.Errorf("%s: %s", path, rendered)
	}
}

// Native language names, protocol/product names, technical abbreviations,
// keyboard labels and literal examples. Match both key and value so an edited
// example or a new English label must be reviewed rather than silently allowed.
var ruLiteral = map[string]string{
	"SettingsLanguageRussian":                      "Русский",
	"AISettings.FormFormatChat":                    "Chat Completions",
	"AISettings.FormFormatResponses":               "Responses",
	"AISettings.FormProxyPH":                       "socks5://user:pass@127.0.0.1:1080",
	"AISettings.MCPViaHTTPShort":                   "HTTP",
	"AISettings.MCPViaStdioShort":                  "stdio",
	"AISettings.ProviderAuthAPIKey":                "x-api-key",
	"AISettings.ProviderAuthBearer":                "Bearer",
	"AISettings.ProviderFormatResponses":           "Responses API",
	"AISettings.ProviderKindClaude":                "Anthropic",
	"About.Viva":                                   "Viva",
	"AuthBitwarden":                                "Bitwarden",
	"AuthKerberos":                                 "Kerberos (GSSAPI)",
	"Autofill.PatternPlaceholder":                  "\\[sudo\\] password for \\w+:",
	"Dashboard.CPU":                                "CPU",
	"Desktop.CtrlAltDel":                           "Ctrl+Alt+Del",
	"Desktop.ProtocolRDP":                          "RDP",
	"Desktop.ProtocolSPICE":                        "SPICE",
	"Desktop.ProtocolVNC":                          "VNC",
	"Desktop.StripTLS":                             "TLS",
	"FieldWebURL":                                  "URL",
	"FieldWebURLPlaceholder":                       "https://example.com",
	"ForwardModeHTTPConnect":                       "HTTP CONNECT",
	"ForwardModeSOCKS5":                            "SOCKS5",
	"ForwardRelayPlaceholder":                      "nc %h %p",
	"HostCatalogExcel.TLS":                         "TLS",
	"HostKeyFingerprint":                           "SHA256",
	"KeyTextPlaceholder":                           "-----BEGIN OPENSSH PRIVATE KEY-----",
	"LabelGitHub":                                  "GitHub",
	"Monitor.CPU":                                  "CPU",
	"Monitor.GPU":                                  "GPU",
	"Monitor.SortCPU":                              "CPU",
	"Monitor.SortPID":                              "PID",
	"ProxyRelayPlaceholder":                        "nc %h %p",
	"SFTPModeToggle":                               "sudo",
	"SSHBrowserChrome":                             "Google Chrome",
	"SSHBrowserChromium":                           "Chromium",
	"SSHBrowserEdge":                               "Microsoft Edge",
	"SessionLogs.ProtocolRDP":                      "RDP",
	"SessionLogs.ProtocolSPICE":                    "SPICE",
	"SessionLogs.ProtocolSSH":                      "SSH",
	"SessionLogs.ProtocolTelnet":                   "Telnet",
	"SessionLogs.ProtocolVNC":                      "VNC",
	"SettingsDemos.CloseExit":                      "exit",
	"SettingsLanguageChinese":                      "简体中文",
	"SettingsLanguageEnglish":                      "English",
	"SettingsLanguageTraditionalChinese":           "繁體中文",
	"SettingsSSHAgentPathPlaceholder":              "~/.1password/agent.sock",
	"SettingsSecX11":                               "X11",
	"SettingsTerminalOptionMeta":                   "Meta (Esc)",
	"Tools.AlgoCustomPlaceholder":                  "aes256-gcm@openssh.com, hmac-sha2-256",
	"Tools.CatMCP":                                 "MCP",
	"Tools.DeleteSequenceCtrlH":                    "Ctrl+H (8)",
	"Tools.DeleteSequenceDEL":                      "DEL (127)",
	"Tools.DeleteSequenceVT220":                    "ESC [3~",
	"Tools.FieldLinePlaceholder":                   "115200 8N1",
	"Tools.FilesEditorMotty":                       "Motty",
	"Tools.FilesEditorVSCode":                      "VS Code",
	"Tools.FilesEditorZed":                         "Zed",
	"Tools.FlowHardware":                           "RTS/CTS",
	"Tools.FlowSoftware":                           "XON/XOFF",
	"Tools.FontPickerSampleSymbols":                "0123456789 {}[]() <> -> == != ~ $ # | iIl1 oO0",
	"Tools.GeneralUpdateSourceCNB":                 "CNB",
	"Tools.GeneralUpdatePackageTarGz":              "tar.gz",
	"Tools.GeneralUpdatePackageDeb":                "deb",
	"Tools.GeneralUpdatePackageRPM":                "rpm",
	"Tools.GistDialogTitle":                        "GitHub Gist",
	"Tools.ImportEncodingSampleGBFmt":              "GB18030: %s",
	"Tools.ImportEncodingSampleUTF8Fmt":            "UTF-8: %s",
	"Tools.ImportGuideURL":                         "https://motty.page/en/docs/connections/hosts-and-authentication#import",
	"Tools.ProtocolADB":                            "ADB",
	"Tools.ProtocolET":                             "ET",
	"Tools.ProtocolFTP":                            "FTP",
	"Tools.ProtocolMosh":                           "Mosh",
	"Tools.ProtocolSSH":                            "SSH",
	"Tools.ProtocolTelnet":                         "Telnet",
	"Tools.ProxyHTTP":                              "HTTP CONNECT",
	"Tools.ProxySOCKS5":                            "SOCKS5",
	"Tools.RemoteColCPU":                           "CPU %",
	"Tools.RemoteColID":                            "ID",
	"Tools.RemoteColPID":                           "PID",
	"Tools.RemoteContainerNetworkColIPv4":          "IPv4",
	"Tools.RemoteContainerNetworkColMAC":           "MAC",
	"Tools.RemoteContainerNetworkFieldPlaceholder": "bridge",
	"Tools.RemoteProcessPID":                       "PID",
	"Tools.RemoteTabCompose":                       "Compose",
	"Tools.SnippetCommandPlaceholder":              "systemctl restart nginx",
	"Tools.SyncConfigure":                          "WebDAV",
	"Tools.SyncConfigureCNB":                       "CNB",
	"Tools.SyncConfigureGist":                      "GitHub",
	"Tools.SyncConfigureGitLab":                    "GitLab",
	"Tools.SyncConfigureGitea":                     "Gitea",
	"Tools.SyncConfigureGitee":                     "Gitee",
	"Tools.SyncConfigureS3":                        "S3",
	"TrayTooltipEmpty":                             "Motty %s",
}
