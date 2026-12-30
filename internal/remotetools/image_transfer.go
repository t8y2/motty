package remotetools

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrImageMismatch reports that an image read back after loading is not the
// image that was sent.
var ErrImageMismatch = errors.New("remotetools: loaded image does not match")

// ImageInfo is what an image's inspect reports about its identity, platform
// and size. OS, Architecture and Variant are in the canonical platform form
// NormalizePlatform returns.
type ImageInfo struct {
	ID           string
	OS           string
	Architecture string
	Variant      string
	Size         int64
}

// EnginePlatform is the platform a host's container engine runs images for,
// in the canonical platform form NormalizePlatform returns.
type EnginePlatform struct {
	OS           string
	Architecture string
	Variant      string
}

// imageInfoAttempts are the image inspect templates to try in order. Podman's
// inspect may not know .Variant, so an engine that rejects that field falls
// through to the template without it, which leaves Variant empty.
var imageInfoAttempts = []struct {
	format string
	fields int
}{
	{"{{.Id}}|{{.Os}}|{{.Architecture}}|{{.Variant}}|{{.Size}}", 5},
	{"{{.Id}}|{{.Os}}|{{.Architecture}}|{{.Size}}", 4},
}

// ReadImageInfo reads an image's identity, platform and size from the engine's
// image inspect. The command is written with the package's "docker" verb so
// the runner substitutes the engine it resolved, as every container command
// here is. CRI has no image inspect in this form.
func ReadImageInfo(ctx context.Context, runner Runner, runtime Runtime, reference string) (ImageInfo, error) {
	if runtime.IsCRI() {
		return ImageInfo{}, ErrEngineUnsupported
	}
	if !ValidReference(reference) {
		return ImageInfo{}, fmt.Errorf("remotetools: %q is not an image reference", reference)
	}
	var failure error
	for _, attempt := range imageInfoAttempts {
		command := "docker image inspect --format '" + attempt.format + "' " + reference + " 2>&1"
		output, err := runner.RunCommand(ctx, command, maxOutput)
		if err == nil {
			info, parseErr := parseImageInfo(output, attempt.fields)
			if parseErr != nil {
				return ImageInfo{}, parseErr
			}
			return info, nil
		}
		failure = engineCommandFailure(output, err)
		if errors.Is(failure, ErrNoContainerRuntime) || !templateFieldError(output) {
			return ImageInfo{}, failure
		}
	}
	if failure == nil {
		failure = ErrMalformed
	}
	return ImageInfo{}, failure
}

// IsImageNotFound reports whether an inspect failure says the engine does not
// hold the image, rather than a transport, engine or parse failure. Only this
// answer may be treated as an absent tag before loading.
func IsImageNotFound(err error) bool {
	var failure *Failure
	if !errors.As(err, &failure) {
		return false
	}
	message := strings.ToLower(failure.Message)
	if failure.Detail != "" {
		message += "\n" + strings.ToLower(failure.Detail)
	}
	for _, phrase := range []string{"no such image", "image not known", "no such object", "image not found"} {
		if strings.Contains(message, phrase) {
			return true
		}
	}
	return false
}

// parseImageInfo reads the pipe-separated fields of an image inspect template.
func parseImageInfo(output []byte, fields int) (ImageInfo, error) {
	firstLine := ""
	for _, raw := range strings.Split(string(output), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" {
			continue
		}
		if firstLine == "" {
			firstLine = line
		}
		parts := strings.SplitN(line, "|", fields)
		if len(parts) != fields {
			continue
		}
		info, ok := parseImageInfoCells(parts, fields)
		if !ok {
			return ImageInfo{}, &Failure{Message: line, Err: ErrMalformed}
		}
		return info, nil
	}
	if firstLine != "" {
		return ImageInfo{}, &Failure{Message: firstLine, Err: ErrMalformed}
	}
	return ImageInfo{}, ErrMalformed
}

func parseImageInfoCells(parts []string, fields int) (ImageInfo, bool) {
	id := strings.TrimSpace(parts[0])
	if !validImageID(id) {
		return ImageInfo{}, false
	}
	variant := ""
	if fields == 5 {
		variant = parts[3]
	}
	platform, ok := NormalizePlatform(parts[1], parts[2], variant)
	if !ok {
		return ImageInfo{}, false
	}
	size, err := strconv.ParseInt(strings.TrimSpace(parts[fields-1]), 10, 64)
	if err != nil || size < 0 {
		return ImageInfo{}, false
	}
	return ImageInfo{
		ID:           id,
		OS:           platform.OS,
		Architecture: platform.Architecture,
		Variant:      platform.Variant,
		Size:         size,
	}, true
}

func validImageID(id string) bool {
	hex := strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "sha256:")
	return isHexID(hex)
}

// ImageRepository is the repository part of an image reference, without its tag
// or digest. A registry port is kept: localhost:5000/app:1 names localhost:5000/app.
func ImageRepository(reference string) string {
	repository, _ := splitImageRepositoryTag(reference)
	return repository
}

// ImageTag is the tag of an image reference, "latest" when none is written.
func ImageTag(reference string) string {
	_, tag := splitImageRepositoryTag(reference)
	if tag == "" {
		return "latest"
	}
	return tag
}

// splitImageRepositoryTag splits an image reference at the colon that starts its
// tag, ignoring a registry port and any digest.
func splitImageRepositoryTag(reference string) (string, string) {
	value := strings.TrimSpace(reference)
	if at := strings.IndexByte(value, '@'); at >= 0 {
		value = value[:at]
	}
	slash := strings.LastIndexByte(value, '/')
	colon := strings.LastIndexByte(value, ':')
	if colon > slash {
		return value[:colon], value[colon+1:]
	}
	return value, ""
}

func normalizeImageRepository(repository string) string {
	value := strings.ToLower(strings.TrimSpace(repository))
	for _, prefix := range []string{
		"docker.io/library/", "index.docker.io/library/", "registry-1.docker.io/library/",
		"docker.io/", "index.docker.io/", "registry-1.docker.io/",
	} {
		if rest, ok := strings.CutPrefix(value, prefix); ok {
			return rest
		}
	}
	return value
}

// ReadRepositoryTags lists the tags of reference's repository on the target
// engine, so the dialog can tell whether the target already holds an older or
// newer version of the same application. A listing failure returns an error,
// which the caller may ignore: it only withholds the version hint.
func ReadRepositoryTags(ctx context.Context, runner Runner, runtime Runtime, reference string) ([]string, error) {
	if runtime.IsCRI() {
		return nil, ErrEngineUnsupported
	}
	if !ValidReference(reference) {
		return nil, fmt.Errorf("remotetools: %q is not an image reference", reference)
	}
	repository := ImageRepository(reference)
	if repository == "" {
		return nil, fmt.Errorf("remotetools: %q has no repository", reference)
	}
	output, err := runner.RunCommand(ctx, "docker images --format '{{.Repository}}:{{.Tag}}' 2>&1", maxOutput)
	if err != nil {
		return nil, engineCommandFailure(output, err)
	}
	wanted := normalizeImageRepository(repository)
	seen := make(map[string]bool)
	var tags []string
	for _, raw := range strings.Split(string(output), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" {
			continue
		}
		name, tag := splitImageRepositoryTag(line)
		if tag == "" || tag == "<none>" || strings.EqualFold(name, "<none>") {
			continue
		}
		if normalizeImageRepository(name) != wanted || seen[tag] {
			continue
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	return tags, nil
}

// ParseImageVersion reads a leading numeric version from an image tag, such as
// 1.2.3 in "1.2.3-alpine" or "v5.8.9", into up to four numeric components. Tags
// without a leading number, such as "latest", report ok as false.
func ParseImageVersion(tag string) ([4]int, bool) {
	var version [4]int
	value := strings.TrimSpace(tag)
	if value == "" || strings.EqualFold(value, "latest") {
		return version, false
	}
	if value[0] == 'v' || value[0] == 'V' {
		value = value[1:]
	}
	end := 0
	for end < len(value) {
		character := value[end]
		if character >= '0' && character <= '9' || character == '.' {
			end++
			continue
		}
		break
	}
	if end == 0 {
		return version, false
	}
	fields := strings.Split(value[:end], ".")
	if len(fields) > len(version) {
		fields = fields[:len(version)]
	}
	for index, field := range fields {
		if field == "" {
			return [4]int{}, false
		}
		number, err := strconv.Atoi(field)
		if err != nil || number < 0 {
			return [4]int{}, false
		}
		version[index] = number
	}
	return version, true
}

// CompareImageVersions compares two parsed versions component by component and
// returns -1 when first is older, 1 when it is newer, and 0 when they match.
func CompareImageVersions(first, second [4]int) int {
	for index := range first {
		switch {
		case first[index] < second[index]:
			return -1
		case first[index] > second[index]:
			return 1
		}
	}
	return 0
}

// enginePlatformCommands are the engine queries to try in order: Docker's
// info fields, Podman's info fields, and Docker version's server fields. An
// engine whose format lacks the fields falls through to the next; a host whose
// engine has none of them falls back to uname.
var enginePlatformCommands = []string{
	"docker info --format '{{.OSType}}/{{.Architecture}}' 2>&1",
	"docker info --format '{{.Host.OS}}/{{.Host.Arch}}' 2>&1",
	"docker version --format '{{.Server.Os}}/{{.Server.Arch}}' 2>&1",
}

// ReadEnginePlatform reads the platform the host's engine runs images for. It
// asks the engine's info (and version) templates first; when those are not
// understood, or the fields are missing, it falls back to uname -s and uname -m
// on a non-Windows host. A missing CLI or a failure such as a refused socket is
// reported as an error rather than hidden by the fallback.
func ReadEnginePlatform(ctx context.Context, runner Runner, runtime Runtime) (EnginePlatform, error) {
	if runtime.IsCRI() {
		return EnginePlatform{}, ErrEngineUnsupported
	}
	var unsupported error
	for _, command := range enginePlatformCommands {
		output, err := runner.RunCommand(ctx, command, maxOutput)
		if err == nil {
			platform, parseErr := parseEnginePlatform(output)
			if parseErr != nil {
				return EnginePlatform{}, parseErr
			}
			return platform, nil
		}
		failure := engineCommandFailure(output, err)
		if errors.Is(failure, ErrNoContainerRuntime) || !engineFormatUnsupported(output) {
			return EnginePlatform{}, failure
		}
		unsupported = failure
	}
	if runnerSystem(runner) == "windows" {
		if unsupported == nil {
			unsupported = ErrUnsupported
		}
		return EnginePlatform{}, unsupported
	}
	return readUnamePlatform(ctx, runner)
}

func engineFormatUnsupported(output []byte) bool {
	if templateFieldError(output) {
		return true
	}
	text := strings.ToLower(string(output))
	return strings.Contains(text, "unknown flag") ||
		strings.Contains(text, "flag provided but not defined") ||
		strings.Contains(text, "unknown shorthand flag")
}

func parseEnginePlatform(output []byte) (EnginePlatform, error) {
	for _, raw := range strings.Split(string(output), "\n") {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" {
			continue
		}
		osName, architecture, ok := strings.Cut(line, "/")
		if !ok {
			return EnginePlatform{}, &Failure{Message: line, Err: ErrMalformed}
		}
		platform, ok := NormalizePlatform(osName, architecture, "")
		if !ok {
			return EnginePlatform{}, &Failure{Message: line, Err: ErrMalformed}
		}
		return platform, nil
	}
	return EnginePlatform{}, ErrMalformed
}

func readUnamePlatform(ctx context.Context, runner Runner) (EnginePlatform, error) {
	osOutput, err := runner.RunCommand(ctx, "uname -s", 256)
	if err != nil {
		return EnginePlatform{}, engineCommandFailure(osOutput, err)
	}
	archOutput, err := runner.RunCommand(ctx, "uname -m", 256)
	if err != nil {
		return EnginePlatform{}, engineCommandFailure(archOutput, err)
	}
	platform, ok := NormalizePlatform(string(osOutput), string(archOutput), "")
	if !ok {
		return EnginePlatform{}, ErrMalformed
	}
	return platform, nil
}

// engineCommandFailure turns a failed engine command's output into the error
// callers act on: a missing CLI, the engine's first error line, or the error.
func engineCommandFailure(output []byte, err error) error {
	if missingContainerCLI(output) {
		return ErrNoContainerRuntime
	}
	text := strings.TrimSpace(string(output))
	if text == "" {
		return err
	}
	line, _, _ := strings.Cut(text, "\n")
	line = strings.TrimSpace(line)
	if line == "" {
		return err
	}
	return &Failure{Message: line, Err: err, Detail: text}
}

// NormalizePlatform puts an OS, architecture and variant into the canonical
// platform form OCI images use: OS and architecture are lowercased, and the
// aliases uname and engines print are folded (x86_64 -> amd64, aarch64 ->
// arm64, armv7l or armv7 -> arm/v7). An architecture may itself carry the
// variant as in "arm/v7"; an explicit variant takes its place. ok is false
// when a value is missing or not a platform token.
func NormalizePlatform(osName, architecture, variant string) (EnginePlatform, bool) {
	normalizedOS, ok := normalizePlatformOS(osName)
	if !ok {
		return EnginePlatform{}, false
	}
	normalizedArch, normalizedVariant, ok := normalizePlatformArch(architecture, variant)
	if !ok {
		return EnginePlatform{}, false
	}
	return EnginePlatform{OS: normalizedOS, Architecture: normalizedArch, Variant: normalizedVariant}, true
}

func normalizePlatformOS(value string) (string, bool) {
	osName := strings.ToLower(strings.TrimSpace(value))
	switch osName {
	case "linux", "gnu/linux":
		osName = "linux"
	case "windows", "win32":
		osName = "windows"
	case "darwin", "macos", "osx":
		osName = "darwin"
	}
	if !validPlatformToken(osName) {
		return "", false
	}
	return osName, true
}

func normalizePlatformArch(architecture, variant string) (string, string, bool) {
	arch := strings.ToLower(strings.TrimSpace(architecture))
	normalizedVariant, ok := normalizePlatformVariant(variant)
	if !ok {
		return "", "", false
	}
	if base, rest, found := strings.Cut(arch, "/"); found {
		arch = strings.TrimSpace(base)
		if normalizedVariant == "" {
			normalizedVariant, ok = normalizePlatformVariant(rest)
			if !ok {
				return "", "", false
			}
		}
	}
	switch arch {
	case "x86_64", "x86-64":
		arch = "amd64"
	case "aarch64", "aarch64_be":
		arch = "arm64"
	case "i386", "i486", "i586", "i686", "x86":
		arch = "386"
	case "armv6l", "armv6", "armel":
		arch = "arm"
		if normalizedVariant == "" {
			normalizedVariant = "v6"
		}
	case "armv7l", "armv7", "armhf":
		arch = "arm"
		if normalizedVariant == "" {
			normalizedVariant = "v7"
		}
	case "armv8l", "armv8":
		arch = "arm"
		if normalizedVariant == "" {
			normalizedVariant = "v8"
		}
	case "arm64v8":
		arch = "arm64"
		if normalizedVariant == "" {
			normalizedVariant = "v8"
		}
	case "powerpc64le":
		arch = "ppc64le"
	case "powerpc64":
		arch = "ppc64"
	case "loongarch64":
		arch = "loong64"
	}
	if !validPlatformToken(arch) {
		return "", "", false
	}
	return arch, normalizedVariant, true
}

func normalizePlatformVariant(value string) (string, bool) {
	variant := strings.ToLower(strings.TrimSpace(value))
	if variant == "" {
		return "", true
	}
	if digitsOnly(variant) {
		variant = "v" + variant
	}
	if !validPlatformToken(variant) {
		return "", false
	}
	return variant, true
}

func digitsOnly(value string) bool {
	if value == "" {
		return false
	}
	for index := 0; index < len(value); index++ {
		if value[index] < '0' || value[index] > '9' {
			return false
		}
	}
	return true
}

func validPlatformToken(value string) bool {
	if value == "" || len(value) > 32 {
		return false
	}
	for index := 0; index < len(value); index++ {
		c := value[index]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.' {
			continue
		}
		return false
	}
	return true
}

// PlatformMatches reports whether an image can run on the engine's platform:
// OS and architecture must be equal, variants that are both known must be
// equal, and 32-bit arm needs a known variant on both sides, because arm/v6
// and arm/v7 images are not interchangeable. An unknown variant on one side
// of any other architecture does not prevent the match.
func PlatformMatches(image ImageInfo, engine EnginePlatform) bool {
	imagePlatform, ok := NormalizePlatform(image.OS, image.Architecture, image.Variant)
	if !ok {
		return false
	}
	enginePlatform, ok := NormalizePlatform(engine.OS, engine.Architecture, engine.Variant)
	if !ok {
		return false
	}
	return platformsCompatible(imagePlatform, enginePlatform)
}

func platformsCompatible(image, engine EnginePlatform) bool {
	if image.OS != engine.OS || image.Architecture != engine.Architecture {
		return false
	}
	if image.Variant != "" && engine.Variant != "" {
		return image.Variant == engine.Variant
	}
	if platformVariantRequired(image.Architecture) {
		return image.Variant != "" && engine.Variant != ""
	}
	return true
}

// platformVariantRequired reports whether an architecture's variant is needed
// to say which image runs: 32-bit arm splits into incompatible v6 and v7
// builds. amd64 and arm64 have a single variant in practice, so an engine that
// does not report one still matches.
func platformVariantRequired(architecture string) bool {
	return architecture == "arm"
}

// SaveStreamCommand is the command line that writes an image to standard
// output so it can be streamed to another host, instead of SaveCommand's file
// on the server. The reference is validated and left unquoted as SaveCommand
// leaves it. CRI has no image save.
func SaveStreamCommand(runtime Runtime, reference string) (string, bool) {
	if runtime.IsCRI() || !ValidReference(reference) {
		return "", false
	}
	return runtime.Command() + " save " + reference, true
}

// LoadCommand is the command line that reads an image archive from standard
// input. Docker, Podman and nerdctl all read stdin when no input file is named.
// CRI has no image load.
func LoadCommand(runtime Runtime) (string, bool) {
	if runtime.IsCRI() {
		return "", false
	}
	return runtime.Command() + " load", true
}

// VerifyLoadedImage reads reference back from the target engine and checks it
// is the image that was sent: the same image ID and a compatible platform. It
// returns the loaded image's info; a mismatch is an error wrapping
// ErrImageMismatch. reference must resolve on the target: normally the tag
// docker load restored, or the image ID when the archive carried no tag.
func VerifyLoadedImage(ctx context.Context, runner Runner, runtime Runtime, reference string, expected ImageInfo) (ImageInfo, error) {
	loaded, err := ReadImageInfo(ctx, runner, runtime, reference)
	if err != nil {
		return ImageInfo{}, err
	}
	if expected.ID != "" && !imageIDsEqual(expected.ID, loaded.ID) {
		return loaded, &Failure{
			Message: fmt.Sprintf("remotetools: loaded image %s has ID %s, expected %s", reference, loaded.ID, expected.ID),
			Err:     ErrImageMismatch,
		}
	}
	expectedPlatform, ok := NormalizePlatform(expected.OS, expected.Architecture, expected.Variant)
	if !ok {
		return loaded, &Failure{
			Message: fmt.Sprintf("remotetools: expected image %s has no valid platform", reference),
			Err:     ErrImageMismatch,
		}
	}
	loadedPlatform, ok := NormalizePlatform(loaded.OS, loaded.Architecture, loaded.Variant)
	if !ok || !platformsCompatible(expectedPlatform, loadedPlatform) {
		return loaded, &Failure{
			Message: fmt.Sprintf("remotetools: loaded image %s platform %s does not match %s", reference, platformText(loadedPlatform), platformText(expectedPlatform)),
			Err:     ErrImageMismatch,
		}
	}
	return loaded, nil
}

func imageIDsEqual(first, second string) bool {
	normalize := func(id string) string {
		return strings.TrimPrefix(strings.ToLower(strings.TrimSpace(id)), "sha256:")
	}
	return normalize(first) == normalize(second)
}

func platformText(platform EnginePlatform) string {
	text := platform.OS + "/" + platform.Architecture
	if platform.Variant != "" {
		text += "/" + platform.Variant
	}
	return text
}
