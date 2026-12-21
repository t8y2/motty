package sessionimport

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"
)

// mRemoteNG keeps its connection tree in confCons.xml: a Connections root
// whose Node children are either Connection sessions or Container folders
// (nested Node elements). Each Node carries its connection fields as
// attributes, with inherited values already resolved by mRemoteNG when the
// file is written, so the attributes read here are the session's own.
//
// The XML layout changed between mRemoteNG versions (ConfVersion 0.7 added the
// Protocol attribute; 2.6 added the encryption headers). Connection fields on
// Node stayed attributes. Saved passwords are encrypted with a key protected
// by mRemoteNG's master password and are not read. A file saved with full file
// encryption hides even the node tree and cannot be read without that password.
const (
	mremotengSSHPort    = 22
	mremotengRDPPort    = 3389
	mremotengVNCPort    = 5900
	mremotengTelnetPort = 23
)

type mremotengNode struct {
	name        string
	description string
	hostname    string
	port        string
	protocol    string
	username    string
	domain      string
	password    string
	sshOptions  string
	container   bool
}

func mremotengNodeFromAttrs(attrs []xml.Attr) mremotengNode {
	var node mremotengNode
	for _, attr := range attrs {
		switch attr.Name.Local {
		case "Name":
			node.name = attr.Value
		case "Descr":
			node.description = attr.Value
		case "Hostname":
			node.hostname = attr.Value
		case "Port":
			node.port = attr.Value
		case "Protocol":
			node.protocol = attr.Value
		case "Username":
			node.username = attr.Value
		case "Domain":
			node.domain = attr.Value
		case "Password":
			node.password = attr.Value
		case "SSHOptions":
			node.sshOptions = attr.Value
		case "Type":
			node.container = strings.EqualFold(strings.TrimSpace(attr.Value), "Container")
		}
	}
	return node
}

// ParseMRemoteNG reads an mRemoteNG confCons.xml file. SSH (SSH1 and SSH2),
// RDP, VNC and Telnet sessions come out with their folders, descriptions,
// addresses, ports, logins and SSH key file from SSHOptions; other protocols
// are counted as skipped. Saved passwords stay encrypted and are not read.
func ParseMRemoteNG(path string) (Result, error) {
	text, err := readFile(path)
	if err != nil {
		return Result{}, err
	}
	return parseMRemoteNG(text, filepath.Base(path))
}

func parseMRemoteNG(text, source string) (Result, error) {
	decoder := xml.NewDecoder(strings.NewReader(text))
	// readFile has already turned UTF-16 and BOM-prefixed input into UTF-8.
	decoder.CharsetReader = func(_ string, input io.Reader) (io.Reader, error) {
		return input, nil
	}
	var (
		result     Result
		rootSeen   bool
		nodeCount  int
		containers []bool
		folders    []string
		shortened  bool
		unreadable int
		stopped    bool
	)
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Result{}, fmt.Errorf("not an mRemoteNG connections file: %v", err)
		}
		switch element := token.(type) {
		case xml.StartElement:
			if !rootSeen {
				if element.Name.Local != "Connections" {
					return Result{}, errors.New("not an mRemoteNG connections file: it has no Connections root")
				}
				rootSeen = true
				for _, attr := range element.Attr {
					if attr.Name.Local == "FullFileEncryption" && strings.EqualFold(strings.TrimSpace(attr.Value), "True") {
						return Result{}, errors.New("the mRemoteNG connections file is encrypted as a whole and cannot be read")
					}
				}
				continue
			}
			if element.Name.Local != "Node" {
				continue
			}
			nodeCount++
			node := mremotengNodeFromAttrs(element.Attr)
			if node.container {
				containers = append(containers, true)
				folders = append(folders, node.name)
				continue
			}
			containers = append(containers, false)
			if stopped {
				continue
			}
			if len(result.Entries) >= MaxEntries {
				result.warn("%s: more than %d sessions; the rest were not read", source, MaxEntries)
				stopped = true
				continue
			}
			kind, defaultPort, ok := mremotengProtocol(node.protocol)
			if !ok {
				result.Skipped++
				continue
			}
			group, cut := mremotengGroup(folders)
			shortened = shortened || cut
			port := mremotengPort(node.port, defaultPort)
			user := node.username
			if kind == RDP {
				user = rdpLoginUser(node.username, node.domain)
			}
			entry := Entry{
				Name: node.name, Group: group, Protocol: kind, Host: node.hostname, Port: port,
				User: user, Notes: node.description, Source: source,
			}
			if kind == SSH {
				if key := mremotengIdentityFile(node.sshOptions); key != "" {
					entry.SSHSettings = &SSHSettings{IdentityFiles: []string{key}}
				}
			}
			before := len(result.Entries)
			result.add(entry)
			if len(result.Entries) > before && strings.TrimSpace(node.password) != "" {
				unreadable++
			}
		case xml.EndElement:
			if element.Name.Local != "Node" || len(containers) == 0 {
				continue
			}
			container := containers[len(containers)-1]
			containers = containers[:len(containers)-1]
			if container && len(folders) > 0 {
				folders = folders[:len(folders)-1]
			}
		}
	}
	if !rootSeen || nodeCount == 0 {
		return Result{}, errors.New("not an mRemoteNG connections file: it has no nodes")
	}
	if shortened {
		result.warn("%s: folders nested more than %d levels deep were shortened", source, maxGroupDepth)
	}
	if unreadable > 0 {
		result.warn("%s: %d saved passwords are protected in a form that cannot be read and were not imported", source, unreadable)
	}
	return result, nil
}

// mremotengProtocol maps a Node's Protocol attribute to the protocol Motty
// imports and the port mRemoteNG uses when the node names none. mRemoteNG
// treats a missing Protocol as RDP, the zero value of its protocol enum.
func mremotengProtocol(value string) (Protocol, int, bool) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "ssh1", "ssh2":
		return SSH, mremotengSSHPort, true
	case "rdp", "":
		return RDP, mremotengRDPPort, true
	case "vnc":
		return VNC, mremotengVNCPort, true
	case "telnet":
		return Telnet, mremotengTelnetPort, true
	}
	return SSH, 0, false
}

func mremotengPort(value string, fallback int) int {
	port, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || port <= 0 {
		return fallback
	}
	return port
}

// mremotengGroup joins the open Container names into a group path, dropping
// empty names and keeping the innermost folders when the path is too deep.
func mremotengGroup(folders []string) (string, bool) {
	cleaned := make([]string, 0, len(folders))
	for _, folder := range folders {
		if folder = clean(folder, maxNameLength); folder != "" {
			cleaned = append(cleaned, folder)
		}
	}
	cut := len(cleaned) > maxGroupDepth
	if cut {
		cleaned = cleaned[len(cleaned)-maxGroupDepth:]
	}
	return strings.Join(cleaned, "/"), cut
}

// mremotengIdentityFile returns the private key path from mRemoteNG's
// SSHOptions, which holds PuTTY command-line options such as
// `-i "C:\Keys\id.ppk"`. Quotes group a path that contains spaces.
func mremotengIdentityFile(options string) string {
	fields := mremotengOptions(options)
	for index := 0; index+1 < len(fields); index++ {
		if fields[index] == "-i" {
			if key := strings.TrimSpace(fields[index+1]); key != "" {
				return key
			}
		}
	}
	return ""
}

func mremotengOptions(options string) []string {
	var fields []string
	var field strings.Builder
	quoted := false
	for _, char := range options {
		switch {
		case char == '"':
			quoted = !quoted
		case unicode.IsSpace(char) && !quoted:
			if field.Len() > 0 {
				fields = append(fields, field.String())
				field.Reset()
			}
		default:
			field.WriteRune(char)
		}
	}
	if field.Len() > 0 {
		fields = append(fields, field.String())
	}
	return fields
}
