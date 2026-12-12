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
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	"motty/internal/sshconn"
)

func TestHostKeyDeploymentReusesJumpAuthenticationForVerification(t *testing.T) {
	targetSigner := testDeploySigner(t)
	jumpSigner := testDeploySigner(t)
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

	targetListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback listener unavailable: %v", err)
	}
	defer targetListener.Close()
	jumpListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Skipf("loopback listener unavailable: %v", err)
	}
	defer jumpListener.Close()
	targetEndpoint := deployTestEndpoint(targetListener, "target")
	jumpEndpoint := deployTestEndpoint(jumpListener, "jump")

	var installed, jumpAccepted atomic.Bool
	var jumpAuthentications, targetPasswords, commands, keyConnections atomic.Int32
	targetConfig := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			targetPasswords.Add(1)
			if string(password) != "fixture" {
				return nil, errors.New("wrong password")
			}
			return nil, nil
		},
		PublicKeyCallback: func(_ ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if !installed.Load() || !bytes.Equal(line, ssh.MarshalAuthorizedKey(key)) {
				return nil, errors.New("key refused")
			}
			return &ssh.Permissions{Extensions: map[string]string{"fixture-key": "yes"}}, nil
		},
	}
	targetConfig.AddHostKey(targetSigner)
	serveDeployTarget(t, targetListener, targetConfig, line, &installed, &commands, &keyConnections)

	jumpConfig := &ssh.ServerConfig{
		PasswordCallback: func(_ ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			jumpAuthentications.Add(1)
			value := string(password)
			if len(value) != len("jump-secret")+6 || value[:len("jump-secret")] != "jump-secret" {
				return nil, errors.New("missing password and TOTP")
			}
			for _, digit := range value[len("jump-secret"):] {
				if digit < '0' || digit > '9' {
					return nil, errors.New("invalid TOTP")
				}
			}
			secret, valid := parsePasswordTOTP(testOTPSeed)
			if !valid {
				return nil, errors.New("invalid test TOTP seed")
			}
			code := value[len("jump-secret"):]
			now := time.Now()
			if code != secret.Code(now.Add(-30*time.Second)) &&
				code != secret.Code(now) &&
				code != secret.Code(now.Add(30*time.Second)) {
				return nil, errors.New("incorrect TOTP")
			}
			if !jumpAccepted.CompareAndSwap(false, true) {
				return nil, errors.New("jump credential replayed")
			}
			return nil, nil
		},
	}
	jumpConfig.AddHostKey(jumpSigner)
	serveDeployJump(t, jumpListener, jumpConfig, deployEndpointAddress(targetEndpoint))

	known := filepath.Join(t.TempDir(), "known_hosts")
	lines := knownhosts.Line([]string{deployEndpointAddress(targetEndpoint)}, targetSigner.PublicKey()) + "\n" +
		knownhosts.Line([]string{deployEndpointAddress(jumpEndpoint)}, jumpSigner.PublicKey()) + "\n"
	if err := os.WriteFile(known, []byte(lines), 0600); err != nil {
		t.Fatal(err)
	}
	ref := sshconn.StoredKeyPrefix + "fixture"
	task := hostKeyDeployTask{
		host: Host{ID: 7},
		config: sshconn.Config{
			Host: targetEndpoint.Host, Port: targetEndpoint.Port, User: targetEndpoint.User,
			ProxyJumps: []sshconn.Endpoint{jumpEndpoint}, KnownHostsPath: known, NoProbes: true,
			Authentication: map[sshconn.Endpoint]sshconn.Authentication{
				targetEndpoint: {Methods: sshconn.AuthPassword},
				jumpEndpoint:   {Methods: sshconn.AuthPassword},
			},
			StoredKey: func(path string) ([]byte, error) {
				if path != ref {
					return nil, errors.New("unexpected key")
				}
				return bytes.Clone(private), nil
			},
		},
		logins: map[sshconn.Endpoint]hostKeyDeployLogin{
			targetEndpoint: {password: "target-password"},
			jumpEndpoint:   {password: "jump-password", totp: "jump-totp"},
		},
		secrets: deployTestVault{
			"target-password": "fixture",
			"jump-password":   "jump-secret",
			"jump-totp":       testOTPSeed,
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	result := task.deploy(ctx, line, ref, ssh.FingerprintSHA256(signer.PublicKey()), true)
	if result.Error != "" || !result.Imported || !result.verified {
		t.Fatalf("deployment = %+v", result)
	}
	if got := jumpAuthentications.Load(); got != 1 {
		t.Fatalf("jump authentications = %d, want one (no TOTP replay)", got)
	}
	if got := targetPasswords.Load(); got != 1 {
		t.Fatalf("target password authentications = %d, want one", got)
	}
	if got := commands.Load(); got != 1 {
		t.Fatalf("key installation commands = %d, want one", got)
	}
	if got := keyConnections.Load(); got != 1 {
		t.Fatalf("verified key connections = %d, want one", got)
	}
}

func deployTestEndpoint(listener net.Listener, user string) sshconn.Endpoint {
	address := listener.Addr().(*net.TCPAddr)
	return sshconn.Endpoint{Host: address.IP.String(), Port: uint16(address.Port), User: user}
}

func deployEndpointAddress(endpoint sshconn.Endpoint) string {
	return net.JoinHostPort(endpoint.Host, strconv.Itoa(int(endpoint.Port)))
}

func serveDeployTarget(t *testing.T, listener net.Listener, config *ssh.ServerConfig, key []byte, installed *atomic.Bool, commands, keyConnections *atomic.Int32) {
	t.Helper()
	go acceptDeployConnections(listener, func(socket net.Conn) {
		defer socket.Close()
		conn, channels, requests, err := ssh.NewServerConn(socket, config)
		if err != nil {
			return
		}
		defer conn.Close()
		if conn.Permissions != nil && conn.Permissions.Extensions["fixture-key"] == "yes" {
			keyConnections.Add(1)
		}
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			if incoming.ChannelType() != "session" {
				_ = incoming.Reject(ssh.UnknownChannelType, "")
				continue
			}
			channel, requests, err := incoming.Accept()
			if err != nil {
				continue
			}
			go func() {
				defer channel.Close()
				for request := range requests {
					var command struct{ Command string }
					if request.Type != "exec" || ssh.Unmarshal(request.Payload, &command) != nil || command.Command != hostKeyInstallCommand {
						_ = request.Reply(false, nil)
						continue
					}
					_ = request.Reply(true, nil)
					data, _ := io.ReadAll(io.LimitReader(channel, 4097))
					commands.Add(1)
					status := uint32(0)
					if !bytes.Equal(data, key) {
						status = 1
					} else {
						installed.Store(true)
						_, _ = io.WriteString(channel, "motty-key-installed\n")
					}
					_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
					return
				}
			}()
		}
	})
}

func serveDeployJump(t *testing.T, listener net.Listener, config *ssh.ServerConfig, target string) {
	t.Helper()
	go acceptDeployConnections(listener, func(socket net.Conn) {
		defer socket.Close()
		conn, channels, requests, err := ssh.NewServerConn(socket, config)
		if err != nil {
			return
		}
		defer conn.Close()
		go ssh.DiscardRequests(requests)
		for incoming := range channels {
			if incoming.ChannelType() != "direct-tcpip" {
				_ = incoming.Reject(ssh.UnknownChannelType, "")
				continue
			}
			var request struct {
				DestinationHost string
				DestinationPort uint32
				OriginHost      string
				OriginPort      uint32
			}
			if err := ssh.Unmarshal(incoming.ExtraData(), &request); err != nil {
				_ = incoming.Reject(ssh.Prohibited, "invalid forwarding request")
				continue
			}
			address := net.JoinHostPort(request.DestinationHost, strconv.Itoa(int(request.DestinationPort)))
			if address != target {
				_ = incoming.Reject(ssh.Prohibited, "destination refused")
				continue
			}
			remote, err := net.Dial("tcp", address)
			if err != nil {
				_ = incoming.Reject(ssh.ConnectionFailed, "target unavailable")
				continue
			}
			channel, requests, err := incoming.Accept()
			if err != nil {
				_ = remote.Close()
				continue
			}
			go serveDeployDirect(channel, remote, requests)
		}
	})
}

func acceptDeployConnections(listener net.Listener, handle func(net.Conn)) {
	for {
		socket, err := listener.Accept()
		if err != nil {
			return
		}
		go handle(socket)
	}
}

func serveDeployDirect(channel ssh.Channel, remote net.Conn, requests <-chan *ssh.Request) {
	defer channel.Close()
	defer remote.Close()
	go ssh.DiscardRequests(requests)
	uploaded := make(chan struct{})
	go func() {
		_, _ = io.Copy(remote, channel)
		if tcp, ok := remote.(*net.TCPConn); ok {
			_ = tcp.CloseWrite()
		}
		close(uploaded)
	}()
	_, _ = io.Copy(channel, remote)
	_ = channel.CloseWrite()
	<-uploaded
}
