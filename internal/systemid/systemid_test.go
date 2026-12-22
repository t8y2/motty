package systemid

import "testing"

func TestPersistenceNamesRoundTrip(t *testing.T) {
	// Bounded by the table rather than by a name coming back empty, and each name
	// is checked before it is parsed: an empty name is what Unknown's is, so it
	// would parse back to the missing system and a name lost in the middle would
	// otherwise end the loop and skip every system after it.
	for system := Linux; int(system) < len(systemNames); system++ {
		if system.String() == "" {
			t.Errorf("system %d has no persistence name", int(system))
			continue
		}
		if got := Parse(system.String()); got != system {
			t.Errorf("Parse(%q) = %v, want %v", system.String(), got, system)
		}
	}
	// Hosts saved before distributions had badges keep their family.
	for _, saved := range []string{"linux", "ubuntu", "windows", "darwin", "macos"} {
		if Parse(saved) == Unknown {
			t.Errorf("a saved %q host lost its system", saved)
		}
	}
}

// TestClassifyReadsLocalFacts covers the fields a local terminal reads from its
// own files, which do not come through the remote probe's output format.
func TestClassifyReadsLocalFacts(t *testing.T) {
	for _, test := range []struct {
		name    string
		kernel  string
		id      string
		markers []string
		want    System
	}{
		{"deepin", "linux", "deepin", nil, Deepin},
		{"an os-release alias", "linux", "opensuse-tumbleweed", nil, OpenSUSE},
		{"a cloud vendor alias", "linux", "amzn", nil, AmazonLinux},
		{"an appliance reported as Debian", "linux", "debian", []string{"/usr/trim"}, FnOS},
		{"an unknown distribution", "linux", "unknownos", nil, Linux},
		{"macOS", "darwin", "", nil, Darwin},
		{"Windows", "windows", "", nil, Windows},
		{"FreeBSD", "freebsd", "", nil, FreeBSD},
		{"ESXi", "vmkernel", "", nil, ESXi},
	} {
		if got := Classify(test.kernel, Release{ID: test.id}, test.markers); got != test.want {
			t.Errorf("%s: Classify(%q, %q, %v) = %v, want %v", test.name, test.kernel, test.id, test.markers, got, test.want)
		}
	}
}

func TestReleaseBadgePrecedence(t *testing.T) {
	for _, test := range []struct {
		kernel, data, marker string
		want                 System
	}{
		{"Linux", "ID=debian\nID_LIKE=ubuntu", "/etc/pve", Proxmox},
		{"Linux", "ID=endeavouros\nPRETTY_NAME=Arch Linux\nID_LIKE=arch", "", EndeavourOS},
		{"Linux", "ID=unknown\nPRETTY_NAME=\"Linux Mint 22\"\nID_LIKE=ubuntu", "", Mint},
		{"Linux", "ID=ubuntuish\nPRETTY_NAME=\"Not Ubuntu\"\nID_LIKE=\"custom ubuntu debian\"", "", Ubuntu},
		{"Linux", "ID=unknown\nID_LIKE='windows archipelago'", "", Linux},
		{"NetBSD", "ID=debian", "", NetBSD},
		{"OpenBSD", "ID_LIKE=ubuntu", "", OpenBSD},
	} {
		got := Classify(test.kernel, ParseRelease(test.data), []string{test.marker})
		if got != test.want {
			t.Errorf("%s %q: got %s, want %s", test.kernel, test.data, got, test.want)
		}
	}
}

func TestParseOSReleaseID(t *testing.T) {
	for _, test := range []struct {
		name string
		data string
		want string
	}{
		{"plain", "ID=deepin\n", "deepin"},
		{"double quoted", "ID=\"openEuler\"\n", "openeuler"},
		{"single quoted", "ID='deepin'\n", "deepin"},
		{"whitespace", "  ID=deepin  \n", "deepin"},
		{"first ID wins", "ID=deepin\nID=ubuntu\n", "deepin"},
		{"no ID", "PRETTY_NAME=\"Deepin 25\"\nNAME=\"Deepin\"\n", ""},
		{"empty", "", ""},
	} {
		if got := ParseRelease(test.data).ID; got != test.want {
			t.Errorf("%s: ParseRelease(%q).ID = %q, want %q", test.name, test.data, got, test.want)
		}
	}
}
