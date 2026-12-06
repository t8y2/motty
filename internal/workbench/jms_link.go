package workbench

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
	"strings"
)

// JumpServer's web terminal hands a session to a desktop client as
//
//	jms://<base64 of a JSON object>
//
// The object names the JumpServer endpoint to connect to and a one-time
// connection token: the client logs in to the endpoint as "JMS-<token id>"
// with the token value as the password, and the endpoint opens the asset the
// token was issued for. Version 2 carries the token's id and value at the top
// level; earlier versions nest them in a "token" object. Windows appends a "/"
// to the link it passes to the handler.

// jmsPayload is the part of a jms:// link Motty reads.
type jmsPayload struct {
	ID       string          `json:"id"`
	Value    string          `json:"value"`
	Name     string          `json:"name"`
	Protocol string          `json:"protocol"`
	Token    json.RawMessage `json:"token"`
	Asset    struct {
		Name string `json:"name"`
	} `json:"asset"`
	Endpoint struct {
		Host string          `json:"host"`
		Port json.RawMessage `json:"port"`
	} `json:"endpoint"`
}

// jmsToken is the nested token object of older links.
type jmsToken struct {
	ID    string `json:"id"`
	Value string `json:"value"`
}

// jmsProtocolError is a well-formed JumpServer link for a protocol Motty does
// not open from one.
type jmsProtocolError struct{ protocol string }

func (err jmsProtocolError) Error() string {
	return "workbench: jms link for protocol " + err.protocol
}

// parseJMSLink reads a jms:// link into the connection it asks for: SSH opens a
// terminal and SFTP the file window, both on the JumpServer endpoint with the
// link's token. The token is a password for this connection only.
func parseJMSLink(link string) (connection, error) {
	encoded := strings.TrimRight(strings.TrimSpace(link[len("jms://"):]), "/")
	data, err := decodeJMSPayload(encoded)
	if err != nil {
		return connection{}, errBadTarget
	}
	var payload jmsPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return connection{}, errBadTarget
	}
	id, value := strings.TrimSpace(payload.ID), payload.Value
	if len(payload.Token) > 0 && payload.Token[0] == '{' {
		var token jmsToken
		if err := json.Unmarshal(payload.Token, &token); err != nil {
			return connection{}, errBadTarget
		}
		if strings.TrimSpace(token.ID) != "" {
			id = strings.TrimSpace(token.ID)
		}
		if token.Value != "" {
			value = token.Value
		}
	}
	files := false
	switch protocol := strings.ToLower(strings.TrimSpace(payload.Protocol)); protocol {
	case "ssh":
	case "sftp":
		files = true
	case "":
		return connection{}, errBadTarget
	default:
		return connection{}, jmsProtocolError{protocol: protocol}
	}
	host := strings.TrimSpace(payload.Endpoint.Host)
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	port, ok := jmsPort(payload.Endpoint.Port)
	if id == "" || value == "" || !validHost(host) || !ok {
		return connection{}, errBadTarget
	}
	label := strings.TrimSpace(payload.Asset.Name)
	if label == "" {
		label = strings.TrimSpace(payload.Name)
	}
	return connection{
		target:           target{user: "JMS-" + id, host: host, port: port},
		password:         value,
		files:            files,
		label:            label,
		explicitProtocol: true,
		interactiveOnly:  !files,
	}, nil
}

// decodeJMSPayload decodes the link's base64, in either alphabet and with or
// without padding: launchers differ.
func decodeJMSPayload(encoded string) ([]byte, error) {
	encoded = strings.TrimRight(encoded, "=")
	if strings.ContainsAny(encoded, "-_") {
		return base64.RawURLEncoding.DecodeString(encoded)
	}
	return base64.RawStdEncoding.DecodeString(encoded)
}

// jmsPort reads the endpoint port, which JumpServer writes as a number and
// some deployments as a string.
func jmsPort(raw json.RawMessage) (uint16, bool) {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	value, err := strconv.Atoi(strings.TrimSpace(text))
	if err != nil || value < 1 || value > 65535 {
		return 0, false
	}
	return uint16(value), true
}
