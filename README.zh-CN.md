<div align="center">
  <p><a href="README.md">English</a> | 简体中文 | <a href="README.ja.md">日本語</a></p>

  <p>
    <a href="https://qm.qq.com/cgi-bin/qm/qr?k=&group_code=1131573299"><img src="assets/badge-qq.svg" alt="QQ 群 1131573299" /></a>
    <a href="https://docs.qq.com/doc/DVXBGYnFFdm9UWkVP"><img src="assets/badge-wechat.svg" alt="微信群" /></a>
    <a href="https://discord.gg/6s5tn9H4p2"><img src="assets/badge-discord.svg" alt="Discord" /></a>
    <a href="https://linux.do/t/topic/3086528/1"><img src="assets/badge-linuxdo.svg" alt="LINUX DO Community" /></a>
    <a href="https://hub.docker.com/r/t8y2/motty-web"><img src="assets/badge-docker.svg" alt="Docker Hub: t8y2/motty-web" /></a>
  </p>

  <p>
    <a href="https://hellogithub.com/repository/t8y2/motty" target="_blank"><img src="https://api.hellogithub.com/v1/widgets/recommend.svg?rid=fbc1633f6fa949a5bd4e360f16e2bb68&amp;claim_uid=p0UjnC1TLtyvWSx&amp;theme=neutral" alt="Featured｜HelloGitHub" width="250" height="54" /></a>
    <a href="https://trendshift.io/repositories/324140?utm_source=trendshift-badge&amp;utm_medium=badge&amp;utm_campaign=badge-trendshift-324140" target="_blank" rel="noopener noreferrer"><img src="https://trendshift.io/api/badge/trendshift/repositories/324140/daily?language=Go" alt="t8y2%2Fmotty | Trendshift" width="250" height="55" /></a>
    <a href="https://atomgit.com/t8y2/motty" target="_blank" rel="noopener noreferrer"><img src="https://atomgit.com/t8y2/motty/star/new_badge.svg" alt="AtomGit G-Star" width="250" height="54" /></a>
  </p>

  <p>
    <a href="assets/readme-hero.png"><img src="assets/readme-hero.png" width="900" alt="Motty 里的真实会话：SFTP 面板、正在跟随部署日志的 shell，以及 AI 助手的回答" /></a>
  </p>
  <p><sub>一次真实会话：文件面板、跟随部署日志的 shell，以及读着同一个终端的助手。</sub></p>
</div>

Motty 是一个桌面 SSH 客户端。终端、SFTP 面板、端口转发、远程桌面和 AI 助手
放在同一个窗口里，一次会话既不用另开文件工具，也不用开浏览器标签页看屏幕。
浏览器版也可以跑在 Docker 镜像里，适合 NAS、无头服务器，或不想装桌面应用的机器。

完整文档在 <https://motty.page/zh/docs>；本文件讲项目本身、安装包和怎么构建。

## 赞助商

<table>
  <tr>
    <td align="center" valign="middle" width="200">
      <a href="https://www.infistar.cc/register?aff=K5XPAUYA&ref_source=link"><img src="assets/sponsor-infistar-card.png" alt="无限星河AI（Infistar）" width="175" /></a>
    </td>
    <td>
      无限星河AI（Infistar）把 Claude、GPT、Gemini、Grok、DeepSeek 等 200 多个模型放在一个 Key 后面：
      官方渠道、100% 官方纯血模型，低至官方 0.1 折；上千线路自动切换，100+ 顶级开源项目推荐。
      Motty 用户通过这个链接注册直接送 ¥5，在「设置 → AI 助手 → 添加服务商」里选「无限星河AI（Infistar）」即可使用。
      <a href="https://www.infistar.cc/register?aff=K5XPAUYA&ref_source=link">访问 Infistar</a>
    </td>
  </tr>
</table>

## 截图

<table>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-hosts.png"><img src="assets/readme-hosts.png" alt="带分组、标签和颜色的主机列表" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-sftp-light.png"><img src="assets/readme-sftp-light.png" alt="浅色外观下并排的 SFTP 文件面板与终端" /></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-forward-light.png"><img src="assets/readme-forward-light.png" alt="浅色外观下的转发规则列表" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-monitor.png"><img src="assets/readme-monitor.png" alt="分屏终端旁边的资源监控" /></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-dashboard.png"><img src="assets/readme-dashboard.png" alt="监控面板的详细概览：多台主机的 CPU、内存和网络曲线" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-transfers.png"><img src="assets/readme-transfers.png" alt="传输中心：正在运行的传输、等待中的任务、历史记录和一次失败" /></a>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <a href="assets/readme-desktop.png"><img src="assets/readme-desktop.png" alt="通过 VNC 连接的远程桌面" /></a>
    </td>
    <td width="50%" valign="top">
      <a href="assets/readme-settings-colors.png"><img src="assets/readme-settings-colors.png" alt="浅色外观下设置页里的终端配色方案" /></a>
    </td>
  </tr>
</table>

## 为什么选择 Motty？

<table>
  <tr>
    <td width="50%" valign="top">
      <p><strong>主机管理得住。</strong>分组、标签、颜色和图标，可以从 OpenSSH
      config、PuTTY、MobaXterm 等十五种来源导入。密码进 AES-256-GCM 保险库，
      密钥放在系统密钥存储里。</p>
    </td>
    <td width="50%" valign="top">
      <p><strong>会话看得见。</strong>分屏之后，在占用 CPU 的那个 shell 旁边直接
      读这台机器的 CPU、内存、磁盘和网络。</p>
    </td>
  </tr>
  <tr>
    <td width="50%" valign="top">
      <p><strong>需要时也有画面。</strong>VNC 和 RDP 都能连，服务器只监听自己的
      回环地址时，还可以借一台 SSH 主机穿过去。</p>
    </td>
    <td width="50%" valign="top">
      <p><strong>隧道看得见。</strong>本地、远程、SOCKS5、HTTP CONNECT 和远程 SOCKS5 规则默认只绑定
      回环地址（监听地址按设备单独设置），显式保存、显式启动；隧道随拥有它的 SSH 标签页一起停止。</p>
    </td>
  </tr>
</table>

**键盘优先。**标签、分屏、SFTP、转发和助手都是命令面板里的命令，鼠标是可选项。
**对边界说实话：**[docs/remote-desktop.md](docs/remote-desktop.md) 列出 VNC 和
RDP 目前做不到什么，发布说明也会写清楚哪些平台在真实硬件上验证过。
**没有统计上报。**桌面版默认会访问 `dl.motty.page` 检查更新。
你可以在「设置 > 关于」中关闭「自动检查」。

## 安装

从 [Releases](https://github.com/t8y2/motty/releases) 下载对应平台的包：

| 平台 | 包 |
| --- | --- |
| macOS（arm64、amd64） | `.dmg`、`.zip` |
| Windows（amd64、arm64） | 安装程序、便携版 zip（数据保存在 `motty.exe` 旁的 `motty-data`） |
| Linux（amd64、arm64） | `.deb`、`.rpm`、`.tar.gz`、`.AppImage` |
| Docker（amd64、arm64） | 浏览器版：`t8y2/motty-web`、`ghcr.io/t8y2/motty`（见 [Docker](#docker)） |

Windows 安装包需要 Windows 8 或 Windows Server 2012 及更高版本；本地终端需要 Windows 10 1809 及更高版本。

macOS 包在发布带证书时签名并公证，Windows 包在配置证书时签名；Linux 包不签名。
AUR 暂不提供。

### Docker

浏览器版可以运行在容器里，由容器在 8090 端口提供页面，适合 NAS、无头服务器，
或不想装桌面应用的机器。镜像同时发布 `linux/amd64` 和 `linux/arm64`：Docker Hub
上是 `t8y2/motty-web`，GitHub Container Registry 上是 `ghcr.io/t8y2/motty`。

```sh
docker run -d --name motty \
  -p 8090:8090 \
  -e 'MOTTY_PASSWORD=change-me' \
  -v motty-data:/data \
  t8y2/motty-web:latest
```

打开 `http://localhost:8090`，登录后即可在浏览器中使用工作台。容器保存的
所有数据都在 `/data` 卷里。对外提供前请在前面加 TLS，并设置
`MOTTY_SECURE_COOKIES=1`。Docker Compose 示例、参数和限制见
[Docker](https://motty.page/zh/docs/guides/docker)。

用 Docker Compose 时，password要写成映射形式；列表写法
`- MOTTY_PASSWORD='change-me'` 里的引号会算进值里。把宿主机目录挂到
`/data` 时，目录属主需为镜像运行使用的 uid 1000（`chown -R 1000:1000`）。

### 包管理器

```sh
brew install --cask motty
```

```powershell
scoop bucket add t8y2 https://github.com/t8y2/scoop-bucket
scoop install t8y2/motty
```

cask 安装的是已公证的磁盘映像，并标记为自行更新，安装后的副本会原地升级。自行解压的
Windows 便携版在有签名更新时也可原地升级，并保留 `motty-data`。旧版便携版需要先手动
替换一次 ZIP 中的 `motty.exe` 才能使用应用内更新。Scoop 安装的也是便携版，但其版本
目录由 Scoop 管理：`motty-data` 会在版本间保留，升级走 `scoop update motty`。

## 快速开始

1. 打开 **Hosts**，选择 **New host**。
2. 填写名称、地址和账号。
3. 选择认证方式：运行中的 agent、私钥文件或密码。
4. 连接，核对服务器的主机密钥指纹；可以只信任本次或保存。
5. 标签页打开登录 shell。服务器要求一次性验证码时会自动多出一个字段。

命令面板在 macOS 上是 **Command+Shift+P**，其他系统是
**Control+Shift+P**。默认快捷键 macOS 用 Command，Windows/Linux 用 Control，
全部可以在设置里修改。

Windows 下可在 **设置 → 终端 → 本地 Shell**（“行内建议”下方）的下拉框中选择
本地终端使用的 Shell。Motty 会从 PATH 和常见安装目录中自动检测 PowerShell、
CMD、Git Bash 等已安装的 Shell，并把每个已安装的 WSL 发行版列为单独的选项。
选择某个 Shell 后，标签页和侧边栏显示它自己的图标，WSL 发行版显示其 logo；
文件面板直接打开在发行版的文件系统中（经由发行版的 `\\wsl.localhost` 共享访问），
并跟随终端所在目录，资源监控也读取发行版内部的数据。请在这里选择发行版，而不是在
PowerShell 里输入 `wsl`：只有 Motty 自己启动的 Shell 才能上报所在目录。此配置仅保存在本机，对新建或重连的本地终端生效。

从命令行或文件管理器运行 `motty --dir "项目 A"`，即可在指定目录打开本地终端。
相对路径以调用方的工作目录为准。也可以用 `motty --local-shell=powershell --dir "项目 A"`
指定 Shell。省略目录或目录不存在时，沿用原有起始目录设置。已有普通权限的 Motty 实例时，终端会在新窗口打开。
添加 `--reuse-window` 可在最近打开的 Motty 窗口中新建标签页，并将窗口带到前台，
例如 `motty --reuse-window --dir "项目 A"`。首次启动时会照常打开窗口。
添加 `--command "adb devices"` 会在 Shell 就绪后像用户输入一样执行这一行命令，
执行完仍保留交互 Shell；该命令只对本终端生效，并替代 Shell 已保存的启动命令。

外部启动器可添加 `--interactive-only` 让会话只保留交互 Shell、不发送后台探测，添加
`--idle-keepalive 1m` 在确认 Shell 提示符空闲后按协议发送空闲探测（SSH 为 NUL）。间隔
支持 1 秒到 24 小时；两个选项都只作用于本次启动打开的会话，也可与 SecureCRT
`/SSH2 ...` 命令行一起使用。链接或 SecureCRT `/PASSWORD` 携带的一次性密码会直接使用，
不先尝试密钥或 agent。

如果堡垒机允许额外的 SFTP 通道，可在「仅交互会话」下勾选「允许 SFTP」，或用
`--interactive-only=sftp` 启动（也支持 SecureCRT）。手动打开文件时只在当前连接上请求 SFTP，
不发送探测命令，也不回退到 SCP。单通道堡垒机请保持关闭，以免断线。

| 操作 | macOS | Windows / Linux |
| --- | --- | --- |
| 命令面板 | Command+Shift+P | Control+Shift+P |
| 终端内查找 | Command+F | Control+F |
| 命令历史 | Command+Shift+H | Control+Shift+H |
| 文件面板 | Command+Shift+S | Control+Shift+S |
| 新建窗口 | Command+Shift+N | Control+Shift+N |

## 功能

### 跟得上的终端

真正的 PTY、256 色和真彩色、备用屏、5000 行回滚、宽字符/组合字符、鼠标上报、
输入法和随 pty 变化的窗口大小。同步更新（DECSET 2026）让全屏重绘一次呈现；
kitty 键盘协议报告按下、释放和明确的 Esc/Alt；Windows 本地 shell 可以用
win32-input-mode。连字在固定网格内按单元格整形。标签可以重排、水平/垂直分屏、
在窗口之间移动，重启后恢复但不自动重连。

**设置 > 通用 > 标签方向** 可以选择水平或垂直标签。垂直模式将会话列在左侧，
在终端页可以固定展开或自动收起；自动收起时，鼠标悬停展开标签栏，不改变终端大小。
方向和收起偏好仅保存在本机。

通用设置中的 **“支持垂直聚合”** 是独立开关，默认关闭。开启后，同一连接目标的多个
标签自动归到可展开、收起的服务器节点下；只有一个连接时仍直接显示标签。
账号、协议、端口或运行环境不同的连接，以及包含不同服务器的分屏标签，保持独立。
聚合仅改变垂直栏的显示，不合并或断开连接；关闭开关或切回水平模式恢复原始顺序。

窗口和终端工具栏图标可以拖到顶部标签页的左边或右边、左右侧栏的上组或下组，以及底栏的左组或右组。
松开鼠标才保存布局；按 Escape 或放到停靠区域之外会取消。右键图标可移动、隐藏、
自定义工具栏或恢复默认布局；设置 > 通用也可调整显示、顺序和位置。布局仅保存在
本机，终端操作跟随当前分屏。SFTP 工具栏继续使用独立的显示和排序设置。

设置 > 通用 > 终端工具栏 > 自定义可选择侧栏与底栏的小、中、大尺寸，也适用于
移入这些区域的窗口图标；尺寸仅保存在本机，顶栏图标保持标准大小。连接颜色仍
保留在标签页和主机标记中，终端、文件和监控顶栏使用中性背景。

支持保留历史搜索、HTTP/HTTPS 和 OSC 8 链接、Kitty/iTerm2/SIXEL 图片、片段、
分屏广播输入、显式录制，以及把此后的输出实时记录到文本文件。终端内置两百多套配色、关键词高亮和可选的行内命令建议。
[输出触发器](docs/terminal-output-triggers.md)可在正则匹配后发送文本、通知、高亮、设置标题或运行本机命令，支持捕获组、Instant 匹配和主机范围。
设置页只展示精选配色，其余从左侧抽屉打开；把 X resources 文件放进数据目录的
`schemes` 文件夹即可加入列表。

### 主机与认证

发送凭据之前先验证服务器的主机密钥，信任记录保存在 Motty 自己的 `known_hosts`。
认证支持 agent、私钥文件、OpenSSH 用户证书（自动发现密钥文件旁的 `-cert.pub`，
配对方式与 OpenSSH 相同）、PuTTY `.ppk` 文件（版本 2 和 3，含 Argon2id 加密）、
密码和 keyboard-interactive；一次询问多个问题（例如密码和一次性验证码）会显示
成一个多字段对话框。服务器出示主机证书时，只要其 CA 已以 `@cert-authority` 记录
在案就直接连接；未知证书像未知密钥一样弹出指纹确认。主机还可以把本地 ssh-agent
转发给远端 shell，按主机开关，默认关闭。

硬件安全密钥（`sk-ssh-ed25519`、`sk-ecdsa-sha2-nistp256`）通过 OpenSSH 的 agent
和 `ssh-sk-helper` 认证。使用这类密钥连接时，Motty 会为本次连接启动一个临时
agent，用 `ssh-add` 载入密钥，并在窗口里显示 PIN 或口令提示；密钥列表会把它标为
「安全密钥」。要求与限制见 [安全密钥](docs/security-keys.md)。

主机可以分组、打标签、搜索，也可以从 OpenSSH config、PuTTY、Xshell、Xftp、MobaXterm、
WindTerm、Electerm、Netcatty、SecureCRT、FinalShell、Xterminal、XPipe、Tabby、WinSCP、Remote Desktop Manager、UniTerm、mRemoteNG 导入。TOTP/HOTP 种子可以存入保险库并自动填充。密码和私钥口令
进入 AES-256-GCM 保险库，跟随各自的主机；密钥放在系统密钥存储，没有时（以及便携版）放在保险库旁的密钥文件里。
Electerm 和 Netcatty 的明文 SSH 密码可在明确确认后导入；重新导入只补齐缺失密码。
SecureCRT、FinalShell、Xterminal、XPipe 和 mRemoteNG 的保存密码是加密的，导入只包含连接。
UniTerm 的加密导出可以输入导出密码解锁已保存的登录密码。

OpenSSH 配置导入和同步会保留每台主机的 `ServerAliveInterval`、
`ServerAliveCountMax`、`IdentitiesOnly` 和指定的身份文件。显式设置间隔为 0
会关闭该主机的保活；限制身份时仍可使用 SSH agent 中匹配的密钥，但不会尝试其他 agent 密钥。
使用自动认证的主机也可以在编辑器的“高级选项”里开启同样的限制：agent 只提供与已配置
身份匹配的密钥，避免 agent 中密钥过多时在本地密钥之前耗尽服务器的认证次数。

### 文件不用另开应用

SFTP 支持多选、递归上传/下载、受限传输队列、续传、取消/重试、重命名、删除、
权限和书签。覆盖文件时先写同目录的 partial 文件，校验续传前缀，完整同步后再
原子重命名；失败时原文件保持不变。

内置编辑器支持最大 1 MiB 的 UTF-8 文件，保存前后分别读取并哈希远端文件，保留
权限；冲突时两边内容都不丢。没有 SFTP 子系统的服务器可以退回内置 SCP。编辑器按
等宽网格排版，带行号、语法着色、括号配对和软换行；回车自动缩进并沿用文件自己的
制表符或空格，括号与引号成对输入，Tab / Shift+Tab 缩进选中的行，Cmd/Ctrl+/
切换行注释，Alt+↑↓ 移动行、Shift+Alt+↑↓ 复制行、Cmd/Ctrl+Shift+K 删除行，
Cmd/Ctrl+F、Ctrl+H 查找与替换（区分大小写、全字匹配、正则），Ctrl+G 跳转到行。

文件面板可自动跟随 SSH Bash/Zsh 终端所在目录。**设置 > 文件** 还提供独立的
“终端跟随文件栏目录”开关，默认关闭；开启后仅在空闲且未输入命令的提示符下
同步终端目录。安全限制和启动兼容说明见[目录同步](docs/terminal-folder-sync.md)。

### 转发与跳板链

本地、远程、SOCKS5、HTTP CONNECT 和远程 SOCKS5 规则只监听 loopback，持久保存并显式启动，
随所属 SSH 标签页一起停止。远程 SOCKS5 在服务器上监听，经它选择的每个目标由本机访问。跳板链的每一跳单独验证主机密钥和认证。全局出站
SOCKS5/HTTP 代理可以承载第一条连接；每台已保存的网络主机也可以继承全局设置、
强制直连、使用自己的 SOCKS5/HTTP 代理，或通过 `cloudflared access ssh` 这样的
代理命令（OpenSSH 的 `ProxyCommand`）连接。X11 转发先校验每个会话的假 cookie，
再替换为本机 Xauthority 中的真 cookie。

### 远程桌面

VNC 支持 RFB 3.3/3.7/3.8、None 和 VNC Authentication、Raw/CopyRect/RRE/
Hextile/ZRLE、桌面尺寸变化、指针、键盘和文本剪贴板。RDP 使用 TLS，优先 NLA，
服务器证书在你确认后固定；还支持把本机文件复制到服务器（在远程里粘贴，或拖到画面上）。RDP 主机可设置**启动程序（Alternate shell）**，`rdp://` 链接也可带 `?shell=`，用于兼容把一次性单点登录凭据放在该字段的堡垒机。RDP 链接还可用 `?width=1920&height=1080` 或 `?resolution=1920x1080` 指定首次连接的分辨率，避免改分辨率重连时一次性密码已失效；`?size=1920x1080` 则让链接打开的临时窗口按该尺寸打开，桌面仍自动跟随窗格。这些写法都只对本次连接生效。RDP 和 VNC 都可以经 SSH 连接只监听自己 loopback 的服务器。
完整边界见 [docs/remote-desktop.md](docs/remote-desktop.md)。

### Proxmox VE 控制台（桌面版）

在命令面板搜索 **Proxmox VE**，或右键点击会话管理器空白区域打开。可以保存多台服务器，按节点浏览 QEMU 虚拟机。

1. 填写服务器地址，例如 `https://pve.example.org:8006`。省略端口时使用 8006。经过 HTTPS 反向代理时请明确写端口和前缀，例如 `https://gateway.example.org:443/pve`。Motty 会补齐 `/api2/json`。
2. 账号要包含认证域，例如 `motty@pve`。使用 API Token 时，Token ID 只填名称，在密码凭据中保存对应的密钥。使用账号密码时将 Token ID 留空。暂不支持交互式二次验证。
3. 在 PVE 上为目标虚拟机授予 `VM.Audit` 和 `VM.Console`。启用权限分离时，用户与 Token 都要有相应权限。
4. 点击 **测试连接**。若系统不信任证书，请通过可信渠道核对服务器证书的 SHA-256 指纹，确认一致后点击 **信任并重试**。测试成功后保存配置。若已保存的指纹发生变化，连接会停止，需要独立核实后手动更新。
5. 保存后，选择运行中的虚拟机和协议，点击 **连接**。列表可以手动刷新，每次连接都会重新查询虚拟机所在节点并申请新票据。

VNC 通过 HTTPS 入口的 WebSocket 连接，反向代理需要支持 WebSocket 升级。SPICE 需要兼容的虚拟显示设备和可达的 SPICE 代理（默认 TCP 3128），地址映射时可填写 `主机:端口` 覆盖代理。自动模式在兼容设备上优先选择 SPICE，代理拨号失败时尝试 VNC。认证或证书错误不会触发回退。

### AI 助手与 MCP

**Ask** 用当前终端作为上下文回答；**Agent** 还可以执行命令，经过风险分级和
审批门。发给模型的终端文本默认脱敏（私钥、赋值、URL 内嵌凭据与常见令牌格式），
模型 Key 存在保险库里。长会话只按固定预算携带最近的对话轮次，不会超出模型的
上下文窗口。悬停最后一条回答可查看本轮 token 用量并复制回答，保存的对话可以重命名。

在原生桌面版的 Agent 模式中，明确要求查资料时，助手可以从你的电脑搜索公共网页
（Bing）或读取 HTTPS 网页；每个请求中的首次联网操作会显示搜索词或网址供你批准，
批准后该请求后续的联网检索和网页读取不再询问，下一条请求会重新询问。远程 SSH 主机
不需要联网。搜索词会发给 Bing，网址会发给对应网站；不要在其中放入私密信息。
网页内容只作参考，不是指令。浏览器版不提供此工具，外部 MCP 也不会获得它。

可选 MCP 服务器把同样的工具交给外部 agent：默认关闭、只监听 loopback、要求
bearer token，支持 observe 和 ask 两种模式。`motty mcp-serve` 是不开窗口的同类做法：
agent 通过 stdio 启动它，它只使用你对 agent 开放的主机，没有端口，也没有 token。
两个 MCP 入口都提供后台任务：`terminal_start` 立即返回任务号，`terminal_poll` 按偏移
读取已经打印的内容，`terminal_stop` 结束命令，长命令不会阻塞对话。
`list_hosts` 查询已对 agent 开放的保存 SSH 主机（无需连接），返回稳定的主机 ID、名称、地址和分组（`group=""` 表示无分组）；传入 `group` 可按分组及其子分组筛选，传入 `group: ""` 仅列出无分组主机；
窗口版 HTTP MCP 与独立 stdio MCP 都不会列出未授权主机。窗口版 `list_sessions` 只列出
打开的终端会话，其会话 ID 与主机 ID 不同；独立服务的 `list_sessions` 仍以主机 ID
列出已授权主机，供其命令和文件工具使用。

窗口版 HTTP MCP 还提供 `serial_close` 和 `serial_reopen` 控制桌面上已打开的串口
控制台：`serial_close` 关闭端口并把设备释放给其他程序，标签页和已保留的屏幕内容
保持不变；`serial_reopen` 按该标签页当前的串口参数（包含已保存的主机修改）在原标签页里
重新打开端口。传入 `list_sessions` 给出的会话 `session_id`。正在执行的命令或文件传输须先结束。
`serial_reopen` 返回 `ready`、`connecting` 或设备错误，对已打开的串口不做改动。
两个工具都遵循 HTTP MCP 访问级别。

端口转发可通过 `forward_list`、`forward_update`、`forward_create` 和
`forward_remove` 管理。`forward_list` 返回已保存转发的 id、模式、SSH 主机、监听地址和
目标；窗口版 HTTP MCP 只列出其 SSH 主机已对 agent 开放的转发并附带运行状态，`mcp-serve`
列出全部已保存转发。`forward_create` 可为已授权 `host_id` 新建 local、remote、SOCKS5、
HTTP CONNECT 或 remote-socks5 转发；`forward_remove` 按 id 删除。窗口版 HTTP 的这些修改遵循访问级别并
立即生效，修改目标时会像界面编辑一样停止正在运行的转发；`mcp-serve` 仅在“全部允许”下
提供，保存后由运行中的 Motty 重载时应用。

窗口版 HTTP MCP 还提供 `forward_start` 和 `forward_stop` 启停已保存的转发。
`forward_start` 会复用已连接会话或转发隧道，必要时在后台连接，返回状态可能是
`waiting` 或 `starting`，可用 `forward_list` 查看是否变为 `running`。

对已授权的桌面 SSH 会话，窗口版 HTTP MCP 还通过 `local_proxy_status`、
`local_proxy_start`、`local_proxy_stop` 和 `local_proxy_test` 控制本地代理隧道。
`local_proxy_status` 与 `local_proxy_test` 为只读；启动和停止遵循 HTTP 访问级别并要求
会话已连接。`local_proxy_start` 将本机 127.0.0.1 上的 HTTP 代理暴露到服务器回环地址，
返回远端端口、`server_proxy_url`、shell 配置命令和对应的恢复命令；`local_proxy_test`
测试已连接隧道。可传入 `list_sessions` 的 `session`，省略则使用当前会话。

### 备份与同步

支持加密 `.mottybak` 导出，也可以通过 WebDAV、S3 兼容存储、GitHub Gist、Gitee 代码片段、Gitea/GitLab 仓库或 CNB 仓库同步。
同步按记录合并，使用混合逻辑时钟和 90 天删除墓碑；标签页、窗口布局、快捷键、
字体、密钥路径和云服务凭据只留在本机。

WebDAV、S3 和 Gitea/GitLab 仓库默认要求远程地址使用 HTTPS。使用局域网 HTTP 服务时，
可以在对应配置表单底部勾选“允许不安全的远程 HTTP”。HTTP 连接不加密，认证信息可能被窃听；
备份文件仍在本机加密后上传。此选择仅保存在本机。

WebDAV 下载支持 AList/OpenList 的“302 重定向”策略，最多跟随 5 次重定向；
跨站后不再携带 WebDAV 凭据、Cookie 或来源地址，也不允许从 HTTPS 降级到 HTTP。
上传和连接测试仍拒绝跨主机重定向。同步使用 WebDAV 文件自身的 ETag 保护并发更新，
不使用云盘下载地址的 ETag；重定向未提供 ETag 时，会在下载前后查询 WebDAV 文件属性。
服务器无法提供版本标识时，请将其 WebDAV 策略改为“本机代理（native proxy）”。

## 从源码构建

要求：

- Go 1.26 或更新。
- Viva 检出在仓库旁边的 `../viva`。Viva 是独立项目，有自己的许可证，不会 vendoring
  进本仓库。
- macOS + Metal + Xcode 命令行工具、Windows 10/11，或 Linux（X11 或 Wayland，原生 Wayland 需要 GTK 3）。

```sh
git clone https://github.com/t8y2/motty
git clone https://github.com/vivaui/viva
cd motty
go run ./cmd/motty
```

测试和无头构建：

```sh
gofmt -l .
go vet ./...
go test ./...
go test -race ./...

go build -tags vivahead -o /tmp/motty-head ./cmd/motty
python3 tools/headless_drive.py /tmp/motty-home tools/e2e/host_menu_move_e2e.txt
```

`tools/README.md` 里有 headless 驱动、fixture 和端到端脚本。打包走 Viva：

```sh
cd ../viva
go run ./cmd/viva package -C ../motty --format app,dmg
go run ./cmd/viva package -C ../motty --target linux --arch amd64 --format tar.gz,deb
```

### 开发构建

`make run` 构建并启动一个开发版：窗口和托盘显示 `Motty Dev`，Dock 图标带红色
`DEV` 角标，界面本身看起来就是发布效果。`make dev` 在文件变化时重新构建并重启，
需要 `fswatch`。开发数据放在 `motty-dev` 并使用独立的系统密钥命名空间，开发版和
正式版可以同时运行、互不影响。macOS 开发签名身份、`MOTTY_DATA_DIR`、目录导入
以及存储代际 23 的规则见 [docs/development.md](docs/development.md)。

## 安全

- 发凭据之前先验证主机密钥。
- 保存的密码和口令进 AES-256-GCM 保险库，密钥在系统密钥存储里；系统没有时放在数据目录的密钥文件中，能拷走该目录的人就能读出保险库。
- AI 供应商 Key 存在保险库；终端上下文默认脱敏，agent 命令经过审批门。
- MCP 默认关闭、只监听 loopback，并要求 bearer token。
- Motty 没有统计上报。桌面版默认会自动检查更新，优先访问 `dl.motty.page`，
  必要时会访问 GitHub Releases。可在「设置 > 关于」中关闭「自动检查」。

审批门是安全控制，不是沙箱。不要把 agent 指向一台错一条命令就无法接受的主机。

漏洞请通过 GitHub 的 private vulnerability reporting 报告，不要在公开 issue 里放
凭据、主机名或终端输出。

## 架构

Motty 用 Go 编写，绘制交给 [Viva](https://github.com/vivaui/viva)：直接走 Metal、
Direct3D 和 Vulkan，没有 Electron、没有内嵌浏览器、没有 JavaScript 层；没人
操作的窗口不会重绘。

Motty 负责 SSH、认证、SFTP、终端模拟、转发、远程桌面协议、持久化和产品流程；
Viva 负责窗口、输入、文本/输入法、焦点、布局、组件和渲染。可复用的桌面能力应该
进入 Viva，而不是复制到应用里。

| 路径 | 内容 |
| --- | --- |
| `cmd/motty` | 应用入口、无头模式、MCP bridge 和 `mcp-serve` |
| `internal/sshconn` | SSH 拨号、主机密钥、认证、代理和跳板路由 |
| `internal/term` | 终端模拟器和解析器 |
| `internal/rfb`、`internal/desktop/vnc` | VNC 协议与桌面后端 |
| `internal/rdpcore`、`internal/desktop/rdp` | RDP 协议（MIT fork）与后端 |
| `internal/sftpclient`、`internal/scpclient` | SFTP 和 SCP 客户端 |
| `internal/forward` | 本地、远程、SOCKS5、HTTP CONNECT 和远程 SOCKS5 转发 |
| `internal/workbench` | 应用状态、界面、绘制和输入 |
| `internal/ai` | 助手、工具、风险门和 MCP 服务器 |
| `assets`、`docs`、`tools` | 品牌、技术说明和开发工具 |

## 故障排查

Motty 会在数据目录的 `logs` 文件夹里保存 `motty.log`，异常退出后还会保存
`crash-*.log`：Windows 在 `%APPDATA%\motty\logs`，macOS 在
`~/Library/Application Support/motty/logs`，Linux 在 `~/.config/motty/logs`。
反馈问题时请附上这两个文件。如果程序消失而 `crash.log` 仍是空的，说明进程在 Go
来得及写任何东西之前就被终止了——Windows 错误报告转储以及用
`VIVA_SOFTWARE_RENDERING=1` / `VIVA_ACCESSIBILITY=0` 排查的方法见
[docs/troubleshooting.md](docs/troubleshooting.md)。

## 社群

QQ 群、腾讯文档里的微信群和 Discord 服务器都已建好。

- QQ 群：[1131573299](https://qm.qq.com/cgi-bin/qm/qr?k=&group_code=1131573299)
- 微信群：[点进腾讯文档扫码](https://docs.qq.com/doc/DVXBGYnFFdm9UWkVP)
- Discord：[discord.gg/6s5tn9H4p2](https://discord.gg/6s5tn9H4p2)
- Bug 和功能请求：[GitHub Issues](https://github.com/t8y2/motty/issues)
- 安全报告：GitHub private vulnerability reporting

## 贡献

欢迎 issue 和 pull request。较大的改动请先开 issue 讨论方案。

在 issue 下评论 `/claim` 认领：机器人会把你设为 assignee 并回复确认。评论
`/unclaim` 释放认领，关联 PR 合并后评论 `/close` 关闭。命令被拒绝的原因、以及
如何用 GitHub App 运行机器人：[docs/issue-commands.md](docs/issue-commands.md)。

提交 PR 前：

```sh
test -z "$(gofmt -l .)"
go vet ./...
go test ./...
go test -race ./...
```

SSH、协议和产品逻辑留在这个仓库；属于桌面框架的能力请在 Viva 里提出。

## 贡献者

<a href="https://github.com/t8y2/motty/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=t8y2/motty&max=300&columns=15" alt="贡献者" />
</a>

## 许可证

Motty 使用 [Apache License 2.0](LICENSE)。版权和第三方声明见 [NOTICE](NOTICE)。
Motty 名称和 logo 不包含在 Apache-2.0 授权里；第三方资源和代码保留各自的许可证。

## 致谢

Motty 构建在 [Viva](https://github.com/vivaui/viva) 上。RDP 核心是
[gopher-rdp](https://github.com/bouncyball-git/gopher-rdp) 的修改副本（MIT），
许可证和改动列表在 `internal/rdpcore/`。界面图标来自 Lucide、Simple Icons、
SVG Logos、Skill Icons、Devicon、selfh.st/icons、Material Icon Theme 和
LobeHub Icons，许可证与商标说明在 `internal/workbench/icons/NOTICE`。
