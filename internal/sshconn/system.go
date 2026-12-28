package sshconn

import (
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"motty/internal/systemid"
)

// RemoteSystem is systemid.System under the name the connection code uses: the
// operating system reported by an SSH host. The naming and classification
// tables live in systemid, shared with a local terminal.
type RemoteSystem = systemid.System

const (
	SystemUnknown           = systemid.Unknown
	SystemLinux             = systemid.Linux
	SystemUbuntu            = systemid.Ubuntu
	SystemWindows           = systemid.Windows
	SystemDarwin            = systemid.Darwin
	SystemDebian            = systemid.Debian
	SystemFedora            = systemid.Fedora
	SystemAlpine            = systemid.Alpine
	SystemArch              = systemid.Arch
	SystemCentOS            = systemid.CentOS
	SystemRedHat            = systemid.RedHat
	SystemRocky             = systemid.Rocky
	SystemAlma              = systemid.Alma
	SystemOpenSUSE          = systemid.OpenSUSE
	SystemKali              = systemid.Kali
	SystemMint              = systemid.Mint
	SystemRaspberryPi       = systemid.RaspberryPi
	SystemFreeBSD           = systemid.FreeBSD
	SystemNixOS             = systemid.NixOS
	SystemGentoo            = systemid.Gentoo
	SystemManjaro           = systemid.Manjaro
	SystemSynology          = systemid.Synology
	SystemQNAP              = systemid.QNAP
	SystemFnOS              = systemid.FnOS
	SystemTrueNAS           = systemid.TrueNAS
	SystemUnraid            = systemid.Unraid
	SystemOpenMediaVault    = systemid.OpenMediaVault
	SystemProxmox           = systemid.Proxmox
	SystemOpenWrt           = systemid.OpenWrt
	SystemDeepin            = systemid.Deepin
	SystemUOS               = systemid.UOS
	SystemKylin             = systemid.Kylin
	SystemPopOS             = systemid.PopOS
	SystemZorin             = systemid.Zorin
	SystemElementary        = systemid.Elementary
	SystemVoid              = systemid.Void
	SystemSlackware         = systemid.Slackware
	SystemAnolis            = systemid.Anolis
	SystemOpenEuler         = systemid.OpenEuler
	SystemTencentOS         = systemid.TencentOS
	SystemAmazonLinux       = systemid.AmazonLinux
	SystemAzureLinux        = systemid.AzureLinux
	SystemOracleLinux       = systemid.OracleLinux
	SystemAlibabaCloudLinux = systemid.AlibabaCloudLinux
	SystemESXi              = systemid.ESXi
	SystemAIX               = systemid.AIX
	SystemDevuan            = systemid.Devuan
	SystemArtix             = systemid.Artix
	SystemEndeavourOS       = systemid.EndeavourOS
	SystemKDENeon           = systemid.KDENeon
	SystemKubuntu           = systemid.Kubuntu
	SystemNetBSD            = systemid.NetBSD
	SystemNobara            = systemid.Nobara
	SystemOpenBSD           = systemid.OpenBSD
	SystemQubes             = systemid.Qubes
	SystemSolus             = systemid.Solus
	SystemTails             = systemid.Tails
)

// ParseRemoteSystem restores a persisted system.
func ParseRemoteSystem(value string) RemoteSystem {
	return systemid.Parse(value)
}

// remoteSystemCommand prints the kernel, the distribution fields and a line
// per marker. Read os-release as data, as the local detector does, without
// opening another command channel or sourcing a shell script.
var remoteSystemCommand = remoteSystemProbe()

func remoteSystemProbe() string {
	var markers strings.Builder
	for _, marker := range systemid.MarkerPaths() {
		markers.WriteString(" " + marker)
	}
	return `printf 'kernel=%s\n' "$(uname -s 2>/dev/null)"; ` +
		`for file in /etc/os-release /usr/lib/os-release; do [ -r "$file" ] && grep -E '^(ID|ID_LIKE|PRETTY_NAME)=' "$file" && break; done; ` +
		`for marker in` + markers.String() + `; do if [ -e "$marker" ]; then printf 'marker=%s\n' "$marker"; fi; done; ` +
		`if command -v locale >/dev/null 2>&1; then if locale -a 2>/dev/null | grep -iqE '^c\.utf-?8$'; then echo cutf8=1; else echo cutf8=0; fi; else echo cutf8=0; fi`
}

// StandardImplementation reports whether the server's identification string
// names an SSH implementation whose optional protocol behavior is safe to use
// beside an interactive shell. Only these receive the system and shell
// integration probes, which open a second session, and the locale environment
// request. A gateway may answer any of those by ending the whole connection,
// so an unrecognized banner only gets the pty and shell its menu needs.
// Tailscale SSH and OrbStack are full servers of their own, not menu gateways:
// each names itself on the banner line and answers command channels like the
// servers above. OrbStack's built-in SSH server serves all its Linux machines.
// The workbench also uses it to tell a host shell from a gateway menu whose
// prompt only looks familiar.
func StandardImplementation(banner string) bool {
	banner = strings.ToLower(banner)
	return strings.Contains(banner, "openssh") ||
		strings.Contains(banner, "dropbear") ||
		strings.Contains(banner, "libssh") ||
		strings.Contains(banner, "tailscale") ||
		strings.Contains(banner, "orbstack")
}

// deviceSoftware names the SSH servers of network devices, as they identify
// themselves after "SSH-2.0-" up to the version: Cisco IOS and ASA, Huawei
// VRP, H3C and HPE Comware (and the VRP-based releases before it), MikroTik
// RouterOS and Ruijie RGOS. Each one serves its vendor's command line, never
// a shell. A device that names a general server (Junos and Arista serve
// OpenSSH) or hides its name is only known by the host's own setting.
var deviceSoftware = [...]string{"cisco", "huawei", "h3c", "comware", "vrp", "rosssh", "rgos"}

// DeviceSoftware returns the software token a server's identification string
// names: the part after "SSH-2.0-" up to the first "-", "_" or space. It is
// how a network device's own SSH server is recognized, and which vendor's
// command line a device console will speak.
func DeviceSoftware(banner string) (string, bool) {
	_, software, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(banner), "SSH-"), "-")
	if !ok {
		return "", false
	}
	if cut := strings.IndexAny(software, "-_ "); cut >= 0 {
		software = software[:cut]
	}
	if software == "" {
		return "", false
	}
	return software, true
}

// DeviceBanner reports whether the server's identification string names a
// network device's own SSH server.
func DeviceBanner(banner string) bool {
	software, ok := DeviceSoftware(banner)
	if !ok {
		return false
	}
	for _, name := range deviceSoftware {
		if strings.EqualFold(software, name) {
			return true
		}
	}
	return false
}

// singleChannelSoftware names bastion SSH servers known to tear down the active
// interactive shell when a second session channel is opened on the same TCP
// connection.
var singleChannelSoftware = [...]string{"bhostssh", "term-sshd", "cloudbility", "cloudlinker"}

// gatewaySoftware names SSH bastion/proxy implementations that multiplex
// channels (such as JumpServer KoKo and Teleport) and may accept an exec
// channel only to print an interactive menu or stall waiting for user input.
var gatewaySoftware = [...]string{"jumpserver", "koko", "teleport", "warpgate", "sshportal", "bastion", "osmssh"}

// ptyShellSoftware names direct-session bastion proxies (such as OsmSSH) whose
// banner is not a standard OS SSH server—so optional env requests and
// auxiliary exec probes are withheld—yet whose PTY runs the target host's login
// shell directly and accepts the self-contained POSIX directory hook.
var ptyShellSoftware = [...]string{"osmssh"}

func bannerSoftwareVersion(banner string) (string, bool) {
	_, software, ok := strings.Cut(strings.TrimPrefix(strings.TrimSpace(banner), "SSH-"), "-")
	if !ok {
		return "", false
	}
	if cut := strings.IndexByte(software, ' '); cut >= 0 {
		software = software[:cut]
	}
	return software, software != ""
}

func hasSoftwareToken(software, token string) bool {
	if strings.EqualFold(software, token) {
		return true
	}
	if len(software) > len(token) && strings.EqualFold(software[:len(token)], token) {
		sep := software[len(token)]
		return sep == '-' || sep == '_' || sep == '.'
	}
	return false
}

func bannerHasSoftware(banner string, tokens []string) bool {
	software, ok := bannerSoftwareVersion(banner)
	if !ok {
		return false
	}
	for _, token := range tokens {
		if hasSoftwareToken(software, token) {
			return true
		}
	}
	return false
}

func singleChannelBanner(banner string) bool {
	return bannerHasSoftware(banner, singleChannelSoftware[:])
}

func ptyShellImplementation(banner string) bool {
	return StandardImplementation(banner) || bannerHasSoftware(banner, ptyShellSoftware[:])
}

// InteractiveOnlyBanner reports whether the server's identification string
// names a network device CLI or a single-channel bastion that cannot safely
// accept auxiliary exec channels beside the interactive shell.
func InteractiveOnlyBanner(banner string) bool {
	return DeviceBanner(banner) || singleChannelBanner(banner)
}

// GatewayBanner reports whether the server's identification string names an SSH
// bastion or access proxy (including Go's default SSH-2.0-Go banner used by
// JumpServer KoKo) rather than a host OS SSH daemon.
func GatewayBanner(banner string) bool {
	software, ok := bannerSoftwareVersion(banner)
	if !ok {
		return false
	}
	if strings.EqualFold(software, "go") {
		return true
	}
	return bannerHasSoftware(banner, gatewaySoftware[:])
}

// classifyBanner is what the server's identification string alone says. A
// distribution banner is only a first guess: derivatives share their parent's
// OpenSSH, so a Linux guess is refined by asking the host.
func classifyBanner(banner string) RemoteSystem {
	banner = strings.ToLower(banner)
	switch {
	case strings.Contains(banner, "win32-openssh"), strings.Contains(banner, "windows"), strings.Contains(banner, "microsoft"):
		return SystemWindows
	case strings.Contains(banner, "darwin"), strings.Contains(banner, "macos"):
		return SystemDarwin
	case strings.Contains(banner, "ubuntu"):
		return SystemUbuntu
	case strings.Contains(banner, "debian"):
		return SystemDebian
	case strings.Contains(banner, "freebsd"):
		return SystemFreeBSD
	}
	return SystemUnknown
}

// classifyProbe reads the output of remoteSystemCommand: the kernel name,
// os-release fields and a line per marker file.
func classifyProbe(output string) RemoteSystem {
	var kernel string
	var markers []string
	for line := range strings.SplitSeq(output, "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch key {
		case "kernel":
			kernel = value
		case "marker":
			markers = append(markers, value)
		}
	}
	return systemid.Classify(kernel, systemid.ParseRelease(output), markers)
}

// remoteSystemProbeTimeout bounds the probe. A host that has not answered by
// then keeps the banner's guess and is left alone: closing a session whose
// command is still running can end the whole connection on a minimal server
// such as dropbear, and with it any shell beside it.
const remoteSystemProbeTimeout = 1500 * time.Millisecond

// maxProbeOutput bounds what the probe keeps. The command prints a few hundred
// bytes; a host that keeps writing after the probe gave up must not be able to
// grow the client's memory for as long as the connection stays open.
const maxProbeOutput = 4 << 10

// probeOutput keeps the first maxProbeOutput bytes the probe writes and drops
// the rest. Reporting the dropped bytes as written keeps the channel's copy
// loop moving instead of blocking on a full pipe.
type probeOutput struct {
	buf []byte
}

func (output *probeOutput) Write(p []byte) (int, error) {
	if room := maxProbeOutput - len(output.buf); room > 0 {
		output.buf = append(output.buf, p[:min(room, len(p))]...)
	}
	return len(p), nil
}

func (output *probeOutput) Bytes() []byte { return output.buf }

// detectRemoteSystem asks the host what it is when the banner could not say, or
// said only a Linux distribution that a derivative may share. The second result
// reports whether the host answered: when it refuses a command session, or says
// no more than Linux, the result is still the banner's guess.
//
// The command session is never closed from here: a session closed while its
// command still runs can end the whole connection on a minimal server such as
// dropbear. One that has not answered by the timeout is left to the connection.
func (conn *Conn) detectRemoteSystem(client *ssh.Client, banner string) (RemoteSystem, bool) {
	guess := classifyBanner(banner)
	if guess == SystemWindows || guess == SystemDarwin || guess == SystemFreeBSD {
		conn.setCUTF8Support(false)
		return guess, true
	}
	// An interactive shell owns the first session on a terminal connection: its
	// login message is delivered there and nowhere else, so this probe must not
	// take that place (ADR 0025).
	conn.waitPrimaryShell()
	if conn.commandSessionsDisabled() {
		return guess, false
	}
	probes := conn.probeState()
	probes.begin()
	session, err := client.NewSession()
	if err != nil {
		conn.endProbeCommand(probeOutcome(nil, conn.ctx, classifyCommandSessionError(err)))
		return guess, false
	}
	type answer struct {
		output []byte
		err    error
	}
	answered := make(chan answer, 1)
	// The session is left to the connection when it outlives the timeout, so its
	// output has to be bounded from the start: Output would hand it a buffer that
	// grows for the rest of the connection.
	probeOut := &probeOutput{}
	session.Stdout = probeOut
	go func() {
		err := session.Run(remoteSystemCommand)
		answered <- answer{probeOut.Bytes(), classifyCommandStartError(remoteSystemCommand, err)}
	}()
	timer := time.NewTimer(remoteSystemProbeTimeout)
	defer timer.Stop()
	var probe answer
	select {
	case probe = <-answered:
		conn.endProbeCommand(probeOutcome(nil, conn.ctx, probe.err))
	case <-timer.C:
		// The channel is left to the server and released with the connection.
		conn.endProbeCommand(nil, false)
		conn.addCloser(session)
		return guess, false
	case <-conn.ctx.Done():
		conn.endProbeCommand(nil, false)
		conn.addCloser(session)
		return guess, false
	}
	if probe.err != nil {
		return guess, false
	}
	if supported, ok := parseCUTF8Probe(string(probe.output)); ok {
		conn.setCUTF8Support(supported)
	}
	system := classifyProbe(string(probe.output))
	if system == SystemUnknown || system == SystemLinux && guess.IsLinux() {
		// A derivative with no badge of its own (Pop!_OS, Zorin) keeps the family
		// its banner named rather than falling back to plain Linux.
		return guess, false
	}
	return system, true
}

func (conn *Conn) setCUTF8Support(supported bool) {
	probes := conn.probeState()
	if probes == nil {
		return
	}
	probes.mu.Lock()
	probes.cUTF8Known = true
	probes.cUTF8Supported = supported
	probes.mu.Unlock()
}

func parseCUTF8Probe(output string) (supported, ok bool) {
	for _, line := range strings.Split(output, "\n") {
		switch strings.TrimSpace(line) {
		case "cutf8=1":
			return true, true
		case "cutf8=0":
			return false, true
		}
	}
	return false, false
}
