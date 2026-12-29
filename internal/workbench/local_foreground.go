package workbench

import (
	"strings"
	"time"
)

// foregroundProbeGap is the least time between two reads of a tab's foreground
// process. Reading costs a system call, and on Windows a walk of the process
// table, so it follows output rather than every wake. Output inside the gap is
// not lost: one more read is scheduled for when the gap ends, which is also
// what notices a program that exits while its last output is still arriving.
const foregroundProbeGap = 300 * time.Millisecond

// localForeground holds transient display information for a local shell.
// Neither the arguments nor the temporary label belong in a saved workspace.
type localForeground struct {
	agent    codingAgent
	sshHost  string
	probed   bool
	probedAt time.Duration
	// due is set while a read is owed once dueAt has passed.
	due   bool
	dueAt time.Duration
}

// syncLocalForeground updates a local tab's label and badge from one process
// lookup. Output is whether the shell sent anything since the last wake.
func (state *State) syncLocalForeground(session *Session, output, finished bool) {
	watch := &session.foreground
	if finished {
		*watch = localForeground{}
		return
	}
	if !session.isLocal() || session.term == nil || session.term.shell == nil {
		return
	}
	now := state.now()
	if !output && !(watch.due && now >= watch.dueAt) {
		return
	}
	if watch.probed && now-watch.probedAt < foregroundProbeGap {
		if !watch.due {
			watch.due, watch.dueAt = true, watch.probedAt+foregroundProbeGap
			time.AfterFunc(watch.dueAt-now, state.notifyFor(session))
		}
		return
	}
	reader, ok := session.term.shell.(interface{ ForegroundArgs() ([]string, bool) })
	if !ok {
		return
	}
	watch.probed, watch.probedAt, watch.due = true, now, false
	if args, ok := reader.ForegroundArgs(); ok {
		watch.agent = agentFromArgs(args)
		watch.sshHost = foregroundSSHHost(args)
	}
	if output {
		// The first output of a command (its echo) can arrive before the shell
		// has started the program, and a program that prints nothing sends no
		// more. One more look after the gap catches both.
		watch.due, watch.dueAt = true, now+foregroundProbeGap
		time.AfterFunc(foregroundProbeGap, state.notifyFor(session))
	}
}

// foregroundSSHHost keeps the destination as typed, before ssh resolves
// HostName. Only the executable and its arguments count; terminal output and
// remote commands cannot name the tab.
func foregroundSSHHost(args []string) string {
	if len(args) < 2 {
		return ""
	}
	program := args[0][strings.LastIndexAny(args[0], `/\`)+1:]
	if !strings.EqualFold(program, "ssh") && !strings.EqualFold(program, "ssh.exe") {
		return ""
	}
	index, known := sshDestinationIndex(args[1:])
	if index < 0 || !known {
		return ""
	}
	dest := args[index+1]
	uri := hasScheme(dest, "ssh://")
	if uri {
		dest = strings.TrimSuffix(dest[len("ssh://"):], "/")
	}
	parsed, _, err := parseTargetFields([]string{dest}, uri, defaultPort)
	if err != nil {
		return ""
	}
	// A substring could otherwise keep the whole userinfo alive.
	if len(parsed.host) == len(args[index+1]) {
		return parsed.host
	}
	return strings.Clone(parsed.host)
}
