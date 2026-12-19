package gitsmart

import (
	"bytes"
	"compress/zlib"
	"crypto/sha1"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Kind is the type of a git object.
type Kind uint8

// The object types a pack carries that this package reads or writes.
const (
	Commit Kind = 1
	Tree   Kind = 2
	Blob   Kind = 3
	tag    Kind = 4
)

func (kind Kind) name() string {
	switch kind {
	case Commit:
		return "commit"
	case Tree:
		return "tree"
	case Blob:
		return "blob"
	case tag:
		return "tag"
	}
	return "unknown"
}

// Object is one git object.
type Object struct {
	Kind Kind
	Data []byte
}

// ID is the object's name: the SHA-1 of its header and data, in hex.
func (object Object) ID() string {
	hash := sha1.New()
	fmt.Fprintf(hash, "%s %d\x00", object.Kind.name(), len(object.Data))
	hash.Write(object.Data)
	return hex.EncodeToString(hash.Sum(nil))
}

// Entry is one name in a tree.
type Entry struct {
	// Mode is the octal mode as git writes it: 100644 and 100755 for files,
	// 120000 for a link, 160000 for a submodule, 40000 for a directory.
	Mode string
	Name string
	ID   string
}

// Directory is the mode of an entry that is a tree.
const Directory = "40000"

// File is the mode of a new regular file.
const File = "100644"

func (entry Entry) sortKey() string {
	if entry.Mode == Directory {
		return entry.Name + "/"
	}
	return entry.Name
}

// ParseTree reads a tree object's data.
func ParseTree(data []byte) ([]Entry, error) {
	var entries []Entry
	for len(data) > 0 {
		space := bytes.IndexByte(data, ' ')
		if space < 1 {
			return nil, errors.New("gitsmart: a tree in the repository is malformed")
		}
		mode := string(data[:space])
		data = data[space+1:]
		end := bytes.IndexByte(data, 0)
		if end < 0 || len(data) < end+1+sha1.Size {
			return nil, errors.New("gitsmart: a tree in the repository is malformed")
		}
		entries = append(entries, Entry{Mode: mode, Name: string(data[:end]), ID: hex.EncodeToString(data[end+1 : end+1+sha1.Size])})
		data = data[end+1+sha1.Size:]
	}
	return entries, nil
}

// FormatTree is the data of a tree object with these entries, in the order git
// requires: by name, with a directory compared as if its name ended in a slash.
func FormatTree(entries []Entry) []byte {
	sorted := append([]Entry(nil), entries...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].sortKey() < sorted[j].sortKey() })
	var out bytes.Buffer
	for _, entry := range sorted {
		id, _ := hex.DecodeString(entry.ID)
		out.WriteString(entry.Mode + " " + entry.Name)
		out.WriteByte(0)
		out.Write(id)
	}
	return out.Bytes()
}

// NewCommit is a commit of tree on top of parent (none when empty), made by
// name and email at when.
func NewCommit(tree, parent, name, email, message string, when time.Time) Object {
	var out strings.Builder
	out.WriteString("tree " + tree + "\n")
	if parent != "" {
		out.WriteString("parent " + parent + "\n")
	}
	_, offset := when.Zone()
	sign := '+'
	if offset < 0 {
		sign, offset = '-', -offset
	}
	stamp := fmt.Sprintf("%d %c%02d%02d", when.Unix(), sign, offset/3600, offset%3600/60)
	out.WriteString("author " + name + " <" + email + "> " + stamp + "\n")
	out.WriteString("committer " + name + " <" + email + "> " + stamp + "\n\n")
	out.WriteString(strings.TrimRight(message, "\n") + "\n")
	return Object{Kind: Commit, Data: []byte(out.String())}
}

// commitTree is the tree a commit holds.
func commitTree(data []byte) (string, error) {
	line, _, _ := bytes.Cut(data, []byte("\n"))
	if id, ok := strings.CutPrefix(string(line), "tree "); ok && len(id) == 2*sha1.Size {
		return id, nil
	}
	return "", errors.New("gitsmart: a commit in the repository is malformed")
}

// --- packs ----------------------------------------------------------------

const (
	packOffsetDelta = 6
	packRefDelta    = 7
)

// WritePack is the pack that carries objects, without deltas.
func WritePack(objects []Object) []byte {
	var out bytes.Buffer
	out.WriteString("PACK")
	binary.Write(&out, binary.BigEndian, uint32(2))
	binary.Write(&out, binary.BigEndian, uint32(len(objects)))
	for _, object := range objects {
		size := len(object.Data)
		first := byte(object.Kind)<<4 | byte(size&0x0f)
		size >>= 4
		for size > 0 {
			out.WriteByte(first | 0x80)
			first = byte(size & 0x7f)
			size >>= 7
		}
		out.WriteByte(first)
		compressor, _ := zlib.NewWriterLevel(&out, zlib.BestSpeed)
		compressor.Write(object.Data)
		compressor.Close()
	}
	sum := sha1.Sum(out.Bytes())
	out.Write(sum[:])
	return out.Bytes()
}

const (
	// maxObjectSize bounds one inflated object or delta target, and
	// maxPackInflated bounds everything a pack may inflate to, so a hostile
	// server cannot exhaust memory with a small, highly compressed pack.
	maxObjectSize   = 256 << 20
	maxPackInflated = 1 << 30
)

// packed is an entry of a pack that may still be waiting for its base.
type packed struct {
	kind   Kind
	data   []byte // the object, or the delta
	offset int
	// baseID or baseOffset name what a delta applies to.
	delta      bool
	baseID     string
	baseOffset int
}

// ReadPack reads a pack into its objects by name. Deltas are resolved; the
// pack must carry every base (the fetch is not thin).
func ReadPack(pack []byte) (map[string]Object, error) {
	if len(pack) < 12+sha1.Size || string(pack[:4]) != "PACK" {
		return nil, errors.New("gitsmart: the server sent no pack")
	}
	if version := binary.BigEndian.Uint32(pack[4:8]); version != 2 && version != 3 {
		return nil, fmt.Errorf("gitsmart: pack version %d is not supported", version)
	}
	body, trailer := pack[:len(pack)-sha1.Size], pack[len(pack)-sha1.Size:]
	if sum := sha1.Sum(body); !bytes.Equal(sum[:], trailer) {
		return nil, errors.New("gitsmart: the pack is damaged")
	}
	count := int(binary.BigEndian.Uint32(pack[8:12]))
	reader := bytes.NewReader(body)
	reader.Seek(12, io.SeekStart)
	entries := make([]packed, 0, min(count, 1<<16))
	inflated := 0
	for range count {
		entry := packed{offset: len(body) - reader.Len()}
		header, err := reader.ReadByte()
		if err != nil {
			return nil, errors.New("gitsmart: the pack ends early")
		}
		kind := header >> 4 & 7
		size := int(header & 0x0f)
		for shift := 4; header&0x80 != 0; shift += 7 {
			if header, err = reader.ReadByte(); err != nil || shift > 56 {
				return nil, errors.New("gitsmart: the pack is damaged")
			}
			size |= int(header&0x7f) << shift
		}
		switch kind {
		case packRefDelta:
			var base [sha1.Size]byte
			if _, err := io.ReadFull(reader, base[:]); err != nil {
				return nil, errors.New("gitsmart: the pack ends early")
			}
			entry.delta, entry.baseID = true, hex.EncodeToString(base[:])
		case packOffsetDelta:
			value, err := readOffset(reader)
			if err != nil {
				return nil, err
			}
			entry.delta, entry.baseOffset = true, entry.offset-value
		case byte(Commit), byte(Tree), byte(Blob), byte(tag):
			entry.kind = Kind(kind)
		default:
			return nil, errors.New("gitsmart: the pack holds an object of an unknown type")
		}
		if size < 0 || size > maxObjectSize {
			return nil, errors.New("gitsmart: the pack holds an object that is too large")
		}
		if inflated += size; inflated > maxPackInflated {
			return nil, errors.New("gitsmart: the pack inflates to too much data")
		}
		stream, err := zlib.NewReader(reader)
		if err != nil {
			return nil, errors.New("gitsmart: the pack is damaged")
		}
		if entry.data, err = io.ReadAll(io.LimitReader(stream, int64(size)+1)); err != nil || len(entry.data) != size {
			return nil, errors.New("gitsmart: the pack is damaged")
		}
		entries = append(entries, entry)
	}
	return resolve(entries)
}

// readOffset reads the offset of an offset delta's base, which counts back
// from the delta.
func readOffset(reader *bytes.Reader) (int, error) {
	b, err := reader.ReadByte()
	if err != nil {
		return 0, errors.New("gitsmart: the pack ends early")
	}
	value := int(b & 0x7f)
	for b&0x80 != 0 {
		if b, err = reader.ReadByte(); err != nil || value > 1<<56 {
			return 0, errors.New("gitsmart: the pack is damaged")
		}
		value = (value+1)<<7 | int(b&0x7f)
	}
	return value, nil
}

// resolve names every object, applying each delta once its base is known.
func resolve(entries []packed) (map[string]Object, error) {
	objects := make(map[string]Object, len(entries))
	byOffset := make(map[int]Object, len(entries))
	pending := entries
	for len(pending) > 0 {
		var waiting []packed
		for _, entry := range pending {
			object := Object{Kind: entry.kind, Data: entry.data}
			if entry.delta {
				base, ok := byOffset[entry.baseOffset]
				if entry.baseID != "" {
					base, ok = objects[entry.baseID]
				}
				if !ok {
					waiting = append(waiting, entry)
					continue
				}
				data, err := applyDelta(base.Data, entry.data)
				if err != nil {
					return nil, err
				}
				object = Object{Kind: base.Kind, Data: data}
			}
			objects[object.ID()] = object
			byOffset[entry.offset] = object
		}
		if len(waiting) == len(pending) {
			return nil, errors.New("gitsmart: the pack needs an object it does not carry")
		}
		pending = waiting
	}
	return objects, nil
}

// applyDelta rebuilds an object from its base and a delta.
func applyDelta(base, delta []byte) ([]byte, error) {
	bad := errors.New("gitsmart: the pack holds a damaged delta")
	size := func() (int, bool) {
		value := 0
		for shift := 0; len(delta) > 0 && shift < 56; shift += 7 {
			b := delta[0]
			delta = delta[1:]
			value |= int(b&0x7f) << shift
			if b&0x80 == 0 {
				return value, true
			}
		}
		return 0, false
	}
	source, ok := size()
	if !ok || source != len(base) {
		return nil, bad
	}
	target, ok := size()
	if !ok {
		return nil, bad
	}
	if target < 0 || target > maxObjectSize {
		return nil, bad
	}
	out := make([]byte, 0, target)
	for len(delta) > 0 {
		op := delta[0]
		delta = delta[1:]
		if op&0x80 != 0 {
			var offset, length int
			for bit := range 4 {
				if op&(1<<bit) != 0 {
					if len(delta) == 0 {
						return nil, bad
					}
					offset |= int(delta[0]) << (8 * bit)
					delta = delta[1:]
				}
			}
			for bit := range 3 {
				if op&(0x10<<bit) != 0 {
					if len(delta) == 0 {
						return nil, bad
					}
					length |= int(delta[0]) << (8 * bit)
					delta = delta[1:]
				}
			}
			if length == 0 {
				length = 0x10000
			}
			if offset < 0 || length < 0 || offset+length > len(base) {
				return nil, bad
			}
			if len(out)+length > target {
				return nil, bad
			}
			out = append(out, base[offset:offset+length]...)
			continue
		}
		if op == 0 || int(op) > len(delta) {
			return nil, bad
		}
		if len(out)+int(op) > target {
			return nil, bad
		}
		out = append(out, delta[:op]...)
		delta = delta[op:]
	}
	if len(out) != target {
		return nil, bad
	}
	return out, nil
}
