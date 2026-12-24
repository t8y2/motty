package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubRunner struct {
	handler  func(command string) ([]byte, error)
	commands []string
}

func (s *stubRunner) RunCommand(_ context.Context, command string, _ int) ([]byte, error) {
	s.commands = append(s.commands, command)
	if s.handler != nil {
		return s.handler(command)
	}
	return nil, nil
}

func TestParseContainersExtendedAndLegacy(t *testing.T) {
	raw := strings.Join([]string{
		"9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours|0.0.0.0:8080->8080/tcp|com.docker.compose.project=shop,com.docker.compose.service=api,other=1",
		"3c8e7a1f4b02|legacy-db|postgres:16|exited|Exited (0) 3 hours ago",
	}, "\n")
	containers, err := ParseContainers([]byte(raw))
	if err != nil {
		t.Fatalf("ParseContainers failed: %v", err)
	}
	if len(containers) != 2 {
		t.Fatalf("got %d containers, want 2", len(containers))
	}
	if containers[0].ComposeProject != "shop" || containers[0].ComposeService != "api" {
		t.Fatalf("unexpected compose labels: %+v", containers[0])
	}
	if containers[0].Ports != "0.0.0.0:8080->8080/tcp" {
		t.Fatalf("unexpected ports: %q", containers[0].Ports)
	}
	if containers[1].Name != "legacy-db" || containers[1].ComposeProject != "" {
		t.Fatalf("unexpected legacy row: %+v", containers[1])
	}
}

func TestParseContainersJSONAndMultilineLabels(t *testing.T) {
	// Docker {{json .Labels}} string with escaped newlines, Podman {{json .Labels}} object,
	// and legacy raw multiline OCI description continuation line.
	raw := strings.Join([]string{
		`9a4f1b2c8e01|ubuntu-app|ubuntu:24.04|running|Up 2 hours|0.0.0.0:8080->8080/tcp|"org.opencontainers.image.description=Ubuntu is a Debian-based Linux operating system\nthat runs from the desktop to the cloud.,com.docker.compose.project=shop,com.docker.compose.service=api"`,
		`3c8e7a1f4b02|podman-db|postgres:16|running|Up 5 hours|5432/tcp|{"com.docker.compose.project":"shop","com.docker.compose.service":"db"}`,
		`7d2b5c9e1a03|raw-ubuntu|ubuntu:22.04|exited|Exited (0) 1 hour ago||org.opencontainers.image.description=Ubuntu`,
		`Ubuntu is a Debian-based Linux operating system that runs from the desktop to the cloud, to all your internet connected things.,com.docker.compose.project=legacy,com.docker.compose.service=job`,
	}, "\n")
	containers, err := ParseContainers([]byte(raw))
	if err != nil {
		t.Fatalf("ParseContainers failed: %v", err)
	}
	if len(containers) != 3 {
		t.Fatalf("got %d containers, want 3", len(containers))
	}
	if containers[0].ComposeProject != "shop" || containers[0].ComposeService != "api" {
		t.Fatalf("docker json labels failed: %+v", containers[0])
	}
	if containers[1].ComposeProject != "shop" || containers[1].ComposeService != "db" {
		t.Fatalf("podman json map labels failed: %+v", containers[1])
	}
	if containers[2].ComposeProject != "legacy" || containers[2].ComposeService != "job" {
		t.Fatalf("raw multiline continuation labels failed: %+v", containers[2])
	}
}

func TestContainerActionsPauseUnpauseForceRemoveRename(t *testing.T) {
	runner := &stubRunner{}
	ctx := context.Background()
	for _, tc := range []struct {
		action Action
		want   string
	}{
		{Pause, "docker pause a1b2c3d4e5f6 2>&1"},
		{Unpause, "docker unpause a1b2c3d4e5f6 2>&1"},
		{ForceRemove, "docker rm -f a1b2c3d4e5f6 2>&1"},
	} {
		if err := Do(ctx, runner, tc.action, "a1b2c3d4e5f6"); err != nil {
			t.Fatalf("Do(%v) error: %v", tc.action, err)
		}
		got := runner.commands[len(runner.commands)-1]
		if got != tc.want {
			t.Fatalf("command = %q, want %q", got, tc.want)
		}
	}
	if err := RenameContainer(ctx, runner, "a1b2c3d4e5f6", "web-renamed"); err != nil {
		t.Fatalf("RenameContainer error: %v", err)
	}
	if got := runner.commands[len(runner.commands)-1]; got != "docker rename a1b2c3d4e5f6 web-renamed 2>&1" {
		t.Fatalf("rename command = %q", got)
	}
	if err := RenameContainer(ctx, runner, "a1b2c3d4e5f6", "bad;rm -rf /"); err == nil {
		t.Fatalf("expected invalid rename target to fail")
	}
}

func TestContainerTopParsingAndFallback(t *testing.T) {
	runner := &stubRunner{
		handler: func(cmd string) ([]byte, error) {
			if strings.Contains(cmd, "-eo") {
				return []byte("ps: unrecognized option: e\n"), errors.New("exit 1")
			}
			return []byte("UID   PID   PPID  C STIME TTY TIME     CMD\napp   18412 18390 2 09:00 ?   00:12:04 /app/server --port 8080\n"), nil
		},
	}
	procs, err := ContainerProcesses(context.Background(), runner, "9a4f1b2c8e01")
	if err != nil {
		t.Fatalf("ContainerProcesses fallback failed: %v", err)
	}
	if len(procs) != 1 || procs[0].PID != 18412 || procs[0].User != "app" || procs[0].Command != "/app/server --port 8080" {
		t.Fatalf("unexpected fallback procs: %+v", procs)
	}

	eo := "PID USER %CPU %MEM ELAPSED COMMAND\n18412 app 11.8 19.6 14-03:11 /app/server --config /etc/shop/prod.yaml\n"
	parsed, err := ParseContainerTop([]byte(eo))
	if err != nil || len(parsed) != 1 || parsed[0].CPU != "11.8" || parsed[0].Memory != "19.6" || parsed[0].Elapsed != "14-03:11" {
		t.Fatalf("unexpected -eo parsed: %+v err=%v", parsed, err)
	}
}

func TestBuildComposeGroupsAndSyntheticFallback(t *testing.T) {
	projects := []ComposeProject{{Name: "shop", Status: "running(1), exited(1)", ConfigFiles: "/srv/shop/compose.yml"}}
	containers := []Container{
		{ID: "c1", Name: "shop-api", State: "running", ComposeProject: "shop", ComposeService: "api"},
		{ID: "c2", Name: "shop-worker", State: "exited", ComposeProject: "shop", ComposeService: "worker"},
		{ID: "c3", Name: "obs-prom", State: "running", ComposeProject: "obs", ComposeService: "prometheus"},
		{ID: "c4", Name: "standalone", State: "running"},
	}
	groups := BuildComposeGroups(projects, containers)
	if len(groups) != 2 {
		t.Fatalf("got %d groups, want 2", len(groups))
	}
	if groups[0].Project.Name != "shop" || len(groups[0].Containers) != 2 || groups[0].Synthetic {
		t.Fatalf("unexpected first group: %+v", groups[0])
	}
	if groups[1].Project.Name != "obs" || len(groups[1].Containers) != 1 || !groups[1].Synthetic {
		t.Fatalf("unexpected synthetic group: %+v", groups[1])
	}
}

func TestDanglingImagesPruneAndDiskUsage(t *testing.T) {
	raw := "a7c9e1d20011|<none>:<none>|412MB|9 days ago\n4d1f9b3a2e11|nginx:1.27|47MB|1 week ago\n"
	resources, err := ParseResources(Images, []byte(raw), 4)
	if err != nil || len(resources) != 2 {
		t.Fatalf("ParseResources failed: %v", err)
	}
	if !resources[0].Dangling || resources[0].Key != "a7c9e1d20011" {
		t.Fatalf("expected first image dangling with ID key: %+v", resources[0])
	}
	if resources[1].Dangling || resources[1].Key != "nginx:1.27" {
		t.Fatalf("expected second image tagged: %+v", resources[1])
	}

	pruneRes := ParsePruneOutput("Deleted Images:\ndeleted: sha256:abc\n\nTotal reclaimed space: 642MB\n")
	if pruneRes.Reclaimed != "642MB" {
		t.Fatalf("Reclaimed = %q, want 642MB", pruneRes.Reclaimed)
	}

	dfOut := "{\"Type\":\"Images\",\"TotalCount\":\"8\",\"Active\":\"5\",\"Size\":\"1.99GB\",\"Reclaimable\":\"642MB (32%)\"}\n{\"Type\":\"Containers\",\"TotalCount\":\"8\",\"Active\":\"5\",\"Size\":\"348MB\",\"Reclaimable\":\"112MB\"}\n"
	rows, err := ParseDiskUsage([]byte(dfOut))
	if err != nil || len(rows) != 2 || rows[0].Type != "Images" || rows[1].Reclaimable != "112MB" {
		t.Fatalf("ParseDiskUsage failed: rows=%+v err=%v", rows, err)
	}
}

func TestBatchRemoveResourcesPartialFailure(t *testing.T) {
	runner := &stubRunner{
		handler: func(cmd string) ([]byte, error) {
			if strings.Contains(cmd, "inuse:1") {
				return []byte("Error response from daemon: image is being used"), errors.New("exit 1")
			}
			return nil, nil
		},
	}
	res := BatchRemoveResources(context.Background(), runner, Images, []Resource{
		{Key: "inuse:1", Cells: []string{"inuse:1"}},
		{Key: "unused:2", Cells: []string{"unused:2"}},
	})
	if res.Succeeded != 1 || res.Failed != 1 || len(res.Outcomes) != 2 {
		t.Fatalf("unexpected batch result: %+v", res)
	}
}

func TestAnnotateProcessContainers(t *testing.T) {
	fullID := "9a4f1b2c8e01a7c4d3e9f8b2a1c6d5e4f3a2b1c0d9e8f7a6b5c4d3e2f1a0b9c8"
	runner := &stubRunner{
		handler: func(cmd string) ([]byte, error) {
			if strings.Contains(cmd, "docker ps --no-trunc") {
				return []byte(fullID + "|shop-api\n"), nil
			}
			if strings.Contains(cmd, "/proc/[0-9]*/cgroup") {
				return []byte("/proc/18412/cgroup:0::/system.slice/docker-" + fullID + ".scope\n"), nil
			}
			return nil, nil
		},
	}
	procs := []Process{{PID: 18412, Command: "/app/server", StartIdentity: "b1:10"}, {PID: 1142, Command: "/usr/bin/dockerd", StartIdentity: "b1:1"}}
	annotated, hasEngine := AnnotateProcessContainers(context.Background(), runner, procs)
	if !hasEngine {
		t.Fatalf("expected hasEngine=true")
	}
	if annotated[0].ContainerName != "shop-api" || annotated[0].ContainerID != "9a4f1b2c8e01" {
		t.Fatalf("expected proc 0 annotated with shop-api, got %+v", annotated[0])
	}
	if annotated[1].ContainerName != "" {
		t.Fatalf("expected host proc 1 unannotated, got %+v", annotated[1])
	}
}

// The listing reads each container's networks, between its ports and labels,
// even when a raw label holds a '|'.
func TestContainersReadTheNetworksEachContainerIsOn(t *testing.T) {
	runner := &stubRunner{handler: func(command string) ([]byte, error) {
		return []byte(strings.Join([]string{
			`9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours|0.0.0.0:8080->80/tcp, [::]:8080->80/tcp|shop_default,metrics|"com.docker.compose.project=shop,note=a|b"`,
			`3c8e7a1f4b02|agent|agent:1|running|Up 5 hours||host|"com.docker.compose.service=agent"`,
		}, "\n")), nil
	}}
	containers, err := Containers(context.Background(), runner)
	if err != nil || len(containers) != 2 || len(runner.commands) != 1 || !strings.Contains(runner.commands[0], "{{.Networks}}") {
		t.Fatalf("containers=%+v commands=%q err=%v", containers, runner.commands, err)
	}
	if got := containers[0]; got.Ports != "0.0.0.0:8080->80/tcp, [::]:8080->80/tcp" || got.Networks != "shop_default,metrics" || got.ComposeProject != "shop" {
		t.Fatalf("first container: %+v", got)
	}
	if got := containers[1]; got.Ports != "" || got.Networks != "host" || got.ComposeService != "agent" {
		t.Fatalf("host network container: %+v", got)
	}
}

// Podman lists a container's networks comma-separated as docker does, and its
// labels as a JSON map: both read the same.
func TestContainersReadPodmansNetworks(t *testing.T) {
	runner := &stubRunner{handler: func(command string) ([]byte, error) {
		return []byte(strings.Join([]string{
			`5e1c9a7b3d04|shop-db|docker.io/library/postgres:16|running|Up 3 hours|0.0.0.0:5432->5432/tcp, 127.0.0.1:9187->9187/tcp|shop_default,backend|{"com.docker.compose.project":"shop","com.docker.compose.service":"db"}`,
			`8b2d4f6a1c05|cache|docker.io/library/redis:7|running|Up 3 hours||podman|{}`,
		}, "\n")), nil
	}}
	containers, err := Containers(context.Background(), runner)
	if err != nil || len(containers) != 2 {
		t.Fatalf("containers=%+v err=%v", containers, err)
	}
	if got := containers[0]; got.Networks != "shop_default,backend" || got.Ports != "0.0.0.0:5432->5432/tcp, 127.0.0.1:9187->9187/tcp" ||
		got.ComposeProject != "shop" || got.ComposeService != "db" {
		t.Fatalf("podman container on two networks: %+v", got)
	}
	if got := containers[1]; got.Networks != "podman" || got.Ports != "" {
		t.Fatalf("podman container on the default network: %+v", got)
	}
}

// An engine whose ps template has no networks lists the containers without
// them rather than failing.
func TestContainersWithoutANetworksFieldStillList(t *testing.T) {
	runner := &stubRunner{handler: func(command string) ([]byte, error) {
		if strings.Contains(command, "{{.Networks}}") {
			return []byte("template: :1:60: executing \"\" at <.Networks>: can't evaluate field Networks in type *ps.psContext\n"), errors.New("exit status 125")
		}
		return []byte("9a4f1b2c8e01|shop-api|shop/api:v2|running|Up 2 hours|0.0.0.0:8080->80/tcp|{}\n"), nil
	}}
	containers, err := Containers(context.Background(), runner)
	if err != nil || len(containers) != 1 || len(runner.commands) != 2 || strings.Contains(runner.commands[1], "Networks") ||
		containers[0].Ports != "0.0.0.0:8080->80/tcp" || containers[0].Networks != "" {
		t.Fatalf("containers=%+v commands=%q err=%v", containers, runner.commands, err)
	}
}
