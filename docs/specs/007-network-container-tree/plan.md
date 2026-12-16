# 网络标签页「网络 → 容器」树形展开 实现方案

**目标：** 网络页新增可折叠树：父行是网络（行为与今天一致），展开后列出该网络下的容器实例（名称、状态、IPv4/IPv6、MAC、端口、镜像、Compose 服务）。

**Status：已实现。** 读取层 `internal/remotetools/container_groups.go`；视图与行构建 `internal/workbench/remote_tools.go`、`remote_tools_groups.go`；绘制 `remote_tools_visual.go`；用例 `container_groups_test.go`、`remote_tools_groups_test.go`。

**已扩展到镜像（同一套「资源 → 容器」树）：**

- `remoteRowResourceGroup` / `remoteRowContainerChild` 由网络页与镜像页共用，父行 key 仍是资源 key，展开态按 `resourceGroupKey(tab, key)` 分开记忆。
- 后端：`BuildImageGroups`（用 `docker ps` 的镜像引用匹配，未打标签的镜像按 ID 前缀匹配）。
- 子行：镜像页显示「名称/状态/短 ID/端口/镜像」，网络页保持「名称/状态/IP/MAC/镜像/端口」。
- 镜像页新增「展开全部/折叠全部」按钮；排序仍只排父级，镜像的大小、时间、是否在用沿用数值解析。
- 卷页不建树：上游已实现「使用容器」列（`addVolumeUsers`），卷行按普通资源行展示。
- 另：会话 tab 悬停的连接行改为「协议 + 地址」（与主机列表一致），缓存键加入协议。

**架构：** 复用 Compose 页已有的树机制（`remoteRow.expanded/isLastChild`、`hitRemoteRowExpand`、`paintRemoteTreeBranch`、`RemoteComposeExpandAll/CollapseAll` 同款按钮），把成员数据从**已经在跑的** `docker network inspect` 里取出来，再与 `docker ps -a` 的结果做一次内存 join。无新表、无新协议、无持久化变更。

**Spec：** `docs/specs/007-network-container-tree/spec.md`

**Tech Stack：** Go 1.26、Viva UI（`ui.List` / `gfx.Canvas` 行绘制插槽）、`-tags vivahead` 无头测试。

## 可行性结论

**可行，改动集中在一个读取函数、一个标签页分支、一组行绘制分支。**

依据：

1. `docker network inspect <全部网络ID>` 已经在网络页执行，只为取网段（`internal/remotetools/docker_resources.go:383-410`）。Docker 的 inspect JSON 里 `Containers` 就是端点清单（`Name`/`IPv4Address`/`IPv6Address`/`MacAddress`），Podman 以 `containers[].interfaces[].subnets[].ipnet` 给出同类信息。**成员数据零额外命令。**
2. `remoteRow` 已经带齐树字段（`remote_tools.go:339-368`），行声明已经支持 chevron + 树线（`remote_tools_table_page.go:334-398`），Compose 页证明这套机制在同一种 `ui.List` 上可用。
3. 子行是整行详情行（方案 A，见 spec「界面原型说明」），因此**不需要**改列数、列宽持久化、表头 schema 与排序映射——这是把改动面控制在可审查范围内的关键选择。
4. 唯一新增的命令是 `docker ps -a`（`remotetools.Containers`，`remotetools.go:292`），用于给成员补镜像/状态/端口；它与列表读取并行，失败只降级不阻断。

备选方案 B（子行逐列对齐、展开时切换 6 列表头）已评估并放弃，理由见 spec 同节：需要改 `remoteColumnCounts`、`objectTableSchema`、列宽持久化与排序列映射，回归面明显更大。

## 一、读取层（`internal/remotetools`）

### 1.1 新类型与新函数

新文件 `internal/remotetools/network_members.go`：

```go
// NetworkMember 是挂在一个网络上的一个容器端点。
type NetworkMember struct {
	ID    string // 容器 ID（inspect 的 key）
	Name  string // 端点名，通常等于容器名
	IPv4  string // 已去掉 /16 这样的前缀长度
	IPv6  string
	MAC   string
	// Container 是 docker ps -a 里对应的那一行；引擎没列出时为零值。
	Container Container
	Listed    bool
}

// NetworkGroup 是一个网络与它挂载的容器。
type NetworkGroup struct {
	Network Resource
	Members []NetworkMember
}

// NetworkInventory 是网络页一次读取的结果：列表 + 一次 inspect 的端点。
type NetworkInventory struct {
	Networks  []Resource
	Endpoints map[string][]NetworkMember // 键：网络在列表里的 key
}

// ReadNetworks 用两条命令读回网络、网段与端点。
// 名字不取 Networks：那个标识符已被 Kind 常量占用。
func ReadNetworks(ctx context.Context, runner Runner) (NetworkInventory, error)

// BuildNetworkGroups 把端点与 docker ps 的行合并，按网络顺序返回。
func BuildNetworkGroups(inventory NetworkInventory, containers []Container) []NetworkGroup
```

### 1.2 复用现有 listing，避免二次 inspect

`Resources()` 里已经包含 listing 重试、`markImagesInUse`、`addNetworkSubnets` 三段。把 listing 抽出来供两处使用，inspect 也抽成一处：

```go
func listResources(ctx context.Context, runner Runner, kind Kind) ([]Resource, listingAttempt, error)

func Resources(ctx context.Context, runner Runner, kind Kind) ([]Resource, error) {
	list, attempt, err := listResources(ctx, runner, kind)
	...
	if kind == Networks { addNetworkSubnets(ctx, runner, list) } // 保持现状
	return list, nil
}

func ReadNetworks(ctx context.Context, runner Runner) (NetworkInventory, error) {
	list, _, err := listResources(ctx, runner, Networks)
	if err != nil { return NetworkInventory{}, err }
	if len(list) == 0 { return NetworkInventory{}, nil } // 零网络不跑 inspect（既有行为）
	reports := inspectNetworks(ctx, runner, networkIDs(list)) // 与 addNetworkSubnets 共用的那一次
	fillNetworkSubnets(list, reports)
	return NetworkInventory{Networks: list, Endpoints: networkEndpoints(reports, list)}, nil
}
```

workbench 侧并发跑 `ReadNetworks` 与 `remotetools.Containers`，再 `BuildNetworkGroups(inventory, containers)` 合并——与 `BuildComposeGroups` 的「后端合并、UI 只渲染」分工一致。

### 1.3 inspect 解析（兼容 Docker 与 Podman）

```go
type networkInspectReport struct {
	ID         string                     `json:"id"`
	Name       string                     `json:"name"`
	IPAM       networkIPAM                `json:"ipam"`
	Subnets    []networkSubnet            `json:"subnets"`
	Containers map[string]networkEndpoint `json:"containers"`
}

type networkEndpoint struct {
	Name        string                              `json:"name"`
	IPv4Address string                              `json:"ipv4address"`
	IPv6Address string                              `json:"ipv6address"`
	MacAddress  string                              `json:"macaddress"`
	Interfaces  map[string]networkEndpointInterface `json:"interfaces"` // Podman
}

type networkEndpointInterface struct {
	Subnets []struct{ IPNet string `json:"ipnet"` } `json:"subnets"`
}
```

- `encoding/json` 的字段匹配不区分大小写，`IPv4Address` 会落到 `ipv4address`，同一结构同时读 Docker 与 Podman。
- IPv4/IPv6 用 `strings.Cut(addr, "/")` 去掉前缀长度（Docker 给 `172.18.0.2/16`）。
- Podman 若只给 `interfaces[].subnets[].ipnet`，取第一条作为 IPv4/IPv6 回退。
- 端点排序：运行中优先，其次按容器名（对齐 `sortComposeMembers`，`compose.go:176-194`），保证刷新前后行序稳定。
- 上限：每个网络最多 `maxNetworkMembers = 200` 个端点（与 `maxItems` 同量级）；整个 inspect 仍受 `maxOutput = 1 MiB` 约束。

### 1.4 单元测试要点

- Docker 形态：`containers` 带 `Name`/`IPv4Address`/`MacAddress` → 解析出成员并去掉 `/16`。
- Podman 形态：只有 `interfaces[].subnets[].ipnet` → 仍能给出地址。
- `containers: null` / 缺字段 / 非法 JSON → 成员为空、不返回错误（网段照旧）。
- 零网络不执行 inspect（1 条命令）。
- 端点与 `docker ps` 行按短 ID 前缀 join（`containerIDsMatch` 已有同款语义，`remote_tools.go:2134`）。

## 二、视图状态与行模型（`internal/workbench`）

### 2.1 状态字段

`remoteToolsView`（`remote_tools.go:370-402`）：

```go
networkGroups   []remotetools.NetworkGroup
networkExpanded map[string]bool // 键=网络 ID（Resource.Key），与 composeExpanded 同级、不持久化
```

`remoteTabCache`（`:221-241`）与 `restoreRemoteTab`/`storeRemoteTab`（`:284-312`）同步加 `networkGroups`，保证切页不重读。

`ensureRemoteMaps`（`remote_tools_batch.go:19-30`）补 `networkExpanded` 的懒初始化。

### 2.2 行类型与字段

`remoteRowKind`（`remote_tools.go:192-199`）追加：

```go
remoteRowNetwork      // 网络父行
remoteRowNetworkChild // 挂在该网络下的容器行
```

`remoteRow`（`:339-368`）追加成员展示字段：

```go
ipv4, ipv6, mac string
```

子行 `cells` 约定（供搜索/无障碍读取，绘制走整行详情）：`0` 容器名、`1` 状态文本、`2` IPv4、`3` MAC、`4` 镜像、`5` 端口。键：

```go
const networkChildRowPrefix = "net-child:"
// key = net-child:<网络ID>:<容器ID>；父行 key 仍等于 Resource.Key（网络 ID）
```

父行 key 保持网络 ID 是刻意的：`selectedResource()`（`:915`）、`checkedResources()`、`askRemoveResource`（`:996-1025`）、`pruneStaleCheckedKeys`（`remote_tools_batch.go:259-286`）都按资源键工作，不用改。

### 2.3 行构建

`rebuildRemoteRows`（`remote_tools.go:1698`）在资源分支（`:1829-1853`）之前插入网络分支：

```go
if view.tab == remoteNetworks {
	groups := state.sortedNetworkGroups() // 只对父级排序，见 2.4
	view.sourceTotal = len(groups)        // 空态与计数口径＝网络数
	query := ...
	for _, group := range groups {
		projectMatches := networkMatchesQuery(group.Network, query)
		var matched []remotetools.NetworkMember
		for _, m := range group.Members {
			if query == "" || networkMemberMatchesQuery(m, query) { matched = append(matched, m) }
		}
		if !projectMatches && len(matched) == 0 { continue }
		expanded := view.networkExpanded[group.Network.Key] || (query != "" && len(matched) > 0)
		running := countRunning(group.Members)
		view.rows = append(view.rows, remoteRow{
			key: group.Network.Key, kind: remoteRowNetwork,
			expanded: expanded, selectable: true,          // 仍可勾选、可批量删除
			state: networkGroupState(running, len(group.Members)),
			memberCount: len(group.Members), runningCount: running,
			cells: group.Network.Cells,                    // 名称/网段/ID/驱动/范围原样保留
		})
		if !expanded { continue }
		members := group.Members
		if query != "" && !projectMatches { members = matched }
		for i, m := range members {
			view.rows = append(view.rows, remoteRow{
				key: networkChildRowPrefix + group.Network.Key + ":" + m.ID,
				kind: remoteRowNetworkChild, parentKey: group.Network.Key,
				containerID: m.ID, selectable: false,       // 子行只读，见 spec「边界」
				state: m.Container.State, health: ..., service: m.Container.ComposeService,
				shortID: short(m.ID), ports: m.Container.Ports,
				ipv4: m.IPv4, ipv6: m.IPv6, mac: m.MAC,
				isLastChild: i == len(members)-1,
				cells: [remoteMaxColumns]string{
					m.Name, stateLabel(m.Container.State), m.IPv4, m.MAC, m.Container.Image, m.Container.Ports,
				},
			})
		}
	}
	state.finalizeRemoteSearchSummary()
	state.pruneHiddenCheckedKeys()
	return // 不再走 filterRemoteRows/sortRemoteRows
}
```

### 2.4 排序：只排父级

`sortRemoteRows`（`remote_tools_sort.go:75-147`）会原地排序整个切片，对「父行 + 子行」的扁平列表会把子行排散。因此：

- 网络页不走 `sortRemoteRows`；新增

```go
func (state *State) sortedNetworkGroups() []remotetools.NetworkGroup // 按 view.tableSort() 排父级
```

列映射＝今天的网络列（0 名称 / 1 网段 / 2 ID / 3 驱动 / 4 范围），`remoteColumnCounts[remoteNetworks]` 保持不变（5），表头点击语义与列宽持久化零改动。

- `clickRemoteTableSort`（`sort.go:46-73`）末尾分支：网络页改为 `state.rebuildRemoteRows()`（排序发生在重建时），其他页照旧 `state.sortRemoteRows()`。

### 2.5 展开、勾选、批量

| 函数 | 改动 |
| --- | --- |
| `toggleRemoteRowExpand`（`batch.go:288-305`） | 追加 `remoteRowNetwork` 分支：翻转 `networkExpanded[key]` 后重建 |
| `toggleRemoteRowCheck`（`batch.go:147-178`） | 父行走默认分支（按网络 ID 翻转）即可；子行 `selectable=false` 无复选框，不会进入 |
| `isRowChecked`/`isRowPartiallyChecked`（`batch.go:108-145`） | 父行走通用分支；`remoteRowNetwork` 不进「勾父即勾子」分支 |
| `visibleSelectableKeys`/`selectAllState`（`batch.go:180-257`） | 父行按网络计数，子行被 `selectable=false` 自动排除 |
| `pruneStaleCheckedKeys`（`batch.go:259-286`） | 默认分支已按 `view.resources` 校验，父行 key 仍有效 |
| 新增 `setAllNetworksExpanded(bool)` | 对齐 `setAllComposeExpanded`（`batch.go:307-318`） |

## 三、行声明与绘制

### 3.1 行声明（`remote_tools_table_page.go:334-398`）

- `isGroupRow`（`:341`）加入 `remoteRowNetwork`，父行即获得：置灰分组底色、chevron 按钮、`hitRemoteRowExpand` 命中。
- chevron 可用性：父行 `memberCount == 0` 时按钮 `Disabled(true)`，tooltip 用新文案 `RemoteNetworkNoMembers`；有成员时 tooltip 为展开/折叠（沿用 `RemoteComposeExpandAll/CollapseAll` 或新键，二选一在实现时统一）。
- 父行 `height`：主窗口用 `view.tableRowHeight`，独立窗口保持 `remoteRowHeightNormal`（不改行高）。
- 子行：不声明复选框、不声明 chevron，其余（选中底色、悬停、右键菜单、行内快捷操作）沿用现有路径。

### 3.2 绘制（`remote_tools_visual.go`）

**整行详情行**：在 `paintRemoteRowCells`（`:405-454`）的列循环前插入：

```go
if record.kind == remoteRowNetworkChild {
	state.paintRemoteNetworkMember(canvas, bounds, rp, record)
	return
}
```

`paintRemoteNetworkMember` 复刻 Compose 子行 col0 的画法并扩展到整行：

1. `paintRemoteTreeBranch`（`:246`）画 `├─` / `└─`；
2. 服务徽章（`paintRemotePill`，`record.service`）；
3. 容器名（`FontSize 12.5 / Medium / rp.text`）+ 短 ID（`FontSize 11 / faint / mono`）；
4. 状态胶囊：`paintRemoteStatusPill`（running/paused/exited 三色，已存在）；
5. `IPv4`（mono/muted），有 IPv6 时以 ` · ` 追加；`MAC`（faint、mono）；
6. 端口胶囊：`paintRemotePortPills`（已存在）；
7. 镜像（muted，右端，空间不足先省略）；
8. `Listed == false` 时把 3/6/7 换成 `RemoteNetworkMemberUnlisted`（muted）。

宽度不足时的降级顺序（固定，便于测试断言）：镜像 → MAC → 端口 → IPv6，容器名与状态胶囊始终保留。

**父行**：`paintRemoteSingleCell` 的 `remoteVolumes, remoteNetworks` 分支（`:678-694`）拆开网络：

- col0：名称（沿用现有样式）+ 右侧计数徽章（`RemoteNetworkMembersFmt`，muted 胶囊，宽度不足则只留数字）；
- col1：网段（现状）+ 有成员时追加运行状态胶囊（`paintRemoteStatusPill`，`all/partial/stopped` 与 Compose 同色）；
- col2/3/4：ID/驱动/范围照旧。

`paintRemoteRowCells` 里对父行的 col0 收窄 22px 让位 chevron（对齐 Compose 项目行 `:441-443` 的处理）。

### 3.3 工具栏（`remote_tools_modal_page.go:189-242` 与 `remote_tools_visual.go:1226-1240`）

`declareRemoteFilterBar` 新增 `case remoteNetworks`：右侧两个图标按钮（`iconChevronsExpand` / `iconChevronsCollapse`），命中 `hitRemoteNetworkExpandAll` / `hitRemoteNetworkCollapseAll`；独立窗口的同名工具栏同步添加。`clickRemoteToolsMode`（`remote_tools.go:600-607`）旁追加两个分支调用 `setAllNetworksExpanded`。

### 3.4 选择与详情

- `takeRemoteTableChoice`（`remote_tools_table_page.go:252-298`）：
  - `open` 条件加入 `record.kind == remoteRowNetwork || record.kind == remoteRowNetworkChild`；
  - `After` 分派：父行 → `toggleRemoteRowExpand`；子行 → `openRemoteContainerDetails`。
- `selectedContainer`（`remote_tools.go:1057-1067`）追加网络页分支：按选中子行的 `containerID` 在 `view.containers` 中查找；同时新增 `selectedNetworkChildContainer()`（与 `selectedComposeChildContainer` `:1041-1055` 同构）。
- 底部动作（`remote_tools.go:2068-2084`）：在资源分支前插入网络子行分支，按 Compose 子行同款给出「详情/启动/停止/重启/日志/终端/删除容器」；父行仍走资源分支（新建 / 删除）。
- 独立窗口行内快捷操作（`remote_tools_visual.go:1417-1418`）：把 `case remoteVolumes, remoteNetworks` 拆开，网络子行按 Compose 子行按钮组渲染，父行保留删除。

## 四、文案（三语）

`internal/i18n/terminal_tools.go`（网络相关字段集中在 `:1049-1086`）新增，`chinese.go` / `english.go` / `traditional.go` 各补一条：

| Key | 中文 | English | 繁體 |
| --- | --- | --- | --- |
| `RemoteNetworkMembersFmt` | `%d 个容器` | `%d containers` | `%d 個容器` |
| `RemoteNetworkMembersRunningFmt` | `%d/%d 运行中` | `%d/%d running` | `%d/%d 執行中` |
| `RemoteNetworkExpandAll` | 展开全部网络 | Expand all networks | 展開全部網路 |
| `RemoteNetworkCollapseAll` | 折叠全部网络 | Collapse all networks | 摺疊全部網路 |
| `RemoteNetworkNoMembers` | 无关联容器 | No containers attached | 無關聯容器 |
| `RemoteNetworkMemberUnlisted` | 未在容器列表中 | Not in the container list | 未在容器列表中 |

整行详情行的字段（IP/MAC/端口/镜像）不带标签，靠位置与颜色区分，因此没有为它们新增文案。

## 五、影响面

| 文件 | 改动 | 量级 |
| --- | --- | --- |
| `internal/remotetools/network_members.go`（新增） | 类型、inspect 解析、join、排序、上限 | +120~160 行 |
| `internal/remotetools/docker_resources.go` | 抽出 `listResources`、网段填充函数化、`Resources` 保持签名 | ~±60 行 |
| `internal/remotetools/remotetools.go` | 无需改（`Container`/`Containers` 复用） | 0 |
| `internal/workbench/remote_tools.go` | 视图字段、行类型、`rebuildRemoteRows` 网络分支、父行 key、排序入口、动作分支、选中解析 | +150~200 行 |
| `internal/workbench/remote_tools_network.go`（新增） | 子行 key、成员行构建、搜索匹配、分组状态、分组排序、全部展开/收起、成员容器解析 | +180 行 |
| `internal/workbench/remote_tools_batch.go` | 展开/全部展开、勾选分支、map 初始化 | +30~40 行 |
| `internal/workbench/remote_tools_table_page.go` | 分组行判定、chevron 禁用、子行声明、双击/Enter 分派 | +30~40 行 |
| `internal/workbench/remote_tools_visual.go` | 父行计数/状态胶囊、整行成员行绘制、独立窗口快捷操作 | +120~160 行 |
| `internal/workbench/remote_tools_modal_page.go` | 网络页工具栏两个按钮 | +15~25 行 |
| `internal/workbench/remote_tools_sort.go` | 网络排序入口改走重建 | +10~15 行 |
| `internal/i18n/{terminal_tools,chinese,english,traditional}.go` | 9 个键 × 3 语 | +40 行 |
| `internal/workbench/remote_tools_*_test.go`、`internal/remotetools/*_test.go` | 新增用例 + 1 处既有断言更新 | +250~350 行 |

**不需要改动**：`persist.go`（展开态不持久化）、`remote_container_details*.go`（详情对话框已展示网络端点）、`remotetools/compose.go`（Compose 树不动）、`remote_tools_search.go`（网络页不走通用过滤）、`remote_tools_window.go`（窗口复用同一 `State.remote` 与行声明）、列宽持久化（`remoteColumnWidths`）。

### 工作量评估（按改动规模，不排期）

| 维度 | 评估 |
| --- | --- |
| 新增/修改代码 | 约 550~750 行（含测试 250~350 行） |
| 涉及文件 | 生产代码 9 个 + 测试 3~4 个 |
| 复杂度 | 中。读取层是「解析已有 JSON + 一次 join」；UI 层是「照 Compose 树分叉一次」，无新机制 |
| 主要风险点 | 勾选/批量语义（高）、排序与层级（高）、引擎字段差异（中） |
| 可独立交付的最小切片 | 读取层 + 网络分支 + 整行成员绘制 + 展开/折叠（可在 1 个 PR 内完成）；批量/排序/窗口快捷操作可作为第二个 PR |

## 六、风险与兼容性

| # | 风险 | 级别 | 对策 |
| --- | --- | --- | --- |
| R1 | 子行可勾选 → 批量栏用容器 ID 执行「删除网络」 | 高 | 子行 `selectable=false`；用例断言 `Ctrl+A` 只选网络、批量删除命令为 `docker network rm <网络>` |
| R2 | 排序把子行排散、脱离父级 | 高 | 网络页不走 `sortRemoteRows`，只在 `sortedNetworkGroups` 里排父级；用例断言展开后父子相邻 |
| R3 | `docker network inspect` 字段差异（Podman / 老引擎 / `containers:null`） | 中 | 双形态解析 + 全量容错；无成员时 chevron 禁用、网段照旧 |
| R4 | inspect 体积（多网络 × 多端点）接近 1 MiB | 中 | 沿用 `maxOutput` 与既有「解析失败不报错」路径；单网络成员上限 200；不做额外 inspect |
| R5 | 网络页多一条 `docker ps -a`，慢链路下首屏变慢 | 中 | 与网络列表**并行**发起；ps 失败仅使成员退化为「未在列表」，不阻断标签页；自动刷新间隔不变 |
| R6 | 父行 chevron 挤压名称列 | 低 | 复用 Compose 项目行的 22px 收窄；180/240/420 三档宽度手测 |
| R7 | 主窗口与独立窗口展开态分叉 | 低 | 各自 `networkExpanded`，与 Compose 的 `composeExpanded` 行为一致，不视为缺陷 |
| R8 | 既有断言假设网络行平铺 | 中 | `remote_tools_test.go:355-371` 改为「折叠时行数=网络数、第 0 行为父行、含 chevron」；新增展开用例 |
| R9 | 搜索计数口径变化（源条目数从「网络数」变成「行数」的误算） | 低 | `view.sourceTotal = len(networkGroups)`，用例固定文案与数字 |

**兼容性结论：**

- 存储：无新增持久化字段，旧状态文件可直接读入，展开态默认全折叠。
- 协议/权限：命令仍是 `docker network ls/inspect` 与 `docker ps -a`，`sudo` 开关、Docker context 切换、Podman 探测路径全部沿用。
- 交互：网络页折叠态的选中、勾选、删除、创建、Prune、搜索、排序、列宽拖动与当前版本逐项等价；新增的只有 chevron、计数徽章与子行。
- 多窗口：窗口只借源工作台的连接，不新增跨窗口状态同步。

## 七、验证

**环境（实测）：** `replace github.com/vivaui/viva => ../viva` 需要同级的 viva 检出，且其版本要与 motty 的按钮/组件 API 对齐（viva 主线已改为 `.Primary()`/`.Outline()` 修饰符，`components.ButtonOutline` 不复存在）。`GOSUMDB=sum.golang.org` 下 `go1.26.11` toolchain 可正常拉取，本机已验证可编译、可跑测试。

**已知与本改动无关的失败：** `TestPaintingRemoteStatsAllocatesNothingOnceWarm` 在本机（Windows）本来就不稳定（同一树的干净检出上分别报 1 次与 153 次分配）；`internal/remotetools` 中依赖 `/bin/sh` 的 `process_guard` 用例在 Windows 上必然失败。两者都不涉及网络树代码。

```
go build ./...
go test -tags vivahead ./internal/remotetools -run 'Network|Resources' -count=1
go test -tags vivahead ./internal/workbench -run 'NetworkTree|RemoteCompose|RemoteTools|RemoteNetwork' -count=1
go test ./internal/i18n -count=1
go vet -tags vivahead ./internal/workbench ./internal/remotetools ./internal/i18n
```

### 新增用例

**读取层**

1. `TestNetworkMembersFromDockerInspect` —— `containers` 含 `Name`/`IPv4Address`/`MacAddress` → 成员字段正确、`/16` 已去掉。
2. `TestNetworkMembersFromPodmanInterfaces` —— 只有 `interfaces[].subnets[].ipnet` → 地址仍可读。
3. `TestNetworkInspectToleratesMissingContainers` —— `containers: null`、字段缺失、非法 JSON → 成员空、无错误、网段照旧。
4. `TestNetworksListsWithoutInspectWhenEmpty` —— 零网络只发 1 条命令（与 `remotetools_test.go:641` 同口径）。

**视图层**

5. `TestNetworkTreeExpandShowsAttachedContainers` —— 进入网络页默认 1 行/网络；点击 `hitRemoteRowExpand.At(0)` 后行数 = 1 + 成员数，子行 kind/`parentKey`/`isLastChild` 正确，画布含容器名、IP、MAC、端口、镜像。
6. `TestNetworkChildRowIsNotCheckable` —— 子行无复选框；`Ctrl+A` 后 `checkedKeys` 只含网络 ID；批量删除命令为 `docker network rm`。
7. `TestNetworkTreeSurvivesRefresh` —— 展开后触发刷新（`refreshRemoteTools`），展开态保留且成员数据更新。
8. `TestNetworkSearchExpandsMatchingMembers` —— 查询命中成员 → 自动展开且只显示命中成员；清空后回到用户展开态；`searchSummary` 计数口径正确。
9. `TestNetworkSortKeepsChildrenWithTheirParent` —— 按名称倒序后，每个网络的子行紧随其父行。
10. `TestNetworkChildEnterOpensContainerDetails` —— `takeRemoteTableChoice` 的双击路径打开既有详情对话框。
11. `TestNetworkExpandAllAndCollapseAll` —— 工具栏两个命中分别全展开/全折叠。
12. `TestNetworkRowChevronDisabledWithoutMembers` —— 无成员网络 chevron 禁用、提示文案存在。

**i18n**

13. `go test ./internal/i18n` 覆盖三语字段非空（若已有同类表驱动用例，追加键即可）。

**视觉**

14. 在 `remote_tools_headless_test.go` 的截图夹具里补一组网络数据（含 3 个成员、1 个未列出成员），新增 `0X-networks-expanded.png`；人工比对折叠/展开/搜索三态与中英繁三种语言。
