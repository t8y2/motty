package sessionimport

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"

	"motty/internal/ftpclient"
)

const xftpSFTP = "[Connection]\r\nHost=files.example.test\r\nProtocol=1\r\nPort=2222\r\nUserName=ops\r\nDescription=生产\\n文件\r\nPassword=ignored\r\nUserKey=id_test\r\n[Proxy]\r\nHost=proxy.example.test\r\nUserName=proxy\r\n"
const xftpFTP = "[Connection]\r\nHost=download.example.test\r\nProtocol=0\r\nAnonymous=TRUE\r\nAnonymousPasswd=ignored\r\n"

func TestXftpMixedExportKeepsOnlySelectedClient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sessions.XTS")
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(out)
	for name, text := range map[string]string{
		"Xftp\\生产\\文件.XFP":    xftpSFTP,
		"Xftp/下载.xfp":         xftpFTP,
		"Xftp/invalid.xfp":    "[Connection]\nHost=bad.example.test\nProtocol=FTP\nPort=65536",
		"Xftp/unknown.xfp":    "[Connection]\nHost=unknown.example.test\nProtocol=99\nPort=21",
		"Xshell/terminal.xsh": xshellSession,
		"xts.zcf":             "metadata",
	} {
		member, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := member.Write(utf16le(text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}

	result, err := Parse(Xftp, []string{path})
	if err != nil || len(result.Entries) != 2 || result.Skipped != 1 || len(result.Warnings) != 1 || result.Keys != 1 {
		t.Fatalf("Xftp export: %+v, %v", result, err)
	}
	byName := map[string]Entry{}
	for _, e := range result.Entries {
		if e.Password != "" || e.SSHSettings != nil {
			t.Fatal("imported credentials")
		}
		byName[e.Name] = e
	}
	if e := byName["文件"]; e.Protocol != SSH || e.Host != "files.example.test" || e.Port != 2222 || e.User != "ops" || e.Group != "Xftp/生产" || e.Notes != "生产\n文件" {
		t.Errorf("SFTP: %+v", e)
	}
	if e := byName["下载"]; e.Protocol != FTP || e.FTPMode != ftpclient.TLSOff || e.User != "anonymous" || e.Group != "Xftp" {
		t.Errorf("FTP: %+v", e)
	}
	other, err := ParseXshellLaunch(path)
	if err != nil || len(other.Entries) != 1 || other.Entries[0].Name != "terminal" || other.Entries[0].Password != "" {
		t.Fatalf("Xshell export: %+v, %v", other, err)
	}
}

func TestXftpFolderAndSingleFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "lab", "files")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := write(t, dir, "backup.xfp", []byte("[Connection]\nHost=backup.example.test\nProtocol=SFTP\nPort=21\n[Connection:Authentication]\nUserName=backup\nPassword=ignored"))
	write(t, root, "other.xsh", []byte(xshellSession))
	write(t, root, "export.xts", []byte("not an archive"))
	if err := os.Symlink(path, filepath.Join(root, "link.xfp")); err != nil {
		t.Logf("symlinks unavailable: %v", err)
	}
	for input, group := range map[string]string{path: "", root: "lab/files"} {
		result, err := ParseXftp(input)
		if err != nil || len(result.Entries) != 1 || len(result.Warnings) != 0 {
			t.Fatalf("%s: %+v, %v", input, result, err)
		}
		e := result.Entries[0]
		if e.Group != group || e.Protocol != SSH || e.Port != 21 || e.User != "backup" || e.Password != "" {
			t.Fatalf("SFTP on a nonstandard port: %+v", e)
		}
	}
	if _, err := ParseXftp(t.TempDir()); err == nil {
		t.Fatal("accepted empty session folder")
	}
}
