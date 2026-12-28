package sessionimport

import (
	"errors"
	"strconv"
	"strings"

	"motty/internal/ftpclient"
)

// ParseXftp reads .xfp profiles, an exported .xts archive or a Sessions tree.
// Only connection details are imported, never saved credentials.
func ParseXftp(path string) (Result, error) {
	profile := netSarangProfile{"Xftp", ".xfp", parseXftpSession}
	return profile.read(path, false)
}

func parseXftpSession(result *Result, text, name, group, source string) error {
	file := parseINI(text)
	connection, ok := file.section("Connection")
	if !ok || connection.values["host"] == "" {
		return errors.New("not an Xftp session: missing connection host")
	}
	fields := connection.values
	entry := Entry{
		Name: name, Group: group, Source: source, Host: fields["host"],
		User: fields["username"], Notes: xshellText(fields["description"]),
	}
	if raw := fields["port"]; raw != "" {
		port, err := strconv.ParseUint(raw, 10, 16)
		if err != nil || port == 0 {
			return errors.New("invalid Xftp port")
		}
		entry.Port = int(port)
	}
	// Xftp profiles use numeric protocol IDs as well as protocol names.
	// Never infer plain FTP from a port or an unrecognized protocol.
	switch strings.ToUpper(fields["protocol"]) {
	case "1", "SFTP":
		entry.Protocol = SSH
		auth, _ := file.section("Connection:Authentication")
		if entry.User == "" {
			entry.User = auth.values["username"]
		}
		if fields["userkey"] != "" || auth.values["userkey"] != "" {
			result.Keys++
		}
	case "0", "FTP":
		entry.Protocol, entry.FTPMode = FTP, ftpclient.TLSOff
		if strings.EqualFold(fields["anonymous"], "true") || fields["anonymous"] == "1" {
			entry.User = "anonymous"
		}
	default:
		result.Skipped++
		return nil
	}
	result.add(entry)
	return nil
}
