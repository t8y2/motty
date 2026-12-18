package sshconn

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

func TestNormalizeUserScriptsValidation(t *testing.T) {
	raw := []byte("alias ll='ls -la'")
	norm, err := normalizeUserScripts([][]byte{nil, {}, raw, []byte("export A=1\r\nexport B=2\r\n")})
	if err != nil {
		t.Fatalf("normalizeUserScripts: %v", err)
	}
	if len(norm) != 2 {
		t.Fatalf("len(norm) = %d, want 2", len(norm))
	}
	if string(norm[0]) != "alias ll='ls -la'\n" {
		t.Fatalf("norm[0] = %q", norm[0])
	}
	if string(raw) != "alias ll='ls -la'" {
		t.Fatalf("caller slice mutated: %q", raw)
	}
	if string(norm[1]) != "export A=1\nexport B=2\n" {
		t.Fatalf("norm[1] = %q", norm[1])
	}

	if _, err := normalizeUserScripts([][]byte{[]byte("ok\n"), []byte("bad\x00byte")}); !errors.Is(err, ErrUserRCInvalid) {
		t.Fatalf("null-byte err = %v, want ErrUserRCInvalid", err)
	}

	half := bytes.Repeat([]byte("a"), MaxUserRCUploadSize/2)
	if _, err := normalizeUserScripts([][]byte{half, append(bytes.Clone(half), 'b')}); !errors.Is(err, ErrUserRCTooLarge) {
		t.Fatalf("oversize combined err = %v, want ErrUserRCTooLarge", err)
	}

	exact := bytes.Repeat([]byte("a"), MaxUserRCUploadSize-1)
	exact = append(exact, '\n')
	if got, err := normalizeUserScripts([][]byte{exact}); err != nil || len(got) != 1 || len(got[0]) != MaxUserRCUploadSize {
		t.Fatalf("exact limit = (%d, %v), want (len=%d, nil)", len(got), err, MaxUserRCUploadSize)
	}
}

func TestBuildMultiScriptUploadDelimiterCollision(t *testing.T) {
	scripts := [][]byte{
		[]byte("echo ___MOTTY_RC_SPLIT___\n"),
		[]byte("echo second\n"),
	}
	cmd, stdin, files := buildMultiScriptUpload("echo init\n", scripts)
	if len(files) != 2 || files[0] != "rc_0" || files[1] != "rc_1" {
		t.Fatalf("files = %v, want [rc_0 rc_1]", files)
	}
	if !strings.Contains(cmd, "___MOTTY_RC_SPLIT____") {
		t.Fatalf("command did not extend colliding delimiter: %s", cmd)
	}
	if !bytes.Contains(stdin, []byte("\n___MOTTY_RC_SPLIT____\n")) {
		t.Fatalf("stdin missing extended delimiter: %q", stdin)
	}
}

func TestUploadIntegrationAndUserRCValidation(t *testing.T) {
	var conn Conn
	ctx := context.Background()

	if _, err := conn.UploadIntegration(ctx, "/usr/bin/fish", "tok1", "", nil); !errors.Is(err, ErrIntegrationUnsupported) {
		t.Fatalf("fish err = %v, want ErrIntegrationUnsupported", err)
	}
	if _, err := conn.UploadUserRC(ctx, "/bin/sh", "tok1", [][]byte{[]byte("alias a=b\n")}); !errors.Is(err, ErrIntegrationUnsupported) {
		t.Fatalf("sh UploadUserRC err = %v, want ErrIntegrationUnsupported", err)
	}
	if _, err := conn.UploadUserRC(ctx, "/bin/bash", "bad token", [][]byte{[]byte("alias a=b\n")}); !errors.Is(err, ErrIntegrationUnsupported) {
		t.Fatalf("bad token UploadUserRC err = %v, want ErrIntegrationUnsupported", err)
	}
	if _, err := conn.UploadUserRC(ctx, "/bin/bash", "tok1", [][]byte{[]byte("bad\x00rc")}); !errors.Is(err, ErrUserRCInvalid) {
		t.Fatalf("null byte UploadUserRC err = %v, want ErrUserRCInvalid", err)
	}
	if _, err := conn.UploadUserRC(ctx, "/bin/zsh", "tok1", [][]byte{bytes.Repeat([]byte("x"), MaxUserRCUploadSize+1)}); !errors.Is(err, ErrUserRCTooLarge) {
		t.Fatalf("too large UploadUserRC err = %v, want ErrUserRCTooLarge", err)
	}
	if line, err := conn.UploadUserRC(ctx, "/bin/bash", "tok1", [][]byte{nil, {}}); err != nil || line != "" {
		t.Fatalf("empty scripts UploadUserRC = (%q, %v), want (\"\", nil)", line, err)
	}
}

func TestUploadIntegrationAndUserRCCommands(t *testing.T) {
	type cmdRecord struct {
		cmd   string
		stdin string
	}
	var (
		mu      sync.Mutex
		records []cmdRecord
	)
	server := startServer(t, func(server *testServer) {
		server.password = "secret"
		server.version = "SSH-2.0-OpenSSH_9.6p1"
		server.exec = func(string) (string, uint32) { return "kernel=Linux\n", 0 }
		server.command = func(command string, channel ssh.Channel) {
			data, _ := io.ReadAll(channel)
			mu.Lock()
			records = append(records, cmdRecord{cmd: command, stdin: string(data)})
			mu.Unlock()
			_, _ = io.WriteString(channel, "/tmp/motty-shell.TESTDIR\n")
			_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			_ = channel.Close()
		}
	})
	h := connect(t, server)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	line, err := h.conn.UploadIntegration(ctx, "/bin/zsh", "tok_i", "", [][]byte{
		[]byte("export MOTTY_HOST_TAGS='prod'\n"),
		[]byte("alias a='echo A'\n"),
	})
	if err != nil {
		t.Fatalf("UploadIntegration: %v", err)
	}
	if len(records) != 1 {
		t.Fatalf("UploadIntegration command count = %d, want 1", len(records))
	}
	if !strings.Contains(records[0].cmd, `cat > "$d/init"`) ||
		!strings.Contains(records[0].cmd, "awk -v d=") ||
		!strings.Contains(records[0].cmd, `cat > "$d/load" <<'MOTTY_LOAD_EOF'`) ||
		!strings.Contains(records[0].cmd, `. "$_motty_d/rc_0"`) ||
		!strings.Contains(records[0].cmd, `. "$_motty_d/rc_1"`) ||
		!strings.Contains(records[0].cmd, `. "$_motty_d/init"`) {
		t.Fatalf("unexpected UploadIntegration upload command: %s", records[0].cmd)
	}
	wantInstall := `_motty_d='/tmp/motty-shell.TESTDIR'; if [ -r "$_motty_d/load" ]; then . "$_motty_d/load"; else _motty_rc_fail=1; fi; command rm -rf -- '/tmp/motty-shell.TESTDIR' 2>/dev/null; if [ -n "${_motty_rc_fail-}" ]; then printf '\033]7777;motty-rc-fail;tok_i\007'; fi; unset _motty_rc_fail _motty_d`
	if !strings.Contains(line, wantInstall) {
		t.Fatalf("unexpected UploadIntegration activation line: %q", line)
	}

	reloadLine, err := h.conn.UploadUserRC(ctx, "/bin/zsh", "tok_i", [][]byte{
		[]byte("export MOTTY_HOST_TAGS='staging'\n"),
		[]byte("alias b='echo B'\n"),
	})
	if err != nil {
		t.Fatalf("UploadUserRC: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("UploadUserRC command count = %d, want 2", len(records))
	}
	if !strings.Contains(records[1].cmd, "${functions[precmd]} != *__motty_command_finished*") {
		t.Fatalf("UploadUserRC must re-wrap only a precmd that is not ours: %s", records[1].cmd)
	}
	if !strings.Contains(records[1].cmd, "precmd_functions=(${precmd_functions:#$_motty_hook} $_motty_hook)") || strings.Contains(records[1].cmd, "__MOTTY_SUFFIX__") {
		t.Fatalf("UploadUserRC missing zsh precmd_functions reorder or token suffix: %s", records[1].cmd)
	}
	if !strings.Contains(reloadLine, wantInstall) {
		t.Fatalf("unexpected UploadUserRC activation line: %q", reloadLine)
	}
}

func TestIntegrationActivationLengthAndCleanup(t *testing.T) {
	macDir := "/var/folders/ab/cdefghijklmnopqrstuvwxyz123456/T/motty-shell.12345678"
	rcFiles := []string{"rc_0", "rc_1", "rc_2", "rc_3", "rc_4", "rc_5", "rc_6", "rc_7", "rc_8"}
	bashLine := integrationActivation("bash", "tok_mac_1234567890", macDir+"/init", rcFiles, macDir)
	_, line2, ok := strings.Cut(bashLine, "\n")
	if !ok || len(line2) >= 1024 {
		t.Fatalf("bash activation line 2 length = %d (ok=%v), must stay < 1024 for macOS MAX_CANON: %q", len(line2), ok, bashLine)
	}
	zshLine := integrationActivation("zsh", "tok_mac_1234567890", macDir+"/init", rcFiles, macDir)
	if got := IntegrationCleanupCommand(bashLine); got != "command rm -rf -- '"+macDir+"'" {
		t.Fatalf("IntegrationCleanupCommand(bash) = %q", got)
	}
	if got := IntegrationCleanupCommand(zshLine); got != "command rm -rf -- '"+macDir+"'" {
		t.Fatalf("IntegrationCleanupCommand(zsh) = %q", got)
	}
	quotedDir := "/tmp/a'b c/motty-shell.12345678"
	quotedLine := integrationActivation("bash", "tok_q", quotedDir+"/init", rcFiles, quotedDir)
	if got := IntegrationCleanupCommand(quotedLine); got != "command rm -rf -- "+shellQuote(quotedDir) {
		t.Fatalf("IntegrationCleanupCommand(quoted) = %q", got)
	}
	for _, bad := range []string{
		"",
		"rm -rf /",
		" : motty-tok; \n_motty_d='/tmp/not-motty'; if [ -r \"$_motty_d/load\" ]; then . \"$_motty_d/load\"; fi",
		" : motty-tok; \n_motty_d='relative/motty-shell.1'; if [ -r \"$_motty_d/load\" ]; then . \"$_motty_d/load\"; fi",
	} {
		if got := IntegrationCleanupCommand(bad); got != "" {
			t.Fatalf("IntegrationCleanupCommand(%q) = %q, want empty", bad, got)
		}
	}
}
