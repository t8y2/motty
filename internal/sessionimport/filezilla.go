package sessionimport

import (
	"encoding/base64"
	"encoding/xml"
	"errors"
	"fmt"
	"motty/internal/ftpclient"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// FileZilla keeps its site manager in sitemanager.xml and the servers it has
// connected to lately in recentservers.xml, both next to its settings. The two
// files hold the same Server elements, so one reader takes either, and a folder
// in the tree becomes a group here.
//
// A site names its protocol by number and its login style by another. SFTP sites
// arrive as SSH hosts, which is what Motty reaches an SFTP server with; FTP and
// FTPS sites arrive as FTP hosts. A password the file holds is offered to the
// vault as every other client's is, and only when the site says it should be
// saved: a site set to ask, to answer a keyboard-interactive prompt, or to use a
// key file carries no password. An SFTP site that uses a key file names it in
// Keyfile, and arrives with that path. Both spellings of the LogonType element
// are read: FileZilla 3.72 writes "Logontype" where older files write
// "LogonType".
// These are the numbers FileZilla writes in <Protocol>, in FileZilla's own
// order: 2 is HTTP and 3 is implicit FTPS (FTPS), 4 is explicit FTPS (FTPES) and
// 6 is plain FTP chosen despite a server that offered TLS. A real export writes
// only the number, never <Encryption> or <TLS>, so the number decides the kind.
const (
	fileZillaFTP = iota
	fileZillaSFTP
	fileZillaFTPOverHTTP
	fileZillaImplicitFTPS
	fileZillaFTPES
	_ // HTTPS
	fileZillaInsecureFTP
)

const (
	fileZillaLogonAnonymous = iota
	fileZillaLogonNormal
	fileZillaLogonAskPassword
	fileZillaLogonInteractive
	fileZillaLogonAccount
	fileZillaLogonKeyFile
)

// fileZillaSite is one Server element. The numbers stay strings: a damaged file
// that writes no port, or one the client has left blank, is a site at its
// protocol's own port rather than a file that fails to open.
type fileZillaSite struct {
	// Name is what a newer FileZilla or a fork writes for a site; the plain
	// client shows the host instead. Either spelling of the name is read.
	Name           string            `xml:"Name"`
	Labeled        string            `xml:"name,attr"`
	Host           string            `xml:"Host"`
	Port           string            `xml:"Port"`
	Protocol       string            `xml:"Protocol"`
	User           string            `xml:"User"`
	Pass           fileZillaPassword `xml:"Pass"`
	LogonType      string            `xml:"LogonType"`
	LogonTypeLower string            `xml:"Logontype"`
	KeyFile        string            `xml:"Keyfile"`
	Encryption     string            `xml:"Encryption"`
	// Folder is the path the site starts its transfer at. It is not this
	// client's group, which is the element the site sits inside.
	Folder string `xml:"Folder"`
}

// fileZillaPassword is a Pass element. FileZilla 3.72 writes ordinary
// passwords in base64 with an attribute to say so; earlier versions, and sites
// edited by hand, write them as plain text. The two are told apart by the
// attribute, never by guessing whether a string happens to decode.
type fileZillaPassword struct {
	Value    string `xml:",chardata"`
	Encoding string `xml:"encoding,attr"`
}

func (p fileZillaPassword) decoded() (string, bool) {
	value := p.Value
	enc := strings.TrimSpace(p.Encoding)
	if strings.EqualFold(enc, "crypt") {
		// Master-password-protected FileZilla export: secret is encrypted, not plaintext.
		return "", true
	}
	if enc == "" {
		return value, false
	}
	if !strings.EqualFold(enc, "base64") {
		return "", true
	}
	value = strings.TrimSpace(value)
	plain, err := base64.StdEncoding.DecodeString(value)
	if err != nil {
		return "", false
	}
	return string(plain), false
}

// fileZillaTree is one Folder of the site manager, whose own name is its text.
type fileZillaTree struct {
	Name    string          `xml:",chardata"`
	Sites   []fileZillaSite `xml:"Server"`
	Folders []fileZillaTree `xml:"Folder"`
}

// fileZillaDocument is the root both files share.
type fileZillaDocument struct {
	Servers []fileZillaSite `xml:"Servers>Server"`
	Recents []fileZillaSite `xml:"Servers>RecentServer"`
	Folders []fileZillaTree `xml:"Servers>Folder"`
	// recentservers.xml as FileZilla writes it.
	RecentServers []fileZillaSite `xml:"RecentServers>Server"`
}

var errFileZillaNotRegular = errors.New("not a regular file")

// ParseFileZilla reads a FileZilla site manager or recent servers file.
func ParseFileZilla(path string) (Result, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return Result{}, err
	}
	if !info.Mode().IsRegular() {
		return Result{}, &os.PathError{Op: "read", Path: path, Err: errFileZillaNotRegular}
	}
	text, err := readFile(path)
	if err != nil {
		return Result{}, err
	}
	var document fileZillaDocument
	if err := xml.Unmarshal([]byte(text), &document); err != nil {
		return Result{}, fmt.Errorf("%s is not a FileZilla export: %v", filepath.Base(path), err)
	}
	if document.Servers == nil && document.Recents == nil && document.RecentServers == nil && document.Folders == nil {
		return Result{}, fmt.Errorf("%s holds no FileZilla servers", filepath.Base(path))
	}
	source := filepath.Base(path)
	var result Result
	for _, site := range document.Servers {
		addFileZillaSite(&result, site, "", source)
	}
	for _, site := range append(document.Recents, document.RecentServers...) {
		addFileZillaSite(&result, site, "", source)
	}
	for _, folder := range document.Folders {
		addFileZillaFolder(&result, folder, "", source, 0)
	}
	return result, nil
}

// addFileZillaFolder walks one folder of the site manager, keeping the path the
// folders make so a tree arrives as a tree.
func addFileZillaFolder(result *Result, folder fileZillaTree, group, source string, depth int) {
	if depth > maxGroupDepth {
		result.warn("%s: a group more than %d folders deep was left out", source, maxGroupDepth)
		return
	}
	name := clean(folder.Name, maxNameLength)
	if name != "" {
		if group == "" {
			group = name
		} else {
			group += "/" + name
		}
	}
	for _, site := range folder.Sites {
		addFileZillaSite(result, site, group, source)
	}
	for _, child := range folder.Folders {
		addFileZillaFolder(result, child, group, source, depth+1)
	}
}

func addFileZillaSite(result *Result, site fileZillaSite, group, source string) {
	host := strings.TrimSpace(site.Host)
	if host == "" {
		result.Skipped++
		return
	}
	user := strings.TrimSpace(site.User)
	password, encrypted := site.Pass.decoded()
	if encrypted {
		result.warn("%s: %s has a master-password-protected password; import the password manually", source, host)
		password = ""
	}
	protocol, err := strconv.Atoi(strings.TrimSpace(site.Protocol))
	if err != nil {
		result.Skipped++
		return
	}
	logonText := strings.TrimSpace(site.LogonType)
	if logonText == "" {
		logonText = strings.TrimSpace(site.LogonTypeLower)
	}
	logon := fileZillaLogonNormal
	if logonText != "" {
		logon, err = strconv.Atoi(logonText)
		if err != nil {
			result.Skipped++
			return
		}
	}
	port := 0
	if text := strings.TrimSpace(site.Port); text != "" {
		number, err := strconv.Atoi(text)
		if err != nil || number < 1 || number > 65535 {
			result.warn("%s: %s names a port that cannot be used", source, host)
			result.Skipped++
			return
		}
		port = number
	}
	switch logon {
	case fileZillaLogonAnonymous:
		user, password = "anonymous", ""
	case fileZillaLogonNormal:
	case fileZillaLogonAskPassword, fileZillaLogonInteractive, fileZillaLogonKeyFile:
		password = ""
	default:
		result.Skipped++
		return
	}
	if password != "" {
		result.PlainSecrets++
	}
	name := strings.TrimSpace(site.Name)
	if name == "" {
		name = strings.TrimSpace(site.Labeled)
	}
	if name == "" {
		name = host
		if user != "" {
			name = user + "@" + host
		}
	}
	switch protocol {
	case fileZillaFTP, fileZillaImplicitFTPS, fileZillaFTPES, fileZillaInsecureFTP:
		mode, specified := fileZillaFTPMode(protocol, site.Encryption)
		result.add(Entry{Protocol: FTP, FTPMode: mode, needsFTPMode: !specified, Name: name, Group: group,
			Host: host, Port: port, User: user, Password: password, Source: source})
	case fileZillaSFTP:
		entry := Entry{Name: name, Group: group, Host: host, Port: port, User: user,
			Password: password, Source: source}
		if logon == fileZillaLogonKeyFile {
			if key := strings.TrimSpace(site.KeyFile); key != "" && validText(key) {
				entry.SSHSettings = &SSHSettings{IdentityFiles: []string{key}}
			} else {
				// A site that names no key uses FileZilla's global list, which
				// is not in this file, so the best an imported site can do is
				// say that an agent answers rather than guess which identity.
				entry.SSHSettings = &SSHSettings{Auth: "agent"}
			}
		}
		result.add(entry)
	case fileZillaFTPOverHTTP:
		// A site that reaches its server through an HTTP proxy needs the proxy
		// FileZilla configured outside this file, so there is nothing to bring.
		result.Skipped++
	default:
		result.Skipped++
	}
}

// fileZillaFTPMode reads the encryption a site asks for. Fixed <Protocol>
// numbers (3 implicit FTPS, 4 explicit FTPS, 6 plain FTP despite a TLS offer)
// settle the mode first; older or edited exports spell it in <Encryption>.
func fileZillaFTPMode(protocol int, encryption string) (mode ftpclient.TLSMode, specified bool) {
	switch protocol {
	case fileZillaImplicitFTPS:
		return ftpclient.TLSImplicit, true
	case fileZillaFTPES:
		return ftpclient.TLSRequired, true
	case fileZillaInsecureFTP:
		return ftpclient.TLSOff, true
	}
	enc := strings.ToLower(strings.TrimSpace(encryption))
	switch {
	case strings.Contains(enc, "implicit"):
		return ftpclient.TLSImplicit, true
	case strings.Contains(enc, "plain"):
		return ftpclient.TLSOff, true
	case strings.Contains(enc, "require"), strings.Contains(enc, "explicit"):
		return ftpclient.TLSRequired, true
	}
	return ftpclient.TLSRequired, false
}

// NeedsFTPMode reports whether an accepted site still needs a default.
func (result Result) NeedsFTPMode() bool {
	for i := range result.Entries {
		if result.Entries[i].needsFTPMode {
			return true
		}
	}
	return false
}

// SetDefaultFTPMode fills only missing choices in the already parsed export.
func (result *Result) SetDefaultFTPMode(mode ftpclient.TLSMode) {
	for i := range result.Entries {
		entry := &result.Entries[i]
		if entry.needsFTPMode {
			entry.FTPMode = mode
			entry.needsFTPMode = false
		}
	}
}
