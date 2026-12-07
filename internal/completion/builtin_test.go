package completion

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"strconv"
	"strings"
	"testing"
)

// TestBuiltinMatchesItsSourceManifest checks the embedded snapshot against the
// manifest the generator writes beside it. The catalog ships with the app now,
// so a release that regenerates one without the other must fail here rather
// than ship data that disagrees with its own provenance.
func TestBuiltinMatchesItsSourceManifest(t *testing.T) {
	manifest, err := os.ReadFile("data/SOURCE.txt")
	if err != nil {
		t.Fatalf("read manifest: %v", err)
	}
	fields := make(map[string]string)
	for _, line := range strings.Split(string(manifest), "\n") {
		line = strings.TrimSuffix(line, "\r")
		key, value, ok := strings.Cut(line, ": ")
		if ok {
			fields[key] = value
		}
	}
	catalog, err := Builtin()
	if err != nil {
		t.Fatalf("Builtin: %v", err)
	}
	for key, got := range map[string]string{
		"release": catalog.Release,
		"commit":  catalog.Commit,
		"license": catalog.License,
	} {
		if fields[key] != got {
			t.Fatalf("%s = %q, manifest says %q", key, got, fields[key])
		}
	}
	for key, got := range map[string]int{
		"roots":  catalog.RootCount(),
		"nodes":  catalog.NodeCount(),
		"flags":  catalog.FlagCount(),
		"values": catalog.ValueCount(),
	} {
		want, err := strconv.Atoi(fields[key])
		if err != nil {
			t.Fatalf("manifest %s = %q: %v", key, fields[key], err)
		}
		if got != want {
			t.Fatalf("%s = %d, manifest says %d", key, got, want)
		}
	}
	sum := sha256.Sum256(BuiltinBytes())
	if want := hex.EncodeToString(sum[:]); fields["snapshot-sha256"] != want {
		t.Fatalf("snapshot sha256 = %s, manifest says %s", want, fields["snapshot-sha256"])
	}
}

func TestBuiltinSnapshot(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatalf("Builtin: %v", err)
	}
	if catalog.Source != "carapace-bin" || catalog.Release != "v1.8.1" {
		t.Fatalf("metadata = %q %q", catalog.Source, catalog.Release)
	}
	if catalog.Commit != "6bc2b8d69a2474b6eeb626a85ef83254c2ab7d82" || catalog.License != "MIT" {
		t.Fatalf("provenance = %q %q", catalog.Commit, catalog.License)
	}
	if catalog.RootCount() < 700 || catalog.NodeCount() < 6000 || catalog.ValueCount() < 50 {
		t.Fatalf("snapshot too small: roots=%d nodes=%d values=%d",
			catalog.RootCount(), catalog.NodeCount(), catalog.ValueCount())
	}

	// The embedded snapshot must survive decode/encode byte for byte; this
	// catches non-deterministic ordering in the generator or the decoder.
	if !bytes.Equal(catalog.Encode(), BuiltinBytes()) {
		t.Fatal("decode/encode is not byte-identical to the embedded snapshot")
	}

	if catalog.Lookup([]string{"git", "commit"}) == nil {
		t.Fatal("git commit is missing")
	}
	if catalog.Root("git") == nil || catalog.Root("g") != nil {
		t.Fatal("root lookup by token")
	}
}

func TestBuiltinCompletion(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatalf("Builtin: %v", err)
	}

	result := Complete(catalog, "git s")
	for _, want := range []string{"status", "stash", "submodule"} {
		if !hasCandidate(result, want) {
			t.Fatalf("git s lacks %q", want)
		}
	}

	result = Complete(catalog, "git commit --a")
	for _, want := range []string{"--all", "--amend", "--author"} {
		if !hasCandidate(result, want) {
			t.Fatalf("git commit --a lacks %q in %v", want, candidateTexts(result))
		}
	}

	result = Complete(catalog, "git commit --author ")
	if len(result.Candidates) != 0 {
		t.Fatalf("--author should have no literal values: %v", candidateTexts(result))
	}

	result = Complete(catalog, "docker cont")
	if !hasCandidate(result, "container") {
		t.Fatalf("docker cont = %v", candidateTexts(result))
	}

	// docker compose is a CLI plugin: carapace finds it at runtime, so the
	// snapshot keeps it as the separate docker-compose root. The catalog
	// bridges the two and both spellings must complete the same CLI.
	result = Complete(catalog, "docker comp")
	if !hasCandidate(result, "compose") {
		t.Fatalf("docker comp = %v", candidateTexts(result))
	}
	for _, line := range []string{"docker compose ", "docker-compose "} {
		result = Complete(catalog, line)
		for _, want := range []string{"up", "down", "ps"} {
			if !hasCandidate(result, want) {
				t.Fatalf("%s lacks %q in %v", line, want, candidateTexts(result))
			}
		}
	}
}

func TestBuiltinWrappedCommand(t *testing.T) {
	catalog, err := Builtin()
	if err != nil {
		t.Fatalf("Builtin: %v", err)
	}
	// sudo runs the rest of the line as a command (#1248): the shipped catalog
	// must answer with the wrapped command's own syntax, including after
	// sudo's options and separator.
	for _, line := range []string{"sudo chown ", "sudo -u root chown ", "sudo -- chown "} {
		result := Complete(catalog, line)
		if result.Suppressed || !hasCandidate(result, "--recursive") {
			t.Fatalf("%s lacks --recursive: suppressed=%v candidates=%v", line, result.Suppressed, candidateTexts(result))
		}
	}
	result := Complete(catalog, "sudo chown --r")
	if !hasCandidate(result, "--recursive") {
		t.Fatalf("sudo chown --r = %v", candidateTexts(result))
	}
}
