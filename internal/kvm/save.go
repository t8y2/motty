package kvm

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

var (
	safeName = regexp.MustCompile("^[a-zA-Z0-9_][a-zA-Z0-9_.-]{0,126}$")
	dnsName  = regexp.MustCompile("^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$")
)

func (c Config) ValidName(name string) bool {
	if name == c.Settings.Name {
		return true
	}
	if c.Source == Proxmox {
		return dnsName.MatchString(name)
	}
	return c.State == "shut off" && safeName.MatchString(name)
}

func (c Config) ValidCPU(s Settings) bool {
	if s.VCPU < 1 || s.VCPU > s.MaxVCPU || s.MaxVCPU > 65535 {
		return false
	}
	if c.Settings.Sockets == 0 {
		return s.Sockets == 0 && s.Cores == 0 && s.Threads == 0
	}
	for _, n := range []int{s.Sockets, s.Cores, s.Threads, c.factor} {
		if n < 1 || n > 65535 {
			return false
		}
	}
	return int64(s.Sockets)*int64(s.Cores)*int64(s.Threads)*int64(c.factor) == int64(s.MaxVCPU) && (c.Source != Proxmox || s.Threads == 1)
}

func (c Config) ValidMemory(s Settings) bool {
	return s.MemoryKiB > 0 && s.MemoryKiB <= s.MaxMemoryKiB && s.MaxMemoryKiB < 1<<54 && (c.Source != Proxmox || s.MemoryKiB == s.MaxMemoryKiB && s.MemoryKiB%1024 == 0)
}

func ValidDescription(s string) bool {
	if !utf8.ValidString(s) || len(s) > 65535 {
		return false
	}
	for _, ch := range s {
		if ch < 32 && ch != '\n' && ch != '\t' && ch != '\r' || ch == 0xfffe || ch == 0xffff {
			return false
		}
	}
	return true
}

// Save edits persistent settings only. Renaming is a separate libvirt
// operation. Never undefine a guest, remove its storage or restart it here.
func Save(ctx context.Context, r Runner, c Config, s Settings) (Config, error) {
	switch {
	case !c.ValidName(s.Name):
		return Config{}, ErrInvalidName
	case !c.ValidCPU(s):
		return Config{}, ErrInvalidCPU
	case !c.ValidMemory(s):
		return Config{}, ErrInvalidMemory
	case !ValidDescription(s.Description):
		return Config{}, ErrInvalidNotes
	case s.Description != c.Settings.Description && !ValidNote(s.Description):
		return Config{}, ErrNoteTooLong
	case !c.ValidModel(s):
		return Config{}, ErrInvalidModel
	}
	input, ok := r.(InputRunner)
	if !ok {
		return Config{}, ErrUnavailable
	}
	if _, err := unchanged(ctx, r, c); err != nil {
		return Config{}, err
	}
	var err error
	if c.Source == Proxmox {
		err = savePVE(ctx, input, c, s)
	} else {
		err = saveDomain(ctx, r, input, c, s)
	}
	if err != nil {
		return Config{}, err
	}
	saved, err := Inspect(ctx, r, c.VM)
	if err != nil || saved.Settings != s {
		return Config{}, ErrVerify
	}
	return saved, nil
}

func (c Config) ValidModel(s Settings) bool {
	old := c.Settings
	if old.Mode == s.Mode && old.Model == s.Model {
		return true
	}
	if old.Mode == "" || s.Mode != "custom" && s.Mode != "host-model" && s.Mode != "host-passthrough" && s.Mode != "maximum" {
		return false
	}
	if old.Model == "" {
		return s.Mode != "custom" && s.Model == ""
	}
	return s.Mode == "custom" && safeName.MatchString(s.Model)
}

func savePVE(ctx context.Context, r InputRunner, c Config, s Settings) error {
	old := c.Settings
	cmd := "qm set " + c.ID + " --digest " + c.digest
	if s.Name != old.Name {
		cmd += " --name " + s.Name
	}
	if s.Sockets != old.Sockets || s.Cores != old.Cores || s.VCPU != old.VCPU {
		cmd += fmt.Sprintf(" --sockets %d --cores %d --vcpus %d", s.Sockets, s.Cores, s.VCPU)
	}
	if s.MemoryKiB != old.MemoryKiB {
		cmd += fmt.Sprintf(" --memory %d", s.MemoryKiB/1024)
	}
	if s.Description != old.Description {
		if s.Description == "" {
			cmd += " --delete description"
		} else {
			// A trailing marker prevents command substitution stripping newlines.
			cmd = `notes=$(cat; printf x) && ` + cmd + ` --description="${notes%x}"`
		}
	}
	out, err := r.RunCommandInput(ctx, cmd+" 2>&1", []byte(s.Description), maxOutput)
	_, err = checked(ctx, "qm set", out, err)
	return err
}

const define = `umask 077; f=$(mktemp /tmp/motty-domain.XXXXXXXX) || exit 1; trap 'rm -f "$f"' EXIT; cat >"$f" && LC_ALL=C virsh define --validate "$f" 2>&1`

func saveDomain(ctx context.Context, r Runner, input InputRunner, c Config, s Settings) error {
	renamed := c.Settings.Name != s.Name
	if renamed {
		rows, err := List(ctx, r)
		if err != nil {
			return err
		}
		for _, vm := range rows {
			if vm.Name == s.Name {
				return ErrChanged
			}
		}
		if _, err = run(ctx, r, "virsh domrename", virsh+"domrename "+c.ID+" "+s.Name); err != nil {
			return err
		}
		updated, err := Inspect(ctx, r, c.VM)
		want := c.Settings
		want.Name = s.Name
		if err != nil || updated.Settings != want {
			return ErrPartial
		}
		c = updated
	}
	if s == c.Settings {
		return nil
	}
	err := writeDomain(ctx, r, input, c, s)
	if err != nil && renamed {
		return ErrPartial
	}
	return err
}

// A regular dump omits security-sensitive attributes. Fetch the complete
// definition only for the write and keep it out of the window and logs.
func writeDomain(ctx context.Context, r Runner, input InputRunner, c Config, s Settings) error {
	raw, err := run(ctx, r, "virsh dumpxml (write)", virsh+"dumpxml --inactive --security-info "+c.ID)
	if err != nil {
		return err
	}
	secure, err := parseXML(c.VM, raw)
	if err != nil || secure.Settings != c.Settings {
		return ErrChanged
	}
	latest, err := Inspect(ctx, r, c.VM)
	if err != nil {
		return err
	}
	if latest.XML != c.XML {
		return ErrChanged
	}
	data, err := patchXML(secure, s)
	if err == nil {
		var out []byte
		out, err = input.RunCommandInput(ctx, define, []byte(data), maxOutput)
		_, err = checked(ctx, "virsh define", out, err)
	}
	return err
}

// patchXML copies untouched byte ranges verbatim, including device XML,
// namespace prefixes, vendor extensions and comments. Only direct children
// of domain and the selected CPU fields may be changed.
func patchXML(c Config, s Settings) (string, error) {
	raw := c.XML
	d := xml.NewDecoder(strings.NewReader(raw))
	old := c.Settings
	var b strings.Builder
	last := 0
	var path []string
	seen := map[string]bool{}
	var insert string
	for {
		start := int(d.InputOffset())
		tok, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", ErrMalformed
		}
		switch el := tok.(type) {
		case xml.EndElement:
			if len(path) == 1 {
				if !seen["domain/description"] && s.Description != "" {
					insert += "<description>" + escaped(s.Description) + "</description>"
				}
				if !seen["domain/currentMemory"] && s.MemoryKiB != s.MaxMemoryKiB {
					insert += fmt.Sprintf("<currentMemory unit='KiB'>%d</currentMemory>", s.MemoryKiB)
				}
				b.WriteString(raw[last:start])
				b.WriteString(insert)
				last = start
			}
			path = path[:len(path)-1]
		case xml.StartElement:
			name := el.Name.Local
			if el.Name.Space != "" {
				name = "?"
			}
			path = append(path, name)
			if len(path) > 3 {
				continue
			}
			key := strings.Join(path, "/")
			var value string
			replace := false
			attrs := map[string]string{}
			switch key {
			case "domain/description":
				value, replace = s.Description, s.Description != old.Description
			case "domain/memory", "domain/currentMemory":
				n, prev := s.MemoryKiB, old.MemoryKiB
				if name == "memory" {
					n, prev = s.MaxMemoryKiB, old.MaxMemoryKiB
				}
				if n != prev {
					attrs["unit"] = "KiB"
					value, replace = strconv.FormatUint(n, 10), true
				}
			case "domain/vcpu":
				if s.MaxVCPU != old.MaxVCPU || s.VCPU != old.VCPU {
					attrs["current"] = strconv.Itoa(s.VCPU)
					value, replace = strconv.Itoa(s.MaxVCPU), true
				}
			case "domain/cpu":
				if s.Mode != old.Mode {
					attrs["mode"] = s.Mode
				}
			case "domain/cpu/model":
				value, replace = s.Model, s.Model != old.Model
			case "domain/cpu/topology":
				if old.Cores != s.Cores || old.Sockets != s.Sockets || old.Threads != s.Threads {
					attrs["cores"] = strconv.Itoa(s.Cores)
					attrs["sockets"] = strconv.Itoa(s.Sockets)
					attrs["threads"] = strconv.Itoa(s.Threads)
				}
			default:
				continue
			}
			if seen[key] {
				return "", ErrMalformed
			}
			seen[key] = true
			if !replace && len(attrs) == 0 {
				continue
			}
			b.WriteString(raw[last:start])
			b.WriteString("<" + name)
			for _, a := range el.Attr {
				if a.Name.Space != "" {
					return "", ErrUnavailable
				}
				if _, ok := attrs[a.Name.Local]; !ok {
					attrs[a.Name.Local] = a.Value
				}
			}
			for k, v := range attrs {
				fmt.Fprintf(&b, " %s=\"%s\"", k, escaped(v))
			}
			last = int(d.InputOffset())
			if replace {
				if err := d.Skip(); err != nil {
					return "", err
				}
				path = path[:len(path)-1]
				last = int(d.InputOffset())
				b.WriteString(">" + escaped(value) + "</" + name + ">")
			} else if strings.HasSuffix(raw[start:last], "/>") {
				b.WriteString("/>")
			} else {
				b.WriteString(">")
			}
		}
	}
	b.WriteString(raw[last:])
	result := b.String()
	parsed, err := parseXML(c.VM, result)
	if err != nil || parsed.Settings != s {
		return "", ErrInvalid
	}
	return result, nil
}

func escaped(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}
