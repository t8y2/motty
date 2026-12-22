package workbench

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"motty/internal/desktop"
	"motty/internal/desktop/rdp"
	"motty/internal/sshconn"
)

// An RDP server that redirects the login to another account without its
// password gets a question about that account, kept apart from the user's
// own; when it refuses that account, the user's own question is not counted as
// a retry, and the redirected account's is.
func TestARefusedRedirectedAccountIsAskedForAgain(t *testing.T) {
	type logon struct{ own, redirected string }
	logons := make(chan logon, 4)
	attempts := 0
	open := func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		attempts++
		own, err := request.Ask()
		if err != nil {
			return nil, err
		}
		redirected, err := request.AskAccount("CORP", "bob")
		if err != nil {
			return nil, err
		}
		logons <- logon{own, redirected}
		switch attempts {
		case 1:
			return nil, fmt.Errorf("%w: %w", rdp.ErrAuthFailed, &rdp.RedirectedAccountError{Domain: "CORP", Username: "bob", Err: errors.New("refused")})
		case 2:
			return nil, rdp.ErrAuthFailed // a later hop refused the user's own account
		}
		return nil, errors.New("done")
	}
	host := Host{Protocol: protocolRDP, Address: "broker.example", Port: 3389, User: "alice"}
	conn := newDesktopConn(host, func() {}, open, time.Second, nil, nil)
	defer conn.cancel()

	var answered uint64
	answer := func(user string, attempt int, password string) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			status := conn.Status()
			if status.Phase == sshconn.PhasePasswordPrompt && status.Prompt > answered {
				answered = status.Prompt
				if status.Endpoint.User != rdpAccountPrefix+user || status.Attempt != attempt {
					t.Fatalf("asked for %q, attempt %d; want %q, attempt %d", status.Endpoint.User, status.Attempt, rdpAccountPrefix+user, attempt)
				}
				conn.SubmitPassword(password)
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("no question for %q", user)
			}
			time.Sleep(time.Millisecond)
		}
	}
	waitLogon := func() logon {
		t.Helper()
		select {
		case got := <-logons:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("no logon")
			return logon{}
		}
	}

	conn.startDirect()
	answer("alice", 1, "alice-pw")
	answer(`CORP\bob`, 1, "wrong")
	if got := waitLogon(); got != (logon{"alice-pw", "wrong"}) {
		t.Fatalf("first logon = %+v", got)
	}
	// Refused: alice's question comes again as a first attempt, which the
	// vault may answer and the dialog does not call refused; bob's is a retry.
	answer("alice", 1, "alice-pw")
	answer(`CORP\bob`, 2, "bob-pw")
	if got := waitLogon(); got != (logon{"alice-pw", "bob-pw"}) {
		t.Fatalf("second logon = %+v", got)
	}
	// A refusal that does not name the redirected account asks for alice's,
	// and bob's answer, not refused, is given again.
	answer("alice", 2, "alice-new")
	if got := waitLogon(); got != (logon{"alice-new", "bob-pw"}) {
		t.Fatalf("third logon = %+v", got)
	}

	// The redial of a resized pane does not ask about bob again, in any case
	// the server spells his account.
	redial := newDesktopConn(host, func() {}, nil, time.Second, nil, nil)
	defer redial.cancel()
	redial.inherit(conn)
	if password, err := redial.askAccount("CORP", "bob"); err != nil || password != "bob-pw" {
		t.Fatalf("redial asked about bob: %q, %v", password, err)
	}
	if password, err := redial.askAccount("corp", "BOB"); err != nil || password != "bob-pw" {
		t.Fatalf("redial asked about bob in another case: %q, %v", password, err)
	}
}

// The password of an account a redirection named is not the host's: it is
// neither filled from nor saved as the host's own password or the shared
// password the host uses, and a shared password picked for it is not bound
// to the host.
func TestARedirectedAccountHasAPasswordOfItsOwn(t *testing.T) {
	state := &State{}
	host := Host{ID: 7, CatalogID: "rdp-host", Protocol: protocolRDP, Address: "broker.example", Port: 3389, User: "alice"}
	own := sshconn.Endpoint{Host: host.Address, Port: host.Port, User: rdpAccountPrefix + "alice"}
	redirected := sshconn.Endpoint{Host: host.Address, Port: host.Port, User: rdpAccountPrefix + `CORP\bob`}

	ownName := state.passwordSecret(host, own, sshconn.EndpointTarget)
	bobName := state.passwordSecret(host, redirected, sshconn.EndpointTarget)
	if ownName != hostSecretName("rdp-host", hostPasswordPart) {
		t.Fatalf("own account's password = %q", ownName)
	}
	if bobName == ownName || bobName != hostSecretName("rdp-host", rdpRedirectPasswordPart(`CORP\bob`)) {
		t.Fatalf("redirected account's password = %q, own = %q", bobName, ownName)
	}

	totpHost := host
	totpHost.AppendTOTP = true
	if name := state.passwordTOTPSecret(totpHost, redirected, sshconn.EndpointTarget); name != "" {
		t.Fatalf("the redirected account's password gets the host's code %q", name)
	}

	state.credentials = []credential{{ID: "shared", Name: "shared", User: "alice"}}
	host.Credential = "shared"
	state.hosts = []Host{host}
	if name := state.passwordSecret(host, own, sshconn.EndpointTarget); name != credentialSecretName("shared") {
		t.Fatalf("own account with a shared password = %q", name)
	}
	if name := state.passwordSecret(host, redirected, sshconn.EndpointTarget); name != bobName {
		t.Fatalf("redirected account with a shared password on the host = %q, want %q", name, bobName)
	}
	if id := state.passwordBindableHostID(&Session{host: host, endpoint: redirected, role: sshconn.EndpointTarget}); id != 0 {
		t.Fatalf("a shared password can be bound to host %d from the redirected account's question", id)
	}
	if id := state.passwordBindableHostID(&Session{host: host, endpoint: own, role: sshconn.EndpointTarget}); id != host.ID {
		t.Fatalf("own account's question binds to host %d, want %d", id, host.ID)
	}
}

// The questions of a connection that two redirections send to two accounts,
// after the user's own password was refused once: a refusal of the second
// account asks the user's own as a first try again, keeps the first
// account's answer, and asks the second one as a retry.
func TestARefusalCountsForTheAccountRefused(t *testing.T) {
	type question struct {
		user    string
		attempt int
	}
	asked := make(chan question, 16)
	attempts := 0
	open := func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		attempts++
		if _, err := request.Ask(); err != nil {
			return nil, err
		}
		if attempts == 1 {
			return nil, rdp.ErrAuthFailed // the user's own password, mistyped
		}
		for _, user := range []string{"a", "b"} {
			if _, err := request.AskAccount("CORP", user); err != nil {
				return nil, err
			}
		}
		if attempts == 2 {
			return nil, fmt.Errorf("%w: %w", rdp.ErrAuthFailed, &rdp.RedirectedAccountError{Domain: "CORP", Username: "b", Err: errors.New("refused")})
		}
		return nil, errors.New("done")
	}
	host := Host{Protocol: protocolRDP, Address: "broker.example", Port: 3389, User: "alice"}
	conn := newDesktopConn(host, func() {}, open, time.Second, nil, nil)
	defer conn.cancel()
	go func() {
		var answered uint64
		for {
			status := conn.Status()
			if status.Phase == sshconn.PhasePasswordPrompt && status.Prompt > answered {
				answered = status.Prompt
				asked <- question{status.Endpoint.User, status.Attempt}
				conn.SubmitPassword("pw")
			}
			if status.Phase == sshconn.PhaseFailed || conn.ctx.Err() != nil {
				close(asked)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	conn.startDirect()
	var got []question
	for q := range asked {
		got = append(got, q)
	}
	want := []question{
		{rdpAccountPrefix + "alice", 1},
		{rdpAccountPrefix + "alice", 2},
		{rdpAccountPrefix + `CORP\a`, 1},
		{rdpAccountPrefix + `CORP\b`, 1},
		{rdpAccountPrefix + "alice", 1},
		{rdpAccountPrefix + `CORP\b`, 2},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("questions = %v, want %v", got, want)
	}
}

// A refused password that the server's redirection sent is not the user's:
// the user is not asked again, which would count the user's own password as
// refused and forget the saved one, and the connection fails.
func TestARefusedRedirectionPasswordDoesNotAskTheUserAgain(t *testing.T) {
	attempts := 0
	open := func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		attempts++
		if _, err := request.Ask(); err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("%w: %w", rdp.ErrAuthFailed, fmt.Errorf("%w: refused", rdp.ErrRedirectPasswordRefused))
	}
	host := Host{Protocol: protocolRDP, Address: "broker.example", Port: 3389, User: "alice"}
	conn := newDesktopConn(host, func() {}, open, time.Second, nil, nil)
	defer conn.cancel()
	conn.startDirect()
	deadline := time.Now().Add(5 * time.Second)
	var answered uint64
	for {
		status := conn.Status()
		if status.Phase == sshconn.PhasePasswordPrompt && status.Prompt > answered {
			if answered != 0 {
				t.Fatalf("asked again: attempt %d", status.Attempt)
			}
			answered = status.Prompt
			conn.SubmitPassword("alice-pw")
		}
		if status.Phase == sshconn.PhaseFailed {
			if !errors.Is(status.Err, sshconn.ErrAuthFailed) || !strings.Contains(status.Err.Error(), rdp.ErrRedirectPasswordRefused.Error()) {
				t.Fatalf("failed with %v", status.Err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no failure; phase %v", status.Phase)
		}
		time.Sleep(time.Millisecond)
	}
	if attempts != 1 {
		t.Fatalf("%d attempts, want 1", attempts)
	}
}

// A redirected account's stored answer, refusal and retry count follow the
// account in any case the server spells its domain and user name.
func TestARedirectedAccountMatchesInAnyCase(t *testing.T) {
	type question struct {
		user    string
		attempt int
	}
	asked := make(chan question, 16)
	attempts := 0
	open := func(ctx context.Context, request desktopRequest) (desktop.Session, error) {
		attempts++
		if attempts == 1 {
			first, err := request.AskAccount("CORP", "bob")
			if err != nil {
				return nil, err
			}
			second, err := request.AskAccount("corp", "BOB")
			if err != nil {
				return nil, err
			}
			if first != second {
				return nil, fmt.Errorf("same account asked twice: %q, %q", first, second)
			}
			return nil, fmt.Errorf("%w: %w", rdp.ErrAuthFailed, &rdp.RedirectedAccountError{Domain: "corp", Username: "BOB", Err: errors.New("refused")})
		}
		if _, err := request.AskAccount("Corp", "Bob"); err != nil {
			return nil, err
		}
		return nil, errors.New("done")
	}
	host := Host{Protocol: protocolRDP, Address: "broker.example", Port: 3389, User: "alice"}
	conn := newDesktopConn(host, func() {}, open, time.Second, nil, nil)
	defer conn.cancel()
	go func() {
		var answered uint64
		for {
			status := conn.Status()
			if status.Phase == sshconn.PhasePasswordPrompt && status.Prompt > answered {
				answered = status.Prompt
				asked <- question{status.Endpoint.User, status.Attempt}
				conn.SubmitPassword("pw")
			}
			if status.Phase == sshconn.PhaseFailed || conn.ctx.Err() != nil {
				close(asked)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}()
	conn.startDirect()
	var got []question
	for q := range asked {
		got = append(got, q)
	}
	want := []question{
		{rdpAccountPrefix + `CORP\bob`, 1},
		{rdpAccountPrefix + `Corp\Bob`, 2},
	}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("questions = %v, want %v", got, want)
	}
}
