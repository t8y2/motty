//go:build darwin || windows || linux

package workbench

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/gfx"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/remotetools"
)

func TestRemoteToolsPrototypeHeadlessScreenshots(t *testing.T) {
	dir := os.Getenv("MOTTY_REMOTE_TOOLS_SCREENSHOTS")
	if dir == "" {
		t.Skip("set MOTTY_REMOTE_TOOLS_SCREENSHOTS to generate visual comparison PNGs")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	state, _, _, _ := liveSession(t)
	session, _ := state.sessionByIDPointer(state.activeSessionID)
	state.setLanguage(i18n.Chinese)
	state.setAppearance(appearanceDark)

	containers := []remotetools.Container{
		{ID: "9a4f1b2c8e01", Name: "shop-api", Image: "registry.internal/shop/api:v2.14.3", State: "running", Status: "Up 14 days (healthy)", Ports: "0.0.0.0:8080->8080/tcp, 127.0.0.1:9090->9090/tcp", ComposeProject: "ecommerce-prod", ComposeService: "api"},
		{ID: "3c8e7a1f4b02", Name: "shop-postgres", Image: "postgres:16-alpine", State: "running", Status: "Up 14 days (healthy)", Ports: "127.0.0.1:5432->5432/tcp", ComposeProject: "ecommerce-prod", ComposeService: "postgres"},
		{ID: "7d2b5c9e1a03", Name: "shop-worker-mail", Image: "registry.internal/shop/mailer:v2.14.1", State: "exited", Status: "Exited (137) 3 hours ago", Ports: "", ComposeProject: "ecommerce-prod", ComposeService: "mailer"},
		{ID: "e1f2a3b4c504", Name: "obs-prometheus", Image: "prom/prometheus:v2.54.1", State: "running", Status: "Up 32 days", Ports: "127.0.0.1:9091->9090/tcp", ComposeProject: "observability", ComposeService: "prometheus"},
		{ID: "b6d7e8f9a005", Name: "obs-grafana", Image: "grafana/grafana:11.3.0", State: "running", Status: "Up 32 days", Ports: "0.0.0.0:3000->3000/tcp", ComposeProject: "observability", ComposeService: "grafana"},
		{ID: "f0a1b2c3d406", Name: "nginx-edge", Image: "nginx:1.27-alpine", State: "running", Status: "Up 6 days", Ports: "0.0.0.0:80->80/tcp, 0.0.0.0:443->443/tcp"},
		{ID: "c9d8e7f6a507", Name: "redis-temp-debug", Image: "redis:7.4-alpine", State: "paused", Status: "Up 2 days (Paused)", Ports: "127.0.0.1:6380->6379/tcp"},
		{ID: "a1b2c3d4e508", Name: "migration-job-202611", Image: "registry.internal/shop/api:v2.13.9", State: "exited", Status: "Exited (0) 5 days ago"},
	}
	usages := map[string]remotetools.ContainerUsage{
		"9a4f1b2c8e01": {ID: "9a4f1b2c8e01", CPUPercent: 12.4, MemoryUsed: "418 MiB", MemoryLimit: "2 GiB", MemoryPercent: 20.4, NetIO: "4.21 GB / 1.88 GB", BlockIO: "128 MB / 892 MB", PIDs: "26"},
		"3c8e7a1f4b02": {ID: "3c8e7a1f4b02", CPUPercent: 4.1, MemoryUsed: "612 MiB", MemoryLimit: "4 GiB", MemoryPercent: 14.9, NetIO: "1.90 GB / 3.12 GB", BlockIO: "2.1 GB / 6.4 GB", PIDs: "19"},
		"e1f2a3b4c504": {ID: "e1f2a3b4c504", CPUPercent: 3.6, MemoryUsed: "512 MiB", MemoryLimit: "2 GiB", MemoryPercent: 25.0, NetIO: "8.4 GB / 1.1 GB", BlockIO: "4.8 GB / 18.2 GB", PIDs: "14"},
		"b6d7e8f9a005": {ID: "b6d7e8f9a005", CPUPercent: 1.2, MemoryUsed: "184 MiB", MemoryLimit: "1 GiB", MemoryPercent: 18.0, NetIO: "420 MB / 1.6 GB", BlockIO: "96 MB / 240 MB", PIDs: "12"},
		"f0a1b2c3d406": {ID: "f0a1b2c3d406", CPUPercent: 0.9, MemoryUsed: "36 MiB", MemoryLimit: "512 MiB", MemoryPercent: 7.0, NetIO: "12.4 GB / 14.1 GB", BlockIO: "12 MB / 184 MB", PIDs: "5"},
		"c9d8e7f6a507": {ID: "c9d8e7f6a507", CPUPercent: 0.0, MemoryUsed: "42 MiB", MemoryLimit: "512 MiB", MemoryPercent: 8.2, NetIO: "8 MB / 4 MB", BlockIO: "0 B / 12 MB", PIDs: "6"},
	}
	netRates := map[string]uint64{
		"9a4f1b2c8e01": 12493,   // 12.2 KB/s
		"3c8e7a1f4b02": 1373635, // 1.3 MB/s
		"e1f2a3b4c504": 155136,  // 151.5 KB/s
		"b6d7e8f9a005": 23,      // 23.0 B/s
		"f0a1b2c3d406": 16384,   // 16.0 KB/s
		"c9d8e7f6a507": 8192,    // 8.0 KB/s
	}
	composeProjects := []remotetools.ComposeProject{
		{Name: "ecommerce-prod", Status: "running(2), exited(1)", ConfigFiles: "/srv/ecommerce/docker-compose.yml"},
		{Name: "observability", Status: "running(2)", ConfigFiles: "/srv/observability/compose.yaml"},
	}
	composeGroups := remotetools.BuildComposeGroups(composeProjects, containers)
	images := []remotetools.Resource{
		{Key: "registry.internal/shop/api:v2.14.3", Cells: []string{"registry.internal/shop/api:v2.14.3", "4d1f9b3a2e11", "186 MB", "2 weeks ago"}, InUse: true},
		{Key: "postgres:16-alpine", Cells: []string{"postgres:16-alpine", "88a1c3f90b22", "244 MB", "3 weeks ago"}, InUse: true},
		{Key: "a7c9e1d20011", Cells: []string{"<none>:<none>", "a7c9e1d20011", "412 MB", "9 days ago"}, Dangling: true},
		{Key: "f4b8c2a10022", Cells: []string{"<none>:<none>", "f4b8c2a10022", "230 MB", "18 days ago"}, Dangling: true},
		{Key: "nginx:1.27-alpine", Cells: []string{"nginx:1.27-alpine", "7766554433bb", "47.2 MB", "1 week ago"}},
	}
	procs := []remotetools.Process{
		{PID: 18412, User: "app", CPU: 11.8, Memory: 5.2, Elapsed: "14-03:11", Command: "/app/server --config /etc/shop/prod.yaml", StartIdentity: "18412:1", ContainerID: "9a4f1b2c8e01", ContainerName: "shop-api"},
		{PID: 9021, User: "nobody", CPU: 3.6, Memory: 6.4, Elapsed: "32-08:40", Command: "/bin/prometheus --config.file=/etc/prometheus/prometheus.yml", StartIdentity: "9021:1", ContainerID: "e1f2a3b4c504", ContainerName: "obs-prometheus"},
		{PID: 17901, User: "postgres", CPU: 2.4, Memory: 7.6, Elapsed: "14-03:11", Command: "postgres -c max_connections=200", StartIdentity: "17901:1", ContainerID: "3c8e7a1f4b02", ContainerName: "shop-postgres"},
		{PID: 1142, User: "root", CPU: 1.9, Memory: 2.1, Elapsed: "48-12:04", Command: "/usr/bin/dockerd -H fd:// --containerd=/run/containerd/containerd.sock", StartIdentity: "1142:1"},
		{PID: 892, User: "root", CPU: 0.8, Memory: 1.4, Elapsed: "48-12:05", Command: "/usr/bin/containerd", StartIdentity: "892:1"},
		{PID: 34210, User: "deploy", CPU: 0.3, Memory: 0.2, Elapsed: "01:24:12", Command: "sshd: deploy@pts/2", StartIdentity: "34210:1"},
	}

	makeWindow := func(mode remoteToolsMode, tab remoteTab) *remoteToolsWindow {
		ctx, cancel := context.WithCancel(context.Background())
		w := &remoteToolsWindow{owner: state, connection: session.conn, mode: mode, ctx: ctx, cancel: cancel}
		w.session = *session
		w.session.Title = "prod-app-01"
		w.session.Address = "10.0.4.12:22"
		w.ui.language, w.ui.messages = state.language, state.messages
		w.ui.appearance, w.ui.pal, w.ui.theme = state.appearance, state.pal, state.theme
		w.ui.modal, w.ui.activeSessionID, w.ui.remoteWindow = modalRemoteTools, session.ID, w
		w.ui.remote = remoteToolsView{
			session:            session.ID,
			title:              w.session.Title,
			mode:               mode,
			tab:                tab,
			runtime:            remotetools.RuntimeDocker,
			runtimeKnown:       true,
			hasContainerEngine: true,
			collectedAt:        time.Now(),
			containers:         containers,
			containerUsage:     usages,
			netRate:            netRates,
			compose:            composeProjects,
			composeGroups:      composeGroups,
			resources:          images,
			procs:              procs,
			containerGroupMode: true,
			composeExpanded:    map[string]bool{"ecommerce-prod": true},
			groupExpanded:      map[string]bool{"ecommerce-prod": true, "observability": true},
			checkedKeys:        map[string]bool{},
		}
		w.ui.remote.tabCache[remoteContainers] = remoteTabCache{attempted: true, containers: containers, containerUsage: usages, collectedAt: time.Now()}
		w.ui.remote.tabCache[remoteCompose] = remoteTabCache{attempted: true, compose: composeProjects, composeGroups: composeGroups, containers: containers, containerUsage: usages, collectedAt: time.Now()}
		w.ui.remote.tabCache[remoteImages] = remoteTabCache{attempted: true, resources: images, collectedAt: time.Now()}
		w.ui.updateRemoteSnapshotStatus()
		w.ui.rebuildRemoteRows()
		return w
	}

	snap := func(w *remoteToolsWindow, name string) {
		cfg := w.config()
		cfg.Width, cfg.Height = 1180, 740
		view, err := headless.Open(cfg, nil, headless.Options{Scale: 1.5})
		if err != nil {
			t.Fatalf("%s: headless.Open: %v", name, err)
		}
		defer view.Close()
		_ = view.Rest()
		if err := view.Screenshot(filepath.Join(dir, name)); err != nil {
			t.Fatalf("%s: Screenshot: %v", name, err)
		}
	}

	// 1. Containers grouped + default footer
	w1 := makeWindow(remoteModeContainers, remoteContainers)
	snap(w1, "01-containers-grouped.png")

	// 2. Containers with batch selection bar
	w1b := makeWindow(remoteModeContainers, remoteContainers)
	w1b.ui.remote.checkedKeys["9a4f1b2c8e01"] = true
	w1b.ui.remote.checkedKeys["3c8e7a1f4b02"] = true
	snap(w1b, "02-containers-batch.png")

	// 3. Compose tree view
	w2 := makeWindow(remoteModeContainers, remoteCompose)
	snap(w2, "03-compose-tree.png")

	// 4. Images tab with dangling warning pills
	w3 := makeWindow(remoteModeContainers, remoteImages)
	snap(w3, "04-images-dangling.png")

	// 5. Processes window with host/container badges
	w4 := makeWindow(remoteModeProcesses, remoteProcesses)
	snap(w4, "05-processes-window.png")

	// 6. Container Details modal (Overview with 4 metric cards)
	w5 := makeWindow(remoteModeContainers, remoteContainers)
	w5.ui.remote.checkedKeys = map[string]bool{}
	w5.ui.remote.containerDetails = remoteContainerDetails{
		open:          true,
		container:     containers[0],
		tab:           hitRemoteContainerDetailsOverview,
		usage:         usages["9a4f1b2c8e01"],
		usageKnown:    true,
		inspectLoaded: true,
		inspect: remotetools.ContainerDetails{
			Created:       time.Date(2026, 11, 19, 9, 14, 22, 0, time.UTC),
			Command:       "/app/server --config /etc/shop/prod.yaml",
			ImageID:       "sha256:4d1f9b3a2e11",
			RestartPolicy: "unless-stopped",
			Ports:         []string{"0.0.0.0:8080->8080/tcp", "127.0.0.1:9090->9090/tcp"},
			Networks:      []remotetools.ContainerNetwork{{Name: "ecommerce-prod_default", Address: "172.20.0.5"}},
			Mounts:        []remotetools.ContainerMount{{Type: "bind", Source: "/srv/ecommerce/config", Destination: "/etc/shop", ReadOnly: true}},
		},
	}
	snap(w5, "06-container-details.png")

	// 7. Disk Usage & Prune modal (4 metric cards + 2-col category cards + phrase gate)
	w6 := makeWindow(remoteModeContainers, remoteContainers)
	w6.ui.remote.diskUsage = remoteDiskUsageDialog{
		open:     true,
		selected: remotetools.PruneUnusedImages,
		rows: []remotetools.DiskUsageRow{
			{Type: "Images", TotalCount: "8", Active: "5", Size: "1.99 GB", Reclaimable: "826 MB (41%)"},
			{Type: "Containers", TotalCount: "8", Active: "5", Size: "348 MB", Reclaimable: "112 MB (32%)"},
			{Type: "Local Volumes", TotalCount: "5", Active: "4", Size: "11.68 GB", Reclaimable: "84 MB (0%)"},
			{Type: "Build Cache", TotalCount: "24", Active: "0", Size: "2.14 GB", Reclaimable: "1.62 GB (75%)"},
		},
	}
	snap(w6, "07-disk-prune-modal.png")

	// 8. Container Details -> Processes (docker top) structured table
	w7 := makeWindow(remoteModeContainers, remoteContainers)
	w7.ui.remote.containerDetails = remoteContainerDetails{
		open:            true,
		container:       containers[0],
		tab:             hitRemoteContainerDetailsProcesses,
		processesLoaded: true,
		processes: []remotetools.ContainerProcess{
			{PID: 1816740, User: "message+", CPU: "13.5", Memory: "5.8", Elapsed: "5-05:24:33", Command: "java -XX:+UseZGC -XX:MaxRAMPercentage=75.0 -Djava.security.egd=file:/dev/./urandom -jar /app/synergy-im-server.jar"},
			{PID: 1816812, User: "message+", CPU: "0.4", Memory: "0.6", Elapsed: "5-05:24:30", Command: "/app/worker --queue=orders --concurrency=4"},
			{PID: 1816901, User: "message+", CPU: "0.1", Memory: "0.2", Elapsed: "00:12:04", Command: "healthcheck --interval=30s --timeout=5s"},
		},
	}
	snap(w7, "08-container-processes.png")

	// 9. Compose YAML viewer with gutter & syntax highlighting
	w8 := makeWindow(remoteModeContainers, remoteCompose)
	w8.ui.remote.composeConfig = remoteComposeConfigDialog{
		open:    true,
		project: "ecommerce-prod",
		path:    "/srv/ecommerce/docker-compose.yml",
		content: "# Production stack\nname: ecommerce-prod\nservices:\n  api:\n    image: registry.internal/shop/api:v2.14.3\n    restart: unless-stopped\n    ports:\n      - \"8080:8080\"\n      - \"127.0.0.1:9090:9090\"\n    depends_on:\n      - postgres\n    volumes:\n      - /srv/ecommerce/config:/etc/shop:ro\n      - shop_uploads:/var/lib/shop/uploads\n\n  postgres:\n    image: postgres:16-alpine\n    restart: unless-stopped\n    volumes:\n      - shop_pgdata:/var/lib/postgresql/data\n\nvolumes:\n  shop_pgdata:\n  shop_uploads:\n",
	}
	snap(w8, "09-compose-yaml.png")

	// 10. Image Layer History structured table + command preview
	w9 := makeWindow(remoteModeContainers, remoteImages)
	w9.ui.remote.imageHistory = remoteImageHistoryDialog{
		open:  true,
		image: "synergy-im/server:0.1.0",
		layers: []remotetools.ImageHistoryLayer{
			{ID: "7a4924ca84dc", Size: "0B", CreatedSince: "5 days ago", CreatedBy: `ENTRYPOINT ["java" "-XX:+UseZGC" "-XX:MaxRAMPercentage=75.0" "-Djava.security.egd=file:/dev/./urandom" "-jar" "/app/synergy-im-server.jar"]`},
			{ID: "<missing>", Size: "0B", CreatedSince: "5 days ago", CreatedBy: `HEALTHCHECK &{["CMD-SHELL" "curl -fsS http://127.0.0.1:8080/actuator/health || exit 1"] "15s" "5s" "30s" "0s"}`},
			{ID: "<missing>", Size: "0B", CreatedSince: "5 days ago", CreatedBy: "EXPOSE map[8080/tcp:{}]"},
			{ID: "<missing>", Size: "0B", CreatedSince: "5 days ago", CreatedBy: "USER synergy"},
			{ID: "<missing>", Size: "68MB", CreatedSince: "5 days ago", CreatedBy: "COPY synergy-bootstrap/target/synergy-im-server.jar /app/synergy-im-server.jar # buildkit"},
			{ID: "<missing>", Size: "0B", CreatedSince: "5 days ago", CreatedBy: "WORKDIR /app"},
			{ID: "<missing>", Size: "1.61MB", CreatedSince: "5 days ago", CreatedBy: "RUN /bin/sh -c apk add --no-cache curl tzdata && cp /usr/share/zoneinfo/Asia/Shanghai /etc/localtime && addgroup -S synergy && adduser -S synergy -G synergy # buildkit"},
			{ID: "<missing>", Size: "165MB", CreatedSince: "13 days ago", CreatedBy: "RUN /bin/sh -c set -eux; ARCH=\"$(apk --print-arch)\"; wget -O /tmp/openjdk.tar.gz https://github.com/adoptium/temurin21-binaries/releases/download/jdk-21.0.13.1/OpenJDK21U-jre.tar.gz # buildkit"},
			{ID: "<missing>", Size: "0B", CreatedSince: "13 days ago", CreatedBy: "ENV JAVA_VERSION=jdk-21.0.13.1+2"},
		},
	}
	w9.ui.remote.imageHistory.list.Select(7)
	snap(w9, "10-image-history.png")

	// 11. Process Details redesigned modal
	w10 := makeWindow(remoteModeProcesses, remoteProcesses)
	proc := remotetools.Process{
		PID:           4001,
		ParentPID:     1,
		User:          "transmi+",
		State:         "S",
		CPU:           0.3,
		Memory:        0.2,
		ResidentBytes: 22500 * 1024,
		VirtualBytes:  241400 * 1024,
		Elapsed:       "70-08:29:29",
		Command:       "/vol1/@appcenter/transmission/bin/transmission-daemon --config-dir /vol1/@appdata/transmission --pid-file /vol1/@appdata/transmission/transmission.pid --logfile /vol1/@appdata/transmission/transmission.log",
		StartIdentity: "4001:1",
	}
	w10.ui.remote.processDetails = remoteProcessDetails{
		open:          true,
		process:       proc,
		tab:           hitRemoteProcessDetailsCommand,
		collectedAt:   time.Now(),
		commandValue:  proc.Command,
		commandLoaded: true,
	}
	snap(w10, "11-process-details.png")

	// 12. Narrow Processes window (920x660) confirming single-row top bar
	w11 := makeWindow(remoteModeProcesses, remoteProcesses)
	cfg11 := w11.config()
	cfg11.Width, cfg11.Height = 920, 660
	view11, err := headless.Open(cfg11, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatalf("12-processes-narrow: %v", err)
	}
	_ = view11.Rest()
	if err := view11.Screenshot(filepath.Join(dir, "12-processes-narrow.png")); err != nil {
		t.Fatalf("12-processes-narrow: %v", err)
	}
	view11.Close()

	// 13. Light Mode: Podman icon in titlebar + hover tooltip on row icon button + visible dark window controls
	state.setAppearance(appearanceLight)
	w12 := makeWindow(remoteModeContainers, remoteContainers)
	w12.ui.remote.runtime = remotetools.RuntimePodman
	cfg12 := w12.config()
	cfg12.Width, cfg12.Height = 1180, 740
	view12, err := headless.Open(cfg12, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatalf("13-podman-light-tooltip: %v", err)
	}
	_ = view12.Rest()
	for _, h := range view12.Snapshot().Hits {
		if h.Role == gfx.RoleButton && h.Label == w12.ui.messages.Tools.RemoteEnterShell {
			_ = view12.Driver().Move(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2)
			_ = view12.Wait(600 * time.Millisecond)
			break
		}
	}
	if err := view12.Screenshot(filepath.Join(dir, "13-podman-light-tooltip.png")); err != nil {
		t.Fatalf("13-podman-light-tooltip: %v", err)
	}
	view12.Close()

	// 14. Light Mode: Refined Sudo Privilege Dialog (clean title, lock field, shield note, concise confirm button)
	w13 := makeWindow(remoteModeContainers, remoteContainers)
	w13.ui.sudoSFTP = sudoSFTPDialog{sessionID: session.ID, commands: true}
	w13.ui.modal = modalSudoSFTP
	snap(w13, "14-sudo-dialog-light.png")

	// 15. Light Mode: Container table right-click context menu with icons
	w14 := makeWindow(remoteModeContainers, remoteContainers)
	w14.ui.remote.containerGroupMode = false
	w14.ui.rebuildRemoteRows()
	cfg14 := w14.config()
	cfg14.Width, cfg14.Height = 1180, 740
	view14, err := headless.Open(cfg14, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatalf("15-container-context-menu-light: %v", err)
	}
	_ = view14.Rest()
	row0ID := w14.ui.remote.lists[remoteContainers].RowID(0)
	for _, h := range view14.Snapshot().Hits {
		if h.ID == row0ID {
			rx, ry := h.Bounds.X+220, h.Bounds.Y+h.Bounds.Height/2
			_ = view14.RightClick(rx, ry)
			_ = view14.Rest()
			break
		}
	}
	if err := view14.Screenshot(filepath.Join(dir, "15-container-context-menu-light.png")); err != nil {
		t.Fatalf("15-container-context-menu-light: %v", err)
	}
	view14.Close()

	// 16. Light Mode: Compose view with icon-only Expand All / Collapse All + hover tooltip
	w15 := makeWindow(remoteModeContainers, remoteCompose)
	cfg15 := w15.config()
	cfg15.Width, cfg15.Height = 1180, 740
	view15, err := headless.Open(cfg15, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatalf("16-compose-icons-light: %v", err)
	}
	_ = view15.Rest()
	for _, h := range view15.Snapshot().Hits {
		if h.ID == hitRemoteComposeExpandAll {
			_ = view15.Driver().Move(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2)
			_ = view15.Wait(600 * time.Millisecond)
			break
		}
	}
	if err := view15.Screenshot(filepath.Join(dir, "16-compose-icons-light.png")); err != nil {
		t.Fatalf("16-compose-icons-light: %v", err)
	}
	view15.Close()

	// 17. Light Mode: Processes window with icon-only Details / Terminate / Force Kill + hover tooltip
	w16 := makeWindow(remoteModeProcesses, remoteProcesses)
	cfg16 := w16.config()
	cfg16.Width, cfg16.Height = 1180, 740
	view16, err := headless.Open(cfg16, nil, headless.Options{Scale: 1.5})
	if err != nil {
		t.Fatalf("17-processes-icons-tooltip-light: %v", err)
	}
	_ = view16.Rest()
	for _, h := range view16.Snapshot().Hits {
		if h.Role == gfx.RoleButton && h.Label == w16.ui.messages.Tools.RemoteForceKill {
			_ = view16.Driver().Move(h.Bounds.X+h.Bounds.Width/2, h.Bounds.Y+h.Bounds.Height/2)
			_ = view16.Wait(600 * time.Millisecond)
			break
		}
	}
	if err := view16.Screenshot(filepath.Join(dir, "17-processes-icons-tooltip-light.png")); err != nil {
		t.Fatalf("17-processes-icons-tooltip-light: %v", err)
	}
	view16.Close()
}
