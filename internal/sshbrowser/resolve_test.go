package sshbrowser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// fakeHost is an SSH host for the resolver. It records the addresses the
// proxy dials and runs a helper that answers names from a table.
type fakeHost struct {
	mu       sync.Mutex
	names    map[string][]string      // name -> addresses; missing names are not found
	hold     map[string]chan struct{} // names whose answer waits for the channel
	banner   string                   // first line the helper prints
	startErr error                    // the helper exits at once with this
	dieAfter int                      // the helper ends at this name, when set
	refuse   map[string]error         // addresses whose dial fails, and how
	dialed   []string
	asked    []string // names the helper was given
	starts   int
	ended    chan struct{} // closed when the first helper returns
	endOnce  sync.Once
}

func newFakeHost() *fakeHost {
	return &fakeHost{
		names: map[string][]string{
			"grafana.lab": {"10.0.0.7", "fd00::7"},
			"influx.lab":  {"10.0.0.8"},
			"localhost":   {"::1", "127.0.0.1"},
		},
		hold:   map[string]chan struct{}{},
		banner: helperReady,
		ended:  make(chan struct{}),
	}
}

func (host *fakeHost) resolver(t *testing.T) *resolver {
	resolver := newResolver(host.dial, host.pipe)
	resolver.startTimeout = 2 * time.Second
	t.Cleanup(resolver.Close)
	return resolver
}

func (host *fakeHost) dial(_ context.Context, _, address string) (net.Conn, error) {
	host.mu.Lock()
	defer host.mu.Unlock()
	host.dialed = append(host.dialed, address)
	if err := host.refuse[address]; err != nil {
		return nil, err
	}
	client, server := net.Pipe()
	server.Close()
	return client, nil
}

func (host *fakeHost) pipe(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) error {
	defer host.endOnce.Do(func() { close(host.ended) })
	host.mu.Lock()
	host.starts++
	startErr, banner := host.startErr, host.banner
	host.mu.Unlock()
	if command != helperCommand {
		return fmt.Errorf("unexpected command %q", command)
	}
	if startErr != nil {
		return startErr
	}
	var writeMu sync.Mutex
	write := func(line string) {
		writeMu.Lock()
		defer writeMu.Unlock()
		io.WriteString(stdout, line+"\n")
	}
	if banner != "" {
		write(banner)
	}
	names := make(chan string)
	go func() {
		defer close(names)
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			select {
			case names <- scanner.Text():
			case <-ctx.Done():
				return
			}
		}
	}()
	count := 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case request, ok := <-names:
			if !ok {
				return nil
			}
			id, name, _ := strings.Cut(request, " ")
			host.mu.Lock()
			host.asked = append(host.asked, name)
			addresses, found := host.names[name]
			hold := host.hold[name]
			dieAfter := host.dieAfter
			host.mu.Unlock()
			count++
			if dieAfter > 0 && count >= dieAfter {
				return &ssh.ExitMissingError{}
			}
			go func() {
				if hold != nil {
					select {
					case <-hold:
					case <-ctx.Done():
						return
					}
				}
				for _, address := range addresses {
					write(id + " " + address)
				}
				code := 0
				if !found {
					code = getentNotFound
				}
				write(fmt.Sprintf("= %s %d", id, code))
			}()
		}
	}
}

func (host *fakeHost) record() (dialed, asked []string, starts int) {
	host.mu.Lock()
	defer host.mu.Unlock()
	return slices.Clone(host.dialed), slices.Clone(host.asked), host.starts
}

func dialAll(t *testing.T, resolver *resolver, addresses ...string) {
	t.Helper()
	for _, address := range addresses {
		conn, err := resolver.DialContext(context.Background(), "tcp", address)
		if err != nil {
			t.Fatalf("%s: %v", address, err)
		}
		conn.Close()
	}
}

func TestTheBrowserProxyOpensANameAtTheAddressTheSSHHostGives(t *testing.T) {
	host := newFakeHost()
	resolver := host.resolver(t)
	dialAll(t, resolver, "grafana.lab:3000", "Grafana.lab:443", "localhost:5173")
	dialed, asked, starts := host.record()
	if !slices.Equal(dialed, []string{"10.0.0.7:3000", "10.0.0.7:443", "[::1]:5173"}) {
		t.Fatalf("dialed %q, want addresses and never a name: sshd's own lookup holds up every channel", dialed)
	}
	if !slices.Equal(asked, []string{"grafana.lab", "localhost"}) || starts != 1 {
		t.Fatalf("asked %q of %d helpers, want each name once of one helper", asked, starts)
	}
}

func TestTheBrowserProxyTriesEveryAddressOfAName(t *testing.T) {
	host := newFakeHost()
	host.refuse = map[string]error{"[::1]:8080": errors.New("connect failed")}
	dialAll(t, host.resolver(t), "localhost:8080")
	if dialed, _, _ := host.record(); !slices.Equal(dialed, []string{"[::1]:8080", "127.0.0.1:8080"}) {
		t.Fatalf("dialed %q, want each address in the host's order, as sshd would try them", dialed)
	}
}

func TestTheBrowserProxyAsksByNameWhenAPermitOpenRuleRefusesTheAddress(t *testing.T) {
	host := newFakeHost()
	prohibited := &ssh.OpenChannelError{Reason: ssh.Prohibited, Message: "administratively prohibited"}
	host.refuse = map[string]error{"10.0.0.7:3000": prohibited, "[fd00::7]:3000": prohibited}
	dialAll(t, host.resolver(t), "grafana.lab:3000")
	if dialed, _, _ := host.record(); !slices.Equal(dialed, []string{"10.0.0.7:3000", "[fd00::7]:3000", "grafana.lab:3000"}) {
		t.Fatalf("dialed %q, want the name last: a PermitOpen rule names the host", dialed)
	}
}

func TestTheBrowserProxyOpensAnAddressWithoutTheHelper(t *testing.T) {
	host := newFakeHost()
	dialAll(t, host.resolver(t), "127.0.0.1:3000", "[::1]:8080")
	dialed, _, starts := host.record()
	if starts != 0 || !slices.Equal(dialed, []string{"127.0.0.1:3000", "[::1]:8080"}) {
		t.Fatalf("dialed %q with %d helpers, want the addresses as given and no helper", dialed, starts)
	}
}

func TestTheBrowserProxyFailsANameTheSSHHostDoesNotKnow(t *testing.T) {
	host := newFakeHost()
	_, err := host.resolver(t).DialContext(context.Background(), "tcp", "nowhere.lab:80")
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Fatalf("err = %v, want a not-found lookup error", err)
	}
	if dialed, _, _ := host.record(); len(dialed) != 0 {
		t.Fatalf("dialed %q, want nothing: handing the name to sshd would wait on its lookup", dialed)
	}
}

func TestASlowNameHoldsUpOnlyThePagesThatNeedIt(t *testing.T) {
	host := newFakeHost()
	host.hold["grafana.lab"] = make(chan struct{})
	defer close(host.hold["grafana.lab"])
	resolver := host.resolver(t)
	go resolver.DialContext(context.Background(), "tcp", "grafana.lab:3000")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, address := range []string{"influx.lab:8086", "localhost:3000", "127.0.0.1:8001"} {
		if _, err := resolver.DialContext(ctx, "tcp", address); err != nil {
			t.Fatalf("%s while another name was slow: %v", address, err)
		}
	}
}

func TestASlowNameTimesOutAlone(t *testing.T) {
	host := newFakeHost()
	host.hold["grafana.lab"] = make(chan struct{})
	defer close(host.hold["grafana.lab"])
	resolver := host.resolver(t)
	resolver.nameTimeout = 50 * time.Millisecond
	_, err := resolver.DialContext(context.Background(), "tcp", "grafana.lab:3000")
	var dnsErr *net.DNSError
	if !errors.As(err, &dnsErr) || !dnsErr.IsTimeout {
		t.Fatalf("err = %v, want a lookup timeout", err)
	}
	dialAll(t, resolver, "influx.lab:8086")
	if dialed, _, _ := host.record(); !slices.Equal(dialed, []string{"10.0.0.8:8086"}) {
		t.Fatalf("dialed %q, want later names still looked up by the helper and the slow one never handed to sshd", dialed)
	}
}

func TestTheBrowserProxyLeavesNamesToSSHDWhenTheHelperCannotRun(t *testing.T) {
	for _, test := range []struct {
		name    string
		setup   func(*fakeHost)
		timeout time.Duration
	}{
		{"no getent", func(host *fakeHost) { host.startErr = errors.New("Process exited with status 127") }, time.Minute},
		{"commands refused", func(host *fakeHost) { host.startErr = errors.New("server refused command execution") }, time.Minute},
		{"a menu instead of a shell", func(host *fakeHost) { host.banner = "% Invalid input" }, time.Minute},
		{"no answer", func(host *fakeHost) { host.banner = "" }, 100 * time.Millisecond},
	} {
		t.Run(test.name, func(t *testing.T) {
			host := newFakeHost()
			test.setup(host)
			resolver := host.resolver(t)
			resolver.startTimeout = test.timeout
			start := time.Now()
			dialAll(t, resolver, "grafana.lab:3000", "influx.lab:8086")
			if took := time.Since(start); took > time.Second {
				t.Fatalf("took %v to leave the names to sshd, want no wait for a helper that has already failed", took)
			}
			dialed, _, starts := host.record()
			if !slices.Equal(dialed, []string{"grafana.lab:3000", "influx.lab:8086"}) {
				t.Fatalf("dialed %q, want the names handed to sshd as before", dialed)
			}
			if starts != 1 {
				t.Fatalf("started the helper %d times, want once", starts)
			}
		})
	}
}

func TestTheBrowserProxyLeavesNamesToSSHDOnceTheHelperEnds(t *testing.T) {
	host := newFakeHost()
	host.dieAfter = 2
	resolver := host.resolver(t)
	dialAll(t, resolver, "grafana.lab:3000", "influx.lab:8086", "localhost:80")
	dialed, _, _ := host.record()
	if !slices.Equal(dialed, []string{"10.0.0.7:3000", "influx.lab:8086", "localhost:80"}) {
		t.Fatalf("dialed %q, want the name in progress and later ones handed to sshd once the helper is gone", dialed)
	}
}

func TestTheBrowserProxySharesOneLookupForAName(t *testing.T) {
	host := newFakeHost()
	host.hold["grafana.lab"] = make(chan struct{})
	resolver := host.resolver(t)
	var wait sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wait.Add(1)
		go func() {
			defer wait.Done()
			_, err := resolver.DialContext(context.Background(), "tcp", "grafana.lab:3000")
			errs <- err
		}()
	}
	time.Sleep(50 * time.Millisecond)
	close(host.hold["grafana.lab"])
	wait.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, asked, _ := host.record(); len(asked) != 1 {
		t.Fatalf("asked %q, want one lookup for one name asked at once", asked)
	}
}

func TestTheBrowserProxyLooksANameUpAgainLater(t *testing.T) {
	host := newFakeHost()
	resolver := host.resolver(t)
	now := time.Now()
	var clock sync.Mutex
	resolver.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }
	dialAll(t, resolver, "grafana.lab:3000")
	clock.Lock()
	now = now.Add(foundTTL + time.Second)
	clock.Unlock()
	dialAll(t, resolver, "grafana.lab:3000")
	if _, asked, _ := host.record(); len(asked) != 2 {
		t.Fatalf("asked %q, want a second lookup after the first expired", asked)
	}
}

func TestTheBrowserProxyKeepsOddNamesFromTheHelper(t *testing.T) {
	host := newFakeHost()
	resolver := host.resolver(t)
	for _, address := range []string{"a'b.lab:80", "-x:80", "a;b:80", "a b:80"} {
		resolver.DialContext(context.Background(), "tcp", address)
	}
	if _, _, starts := host.record(); starts != 0 {
		t.Fatal("started the helper for a name it cannot carry")
	}
}

func TestClosingTheBrowserStopsTheHelper(t *testing.T) {
	host := newFakeHost()
	resolver := host.resolver(t)
	dialAll(t, resolver, "grafana.lab:3000")
	resolver.Close()
	select {
	case <-host.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("the helper still runs after the browser closed")
	}
}

// TestTheHelperScriptAnswersNamesAtOnce runs the helper with this computer's
// sh and a getent that is slow for one name.
func TestTheHelperScriptAnswersNamesAtOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the helper runs on a POSIX host")
	}
	if _, err := os.Stat("/bin/sh"); err != nil {
		t.Skip("no /bin/sh")
	}
	if strings.Contains(helperScript, "'") || strings.Contains(helperScript, "\n") {
		t.Fatal("the helper script must fit in one single-quoted line")
	}
	bin := t.TempDir()
	getent := `#!/bin/sh
case "$2" in
slow.lab) sleep 3; echo "10.9.9.9        STREAM slow.lab" ;;
grafana.lab) printf "10.0.0.7        STREAM grafana.lab\n10.0.0.7        DGRAM\nfd00::7         STREAM\n" ;;
*) exit 2 ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "getent"), []byte(getent), 0o755); err != nil {
		t.Fatal(err)
	}
	pipe := func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) error {
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
		cmd.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		cmd.Stdin, cmd.Stdout = stdin, stdout
		return cmd.Run()
	}
	var dialed []string
	var mu sync.Mutex
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, address)
		mu.Unlock()
		client, server := net.Pipe()
		server.Close()
		return client, nil
	}
	resolver := newResolver(dial, pipe)
	defer resolver.Close()
	go resolver.DialContext(context.Background(), "tcp", "slow.lab:80")
	time.Sleep(200 * time.Millisecond)
	start := time.Now()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if _, err := resolver.DialContext(ctx, "tcp", "grafana.lab:3000"); err != nil {
		t.Fatalf("a name while another was slow: %v", err)
	}
	if took := time.Since(start); took > time.Second {
		t.Fatalf("took %v behind a slow name", took)
	}
	var dnsErr *net.DNSError
	if _, err := resolver.DialContext(ctx, "tcp", "nowhere.lab:80"); !errors.As(err, &dnsErr) || !dnsErr.IsNotFound {
		t.Fatalf("unknown name: err = %v, want not found", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(dialed, []string{"10.0.0.7:3000"}) {
		t.Fatalf("dialed %q, want the first address getent gave and nothing for the others", dialed)
	}
}

func TestTheBrowserProxyAsksForALoopbackNameByNameWhenItsAddressesRefuse(t *testing.T) {
	host := newFakeHost()
	// getent on a host without IPv6 leaves out ::1, where the page listens.
	host.names["localhost"] = []string{"127.0.0.1"}
	host.refuse = map[string]error{"127.0.0.1:5173": errors.New("connection refused")}
	dialAll(t, host.resolver(t), "localhost:5173")
	if dialed, _, _ := host.record(); !slices.Equal(dialed, []string{"127.0.0.1:5173", "localhost:5173"}) {
		t.Fatalf("dialed %q, want the name last, so sshd can try ::1 from the hosts file", dialed)
	}
	host.refuse["10.0.0.8:8086"] = errors.New("connection refused")
	if _, err := host.resolver(t).DialContext(context.Background(), "tcp", "influx.lab:8086"); err == nil {
		t.Fatal("a refused name off the host reached by name, want the error without a lookup in sshd")
	}
}

func TestTheBrowserProxyDoesNotHandADNSLoopbackNameBackToSSHD(t *testing.T) {
	host := newFakeHost()
	host.names["localtest.me"] = []string{"127.0.0.1"}
	host.refuse = map[string]error{"127.0.0.1:8080": errors.New("connection refused")}
	if _, err := host.resolver(t).DialContext(context.Background(), "tcp", "localtest.me:8080"); err == nil {
		t.Fatal("a refused DNS loopback name reached sshd by name")
	}
	if dialed, _, _ := host.record(); !slices.Equal(dialed, []string{"127.0.0.1:8080"}) {
		t.Fatalf("dialed %q, want only the resolved address: a DNS name pointing at 127.0.0.1 would stall sshd", dialed)
	}
}

func TestALateAnswerIsNotTakenForANewerLookupOfTheName(t *testing.T) {
	requests := make(chan string, 4)
	var helperOut io.Writer
	outReady := make(chan struct{})
	pipe := func(ctx context.Context, _ string, stdin io.Reader, stdout io.Writer) error {
		helperOut = stdout
		io.WriteString(stdout, helperReady+"\n")
		close(outReady)
		scanner := bufio.NewScanner(stdin)
		for scanner.Scan() {
			requests <- scanner.Text()
		}
		return nil
	}
	var dialed []string
	var mu sync.Mutex
	dial := func(_ context.Context, _, address string) (net.Conn, error) {
		mu.Lock()
		dialed = append(dialed, address)
		mu.Unlock()
		client, server := net.Pipe()
		server.Close()
		return client, nil
	}
	resolver := newResolver(dial, pipe)
	defer resolver.Close()
	resolver.nameTimeout = 50 * time.Millisecond
	now := time.Now()
	var clock sync.Mutex
	resolver.now = func() time.Time { clock.Lock(); defer clock.Unlock(); return now }

	if _, err := resolver.DialContext(context.Background(), "tcp", "x.lab:80"); err == nil {
		t.Fatal("the first lookup did not time out")
	}
	first := <-requests
	// The second lookup answers in time however slow the machine is.
	resolver.nameTimeout = time.Minute
	clock.Lock()
	now = now.Add(missingTTL + time.Second)
	clock.Unlock()
	result := make(chan error, 1)
	go func() {
		_, err := resolver.DialContext(context.Background(), "tcp", "x.lab:80")
		result <- err
	}()
	second := <-requests
	<-outReady
	firstID, _, _ := strings.Cut(first, " ")
	secondID, _, _ := strings.Cut(second, " ")
	if firstID == secondID {
		t.Fatalf("both lookups were sent as %q", firstID)
	}
	// The first getent ends now, as not found, and then the second answers.
	io.WriteString(helperOut, "= "+firstID+" 2\n")
	io.WriteString(helperOut, secondID+" 10.0.0.9\n= "+secondID+" 0\n")
	if err := <-result; err != nil {
		t.Fatalf("the second lookup took the first one's late answer: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !slices.Equal(dialed, []string{"10.0.0.9:80"}) {
		t.Fatalf("dialed %q, want the second lookup's address", dialed)
	}
}
