package sessionimport

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/crypto/pbkdf2"

	"motty/internal/serial"
)

// UniTerm writes its exported sessions as one .utm JSON document. Group and
// connection records are plaintext; the login password, private key content
// and TOTP secret fields are encrypted with a key derived from the export
// password (PBKDF2-HMAC-SHA256, then AES-256-GCM per field, "enc:v1:<nonce>:<sealed>").
// The connection list and saved login passwords can be read once the export
// password is entered; private key contents and TOTP secrets are never kept.
const (
	unitermFormat          = "uniterm"
	unitermSecretPrefix    = "enc:v1:"
	unitermKDFAlgo         = "pbkdf2-sha256"
	unitermKeySize         = 32
	unitermMaxKDFIteration = 10_000_000
	unitermDefaultPort     = 22
	unitermDefaultSerial   = 115200
)

// ErrUnitermUnlock is returned when the export password cannot decrypt the
// export's protected fields. It never contains decrypted data.
var ErrUnitermUnlock = errors.New("could not unlock the UniTerm export")

type unitermKDF struct {
	Algo       string `json:"algo"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
}

type unitermGroup struct {
	ID       string  `json:"id"`
	Name     string  `json:"name"`
	ParentID *string `json:"parentId"`
}

type unitermConnection struct {
	ID       string     `json:"id"`
	Name     string     `json:"name"`
	Remark   string     `json:"remark"`
	Type     string     `json:"type"`
	Host     string     `json:"host"`
	Port     lenientInt `json:"port"`
	User     string     `json:"user"`
	AuthType string     `json:"authType"`

	Password   string `json:"password"`
	KeyPath    string `json:"keyPath"`
	KeyContent string `json:"keyContent"`
	TOTPSecret string `json:"totpSecret"`

	GroupID *string `json:"groupId"`

	RdpDomain string `json:"rdpDomain"`

	SerialPort     string       `json:"serialPort"`
	SerialBaudRate lenientInt   `json:"serialBaudRate"`
	SerialDataBits lenientInt   `json:"serialDataBits"`
	SerialStopBits lenientFloat `json:"serialStopBits"`
	SerialParity   string       `json:"serialParity"`

	PostLoginScript      string            `json:"postLoginScript"`
	PostLoginExpectSteps []json.RawMessage `json:"postLoginExpectSteps"`

	TunnelSSHConnID string `json:"tunnelSSHConnId"`
	ProxyID         string `json:"proxyId"`
}

type lenientFloat float64

func (value *lenientFloat) UnmarshalJSON(data []byte) error {
	text := strings.Trim(strings.TrimSpace(string(data)), `"`)
	number, err := strconv.ParseFloat(text, 64)
	if err != nil {
		*value = 0
		return nil
	}
	*value = lenientFloat(number)
	return nil
}

// UnitermExport is one opened .utm file. The same source is used whether the
// export password has been entered.
type UnitermExport struct {
	name          string
	encrypted     bool
	kdf           *unitermKDF
	groups        []unitermGroup
	connections   []unitermConnection
	quickCommands int
}

type unitermSecrets struct {
	password string
}

// OpenUnitermExport reads a .utm file without decrypting its protected fields.
func OpenUnitermExport(path string) (*UnitermExport, error) {
	data, err := readFileBytes(path)
	if err != nil {
		return nil, err
	}
	data = bytes.TrimPrefix(data, []byte(bom))
	var file struct {
		Format        string              `json:"format"`
		Encrypted     bool                `json:"encrypted"`
		KDF           *unitermKDF         `json:"kdf"`
		Groups        []unitermGroup      `json:"groups"`
		Connections   []unitermConnection `json:"connections"`
		QuickCommands json.RawMessage     `json:"quickCommands"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("not a UniTerm export: %s", unitermJSONProblem(err))
	}
	if file.Format != unitermFormat {
		return nil, errors.New("not a UniTerm export: it does not name the uniterm format")
	}
	quickCommands := 0
	if len(bytes.TrimSpace(file.QuickCommands)) > 0 && string(bytes.TrimSpace(file.QuickCommands)) != "null" {
		var block struct {
			Commands []json.RawMessage `json:"commands"`
		}
		if json.Unmarshal(file.QuickCommands, &block) == nil {
			quickCommands = len(block.Commands)
		}
	}
	return &UnitermExport{
		name: filepath.Base(path), encrypted: file.Encrypted, kdf: file.KDF,
		groups: file.Groups, connections: file.Connections, quickCommands: quickCommands,
	}, nil
}

// RequiresUnlock reports whether the export's protected fields need its export
// password. The connection list itself is readable either way.
func (export *UnitermExport) RequiresUnlock() bool {
	return export.encrypted
}

// ReadConnections imports the connections without decrypting protected fields.
// An encrypted export comes out with its hosts but without saved passwords.
func (export *UnitermExport) ReadConnections() (Result, error) {
	if !export.encrypted {
		return export.build(export.plainSecrets()), nil
	}
	return export.build(nil), nil
}

// Unlock decrypts the protected fields with the export password and returns
// the connections with their saved login passwords. The password, derived key
// and decrypted secrets are not kept on the source.
func (export *UnitermExport) Unlock(password []byte) (Result, error) {
	if !export.encrypted {
		return export.ReadConnections()
	}
	if len(password) == 0 {
		return Result{}, ErrUnitermUnlock
	}
	if export.kdf == nil || export.kdf.Algo != unitermKDFAlgo ||
		export.kdf.Iterations <= 0 || export.kdf.Iterations > unitermMaxKDFIteration {
		return Result{}, errors.New("unsupported UniTerm export encryption parameters")
	}
	salt, err := base64.StdEncoding.DecodeString(export.kdf.Salt)
	if err != nil || len(salt) == 0 || len(salt) > 1024 {
		return Result{}, errors.New("invalid UniTerm export encryption parameters")
	}
	key := pbkdf2.Key(password, salt, export.kdf.Iterations, unitermKeySize, sha256.New)
	defer clear(key)
	secrets, err := export.decrypt(key)
	if err != nil {
		return Result{}, ErrUnitermUnlock
	}
	return export.build(secrets), nil
}

func (export *UnitermExport) decrypt(key []byte) ([]unitermSecrets, error) {
	secrets := make([]unitermSecrets, len(export.connections))
	for index, connection := range export.connections {
		password, err := unitermDecryptField(connection.Password, key)
		if err != nil {
			return nil, ErrUnitermUnlock
		}
		secrets[index] = unitermSecrets{password: password}
		// Key content and TOTP secrets are not imported, but decrypting them
		// verifies the export password the way UniTerm's own import does.
		for _, secret := range []string{connection.KeyContent, connection.TOTPSecret} {
			if _, err := unitermDecryptField(secret, key); err != nil {
				clearUnitermSecrets(secrets)
				return nil, ErrUnitermUnlock
			}
		}
	}
	return secrets, nil
}

func clearUnitermSecrets(secrets []unitermSecrets) {
	for index := range secrets {
		secrets[index].password = ""
	}
}

func (export *UnitermExport) plainSecrets() []unitermSecrets {
	secrets := make([]unitermSecrets, len(export.connections))
	for index, connection := range export.connections {
		secrets[index] = unitermSecrets{password: connection.Password}
	}
	return secrets
}

func unitermDecryptField(value string, key []byte) (string, error) {
	if value == "" || !strings.HasPrefix(value, unitermSecretPrefix) {
		return value, nil
	}
	body := strings.TrimPrefix(value, unitermSecretPrefix)
	nonceText, sealedText, ok := strings.Cut(body, ":")
	if !ok {
		return "", ErrUnitermUnlock
	}
	nonce, err := base64.StdEncoding.DecodeString(nonceText)
	if err != nil {
		return "", ErrUnitermUnlock
	}
	sealed, err := base64.StdEncoding.DecodeString(sealedText)
	if err != nil {
		return "", ErrUnitermUnlock
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return "", ErrUnitermUnlock
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", ErrUnitermUnlock
	}
	if len(nonce) != gcm.NonceSize() || len(sealed) < gcm.Overhead() {
		return "", ErrUnitermUnlock
	}
	plain, err := gcm.Open(nil, nonce, sealed, nil)
	if err != nil {
		return "", ErrUnitermUnlock
	}
	return string(plain), nil
}

// ParseUniterm reads a UniTerm .utm export without its export password. Hosts
// and folders come out; saved login passwords need the export password and are
// read through OpenUnitermExport and Unlock.
func ParseUniterm(path string) (Result, error) {
	export, err := OpenUnitermExport(path)
	if err != nil {
		return Result{}, err
	}
	return export.ReadConnections()
}

func (export *UnitermExport) build(secrets []unitermSecrets) Result {
	var result Result
	source := export.name
	groups := make(map[string]unitermGroup, len(export.groups))
	for _, group := range export.groups {
		if _, seen := groups[group.ID]; !seen && group.ID != "" {
			groups[group.ID] = group
		}
	}
	byID := make(map[string]unitermConnection, len(export.connections))
	for _, connection := range export.connections {
		if _, seen := byID[connection.ID]; !seen && connection.ID != "" {
			byID[connection.ID] = connection
		}
	}
	var (
		shortened     bool
		proxySkipped  int
		routeSkipped  int
		serialSkipped int
		expectSkipped int
	)
	for index, connection := range export.connections {
		if len(result.Entries) >= MaxEntries {
			result.warn("%s: more than %d sessions; the rest were not read", source, MaxEntries)
			break
		}
		kind, ok := unitermProtocol(connection.Type)
		if !ok {
			result.Skipped++
			continue
		}
		if strings.TrimSpace(connection.ProxyID) != "" {
			result.Skipped++
			proxySkipped++
			continue
		}
		var jump *SSHJump
		if strings.TrimSpace(connection.TunnelSSHConnID) != "" {
			if kind != SSH {
				result.Skipped++
				routeSkipped++
				continue
			}
			if resolved, ok := unitermJump(connection, byID); ok {
				jump = resolved
			} else {
				result.Skipped++
				routeSkipped++
				continue
			}
		}
		group := ""
		if connection.GroupID != nil {
			var cut bool
			group, cut = unitermGroupPath(groups, *connection.GroupID)
			shortened = shortened || cut
		}
		entry := Entry{
			Name: connection.Name, Group: group, Protocol: kind,
			Host: connection.Host, Port: int(connection.Port), User: connection.User,
			Notes: connection.Remark, Source: source,
		}
		switch kind {
		case Serial:
			line, ok := unitermSerialLine(connection)
			if !ok {
				result.Skipped++
				serialSkipped++
				continue
			}
			entry.Host = strings.TrimSpace(connection.SerialPort)
			entry.User, entry.Port, entry.Line = "", 0, line
		case Telnet:
			entry.User = ""
			if entry.Port == 0 {
				entry.Port = 23
			}
		case VNC:
			if entry.Port == 0 {
				entry.Port = 5900
			}
		case RDP:
			entry.User = rdpLoginUser(connection.User, connection.RdpDomain)
			if entry.Port == 0 {
				entry.Port = 3389
			}
		default:
			if entry.Port == 0 {
				entry.Port = unitermDefaultPort
			}
		}
		authType := strings.ToLower(strings.TrimSpace(connection.AuthType))
		if kind == SSH {
			switch authType {
			case "", "password":
				entry.SSHSettings = &SSHSettings{Auth: "password"}
			case "key":
				result.Keys++
				entry.SSHSettings = &SSHSettings{Auth: "publicKey"}
				if keyPath := unitermKeyPath(connection.KeyPath); keyPath != "" {
					entry.SSHSettings.IdentityFiles = []string{keyPath}
				}
			case "keytext":
				result.Keys++
				entry.SSHSettings = &SSHSettings{Auth: "publicKey"}
			case "identity":
				result.Keys++
				entry.SSHSettings = &SSHSettings{Auth: "publicKey"}
			case "agent":
				entry.SSHSettings = &SSHSettings{Auth: "agent"}
			case "kerberos":
				entry.SSHSettings = &SSHSettings{Auth: "kerberos"}
			}
			if jump != nil {
				if entry.SSHSettings == nil {
					entry.SSHSettings = &SSHSettings{}
				}
				entry.SSHSettings.Jump = jump
			}
			if strings.TrimSpace(connection.PostLoginScript) != "" {
				entry.Command = connection.PostLoginScript
			}
		}
		if len(connection.PostLoginExpectSteps) > 0 {
			expectSkipped++
		}
		if index < len(secrets) && secrets[index].password != "" &&
			(kind == SSH || kind == RDP) && (authType == "" || authType == "password") {
			entry.Password = secrets[index].password
		}
		before := len(result.Entries)
		result.add(entry)
		if len(result.Entries) > before && !export.encrypted &&
			(connection.Password != "" || connection.KeyContent != "" || connection.TOTPSecret != "") {
			result.PlainSecrets++
		}
	}
	if shortened {
		result.warn("%s: folders nested more than %d levels deep were shortened", source, maxGroupDepth)
	}
	if proxySkipped > 0 {
		result.warn("%s: %d sessions use a proxy profile that the export does not include and were skipped", source, proxySkipped)
	}
	if routeSkipped > 0 {
		result.warn("%s: %d sessions use a tunnel or jump host that could not be imported and were skipped", source, routeSkipped)
	}
	if serialSkipped > 0 {
		result.warn("%s: %d serial sessions use line settings that Motty cannot import and were skipped", source, serialSkipped)
	}
	if expectSkipped > 0 {
		result.warn("%s: %d sessions use saved login prompt replies, which were not imported", source, expectSkipped)
	}
	if export.quickCommands > 0 {
		result.warn("%s: %d quick commands in the export were not imported", source, export.quickCommands)
	}
	return result
}

func unitermProtocol(kind string) (Protocol, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "ssh", "sftp", "scp":
		return SSH, true
	case "telnet":
		return Telnet, true
	case "serial":
		return Serial, true
	case "vnc":
		return VNC, true
	case "rdp":
		return RDP, true
	}
	return SSH, false
}

func unitermGroupPath(groups map[string]unitermGroup, id string) (string, bool) {
	var ids []string
	cut := false
	for current := id; ; {
		group, known := groups[current]
		if !known || current == "" || slices.Contains(ids, current) {
			break
		}
		if len(ids) == maxGroupDepth {
			cut = true
			break
		}
		ids = append(ids, current)
		if group.ParentID == nil || *group.ParentID == "" {
			break
		}
		current = *group.ParentID
	}
	titles := make([]string, 0, len(ids))
	for _, groupID := range slices.Backward(ids) {
		if name := clean(groups[groupID].Name, maxNameLength); name != "" {
			titles = append(titles, name)
		}
	}
	return strings.Join(titles, "/"), cut
}

func unitermJump(target unitermConnection, byID map[string]unitermConnection) (*SSHJump, bool) {
	jump, ok := byID[target.TunnelSSHConnID]
	if !ok {
		return nil, false
	}
	seen := map[string]bool{target.ID: true}
	if jump.ID != "" {
		if seen[jump.ID] {
			return nil, false
		}
		seen[jump.ID] = true
	}
	if strings.ToLower(strings.TrimSpace(jump.Type)) != "ssh" ||
		strings.TrimSpace(jump.ProxyID) != "" || strings.TrimSpace(jump.TunnelSSHConnID) != "" {
		return nil, false
	}
	host := strings.TrimSpace(jump.Host)
	if host == "" || strings.ContainsAny(host, " \t/\\") {
		return nil, false
	}
	port := uint16(jump.Port)
	if port == 0 {
		port = unitermDefaultPort
	}
	if int(jump.Port) < 0 || int(jump.Port) > 65535 {
		return nil, false
	}
	resolved := &SSHJump{Host: host, User: strings.TrimSpace(jump.User), Port: port}
	if strings.EqualFold(strings.TrimSpace(jump.AuthType), "key") {
		resolved.KeyPath = unitermKeyPath(jump.KeyPath)
	}
	return resolved, true
}

func unitermKeyPath(raw string) string {
	path := strings.TrimSpace(raw)
	if path == "" || !validText(path) {
		return ""
	}
	return path
}

func unitermSerialLine(connection unitermConnection) (string, bool) {
	baud := int(connection.SerialBaudRate)
	if baud == 0 {
		baud = unitermDefaultSerial
	}
	bits := int(connection.SerialDataBits)
	if bits == 0 {
		bits = 8
	}
	if baud < 50 || baud > serial.MaxBaud || bits < 5 || bits > 8 {
		return "", false
	}
	parity := byte('N')
	switch strings.ToLower(strings.TrimSpace(connection.SerialParity)) {
	case "", "none":
	case "odd":
		parity = 'O'
	case "even":
		parity = 'E'
	case "mark":
		parity = 'M'
	case "space":
		parity = 'S'
	default:
		return "", false
	}
	stop := 1
	if connection.SerialStopBits != 0 {
		value := float64(connection.SerialStopBits)
		if value == 2 {
			stop = 2
		} else if value != 1 {
			return "", false
		}
	}
	return fmt.Sprintf("%d %d%c%d", baud, bits, parity, stop), true
}

func unitermJSONProblem(err error) string {
	var wrong *json.UnmarshalTypeError
	if errors.As(err, &wrong) {
		if wrong.Field == "" {
			return "it is a JSON " + wrong.Value + ", not an object"
		}
		return fmt.Sprintf("%q holds a JSON %s where a %s was expected", wrong.Field, wrong.Value, wrong.Type.Kind())
	}
	return "it is not valid JSON"
}
