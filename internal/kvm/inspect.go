package kvm

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"math/bits"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

// Settings describes the next boot, not consumption of the running guest.
type Settings struct {
	Name, Description       string
	VCPU, MaxVCPU           int
	MemoryKiB, MaxMemoryKiB uint64
	Sockets, Cores, Threads int
	Mode, Model             string
}

// Network is a guest's persistent network attachment. mac is kept only to
// correlate runtime addresses and must never be shown in the interface.
type Network struct {
	Source       string
	IPs          []string
	mac          string
	namedNetwork bool
}

// Disk is a guest disk and its configured capacity in bytes. Zero is unknown.
type Disk struct {
	Target string
	Size   uint64
}

type Config struct {
	VM
	Settings Settings
	Networks []Network
	Disks    []Disk
	XML      string
	digest   string
	factor   int
}

func Inspect(ctx context.Context, r Runner, vm VM) (Config, error) {
	if vm.Source == Proxmox && vmid.MatchString(vm.ID) {
		raw, err := run(ctx, r, "pvesh get config", `pvesh get "/nodes/$(hostname -s)/qemu/`+vm.ID+`/config" --output-format json`)
		if err != nil {
			return Config{}, err
		}
		return parsePVE(vm, raw)
	}
	if vm.Source != Libvirt || !uuid.MatchString(vm.ID) {
		return Config{}, ErrInvalid
	}
	raw, err := run(ctx, r, "virsh dumpxml", virsh+"dumpxml --inactive "+vm.ID)
	if err != nil {
		return Config{}, err
	}
	return parseXML(vm, raw)
}

type memory struct {
	Unit  string `xml:"unit,attr"`
	Value uint64 `xml:",chardata"`
}

func (m memory) kib() (uint64, error) {
	scale := map[string]uint64{"": 1024, "kib": 1024, "k": 1024, "mib": 1 << 20, "m": 1 << 20, "gib": 1 << 30, "g": 1 << 30, "tib": 1 << 40, "t": 1 << 40, "kb": 1000, "mb": 1000000, "gb": 1000000000, "b": 1, "bytes": 1}
	hi, n := bits.Mul64(m.Value, scale[strings.ToLower(m.Unit)])
	if hi != 0 || n == 0 || n%1024 != 0 {
		return 0, ErrMalformed
	}
	return n / 1024, nil
}

func parseXML(vm VM, raw string) (Config, error) {
	var d struct {
		XMLName     xml.Name `xml:"domain"`
		Name        string   `xml:"name"`
		UUID        string   `xml:"uuid"`
		Description string   `xml:"description"`
		Memory      memory   `xml:"memory"`
		Current     *memory  `xml:"currentMemory"`
		CPU         struct {
			Max     int `xml:",chardata"`
			Current int `xml:"current,attr"`
		} `xml:"vcpu"`
		Processor struct {
			Mode     string `xml:"mode,attr"`
			Model    string `xml:"model"`
			Topology *struct {
				Sockets  int `xml:"sockets,attr"`
				Cores    int `xml:"cores,attr"`
				Threads  int `xml:"threads,attr"`
				Dies     int `xml:"dies,attr"`
				Clusters int `xml:"clusters,attr"`
			} `xml:"topology"`
		} `xml:"cpu"`
		Devices struct {
			Interfaces []struct {
				Type   string `xml:"type,attr"`
				Source struct {
					Bridge  string `xml:"bridge,attr"`
					Network string `xml:"network,attr"`
					Dev     string `xml:"dev,attr"`
				} `xml:"source"`
				MAC struct {
					Address string `xml:"address,attr"`
				} `xml:"mac"`
			} `xml:"interface"`
			Disks []struct {
				Device string `xml:"device,attr"`
				Target struct {
					Dev string `xml:"dev,attr"`
				} `xml:"target"`
			} `xml:"disk"`
		} `xml:"devices"`
	}
	if xml.Unmarshal([]byte(raw), &d) != nil || d.Name == "" || !strings.EqualFold(d.UUID, vm.ID) || d.CPU.Max < 1 {
		return Config{}, ErrMalformed
	}
	mem, err := d.Memory.kib()
	if err != nil {
		return Config{}, err
	}
	s := Settings{Name: d.Name, Description: d.Description, MaxMemoryKiB: mem, MemoryKiB: mem, VCPU: d.CPU.Current, MaxVCPU: d.CPU.Max, Mode: d.Processor.Mode, Model: d.Processor.Model}
	if s.VCPU == 0 {
		s.VCPU = s.MaxVCPU
	}
	if d.Current != nil {
		s.MemoryKiB, err = d.Current.kib()
		if err != nil {
			return Config{}, err
		}
	}
	factor := 1
	if t := d.Processor.Topology; t != nil {
		s.Sockets, s.Cores, s.Threads = t.Sockets, t.Cores, t.Threads
		factor = max(1, t.Dies) * max(1, t.Clusters)
	}
	var networks []Network
	for _, iface := range d.Devices.Interfaces {
		// Only a bridge or a libvirt network is shown. macvtap and other
		// direct attachments carry a host device name, which is not displayed.
		source := iface.Source.Bridge
		if source == "" {
			source = iface.Source.Network
		}
		networks = append(networks, Network{
			Source:       source,
			mac:          strings.ToLower(strings.TrimSpace(iface.MAC.Address)),
			namedNetwork: iface.Source.Network != "",
		})
	}
	var disks []Disk
	for _, disk := range d.Devices.Disks {
		if disk.Device != "" && disk.Device != "disk" || strings.TrimSpace(disk.Target.Dev) == "" {
			continue
		}
		disks = append(disks, Disk{Target: disk.Target.Dev})
	}
	vm.Name = s.Name
	vm.VCPU = s.VCPU
	vm.MaxMemoryKiB = s.MaxMemoryKiB
	return Config{VM: vm, Settings: s, Networks: networks, Disks: disks, XML: raw, factor: factor}, nil
}

var digestPattern = regexp.MustCompile("^[0-9a-fA-F]{40,64}$")

func parsePVE(vm VM, raw string) (Config, error) {
	var d struct {
		Name, Description, Digest string
		Cores, Sockets, VCPUs     int
		Memory                    json.Number
	}
	if json.Unmarshal([]byte(raw), &d) != nil || !digestPattern.MatchString(d.Digest) {
		return Config{}, ErrMalformed
	}
	mem := uint64(512)
	if d.Memory != "" {
		n, err := strconv.ParseUint(string(d.Memory), 10, 32)
		if err != nil || n == 0 {
			return Config{}, ErrMalformed
		}
		mem = n
	}
	s := Settings{Name: d.Name, Description: d.Description, Sockets: max(d.Sockets, 1), Cores: max(d.Cores, 1), Threads: 1, VCPU: d.VCPUs, MemoryKiB: mem * 1024, MaxMemoryKiB: mem * 1024}
	s.MaxVCPU = s.Sockets * s.Cores
	if s.VCPU == 0 {
		s.VCPU = s.MaxVCPU
	}
	if s.Name != "" {
		vm.Name = s.Name
	}
	vm.VCPU = s.VCPU
	vm.MaxMemoryKiB = s.MaxMemoryKiB
	networks, disks := parsePVEDevices(raw)
	return Config{VM: vm, Settings: s, Networks: networks, Disks: disks, digest: d.Digest, factor: 1}, nil
}

var (
	netKey   = regexp.MustCompile(`^net([0-9]+)$`)
	diskKey  = regexp.MustCompile(`^(scsi|virtio|sata|ide)([0-9]+)$`)
	macValue = regexp.MustCompile(`(?i)^([0-9a-f]{2}:){5}[0-9a-f]{2}$`)
)

type indexedDevice struct {
	index int
	bus   int
	value string
	key   string
}

// parsePVEDevices reads netN and disk keys from the raw config object. A
// malformed single entry is skipped so display metadata cannot break editing.
func parsePVEDevices(raw string) ([]Network, []Disk) {
	var fields map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &fields) != nil {
		return nil, nil
	}
	var nets, disks []indexedDevice
	busOrder := map[string]int{"scsi": 0, "virtio": 1, "sata": 2, "ide": 3}
	for key, value := range fields {
		text := jsonString(value)
		if m := netKey.FindStringSubmatch(key); m != nil {
			n, _ := strconv.Atoi(m[1])
			nets = append(nets, indexedDevice{index: n, value: text, key: key})
		} else if m := diskKey.FindStringSubmatch(key); m != nil {
			n, _ := strconv.Atoi(m[2])
			disks = append(disks, indexedDevice{index: n, bus: busOrder[m[1]], value: text, key: key})
		}
	}
	sort.Slice(nets, func(i, j int) bool { return nets[i].index < nets[j].index })
	sort.Slice(disks, func(i, j int) bool {
		if disks[i].bus != disks[j].bus {
			return disks[i].bus < disks[j].bus
		}
		return disks[i].index < disks[j].index
	})
	var networks []Network
	for _, entry := range nets {
		networks = append(networks, parsePVENet(entry.value))
	}
	var out []Disk
	for _, entry := range disks {
		if strings.Contains(entry.value, "media=cdrom") {
			continue
		}
		out = append(out, parsePVEDisk(entry.key, entry.value))
	}
	return networks, out
}

func jsonString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	return strings.Trim(strings.TrimSpace(string(raw)), `"`)
}

func parsePVENet(value string) Network {
	var network Network
	for _, part := range strings.Split(value, ",") {
		key, val, ok := strings.Cut(part, "=")
		if !ok {
			continue
		}
		key, val = strings.ToLower(strings.TrimSpace(key)), strings.TrimSpace(val)
		if key == "bridge" {
			network.Source = val
		} else if network.mac == "" && macValue.MatchString(val) {
			network.mac = strings.ToLower(val)
		}
	}
	return network
}

func parsePVEDisk(key, value string) Disk {
	disk := Disk{Target: key}
	for _, part := range strings.Split(value, ",") {
		key, val, ok := strings.Cut(part, "=")
		if ok && strings.EqualFold(strings.TrimSpace(key), "size") {
			disk.Size = parseDiskSize(val)
		}
	}
	return disk
}

func parseDiskSize(s string) uint64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	mult := uint64(1)
	switch s[len(s)-1] {
	case 'k', 'K':
		mult, s = 1<<10, s[:len(s)-1]
	case 'm', 'M':
		mult, s = 1<<20, s[:len(s)-1]
	case 'g', 'G':
		mult, s = 1<<30, s[:len(s)-1]
	case 't', 'T':
		mult, s = 1<<40, s[:len(s)-1]
	case 'b', 'B':
		s = s[:len(s)-1]
	default:
		if s[len(s)-1] < '0' || s[len(s)-1] > '9' {
			return 0
		}
	}
	value, err := strconv.ParseFloat(s, 64)
	if err != nil || !(value > 0) || value > float64(uint64(1<<62)/mult) {
		return 0
	}
	return uint64(value * float64(mult))
}

// Check both the state and the persisted definition immediately before an
// operation. Never follow a changed list index or a recycled runtime ID.
func unchanged(ctx context.Context, r Runner, c Config) (Config, error) {
	rows, err := List(ctx, r)
	if err != nil {
		return Config{}, err
	}
	for _, vm := range rows {
		if vm.ID != c.ID || vm.Source != c.Source {
			continue
		}
		if vm.State != c.State {
			return Config{}, ErrChanged
		}
		now, err := Inspect(ctx, r, vm)
		if err != nil {
			return Config{}, err
		}
		if now.XML != c.XML || now.digest != c.digest || now.Settings != c.Settings {
			return Config{}, ErrChanged
		}
		return now, nil
	}
	return Config{}, ErrChanged
}
