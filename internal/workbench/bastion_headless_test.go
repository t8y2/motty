//go:build darwin || windows || linux

package workbench

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/vivaui/viva/app"
	"github.com/vivaui/viva/headless"
	"motty/internal/i18n"
	"motty/internal/monitoring"
	"motty/internal/remotestats"
	"motty/internal/sshconn"
)

func TestBastionStatesHeadlessScreenshots(t *testing.T) {
	dir := os.Getenv("MOTTY_BASTION_SCREENSHOTS")
	if dir == "" {
		t.Skip("set MOTTY_BASTION_SCREENSHOTS to generate bastion UI state screenshots")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1 & 2: Main Workbench + Resource Monitor sidebar (Interactive-Only vs Exec-Refused with Retry)
	{
		state, _, fake, shell := liveSession(t)
		state.setLanguage(i18n.Chinese)
		state.setAppearance(appearanceDark)

		session, _ := state.sessionByIDPointer(state.activeSessionID)
		session.Title = "jumpserver-prod"
		session.Address = "ops@10.103.1.20:2222"
		session.host.Label = "jumpserver-prod"
		session.host.Address = "10.103.1.20"
		session.host.Port = 2222
		session.host.User = "ops"
		session.serverVersion = "SSH-2.0-JumpServer"

		shell.say("\r\n\x1b[1;32m  ops, 欢迎使用 JumpServer 开源堡垒机系统\x1b[0m\r\n\r\n" +
			"  1) 输入 \x1b[32m部分IP，主机名，备注\x1b[0m 进行搜索登录(如果唯一).\r\n" +
			"  2) 输入 \x1b[32m/\x1b[0m + \x1b[32mIP，主机名，备注\x1b[0m 进行搜索，如：/192.168.\r\n" +
			"  3) 输入 \x1b[32mp\x1b[0m 显示您有权限的资产. 输入 \x1b[32mg\x1b[0m 显示您有权限的节点.\r\n" +
			"  4) 输入 \x1b[32mh\x1b[0m 显示帮助. 输入 \x1b[32mq\x1b[0m 退出.\r\n\r\n" +
			"Opt> 10.0.4.12\r\n" +
			"Connecting to prod-app-01 (10.0.4.12) ...\r\n" +
			"\x1b[1;34m[ops@prod-app-01 ~]$\x1b[0m ")
		state.Wake()

		// Screenshot 1: Interactive-Only host (no Retry button, zero exec channels)
		session.host.InteractiveOnly = true
		state.Click(hitRemoteStats)
		state.Wake()

		view1, err := headless.Open(state.WindowConfig(app.Config{
			Title: "Motty", Width: 1320, Height: 820, Tree: Tree(), Paint: state.Paint,
			OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll, OnResize: state.Resize,
		}), nil, headless.Options{Scale: 1.5})
		if err != nil {
			t.Fatal(err)
		}
		_ = view1.Rest()
		if err := view1.Screenshot(filepath.Join(dir, "01-monitor-bastion-interactive-only.png")); err != nil {
			view1.Close()
			t.Fatal(err)
		}
		view1.Close()

		// Screenshot 2: Gateway refused/intercepted exec (shows guidance + Retry button)
		state.stopRemoteStats(session)
		session.host.InteractiveOnly = false
		fake.streamCommand = streamReadings("Welcome to JumpServer\n", "Opt> \n")
		fake.runCommand = func(context.Context, string, int) ([]byte, error) {
			return []byte("Welcome to JumpServer\nOpt> "), nil
		}
		state.showMonitor()
		waitRemoteStats(t, state, func(v *remoteStatsView) bool {
			return v.state == remoteStatsCommandRefused && v.worker == nil
		})

		view2, err := headless.Open(state.WindowConfig(app.Config{
			Title: "Motty", Width: 1320, Height: 820, Tree: Tree(), Paint: state.Paint,
			OnPointer: state.Pointer, OnKey: state.Key, OnScroll: state.Scroll, OnResize: state.Resize,
		}), nil, headless.Options{Scale: 1.5})
		if err != nil {
			t.Fatal(err)
		}
		_ = view2.Rest()
		if err := view2.Screenshot(filepath.Join(dir, "02-monitor-bastion-exec-refused.png")); err != nil {
			view2.Close()
			t.Fatal(err)
		}
		view2.Close()
	}

	// 3 & 4: Standalone Container Management & Process Management windows on JumpServer bastion
	{
		state, _, _, _ := liveSession(t)
		state.setLanguage(i18n.Chinese)
		state.setAppearance(appearanceDark)
		session, _ := state.sessionByIDPointer(state.activeSessionID)
		session.Title = "jumpserver-prod"
		session.Address = "10.103.1.20:2222"
		session.serverVersion = "SSH-2.0-JumpServer"
		session.host.InteractiveOnly = true

		snapTools := func(mode remoteToolsMode, tab remoteTab, filename string) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			w := &remoteToolsWindow{owner: state, connection: session.conn, mode: mode, ctx: ctx, cancel: cancel}
			w.session = *session
			w.ui.language, w.ui.messages = state.language, state.messages
			w.ui.appearance, w.ui.pal, w.ui.theme = state.appearance, state.pal, state.theme
			w.ui.modal, w.ui.activeSessionID, w.ui.remoteWindow = modalRemoteTools, session.ID, w
			w.ui.remote = remoteToolsView{
				session:     session.ID,
				title:       w.session.Title,
				mode:        mode,
				tab:         tab,
				checkedKeys: map[string]bool{},
			}
			w.ui.refreshRemoteTools()
			w.ui.rebuildRemoteRows()

			cfg := w.config()
			cfg.Width, cfg.Height = 1140, 680
			view, err := headless.Open(cfg, nil, headless.Options{Scale: 1.5})
			if err != nil {
				t.Fatalf("%s: %v", filename, err)
			}
			defer view.Close()
			_ = view.Rest()
			if err := view.Screenshot(filepath.Join(dir, filename)); err != nil {
				t.Fatalf("%s: %v", filename, err)
			}
		}

		snapTools(remoteModeContainers, remoteContainers, "03-containers-window-bastion-refused.png")
		snapTools(remoteModeProcesses, remoteProcesses, "04-processes-window-bastion-refused.png")
	}

	// 5: Monitor Dashboard + Host Picker Modal filtering out InteractiveOnly bastion hosts
	{
		s, _, _ := dashboardTestState(t)
		s.hosts = []Host{
			{ID: 1, CatalogID: "host-app-01", Label: "prod-app-01 (跳板机直达)", Address: "10.0.4.12", Port: 22, User: "ops", Protocol: protocolSSH, System: sshconn.SystemUbuntu},
			{ID: 2, CatalogID: "host-db-01", Label: "prod-db-01 (直连)", Address: "10.0.4.25", Port: 22, User: "postgres", Protocol: protocolSSH, System: sshconn.SystemDebian},
			{ID: 3, CatalogID: "host-bastion", Label: "jumpserver-prod (堡垒机-仅交互)", Address: "10.103.1.20", Port: 2222, User: "ops", Protocol: protocolSSH, InteractiveOnly: true},
		}
		s.visible = []int{0, 1, 2}
		s.setLanguage(i18n.Chinese)
		s.setAppearance(appearanceDark)

		id := createDashboard(t, s, "生产集群监控")
		p := s.dashboardPanel()
		p.Hosts = []string{"host-app-01", "host-db-01"}
		s.dashboard.running = map[string]bool{id: true}
		s.dashboard.engine.Set(*p, true)
		start := time.Now().Add(-time.Minute)
		for n := 0; n <= 12; n++ {
			at := start.Add(time.Duration(n) * 5 * time.Second)
			s.dashboard.engine.Publish("host-app-01", at, remotestats.Sample{CPUPercent: float64(34 + (n*3)%15), MemoryTotalBytes: 16 << 30, MemoryUsedBytes: 9 << 30, ReceiveBytesPerSecond: 185000, SendBytesPerSecond: 92000})
			s.dashboard.engine.Publish("host-db-01", at, remotestats.Sample{CPUPercent: float64(18 + (n*2)%9), MemoryTotalBytes: 32 << 30, MemoryUsedBytes: 21 << 30, ReceiveBytesPerSecond: 64000, SendBytesPerSecond: 128000})
		}
		s.setActiveSection(sectionDashboard)
		s.openDashboardEditor(true)

		view5, err := headless.Open(s.WindowConfig(app.Config{
			Title: "Motty", Width: 1320, Height: 820, Tree: Tree(), Paint: s.Paint,
			OnPointer: s.Pointer, OnKey: s.Key, OnShortcut: s.Shortcut, OnScroll: s.Scroll, OnResize: s.Resize,
		}), nil, headless.Options{Scale: 1.5})
		if err != nil {
			t.Fatal(err)
		}
		_ = view5.Rest()
		if err := view5.Screenshot(filepath.Join(dir, "05-dashboard-host-picker-filtered.png")); err != nil {
			view5.Close()
			t.Fatal(err)
		}
		view5.Close()

		// Screenshot 6: Dashboard live view when an unconfigured JumpServer host was added and marked Unsupported upon exec refusal
		s.closeModal()
		s.hosts[2].InteractiveOnly = false
		s.hosts[2].Label = "jumpserver-gateway"
		p.Hosts = []string{"host-app-01", "host-db-01", "host-bastion"}
		s.dashboard.engine.Set(*p, true)
		s.dashboard.engine.SetStatus("host-bastion", monitoring.Unsupported)

		view6, err := headless.Open(s.WindowConfig(app.Config{
			Title: "Motty", Width: 1320, Height: 820, Tree: Tree(), Paint: s.Paint,
			OnPointer: s.Pointer, OnKey: s.Key, OnShortcut: s.Shortcut, OnScroll: s.Scroll, OnResize: s.Resize,
		}), nil, headless.Options{Scale: 1.5})
		if err != nil {
			t.Fatal(err)
		}
		_ = view6.Rest()
		if err := view6.Screenshot(filepath.Join(dir, "06-dashboard-gateway-refused-row.png")); err != nil {
			view6.Close()
			t.Fatal(err)
		}
		view6.Close()
	}
}
