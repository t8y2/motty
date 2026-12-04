// Package systemid names the operating system a host runs. A remote SSH server
// reports it through a probe, and a local terminal reads the same files on this
// machine; both go through this package so a host and the computer it runs on
// are named the same way.
package systemid

import "strings"

// System is the operating system reported by a host: a distribution where
// /etc/os-release names one this client has a badge for, and otherwise just its
// family. Unknown keeps rendering and persistence honest when the server
// refuses command sessions or does not expose enough information.
type System uint8

const (
	Unknown System = iota
	Linux
	Ubuntu
	Windows
	Darwin
	Debian
	Fedora
	Alpine
	Arch
	CentOS
	RedHat
	Rocky
	Alma
	OpenSUSE
	Kali
	Mint
	RaspberryPi
	FreeBSD
	NixOS
	Gentoo
	Manjaro
	Synology
	QNAP
	FnOS
	TrueNAS
	Unraid
	OpenMediaVault
	Proxmox
	OpenWrt
	Deepin
	UOS
	Kylin
	PopOS
	Zorin
	Elementary
	Void
	Slackware
	Anolis
	OpenEuler
	TencentOS
	AmazonLinux
	AzureLinux
	OracleLinux
	AlibabaCloudLinux
	ESXi
	AIX
	Devuan
)

// systemNames is each system's persisted name. An /etc/os-release ID that has
// a badge is the same word, except where the ID is not what people call the
// system.
var systemNames = [...]string{
	Linux: "linux", Ubuntu: "ubuntu", Windows: "windows", Darwin: "darwin",
	Debian: "debian", Fedora: "fedora", Alpine: "alpine", Arch: "arch",
	CentOS: "centos", RedHat: "rhel", Rocky: "rocky", Alma: "almalinux",
	OpenSUSE: "opensuse", Kali: "kali", Mint: "linuxmint", RaspberryPi: "raspbian",
	FreeBSD: "freebsd", NixOS: "nixos", Gentoo: "gentoo", Manjaro: "manjaro",
	Synology: "synology", QNAP: "qnap", FnOS: "fnos", TrueNAS: "truenas",
	Unraid: "unraid", OpenMediaVault: "openmediavault", Proxmox: "proxmox",
	OpenWrt: "openwrt", Deepin: "deepin", UOS: "uos", Kylin: "kylin",
	PopOS: "popos", Zorin: "zorin",
	Elementary: "elementary", Void: "void", Slackware: "slackware",
	Anolis: "anolis", OpenEuler: "openeuler", TencentOS: "tencentos", AmazonLinux: "amazonlinux",
	AzureLinux: "azurelinux", OracleLinux: "oraclelinux", AlibabaCloudLinux: "alibabacloudlinux",
	ESXi: "esxi", AIX: "aix", Devuan: "devuan",
}

func (system System) String() string {
	if int(system) < len(systemNames) {
		return systemNames[system]
	}
	return ""
}

// IsLinux reports whether the system is a Linux distribution or Linux itself.
func (system System) IsLinux() bool {
	switch system {
	case Unknown, Windows, Darwin, FreeBSD, ESXi, AIX:
		return false
	}
	return int(system) < len(systemNames)
}

// Parse names a system from the name it was persisted with.
func Parse(value string) System {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "macos" {
		return Darwin
	}
	for system := Linux; int(system) < len(systemNames); system++ {
		if systemNames[system] == value {
			return system
		}
	}
	return Unknown
}

// osReleaseIDs maps an /etc/os-release ID to its system when the ID differs
// from the persisted name or has variants.
var osReleaseIDs = map[string]System{
	"opensuse-leap": OpenSUSE, "opensuse-tumbleweed": OpenSUSE, "opensuse-slowroll": OpenSUSE,
	"rhel": RedHat, "almalinux": Alma, "rocky": Rocky, "raspbian": RaspberryPi,
	"linuxmint": Mint, "arch": Arch, "archarm": Arch,
	"pop": PopOS, "pop-os": PopOS,
	// OpenWrt's derivatives keep the base system and only change the name, and
	// some of them rewrite the ID to match. They all show the OpenWrt badge:
	// there is no separate badge for a fork of a firmware.
	"qwrt": OpenWrt, "immortalwrt": OpenWrt, "lede": OpenWrt,
	// The cloud vendors name their own systems with abbreviations that are not
	// what anyone calls them, so the ID needs an entry to reach the badge.
	"amzn": AmazonLinux, "ol": OracleLinux, "mariner": AzureLinux,
	"tlinux": TencentOS,
	"devuan": Devuan,
	// Alibaba Cloud Linux writes "alinux" (and its older "Aliyun Linux" name wrote
	// "aliyun"), neither of which is what anyone calls the system.
	"alinux": AlibabaCloudLinux, "aliyun": AlibabaCloudLinux,
}

// systemMarkers are the files an appliance or a distribution with no
// /etc/os-release leaves behind, in the order they are read. A marker says more
// than an os-release ID: Proxmox VE and OpenMediaVault both report Debian, and a
// NAS reports only its kernel.
var systemMarkers = [...]struct {
	path   string
	system System
}{
	{"/etc.defaults/VERSION", Synology},
	{"/etc/config/uLinux.conf", QNAP},
	{"/etc/unraid-version", Unraid},
	{"/etc/openmediavault", OpenMediaVault},
	{"/etc/pve", Proxmox},
	// fnOS keeps its own tree under /usr/trim and reports plain Debian in
	// /etc/os-release, so the ID alone would badge it as Debian.
	{"/usr/trim", FnOS},
	// A router firmware is OpenWrt whatever its /etc/os-release says, and some
	// forks ship an os-release without an ID at all. This file is the one every
	// OpenWrt build writes.
	{"/etc/openwrt_release", OpenWrt},
	{"/etc/slackware-version", Slackware},
}

// MarkerPaths returns the files that name an appliance or a distribution whose
// /etc/os-release is missing or misleading, in the order they are read.
func MarkerPaths() []string {
	paths := make([]string, len(systemMarkers))
	for index, marker := range systemMarkers {
		paths[index] = marker.path
	}
	return paths
}

// Classify names a system from what a probe learned about it: its kernel name,
// its /etc/os-release ID and the marker files it has. A remote probe parses its
// shell output into these fields, and a local terminal reads them from this
// machine's own files.
func Classify(kernel, id string, markers []string) System {
	kernel = strings.ToLower(strings.TrimSpace(kernel))
	id = strings.ToLower(strings.Trim(strings.TrimSpace(id), `"'`))
	switch {
	case strings.HasPrefix(kernel, "darwin"):
		return Darwin
	case strings.HasPrefix(kernel, "freebsd"):
		return FreeBSD
	case strings.Contains(kernel, "mingw"), strings.Contains(kernel, "cygwin"), strings.Contains(kernel, "msys"), strings.Contains(kernel, "windows"):
		return Windows
	case strings.HasPrefix(kernel, "vmkernel"):
		// ESXi is its own kernel: it answers uname with VMkernel, and every
		// userland file it carries comes from busybox, not from a distribution.
		return ESXi
	case kernel == "aix":
		// AIX is a Unix of its own: no /etc/os-release, and uname is all it says.
		return AIX
	}
	seen := make(map[string]bool, len(markers))
	for _, marker := range markers {
		seen[strings.TrimSpace(marker)] = true
	}
	// An appliance's own marker outranks the distribution it borrows its userland
	// from, which is why the markers are read before the ID.
	for _, marker := range systemMarkers {
		if seen[marker.path] {
			return marker.system
		}
	}
	if id != "" {
		if system, ok := osReleaseIDs[id]; ok {
			return system
		}
		if system := Parse(id); system != Unknown && system.IsLinux() {
			return system
		}
	}
	if strings.HasPrefix(kernel, "linux") {
		return Linux
	}
	return Unknown
}
