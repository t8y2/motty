package workbench

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"motty/internal/sshconn"
)

type deployTestVault map[string]string

func (v deployTestVault) Get(key string) (string, bool, error) {
	value, ok := v[key]
	return value, ok, nil
}

func TestHostKeyDeployUsesTheLoginEndpointsTOTP(t *testing.T) {
	target := sshconn.Endpoint{Host: "target.example.test", Port: 22, User: "ops"}
	jump := sshconn.Endpoint{Host: "jump.example.test", Port: 2222, User: "ops"}
	task := hostKeyDeployTask{
		logins: map[sshconn.Endpoint]hostKeyDeployLogin{
			target: {password: "target-password", totp: "target-seed"},
			jump:   {password: "jump-password", totp: "jump-seed"},
		},
		secrets: deployTestVault{
			"target-password": "target-password", "target-seed": testOTPSeed,
			"jump-password": "jump-password", "jump-seed": testOTPSeed,
		},
	}
	now := time.Unix(59, 0)
	status := sshconn.Status{Attempt: 1, Questions: []sshconn.Question{{Text: "Password + OTP:", Secret: true}}}
	for _, endpoint := range []sshconn.Endpoint{target, jump} {
		status.Endpoint = endpoint
		want := task.logins[endpoint].password + testOTPCode
		if got, err := task.loginPassword(status, now); err != nil || got != want {
			t.Fatalf("%s did not get its combined login: %v", endpoint.Host, err)
		}
	}
	delete(task.secrets.(deployTestVault), "jump-seed")
	status.Endpoint = jump
	if got, err := task.loginPassword(status, now); err == nil || got != "" {
		t.Fatal("a missing jump seed allowed sending the bare password")
	}
	task.logins[jump] = hostKeyDeployLogin{password: "jump-password"}
	if got, err := task.loginPassword(status, now); err == nil || got != "" {
		t.Fatal("a combined prompt allowed sending the bare jump password with appending disabled")
	}
}

func testDeploySigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	return signer
}

func TestHostKeyDeploymentUsesFreshExactKeyHandshake(t *testing.T) {
	for _, tc := range []struct {
		name                                string
		trust, allowKey, switchAuth         bool
		imported, verified                  bool
		passwords, commands, keyConnections int32
		want                                hostKeyDeployErrorCode
		// stop cancels the job: before it starts, or while the key-only
		// verification is in flight. exit is the install script's status.
		stopBefore, stopVerifying bool
		exit                      uint32
	}{
		{name: "import only", trust: true, allowKey: true, imported: true, passwords: 1, commands: 1},
		{name: "install and verify", trust: true, allowKey: true, switchAuth: true, imported: true, verified: true, passwords: 1, commands: 1, keyConnections: 1},
		{name: "no password fallback after import", trust: true, switchAuth: true, imported: true, passwords: 1, commands: 1, want: hostKeyDeployErrorNotVerified},
		{name: "unknown host receives neither password nor public key", allowKey: true, switchAuth: true, want: hostKeyDeployErrorHostKey},
		{name: "stopped before connecting", trust: true, allowKey: true, switchAuth: true, stopBefore: true, want: hostKeyDeployErrorCanceled},
		{name: "stopped after install", trust: true, allowKey: true, switchAuth: true, imported: true, passwords: 1, commands: 1, stopVerifying: true, want: hostKeyDeployErrorCanceled},
		{name: "symlinked ssh directory", trust: true, allowKey: true, passwords: 1, commands: 1, exit: 24, want: hostKeyDeployErrorNotRegular},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hostSigner := testDeploySigner(t)
			_, rawPrivate, err := ed25519.GenerateKey(rand.Reader)
			if err != nil {
				t.Fatal(err)
			}
			signer, err := ssh.NewSignerFromKey(rawPrivate)
			if err != nil {
				t.Fatal(err)
			}
			block, err := ssh.MarshalPrivateKey(rawPrivate, "synthetic")
			if err != nil {
				t.Fatal(err)
			}
			private := pem.EncodeToMemory(block)
			line := ssh.MarshalAuthorizedKey(signer.PublicKey())
			var installed atomic.Bool
			var passwords, commands, keyConnections atomic.Int32
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			release := make(chan struct{})
			defer close(release)
			auth := &ssh.ServerConfig{
				PasswordCallback: func(_ ssh.ConnMetadata, p []byte) (*ssh.Permissions, error) {
					passwords.Add(1)
					if string(p) != "fixture" {
						return nil, errors.New("wrong password")
					}
					return &ssh.Permissions{}, nil
				},
				PublicKeyCallback: func(_ ssh.ConnMetadata, p ssh.PublicKey) (*ssh.Permissions, error) {
					if tc.stopVerifying {
						// Hold the answer so the client sees the stop, not a refusal.
						cancel()
						<-release
					}
					if !tc.allowKey || !installed.Load() || !bytes.Equal(line, ssh.MarshalAuthorizedKey(p)) {
						return nil, errors.New("key refused")
					}
					return &ssh.Permissions{Extensions: map[string]string{"fixture-key": "yes"}}, nil
				},
			}
			auth.AddHostKey(hostSigner)
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Skipf("loopback listener unavailable: %v", err)
			}
			defer listener.Close()
			go func() {
				for {
					socket, err := listener.Accept()
					if err != nil {
						return
					}
					go func() {
						defer socket.Close()
						conn, channels, requests, err := ssh.NewServerConn(socket, auth)
						if err != nil {
							return
						}
						defer conn.Close()
						// Check a completed public-key authentication, not a probe.
						if conn.Permissions.Extensions["fixture-key"] == "yes" {
							keyConnections.Add(1)
						}
						go ssh.DiscardRequests(requests)
						for pending := range channels {
							if pending.ChannelType() != "session" {
								_ = pending.Reject(ssh.UnknownChannelType, "")
								continue
							}
							ch, reqs, err := pending.Accept()
							if err != nil {
								continue
							}
							go func() {
								defer ch.Close()
								for r := range reqs {
									var request struct{ Command string }
									if r.Type != "exec" || ssh.Unmarshal(r.Payload, &request) != nil || request.Command != hostKeyInstallCommand {
										_ = r.Reply(false, nil)
										continue
									}
									_ = r.Reply(true, nil)
									data, _ := io.ReadAll(io.LimitReader(ch, 4097))
									commands.Add(1)
									if tc.exit != 0 {
										_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{tc.exit}))
										return
									}
									if !bytes.Equal(data, line) {
										_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
										return
									}
									installed.Store(true)
									_, _ = io.WriteString(ch, "motty-key-installed\n")
									_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
									return
								}
							}()
						}
					}()
				}
			}()
			known := filepath.Join(t.TempDir(), "known_hosts")
			if tc.trust {
				if err := os.WriteFile(known, []byte(knownhosts.Line([]string{listener.Addr().String()}, hostSigner.PublicKey())+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			endpoint := sshconn.Endpoint{Host: "127.0.0.1", Port: uint16(listener.Addr().(*net.TCPAddr).Port), User: "fixture"}
			ref := sshconn.StoredKeyPrefix + "fixture"
			task := hostKeyDeployTask{
				host: Host{ID: 7},
				config: sshconn.Config{Host: endpoint.Host, Port: endpoint.Port, User: endpoint.User, KnownHostsPath: known, NoProbes: true,
					Authentication: map[sshconn.Endpoint]sshconn.Authentication{endpoint: {Methods: sshconn.AuthPassword}},
					StoredKey: func(path string) ([]byte, error) {
						if path != ref {
							return nil, errors.New("unexpected key")
						}
						return bytes.Clone(private), nil
					},
				},
				logins: map[sshconn.Endpoint]hostKeyDeployLogin{endpoint: {password: "test-pass"}}, secrets: deployTestVault{"test-pass": "fixture"},
			}
			if tc.stopBefore {
				cancel()
			}
			got := task.deploy(ctx, line, ref, ssh.FingerprintSHA256(signer.PublicKey()), tc.switchAuth)
			// The server reports completed authentication on its own goroutine.
			if got.verified {
				for deadline := time.Now().Add(time.Second); keyConnections.Load() == 0 && time.Now().Before(deadline); {
					time.Sleep(time.Millisecond)
				}
			}
			if got.Imported != tc.imported || got.verified != tc.verified || got.Error != tc.want || passwords.Load() != tc.passwords || commands.Load() != tc.commands || keyConnections.Load() != tc.keyConnections {
				t.Fatalf("result=%+v password attempts=%d installs=%d key connections=%d", got, passwords.Load(), commands.Load(), keyConnections.Load())
			}
		})
	}
}

func TestHostKeyDeploymentOnlySwitchesVerifiedUnchangedProfiles(t *testing.T) {
	state := newTestState(t, testOptions(t))
	host := Host{ID: 44, CatalogID: "fixture-host", Label: "Synthetic", Address: "localhost", Port: 2244, User: "dev", Auth: authPassword}
	host.finish()
	state.hosts = []Host{host}
	const ref = "sshkey:fixture"
	const fingerprint = "SHA256:test-fingerprint"
	state.identities = []identityRecord{{ID: 1, Path: ref, Fingerprint: fingerprint, Stored: true}}
	_, route, _ := state.hostCatalog.sshConfigFor(host, host, state.connectionEnv(nil))
	finish := func(result hostKeyDeployResult, canceled bool) {
		ch := make(chan hostKeyDeployResult, 1)
		ch <- result
		close(ch)
		state.hostKeyDeploy = hostKeyDeployment{running: true, done: ch, ref: ref, fingerprint: fingerprint, canceled: canceled, cancel: func() {}}
		state.pollHostKeyDeployment()
		if state.hostKeyDeploy.running || len(state.hostKeyDeploy.results) != 1 {
			t.Fatal("batch did not finish")
		}
	}
	result := hostKeyDeployResult{HostID: host.ID, Imported: true, host: host, login: host.User, route: route}
	finish(result, false)
	if got := state.hosts[0]; got.Auth != authPassword || got.Identity != "" {
		t.Fatal("import-only or failed verification changed saved authentication")
	}
	result.verified = true
	finish(result, true)
	if got := state.hosts[0]; got.Auth != authPassword || got.Identity != "" {
		t.Fatal("canceled job changed saved authentication")
	}
	state.hosts[0].User = "changed"
	finish(result, false)
	if got := state.hosts[0]; got.Auth != authPassword || got.Identity != "" || got.User != "changed" {
		t.Fatal("stale verification overwrote a host edit")
	}
	state.hosts[0] = host
	finish(result, false)
	if got := state.hosts[0]; got.Auth != authPrivateKey || got.Identity != fingerprint || !state.hostKeyDeploy.results[0].Switched {
		t.Fatalf("verified profile did not switch: auth=%v key=%q error=%s", got.Auth, got.Identity, state.hostKeyDeploy.results[0].Error)
	}
}
