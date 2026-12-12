package workbench

import (
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func jmsLink(json string, encoding *base64.Encoding) string {
	return "jms://" + encoding.EncodeToString([]byte(json))
}

// JumpServer's client link logs in to its endpoint with the one-time token and
// names the asset; SSH opens a terminal and SFTP the file window.
func TestParseConnectionReadsAJumpServerLink(t *testing.T) {
	v2 := `{"version":2,"id":"tok-1","value":"v+/=","name":"ubuntu@研发[2026-12-02_11:00:07]","protocol":"%s",` +
		`"token":"v+/=","file":"","command":"","asset":{"name":"研发","address":"10.104.1.129"},"endpoint":{"host":"10.103.1.20","port":2222}}`
	for _, test := range []struct {
		link  string
		files bool
	}{
		{jmsLink(strings.Replace(v2, "%s", "ssh", 1), base64.StdEncoding) + "/", false}, // Windows adds the slash
		{jmsLink(strings.Replace(v2, "%s", "sftp", 1), base64.StdEncoding), true},
		{jmsLink(strings.Replace(v2, "%s", "SSH", 1), base64.RawURLEncoding), false},
	} {
		parsed, err := parseConnection(test.link)
		if err != nil {
			t.Fatalf("parseConnection(%q): %v", test.link, err)
		}
		if parsed.user != "JMS-tok-1" || parsed.password != "v+/=" || parsed.host != "10.103.1.20" || parsed.port != 2222 ||
			parsed.label != "研发" || parsed.files != test.files || parsed.protocol != protocolSSH || parsed.interactiveOnly != !test.files {
			t.Fatalf("parseConnection(%q) = %+v", test.link, parsed)
		}
		if text, _, link, interactiveOnly := launchText([]string{test.link}); !link || interactiveOnly || text != test.link {
			t.Fatalf("launchText(%q) = %q, %v, %v", test.link, text, link, interactiveOnly)
		}
	}
}

// Older links nest the token in an object, and some write the port as text.
func TestParseConnectionReadsALegacyJumpServerToken(t *testing.T) {
	link := jmsLink(`{"protocol":"ssh","name":"db","token":{"id":"old","value":"pw"},"endpoint":{"host":"jms.example.com","port":"2223"}}`, base64.StdEncoding)
	parsed, err := parseConnection(link)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.user != "JMS-old" || parsed.password != "pw" || parsed.host != "jms.example.com" || parsed.port != 2223 || parsed.label != "db" {
		t.Fatalf("parsed = %+v", parsed)
	}
}

// A link for a protocol Motty does not open from JumpServer says which; a
// damaged one is refused without guessing, and neither puts the token on screen.
func TestParseConnectionRefusesJumpServerLinksItCannotOpen(t *testing.T) {
	rdp := jmsLink(`{"protocol":"rdp","id":"t","value":"v","endpoint":{"host":"h","port":3389}}`, base64.StdEncoding)
	var protocol jmsProtocolError
	if _, err := parseConnection(rdp); !errors.As(err, &protocol) || protocol.protocol != "rdp" {
		t.Fatalf("rdp link: %v", err)
	}
	for _, link := range []string{
		"jms://%%%",
		jmsLink(`not json`, base64.StdEncoding),
		jmsLink(`{"protocol":"ssh","value":"v","endpoint":{"host":"h","port":22}}`, base64.StdEncoding), // no token id
		jmsLink(`{"protocol":"ssh","id":"t","endpoint":{"host":"h","port":22}}`, base64.StdEncoding),    // no token value
		jmsLink(`{"protocol":"ssh","id":"t","value":"v","endpoint":{"host":"h","port":0}}`, base64.StdEncoding),
		jmsLink(`{"protocol":"ssh","id":"t","value":"v","endpoint":{"host":"-oProxy","port":22}}`, base64.StdEncoding),
	} {
		if _, err := parseConnection(link); !errors.Is(err, errBadTarget) {
			t.Errorf("parseConnection(%q) = %v, want errBadTarget", link, err)
		}
		if got := redactLaunchText(link); got != "jms://***" {
			t.Errorf("redactLaunchText(%q) = %q", link, got)
		}
	}
}
