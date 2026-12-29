// Throwaway SSH server for end-to-end checks of motty's terminal, SFTP,
// forwarding, and jump-host paths. Password "secret" works for any user, the
// server listens on loopback only, and shells run on a real pty. The first
// argument is the port (default 2222); further arguments are exact loopback
// endpoints that direct-tcpip may reach for jump-host tests. With
// E2E_NO_DIRECT=1 every direct-tcpip request is refused, which makes the server a
// bastion that only offers a shell.
package main

import (
	"bytes"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/creack/pty"
	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// E2ESSHD_HOST_KEY names a file that keeps the server's host key across runs.
// Without it every run makes a new identity, which is fine for a test that
// trusts on first use but useless for a deployment that already remembers one:
// the client would report a changed key on every restart. The file is created
// when it does not exist.
const hostKeyEnv = "E2ESSHD_HOST_KEY"

// hostPrivateKey returns the server's ed25519 identity, from the file named by
// hostKeyEnv when one is configured. A missing file is written, so the next run
// has the same identity.
func hostPrivateKey() (crypto.PrivateKey, error) {
	path := os.Getenv(hostKeyEnv)
	if path == "" {
		_, private, err := ed25519.GenerateKey(rand.Reader)
		return private, err
	}
	if data, err := os.ReadFile(path); err == nil {
		block, _ := pem.Decode(data)
		if block == nil {
			return nil, fmt.Errorf("%s: no PEM block in %s", hostKeyEnv, path)
		}
		key, err := ssh.ParseRawPrivateKey(pem.EncodeToMemory(block))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", hostKeyEnv, err)
		}
		return key, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("%s: %w", hostKeyEnv, err)
	}
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	block, err := ssh.MarshalPrivateKey(private, "motty e2e host")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		return nil, fmt.Errorf("%s: %w", hostKeyEnv, err)
	}
	return private, nil
}

func main() {
	port := "2222"
	if len(os.Args) > 1 {
		port = os.Args[1]
	}
	// Delay replies to reproduce slow RTT probes without delaying shell input.
	var keepAliveReplyDelay time.Duration
	if value := os.Getenv("E2E_KEEPALIVE_DELAY"); value != "" {
		var err error
		keepAliveReplyDelay, err = time.ParseDuration(value)
		if err != nil || keepAliveReplyDelay < 0 {
			log.Fatal("E2E_KEEPALIVE_DELAY must be a non-negative duration")
		}
	}
	// E2ESSHD_DSA_HOST_KEY=1 presents a single ssh-dss host key, standing in for
	// old devices that offer nothing newer.
	var signer ssh.Signer
	if os.Getenv("E2ESSHD_DSA_HOST_KEY") == "1" {
		var err error
		signer, err = newDSAHostSigner()
		if err != nil {
			log.Fatal(err)
		}
	} else {
		private, err := hostPrivateKey()
		if err != nil {
			log.Fatal(err)
		}
		signer, err = ssh.NewSignerFromKey(private)
		if err != nil {
			log.Fatal(err)
		}
	}
	fixture, err := prepareFixture()
	if err != nil {
		log.Fatal(err)
	}
	defer os.RemoveAll(fixture.root)
	certs, err := prepareCerts(fixture.identityPath, fixture.publicKey)
	if err != nil {
		log.Fatal(err)
	}
	hostSigner, hostCALine, err := hostKey(signer)
	if err != nil {
		log.Fatal(err)
	}
	echo, err := startEchoServer()
	if err != nil {
		log.Fatal(err)
	}
	defer echo.Close()
	echoAddress := echo.Addr().String()
	_, echoPort, err := net.SplitHostPort(echoAddress)
	if err != nil {
		log.Fatal(err)
	}
	echoAlias := net.JoinHostPort("echo.gop.test", echoPort)
	allowedTargets := []directTarget{
		{requested: echoAddress, dial: echoAddress},
		{requested: echoAlias, dial: echoAddress},
	}
	for _, target := range os.Args[2:] {
		if err := validateLoopbackTarget(target); err != nil {
			log.Fatal(err)
		}
		allowedTargets = append(allowedTargets, directTarget{requested: target, dial: target})
	}
	// The banner says which server the client thinks it talks to. The default
	// names no real implementation, so the client keeps its shell-integration
	// probes to itself; a test that needs them (path completion reads the
	// shell's own directory) can claim an OpenSSH banner for one run.
	banner := os.Getenv("E2ESSHD_BANNER")
	if banner == "" {
		banner = "SSH-2.0-GopE2E"
	}
	config := &ssh.ServerConfig{
		ServerVersion: banner,
		PublicKeyCallback: func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			// Under E2E_USER_CERT=1 only the certificate the fixture signed is
			// accepted, so a client that falls back to the bare key fails: that
			// is what proves the certificate was the credential.
			accepted := certs.acceptKey(key)
			if certs.userCert == nil && bytes.Equal(key.Marshal(), fixture.publicKey.Marshal()) {
				accepted = true
			}
			if accepted {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		},
	}
	// E2ESSHD_KEX restricts key exchange to a comma-separated list, so a test
	// can stand in for a server that only offers one, old or unusual KEX.
	if kex := os.Getenv("E2ESSHD_KEX"); kex != "" {
		config.KeyExchanges = strings.Split(kex, ",")
	}
	// E2ESSHD_CIPHERS restricts the ciphers to a comma-separated list, so a test
	// can stand in for a server that offers only one cipher the client keeps out
	// of its default offer.
	if ciphers := os.Getenv("E2ESSHD_CIPHERS"); ciphers != "" {
		config.Ciphers = strings.Split(ciphers, ",")
	}
	keyOnly := certs.userCert != nil || len(certs.extraKeys) > 0
	if keyOnly {
		// The certificate and extra-key fixtures must be proven by the key
		// alone, so the password method is refused.
	} else if os.Getenv("E2ESSHD_KBI") == "password" {
		// A PAM-style password login: the account password is the only question
		// of a keyboard-interactive request, as on a default OpenSSH with PAM.
		// Password authentication stays refused.
		config.KeyboardInteractiveCallback = func(meta ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := challenge("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			if len(answers) == 1 && answers[0] == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		}
	} else if os.Getenv("E2ESSHD_KBI") == "menu" {
		// A bastion's second factor: the password is accepted as a partial
		// success, then keyboard-interactive asks which factor to use with a
		// menu above its "Option> " line and, after "1", for the code.
		config.PasswordCallback = func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) != "secret" {
				return nil, fmt.Errorf("denied")
			}
			return nil, &ssh.PartialSuccessError{Next: ssh.ServerAuthCallbacks{
				KeyboardInteractiveCallback: func(meta ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
					choice, err := challenge("", "", []string{"1. OTP\n2. EMAIL\nOption> "}, []bool{true})
					if err != nil {
						return nil, err
					}
					if len(choice) != 1 || strings.TrimSpace(choice[0]) != "1" {
						return nil, fmt.Errorf("denied")
					}
					code, err := challenge("", "", []string{"[OTP Code]: "}, []bool{true})
					if err != nil {
						return nil, err
					}
					if len(code) == 1 && code[0] == "123456" {
						return nil, nil
					}
					return nil, fmt.Errorf("denied")
				},
			}}
		}
	} else if os.Getenv("E2ESSHD_KBI") == "1" {
		// A PAM-style round: the account password and a one-time code are two
		// questions of one keyboard-interactive request. Password authentication
		// stays refused, so a client that answers only one question cannot get in.
		config.KeyboardInteractiveCallback = func(meta ssh.ConnMetadata, challenge ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := challenge("", "Two-factor authentication", []string{"Password: ", "Verification code: "}, []bool{false, false})
			if err != nil {
				return nil, err
			}
			if len(answers) == 2 && answers[0] == "secret" && answers[1] == "123456" {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		}
	} else {
		config.PasswordCallback = func(meta ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			if string(password) == "secret" {
				return nil, nil
			}
			return nil, fmt.Errorf("denied")
		}
	}
	config.AddHostKey(hostSigner)
	listener, err := net.Listen("tcp", "127.0.0.1:"+port)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("listening on 127.0.0.1:" + port)
	fmt.Println("identity " + fixture.identityPath)
	if certs.userCertPath != "" {
		fmt.Println("user-cert " + certs.userCertPath)
	}
	if hostCALine != "" {
		fmt.Println("host-ca " + hostCALine)
	}
	fmt.Println("identity passphrase key-secret")
	fmt.Println("sftp root " + fixture.sftpRoot)
	fmt.Println("echo " + echoAddress)
	fmt.Println("echo alias " + echoAlias)
	for _, target := range allowedTargets[2:] {
		fmt.Println("direct " + target.requested)
	}
	for {
		socket, err := listener.Accept()
		if err != nil {
			return
		}
		go func() {
			defer socket.Close()
			conn, channels, requests, err := ssh.NewServerConn(socket, config)
			if err != nil {
				return
			}
			defer conn.Close()
			// One line per authenticated transport, so a check can count how
			// many connections the client made and which tabs shared one.
			log.Printf("connection user=%s from=%s", conn.User(), conn.RemoteAddr())
			remoteForwards := newRemoteForwardSet(conn)
			remoteForwards.keepAliveReplyDelay = keepAliveReplyDelay
			defer remoteForwards.Close()
			go remoteForwards.Serve(requests)
			// E2E_ONE_SESSION=1 serves one session channel per connection: the
			// first channel claims the transport, and a later one is refused as
			// an embedded SSH server that binds a connection to its first
			// service does. Motty must then carry the files on a connection of
			// their own.
			oneSession := os.Getenv("E2E_ONE_SESSION") == "1"
			usedSession := false
			// E2E_SFTP_STALL_ON_SHELL=1 accepts a later session channel on a
			// transport that already runs a shell and then leaves it waiting,
			// answering none of its requests. It stands in for an access
			// appliance that binds a connection to its first session and holds
			// a later one instead of refusing it, so a client that reads the
			// files over the shell's transport would wait forever. A client
			// must give up on that transport and use a connection of its own.
			stallOnShell := os.Getenv("E2E_SFTP_STALL_ON_SHELL") == "1"
			sessions := 0
			login := &loginMessage{text: os.Getenv("E2E_LOGIN_MESSAGE")}
			// E2E_BASTION_ASSETS=alpha[,beta] turns every shell into a bastion's
			// asset menu: the first shell asks for an asset, and every later
			// shell on the same transport starts in it. A tab that borrows
			// another tab's transport therefore skips the menu.
			var bastion *bastionState
			if assets := os.Getenv("E2E_BASTION_ASSETS"); assets != "" {
				bastion = newBastionState(strings.Split(assets, ","), conn)
			}
			for newChannel := range channels {
				switch newChannel.ChannelType() {
				case "session":
					if oneSession && usedSession {
						log.Printf("session-refused %s", newChannel.ChannelType())
						newChannel.Reject(ssh.Prohibited, "open failed")
						continue
					}
					if stallOnShell && sessions > 0 {
						channel, reqs, err := newChannel.Accept()
						if err == nil {
							log.Printf("session stalled")
							go func() {
								defer channel.Close()
								for range reqs {
								}
							}()
						}
						continue
					}
					channel, reqs, err := newChannel.Accept()
					if err == nil {
						sessions++
						usedSession = oneSession
						if bastion != nil {
							bastion.sessionOpened()
						}
						go serve(conn, fixture.sftpRoot, login, bastion, channel, reqs)
					}
				case "direct-tcpip":
					if os.Getenv("E2E_NO_DIRECT") == "1" {
						// A bastion that gives a shell and nothing else: forwarding is
						// refused whatever the target, as with AllowTcpForwarding no.
						newChannel.Reject(ssh.Prohibited, "administratively prohibited")
						continue
					}
					targets := append(remoteForwards.directTargets(), allowedTargets...)
					target, err := allowedDirectTarget(newChannel.ExtraData(), targets...)
					if err != nil {
						newChannel.Reject(ssh.Prohibited, err.Error())
						continue
					}
					log.Printf("direct-tcpip %s -> %s", target.requested, target.dial)
					remote, err := net.Dial("tcp", target.dial)
					if err != nil {
						newChannel.Reject(ssh.ConnectionFailed, "echo unavailable")
						continue
					}
					channel, reqs, err := newChannel.Accept()
					if err != nil {
						remote.Close()
						continue
					}
					go serveDirect(channel, remote, reqs)
				default:
					newChannel.Reject(ssh.UnknownChannelType, "session and restricted forwarding only")
				}
			}
		}()
	}
}

type directTCPIPRequest struct {
	DestinationHost string
	DestinationPort uint32
	OriginHost      string
	OriginPort      uint32
}

type directTarget struct {
	requested string
	dial      string
}

func allowedDirectTarget(payload []byte, allowed ...directTarget) (directTarget, error) {
	var request directTCPIPRequest
	if err := ssh.Unmarshal(payload, &request); err != nil {
		return directTarget{}, fmt.Errorf("invalid direct-tcpip request")
	}
	requested := net.JoinHostPort(request.DestinationHost, strconv.Itoa(int(request.DestinationPort)))
	for _, target := range allowed {
		if requested == target.requested {
			return target, nil
		}
	}
	return directTarget{}, fmt.Errorf("destination is outside the e2e fixtures")
}

func validateLoopbackTarget(target string) error {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return fmt.Errorf("invalid direct target %q: %w", target, err)
	}
	ip := net.ParseIP(host)
	if ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("direct target %q is not a loopback address", target)
	}
	number, err := strconv.Atoi(port)
	if err != nil {
		return fmt.Errorf("invalid direct target %q: %w", target, err)
	}
	if number < 1 || number > 65535 {
		return fmt.Errorf("invalid direct target %q: port must be 1-65535", target)
	}
	return nil
}

func serveDirect(channel ssh.Channel, remote net.Conn, requests <-chan *ssh.Request) {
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

func startEchoServer() (net.Listener, error) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	go func() {
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			go serveEcho(connection)
		}
	}()
	return listener, nil
}

func serveEcho(connection net.Conn) {
	defer connection.Close()
	buffer := make([]byte, 4096)
	for {
		count, err := connection.Read(buffer)
		if count > 0 {
			_, _ = connection.Write(bytes.ToUpper(buffer[:count]))
		}
		if err != nil {
			return
		}
	}
}

func serve(sshConn ssh.Conn, sftpRoot string, login *loginMessage, bastion *bastionState, channel ssh.Channel, requests <-chan *ssh.Request) {
	user := sshConn.User()
	defer channel.Close()
	x11 := newX11Relay(sshConn)
	defer x11.Close()
	var (
		term                    = "xterm"
		cols, rows              = 80, 24
		pixelWidth, pixelHeight int
		env                     []string
		ptmx                    *os.File
		once                    sync.Once
		ptyAsked                bool
	)
	for request := range requests {
		switch request.Type {
		case "env":
			var payload struct{ Name, Value string }
			ssh.Unmarshal(request.Payload, &payload)
			env = append(env, payload.Name+"="+payload.Value)
			request.Reply(true, nil)
		case "pty-req":
			var payload struct {
				Term          string
				Columns, Rows uint32
				Width, Height uint32
				Modes         string
			}
			ssh.Unmarshal(request.Payload, &payload)
			term, cols, rows = payload.Term, int(payload.Columns), int(payload.Rows)
			pixelWidth, pixelHeight = int(payload.Width), int(payload.Height)
			ptyAsked = true
			request.Reply(true, nil)
		case "x11-req":
			request.Reply(x11.Request(request.Payload), nil)
		case "auth-agent-req@openssh.com":
			accepted := acceptAgentForward()
			request.Reply(accepted, nil)
			log.Printf("auth-agent-req accepted=%v", accepted)
		case "window-change":
			var payload struct{ Columns, Rows, Width, Height uint32 }
			ssh.Unmarshal(request.Payload, &payload)
			if ptmx != nil {
				pty.Setsize(ptmx, &pty.Winsize{
					Cols: uint16(payload.Columns), Rows: uint16(payload.Rows),
					X: uint16(payload.Width), Y: uint16(payload.Height),
				})
			}
		case "shell":
			request.Reply(true, nil)
			login.show(channel, "shell")
			if bastion != nil {
				go serveBastion(channel, bastion)
				continue
			}
			if os.Getenv("E2E_SFTP_ONLY") == "1" {
				// An account restricted to SFTP: the shell request is accepted, the
				// session says so and ends with a failure status.
				fmt.Fprint(channel, "This service allows sftp connections only.\r\n")
				channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
				channel.Close()
				return
			}
			if os.Getenv("E2E_DEVICE_CLI") == "1" {
				// A network device: the shell request starts its command line,
				// which is not a shell.
				go serveDeviceCLI(channel)
				continue
			}
			once.Do(func() {
				command := exec.Command("/bin/bash", "--noprofile", "--norc", "-i")
				command.Env = append([]string{"TERM=" + term, "HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"),
					"PS1=\\[\\e[01;32m\\]" + user + "@e2e\\[\\e[00m\\]:\\[\\e[01;34m\\]\\w\\[\\e[00m\\]\\$ ", "LANG=en_US.UTF-8", "CLICOLOR=1"}, append(x11.Env(), env...)...)
				command.Dir = os.TempDir()
				if login := os.Getenv("E2E_LOGIN_SHELL"); login != "" {
					// A server whose users have this login shell, which the client
					// learns from $SHELL and starts through its own startup shim.
					command = exec.Command(login, "-l")
					command.Env = append([]string{"TERM=" + term, "HOME=" + os.Getenv("HOME"), "PATH=" + os.Getenv("PATH"), "SHELL=" + login, "LANG=en_US.UTF-8"}, append(x11.Env(), env...)...)
					command.Dir = os.TempDir()
				}
				var err error
				ptmx, err = pty.StartWithSize(command, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows), X: uint16(pixelWidth), Y: uint16(pixelHeight)})
				if err != nil {
					fmt.Fprintf(channel, "cannot start shell: %v\r\n", err)
					channel.Close()
					return
				}
				go func() { io.Copy(ptmx, channel) }()
				go func() {
					io.Copy(channel, ptmx)
					status := uint32(0)
					if err := command.Wait(); err != nil {
						status = 1
						if exit, ok := err.(*exec.ExitError); ok {
							status = uint32(exit.ExitCode())
						}
					}
					channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
					channel.Close()
				}()
				queryForwardedAgent(sshConn, channel)
			})
		case "exec":
			var payload struct{ Command string }
			if err := ssh.Unmarshal(request.Payload, &payload); err != nil {
				request.Reply(false, nil)
				continue
			}
			login.discard("exec")
			if scpOnlyEnabled() {
				// A server without SFTP: only the scp programs and their helper commands.
				if _, allowed := scpCommand(sftpRoot, payload.Command); !allowed {
					request.Reply(false, nil)
					continue
				}
				request.Reply(true, nil)
				log.Printf("scp-only exec %q", payload.Command)
				runScpOnly(sftpRoot, payload.Command, channel)
				return
			}
			script := payload.Command
			stdinExec := isStdinShellCommand(payload.Command)
			if stdinExec {
				// Reply before reading stdin so the client starts sending the script.
				request.Reply(true, nil)
				rawScript, err := readExecStdin(channel)
				if err != nil {
					log.Printf("exec-stdin read error: %v", err)
					return
				}
				script = string(rawScript)
			}
			ok := isStatsCommand(script)
			if !ok && os.Getenv("E2E_HANG_EXEC") == "1" {
				// A server whose commands are accepted and never answered, for
				// watching a client give up on a probe of its own: the session
				// must be left open rather than closed while the command runs.
				if !stdinExec {
					request.Reply(true, nil)
				}
				log.Printf("hang-exec %q", payload.Command)
				select {}
			}
			if !ok && os.Getenv("E2E_ALLOW_EXEC") == "1" {
				// Opt-in, for checks of features that run a command on the server (such as
				// extracting an archive). The fixture already hands out a full shell on
				// loopback, so this adds no reach.
				if !stdinExec {
					request.Reply(true, nil)
				}
				var command *exec.Cmd
				if stdinExec {
					command = exec.Command("/bin/sh", "-s")
				} else {
					command = exec.Command("/bin/sh", "-c", payload.Command)
				}
				if login := os.Getenv("E2E_LOGIN_SHELL"); login != "" {
					command.Env = append(os.Environ(), "SHELL="+login)
				}
				if ptyAsked && !stdinExec {
					// Like sshd, a command asked for with a terminal runs on one: the
					// client's shell startup shim is such a command.
					command.Env = append(append(command.Env, "TERM="+term), env...)
					command.Env = append(command.Env, x11.Env()...)
					command.Dir = os.TempDir()
					var err error
					ptmx, err = pty.StartWithSize(command, &pty.Winsize{Cols: uint16(cols), Rows: uint16(rows), X: uint16(pixelWidth), Y: uint16(pixelHeight)})
					if err != nil {
						fmt.Fprintf(channel, "cannot start command: %v\r\n", err)
						channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
						channel.Close()
						return
					}
					go func() { io.Copy(ptmx, channel) }()
					// The output copy runs beside the request loop, as it does for
					// a plain shell: an sshd keeps answering window-change while
					// the command owns the pty, and the client's startup shim is
					// the shell it resizes.
					go func() {
						io.Copy(channel, ptmx)
						status := uint32(0)
						if err := command.Wait(); err != nil {
							status = 1
							var exit *exec.ExitError
							if errors.As(err, &exit) {
								status = uint32(exit.ExitCode())
							}
						}
						channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
						channel.Close()
					}()
					continue
				}
				// The client's integration upload sends the script on stdin; a
				// real sshd hands it to the command. Without the channel here the
				// upload only creates an empty file and integration silently fails.
				if stdinExec {
					command.Stdin = bytes.NewReader([]byte(script))
				} else {
					command.Stdin = channel
				}
				command.Stdout, command.Stderr = channel, channel
				status := uint32(0)
				if err := command.Run(); err != nil {
					status = 1
					var exit *exec.ExitError
					if errors.As(err, &exit) {
						status = uint32(exit.ExitCode())
					}
				}
				channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
				return
			}
			if !stdinExec {
				request.Reply(ok, nil)
			}
			if !ok {
				if stdinExec {
					channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
					channel.Close()
					return
				}
				continue
			}
			log.Printf("resource-stats")
			// Like the real monitor, it prints a reading and keeps printing until
			// the client closes the session.
			probe := gpuProbe(script)
			for second := 1; ; second++ {
				// With E2E_ALLOW_EXEC=1 the GPU section of the real monitor command
				// runs here, so a fake nvidia-smi on the fixture's PATH shows up.
				if probe != "" {
					out, _ := exec.Command("/bin/sh", "-c", probe).Output()
					if _, err := channel.Write(out); err != nil {
						return
					}
				}
				if _, err := io.WriteString(channel, statsReading(second)); err != nil {
					return
				}
				time.Sleep(200 * time.Millisecond)
			}
		case "subsystem":
			var payload struct{ Name string }
			ssh.Unmarshal(request.Payload, &payload)
			if payload.Name != "sftp" || scpOnlyEnabled() {
				request.Reply(false, nil)
				continue
			}
			// E2E_MAX_SFTP=n refuses an SFTP subsystem while n are open, as a server
			// whose MaxSessions is that small does.
			if !sftpSessionAllowed() {
				log.Printf("sftp subsystem refused")
				request.Reply(false, nil)
				continue
			}
			request.Reply(true, nil)
			login.discard("subsystem")
			log.Printf("sftp subsystem opened")
			if legacyNamesEnabled() {
				serveLegacyNames(channel)
				sftpSessionDone()
				log.Printf("sftp subsystem closed")
				return
			}
			server, err := sftp.NewServer(channel, sftp.WithServerWorkingDirectory(bastionSFTPRoot(sftpRoot, bastion)))
			if err != nil {
				sftpSessionDone()
				return
			}
			_ = server.Serve()
			if os.Getenv("E2E_SFTP_HOLD") == "1" {
				// The client has ended its input, and the channel's end never
				// reaches it: what a client sees of a link that stalled.
				log.Printf("sftp subsystem held open")
				_ = sshConn.Wait()
			}
			_ = server.Close()
			sftpSessionDone()
			log.Printf("sftp subsystem closed")
			return
		default:
			request.Reply(strings.HasPrefix(request.Type, "x-"), nil)
		}
	}
}

const maxExecStdinBytes = 64 << 10

func isStdinShellCommand(command string) bool {
	return command == "exec /bin/sh -s" || command == "/bin/sh -s"
}

func readExecStdin(r io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(r, maxExecStdinBytes))
}

func isStatsCommand(command string) bool {
	return strings.Contains(command, "# motty-stats-v2")
}

// gpuProbe is the GPU section of the monitor command followed by a call to it,
// or "" unless E2E_ALLOW_EXEC=1. The rest of the command reads Linux procfs, so
// the fixture still prints its canned counters.
func gpuProbe(command string) string {
	if os.Getenv("E2E_ALLOW_EXEC") != "1" {
		return ""
	}
	begin, end := strings.Index(command, "# gpu-probe-begin"), strings.Index(command, "# gpu-probe-end")
	if begin < 0 || end < begin {
		return ""
	}
	probe := command[begin:end]
	if strings.HasPrefix(command, "exec /bin/sh -c '") {
		// The monitor sent the script as a quoted shell argument.
		probe = strings.NewReplacer(`'\\'`, `\`, `'\''`, "'").Replace(probe)
	}
	return probe + "\ngpu_probe\n"
}

// statsReading is the counters of a server that is 37.5% busy, uses 3 of 8 GiB
// and moves 128 KiB/s in and 64 KiB/s out, as they stand after the given second.
func statsReading(second int) string {
	return fmt.Sprintf("gop-stats-v2 %d %d %d %d 8388608 5242880 %d.00\n", 375*second, 1000*second, 131072*second, 65536*second, second)
}

type fixture struct {
	root         string
	sftpRoot     string
	identityPath string
	publicKey    ssh.PublicKey
}

func prepareFixture() (fixture, error) {
	root, err := os.MkdirTemp("", "motty-e2e-")
	if err != nil {
		return fixture{}, err
	}
	fail := func(err error) (fixture, error) {
		os.RemoveAll(root)
		return fixture{}, err
	}
	sftpRoot := filepath.Join(root, "sftp")
	if err := os.MkdirAll(filepath.Join(sftpRoot, "docs"), 0o755); err != nil {
		return fail(err)
	}
	files := map[string]string{
		"alpha.txt":                        "alpha from sftp\n",
		filepath.Join("docs", "guide.txt"): "guide from nested directory\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(sftpRoot, name), []byte(content), 0o644); err != nil {
			return fail(err)
		}
	}
	// E2E_BASTION_SFTP=1 gives the bastion's own file system and each asset its
	// own directory, so a client that opens SFTP behind the user's back on a
	// second connection lands in the bastion's directory instead of the asset's
	// (see bastionSFTPRoot).
	if os.Getenv("E2E_BASTION_SFTP") == "1" {
		bastionFiles := map[string]string{
			filepath.Join("bastion", "bastion-only.txt"): "this is the bastion's own file system\n",
		}
		for _, asset := range strings.Split(os.Getenv("E2E_BASTION_ASSETS"), ",") {
			asset = strings.TrimSpace(asset)
			if asset == "" {
				continue
			}
			bastionFiles[filepath.Join(asset, asset+"-only.txt")] = "this is asset " + asset + "\n"
		}
		for name, content := range bastionFiles {
			target := filepath.Join(sftpRoot, name)
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return fail(err)
			}
			if err := os.WriteFile(target, []byte(content), 0o644); err != nil {
				return fail(err)
			}
		}
	}
	// A document window's preview bound only shows on a file larger than it, so
	// a test asks for one instead of the fixture carrying 20 MiB every run.
	if mib, err := strconv.Atoi(os.Getenv("E2ESSHD_LARGE_TEXT_MIB")); err == nil && mib > 0 {
		line := []byte("0123456789abcdef\n")
		data := bytes.Repeat(line, (mib<<20)/len(line)+1)[:mib<<20]
		if err := os.WriteFile(filepath.Join(sftpRoot, "large-preview.txt"), data, 0o644); err != nil {
			return fail(err)
		}
	}
	_, clientPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return fail(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(clientPrivate, "motty e2e", []byte("key-secret"))
	if err != nil {
		return fail(err)
	}
	identityPath := filepath.Join(root, "id_ed25519")
	if err := os.WriteFile(identityPath, pem.EncodeToMemory(block), 0o600); err != nil {
		return fail(err)
	}
	clientSigner, err := ssh.NewSignerFromKey(clientPrivate)
	if err != nil {
		return fail(err)
	}
	return fixture{root: root, sftpRoot: sftpRoot, identityPath: identityPath, publicKey: clientSigner.PublicKey()}, nil
}

// loginMessage is the message sshd prints at login (PAM's MOTD, last login),
// set with E2E_LOGIN_MESSAGE. As in OpenSSH it belongs to the connection, not
// to a session: the first session that starts a program takes it, and only a
// shell request shows it. A command or a subsystem (SFTP) that starts first
// drops it for every later session, so a client that opens one before its
// shell loses the user's login banner.
type loginMessage struct {
	text string
	once sync.Once
}

// show prints the message to the session that took it, when that session is a
// shell and the fixture has a message to give.
func (message *loginMessage) show(channel ssh.Channel, kind string) {
	message.once.Do(func() {
		if message.text == "" {
			return
		}
		log.Printf("login-message shown to %s", kind)
		fmt.Fprint(channel, strings.ReplaceAll(message.text, `\n`, "\r\n")+"\r\n")
	})
}

// discard is the first session being a command or a subsystem: the message is
// gone and nothing displays it.
func (message *loginMessage) discard(kind string) {
	message.once.Do(func() {
		if message.text != "" {
			log.Printf("login-message dropped by %s", kind)
		}
	})
}
