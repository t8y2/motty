package tools

import "encoding/json"

var sudoSpec = Spec{
	Name: NameTerminalSudoExec, Kind: Exec,
	Description: "Run one command as root using sudo on a selected host. Omit the sudo prefix. Only servers explicitly configured for password reuse can answer a sudo prompt. Never supply credentials. Returns the exit status and bounded output.",
	Schema:      hostSchema(Spec{Name: NameTerminalExec}, false).Schema,
}

var shellSpecs = []Spec{
	{Name: NameTerminalShellOpen, Kind: Exec,
		Description: "Open a private SSH login shell with a PTY. Keeps cwd and environment until exit, terminal_stop or disconnection. Pass the returned job_id to terminal_shell_send and terminal_poll.",
		Schema:      json.RawMessage(`{"type":"object","properties":{` + hostSessionProperty + `},"additionalProperties":false}`)},
	{Name: NameTerminalShellSend, Kind: Exec,
		Description: "Send input to your persistent shell. Set enter=true to submit a line. Send Ctrl-C as \\u0003. Never send credentials. Use terminal_poll with the last next_offset to read the response.",
		Schema:      json.RawMessage(`{"type":"object","properties":{"job_id":{"type":"string","minLength":1,"maxLength":128},"data":{"type":"string","maxLength":8192},"enter":{"type":"boolean","default":false}},"required":["job_id"],"additionalProperties":false}`)},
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
