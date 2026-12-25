# 终端富文本输出

终端可以把命令输出里的 Markdown 结构按语义样式显示出来：`cat` 一个 Markdown 文件或任意程序打印的 Markdown 文本，标题、列表、引用、代码块、表格、粗体/斜体/行内代码/链接都会按语义着色加粗，而终端缓冲区里的文本保持不变。

## 开关

设置 › 终端 › 显示 › **富文本输出**（默认开启）。

- 关闭后立即清除所有样式，恢复纯文本；已打开的会话无需重连。
- 仅作用于主屏幕（main screen）。alt screen 程序（vim、less、htop 等）和 shell 提示符/命令行（OSC 133 提示符区域）不会被装饰；新提示符到来会结束上一条命令的输出：没有空行结尾的合法管道表格或独立 Mermaid 图会在提示符边界正常收尾渲染；未闭合的代码围栏/围栏公式/Mermaid 块视为无效并恢复原文，不会污染下一条命令。表格在表头已滚出保留缓冲区时暂停/放弃投影，避免选中复制映射到错误源行。
- 设置持久化在配置里（`terminal_rich_output_off` 键），仅关闭时写入；关闭时同时卸载行完成回调，输出路径不做额外的行文本拼接。

## 支持的 Markdown 结构

块级：

| 语法 | 呈现 |
| --- | --- |
| `# 标题` … `######` | 强调色加粗；一级标题加下划线 |
| `- ` / `* ` / `+ ` / `1. ` 列表 | 无序列表标记在视图中替换为 `•`（强调色），有序列表保留编号并着色；缩进层级按源空格保留 |
| `> 引用`（可嵌套） | 正文变淡 |
| ```` ``` ```` / `~~~` 围栏代码块 | 围栏（开始/结束的 ``` 行）在视图中隐藏不占行，代码行整行浅底色显示，形成连续的代码块 |
| `---` / `***` / `___` 分隔线 | 变淡 |
| `\| a \| b \|` + `\| --- \| --- \|` 表格 | 视图重排为带边框表格：`┌─┬─┐` 顶边框、`│` 表头（加粗、强调色底纹）、`├─┼─┤` 分隔线、数据行、`└─┴─┘` 底边框；列宽按每列最宽内容对齐（CJK 按 2 列宽），超出终端宽度时按最宽列递减收缩；随输入行实时更新，结束时定型；边框线与表头底纹用矢量绘制，水平/竖直线连续无接缝，表头底纹只覆盖表格宽度而不横贯整个终端 |

段落：普通段落文本按终端宽度自然折行显示，行内样式同样生效；空行分隔段落。项目符号和代码块的改写只影响视图，模拟器里的源文本不变，复制/查找仍得到原始 Markdown。

行内（标记字符在视图里隐藏、源文本保留）：

- `**粗体**`、`__粗体__`
- `*斜体*`、`_斜体_`（下划线遵循 CommonMark 词内规则，`snake_case` 不触发）
- `~~删除线~~`
- `` `行内代码` ``（底色块）
- `[链接文字](https://…)`（强调色 + 下划线，仅显示链接文字）
- 表格行里的 `|` 隐藏，只保留单元格文本与列间空格；`| --- |` 分隔行不显示文字，改画一条横向分隔线；表头加粗。

反斜杠转义（`\*`）被尊重；未闭合的标记按普通文本处理。

## 行为细节

- 识别在模拟器的输出层按"完成的行"进行（`internal/term` 的 `SetLineComplete` 钩子），因此对本地 shell、SSH、telnet 和所有外部命令的 stdout/stderr 一视同仁。
- 文本不被修改：复制、查找、导出日志拿到的都是原始 Markdown 文本；查找命中的仍是源文本。
- 行被改写、屏幕被清空（`CSI 2J` 等）时样式同步失效/重置，不会残留。
- 软换行（自动折行）按逻辑行生成样式，重新分列后仍按逻辑行对齐。
- 每个终端最多记住 4096 个已装饰逻辑行，超出按插入顺序淘汰；只扫描已完成的行，且同一行重复上报（同一逻辑行内容未变）不会重复推进围栏/表格状态。

## Markdown 引用图片

- 独立成行的 `![alt](path)`（可带 `"title"`）会读取本地图片并显示：支持 PNG / JPEG / GIF / WebP（透明通道保留）。
- 路径解析：绝对路径、`~/`、`file://` 本机 URL；相对路径按 shell 当前工作目录（OSC 7 报告的本地目录）解析，没有本地目录或远程会话时不解析。`http(s)://`、`data:` 等非本地路径不加载，回退显示原始 Markdown。
- 图片按终端宽度等比缩放，最多 24 行；单文件 ≤16MB、解码像素 ≤2000 万，超过位图预算（200 万像素）时先等比降采样。读取/解码失败、文件不存在或非图片时回退显示原文。只接受普通文件：打开前先 stat 拒绝目录、FIFO/设备等非普通文件，避免命名管道阻塞渲染线程；SSH/telnet 等远程会话完全不解本地图片（包括绝对路径、`~/` 和 `file://`），仅本地会话可读；Windows 的 `file:///C:/...` 会正确转成盘符路径。
- 与 Mermaid/LaTeX 一样在后台线程加载、替换源行显示；源文本保留在模拟器里可查找复制，图片行之外的输出照常显示。

## LaTeX 与 Mermaid 图形块

- ```` ```mermaid ```` 围栏（可直接输出，也可出现在 Markdown 文档内）、无围栏的独立 Mermaid 图（`cat diagram.mmd` 或 `echo 'graph TD; A-->B'`，以 `graph`/`flowchart` 加方向或 `sequenceDiagram` 等图类型关键词开头，随后的空行或非图内容结束图形块，单行用分号分隔语句）以及 `$$...$$` / `\[...\]` 的 LaTeX 数学块会被识别为图形块。
- 图形块在后台渲染为**透明背景位图**：LaTeX 用 `github.com/luo-studio/go-tex`（KaTeX 兼容，纯 Go），Mermaid 用 `github.com/zkrebbekx/go-mermaid` + `raster`。墨色跟随终端前景色，Mermaid 主题跟随终端明暗。
- 位图按设备像素比（`canvas.PixelScale()`）渲染并与设备像素对齐（左上角吸附到设备像素网格），以 1:1 绘制，避免缩放/亚像素采样把笔画变细。独立公式字号取单元格高度的 1.75 倍，行内公式 1.1 倍。
- go-tex 的符号表索引是惰性构建且没有加锁，并发渲染多个公式会触发 `fatal error: concurrent map writes`；`internal/richtext/math.Render`/`Size` 用包级互斥锁串行化 go-tex 调用（单个公式几毫秒，串行开销可忽略）。
- LaTeX 位图由 `internal/richtext/math/canvas.go` 直接遍历 go-tex 的 DisplayList 绘制（`tex/fonts` 的内嵌 KaTeX 字体 + `tdewolff/canvas`）：go-tex 自带的 `tex/render`/`canvasr` 把字形大小按“点”转毫米（0.3527 倍）而坐标按毫米放置，导致字形只有脚本字号的 35%（间距被拉大、根号横线脱离、笔画极细）；本项目渲染器修正该单位换算并重新渲染，字形填满其 em。
- Mermaid 中文（以及其它非拉丁）标签：go-mermaid 的 PNG 管线固定用内嵌 Arimo 字体，无 CJK 字形，中文会变成方框。渲染 Mermaid 时先取出 SVG，去掉 `<text>` 后光栅化图形，再由 `internal/richtext/mermaid/text.go` 自行绘制文字：拉丁字符用内嵌 Arimo，缺字形时回退到系统 CJK 字体（macOS: PingFang/STHeiti/Songti/Arial Unicode；Linux: NotoSansCJK/wqy；Windows: 微软雅黑/黑体/宋体），找不到则保持原行为。
- 渲染完成后，源行在视图里替换为等比缩放后的图片（宽度不超过终端宽度，最多 24 行），滚动、折行后仍锚定在原来的位置；源文本仍保留在模拟器里，查找/复制/导出日志仍得到原始文本。表格的每个合成显示行（顶边框/表头/分隔线/正文/底边框）映射回实际源行，选中或复制渲染后的表格得到原始 Markdown 行。投影条目在源行滚出保留缓冲区后被裁剪，投影状态（以及它带来的滚动/折行限制）不会永久保留；每帧按行缓存装饰结果，背景与文字两遍绘制不再重复计算。
- 渲染中或渲染失败（语法错误、未知图类型、超限）时显示原始文本；不会留下半成品图片。超过 64 行的表格/Mermaid/LaTeX/独立图块不会渲染或被隐藏，而是保留全部源行（`Block.Truncated`）。LaTeX 和 Mermaid 在分配画布前先按目标像素数检查 `MaxBitmapPixels`（200 万像素），过大的公式或图直接回退原文而不是先分配大位图。
- 目前图形块投影只在「命令块」关闭时生效（两者同开时图形块按源文本显示）；alt screen 与同步更新（DECSET 2026）期间不替换。
- 投影视图与共享的 `commandView` 协同：新建终端默认跟随实时输出（`follow=true`），滚轮/PageUp/PageDown/滚动条/选区拖动/回车输入都会走投影滚动并按图形块展开后的显示行做锚点换算；视图锚点还记录 `anchorGraphic`（图形块内已滚过的合成行数），因此在图片中间小幅上下滚动会逐行移动而不会弹回块首或卡住；滚到图片中间时位图按可见行偏移继续绘制，不会空白。
- 行内 `$...$` 与 `\(...\)` 公式（包括 Markdown 文本中的行内公式）：渲染为透明 PNG，覆盖在源 `$...$` 文本所在的单元格上（源文本在模拟器里保留，可查找/复制）；按公式的基线下沉对齐该行文字。`$HOME`/`$5` 等被判定不是公式时不处理。跨软换行的行内公式只在起始行绘制一次（续行隐藏源单元格但不重复贴图）。渲染中或失败仍显示源文本。
- Markdown 代码围栏为 mermaid 时按图形块处理，其余代码围栏仍按代码块样式显示。

完整方案与决策见 `docs/plans/terminal-rich-output.md`。

## 测试示例（注意 shell 引用）

`$$` 与 `\` 在 shell 里会被解释，测试时要让它们原样到达终端：

- bash：`echo '$$x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}$$'`（单引号阻止 `$$` 被展开为进程号；bash 内建 echo 默认不解释反斜杠）。
- zsh：`printf '%s\n' '$$x = \frac{-b \pm \sqrt{b^2 - 4ac}}{2a}$$'` 或 `echo -E '...'`（zsh 的内建 echo 会把 `\f` 解释成换页符，即使参数在单引号里；`-E` 关闭转义解释）。
- 多行示例用 heredoc：`cat <<'EOF' ... EOF`（带引号的 EOF 阻止展开），例如：

  ```sh
  cat <<'EOF'
  $$\int_0^\infty e^{-x^2} dx = \frac{\sqrt{\pi}}{2}$$

  ```mermaid
  graph TD
   A-->B
  ```
  EOF
  ```

- 双引号里的 `$$` 会被 shell 展开成 PID，`\f` 在 zsh 的 echo 中会变成换页符，终端收到的已不是公式源码。

## 代码位置

- `internal/richtext/richtext.go`：Markdown 行扫描与内联解析（纯 Go，无 UI 依赖）。
- `internal/term/terminal.go`：`SetLineComplete` 行完成回调。
- `internal/workbench/terminal_richtext.go`：终端侧状态、行装饰计算与单元格样式合并。
- `internal/workbench/termview.go`、`terminal_paint.go`：行缓存应用装饰、绘制代码块整行底色。
- 设置接线：`workbench.go`、`persist.go`、`settings_paint.go`、`settings_search.go`、`settings_reset.go`、`ai_settings_catalog.go`、`ai_settings_write.go`、`broadcast.go`、`terminal.go`（`configureTerminal`）与三语 i18n。
- 测试：`internal/richtext/richtext_test.go`、`internal/workbench/terminal_richtext_test.go`。
