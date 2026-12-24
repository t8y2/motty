# 终端富文本输出（LaTeX / Markdown / Mermaid）调研与研发计划

状态：调研完成，待确认后进入 Phase 1
范围：motty 终端内对 LaTeX 公式、Markdown、Mermaid 的渲染，覆盖任意命令的 stdout/stderr，并在「设置 › 终端」提供总开关。

## 1. 调研结论

### 1.1 终端当前实现

- 终端是自研 VT 模拟器 `internal/term`（`terminal.go` 1760 行、`cell.go`）：按字符网格存储 `Cell{R, FG, BG, Attr}`，带 scrollback、logical line、超链接（OSC 8）、sixel/kitty/iterm2 图像。
- 绘制在 `internal/workbench/terminal_paint.go`：
  - `paintGridBody`（`terminal_paint.go:541`）把每行字符批量组织为 `rowEntry`，用 `canvas.LabelRunsWithIdentity` 画字形；行级缓存 `t.cache`，带渲染节流。
  - `paintTerminalImages`（`terminal_paint.go:925`）用 `canvas.DrawBitmapRegion` 把 `term.ImagePlacement` 画到视图上。
- 图像通道是**已存在且完整**的：
  - `term.ImagePlacement`（`internal/term/image.go:36`）以 `LineID` 锚定到行，随滚动/换行移动；`ImageRow` 负责解析视口行；图像会被行删除/回收钩子清理（`SetLineDropped`）。
  - 支持 Kitty / Sixel / iTerm2 三种协议（`image_kitty.go`、`image_sixel.go`、`image_iterm.go`），带像素/内存上限（64MB、64 张、256 placements）。
  - 结论：**应用自己生成的位图（非协议输入）复用这套锚定与绘制路径是低风险的**，只需新增一个来源类型而不是重写渲染层。
- 行级"视图投影"机制也已存在：
  - 命令块功能（`internal/term/command_blocks.go` + `internal/workbench/terminal_commands.go`）在**不改动模拟器内容**的前提下，按 `terminalCommandLayout.hidden []commandHiddenRange` 隐藏/折叠行、按 `layout.lines` 重排显示行，并支持锚点、重排后定位、搜索/复制仍作用于原始行。
  - 这是"把 1 行 `$$...$$` 显示成 N 行渲染结果"最贴合的挂载点，但当前 `layout.lines` 只能引用屏幕行，需要扩展为可包含合成行。
- 字符行绘制支持 per-run 样式覆盖（查找命中 `terminalFindRuns` 已经这么做），可用于 Markdown 的单元格级重着色。

### 1.2 已支持 / 未支持

| 能力 | 现状 |
| --- | --- |
| 终端内显示位图（kitty/sixel/iterm2 协议） | 已支持，经 `paintTerminalImages` 渲染 |
| 应用自绘位图锚定到终端行 | 通道已有，尚未有非协议来源 |
| Markdown 解析与渲染 | 有，但只在文件窗口/笔记（`internal/workbench/file_markdown.go`、`viva/ui/markdown`、`viva/markdown` 解析器），**终端内没有** |
| Markdown 块在终端里按单元格样式显示 | 无 |
| LaTeX 渲染 | 无，仓库和 viva 内都没有 TeX/数学排版代码 |
| Mermaid 渲染 | 无 |
| 富文本总开关 | 无（终端 Display 页有「命令块」等类似开关可仿照） |

### 1.3 候选渲染库实测（在临时模块内真实跑过）

- **Mermaid：`github.com/zkrebbekx/go-mermaid v0.4.3`（MIT）可用。**
  - 纯 Go，无 Node/无头浏览器；23 种图（flowchart / sequence / class / state / er / pie / gantt / mindmap / sankey / xy / block / kanban / packet / radar / treemap / architecture / zenuml 等）。
  - 实测：`graph TD`、`sequenceDiagram`、`gantt`、`pie`、`mindmap` 均返回 SVG 并能经 `raster.PNG(src, 2)` 光栅化为 PNG（例：sequence 672×400、pie 884×544）；未知类型返回 `ErrUnsupported` 而非 panic，可回退原文。
  - 依赖：`raster` 子包引入 `srwiley/oksvg` + `rasterx` + `golang.org/x/image`（`x/image` 仓库已依赖）。
  - 许可 MIT，需要补 `THIRD_PARTY_NOTICES.md`。
- **LaTeX：`go-latex/latex` 不可用；`Luo-Studio/go-tex` 可用（已实测）。**
  - `go-latex/latex`：GitHub 镜像已归档（README 标注 ARCHIVED），迁移到 `codeberg.org/go-latex/latex`（最新 v0.3.0，2026-05）。实测 v0.3.0：`x^2+y^2=z^2` → panic `unknown ast node *ast.Sup`；`\sum_{i=1}^{n}` / `\int_0^\infty` → panic `Sub`；`\frac{a+b}{2}`、`\alpha\beta` → 解析成功但 **0 个绘制操作**；`\begin{pmatrix}`、`\begin{align}`、`\text{...}`、`\vec{F}` → panic `unknown macro` / `not implemented`。**不能作为依赖。**
  - `github.com/luo-studio/go-tex`（**模块路径是全小写**；用户提供的 `Luo-Studio/go-tex` 因 go.mod 声明 `github.com/luo-studio/go-tex`，直接 `go get` 会报路径大小写不匹配）：MIT，Go 移植的 RaTeX（KaTeX 兼容数学引擎），固定在 `v0.0.0-20260508062349-60635a3613c5`。仓库状态：lex 100%、parse 99.09%（KaTeX 兼容，1876 个符号、19 套字体度量、mhchem 支持）、PNG/PDF 渲染可用、SVG 输出 99% 字节一致。
  - 实测（`tex/parser.Parse` → `tex/layout.Layout` → `layout.ToDisplayList` → `tex/render.PNGTo`，`WithFontSize(28) WithPadding(4) WithScale(2)`，取图后检查像素）：
    - `x^2+y^2=z^2` ok 316×75（2ms）；`\frac{a+b}{2}` ok 152×131；`\sqrt{x^2+1}` ok 214×85；`\sum_{i=1}^{n} i = \frac{n(n+1)}{2}` ok 421×189；`\int_0^\infty e^{-x^2}dx=\frac{\sqrt{\pi}}{2}` ok 452×150；`\begin{pmatrix} a & b \\ c & d \end{pmatrix}` ok 213×150；`\vec{F}=m\vec{a}` ok 213×70；`\lim_{x\to 0}\frac{\sin x}{x}=1` ok 333×136；`\begin{aligned} a &= b \\ c &= d \end{aligned}` ok 146×184；`\text{hello world}` ok 282×55；`\ce{H2O}` ok 124×63；空串给出 16×16 全透明图。
    - **透明背景**：每个渲染结果四角 alpha=0，背景像素占绝大多数（如 `x^2+y^2=z^2`：23267 零 alpha / 409 半透明 / 24 不透明），透明底成立。
    - **错误处理干净**：`\unknowncommand{x}`、`\frac{a}{` 返回 `ParseError`（不 panic），可直接回退原文。全部表达式无 panic。
    - **着色**：`layout.DefaultOptions()` 提供 `Color layout.Color{R,G,B,A}` 与 `Style`（显示/行内）；传入 fg 颜色后输出为预乘 RGBA（实测 {200,230,120} 半透明像素为 {72,82,43,92}）。`DisplayList` 有 `Width/Height/Depth`（em 单位），可用于行内公式基线对齐。
    - 依赖与体积：纯 Go（`tex/render` 拉入 `tdewolff/canvas`，后者又带 `star-tex.org/x/tex`、`go-fonts/latin-modern`、`go-text/typesetting` 等）；试编二进制约 15MB，`GOOS=js GOARCH=wasm` 可编译（约 18MB）。**不要引用 `tex/pdf`**（其依赖 `codeberg.org/go-pdf/fpdf` 依赖 go-tex 的 replace 指令，主模块不会继承）；SVG 输出（`tex/svg`，文本模式）可作为备用。
- **Markdown：`viva/markdown`（仓库内已有解析器）+ `viva/ui/markdown`（控件渲染器）**，解析器可复用；控件渲染器不能直接画进终端行区域（终端是单元格网格，不是可嵌套的 UI 布局），需要终端专用绘制。
- 除 `go-tex` 外，没有其他可用的纯 Go LaTeX 数学排版库；`go-text/typesetting` 与 `x/image/font/sfnt` 均不解析 OpenType MATH 表。
- 其他可行替代（评估后不推荐为主线）：
  - 内嵌 JS 引擎跑 KaTeX/MathJax：需要 DOM 垫片 + 数 MB 资源，goja 对现代 JS 支持有限，体积与维护成本都高。
  - 调用本机 `latex`/`dvisvgm`/`node`：每个平台都要外部工具，Motty 是自带运行时、含 web/wasm 构建的桌面终端，不可靠。
  - 远端渲染服务：引入网络依赖与隐私问题。
  - Typst：语法不是 LaTeX，不符合需求。

### 1.4 图像通道的透明 PNG 能力（已确认）

结论：**终端图像通道支持透明背景 PNG**，可直接用于富文本渲染输出的透明底位图。

- 解码保留 alpha：`internal/term/image.go:663` 的 `imagePixels` 统一输出预乘 BGRA（含 A 字节）；Kitty 的 PNG（`f=100`）与 iTerm2 的 PNG/JPEG/GIF 都经 `decodeImage`（`image.go:630`、`image_iterm.go:114`、`image_kitty.go:368`），Kitty 原始 RGBA 格式 `f=32` 在前端预乘（`image_kitty.go:380-387`）。已有单测 `TestDecodedPNGPreservesChannelsAndPremultipliesAlpha`（alpha=127）并通过。
- 绘制按预乘 alpha 做 src-over 混合：`paintTerminalImages`（`terminal_paint.go:925`）→ `canvas.DrawBitmapRegion` → framebuild 转为带 Bitmap 的 image label；viva 着色器把图片与 tint 都当作预乘颜色采样（`../viva/internal/platform/darwin/shaders/scene.metal:371`），混合状态为 `ONE / ONE_MINUS_SRC_ALPHA`（`vulkan_text_linux.go:333`、`web/render_gl_js.go:167`）。透明像素会透出下层已绘制内容：终端底色、选区高亮、终端背景图、透明窗口底色。
- Sixel 没有 alpha 通道，但未绘制像素缓冲区为 0（alpha=0），同样透出下层；调色板颜色 alpha 固定 255。透明 PNG 不走 Sixel，走 Kitty/iTerm2 路径。

对渲染器的约束：
1. 自生成位图必须输出**预乘 BGRA**（在 RGBA 阶段按 alpha 预乘后再交换 B/R），墨色用终端前景色，背景全透明；否则会被当作预乘颜色而边缘发暗。
2. 绘制次序：z≥0 的图在字形之上，透明区域透出下方文字；z<0 在文字之下（`paintTerminalImages` 的 behind/front 两遍调用）。
3. 受 term 图像限额约束（最大 4096×4096、4M 像素、64MB 内存池、64 张图），富文本渲染器需自行限制生成位图的像素规模。

### 1.5 约束

- 终端包含 alt screen 程序（vim/less/htop/ssh 交互）：不能在 alt screen 内渲染。
- 有 reflow/resize、scrollback 回收、同步更新（synchronized output）、查找/选区/复制、链接悬停、命令块折叠等既有行为，不能破坏。
- 存在 web/wasm 构建（`internal/workbench/platform_web.go` 等），新增依赖必须纯 Go 且可编到 wasm。
- 配置散落在固定位置（以「命令块」开关为例）：
  - `internal/workbench/workbench.go:1313`（状态字段）、`workbench.go:295`（hit id）
  - `internal/workbench/persist.go:193/892/1772`（持久化）
  - `internal/workbench/settings_paint.go:899`（Display 页行）、`settings_search.go:554`（搜索索引）
  - `internal/workbench/ai_settings_catalog.go:229`、`ai_settings_write.go:602`（AI 设置接口）
  - `internal/workbench/connection.go:1317`（应用到已打开会话）、`broadcast.go:728`（点击分发）
  - `internal/i18n/i18n.go:512-513` + `english.go` / `chinese.go` / `traditional.go:639-640`
  - 测试：`settings_demos_test.go`、`settings_pictures_test.go` 等对 Terminal 页有覆盖断言。

### 1.6 已确认的产品决策（2026-12-24）

1. **终端首先支持 Markdown 输出**：例如 `cat` 输出一个 Markdown 文件时，终端要能正确显示（标题、列表、代码块、表格、引用、链接等按 Markdown 语义呈现）。
2. **LaTeX**：独立的 LaTeX 或内嵌在 Markdown 内的 LaTeX，先渲染生成 **PNG 图片（背景透明）**，再贴到终端中对应位置。
3. **Mermaid**：独立的 Mermaid 或内嵌在 Markdown 内的 Mermaid，先生成 **PNG 图片（背景透明）**，再贴到终端中对应位置。

由决策派生的实现要点：
- Markdown 是第一优先级，先落地；LaTeX 与 Mermaid 都以"透明背景 PNG 贴到指定位置"的方式接入同一套位图贴附通道（见 1.4 的预乘 BGRA 与透明要求）。
- "内嵌在 Markdown 内"是明确范围：Markdown 渲染器在排版文档时必须为 `$...$` / `$$...$$` / ```` ```mermaid ```` 等内嵌块预留并计算贴图位置（行、列、高度），等位图就绪后在原位置贴图；未就绪或渲染失败时该位置回退显示原文。
- 单独输出（不经 Markdown）同样走同一识别与贴图路径：`echo '$$...$$'`、`echo '```mermaid ... ```'`。

## 2. 目标与非目标

目标：
1. 优先级 1：任意命令（本地 shell、SSH、telnet、`cat`、程序输出）的 stdout/stderr 中的 Markdown 文档与结构能被终端正确显示。
2. 优先级 2：独立或内嵌 Markdown 的 LaTeX、Mermaid 渲染成**透明背景 PNG** 并贴到对应位置。
3. 「设置 › 终端」增加开关，即时作用于已打开会话；关闭后完全恢复纯文本，不留痕迹。
4. 所有渲染都**不改变**模拟器内容：复制、搜索、日志导出仍拿到原始文本；渲染失败/超限/不支持时退回原文，绝不影响正常终端使用。

非目标（v1）：
- 不在 alt screen 内渲染；不解析 shell 输入提示符行的内容。
- 不做 LaTeX 全文排版（导言区、宏定义、图、TikZ）；只做数学模式。
- 不做 Markdown 外部/本地图片嵌入、HTML、脚注等扩展。
- 不做点击公式跳转/复制 LaTeX 源等交互（留到后续）。

## 3. 总体架构

新增三个层次，互相解耦：

```
字节流 → internal/term（不变，模拟器唯一真相）
            │ 行完成回调（新增，按 logical line ID）
            ▼
internal/richtext（新包，纯 Go，无 UI 依赖）
    ├─ Scanner   流式识别块（markdown 文档/结构、代码围栏、$$..$$ / \[..\] / \begin..\end、$..$）
    ├─ Markdown  文档排版：样式描述 + 内嵌 LaTeX/Mermaid 的贴图位置（行/列/尺寸）
    ├─ Renderer  分发到 math / mermaid 渲染器，产出透明背景预乘 BGRA 位图
    └─ Cache     按 (类型, 源哈希, 像素宽, 字体/缩放, 主题) 做 LRU 缓存，后台 goroutine 渲染
            │ 结果（位图或 Markdown 样式）交回窗口线程
            ▼
internal/workbench（视图层）
    ├─ 行投影扩展  把源行范围替换成 N 个合成行（位图块 / 样式化文本块）
    ├─ 绘制      位图复用 paintTerminalImages 的 DrawBitmapRegion（透明背景）；Markdown 样式复用行 run 样式覆盖与合成行
    └─ 设置开关   终端 › Display 新增「富文本输出」
```

关键设计决定：

1. **识别点在模拟器输出层，不在命令层。** 任意命令的 stdout/stderr 都走同一条 `terminal.writeRemote → writeScreen → screen.Write` 路径；在"逻辑行完成"处扫描即可自然覆盖本地/SSH/telnet 和所有外部命令，无需 shell 集成或 OSC 133 标记（命令块未开启时也可用）。
2. **原文保留在模拟器中，渲染只在视图层。** 使用类似命令块的投影：
   - 位图块（LaTeX 展示公式、Mermaid）：隐藏源行，插入 K 个合成行，K 由位图高度按 `cellHeight` 计算（上限例如 16 行/块、2048px 宽）。合成行自身不占模拟器行列，上下滚动、reflow 后的定位依靠源 logical line ID。
   - Markdown：优先做**单元格级样式**（不替换行数）：标题加粗/上色/下划线、粗体/斜体/删除线、行内代码反显、围栏代码块整段底色、引用左侧色条、列表符号着色、表格判定；这样换行/复制/宽度变化都天然正确。需要隐藏标记（`#`、`**`）时再走合成行。
   - Markdown 内嵌的 LaTeX/Mermaid：Markdown 排版时记录其在文档中的预留位置（行、列、尺寸）；对应透明 PNG 就绪后在该位置贴图，原位置文字被图覆盖（源文本保留）；未就绪/失败显示原文。
3. **位图通道复用现有实现。** 给 `term.ImagePlacement` 增加非协议来源（或并行的 `RichGraphic` 结构），仍按 `LineID + Column` 锚定、走 `paintTerminalImages`；位图按预乘 BGRA 生成（透明背景，见 1.4），直接对齐 `gfx.Bitmap.Pix`。清理复用 `SetLineDropped`。
4. **渲染异步 + 有界。** 后台 goroutine 渲染，窗口线程只提交结果；缓存放 `internal/richtext`；限制：单块源 ≤ 8KB、位图像素 ≤ 2M、缓存 ≤ 32MB/64 项、单次渲染超时 2s，超限即回退原文。
5. **主题一致性。** 用终端调色板前景色/强调色作为公式墨色与图主题（go-mermaid `WithTheme(Dark/Default)`、透明背景 `WithTransparentBackground`），字号跟随终端字体大小。

### 3.1 识别规则（避免误伤）

- 总是识别：```` ```mermaid ```` 围栏；`$$...$$`、`\[...\]`、`\begin{env}...\end{env}` 展示公式（允许跨行，闭合后才渲染）；`\begin{mermaid}` 不适用。
- 保守识别 markdown：行首 `# `~`###### `、`> `、`- / * / + ` 列表、`1. `、围栏代码块、`| --- |` 分隔行表格、成对的 `**..**` / `*..*` / `` `..` `` / `[..](..)`、水平线 `---`。
- 不识别：提示符行（含光标的行）、alt screen、未闭合块、`echo $PATH` 中的 `$`（行内 `$...$` 需满足：`$` 后非空白、成对闭合且内容含 `\` 或数学符号/结构，或独立成词；否则当普通文本）、货币金额。
- 输入保护：密码提示检测（`inputGuard.active`）期间暂停识别。
- 可配置关闭：总开关关闭后 Scanner 不运行。

## 4. LaTeX 渲染器方案

采用 **`github.com/luo-studio/go-tex`**（KaTeX 兼容数学引擎，纯 Go），不再自研排版引擎；包一层 `internal/richtext/math` 适配到终端位图：

- **渲染管线**：`parser.Parse(source)` → `layout.Layout(nodes, opts)` → `layout.ToDisplayList(...)` → `render.PNGTo(w, dl, opts)`。
  - `opts`：`layout.DefaultOptions()` 改 `Color = layout.Color{terminal foreground}`、`Style = Display`（块级）或行内样式；`render.WithFontSize(像素主线高)`、`WithPadding(小值)`、`WithScale(2 或按 DPI)`。
  - 输出 PNG 已是透明背景 + 预乘 RGBA；解码后交换 B/R 即得 term 需要的预乘 BGRA（见 1.4），无需再自己做 alpha 预乘。
- **尺寸与基线**：`DisplayList.Width/Height/Depth`（em 单位）给出公式尺寸与基线下沉深度；行内 `$...$` 用 Depth 把公式基线对齐终端文字基线。
- **降级**：`ParseError`/渲染错误 → 回退原文（错误是返回值，不 panic）；可另加 recover 兜底。单块源 ≤ 8KB、像素上限、超时同其它渲染器。
- **依赖约束**：只 import `tex/parser`、`tex/layout`、`tex/render`（及必要时 `tex/mathstyle`）；**不 import `tex/pdf`**（其 `replace` 不会被主模块继承）。需在 `go.mod` 固定 `v0.0.0-20260508062349-60635a3613c5`；注意间接依赖含 `tdewolff/canvas`、`star-tex.org/x/tex`、`go-fonts/latin-modern`、`go-text/typesetting`、`regexp2`。许可 MIT + 上游 RaTeX，写入 `THIRD_PARTY_NOTICES.md`。
- **核查项**：在 `make check` 下确认 Windows/Linux 构建与 web/wasm 目标可编译；二进制体积增量（实测最小程序约 15MB，含 star-tex 字体/排版代码）需接受或在 web 构建按需裁剪。

覆盖范围说明：go-tex 是 KaTeX 兼容实现（1876 符号、19 套字体度量、mhchem），实测支持 `^ _`、`\frac`、`\sqrt`、`\sum/\int` 上下限、`\begin{pmatrix}`、`\begin{aligned}`、`\vec`、函数名、`\text`、`\ce` 等；整体 parse 对齐上游 99.09%。

## 5. 实施阶段

### Phase 0：基础管道验证（约 2 天）

- 在 `internal/richtext` 建立包骨架、`Renderer` 接口、LRU 缓存、后台任务队列、尺寸/时间/字节限额。
- 把 `term.ImagePlacement` 泛化出应用内位图来源（或新增 `RichGraphic`），在 `paintTerminalImages` 中接入，先用**固定测试位图**验证：锚定、滚动、reflow、行回收、截断、HiDPI 缩放、alt screen 不显示。
- 测试：`internal/term` 锚定与回收单测；`internal/workbench` 画布位图数量/位置断言（参考 `settings_test.go`、`desktop_texture_test.go` 里 `canvas.Images()` 的用法）。

### Phase 1：Markdown 终端渲染（先做，约 1 周）

- `internal/richtext.Scanner`：流式识别（markdown 文档/结构、围栏代码块、`$..$` / `$$..$$` / `\[..\]` / `\begin..\end`、```` ```mermaid ````；跨 chunk、闭合才输出、fuzz）。
- `internal/richtext/markdown`：复用 `viva/markdown` 解析器，产出终端排版模型：段落、标题（分级）、列表（含缩进）、代码块、表格、引用、分隔线、内联样式与链接；并记录内嵌 LaTeX/Mermaid 的预留位置。
- 终端绘制：先做单元格级样式 v1（标题、粗体、斜体、删除线、行内代码、代码块底色、引用、列表、分隔线、表格识别、链接下划线），保持原文不变、复制/搜索正常；`cat README.md` 类整篇输出按 Markdown 语义正确显示。
- 同时接入「设置 › 终端 › Display」富文本总开关（含全套接线，见 Phase 4 清单），因为这是第一个对用户可见的功能：关闭即清除所有样式、恢复纯文本，立即影响已开会话。
- 内嵌块（mermaid 围栏、`$$..$$` 等）此阶段先按原文/纯文本样式显示，并保留贴图位置占位，供 Phase 2/3 直接贴透明 PNG。
- 测试：样式 run 断言（沿用 `rowEntry`/`paintRuns` 的写法）、`cat` 整篇 Markdown 的显示断言、reflow/选区下样式按 logical line 对齐、开关即时生效。

### Phase 2：Mermaid → 透明 PNG 贴到指定位置（约 2–3 天）

- 行投影扩展：把 `terminalCommandLayout` 泛化为通用"展示行投影"，行来源可为屏幕行或合成行（`syntheticRow{height, draw}`）；命令块折叠逻辑与测试保持全绿。`internal/term` 增加逻辑行完成回调（按 logical line ID 上报行文本与完成状态；行改写/删除通知）。
- 引入 `github.com/zkrebbekx/go-mermaid v0.4.3` + `raster`；渲染结果为**透明背景 PNG**，转为预乘 BGRA（见 1.4）；主题映射（dark/default、`WithTransparentBackground`）；`ErrUnsupported`/`ErrParse` 回退原文。
- 贴图路径：独立 mermaid 输出（```` ```mermaid ````、`echo` 的 mermaid 块）与 Markdown 内嵌 mermaid 块都在预留位置生成合成行并贴图；未就绪/失败时该位置显示原文。
- 位图尺寸约束：最大宽度按终端列数、最大高度 2/3 视口、scale 1–2；超限等比缩小（`x/image/draw`）；受 term 图像限额约束。
- 测试：常见图类型渲染成功、未知类型回退、缓存命中、像素上限、暗/亮主题与透明背景快照、滚动/reflow 后贴图位置正确。

### Phase 3：LaTeX → 透明 PNG 贴到指定位置（约 2–3 天）

- `internal/richtext/math`：接入 `github.com/luo-studio/go-tex`（`parser.Parse` → `layout.Layout` → `ToDisplayList` → `render.PNGTo`，见第 4 节），输出透明背景预乘 BGRA；fg 颜色取终端调色板；行内/块级样式与基线用 `DisplayList.Height/Depth`。
- 独立 LaTeX（`echo '$$...$$'`、`\[..\]`、`\begin{env}..\end{env}`）与 Markdown 内嵌 LaTeX（行内 `$..$`、块级 `$$..$$`）都走"生成透明 PNG → 贴到预留位置"路径；`ParseError`/不支持一律回退原文。
- 与缓存/限额/回退集成；暗/亮主题、字号缩放、DPI 感知；`go.mod` 固定版本；`THIRD_PARTY_NOTICES.md` 补 go-tex（MIT + RaTeX）及其间接依赖。
- 测试：代表性公式的黄金位图（固定 DPI、哈希比对）、透明通道校验（四角 alpha=0）、错误表达式走回退且不 panic、行内基线对齐、缓存命中与失败不重试风暴。

### Phase 4：设置收尾与交付（约 2 天）

- 「设置 › 终端 › Display」富文本输出开关（若未在 Phase 1 完成）与持久化布尔 `TerminalRichOutput`（默认开启）的最终核对；全套接线：`workbench.go` 状态与 hit id、`persist.go`、`settings_paint.go`、`settings_search.go`、`ai_settings_catalog.go`、`ai_settings_write.go`、`settings_reset.go`、`broadcast.go`、`connection.go`、`terminal_commands.go` 类似的应用函数；i18n 三语（`i18n.go` + `english.go`/`chinese.go`/`traditional.go`）。
- 文档：`docs/terminal-rich-output.md`（用法、识别语法、限制、回退策略）；`THIRD_PARTY_NOTICES.md` 增加 go-mermaid / STIX 字体许可。
- 收尾：性能（长输出流不得逐行重绘；增量扫描 O(新增字节)）、web/wasm 构建验证、`make test` + `make check` + 相关包 race。

## 6. 测试矩阵

| 层 | 重点 |
| --- | --- |
| `internal/richtext` | Scanner 状态机（跨 chunk 闭合、未闭合、误报 `$PATH`/金额、嵌套围栏）、缓存键、限额、并发、fuzz |
| `internal/richtext/math` | 黄金位图、错误不 panic、符号表完整性、矩阵/上下标边界 |
| `internal/term` | 锚定与 `SetLineDropped`、reflow、行改写失效、不修改模拟器内容 |
| `internal/workbench` | 投影行计算（命令块回归）、绘制断言、切换开关即时生效、alt screen 不渲染、选区复制得到原文、搜索命中原文、设置持久化/重置/搜索/AI 接口 |
| 构建 | `make test`、`make check`、web 目标编译 |

## 7. 风险与对策

1. **LaTeX 回退与依赖体积**：go-tex 为 2026-05 的个人维护项目（pre-1.0），上游对齐 99%，未知命令会报错。对策：固定版本；错误一律回退原文；黄金测试锁住回归；采用前在 `make check` 验证 Windows/Linux/wasm 目标编译与二进制体积增量（约 15MB），若 web 构建受限则在 web 端关闭该渲染器或按需裁剪。不 import `tex/pdf`（避免 fpdf replace 问题）。
2. **投影层改动面大**：命令块逻辑复杂（折叠、锚点、同步快照 `sync.commands`）。对策：只做"行来源可为合成行"的最小泛化；新旧行类型都走同一套 `layout` 计算与快照；先确保全部既有命令块测试通过再扩展。
3. **流式输出抖动**：程序不断重画同一行（进度条、`\r`）时不得渲染半成品。对策：仅在逻辑行完成且块闭合后触发；行改写使对应块失效；相同哈希不重复渲染。
4. **性能与内存**：大图/多块输出。对策：限额 + LRU + 后台渲染 + 帧内只做提交；长输出扫描增量进行。
5. **误识别**：普通文本中的 `**`、`$`、`#`。对策：保守规则（见 3.1），v1 只做样式、不删字符。
6. **web/wasm**：Rendering 纯 Go 可编译，但光栅化成本高。对策：限额与按需渲染；必要时 web 构建默认关闭开关。
7. **许可**：go-mermaid（MIT）、STIX/log 字体（OFL/BSD 类）需写入 `THIRD_PARTY_NOTICES.md`。

## 8. 实施进度

- Phase 0（基础管道验证）：待 Phase 2 位图贴附时进行。
- Phase 1（Markdown 终端渲染 + 总开关）：**已完成**。`internal/richtext` 行扫描/内联解析（块级：标题、列表、引用、围栏代码块、分隔线、表格含表头回填；行内：粗体、斜体、删除线、行内代码、链接、转义）；`internal/term.SetLineComplete` 行完成钩子；`internal/workbench/terminal_richtext.go` 行装饰与单元格样式合并、代码块整行底色、alt screen/同步更新/清屏豁免；「设置 › 终端 › 显示 › 富文本输出」开关全链路接线（持久化、搜索、重置、AI 设置、三语 i18n）。详见 `docs/terminal-rich-output.md`。
- Phase 2（Mermaid 透明 PNG 贴图）：**已完成首版**。`internal/richtext/mermaid`（go-mermaid + raster，透明底、暗/亮主题）与 `internal/richtext/math`（go-tex，透明底、终端前景色着色）；`richtext.Scanner` 识别 ```` ```mermaid ```` 围栏与 `$$..$$` / `\[..\]` 块；`internal/workbench/terminal_richgraphics.go` 异步渲染、限额与缓存；命令块投影布局扩展为 `layoutEvent`（折叠隐藏 + 图形块替换为合成行），`paintGridBody` 绘制透明 PNG；失败/未就绪回退原文，alt screen/同步更新/命令块开启时回退源文本。测试：`internal/richtext/math`、`internal/richtext/mermaid`、`internal/workbench/terminal_richgraphics_test.go`。
- Markdown 完善：行内标记隐藏；无序列表 `•`；代码围栏折叠；表格重排为带边框对齐合成行（实时更新、随列宽收缩、源文本保留）；引用本地图片；布局滚动范围改按原始屏幕顶行投影映射（展开表格/图片不会把顶边框顶出屏幕，同时仍跟随超高内容下的光标）。
- Phase 3（LaTeX）：块级与行内均已完成。无围栏独立 Mermaid（`mermaidStart`：图类型关键词开头，空行/非图行结束，分号单行）已支持；显示公式字号按单元格高度 1.75em、行内 1.1em；自研 `internal/richtext/math/canvas.go` 修正 go-tex canvasr 的字号点/毫米单位 bug（否则字形只有 35% 大小）；Mermaid 文字改由 `internal/richtext/mermaid/text.go` 用内嵌 Arimo + 系统 CJK 回退字体绘制（解决中文方框）。位图按设备像素比渲染并吸附设备像素网格（1:1 绘制，防止笔画变细）。行内 `$...$` / `\(...\)` 由 `richtext.findInlineMath` 识别（排除代码跨度、转义、金额与 shell 变量），渲染为内联位图覆盖源单元格并做基线对齐（`terminal_richtext.go` 的 `hidden` 单元格与 `richRowDeco.inline`，`terminal_paint.go` 绘制），测试见 `terminal_richgraphics_test.go`。

## 9. 已确认决策与待确认事项

已确认（2026-12-24，见 1.6）：
1. Markdown 优先落地，`cat` Markdown 文件须正确显示。
2. LaTeX（独立或 Markdown 内嵌）先生成透明背景 PNG，再贴到指定位置。
3. Mermaid（独立或 Markdown 内嵌）先生成透明背景 PNG，再贴到指定位置。

据此确定的技术路线：Markdown 用 `viva/markdown` 解析 + 终端自绘；LaTeX 用 `github.com/luo-studio/go-tex`（KaTeX 兼容、纯 Go）出透明 PNG；Mermaid 用 `go-mermaid` + `raster` 出透明 PNG；两者都走终端既有位图通道贴到预留位置（不再自研 LaTeX 排版引擎）。

仍待确认（不阻塞开工）：
1. Markdown v1 呈现：默认只做样式（保留 `#`、`**` 等标记字符，复制不变），后续版本再按合成行隐藏标记 —— 按此执行，除非另行提出。
2. 富文本开关默认值：默认开启，仅 alt screen 与提示符行豁免。
