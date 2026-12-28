package workbench

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/ftpclient"
	"motty/internal/i18n"
)

func TestXftpPartialImportLocalizesWarnings(t *testing.T) {
	dir := t.TempDir()
	var paths []string
	for _, file := range []struct{ name, settings string }{
		{"1-good.xfp", "Host=files.example.test\nProtocol=SFTP"},
		{"2-bad-%s.xfp", "Protocol=FTP"},
		{"3-port.xfp", "Host=files.example.test\nPort=65536"},
	} {
		path := filepath.Join(dir, file.name)
		if err := os.WriteFile(path, []byte("[Connection]\n"+file.settings+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		paths = append(paths, path)
	}
	for _, folder := range []bool{false, true} {
		_, options := newWorld(t)
		options.OpenFiles = func(app.OpenFileOptions) ([]string, error) { return paths, nil }
		options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
		state := newTestState(t, options)
		t.Cleanup(state.Close)
		state.setLanguage(i18n.Russian)
		if folder {
			state.clickImportSessions(hitImportXftpFolder)
		} else {
			state.clickImportSessions(hitImportXftp)
		}
		m := state.messages.Tools
		warnings := state.hostImportResult.warnings
		if state.modal != modalHostImportResult || len(warnings) < 2 ||
			warnings[0] != fmt.Sprintf(m.ImportXftpMissingHostFmt, "2-bad-%s.xfp") ||
			warnings[1] != fmt.Sprintf(m.ImportXftpInvalidPortFmt, "3-port.xfp") {
			t.Errorf("folder=%t: unexpected import warnings: %q", folder, warnings)
		}
	}
}

func TestXftpImportPreservesProtocolsAndSkipsDuplicates(t *testing.T) {
	dir := t.TempDir()
	for name, protocol := range map[string]string{"downloads.xfp": "FTP", "uploads.xfp": "SFTP"} {
		data := "[Connection]\nHost=files.example.test\nUserName=tester\nPassword=ignored\nProtocol=" + protocol + "\n"
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	_, options := newWorld(t)
	options.OpenDirectory = func(app.OpenDirectoryOptions) (string, error) { return dir, nil }
	options.OpenFiles = func(app.OpenFileOptions) ([]string, error) {
		return []string{filepath.Join(dir, "downloads.xfp"), filepath.Join(dir, "uploads.xfp")}, nil
	}
	state := newTestState(t, options)
	t.Cleanup(state.Close)
	before := len(state.hosts)
	state.clickImportSessions(hitImportXftpFolder)
	if state.modal != modalHostImportResult || len(state.hosts) != before+2 {
		t.Fatalf("folder import: modal %v, hosts %d", state.modal, len(state.hosts)-before)
	}
	for _, host := range state.hosts[before:] {
		switch host.Label {
		case "downloads":
			if host.Protocol != protocolFTP || host.FTPMode != ftpclient.TLSOff || host.Port != defaultFTPPort {
				t.Errorf("FTP host: %+v", host)
			}
		case "uploads":
			if !host.isSSH() || host.Port != defaultPort {
				t.Errorf("SFTP host: %+v", host)
			}
		default:
			t.Errorf("unexpected host %q", host.Label)
		}
	}
	state.clickImportSessions(hitImportXftp)
	if state.modal != modalHostImportResult || len(state.hosts) != before+2 {
		t.Fatal("re-importing the same files should skip both hosts")
	}
}
