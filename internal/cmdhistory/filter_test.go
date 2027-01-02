package cmdhistory

import "testing"

// A completion list may only open where the screen proves a shell prompt. When
// the shell's own marker is gone (a nested shell after sudo), a program's
// prompt looks like a prompt too, so the shapes below must be refused.
func TestAProgramsOwnPromptIsNotAShellPrompt(t *testing.T) {
	for _, prompt := range []string{
		">>> ", "> ", ">>", "...> ",
		"In [1]: ", "In [12]: ",
		"--More--", "(END)",
		":", "::",
		"mysql> ", "sqlite> ", "sqlite3> ", "MariaDB [db]> ", "SQL> ",
		"node> ", "irb(main):001:0> ", "[1] pry(main)> ", "postgres=# ", "postgres-# ",
		"MySQL [(none)]> ", "MySQL [shop]> ",
		"127.0.0.1:6379> ", "127.0.0.1:6379[2]> ", "127.0.0.1:6379(TX)> ", "cache.internal:6380> ", "[::1]:6379> ",
		"redis /run/redis.sock> ", "127.0.0.1:6379(subscribed mode)> ",
		"(gdb) ", "(lldb) ", "(Pdb) ", "(dlv) ", "(byebug) ",
	} {
		if !ProgramPrompt(prompt) {
			t.Errorf("%q was not recognised as a program's prompt", prompt)
		}
	}
	for _, prompt := range []string{
		"$ ", "# ", "user@host:~$ ", "root@host:/home/u# ",
		"[deploy@prod ~]$ ", "deploy@prod:~/srv$ ", "❯ ", "➜  ~ ",
		"PS C:\\Users\\me> ",
		"host:~> ", "host:12> ", "(gdb) user@host:~$ ", "(venv) $ ",
	} {
		if ProgramPrompt(prompt) {
			t.Errorf("shell prompt %q was taken for a program's", prompt)
		}
	}
}

// A variable whose name merely starts with "auth" is not a secret key: shell
// scripts routinely compute an HTTP authority (#3396). Real auth key names keep
// being dropped.
func TestSecretKeepsAuthorityOutAndAuthKeysIn(t *testing.T) {
	for _, command := range []string{
		`authority="${url#*://}"`,
		`author_name="Jane Doe"`,
		`authentication=required`,
	} {
		if Secret(command) {
			t.Errorf("Secret(%q) = true, want false", command)
		}
	}
	for _, command := range []string{
		`auth=hunter2`,
		`AUTH_TOKEN=abc`,
		`authToken=abc`,
		`basic_auth=abc`,
		`authorization=Basic abc`,
		`passwd=hunter2`,
		`tailscale up --authkey=tskey-auth-abc123`,
		`tailscale up --authkey tskey-auth-abc123`,
		`sudo tailscale up --auth-key=tskey-auth-abc123`,
		`TS_AUTHKEY=tskey-auth-abc123 tailscaled`,
		`authkey=abc`,
		`tailscale up -authkey tskey-auth-abc123`,
		`set -x TS_AUTHKEY tskey-auth-abc123`,
		`openssl enc -aes-256-cbc -pass pass:hunter2`,
		`docker run -e ARGS='--token=abc' img`,
		`args=(--password hunter2)`,
		`echo tskey-0123456789abcdef0123 > /etc/ts.key`,
	} {
		if !Secret(command) {
			t.Errorf("Secret(%q) = false, want true", command)
		}
	}
}
