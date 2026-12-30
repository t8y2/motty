package tools

import "encoding/json"

// IsRawTerminalTool reports whether a tool exposes a byte stream whose
// resulting command cannot be checked as a complete submission.
func IsRawTerminalTool(name string) bool {
	return name == NameTerminalSend || name == NameTerminalShellOpen || name == NameTerminalShellSend
}

var sudoSpec = Spec{
	Name: NameTerminalSudoExec, Kind: Exec,
	Description: "Run one command as root using sudo on an authorized SSH host from list_hosts. Omit the sudo prefix. Motty can answer the prompt with the saved login password when enabled. Never supply credentials. Returns the exit status and bounded output.",
	Schema:      hostSchema(Spec{Name: NameTerminalExec}, false).Schema,
}

var shellSpecs = []Spec{
	{Name: NameTerminalShellOpen, Kind: Exec,
		Description: "Open a private SSH login shell with a PTY on a host from list_hosts. Keeps cwd and environment until exit, terminal_stop or disconnection. Pass the returned job_id to terminal_shell_send and terminal_poll.",
		Schema:      json.RawMessage(`{"type":"object","properties":{` + hostSessionProperty + `},"additionalProperties":false}`)},
	{Name: NameTerminalShellSend, Kind: Exec,
		Description: "Send input to your persistent shell. Set enter=true to submit a line. Send Ctrl-C as \\u0003. Never send credentials. Use terminal_poll with the last next_offset to read the response.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"job_id":{"type":"string","minLength":1,"maxLength":128},"data":{"type":"string","maxLength":8192},"enter":{"type":"boolean","default":false}},"required":["job_id"],"additionalProperties":false}`)},
}

// AppendHostTerminals adds private SSH tools to a full-access catalog.
func AppendHostTerminals(catalog []Spec, sudo, shell bool) []Spec {
	if sudo {
		catalog = append(catalog, sudoSpec)
	}
	if shell {
		for i, spec := range catalog {
			if spec.Name == NameTerminalPoll || spec.Name == NameTerminalStop {
				catalog[i].Description += " Also accepts a terminal_shell_open job_id."
			}
		}
		catalog = append(catalog, shellSpecs...)
	}
	return catalog
}

func DecodeShellOpen(raw []byte) (string, error) {
	var args struct {
		Session *string `json:"session"`
	}
	if err := decode(raw, &args); err != nil {
		return "", err
	}
	return session(args.Session)
}

func DecodeShellSend(raw []byte) (string, []byte, error) {
	var args struct {
		JobID string  `json:"job_id"`
		Data  *string `json:"data"`
		Enter *bool   `json:"enter"`
	}
	if err := decode(raw, &args); err != nil {
		return "", nil, err
	}
	if err := jobID(args.JobID); err != nil {
		return "", nil, err
	}
	data, enter, err := terminalInput(args.Data, args.Enter)
	if err != nil {
		return "", nil, err
	}
	return args.JobID, (TerminalSendArgs{Data: data, Enter: enter}).SendBytes(), nil
}
