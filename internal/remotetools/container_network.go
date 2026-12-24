package remotetools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"strings"
)

// ContainerNetworkLink is one network a container is attached to, as docker
// inspect reports that network's endpoint.
type ContainerNetworkLink struct {
	Name      string
	IPAddress string
	Gateway   string
	MAC       string
	Aliases   []string
}

// NetworkOption is a network the engine can attach a container to.
type NetworkOption struct {
	Name   string
	Driver string
}

// ContainerNetworks is what the details' network tab shows: where the
// container is attached, and what it can still join.
type ContainerNetworks struct {
	Attached  []ContainerNetworkLink
	Available []NetworkOption
	// Addressing is each network's subnet, gateway and the addresses it already
	// handed out, so a static address is checked before the engine refuses it.
	Addressing map[string]NetworkAddressing
}

// NetworkAddress is one address a network has already given a container.
type NetworkAddress struct {
	ContainerID string
	Name        string
	Address     string
}

// NetworkAddressing is what one network's IPAM reports: the subnet an address
// must fall in, the gateway it may not take, and what is already in use.
type NetworkAddressing struct {
	Name    string
	Subnet  string
	Gateway string
	Used    []NetworkAddress
}

var (
	// ErrAddressTaken reports that another container already has the address.
	ErrAddressTaken = errors.New("remotetools: address is already assigned")
	// ErrAddressOutsideSubnet reports an address the network's subnet cannot hold.
	ErrAddressOutsideSubnet = errors.New("remotetools: address is outside the subnet")
	// ErrAddressReserved reports the network's own gateway address.
	ErrAddressReserved = errors.New("remotetools: address is the network's gateway")
)

const (
	containerNetworksCommand = "docker inspect --format '{{json .NetworkSettings.Networks}}' "
	networkOptionsCommand    = "docker network ls --format '{{.Name}}|{{.Driver}}' 2>&1"
)

// ReadContainerNetworks reads the networks one container is on, and the ones
// the engine offers to join. The endpoints come from inspect, which reports
// them for stopped containers too; a listing that fails leaves them readable,
// since only the join form reads the options.
func ReadContainerNetworks(ctx context.Context, runner Runner, id string) (ContainerNetworks, error) {
	if !containerIDPattern.MatchString(id) {
		return ContainerNetworks{}, fmt.Errorf("remotetools: %q is not a container id", id)
	}
	output, err := runner.RunCommand(ctx, containerNetworksCommand+id+" 2>&1", maxOutput)
	if err != nil {
		if missingContainerCLI(output) {
			return ContainerNetworks{}, ErrNoContainerRuntime
		}
		message := strings.TrimSpace(string(output))
		if line, _, found := strings.Cut(message, "\n"); found {
			message = line
		}
		if message != "" {
			return ContainerNetworks{}, &Failure{Message: message, Err: err}
		}
		return ContainerNetworks{}, err
	}
	attached, err := ParseContainerNetworks(output)
	if err != nil {
		return ContainerNetworks{}, err
	}
	optionsOutput, _ := runner.RunCommand(ctx, networkOptionsCommand, maxOutput)
	options, _ := ParseNetworkOptions(optionsOutput)
	names := make([]string, 0, len(options)+len(attached))
	for _, option := range options {
		names = append(names, option.Name)
	}
	for _, link := range attached {
		names = append(names, link.Name)
	}
	addressing, _ := ReadNetworkAddressing(ctx, runner, names)
	return ContainerNetworks{Attached: attached, Available: options, Addressing: addressing}, nil
}

// ReadNetworkAddressing reads the subnets and the addresses in use of the named
// networks in one inspect, so a static address is checked before it is sent.
func ReadNetworkAddressing(ctx context.Context, runner Runner, networks []string) (map[string]NetworkAddressing, error) {
	names := make([]string, 0, len(networks))
	for _, name := range networks {
		if validName(name) && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		return map[string]NetworkAddressing{}, nil
	}
	output, err := runner.RunCommand(ctx, "docker network inspect "+strings.Join(names, " ")+" 2>&1", maxOutput)
	if err != nil {
		text := strings.TrimSpace(string(output))
		if missingContainerCLI(output) {
			return nil, ErrNoContainerRuntime
		}
		if text == "" {
			return nil, err
		}
		line, _, _ := strings.Cut(text, "\n")
		return nil, &Failure{Message: line, Err: err}
	}
	return ParseNetworkAddressing(output)
}

// ParseNetworkAddressing reads docker network inspect's array for every named
// network: its first IPAM subnet and gateway, and the endpoints already taken.
func ParseNetworkAddressing(output []byte) (map[string]NetworkAddressing, error) {
	var documents []struct {
		Name string `json:"Name"`
		IPAM struct {
			Config []struct {
				Subnet  string `json:"Subnet"`
				Gateway string `json:"Gateway"`
			} `json:"Config"`
		} `json:"IPAM"`
		Containers map[string]struct {
			Name        string `json:"Name"`
			IPv4Address string `json:"IPv4Address"`
		} `json:"Containers"`
	}
	if err := json.Unmarshal(output, &documents); err != nil {
		return nil, &Failure{Message: strings.TrimSpace(string(output)), Err: ErrMalformed}
	}
	addressing := make(map[string]NetworkAddressing, len(documents))
	for _, document := range documents {
		if !validName(document.Name) {
			continue
		}
		entry := NetworkAddressing{Name: document.Name}
		if len(document.IPAM.Config) > 0 {
			entry.Subnet = strings.TrimSpace(document.IPAM.Config[0].Subnet)
			entry.Gateway = strings.TrimSpace(document.IPAM.Config[0].Gateway)
		}
		for id, endpoint := range document.Containers {
			address := endpoint.IPv4Address
			if slash := strings.IndexByte(address, '/'); slash >= 0 {
				address = address[:slash]
			}
			entry.Used = append(entry.Used, NetworkAddress{ContainerID: id, Name: endpoint.Name, Address: address})
		}
		slices.SortFunc(entry.Used, func(a, b NetworkAddress) int { return strings.Compare(a.Address, b.Address) })
		addressing[document.Name] = entry
	}
	return addressing, nil
}

// CheckStaticAddress reports whether ip can be given to a container on this
// network. The container itself may keep the address it already holds.
func CheckStaticAddress(addressing NetworkAddressing, ip, skipContainerID string) error {
	ip = strings.TrimSpace(ip)
	parsed := net.ParseIP(ip)
	if parsed == nil || parsed.To4() == nil {
		return &Failure{Message: ip, Err: ErrMalformed}
	}
	if addressing.Subnet != "" {
		if _, subnet, err := net.ParseCIDR(addressing.Subnet); err == nil && !subnet.Contains(parsed) {
			return &Failure{Message: addressing.Subnet, Err: ErrAddressOutsideSubnet}
		}
	}
	if addressing.Gateway != "" && addressing.Gateway == ip {
		return &Failure{Message: addressing.Gateway, Err: ErrAddressReserved}
	}
	for _, used := range addressing.Used {
		if used.Address != ip {
			continue
		}
		if skipContainerID != "" &&
			(strings.HasPrefix(used.ContainerID, skipContainerID) || strings.HasPrefix(skipContainerID, used.ContainerID)) {
			continue
		}
		return &Failure{Message: used.Name, Err: ErrAddressTaken}
	}
	return nil
}

// ParseContainerNetworks reads docker inspect's NetworkSettings.Networks map,
// ordered by network name so a refresh paints the same rows.
func ParseContainerNetworks(output []byte) ([]ContainerNetworkLink, error) {
	var endpoints map[string]struct {
		IPAddress  string   `json:"IPAddress"`
		Gateway    string   `json:"Gateway"`
		MacAddress string   `json:"MacAddress"`
		Aliases    []string `json:"Aliases"`
	}
	if err := json.Unmarshal(output, &endpoints); err != nil {
		return nil, &Failure{Message: strings.TrimSpace(string(output)), Err: ErrMalformed}
	}
	links := make([]ContainerNetworkLink, 0, len(endpoints))
	for name, endpoint := range endpoints {
		if !validName(name) {
			continue
		}
		links = append(links, ContainerNetworkLink{
			Name: name, IPAddress: endpoint.IPAddress, Gateway: endpoint.Gateway,
			MAC: endpoint.MacAddress, Aliases: endpoint.Aliases,
		})
	}
	slices.SortFunc(links, func(a, b ContainerNetworkLink) int { return strings.Compare(a.Name, b.Name) })
	return links, nil
}

// ParseNetworkOptions reads the engine's network listing, one "name|driver"
// line each. Lines that are not one are left out: a listing an engine does not
// support must not take the attached networks with it.
func ParseNetworkOptions(output []byte) ([]NetworkOption, error) {
	var options []NetworkOption
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" {
			continue
		}
		name, driver, found := strings.Cut(line, "|")
		if !found || !validName(name) {
			continue
		}
		options = append(options, NetworkOption{Name: name, Driver: strings.TrimSpace(driver)})
	}
	slices.SortFunc(options, func(a, b NetworkOption) int { return strings.Compare(a.Name, b.Name) })
	return options, nil
}

// ContainerJoinNetwork attaches a container to a network. A static IPv4 is
// optional: the engine assigns one from the network's subnet when it is empty.
func ContainerJoinNetwork(ctx context.Context, runner Runner, network, containerID, ip string) error {
	if !validName(network) || !containerIDPattern.MatchString(containerID) {
		return fmt.Errorf("remotetools: %q cannot join %q", containerID, network)
	}
	command := "docker network connect "
	if ip = strings.TrimSpace(ip); ip != "" {
		if !ValidStaticIP(ip) {
			return fmt.Errorf("remotetools: %q is not an IPv4 address", ip)
		}
		command += "--ip " + ip + " "
	}
	return run(ctx, runner, command+network+" "+containerID+" 2>&1")
}

// ContainerLeaveNetwork detaches a container from a network. The engine keeps
// the container's other networks; its address on this one goes with it.
func ContainerLeaveNetwork(ctx context.Context, runner Runner, network, containerID string) error {
	if !validName(network) || !containerIDPattern.MatchString(containerID) {
		return fmt.Errorf("remotetools: %q cannot leave %q", containerID, network)
	}
	return run(ctx, runner, "docker network disconnect "+network+" "+containerID+" 2>&1")
}

// ValidStaticIP reports whether ip is an IPv4 address: the engine's --ip takes
// one, and a hostname or a v6 address would be refused.
func ValidStaticIP(ip string) bool {
	parsed := net.ParseIP(strings.TrimSpace(ip))
	return parsed != nil && parsed.To4() != nil
}
