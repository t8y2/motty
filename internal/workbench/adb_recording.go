package workbench

import "bytes"

const adbDirectoryReportPrefix = "\x1b]777;motty-cwd;"

// Hold back incomplete directory reports through their token field.
func redactADBRecording(data, tail []byte, token string) (safe, pending []byte) {
	if token == "" {
		return data, nil
	}
	if len(tail) != 0 {
		data = append(tail, data...)
	}
	secret := []byte(adbDirectoryReportPrefix + token)
	safe = data
	if bytes.Contains(data, secret) {
		safe = bytes.ReplaceAll(data, secret, []byte(adbDirectoryReportPrefix+"[redacted]"))
	}
	for n := min(len(secret)-1, len(safe)); n > 0; n-- {
		if bytes.HasSuffix(safe, secret[:n]) {
			return safe[:len(safe)-n], bytes.Clone(safe[len(safe)-n:])
		}
	}
	return safe, nil
}

func (state *State) recordShellOutput(session *Session, data []byte) {
	t := session.term
	if session.host.Protocol == protocolADB && t.recording.active {
		data, t.adbRecordingTail = redactADBRecording(data, t.adbRecordingTail, t.folderToken)
	} else {
		t.adbRecordingTail = nil
	}
	t.recording.append(state.now(), terminalRecordingOutput, data)
}
