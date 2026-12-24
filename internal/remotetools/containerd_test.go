package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func nerdctlEngine(r Runner) Runner {
	return &engineRunner{Runner: r, system: "linux", runtime: RuntimeContainerd, program: "nerdctl"}
}

func TestNerdctlContainerListingReadsItsOwnTemplateFields(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{{output: "" +
		"a1b2c3d4e5f6|mailer|registry.example.com/shop/mailer:1.2|Exited (137) 2 hours ago||shop|mailer|[\"shop_default\"]\n" +
		"0f1e2d3c4b5a|api|registry.example.com/shop/api:2.0|Up|0.0.0.0:8080->8080/tcp, [::]:8080->8080/tcp|shop|api|[\"shop_default\"]\n" +
		"3c8e7a1f4b02|proxy|nginx:1.27|Up|0.0.0.0:80->80/tcp|||[\"host\"]\n"}}}
	containers, err := Containers(context.Background(), nerdctlEngine(rec))
	if err != nil || len(containers) != 3 {
		t.Fatalf("containers=%+v err=%v", containers, err)
	}
	command := unwrapPOSIXShell(t, rec.commands[0])
	if !strings.HasPrefix(command, "nerdctl ps -a --format") ||
		!strings.Contains(command, `{{.Label "com.docker.compose.project"}}`) ||
		!strings.Contains(command, `{{.Label "com.docker.compose.service"}}`) ||
		!strings.Contains(command, `{{.Label "nerdctl/networks"}}`) ||
		strings.Contains(command, ".State") || strings.Contains(command, ".Networks") {
		t.Fatalf("nerdctl listing command = %s", command)
	}
	api, proxy, mailer := containers[0], containers[1], containers[2]
	if api.Name != "api" || api.State != "running" || api.Status != "Up" ||
		api.Ports != "0.0.0.0:8080->8080/tcp, [::]:8080->8080/tcp" ||
		api.Networks != "shop_default" || api.ComposeProject != "shop" || api.ComposeService != "api" {
		t.Fatalf("running container = %+v", api)
	}
	if proxy.Name != "proxy" || proxy.State != "running" || proxy.Networks != "host" ||
		proxy.ComposeProject != "" || proxy.ComposeService != "" {
		t.Fatalf("host-network container = %+v", proxy)
	}
	if mailer.State != "exited" || mailer.Ports != "" || mailer.ComposeProject != "shop" ||
		mailer.ComposeService != "mailer" || mailer.Networks != "shop_default" {
		t.Fatalf("exited container = %+v", mailer)
	}
}

func TestNerdctlContainerListingFallsBackWhenLabelMethodIsMissing(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: `template: :1:45: executing "" at <.Label>: can't evaluate field Label in type *container.ListItem`, err: errors.New("exit status 1")},
		{output: "a1b2c3d4e5f6|mailer|redis:7|Exited (137) 2 hours ago\n0f1e2d3c4b5a|api|nginx:1.27|Up\n"},
	}}
	containers, err := Containers(context.Background(), nerdctlEngine(rec))
	if err != nil || len(containers) != 2 || len(rec.commands) != 2 {
		t.Fatalf("containers=%+v err=%v commands=%q", containers, err, rec.commands)
	}
	if containers[0].Name != "api" || containers[0].State != "running" || containers[1].State != "exited" {
		t.Fatalf("fallback containers=%+v", containers)
	}
	legacy := unwrapPOSIXShell(t, rec.commands[1])
	if strings.Contains(legacy, ".State") || strings.Contains(legacy, ".Label") {
		t.Fatalf("legacy nerdctl command used a field older versions lack: %s", legacy)
	}
}

func TestNerdctlContainerListingDoesNotFallBackOnAnEngineError(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: `failed to dial "/run/containerd/containerd.sock": connect: connection refused`, err: errors.New("exit status 1")},
	}}
	_, err := Containers(context.Background(), nerdctlEngine(rec))
	var failure *Failure
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "failed to dial") || len(rec.commands) != 1 {
		t.Fatalf("err=%v commands=%q", err, rec.commands)
	}
}

func TestNerdctlNetworkListingUsesIDsOrNamesAndKeepsSubnets(t *testing.T) {
	missingDriver := `template: :1:20: executing "" at <.Driver>: can't evaluate field Driver in type *network.networkPrintable`
	rec := &scriptedRunner{results: []scriptedResult{
		{output: missingDriver, err: errors.New("exit status 1")},
		{output: missingDriver, err: errors.New("exit status 1")},
		{output: "|bridge\n7c8d9e0f1a2b|app_default\n"},
		{output: `[{"Name":"bridge","IPAM":{"Config":[{"Subnet":"172.17.0.0/16"}]}},` +
			`{"Name":"app_default","Id":"7c8d9e0f1a2b","IPAM":{"Config":[{"Subnet":"10.20.0.0/16"}]}}]`},
	}}
	rows, err := Resources(context.Background(), rec, Networks)
	if err != nil || len(rows) != 2 || len(rec.commands) != 4 {
		t.Fatalf("rows=%+v err=%v commands=%q", rows, err, rec.commands)
	}
	if rows[0].Key != "bridge" || rows[0].Cells[0] != "bridge" || rows[0].Cells[2] != "bridge" ||
		rows[0].Cells[networkSubnetCell] != "172.17.0.0/16" {
		t.Fatalf("built-in network row = %+v", rows[0])
	}
	if rows[1].Key != "7c8d9e0f1a2b" || rows[1].Cells[0] != "app_default" ||
		rows[1].Cells[networkSubnetCell] != "10.20.0.0/16" {
		t.Fatalf("named network row = %+v", rows[1])
	}
	if !strings.Contains(rec.commands[2], "{{.ID}}|{{.Name}}") ||
		rec.commands[3] != "docker network inspect bridge 7c8d9e0f1a2b" {
		t.Fatalf("network commands = %q", rec.commands[2:])
	}
	if strings.Contains(rec.commands[2], ".Driver") || strings.Contains(rec.commands[2], ".Scope") {
		t.Fatalf("the nerdctl network listing asked for a field nerdctl lacks: %s", rec.commands[2])
	}
}

func TestNerdctlImageHistoryFallsBackToSnapshotIDs(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{
		{output: `template: :1:1: executing "" at <.ID>: can't evaluate field ID in type *image.historyPrintable`, err: errors.New("exit status 1")},
		{output: "snap1|2 weeks ago|10MB|CMD nginx -g daemon off;\n"},
	}}
	layers, err := ImageHistory(context.Background(), rec, "nginx:1")
	if err != nil || len(layers) != 1 || layers[0].ID != "snap1" || layers[0].CreatedBy != "CMD nginx -g daemon off;" {
		t.Fatalf("layers=%+v err=%v", layers, err)
	}
	if !strings.Contains(rec.commands[0], "{{.ID}}") || !strings.Contains(rec.commands[1], "{{.Snapshot}}") {
		t.Fatalf("history commands = %q", rec.commands)
	}
	// A daemon failure is not a template mismatch and must not be retried.
	rec = &scriptedRunner{results: []scriptedResult{{output: "failed to dial", err: errors.New("exit status 1")}}}
	if _, err := ImageHistory(context.Background(), rec, "nginx:1"); err == nil || len(rec.commands) != 1 {
		t.Fatalf("daemon error=%v commands=%q", err, rec.commands)
	}
}

func TestNerdctlMissingAndPermissionMessages(t *testing.T) {
	if !missingContainerCLI([]byte("sh: 1: nerdctl: not found\n")) {
		t.Fatal("nerdctl's own not-found message was not recognized")
	}
	if !containerPermissionDenied(`failed to dial "/run/containerd/containerd.sock": connect: permission denied`) {
		t.Fatal("containerd's socket refusal was not recognized")
	}
	if containerPermissionDenied("failed to dial \"/run/containerd/containerd.sock\": connection refused") {
		t.Fatal("an unreachable containerd socket is not a permission refusal")
	}
}

func TestNerdctlKubernetesListingUsesNamespaceAndHidesSandboxes(t *testing.T) {
	rec := &scriptedRunner{results: []scriptedResult{{output: "" +
		"a1b2c3d4e5f6|k8s://default/web-0/web|nginx:1.27|Up||shop|web|[]\n" +
		"b1b2c3d4e5f6|k8s://default/web-0|registry.k8s.io/pause:3.9|Up||shop|web|[]\n" +
		"c1b2c3d4e5f6|k8s://prod/api-1/app|api:1|Up||||[]\n"}}}
	engine := &engineRunner{Runner: rec, system: "linux", runtime: RuntimeContainerdK8s, program: "/usr/local/bin/nerdctl"}
	containers, err := Containers(context.Background(), engine)
	if err != nil || len(containers) != 2 {
		t.Fatalf("containers=%+v err=%v", containers, err)
	}
	if containers[0].Name != "k8s://default/web-0/web" || containers[1].Name != "k8s://prod/api-1/app" {
		t.Fatalf("Kubernetes containers = %+v", containers)
	}
	command := unwrapPOSIXShell(t, rec.commands[0])
	if !strings.HasPrefix(command, "/usr/local/bin/nerdctl --namespace k8s.io ps -a --format") {
		t.Fatalf("Kubernetes nerdctl listing command = %s", command)
	}
}
