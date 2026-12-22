package remotetools

import (
	"context"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// criEngineMarkerPrefix carries the crictl program between the Unix engine
// chain and this adapter, which speaks CRI JSON instead of Docker templates.
// The probe answers with the program and the CRI runtime kind; a command run
// before ResolveEngine carries only the program.
const criEngineMarkerPrefix = "motty-cri-engine "

func criEngineMarker(output []byte) (program, kind string, ok bool) {
	line, _, _ := strings.Cut(string(output), "\n")
	rest, ok := strings.CutPrefix(strings.TrimSpace(line), criEngineMarkerPrefix)
	if !ok {
		return "", "", false
	}
	fields := strings.Fields(rest)
	switch len(fields) {
	case 0:
		return "", "", false
	case 1:
		return fields[0], "", true
	default:
		return fields[0], fields[1], true
	}
}

// k8sEngineMarkerPrefix marks a nerdctl chosen on a Kubernetes node during the
// probe, so the resolved runner targets the k8s.io namespace.
const k8sEngineMarkerPrefix = "motty-k8s-engine "

func k8sEngineMarker(output []byte) (string, bool) {
	line, _, _ := strings.Cut(string(output), "\n")
	program, ok := strings.CutPrefix(strings.TrimSpace(line), k8sEngineMarkerPrefix)
	if !ok {
		return "", false
	}
	if strings.ContainsAny(program, " \t") {
		return "", false
	}
	return program, program != ""
}

// crioStatsSampleDelay is the interval between the two CRI stats samples used
// to compute CPU usage. Tests shorten it; crictl's own table sampler uses one
// second.
var crioStatsSampleDelay = time.Second

// runCRICommand translates one of the package's fixed Docker command lines
// into crictl commands and prints the Docker-compatible output its caller
// parses. containerd and CRI-O have no Docker CLI, and the CRI API has a
// smaller surface: operations without a CRI counterpart return
// ErrEngineUnsupported instead of pretending to succeed.
func runCRICommand(ctx context.Context, raw Runner, system, program, args string, limit int) ([]byte, error) {
	if system == "windows" {
		return []byte("CRI is only available on Linux"), ErrEngineUnsupported
	}
	args = strings.TrimSpace(args)
	if strings.HasSuffix(args, "2>&1") {
		args = strings.TrimSpace(strings.TrimSuffix(args, "2>&1"))
	}
	tokens := splitDockerArgs(args)
	if len(tokens) == 0 {
		return nil, ErrMalformed
	}
	client := &crioClient{ctx: ctx, raw: raw, program: program, limit: limit}
	return client.dispatch(tokens)
}

type crioClient struct {
	ctx     context.Context
	raw     Runner
	program string
	limit   int
}

func (c *crioClient) runScript(script string, limit int) ([]byte, error) {
	if limit <= 0 {
		limit = c.limit
	}
	return c.raw.RunCommand(c.ctx, posixShellCommand(script), limit)
}

func (c *crioClient) crictl(args string, limit int) ([]byte, error) {
	return c.runScript(c.program+" "+args+" 2>&1", limit)
}

func (c *crioClient) dispatch(tokens []string) ([]byte, error) {
	switch tokens[0] {
	case "ps":
		return c.dockerPS(tokens[1:])
	case "inspect":
		return c.dockerInspect(tokens[1:])
	case "start", "stop":
		if len(tokens) != 2 {
			return nil, ErrMalformed
		}
		return c.crictl(tokens[0]+" "+tokens[1], c.limit)
	case "restart":
		if len(tokens) != 2 {
			return nil, ErrMalformed
		}
		// crictl has no restart verb; stopping a stopped container is harmless
		// to ignore, and its start is the operation whose error matters.
		script := c.program + " stop " + tokens[1] + " >/dev/null 2>&1; " +
			c.program + " start " + tokens[1] + " 2>&1"
		return c.runScript(script, c.limit)
	case "rm":
		id := tokens[len(tokens)-1]
		force := false
		for _, arg := range tokens[1 : len(tokens)-1] {
			if arg == "-f" || arg == "--force" {
				force = true
			}
		}
		if force {
			return c.crictl("rm --force "+id, c.limit)
		}
		return c.crictl("rm "+id, c.limit)
	case "exec":
		return c.dockerExec(tokens[1:])
	case "top":
		return c.dockerTop(tokens[1:])
	case "stats":
		return c.dockerStats(tokens[1:])
	case "images":
		return c.dockerImages(tokens[1:])
	case "rmi":
		if len(tokens) != 2 {
			return nil, ErrMalformed
		}
		return c.crictl("rmi "+tokens[1], c.limit)
	case "pull", "logs", "version":
		return c.crictl(strings.Join(tokens, " "), c.limit)
	case "pause", "unpause", "rename":
		return crioUnsupported("CRI cannot " + tokens[0] + " a container")
	case "network", "volume", "compose", "system", "builder", "container", "tag", "history", "save":
		return crioUnsupported("CRI does not support " + tokens[0])
	default:
		return crioUnsupported("CRI does not support " + tokens[0])
	}
}

func crioUnsupported(message string) ([]byte, error) {
	return []byte(message), fmt.Errorf("%w: %s", ErrEngineUnsupported, message)
}

// splitDockerArgs tokenizes the fixed command lines this package sends to the
// container CLI, applying POSIX single/double quote and backslash rules.
func splitDockerArgs(text string) []string {
	var args []string
	var current strings.Builder
	inToken, inSingle, inDouble := false, false, false
	for i := 0; i < len(text); i++ {
		ch := text[i]
		switch {
		case inSingle:
			if ch == '\'' {
				inSingle = false
			} else {
				current.WriteByte(ch)
			}
		case inDouble:
			if ch == '"' {
				inDouble = false
			} else if ch == '\\' && i+1 < len(text) {
				next := text[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					current.WriteByte(next)
					i++
				} else {
					current.WriteByte(ch)
				}
			} else {
				current.WriteByte(ch)
			}
		default:
			switch ch {
			case ' ', '\t', '\n':
				if inToken {
					args = append(args, current.String())
					current.Reset()
					inToken = false
				}
			case '\'':
				inSingle, inToken = true, true
			case '"':
				inDouble, inToken = true, true
			case '\\':
				if i+1 >= len(text) {
					return nil
				}
				i++
				current.WriteByte(text[i])
				inToken = true
			default:
				current.WriteByte(ch)
				inToken = true
			}
		}
	}
	if inSingle || inDouble {
		return nil
	}
	if inToken {
		args = append(args, current.String())
	}
	return args
}

type crioUint uint64

func (n *crioUint) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" {
		*n = 0
		return nil
	}
	text = strings.Trim(text, `"`)
	if text == "" {
		*n = 0
		return nil
	}
	value, err := strconv.ParseUint(text, 10, 64)
	if err != nil {
		// Some emitters encode zero as 0.0; accept that form too.
		asFloat, floatErr := strconv.ParseFloat(text, 64)
		if floatErr != nil || asFloat < 0 {
			return err
		}
		value = uint64(asFloat)
	}
	*n = crioUint(value)
	return nil
}

type crioValue struct {
	Value crioUint `json:"value"`
}

type crioTime struct {
	Time time.Time
}

func (t *crioTime) UnmarshalJSON(data []byte) error {
	text := strings.TrimSpace(string(data))
	if text == "" || text == "null" || text == `""` {
		t.Time = time.Time{}
		return nil
	}
	if strings.HasPrefix(text, `"`) {
		var value string
		if err := json.Unmarshal(data, &value); err != nil {
			return err
		}
		if value == "" {
			t.Time = time.Time{}
			return nil
		}
		parsed, err := time.Parse(time.RFC3339Nano, value)
		if err != nil {
			return err
		}
		t.Time = parsed
		return nil
	}
	var nanos crioUint
	if err := nanos.UnmarshalJSON(data); err != nil {
		return err
	}
	t.Time = time.Unix(0, int64(nanos))
	return nil
}

// crioJSONPayload drops log lines crictl may write to stderr before its JSON
// answer, so a warning cannot break the document. Logrus prints either
// "WARN[...]" or "time=... level=warning ..." before the JSON.
func crioJSONPayload(output []byte) []byte {
	lines := strings.Split(string(output), "\n")
	start := 0
	for start < len(lines) {
		line := strings.TrimSpace(lines[start])
		if line != "" && (strings.HasPrefix(line, "{") || strings.HasPrefix(line, "[")) {
			break
		}
		start++
	}
	if start == len(lines) {
		return nil
	}
	return []byte(strings.Join(lines[start:], "\n"))
}

func crioDecodeJSON(output []byte, target any) error {
	payload := crioJSONPayload(output)
	if err := json.Unmarshal(payload, target); err != nil {
		return ErrMalformed
	}
	return nil
}

func crioContainerState(raw json.RawMessage) string {
	text := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	switch text {
	case "CONTAINER_RUNNING", "1":
		return "running"
	case "CONTAINER_EXITED", "2":
		return "exited"
	case "CONTAINER_CREATED", "0":
		return "created"
	}
	return "unknown"
}

type crioContainerSummary struct {
	ID       string `json:"id"`
	Metadata struct {
		Name    string `json:"name"`
		Attempt uint32 `json:"attempt"`
	} `json:"metadata"`
	Image struct {
		Image string `json:"image"`
	} `json:"image"`
	ImageRef  string            `json:"imageRef"`
	ImageID   string            `json:"imageId"`
	State     json.RawMessage   `json:"state"`
	CreatedAt crioUint          `json:"createdAt"`
	Labels    map[string]string `json:"labels"`
}

type crioContainerList struct {
	Containers []crioContainerSummary `json:"containers"`
}

func (c *crioClient) crioContainers(state string) ([]crioContainerSummary, []byte, error) {
	args := "ps -a -o json"
	if state == "running" {
		args = "ps --state running -o json"
	}
	output, err := c.crictl(args, c.limit)
	if err != nil {
		return nil, output, err
	}
	var list crioContainerList
	if err := crioDecodeJSON(output, &list); err != nil {
		return nil, nil, err
	}
	return list.Containers, output, nil
}

func crioContainerName(c crioContainerSummary) string {
	if name := strings.TrimSpace(c.Metadata.Name); name != "" {
		return name
	}
	return crioShortContainerID(c.ID)
}

func crioContainerImage(c crioContainerSummary) string {
	for _, candidate := range []string{c.Image.Image, c.ImageID, c.ImageRef} {
		if candidate = strings.TrimSpace(candidate); candidate != "" {
			return candidate
		}
	}
	return "<none>"
}

func crioShortContainerID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func crioStatusText(state string, created time.Time, now time.Time) string {
	duration := time.Duration(0)
	if !created.IsZero() {
		duration = now.Sub(created)
		if duration < 0 {
			duration = 0
		}
	}
	switch state {
	case "running":
		return "Up " + crioHumanDuration(duration)
	case "exited":
		return "Exited"
	case "created":
		return "Created"
	case "paused":
		return "Paused"
	}
	return "Unknown"
}

func crioHumanDuration(duration time.Duration) string {
	seconds := int64(duration / time.Second)
	switch {
	case seconds < 1:
		return "Less than a second"
	case seconds == 1:
		return "1 second"
	case seconds < 60:
		return fmt.Sprintf("%d seconds", seconds)
	case seconds < 120:
		return "About a minute"
	case seconds < 3600:
		return fmt.Sprintf("%d minutes", seconds/60)
	case seconds < 7200:
		return "About an hour"
	case seconds < 86400:
		return fmt.Sprintf("%d hours", seconds/3600)
	case seconds < 172800:
		return "About a day"
	case seconds < 14*86400:
		return fmt.Sprintf("%d days", seconds/86400)
	case seconds < 60*86400:
		return fmt.Sprintf("%d weeks", seconds/(7*86400))
	case seconds < 365*86400:
		return fmt.Sprintf("%d months", seconds/(30*86400))
	default:
		years := seconds / (365 * 86400)
		if years == 1 {
			return "1 year"
		}
		return fmt.Sprintf("%d years", years)
	}
}

func (c *crioClient) dockerPS(args []string) ([]byte, error) {
	template := ""
	quiet := false
	running := false
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "-q" || args[i] == "--quiet":
			quiet = true
		case args[i] == "--format" && i+1 < len(args):
			i++
			template = args[i]
		case strings.HasPrefix(args[i], "--format="):
			template = strings.TrimPrefix(args[i], "--format=")
		case args[i] == "--filter" && i+1 < len(args):
			i++
			running = running || strings.Contains(args[i], "status=running")
		case strings.HasPrefix(args[i], "--filter="):
			running = running || strings.Contains(args[i], "status=running")
		}
	}
	if quiet {
		arg := "ps -a -q"
		if running {
			arg = "ps --state running -q"
		}
		return c.crictl(arg, c.limit)
	}
	state := ""
	if running {
		state = "running"
	}
	containers, output, err := c.crioContainers(state)
	if err != nil {
		return output, err
	}
	now := time.Now()
	var out strings.Builder
	switch {
	case strings.Contains(template, ".Names") && !strings.Contains(template, ".Image") && !strings.Contains(template, ".Status"):
		// Running container map for host-process annotation: full IDs match
		// the 64-hex IDs found in /proc/<pid>/cgroup.
		for _, container := range containers {
			fmt.Fprintf(&out, "%s|%s\n", strings.TrimPrefix(container.ID, "sha256:"), crioContainerName(container))
		}
	case strings.Contains(template, ".Image") && !strings.Contains(template, ".Names") && !strings.Contains(template, ".Status"):
		for _, container := range containers {
			fmt.Fprintf(&out, "%s|%s\n", crioShortContainerID(container.ID), crioContainerImage(container))
		}
	default:
		columns := 5
		switch {
		case strings.Contains(template, ".Networks"):
			columns = 8
		case strings.Contains(template, ".Ports"):
			columns = 7
		case strings.Contains(template, ".State"):
			columns = 5
		case template != "":
			columns = 4
		}
		for _, container := range containers {
			id := crioShortContainerID(container.ID)
			name := crioContainerName(container)
			image := crioContainerImage(container)
			stateName := crioContainerState(container.State)
			status := crioStatusText(stateName, time.Unix(0, int64(container.CreatedAt)), now)
			labels := "{}"
			if len(container.Labels) > 0 {
				if encoded, marshalErr := json.Marshal(container.Labels); marshalErr == nil {
					labels = string(encoded)
				}
			}
			switch columns {
			case 8:
				fmt.Fprintf(&out, "%s|%s|%s|%s|%s|||%s\n", id, name, image, stateName, status, labels)
			case 7:
				fmt.Fprintf(&out, "%s|%s|%s|%s|%s||%s\n", id, name, image, stateName, status, labels)
			case 4:
				fmt.Fprintf(&out, "%s|%s|%s|%s\n", id, name, image, status)
			default:
				fmt.Fprintf(&out, "%s|%s|%s|%s|%s\n", id, name, image, stateName, status)
			}
		}
	}
	if len(out.String()) > c.limit && c.limit > 0 {
		return nil, &Failure{Message: "container listing exceeded the output limit", Err: ErrMalformed}
	}
	return []byte(out.String()), nil
}

type crioMount struct {
	ContainerPath string `json:"containerPath"`
	HostPath      string `json:"hostPath"`
	Readonly      bool   `json:"readonly"`
}

type crioOCIMount struct {
	Type        string   `json:"type"`
	Source      string   `json:"source"`
	Destination string   `json:"destination"`
	Options     []string `json:"options"`
}

type crioRuntimeSpec struct {
	Process struct {
		Args []string `json:"args"`
		Env  []string `json:"env"`
	} `json:"process"`
	Mounts []crioOCIMount `json:"mounts"`
}

type crioInspectDoc struct {
	Status struct {
		ID       string `json:"id"`
		Metadata struct {
			Name string `json:"name"`
		} `json:"metadata"`
		State     json.RawMessage `json:"state"`
		CreatedAt crioTime        `json:"createdAt"`
		ImageID   string          `json:"imageId"`
		ImageRef  string          `json:"imageRef"`
		Image     struct {
			Image string `json:"image"`
		} `json:"image"`
		Mounts []crioMount `json:"mounts"`
	} `json:"status"`
	Info struct {
		Pid         int             `json:"pid"`
		RuntimeSpec crioRuntimeSpec `json:"runtimeSpec"`
	} `json:"info"`
}

func decodeCRIOInspect(output []byte) (crioInspectDoc, error) {
	payload := crioJSONPayload(output)
	var document crioInspectDoc
	if err := json.Unmarshal(payload, &document); err == nil && document.Status.ID != "" {
		return document, nil
	}
	var documents []crioInspectDoc
	if err := json.Unmarshal(payload, &documents); err == nil && len(documents) > 0 {
		return documents[0], nil
	}
	return crioInspectDoc{}, ErrMalformed
}

func (c *crioClient) inspect(id string, verbose bool) (crioInspectDoc, []byte, error) {
	args := "inspect -o json " + id
	if !verbose {
		args = "inspect -q -o json " + id
	}
	output, err := c.crictl(args, c.limit)
	if err != nil {
		return crioInspectDoc{}, output, err
	}
	document, decodeErr := decodeCRIOInspect(output)
	if decodeErr != nil {
		return crioInspectDoc{}, nil, decodeErr
	}
	return document, output, nil
}

func (c *crioClient) dockerInspect(args []string) ([]byte, error) {
	format := ""
	var ids []string
	for i := 0; i < len(args); i++ {
		switch {
		case (args[i] == "--format" || args[i] == "-f") && i+1 < len(args):
			i++
			format = args[i]
		case strings.HasPrefix(args[i], "--format="):
			format = strings.TrimPrefix(args[i], "--format=")
		case strings.HasPrefix(args[i], "-"):
			// --type is not used by the tools; other flags are ignored.
		default:
			ids = append(ids, args[i])
		}
	}
	if len(ids) == 0 {
		return nil, ErrMalformed
	}
	if format == "" {
		var documents []inspectDocument
		for _, id := range ids {
			document, output, err := c.inspect(id, true)
			if err != nil {
				return output, err
			}
			converted, convertErr := crioInspectDocument(document)
			if convertErr != nil {
				return nil, convertErr
			}
			documents = append(documents, converted)
		}
		encoded, err := json.Marshal(documents)
		if err != nil {
			return nil, ErrMalformed
		}
		return encoded, nil
	}
	switch {
	case strings.Contains(format, "motty-vol:"):
		return crioUnsupported("CRI does not support volumes")
	case strings.Contains(format, ".NetworkSettings.Networks"):
		return crioUnsupported("CRI does not support container networks")
	case strings.Contains(format, "{{.Id}}"):
		var out strings.Builder
		for _, id := range ids {
			document, output, err := c.inspect(id, false)
			if err != nil {
				return output, err
			}
			if document.Status.ID == "" {
				return nil, ErrMalformed
			}
			out.WriteString(strings.TrimPrefix(document.Status.ID, "sha256:"))
			out.WriteByte('\n')
		}
		return []byte(out.String()), nil
	case strings.Contains(format, "{{.Image}}"):
		var out strings.Builder
		for _, id := range ids {
			document, output, err := c.inspect(id, false)
			if err != nil {
				return output, err
			}
			image := document.Status.ImageID
			if image == "" {
				image = document.Status.ImageRef
			}
			if image == "" {
				image = document.Status.Image.Image
			}
			if image == "" {
				return nil, ErrMalformed
			}
			out.WriteString(image)
			out.WriteByte('\n')
		}
		return []byte(out.String()), nil
	case strings.Contains(format, ".Config.Env"):
		document, output, err := c.inspect(ids[0], true)
		if err != nil {
			return output, err
		}
		env := document.Info.RuntimeSpec.Process.Env
		if env == nil {
			env = []string{}
		}
		encoded, err := json.Marshal(env)
		if err != nil {
			return nil, ErrMalformed
		}
		return encoded, nil
	default:
		return crioUnsupported("CRI does not support this inspect format")
	}
}

func crioInspectDocument(document crioInspectDoc) (inspectDocument, error) {
	if document.Status.CreatedAt.Time.IsZero() {
		return inspectDocument{}, ErrMalformed
	}
	status := document.Status
	imageID := strings.TrimSpace(status.ImageID)
	if imageID == "" {
		imageID = strings.TrimSpace(status.ImageRef)
	}
	if imageID == "" {
		imageID = strings.TrimSpace(status.Image.Image)
	}
	var mounts []inspectMount
	if len(document.Info.RuntimeSpec.Mounts) > 0 {
		for _, mount := range document.Info.RuntimeSpec.Mounts {
			readOnly := false
			for _, option := range mount.Options {
				if option == "ro" || strings.HasPrefix(option, "ro,") {
					readOnly = true
				}
			}
			mountType := mount.Type
			if mountType == "" {
				mountType = "bind"
			}
			mounts = append(mounts, inspectMount{
				Type:        mountType,
				Source:      mount.Source,
				Destination: mount.Destination,
				RW:          !readOnly,
			})
		}
	} else {
		for _, mount := range status.Mounts {
			mounts = append(mounts, inspectMount{
				Type:        "bind",
				Source:      mount.HostPath,
				Destination: mount.ContainerPath,
				RW:          !mount.Readonly,
			})
		}
	}
	return inspectDocument{
		Created: status.CreatedAt.Time.UTC().Format(time.RFC3339Nano),
		Image:   imageID,
		Config: inspectConfig{
			Cmd: document.Info.RuntimeSpec.Process.Args,
		},
		Mounts: mounts,
		NetworkSettings: inspectNetworkSettings{
			Ports:    map[string][]inspectPortBinding{},
			Networks: map[string]inspectNetwork{},
		},
	}, nil
}

func (c *crioClient) dockerExec(args []string) ([]byte, error) {
	stdin, tty := false, false
	var env []string
	var id string
	var command []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "-i" || arg == "--interactive":
			stdin = true
		case arg == "-t" || arg == "--tty":
			tty = true
		case arg == "-it" || arg == "-ti":
			stdin, tty = true, true
		case arg == "-e" || arg == "--env":
			if i+1 < len(args) {
				i++
				env = append(env, args[i])
			}
		case strings.HasPrefix(arg, "-e") && len(arg) > 2:
			env = append(env, arg[2:])
		case strings.HasPrefix(arg, "-"):
			// Other Docker exec options have no CRI equivalent; ignoring one
			// would silently change the command, so refuse it.
			return crioUnsupported("CRI does not support docker exec " + arg)
		default:
			id = arg
			command = args[i+1:]
			i = len(args)
		}
	}
	if id == "" || len(command) == 0 {
		return nil, ErrMalformed
	}
	if len(env) > 0 {
		command = append(append([]string{"env"}, env...), command...)
	}
	var builder strings.Builder
	builder.WriteString("exec ")
	if !stdin && !tty {
		// ExecSync returns the exit status and command output for the shell
		// probe; streaming exec is used when stdin or a terminal is attached.
		builder.WriteString("--sync ")
	} else {
		if stdin {
			builder.WriteString("-i ")
		}
		if tty {
			builder.WriteString("-t ")
		}
	}
	builder.WriteString(id)
	for _, arg := range command {
		builder.WriteByte(' ')
		builder.WriteString(quoteContainerArgument(arg))
	}
	return c.crictl(builder.String(), c.limit)
}

func (c *crioClient) dockerTop(args []string) ([]byte, error) {
	if len(args) == 0 || !containerIDPattern.MatchString(args[0]) {
		return nil, ErrMalformed
	}
	id := quoteContainerArgument(args[0])
	script := `id=` + id + `
pids=$(grep -l "$id" /proc/[0-9]*/cgroup 2>/dev/null | sed -n 's#^/proc/\([0-9][0-9]*\)/cgroup$#\1#p')
printf 'PID USER %%CPU %%MEM ELAPSED COMMAND\n'
if [ -n "$pids" ]; then ps -o pid=,user=,pcpu=,pmem=,etime=,args= -p $pids 2>/dev/null; fi`
	return c.runScript(script, c.limit)
}

type crioContainerStats struct {
	Attributes struct {
		ID string `json:"id"`
	} `json:"attributes"`
	CPU struct {
		Timestamp            crioUint  `json:"timestamp"`
		UsageCoreNanoSeconds crioValue `json:"usageCoreNanoSeconds"`
		UsageNanoCores       crioValue `json:"usageNanoCores"`
	} `json:"cpu"`
	Memory struct {
		WorkingSetBytes crioValue `json:"workingSetBytes"`
		AvailableBytes  crioValue `json:"availableBytes"`
		UsageBytes      crioValue `json:"usageBytes"`
		RssBytes        crioValue `json:"rssBytes"`
	} `json:"memory"`
}

type crioStatsResponse struct {
	Stats []crioContainerStats `json:"stats"`
}

func (c *crioClient) statsSample(id string) (map[string]crioContainerStats, []byte, error) {
	args := "stats -o json"
	if id != "" {
		args += " " + id
	}
	output, err := c.crictl(args, c.limit)
	if err != nil {
		return nil, output, err
	}
	var response crioStatsResponse
	if err := crioDecodeJSON(output, &response); err != nil {
		return nil, nil, err
	}
	stats := make(map[string]crioContainerStats, len(response.Stats))
	for _, stat := range response.Stats {
		if stat.Attributes.ID != "" {
			stats[stat.Attributes.ID] = stat
		}
	}
	return stats, output, nil
}

func (c *crioClient) dockerStats(args []string) ([]byte, error) {
	id := ""
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--format" || arg == "-f":
			i++ // skip the template argument
		case strings.HasPrefix(arg, "--format="):
		case strings.HasPrefix(arg, "-"):
		default:
			if id == "" {
				id = arg
			}
		}
	}
	first, output, err := c.statsSample(id)
	if err != nil {
		return output, err
	}
	if len(first) == 0 {
		return nil, nil
	}
	timer := time.NewTimer(crioStatsSampleDelay)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-c.ctx.Done():
		return nil, c.ctx.Err()
	}
	second, output, err := c.statsSample(id)
	if err != nil {
		return output, err
	}
	var out strings.Builder
	for containerID, stat := range second {
		previous, ok := first[containerID]
		if !ok {
			continue
		}
		cpuPercent := 0.0
		if stat.CPU.Timestamp > previous.CPU.Timestamp &&
			stat.CPU.UsageCoreNanoSeconds.Value >= previous.CPU.UsageCoreNanoSeconds.Value {
			duration := float64(stat.CPU.Timestamp - previous.CPU.Timestamp)
			if duration > 0 {
				delta := float64(stat.CPU.UsageCoreNanoSeconds.Value - previous.CPU.UsageCoreNanoSeconds.Value)
				cpuPercent = delta / duration * 100
			}
		} else if stat.CPU.UsageNanoCores.Value > 0 {
			cpuPercent = float64(stat.CPU.UsageNanoCores.Value) / 1e7
		}
		used := stat.Memory.WorkingSetBytes.Value
		if used == 0 {
			used = stat.Memory.UsageBytes.Value
		}
		if used == 0 && stat.Memory.RssBytes.Value > 0 {
			used = stat.Memory.RssBytes.Value
		}
		limit := crioUint(0)
		if stat.Memory.AvailableBytes.Value > 0 {
			limit = used + stat.Memory.AvailableBytes.Value
		}
		memoryPercent := 0.0
		limitText := ""
		if limit > 0 {
			memoryPercent = float64(used) / float64(limit) * 100
			limitText = crioFormatBytes(uint64(limit))
		}
		fmt.Fprintf(&out, "%s|%.2f%%|%s / %s|%.2f%%|||\n",
			crioShortContainerID(containerID), cpuPercent,
			crioFormatBytes(uint64(used)), limitText, memoryPercent)
	}
	return []byte(out.String()), nil
}

func crioFormatBytes(bytes uint64) string {
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	value := float64(bytes)
	index := 0
	for value >= 1024 && index < len(units)-1 {
		value /= 1024
		index++
	}
	if index == 0 {
		return strconv.FormatUint(bytes, 10) + units[index]
	}
	formatted := strconv.FormatFloat(value, 'f', 1, 64)
	formatted = strings.TrimSuffix(formatted, ".0")
	return formatted + units[index]
}

type crioImage struct {
	ID          string   `json:"id"`
	RepoTags    []string `json:"repoTags"`
	RepoDigests []string `json:"repoDigests"`
	Size        crioUint `json:"size"`
}

type crioImageList struct {
	Images []crioImage `json:"images"`
}

func (c *crioClient) dockerImages(args []string) ([]byte, error) {
	output, err := c.crictl("images -o json", c.limit)
	if err != nil {
		return output, err
	}
	var response crioImageList
	if err := crioDecodeJSON(output, &response); err != nil {
		return nil, err
	}
	var out strings.Builder
	for _, image := range response.Images {
		id := strings.TrimPrefix(image.ID, "sha256:")
		if len(id) > 12 {
			id = id[:12]
		}
		if id == "" {
			continue
		}
		size := "-"
		if image.Size > 0 {
			size = crioFormatBytes(uint64(image.Size))
		}
		tags := image.RepoTags
		if len(tags) == 0 {
			tags = []string{"<none>:<none>"}
		}
		for _, tag := range tags {
			tag = strings.TrimSpace(tag)
			if tag == "" {
				continue
			}
			fmt.Fprintf(&out, "%s|%s|%s|-|\n", id, tag, size)
		}
	}
	return []byte(out.String()), nil
}
