package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

func crioEngine(r Runner) Runner {
	return &engineRunner{Runner: r, system: "linux", runtime: RuntimeCRIO, program: "crictl"}
}

const (
	crioRunningID = "a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2c3d4e5f6a1b2"
	crioExitedID  = "b1b2c3d4e5f6b1b2c3d4e5f6b1b2c3d4e5f6b1b2c3d4e5f6b1b2c3d4e5f6b1b2"
)

func TestCRIOContainerListingUsesCrictlJSON(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{{output: `{"containers":[` +
		`{"id":"` + crioRunningID + `","metadata":{"name":"web"},"image":{"image":"docker.io/library/nginx:1.27"},` +
		`"state":"CONTAINER_RUNNING","createdAt":"1700000000000000000",` +
		`"labels":{"com.docker.compose.project":"shop","com.docker.compose.service":"web"}},` +
		`{"id":"` + crioExitedID + `","metadata":{"name":"job"},"image":{"image":"docker.io/library/alpine:3.19"},` +
		`"state":"CONTAINER_EXITED","createdAt":"1700000000000000000"}]}`}}}
	containers, err := Containers(context.Background(), crioEngine(rec))
	if err != nil || len(containers) != 2 {
		t.Fatalf("containers=%+v err=%v", containers, err)
	}
	command := unwrapPOSIXShell(t, rec.commands[0])
	if !strings.HasPrefix(command, "crictl ps -a -o json") {
		t.Fatalf("crictl listing command = %s", command)
	}
	web, job := containers[0], containers[1]
	if web.ID != crioRunningID[:12] || web.Name != "web" || web.Image != "docker.io/library/nginx:1.27" ||
		web.State != "running" || !strings.HasPrefix(web.Status, "Up ") ||
		web.ComposeProject != "shop" || web.ComposeService != "web" || web.Ports != "" || web.Networks != "" {
		t.Fatalf("running container = %+v", web)
	}
	if job.ID != crioExitedID[:12] || job.State != "exited" || job.Status != "Exited" {
		t.Fatalf("exited container = %+v", job)
	}
}

func TestCRIORunningContainerMapAndImageReferenceMap(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: `{"containers":[{"id":"` + crioRunningID + `","metadata":{"name":"web"},` +
			`"image":{"image":"docker.io/library/nginx:1.27"},"state":"CONTAINER_RUNNING","createdAt":"1700000000000000000"}]}`},
		{output: `{"containers":[{"id":"` + crioRunningID + `","metadata":{"name":"web"},` +
			`"image":{"image":"docker.io/library/nginx:1.27"},"state":"CONTAINER_RUNNING","createdAt":"1700000000000000000"}]}`},
	}}
	engine := crioEngine(rec)
	output, err := engine.RunCommand(context.Background(), "docker ps --no-trunc --filter status=running --format '{{.ID}}|{{.Names}}' 2>&1", 1024)
	if err != nil || strings.TrimSpace(string(output)) != crioRunningID+"|web" {
		t.Fatalf("running map output=%q err=%v", output, err)
	}
	if command := unwrapPOSIXShell(t, rec.commands[0]); !strings.Contains(command, "crictl ps --state running -o json") {
		t.Fatalf("running filter command = %s", command)
	}
	output, err = engine.RunCommand(context.Background(), "docker ps -a --format '{{.ID}}|{{.Image}}' 2>&1", 1024)
	if err != nil || strings.TrimSpace(string(output)) != crioRunningID[:12]+"|docker.io/library/nginx:1.27" {
		t.Fatalf("image map output=%q err=%v", output, err)
	}
}

func TestCRIOInspectBuildsDetailsEnvironmentAndShell(t *testing.T) {
	inspectJSON := `{"status":{"id":"` + crioRunningID + `","metadata":{"name":"web"},` +
		`"state":"CONTAINER_RUNNING","createdAt":"2024-01-02T03:04:05Z","imageId":"sha256:1111111111111111111111111111111111111111111111111111111111111111",` +
		`"image":{"image":"docker.io/library/nginx:1.27"},` +
		`"mounts":[{"containerPath":"/data","hostPath":"/srv/data","readonly":true}]},` +
		`"info":{"pid":42,"runtimeSpec":{"process":{"args":["nginx","-g","daemon off;"],"env":["LANG=C","APP=1"]},` +
		`"mounts":[{"type":"bind","source":"/srv/www","destination":"/var/www","options":["rbind","ro"]}]}}}`
	rec := &scriptedRunner{results: []scriptedResult{
		{output: inspectJSON},
		{output: inspectJSON},
		{output: "PID USER %CPU %MEM ELAPSED COMMAND\n123 www 1.5 2.0 00:10 nginx: master\n"},
		{output: ""},
	}}
	engine := crioEngine(rec)
	details, err := ReadContainerDetails(context.Background(), engine, crioRunningID[:12])
	if err != nil {
		t.Fatal(err)
	}
	if details.Created.Format(time.RFC3339) != "2024-01-02T03:04:05Z" ||
		details.Command != "nginx -g 'daemon off;'" ||
		len(details.Mounts) != 1 || details.Mounts[0].Source != "/srv/www" ||
		details.Mounts[0].Destination != "/var/www" || !details.Mounts[0].ReadOnly {
		t.Fatalf("details=%+v", details)
	}
	if command := unwrapPOSIXShell(t, rec.commands[0]); !strings.HasPrefix(command, "crictl inspect -o json ") {
		t.Fatalf("inspect command = %s", command)
	}
	env, err := ReadContainerEnvironment(context.Background(), engine, crioRunningID[:12])
	if err != nil || len(env) != 2 || env[0].Name != "LANG" || env[1].Name != "APP" || env[1].Value != "1" {
		t.Fatalf("environment=%+v err=%v", env, err)
	}
	processes, err := ContainerProcesses(context.Background(), engine, crioRunningID[:12])
	if err != nil || len(processes) != 1 || processes[0].PID != 123 || processes[0].User != "www" ||
		processes[0].Command != "nginx: master" {
		t.Fatalf("processes=%+v err=%v", processes, err)
	}
	if command := unwrapPOSIXShell(t, rec.commands[2]); !strings.Contains(command, `grep -l "$id" /proc/[0-9]*/cgroup`) ||
		!strings.Contains(command, "ps -o pid=,user=,pcpu=,pmem=,etime=,args= -p $pids") {
		t.Fatalf("top script = %s", command)
	}
	shell, err := ShellCommand(context.Background(), engine, RuntimeCRIO, crioRunningID)
	if err != nil {
		t.Fatal(err)
	}
	if shell != "crictl exec -it "+crioRunningID+" bash -c 'stty iutf8 2>/dev/null; exec bash'" {
		t.Fatalf("shell command = %s", shell)
	}
	if command := unwrapPOSIXShell(t, rec.commands[3]); !strings.HasPrefix(command, "crictl exec --sync "+crioRunningID+" bash -c ") {
		t.Fatalf("shell probe command = %s", command)
	}
}

func TestCRIOShellCommandSetsLocaleInsideContainer(t *testing.T) {
	command := containerShellExecCommand(RuntimeCRIO, crioRunningID[:12], "bash", "C.UTF-8")
	if !strings.HasPrefix(command, "crictl exec -it "+crioRunningID[:12]+" env LANG=C.UTF-8 LC_CTYPE=C.UTF-8 LC_ALL= bash -c ") {
		t.Fatalf("CRI-O shell command = %s", command)
	}
	if docker := containerShellExecCommand(RuntimeDocker, crioRunningID[:12], "bash", "C.UTF-8"); !strings.HasPrefix(docker, "docker exec -it -e LANG=C.UTF-8") {
		t.Fatalf("Docker shell command changed = %s", docker)
	}
}

func TestCRIOStatsSamplesCrictlTwiceAndAllowsEmptyOptionalCells(t *testing.T) {
	oldDelay := crioStatsSampleDelay
	crioStatsSampleDelay = 0
	defer func() { crioStatsSampleDelay = oldDelay }()
	first := `{"stats":[{"attributes":{"id":"` + crioRunningID + `"},` +
		`"cpu":{"timestamp":"1000000000","usageCoreNanoSeconds":{"value":"0"}},` +
		`"memory":{"workingSetBytes":{"value":"104857600"},"availableBytes":{"value":"0"}}}]}`
	second := `{"stats":[{"attributes":{"id":"` + crioRunningID + `"},` +
		`"cpu":{"timestamp":"2000000000","usageCoreNanoSeconds":{"value":"500000000"}},` +
		`"memory":{"workingSetBytes":{"value":"104857600"},"availableBytes":{"value":"0"}}}]}`
	rec := &scriptedRunner{results: []scriptedResult{{output: first}, {output: second}}}
	usages, err := ContainerUsages(context.Background(), crioEngine(rec))
	if err != nil || len(usages) != 1 {
		t.Fatalf("usages=%+v err=%v", usages, err)
	}
	usage := usages[0]
	if usage.ID != crioRunningID[:12] || usage.CPUPercent != 50 || usage.MemoryUsed != "100MiB" ||
		usage.MemoryLimit != "" || usage.NetIO != "" || usage.BlockIO != "" || usage.PIDs != "" {
		t.Fatalf("usage=%+v", usage)
	}
	for i, command := range rec.commands {
		if unwrapped := unwrapPOSIXShell(t, command); unwrapped != "crictl stats -o json 2>&1" {
			t.Fatalf("stats sample %d command = %s", i, unwrapped)
		}
	}
}

func TestCRIOImageListingMarksImagesInUse(t *testing.T) {
	imageID := "1111111111111111111111111111111111111111111111111111111111111111"
	rec := &scriptedRunner{results: []scriptedResult{
		{output: `{"images":[` +
			`{"id":"sha256:` + imageID + `","repoTags":["docker.io/library/nginx:1.27"],"size":"52428800"},` +
			`{"id":"sha256:2222222222222222222222222222222222222222222222222222222222222222","repoTags":[],"size":"0"}]}`},
		{output: `{"containers":[{"id":"` + crioRunningID + `","metadata":{"name":"web"},` +
			`"image":{"image":"docker.io/library/nginx:1.27"},"state":"CONTAINER_RUNNING","createdAt":"1700000000000000000"}]}`},
	}}
	images, err := Resources(context.Background(), crioEngine(rec), Images)
	if err != nil || len(images) != 2 {
		t.Fatalf("images=%+v err=%v", images, err)
	}
	using := images[0]
	if using.Key != "docker.io/library/nginx:1.27" || using.Cells[1] != imageID[:12] ||
		using.Cells[2] != "50MiB" || !using.InUse {
		t.Fatalf("tagged image = %+v", using)
	}
	dangling := images[1]
	if !dangling.Dangling || dangling.Key != "222222222222" || dangling.InUse {
		t.Fatalf("dangling image = %+v", dangling)
	}
	if command := unwrapPOSIXShell(t, rec.commands[0]); command != "crictl images -o json 2>&1" {
		t.Fatalf("image listing command = %s", command)
	}
}

func TestCRIOActionsAndUnsupportedOperations(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: ""},
		{output: ""},
		{output: ""},
		{output: ""},
		{output: ""},
	}}
	engine := crioEngine(rec)
	for _, action := range []Action{Start, Stop, Restart, Remove, ForceRemove} {
		if err := Do(context.Background(), engine, action, crioRunningID[:12]); err != nil {
			t.Fatalf("action %v: %v", action, err)
		}
	}
	commands := make([]string, len(rec.commands))
	for i, command := range rec.commands {
		commands[i] = unwrapPOSIXShell(t, command)
	}
	if commands[0] != "crictl start "+crioRunningID[:12]+" 2>&1" ||
		commands[1] != "crictl stop "+crioRunningID[:12]+" 2>&1" ||
		!strings.Contains(commands[2], "crictl stop "+crioRunningID[:12]+" >/dev/null 2>&1; crictl start "+crioRunningID[:12]+" 2>&1") ||
		commands[3] != "crictl rm "+crioRunningID[:12]+" 2>&1" ||
		commands[4] != "crictl rm --force "+crioRunningID[:12]+" 2>&1" {
		t.Fatalf("action commands = %q", commands)
	}
	for _, action := range []Action{Pause, Unpause} {
		if err := Do(context.Background(), engine, action, crioRunningID[:12]); !errors.Is(err, ErrEngineUnsupported) {
			t.Fatalf("action %v = %v, want unsupported", action, err)
		}
	}
	if err := RenameContainer(context.Background(), engine, crioRunningID[:12], "renamed"); !errors.Is(err, ErrEngineUnsupported) {
		t.Fatalf("rename = %v, want unsupported", err)
	}
	if _, err := Resources(context.Background(), engine, Volumes); !errors.Is(err, ErrEngineUnsupported) {
		t.Fatalf("volumes = %v, want unsupported", err)
	}
	if _, err := ImageHistory(context.Background(), engine, "nginx:1.27"); !errors.Is(err, ErrEngineUnsupported) {
		t.Fatalf("image history = %v, want unsupported", err)
	}
	if command, ok := SaveCommand(RuntimeCRIO, "nginx:1.27", "/tmp/image.tar"); ok || command != "" {
		t.Fatalf("SaveCommand on CRI-O = %q %v", command, ok)
	}
}

func TestCRIOExecSyncProbeAndStreaming(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{{output: "ok\n"}, {output: "stream\n"}}}
	engine := crioEngine(rec)
	if _, err := engine.RunCommand(context.Background(), "docker exec "+crioRunningID[:12]+" sh -c 'echo ok' 2>&1", 1024); err != nil {
		t.Fatal(err)
	}
	if _, err := engine.RunCommand(context.Background(), "docker exec -it "+crioRunningID[:12]+" sh 2>&1", 1024); err != nil {
		t.Fatal(err)
	}
	syncCommand := unwrapPOSIXShell(t, rec.commands[0])
	if syncCommand != "crictl exec --sync "+crioRunningID[:12]+" sh -c 'echo ok' 2>&1" {
		t.Fatalf("sync exec = %s", syncCommand)
	}
	streamCommand := unwrapPOSIXShell(t, rec.commands[1])
	if streamCommand != "crictl exec -i -t "+crioRunningID[:12]+" sh 2>&1" {
		t.Fatalf("streaming exec = %s", streamCommand)
	}
}

func TestCRIOMissingAndPermissionMessages(t *testing.T) {
	if !missingContainerCLI([]byte("sh: 1: crictl: not found\n")) {
		t.Fatal("crictl's not-found message was not recognized")
	}
	if !containerPermissionDenied("connect: permission denied while connecting to unix:///run/crio/crio.sock") {
		t.Fatal("CRI-O's socket refusal was not recognized")
	}
	if strings.TrimSpace(string(crioJSONPayload([]byte(`time="2024-01-01T00:00:00Z" level=warning msg="warn"`+"\n"+`{"containers":[]}`)))) != `{"containers":[]}` {
		t.Fatal("logrus lines before JSON were not dropped")
	}
}

// The Unix chain selects crictl when Docker cannot reach an engine, and the
// system runner hands the command to the CRI adapter through its marker.
// crictl's RuntimeName decides whether the CRI runtime is CRI-O or containerd.
func TestCRISelectedByUnixChainAndAdapted(t *testing.T) {
	for _, tc := range []struct {
		name        string
		runtimeName string
		want        Runtime
	}{
		{"cri-o", "cri-o", RuntimeCRIO},
		{"containerd", "containerd", RuntimeContainerdCRI},
	} {
		t.Run(tc.name, func(t *testing.T) {
			skipWithoutUnixEngines(t)
			dir := t.TempDir()
			writeFakeEngine(t, dir, "docker", "#!/bin/sh\necho 'failed to connect to the docker API'\nexit 1\n")
			writeFakeEngine(t, dir, "crictl", "#!/bin/sh\n"+
				"if [ \"$1\" = \"version\" ]; then echo 'RuntimeName: "+tc.runtimeName+"'; exit 0; fi\n"+
				"if [ \"$1\" = \"ps\" ]; then printf '%s\\n' '{\"containers\":[{\"id\":\""+crioRunningID+"\",\"metadata\":{\"name\":\"web\"},\"image\":{\"image\":\"docker.io/library/nginx:1.27\"},\"state\":\"CONTAINER_RUNNING\",\"createdAt\":\"1700000000000000000\"}]}'; exit 0; fi\n"+
				"echo \"unexpected crictl $*\" >&2; exit 1\n")
			runner := ForSystem(localShellRunner{path: dir}, "linux")
			containers, err := Containers(context.Background(), runner)
			if err != nil || len(containers) != 1 || containers[0].Name != "web" || containers[0].State != "running" {
				t.Fatalf("containers=%+v err=%v", containers, err)
			}
			engine, runtime, err := ResolveEngine(context.Background(), runner)
			if err != nil || runtime != tc.want {
				t.Fatalf("ResolveEngine = %v %v, want %v", engine, runtime, tc.want)
			}
		})
	}
}

// A containerd CRI runtime uses the same adapter and capabilities as CRI-O;
// the engine kind only changes the label and the unsupported save command.
func TestContainerdCRIUsesCRIAdapter(t *testing.T) {
	if !RuntimeContainerdCRI.IsCRI() || RuntimeContainerdK8s.IsCRI() || RuntimeContainerd.IsCRI() {
		t.Fatal("CRI capability set does not match the containerd runtimes")
	}
	if RuntimeContainerdCRI.Command() != "crictl" || RuntimeContainerdCRI.DisplayName() != "containerd" {
		t.Fatalf("containerd CRI command/name = %q/%q", RuntimeContainerdCRI.Command(), RuntimeContainerdCRI.DisplayName())
	}
	if command, ok := SaveCommand(RuntimeContainerdCRI, "nginx:1.27", "/tmp/image.tar"); ok || command != "" {
		t.Fatalf("SaveCommand on containerd CRI = %q %v", command, ok)
	}
	rec := &scriptedRunner{results: []scriptedResult{
		{output: `{"containers":[{"id":"` + crioRunningID + `","metadata":{"name":"web"},` +
			`"image":{"image":"docker.io/library/nginx:1.27"},"state":"CONTAINER_RUNNING","createdAt":"1700000000000000000"}]}`},
	}}
	engine := &engineRunner{Runner: rec, system: "linux", runtime: RuntimeContainerdCRI, program: "crictl"}
	containers, err := Containers(context.Background(), engine)
	if err != nil || len(containers) != 1 || containers[0].Name != "web" || containers[0].State != "running" {
		t.Fatalf("containers=%+v err=%v", containers, err)
	}
	if got := unwrapPOSIXShell(t, rec.commands[0]); !strings.HasPrefix(got, "crictl ps -a -o json") {
		t.Fatalf("containerd CRI listing command = %s", got)
	}
}
