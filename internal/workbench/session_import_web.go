//go:build js

package workbench

import "github.com/vivaui/viva/gfx"

// The browser build hides importing another client's session files; the full
// implementation (session_import.go, tabby_import.go, xshell_open.go) is
// desktop-only. These stubs keep the shared dialog machinery compiling without
// linking internal/sessionimport.

var (
	sessionImportHits = tree.Feature("session-import")
	hitImportSessions = tree.ID(sessionImportHits, "import-sessions")
)

type sessionImportPassword struct {
	host  Host
	value string
}

type sessionImportPreview struct{}

type mobaEncodingPrompt struct{}

type fileZillaEncryptionPrompt struct{}

func (state *State) clickImportSessions(gfx.ID)       {}
func (state *State) declareImportSessions()           {}
func (state *State) declareMobaEncoding()             {}
func (state *State) declareFileZillaEncryption()      {}
func (state *State) declareSessionImportPreview()     {}
func (state *State) clickMobaEncoding(gfx.ID)         {}
func (state *State) clickFileZillaEncryption(gfx.ID)  {}
func (state *State) clickSessionImportPreview(gfx.ID) {}
func xshellLaunchPath([]string) (string, bool)        { return "", false }
func (state *State) openXshellFile(string)            {}
