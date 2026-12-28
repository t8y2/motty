package workbench

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vivaui/viva/app"
	"motty/internal/ftpclient"
)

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
