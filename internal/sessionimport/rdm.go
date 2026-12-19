package sessionimport

import (
	"bytes"
	"crypto/des"
	"crypto/md5"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Remote Desktop Manager (RDM) writes its JSON export (File > Export) either as
// a bare list of entries or as an object whose Connections list holds them.
// Each entry names its kind by ConnectionType, the number of Devolutions'
// connection type enumeration (some builds write the member name instead), and
// its folder as a backslash-separated Group path. SSH Shell entries keep their
// address, port, login and password under Terminal; RDP entries keep their
// address in Url and the login, Windows domain and password under RDP.
const (
	rdmRDP      = 1
	rdmGroup    = 25
	rdmSSHShell = 77

	// rdmDefaultRDPPort is the port an RDP entry uses when it names none.
	rdmDefaultRDPPort = 3389

	// RDM obfuscates each connection type's saved password with its own 3DES
	// key, derived from one of these GUID strings. The keys are built into
	// every RDM and do not depend on the user, the machine or a master
	// password, so the export holds the password in a form anyone can read,
	// not in a protected one.
	rdmSSHPasswordKey = "{D6037472-976A-4EAB-8135-DE779F4EDF29}"
	rdmRDPPasswordKey = "{9E6D0FD3-AD2B-4fe1-BBAC-F520BF2F1AE1}"
)

// rdmTypeNames maps the member names some RDM builds write in ConnectionType to
// their numbers. Names this table lacks read as a kind that is not imported.
var rdmTypeNames = map[string]int{
	"rdp": rdmRDP, "group": rdmGroup, "sshshell": rdmSSHShell,
	"credential": 26, "templategroup": 52, "smartfolder": 113, "root": 92,
	"datasource": 81, "repository": 109, "hub": 101, "document": 45,
	"contact": 31, "dataentry": 32, "datareport": 33, "sheet": 69, "customer": 55,
}

// rdmNotSessions are the entry kinds that are folders, credentials or records
// rather than something to connect to, so leaving them out is not a skipped
// session.
var rdmNotSessions = map[int]bool{
	rdmGroup: true, 26: true, 52: true, 113: true, 92: true, 81: true, 109: true,
	101: true, 45: true, 31: true, 32: true, 33: true, 69: true, 55: true,
}

// rdmConnectionType reads ConnectionType as the number RDM normally writes or as
// a member name. A value that is neither reads as 0, an entry kind that is not
// imported, rather than failing the whole file.
type rdmConnectionType int

func (kind *rdmConnectionType) UnmarshalJSON(data []byte) error {
	text := strings.Trim(strings.TrimSpace(string(data)), `"`)
	if number, err := strconv.Atoi(text); err == nil {
		*kind = rdmConnectionType(number)
	} else {
		*kind = rdmConnectionType(rdmTypeNames[strings.ToLower(text)])
	}
	return nil
}

type rdmEntry struct {
	Type     rdmConnectionType `json:"ConnectionType"`
	Name     string            `json:"Name"`
	Group    string            `json:"Group"`
	URL      string            `json:"Url"`
	Terminal rdmTerminal       `json:"Terminal"`
	RDP      rdmRDPSettings    `json:"RDP"`
}

// rdmRDP is the RDP part of an entry. The address is the entry's own Url. RDM
// keeps the login's Windows domain apart from the account name, and its port is
// 3389 unless the entry says otherwise.
type rdmRDPSettings struct {
	User         string     `json:"UserName"`
	Domain       string     `json:"Domain"`
	Port         lenientInt `json:"Port"`
	SafePassword string     `json:"SafePassword"`
}

// rdmTerminal is the SSH Shell part of an entry. Its private key settings are
// read as loose fields because their names differ between RDM versions; any
// non-empty one means a key is configured and SafePassword may be its
// passphrase, not the login password.
type rdmTerminal struct {
	Host         string     `json:"Host"`
	Port         lenientInt `json:"HostPort"`
	User         string     `json:"Username"`
	SafePassword string     `json:"SafePassword"`
	raw          map[string]json.RawMessage
}

func (terminal *rdmTerminal) UnmarshalJSON(data []byte) error {
	type plain rdmTerminal
	if err := json.Unmarshal(data, (*plain)(terminal)); err != nil {
		return err
	}
	return json.Unmarshal(data, &terminal.raw)
}

// usesKey reports whether the entry configures a private key or certificate.
func (terminal rdmTerminal) usesKey() bool {
	for name, value := range terminal.raw {
		lower := strings.ToLower(name)
		if strings.Contains(lower, "prompt") || !strings.Contains(lower, "privatekey") && !strings.Contains(lower, "keyfile") {
			continue
		}
		var text string
		if json.Unmarshal(value, &text) == nil && strings.TrimSpace(text) != "" {
			return true
		}
	}
	return false
}

// ParseRDM reads a Remote Desktop Manager JSON export. SSH Shell and RDP
// entries come out with their folders and, when the entry saves a login
// password, that password; entries of other kinds are counted as skipped.
func ParseRDM(path string) (Result, error) {
	data, err := readFileBytes(path)
	if err != nil {
		return Result{}, err
	}
	data = bytes.TrimPrefix(data, []byte(bom))
	var entries []rdmEntry
	switch first := firstJSONByte(data); first {
	case '[':
		err = json.Unmarshal(data, &entries)
	case '{':
		var export struct {
			Connections *[]rdmEntry `json:"Connections"`
		}
		if err = json.Unmarshal(data, &export); err == nil {
			if export.Connections == nil {
				return Result{}, errors.New("not a Remote Desktop Manager export: it has no Connections list")
			}
			entries = *export.Connections
		}
	default:
		err = errors.New("it is not JSON")
	}
	if err != nil {
		return Result{}, fmt.Errorf("not a Remote Desktop Manager export: %s", electermJSONProblem(err))
	}
	var result Result
	source := filepath.Base(path)
	shortened, unreadable := false, 0
	for _, entry := range entries {
		if entry.Type != rdmSSHShell && entry.Type != rdmRDP {
			if !rdmNotSessions[int(entry.Type)] {
				result.Skipped++
			}
			continue
		}
		if len(result.Entries) >= MaxEntries {
			result.warn("%s: more than %d sessions; the rest were not read", source, MaxEntries)
			break
		}
		group, cut := netcattyGroup(strings.ReplaceAll(entry.Group, `\`, "/"))
		shortened = shortened || cut
		kind, host, user, port := SSH, entry.Terminal.Host, entry.Terminal.User, int(entry.Terminal.Port)
		key, secret := rdmSSHPasswordKey, entry.Terminal.SafePassword
		if entry.Type == rdmRDP {
			kind, host, user, port = RDP, entry.URL, rdmRDPUser(entry.RDP), int(entry.RDP.Port)
			if port == 0 {
				port = rdmDefaultRDPPort
			}
			key, secret = rdmRDPPasswordKey, entry.RDP.SafePassword
		} else if entry.Terminal.usesKey() {
			// A private key entry may keep its passphrase in SafePassword, not
			// the login password.
			result.Keys++
			secret = ""
		}
		password := ""
		if secret != "" {
			if password = rdmDeobfuscate(secret, key); password == "" {
				unreadable++
			}
		}
		before := len(result.Entries)
		result.add(Entry{
			Name: entry.Name, Group: group, Protocol: kind, Host: host, Port: port,
			User: user, Password: password, Source: source,
		})
		if len(result.Entries) > before && password != "" {
			result.PlainSecrets++
		}
	}
	if shortened {
		result.warn("%s: folders nested more than %d levels deep were shortened", source, maxGroupDepth)
	}
	if unreadable > 0 {
		result.warn("%s: %d saved passwords are protected in a form that cannot be read and were not imported", source, unreadable)
	}
	return result, nil
}

func firstJSONByte(data []byte) byte {
	if trimmed := bytes.TrimLeft(data, " \t\r\n"); len(trimmed) > 0 {
		return trimmed[0]
	}
	return 0
}

// rdmRDPUser is the account an RDP entry signs in as. RDM keeps the Windows
// domain in its own field; Motty's RDP host accepts it before the account name
// ("CORP\alice"), as Windows writes it. An account that already names a domain
// or is a user principal name is left as it is.
func rdmRDPUser(rdp rdmRDPSettings) string {
	return rdpLoginUser(rdp.User, rdp.Domain)
}

// rdpLoginUser joins a Windows account and its domain the way Motty's RDP host
// accepts them. An account that already names a domain or is a user principal
// name is left as it is.
func rdpLoginUser(user, domain string) string {
	user, domain = strings.TrimSpace(user), strings.TrimSpace(domain)
	if user == "" || domain == "" || strings.ContainsAny(user, `\@`) {
		return user
	}
	return domain + `\` + user
}

// rdmDeobfuscate undoes RDM's password obfuscation: base64 of 3DES-ECB with
// PKCS#7 padding, keyed by the MD5 of a constant string (two-key 3DES, as .NET
// builds from a 16-byte key). It returns "" for anything that does not decode
// to clean UTF-8 text, such as a password RDM protected some other way.
func rdmDeobfuscate(encoded, key string) string {
	cipherText, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
	if err != nil || len(cipherText) == 0 || len(cipherText)%des.BlockSize != 0 {
		return ""
	}
	sum := md5.Sum([]byte(key))
	block, err := des.NewTripleDESCipher(append(sum[:], sum[:8]...))
	if err != nil {
		return ""
	}
	plain := make([]byte, len(cipherText))
	for offset := 0; offset < len(plain); offset += des.BlockSize {
		block.Decrypt(plain[offset:], cipherText[offset:])
	}
	padding := int(plain[len(plain)-1])
	if padding < 1 || padding > des.BlockSize || padding > len(plain) {
		return ""
	}
	for _, value := range plain[len(plain)-padding:] {
		if int(value) != padding {
			return ""
		}
	}
	plain = plain[:len(plain)-padding]
	if !utf8.Valid(plain) || bytes.IndexByte(plain, 0) >= 0 {
		return ""
	}
	return string(plain)
}
