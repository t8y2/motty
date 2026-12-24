package rdp

import (
	"errors"
	"fmt"
	"testing"

	"motty/internal/rdpcore/protocol/nla"
	"motty/internal/rdpcore/protocol/pdu"
	"motty/internal/rdpcore/protocol/x224"
)

// A redirection logs on with the password it sends; without one, with the
// user's own while the account stays the user's, and for any other account
// with the one Options.AskRedirectPassword gives, asked once per redirection.
// The user's password never goes to another account.
func TestRedirectedAccountsGetTheirOwnPassword(t *testing.T) {
	username := func(name string) *pdu.RedirectInfo {
		return &pdu.RedirectInfo{Flags: pdu.LBUsername, Username: name}
	}
	tests := []struct {
		name        string
		redirection *pdu.RedirectInfo
		ask         bool
		want        [3]string
		asked       string
		own         bool // LBPassword is set, but the password used is not the redirection's
	}{
		{name: "no redirection", want: [3]string{"CORP", "alice", "own"}},
		{name: "no account named", redirection: &pdu.RedirectInfo{Flags: pdu.LBTargetNetAddress}, want: [3]string{"CORP", "alice", "own"}},
		{name: "the same account", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBDomain, Username: "ALICE", Domain: "corp"}, want: [3]string{"corp", "ALICE", "own"}},
		{name: "a password sent", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "bob", Password: []byte{'p', 0, 'w', 0, 0, 0}}, ask: true, want: [3]string{"CORP", "bob", "pw"}},
		{name: "the user's password sent back", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "alice", Password: []byte{'o', 0, 'w', 0, 'n', 0, 0, 0}}, want: [3]string{"CORP", "alice", "own"}, own: true},
		{name: "the user's password under another spelling", redirection: &pdu.RedirectInfo{Flags: pdu.LBDomain | pdu.LBUsername | pdu.LBPassword, Domain: "OTHER", Username: "alice@corp.example", Password: []byte{'o', 0, 'w', 0, 'n', 0, 0, 0}}, want: [3]string{"OTHER", "alice@corp.example", "own"}},
		{name: "another account with the user's password", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "bob", Password: []byte{'o', 0, 'w', 0, 'n', 0, 0, 0}}, want: [3]string{"CORP", "bob", "own"}},
		{name: "the user's account in another case with the user's password", redirection: &pdu.RedirectInfo{Flags: pdu.LBDomain | pdu.LBUsername | pdu.LBPassword, Domain: "corp", Username: "ALICE", Password: []byte{'o', 0, 'w', 0, 'n', 0, 0, 0}}, want: [3]string{"corp", "ALICE", "own"}, own: true},
		{name: "a cookie for the user's account", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword | pdu.LBPasswordIsPKEncrypted, Username: "alice", Password: []byte{1, 2, 3, 4}}, want: [3]string{"CORP", "alice", "own"}, own: true},
		{name: "a cookie for another account", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword | pdu.LBPasswordIsPKEncrypted, Username: "bob", Password: []byte{1, 2, 3, 4}}, ask: true, want: [3]string{"CORP", "bob", "asked"}, asked: `CORP\bob`, own: true},
		{name: "another password for the user's account", redirection: &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "alice", Password: []byte{'p', 0, 'w', 0, 0, 0}}, want: [3]string{"CORP", "alice", "pw"}},
		{name: "another user", redirection: username("bob"), ask: true, want: [3]string{"CORP", "bob", "asked"}, asked: `CORP\bob`},
		{name: "another spelling", redirection: username("alice@corp.example"), ask: true, want: [3]string{"CORP", "alice@corp.example", "asked"}, asked: `CORP\alice@corp.example`},
		{name: "another domain", redirection: &pdu.RedirectInfo{Flags: pdu.LBDomain, Domain: "OTHER"}, ask: true, want: [3]string{"OTHER", "alice", "asked"}, asked: `OTHER\alice`},
		{name: "nobody to ask", redirection: username("bob"), want: [3]string{"CORP", "bob", ""}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			options := DefaultOptions()
			options.Host = "broker.example"
			options.Domain, options.Username, options.Password = "CORP", "alice", "own"
			var asked []string
			if test.ask {
				options.AskRedirectPassword = func(domain, username string) (string, error) {
					asked = append(asked, domain+`\`+username)
					return "asked", nil
				}
			}
			client, err := NewClient(options)
			if err != nil {
				t.Fatal(err)
			}
			client.redirection = test.redirection
			for i := range 3 { // NLA and the Client Info PDU both read them, and a reconnection
				if i == 2 && test.redirection != nil {
					again := *test.redirection
					client.redirection = &again
				}
				domain, username, password, err := client.credentials()
				if err != nil {
					t.Fatal(err)
				}
				if got := [3]string{domain, username, password}; got != test.want {
					t.Fatalf("credentials = %q, want %q", got, test.want)
				}
				if sent := test.redirection != nil && test.redirection.Flags&pdu.LBPassword != 0 && !test.own; client.sentPassword != sent {
					t.Fatalf("sentPassword = %v, want %v", client.sentPassword, sent)
				}
			}
			if test.asked == "" && len(asked) != 0 || test.asked != "" && (len(asked) != 1 || asked[0] != test.asked) {
				t.Fatalf("asked %q, want %q once", asked, test.asked)
			}
		})
	}
}

// Declining the question ends the attempt as a refused logon.
func TestDecliningTheRedirectedAccountsPasswordEndsTheAttempt(t *testing.T) {
	options := DefaultOptions()
	options.Host = "broker.example"
	options.Username, options.Password = "alice", "own"
	declined := errors.New("declined")
	asks := 0
	options.AskRedirectPassword = func(string, string) (string, error) { asks++; return "", declined }
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	client.redirection = &pdu.RedirectInfo{Flags: pdu.LBUsername, Username: "bob"}
	for range 2 { // no NLA probe or fallback asks again
		_, _, password, err := client.credentials()
		if !errors.Is(err, declined) || !errors.Is(err, ErrAuthFailed) || !errors.Is(err, nla.ErrCredentialsFatal) || password != "" {
			t.Fatalf("credentials = %q, %v; want no password and a fatal refusal", password, err)
		}
	}
	if asks != 1 {
		t.Fatalf("asked %d times, want once", asks)
	}
	if canRetryCredSSP(fmt.Errorf("wrapped: %w", func() error { _, _, _, err := client.credentials(); return err }())) {
		t.Fatal("a declined question is retried")
	}
}

// A redirection that names no account follows on as the account an earlier
// one named, not as the user's own: the user's password never goes there.
func TestARedirectionChainKeepsTheAccountAnEarlierHopNamed(t *testing.T) {
	options := DefaultOptions()
	options.Host = "broker.example"
	options.Domain, options.Username, options.Password = "CORP", "alice", "own"
	asks := 0
	options.AskRedirectPassword = func(domain, username string) (string, error) {
		asks++
		return "bob-pw", nil
	}
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	// What connectFollowing does for each hop.
	follow := func(ri *pdu.RedirectInfo) {
		client.chainFrom()
		client.redirection = ri
	}
	follow(&pdu.RedirectInfo{Flags: pdu.LBUsername, Username: "bob"})
	if _, username, password, err := client.credentials(); err != nil || username != "bob" || password != "bob-pw" {
		t.Fatalf("first hop = %q %q %v", username, password, err)
	}
	follow(&pdu.RedirectInfo{Flags: pdu.LBTargetNetAddress})
	domain, username, password, err := client.credentials()
	if err != nil || domain != "CORP" || username != "bob" || password != "bob-pw" {
		t.Fatalf("second hop = %q %q %q %v, want bob's account and password", domain, username, password, err)
	}
	if asks != 1 {
		t.Fatalf("asked %d times, want once", asks)
	}
	// bob's answer sent back is still the user's answer: its refusal asks for
	// bob's password again.
	follow(&pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "bob", Password: []byte{'b', 0, 'o', 0, 'b', 0, '-', 0, 'p', 0, 'w', 0, 0, 0}})
	if _, _, password, err := client.credentials(); err != nil || password != "bob-pw" || !client.askedPassword || client.sentPassword {
		t.Fatalf("bob's answer sent back = %q %v, asked %v, sent %v; want the user's answer", password, err, client.askedPassword, client.sentPassword)
	}
	// Sent back under another spelling, it is still that answer, and its
	// refusal names the account as it was asked.
	follow(&pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "BOB", Password: []byte{'b', 0, 'o', 0, 'b', 0, '-', 0, 'p', 0, 'w', 0, 0, 0}})
	if _, _, _, err := client.credentials(); err != nil || !client.askedPassword || client.askedUser != "bob" || client.askedDomain != "CORP" {
		t.Fatalf("bob's answer sent back as BOB: %v, asked %v as %q\\%q", err, client.askedPassword, client.askedDomain, client.askedUser)
	}
	// A password an earlier hop sent goes on with its account, unasked.
	follow(&pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "carol", Password: []byte{'c', 0, 'p', 0, 0, 0}})
	follow(&pdu.RedirectInfo{Flags: pdu.LBTargetNetAddress})
	follow(&pdu.RedirectInfo{Flags: pdu.LBTargetNetAddress})
	if _, username, password, err := client.credentials(); err != nil || username != "carol" || password != "cp" {
		t.Fatalf("after carol's hop = %q %q %v, want carol's account and the password sent for it", username, password, err)
	}
	if !client.sentPassword {
		t.Fatal("the password an earlier hop sent counts as the user's")
	}
	// Named again in another case, carol's account keeps the password sent
	// for it.
	follow(&pdu.RedirectInfo{Flags: pdu.LBUsername, Username: "CAROL"})
	if _, username, password, err := client.credentials(); err != nil || username != "CAROL" || password != "cp" || !client.sentPassword {
		t.Fatalf("carol's account as CAROL = %q %q %v, sent %v; want the password sent for it", username, password, err, client.sentPassword)
	}
	if asks != 1 {
		t.Fatalf("asked %d times, want once", asks)
	}
	// A new connection starts from the user's own account again.
	client.chained, client.chainHasPassword, client.redirection = false, false, &pdu.RedirectInfo{Flags: pdu.LBTargetNetAddress}
	if _, username, password, _ := client.credentials(); username != "alice" || password != "own" {
		t.Fatalf("after the chain = %q %q", username, password)
	}
}

// An answer the user gave for another account that is the user's own password
// as well, sent back by a redirection, is still that answer: its refusal is
// that account's, not the user's own.
func TestAnAnswerThatIsTheUsersPasswordStaysTheAnswer(t *testing.T) {
	options := DefaultOptions()
	options.Host = "broker.example"
	options.Domain, options.Username, options.Password = "CORP", "alice", "own"
	options.AskRedirectPassword = func(string, string) (string, error) { return "own", nil }
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	client.chainFrom()
	client.redirection = &pdu.RedirectInfo{Flags: pdu.LBUsername, Username: "bob"}
	if _, _, password, err := client.credentials(); err != nil || password != "own" {
		t.Fatalf("bob's password = %q %v", password, err)
	}
	client.chainFrom()
	client.redirection = &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword, Username: "bob", Password: []byte{'o', 0, 'w', 0, 'n', 0, 0, 0}}
	if _, _, _, err := client.credentials(); err != nil || !client.askedPassword || client.sentPassword || client.askedUser != "bob" {
		t.Fatalf("bob's answer sent back: %v, asked %v as %q, sent %v; want bob's answer", err, client.askedPassword, client.askedUser, client.sentPassword)
	}
}

// Once the redirection's cookie has authenticated the session over RDSTLS,
// the Client Info PDU asks the user for nothing.
func TestRDSTLSAsksForNoPassword(t *testing.T) {
	options := DefaultOptions()
	options.Host = "broker.example"
	options.Domain, options.Username, options.Password = "CORP", "alice", "own"
	asks := 0
	options.AskRedirectPassword = func(string, string) (string, error) { asks++; return "asked", nil }
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	client.redirection = &pdu.RedirectInfo{Flags: pdu.LBUsername | pdu.LBPassword | pdu.LBPasswordIsPKEncrypted, Username: "bob", Password: []byte{1, 2, 3, 4}}
	client.selectedProtocol = x224.ProtocolRDSTLS
	if _, username, password, err := client.credentials(); err != nil || username != "bob" || password != "" {
		t.Fatalf("credentials = %q %q %v, want bob's account and no password", username, password, err)
	}
	if asks != 0 {
		t.Fatalf("asked %d times, want none", asks)
	}
}

// The same redirected account is answered and refused once however the
// server spells its domain and user name.
func TestRedirectedAccountMapsMatchInAnyCase(t *testing.T) {
	options := DefaultOptions()
	options.Host = "broker.example"
	options.Domain, options.Username, options.Password = "CORP", "alice", "own"
	asks := 0
	options.AskRedirectPassword = func(domain, username string) (string, error) {
		asks++
		return "bob-pw", nil
	}
	client, err := NewClient(options)
	if err != nil {
		t.Fatal(err)
	}
	client.chainFrom()
	client.redirection = &pdu.RedirectInfo{Flags: pdu.LBUsername, Username: "bob"}
	if _, _, password, err := client.credentials(); err != nil || password != "bob-pw" {
		t.Fatalf("first hop = %q, %v", password, err)
	}
	client.chainFrom()
	client.redirection = &pdu.RedirectInfo{Flags: pdu.LBDomain | pdu.LBUsername, Domain: "corp", Username: "BOB"}
	if _, _, password, err := client.credentials(); err != nil || password != "bob-pw" || asks != 1 || !client.askedPassword || client.askedDomain != "CORP" || client.askedUser != "bob" {
		t.Fatalf("same account in another case = %q, %v, asked %d as %q\\%q; want bob's stored answer once", password, err, asks, client.askedDomain, client.askedUser)
	}
	refused := DefaultOptions()
	refused.Host = "broker.example"
	refused.Domain, refused.Username = "CORP", "alice"
	declined := errors.New("declined")
	refusedAsks := 0
	refused.AskRedirectPassword = func(string, string) (string, error) { refusedAsks++; return "", declined }
	another, err := NewClient(refused)
	if err != nil {
		t.Fatal(err)
	}
	another.redirection = &pdu.RedirectInfo{Flags: pdu.LBUsername, Username: "bob"}
	if _, _, _, err := another.credentials(); !errors.Is(err, declined) {
		t.Fatalf("first refusal = %v, want declined", err)
	}
	another.redirection = &pdu.RedirectInfo{Flags: pdu.LBDomain | pdu.LBUsername, Domain: "corp", Username: "BOB"}
	if _, _, _, err := another.credentials(); !errors.Is(err, declined) || refusedAsks != 1 {
		t.Fatalf("same account in another case = %v, asked %d times; want one refusal", err, refusedAsks)
	}
}
