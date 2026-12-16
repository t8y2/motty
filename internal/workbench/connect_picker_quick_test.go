package workbench

import (
	"testing"

	"github.com/vivaui/viva/gfx"
)

func connectPickerVisibleEntries(state *State) []commandPaletteEntry {
	entries := make([]commandPaletteEntry, 0, len(state.commandPalette.visible))
	for _, index := range state.commandPalette.visible {
		entries = append(entries, state.commandPalette.entries[index])
	}
	return entries
}

func TestConnectPickerQuickConnectBareAddressProtocolsAndPorts(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil

	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")

	got := connectPickerVisibleEntries(state)
	if len(got) != 4 {
		t.Fatalf("裸 IP 候选项数量 = %d，期望 4", len(got))
	}
	want := []struct {
		detail   string
		protocol hostProtocol
		port     uint16
	}{
		{"SSH", protocolSSH, defaultPort},
		{"TELNET", protocolTelnet, defaultTelnetPort},
		{"RDP", protocolRDP, defaultRDPPort},
		{"VNC", protocolVNC, defaultVNCPort},
	}
	for i, w := range want {
		if got[i].quickConnect == nil {
			t.Fatalf("第 %d 项应为临时连接候选项", i)
		}
		if got[i].detail != w.detail {
			t.Fatalf("第 %d 项协议标签 = %q，期望 %q", i, got[i].detail, w.detail)
		}
		if got[i].quickConnect.protocol != w.protocol || got[i].quickConnect.port != w.port {
			t.Fatalf("第 %d 项连接目标 = (%v, %d)，期望 (%v, %d)",
				i, got[i].quickConnect.protocol, got[i].quickConnect.port, w.protocol, w.port)
		}
		if !got[i].quickConnect.explicitProtocol {
			t.Fatalf("第 %d 项应标记 explicitProtocol=true，避免误连其他协议已保存主机", i)
		}
	}
	if state.commandPalette.selected != 0 {
		t.Fatalf("无已有匹配时默认选中索引 = %d，期望 0", state.commandPalette.selected)
	}
}

func TestConnectPickerQuickConnectDefaultPortPromotesProtocol(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.openConnectPicker()

	cases := []struct {
		query     string
		wantOrder []string
		wantPort  uint16
	}{
		{"192.168.3.222:3389", []string{"RDP", "SSH", "TELNET", "VNC"}, 3389},
		{"192.168.3.222:5900", []string{"VNC", "SSH", "TELNET", "RDP"}, 5900},
		{"192.168.3.222:23", []string{"TELNET", "SSH", "RDP", "VNC"}, 23},
		{"192.168.3.222:2222", []string{"SSH", "TELNET", "RDP", "VNC"}, 2222},
	}
	for _, tc := range cases {
		setCommandPaletteQuery(state, tc.query)
		got := connectPickerVisibleEntries(state)
		if len(got) != len(tc.wantOrder) {
			t.Fatalf("查询 %q 候选项数 = %d，期望 %d", tc.query, len(got), len(tc.wantOrder))
		}
		for i, wantDetail := range tc.wantOrder {
			if got[i].detail != wantDetail {
				t.Fatalf("查询 %q 第 %d 项协议 = %q，期望 %q", tc.query, i, got[i].detail, wantDetail)
			}
			if got[i].quickConnect.port != tc.wantPort {
				t.Fatalf("查询 %q 第 %d 项端口 = %d，期望 %d", tc.query, i, got[i].quickConnect.port, tc.wantPort)
			}
		}
	}
}

func TestConnectPickerQuickConnectExplicitProtocolShowsSingleEntry(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil
	state.openConnectPicker()

	cases := []struct {
		query      string
		wantDetail string
		wantProto  hostProtocol
		wantPort   uint16
		wantFiles  bool
	}{
		{"telnet 192.168.3.222", "TELNET", protocolTelnet, defaultTelnetPort, false},
		{"vnc://192.168.3.222", "VNC", protocolVNC, defaultVNCPort, false},
		{"rdp://admin@192.168.3.222", "RDP", protocolRDP, defaultRDPPort, false},
		{"sftp://root@192.168.3.222:2222", "SFTP", protocolSSH, 2222, true},
	}
	for _, tc := range cases {
		setCommandPaletteQuery(state, tc.query)
		got := connectPickerVisibleEntries(state)
		if len(got) != 1 {
			t.Fatalf("显式协议 %q 候选项数 = %d，期望 1", tc.query, len(got))
		}
		entry := got[0]
		if entry.quickConnect == nil || entry.detail != tc.wantDetail {
			t.Fatalf("显式协议 %q 标签 = %q，期望 %q", tc.query, entry.detail, tc.wantDetail)
		}
		if entry.quickConnect.protocol != tc.wantProto || entry.quickConnect.port != tc.wantPort || entry.quickConnect.files != tc.wantFiles {
			t.Fatalf("显式协议 %q 解析结果不符: %+v", tc.query, *entry.quickConnect)
		}
	}
}

func TestConnectPickerQuickConnectSmartAppendAvoidsNoise(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "prod-api", Address: "192.168.3.10", User: "root", Port: 22, Protocol: protocolSSH},
	}
	state.hosts[0].finish()
	state.hostGroups = nil
	state.openConnectPicker()

	// 普通搜索词命中已保存主机时，不追加临时连接项。
	setCommandPaletteQuery(state, "prod")
	got := connectPickerVisibleEntries(state)
	if len(got) != 1 || got[0].quickConnect != nil {
		t.Fatalf("搜索普通词 prod 应仅返回已保存主机，实际返回 %d 项", len(got))
	}

	// 明显像地址且命中已保存主机时，已保存主机在前，4 条临时连接项追加在后。
	setCommandPaletteQuery(state, "192.168.3.10")
	got = connectPickerVisibleEntries(state)
	if len(got) != 5 {
		t.Fatalf("搜索 192.168.3.10 应返回 1 个已保存主机 + 4 个临时连接项，实际 %d 项", len(got))
	}
	if got[0].quickConnect != nil || got[0].target != hitConnectPickList.At(1) {
		t.Fatalf("首项应为已保存主机，实际 %+v", got[0])
	}
	for i := 1; i < 5; i++ {
		if got[i].quickConnect == nil {
			t.Fatalf("第 %d 项应为临时连接候选项", i)
		}
	}

	// 单段主机名且无任何已有匹配时，自动展示 4 条临时连接项。
	setCommandPaletteQuery(state, "nas")
	got = connectPickerVisibleEntries(state)
	if len(got) != 4 || got[0].quickConnect == nil {
		t.Fatalf("无匹配单段主机名 nas 应返回 4 个临时连接项，实际 %d 项", len(got))
	}
}

func TestConnectPickerQuickConnectKeyboardSelectAndDial(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = []Host{
		{ID: 1, Label: "ssh-box", Address: "192.168.3.10", User: "root", Port: 22, Protocol: protocolSSH},
	}
	state.hosts[0].finish()
	state.hostGroups = nil
	state.openConnectPicker()

	setCommandPaletteQuery(state, "192.168.3.10")
	// 列表顺序：[0]=已保存 SSH 主机, [1]=SSH 临时连接, [2]=TELNET 临时连接, [3]=RDP, [4]=VNC
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	if state.commandPalette.selected != 2 {
		t.Fatalf("按两次下键后选中索引 = %d，期望 2 (TELNET)", state.commandPalette.selected)
	}
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})

	if state.modal != modalNone {
		t.Fatalf("确认临时连接后应关闭选择器，当前 modal=%v", state.modal)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("应建立 1 个会话，实际 %d 个", len(state.sessions))
	}
	if state.sessions[0].host.Protocol != protocolTelnet || state.sessions[0].host.Port != defaultTelnetPort {
		t.Fatalf("选中 TELNET 应建立 Telnet:23 临时会话，实际协议=%v 端口=%d",
			state.sessions[0].host.Protocol, state.sessions[0].host.Port)
	}

	// 验证未带用户名的裸地址选中 RDP 时弹出 ErrRDPUser 警告。
	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")
	// 列表顺序：[0]=SSH, [1]=TELNET, [2]=RDP, [3]=VNC
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyDown, Target: hitCommandPaletteSearch})
	state.Key(gfx.KeyEvent{Key: gfx.KeyEnter, Target: hitCommandPaletteSearch})
	if state.status != state.messages.Desktop.ErrRDPUser {
		t.Fatalf("裸地址选 RDP 应弹出 ErrRDPUser 提示，实际 status=%q", state.status)
	}
	if len(state.sessions) != 1 {
		t.Fatalf("缺用户名选 RDP 不应创建新会话，实际会话数=%d", len(state.sessions))
	}
}

func TestConnectPickerQuickConnectRecentAndWorkspacesViews(t *testing.T) {
	_, options := newWorld(t)
	state := newTestState(t, options)
	state.hosts = nil

	// 最近连接视图下应同样支持临时连接候选项。
	state.recentConnectSort = true
	state.openConnectPicker()
	setCommandPaletteQuery(state, "192.168.3.222")
	got := connectPickerVisibleEntries(state)
	if len(got) != 4 || got[0].quickConnect == nil {
		t.Fatalf("最近连接视图下应返回 4 条临时连接项，实际 %d 项", len(got))
	}

	// 工作区视图下不应展示临时连接候选项。
	state.commandPalette.workspaces = true
	state.rebuildCommandPalette()
	setCommandPaletteQuery(state, "192.168.3.222")
	got = connectPickerVisibleEntries(state)
	for _, entry := range got {
		if entry.quickConnect != nil {
			t.Fatalf("工作区视图下不应出现临时连接候选项")
		}
	}
}
