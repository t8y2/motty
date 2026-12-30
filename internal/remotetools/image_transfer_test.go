package remotetools

import (
	"context"
	"errors"
	"strings"
	"testing"
)

const (
	testImageID      = "sha256:0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	testOtherImageID = "sha256:fedcba9876543210fedcba9876543210fedcba9876543210fedcba9876543210"
)

func templateFailure(field string) scriptedResult {
	return scriptedResult{
		output: "template: :1:5: executing \"\" at <." + field + ">: can't evaluate field " + field + " in type *image.ImageData\n",
		err:    errors.New("exit status 1"),
	}
}

func TestSaveStreamCommandAndLoadCommandNameTheRuntimeCLI(t *testing.T) {
	for _, test := range []struct {
		runtime Runtime
		save    string
		load    string
	}{
		{RuntimeDocker, "docker save nginx:1", "docker load"},
		{RuntimePodman, "podman save nginx:1", "podman load"},
		{RuntimeContainerd, "nerdctl save nginx:1", "nerdctl load"},
		{RuntimeContainerdK8s, "nerdctl --namespace k8s.io save nginx:1", "nerdctl --namespace k8s.io load"},
	} {
		if command, ok := SaveStreamCommand(test.runtime, "nginx:1"); !ok || command != test.save {
			t.Errorf("SaveStreamCommand(%v) = %q, %v; want %q", test.runtime, command, ok, test.save)
		}
		if command, ok := LoadCommand(test.runtime); !ok || command != test.load {
			t.Errorf("LoadCommand(%v) = %q, %v; want %q", test.runtime, command, ok, test.load)
		}
	}
	for _, runtime := range []Runtime{RuntimeCRIO, RuntimeContainerdCRI} {
		if command, ok := SaveStreamCommand(runtime, "nginx:1"); ok {
			t.Errorf("SaveStreamCommand(%v) = %q, want refusal", runtime, command)
		}
		if command, ok := LoadCommand(runtime); ok {
			t.Errorf("LoadCommand(%v) = %q, want refusal", runtime, command)
		}
	}
	for _, reference := range []string{"nginx; reboot", "a b", "--all-tags", "", "$(id)", "nginx:1 -o x"} {
		if command, ok := SaveStreamCommand(RuntimeDocker, reference); ok {
			t.Errorf("SaveStreamCommand(%q) = %q, want refusal", reference, command)
		}
	}
	if command, ok := SaveStreamCommand(RuntimePodman, "ghcr.io/org/app:1.2@sha256:abc"); !ok || command != "podman save ghcr.io/org/app:1.2@sha256:abc" {
		t.Errorf("SaveStreamCommand digest = %q, %v", command, ok)
	}
}

func TestReadImageInfoParsesTheInspectTemplate(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{
		output: testImageID + "|linux|amd64||123456789\n",
	}}}
	info, err := ReadImageInfo(context.Background(), runner, RuntimeDocker, "nginx:1")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != testImageID || info.OS != "linux" || info.Architecture != "amd64" || info.Variant != "" || info.Size != 123456789 {
		t.Fatalf("info = %+v", info)
	}
	wantCommand := "docker image inspect --format '{{.Id}}|{{.Os}}|{{.Architecture}}|{{.Variant}}|{{.Size}}' nginx:1 2>&1"
	if len(runner.commands) != 1 || runner.commands[0] != wantCommand {
		t.Fatalf("commands = %q, want %q", runner.commands, wantCommand)
	}

	podman := &scriptedRunner{results: []scriptedResult{{
		output: testImageID + "|linux|arm|v7|42\n",
	}}}
	info, err = ReadImageInfo(context.Background(), podman, RuntimePodman, "ghcr.io/team/app:1")
	if err != nil || info.Architecture != "arm" || info.Variant != "v7" || info.Size != 42 {
		t.Fatalf("podman info = %+v, %v", info, err)
	}
	// Every runner command keeps the package's "docker" verb; the resolved
	// runner substitutes the engine it found.
	if len(podman.commands) != 1 || !strings.HasPrefix(podman.commands[0], "docker image inspect ") || !strings.HasSuffix(podman.commands[0], " ghcr.io/team/app:1 2>&1") {
		t.Fatalf("podman command = %q", podman.commands)
	}
}

func TestReadImageInfoFallsBackWhenVariantIsUnavailable(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		templateFailure("Variant"),
		{output: testImageID + "|linux|arm|4242\n"},
	}}
	info, err := ReadImageInfo(context.Background(), runner, RuntimePodman, "nginx:1")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != testImageID || info.OS != "linux" || info.Architecture != "arm" || info.Variant != "" || info.Size != 4242 {
		t.Fatalf("info = %+v", info)
	}
	wantFallback := "docker image inspect --format '{{.Id}}|{{.Os}}|{{.Architecture}}|{{.Size}}' nginx:1 2>&1"
	if len(runner.commands) != 2 || runner.commands[1] != wantFallback {
		t.Fatalf("commands = %q, want the fallback %q", runner.commands, wantFallback)
	}
}

func TestReadImageInfoFallsBackWhenMapHasNoVariantKey(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		{
			output: "template parsing error:template: :1:36: executing \"\" at <.Variant>: map has no entry for key \"Variant\"\n",
			err:    errors.New("exit status 1"),
		},
		{output: testImageID + "|linux|amd64|4242\n"},
	}}
	info, err := ReadImageInfo(context.Background(), runner, RuntimeDocker, "emqx/emqx:5.8.9")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != testImageID || info.OS != "linux" || info.Architecture != "amd64" || info.Size != 4242 {
		t.Fatalf("info = %+v", info)
	}
	if len(runner.commands) != 2 || runner.commands[1] != "docker image inspect --format '{{.Id}}|{{.Os}}|{{.Architecture}}|{{.Size}}' emqx/emqx:5.8.9 2>&1" {
		t.Fatalf("commands = %q", runner.commands)
	}
}

func TestReadImageInfoReportsMalformedOutput(t *testing.T) {
	for _, output := range []string{
		"",
		"garbage\n",
		testImageID + "||amd64||10\n",
		testImageID + "|linux|||10\n",
		"short|linux|amd64||10\n",
		testImageID + "|linux|amd64||not-a-size\n",
		testImageID + "|linux|amd64||-1\n",
		testImageID + "|linux|not an arch||10\n",
	} {
		runner := &scriptedRunner{results: []scriptedResult{{output: output}}}
		if _, err := ReadImageInfo(context.Background(), runner, RuntimeDocker, "nginx:1"); !errors.Is(err, ErrMalformed) {
			t.Errorf("ReadImageInfo(%q) = %v, want ErrMalformed", output, err)
		}
	}
}

func TestReadImageInfoReadsNerdctlInspect(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{output: testImageID + "|linux|amd64|v8|42\n"}}}
	info, err := ReadImageInfo(context.Background(), runner, RuntimeContainerd, "nginx:1")
	if err != nil {
		t.Fatal(err)
	}
	if info.ID != testImageID || info.Architecture != "amd64" || info.Variant != "v8" || info.Size != 42 {
		t.Fatalf("info = %+v", info)
	}
	if len(runner.commands) != 1 || runner.commands[0] != "docker image inspect --format '{{.Id}}|{{.Os}}|{{.Architecture}}|{{.Variant}}|{{.Size}}' nginx:1 2>&1" {
		t.Fatalf("commands = %q", runner.commands)
	}
}

func TestReadImageInfoReportsMissingTemplateFields(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{templateFailure("Variant"), templateFailure("Size")}}
	_, err := ReadImageInfo(context.Background(), runner, RuntimePodman, "nginx:1")
	var failure *Failure
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "Size") {
		t.Fatalf("ReadImageInfo = %v, want the engine's template failure", err)
	}
	if len(runner.commands) != 2 || strings.Contains(runner.commands[1], ".Variant") {
		t.Fatalf("commands = %q, want the template without Variant", runner.commands)
	}
}

func TestReadImageInfoReportEngineFailuresAndRefusals(t *testing.T) {
	_, err := ReadImageInfo(context.Background(), &fixedRunner{output: "Error: No such image: nope:latest\n", err: errors.New("exit status 1")}, RuntimeDocker, "nope:latest")
	var failure *Failure
	if !errors.As(err, &failure) || !strings.Contains(failure.Message, "No such image") || errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("missing image = %v", err)
	}
	if _, err := ReadImageInfo(context.Background(), &fixedRunner{output: "motty-docker-missing\n", err: errors.New("exit status 127")}, RuntimeDocker, "nginx:1"); !errors.Is(err, ErrNoContainerRuntime) {
		t.Fatalf("missing CLI = %v", err)
	}
	permission := "permission denied while trying to connect to the Docker daemon socket at unix:///var/run/docker.sock\n"
	if _, err := ReadImageInfo(context.Background(), &fixedRunner{output: permission, err: errors.New("exit status 1")}, RuntimeDocker, "nginx:1"); !errors.Is(err, ErrContainerPermission) {
		t.Fatalf("permission denied = %v", err)
	}
	invalid := &scriptedRunner{}
	if _, err := ReadImageInfo(context.Background(), invalid, RuntimeDocker, "nginx; reboot"); err == nil || len(invalid.commands) != 0 {
		t.Fatalf("invalid reference = %v, commands %q", err, invalid.commands)
	}
	for _, runtime := range []Runtime{RuntimeCRIO, RuntimeContainerdCRI} {
		runner := &scriptedRunner{}
		if _, err := ReadImageInfo(context.Background(), runner, runtime, "nginx:1"); !errors.Is(err, ErrEngineUnsupported) || len(runner.commands) != 0 {
			t.Fatalf("%v ReadImageInfo = %v, commands %q", runtime, err, runner.commands)
		}
	}
}

func TestIsImageNotFoundDistinguishesAbsentTagFromEngineFailures(t *testing.T) {
	for _, message := range []string{
		"Error response from daemon: No such image: nginx:1",
		"Error: nginx:1: image not known",
		"FATA[0000] image not found",
	} {
		if !IsImageNotFound(&Failure{Message: message}) {
			t.Errorf("%q must be recognized as an absent image", message)
		}
	}
	// nerdctl prints the not-found reason on a later line; the failure keeps
	// the full output so it still counts as an absent image.
	multiLine := engineCommandFailure([]byte("1 errors:\nno such image: nginx:1\n"), errors.New("exit status 1"))
	if !IsImageNotFound(multiLine) {
		t.Fatalf("multi-line nerdctl error %q must be recognized as an absent image", multiLine.Error())
	}
	for _, err := range []error{
		&Failure{Message: "Error response from daemon: daemon unavailable"},
		&Failure{Message: "permission denied while trying to connect to the Docker daemon"},
		errors.New("i/o timeout"),
		nil,
	} {
		if IsImageNotFound(err) {
			t.Errorf("%v must not be treated as an absent image", err)
		}
	}
}

func TestReadEnginePlatformReadsDockerInfo(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{output: "linux/x86_64\n"}}}
	platform, err := ReadEnginePlatform(context.Background(), runner, RuntimeDocker)
	if err != nil {
		t.Fatal(err)
	}
	if platform != (EnginePlatform{OS: "linux", Architecture: "amd64"}) {
		t.Fatalf("platform = %+v", platform)
	}
	wantCommand := "docker info --format '{{.OSType}}/{{.Architecture}}' 2>&1"
	if len(runner.commands) != 1 || runner.commands[0] != wantCommand {
		t.Fatalf("commands = %q, want %q", runner.commands, wantCommand)
	}
}

func TestReadEnginePlatformFallsBackToPodmanInfo(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		templateFailure("OSType"),
		{output: "linux/aarch64\n"},
	}}
	platform, err := ReadEnginePlatform(context.Background(), runner, RuntimePodman)
	if err != nil {
		t.Fatal(err)
	}
	if platform != (EnginePlatform{OS: "linux", Architecture: "arm64"}) {
		t.Fatalf("platform = %+v", platform)
	}
	if len(runner.commands) != 2 || runner.commands[1] != "docker info --format '{{.Host.OS}}/{{.Host.Arch}}' 2>&1" {
		t.Fatalf("commands = %q", runner.commands)
	}
}

func TestReadEnginePlatformFallsBackToVersionAndUname(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{
		templateFailure("OSType"),
		templateFailure("Os"),
		{output: "linux/armv7l\n"},
	}}
	platform, err := ReadEnginePlatform(context.Background(), runner, RuntimeDocker)
	if err != nil {
		t.Fatal(err)
	}
	if platform != (EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}) {
		t.Fatalf("version fallback platform = %+v", platform)
	}
	if len(runner.commands) != 3 || runner.commands[2] != "docker version --format '{{.Server.Os}}/{{.Server.Arch}}' 2>&1" {
		t.Fatalf("commands = %q", runner.commands)
	}

	uname := &scriptedRunner{results: []scriptedResult{
		templateFailure("OSType"),
		templateFailure("Os"),
		templateFailure("Os"),
		{output: "Linux\n"},
		{output: "armv7l\n"},
	}}
	platform, err = ReadEnginePlatform(context.Background(), uname, RuntimeDocker)
	if err != nil {
		t.Fatal(err)
	}
	if platform != (EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}) {
		t.Fatalf("uname fallback platform = %+v", platform)
	}
	if len(uname.commands) != 5 || uname.commands[3] != "uname -s" || uname.commands[4] != "uname -m" {
		t.Fatalf("commands = %q", uname.commands)
	}
}

func TestReadEnginePlatformSkipsUnameOnWindows(t *testing.T) {
	base := &scriptedRunner{results: []scriptedResult{
		templateFailure("OSType"),
		templateFailure("Os"),
		templateFailure("Os"),
	}}
	if _, err := ReadEnginePlatform(context.Background(), ForSystem(base, "windows"), RuntimeDocker); err == nil {
		t.Fatal("ReadEnginePlatform on Windows with no template fields = nil, want the engine's error")
	}
	if len(base.commands) != 3 {
		t.Fatalf("commands = %d, want only the three engine attempts", len(base.commands))
	}
	for _, command := range base.commands {
		if strings.Contains(command, "uname") {
			t.Fatalf("Windows command = %q, want no uname fallback", command)
		}
	}
}

func TestReadEnginePlatformReportsMalformedOutput(t *testing.T) {
	for _, output := range []string{"", "linux\n", "/amd64\n", "linux/\n", "linux/amd64 extra\n"} {
		runner := &scriptedRunner{results: []scriptedResult{{output: output}}}
		if _, err := ReadEnginePlatform(context.Background(), runner, RuntimeDocker); !errors.Is(err, ErrMalformed) {
			t.Errorf("ReadEnginePlatform(%q) = %v, want ErrMalformed", output, err)
		}
	}
}

func TestReadEnginePlatformReportsEngineFailures(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{
		output: "motty-docker-missing\n",
		err:    errors.New("exit status 127"),
	}}}
	if _, err := ReadEnginePlatform(context.Background(), runner, RuntimeDocker); !errors.Is(err, ErrNoContainerRuntime) || len(runner.commands) != 1 {
		t.Fatalf("missing CLI = %v, commands %q", err, runner.commands)
	}
	permission := "permission denied while trying to connect to the docker API at unix:///var/run/docker.sock\n"
	runner = &scriptedRunner{results: []scriptedResult{{output: permission, err: errors.New("exit status 1")}}}
	if _, err := ReadEnginePlatform(context.Background(), runner, RuntimeDocker); !errors.Is(err, ErrContainerPermission) || len(runner.commands) != 1 {
		t.Fatalf("permission denied = %v, commands %q", err, runner.commands)
	}
	runner = &scriptedRunner{results: []scriptedResult{{
		output: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock. Is the docker daemon running?\n",
		err:    errors.New("exit status 1"),
	}}}
	if _, err := ReadEnginePlatform(context.Background(), runner, RuntimeDocker); err == nil || len(runner.commands) != 1 {
		t.Fatalf("unreachable engine = %v, commands %q", err, runner.commands)
	}
	for _, runtime := range []Runtime{RuntimeCRIO, RuntimeContainerdCRI} {
		runner := &scriptedRunner{}
		if _, err := ReadEnginePlatform(context.Background(), runner, runtime); !errors.Is(err, ErrEngineUnsupported) || len(runner.commands) != 0 {
			t.Fatalf("%v ReadEnginePlatform = %v, commands %q", runtime, err, runner.commands)
		}
	}
}

func TestNormalizePlatformFoldsEngineAndUnameAliases(t *testing.T) {
	for _, test := range []struct {
		osName       string
		architecture string
		variant      string
		want         EnginePlatform
		ok           bool
	}{
		{"Linux", "x86_64", "", EnginePlatform{OS: "linux", Architecture: "amd64"}, true},
		{"GNU/Linux", "x86-64", "", EnginePlatform{OS: "linux", Architecture: "amd64"}, true},
		{"linux", "aarch64", "", EnginePlatform{OS: "linux", Architecture: "arm64"}, true},
		{"linux", "armv7l", "", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}, true},
		{"linux", "armv7", "", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}, true},
		{"linux", "armhf", "", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}, true},
		{"linux", "armel", "", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v6"}, true},
		{"linux", "arm", "7", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}, true},
		{"linux", "arm", "V7", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}, true},
		{"linux", "arm/v7", "", EnginePlatform{OS: "linux", Architecture: "arm", Variant: "v7"}, true},
		{"linux", "arm64/v8", "", EnginePlatform{OS: "linux", Architecture: "arm64", Variant: "v8"}, true},
		{"linux", "aarch64", "v8", EnginePlatform{OS: "linux", Architecture: "arm64", Variant: "v8"}, true},
		{"linux", "i686", "", EnginePlatform{OS: "linux", Architecture: "386"}, true},
		{"windows", "AMD64", "", EnginePlatform{OS: "windows", Architecture: "amd64"}, true},
		{"Darwin", "arm64", "", EnginePlatform{OS: "darwin", Architecture: "arm64"}, true},
		{"linux", "riscv64", "", EnginePlatform{OS: "linux", Architecture: "riscv64"}, true},
		{"linux", "loongarch64", "", EnginePlatform{OS: "linux", Architecture: "loong64"}, true},
		{"", "amd64", "", EnginePlatform{}, false},
		{"linux", "", "", EnginePlatform{}, false},
		{"linux amd64", "amd64", "", EnginePlatform{}, false},
		{"linux", "amd64", "v 7", EnginePlatform{}, false},
		{"linux", "amd64", "v7/v8", EnginePlatform{}, false},
	} {
		got, ok := NormalizePlatform(test.osName, test.architecture, test.variant)
		if ok != test.ok || got != test.want {
			t.Errorf("NormalizePlatform(%q, %q, %q) = %+v, %v; want %+v, %v", test.osName, test.architecture, test.variant, got, ok, test.want, test.ok)
		}
	}
}

func TestPlatformMatchesRequiresOSArchitectureAndKnownArmVariant(t *testing.T) {
	image := func(osName, architecture, variant string) ImageInfo {
		return ImageInfo{OS: osName, Architecture: architecture, Variant: variant}
	}
	for _, test := range []struct {
		name   string
		image  ImageInfo
		engine EnginePlatform
		want   bool
	}{
		{"amd64 alias", image("linux", "amd64", ""), EnginePlatform{OS: "linux", Architecture: "x86_64"}, true},
		{"arm64 alias", image("linux", "arm64", ""), EnginePlatform{OS: "linux", Architecture: "aarch64"}, true},
		{"os differs", image("linux", "amd64", ""), EnginePlatform{OS: "windows", Architecture: "amd64"}, false},
		{"arch differs", image("linux", "amd64", ""), EnginePlatform{OS: "linux", Architecture: "arm64"}, false},
		{"arm v7 matches uname", image("linux", "arm", "v7"), EnginePlatform{OS: "linux", Architecture: "armv7l"}, true},
		{"arm slash variant matches", image("linux", "arm/v7", ""), EnginePlatform{OS: "linux", Architecture: "armv7"}, true},
		{"arm variants differ", image("linux", "arm", "v6"), EnginePlatform{OS: "linux", Architecture: "armv7l"}, false},
		{"arm image variant unknown", image("linux", "arm", ""), EnginePlatform{OS: "linux", Architecture: "armv7l"}, false},
		{"arm engine variant unknown", image("linux", "arm", "v7"), EnginePlatform{OS: "linux", Architecture: "arm"}, false},
		{"arm both variants unknown", image("linux", "arm", ""), EnginePlatform{OS: "linux", Architecture: "arm"}, false},
		{"arm64 v8 variant matches", image("linux", "arm64", "v8"), EnginePlatform{OS: "linux", Architecture: "arm64", Variant: "v8"}, true},
		{"arm64 variants differ", image("linux", "arm64", "v8"), EnginePlatform{OS: "linux", Architecture: "arm64", Variant: "v9"}, false},
		{"arm64 engine variant unknown", image("linux", "arm64", "v8"), EnginePlatform{OS: "linux", Architecture: "aarch64"}, true},
		{"invalid image", image("", "amd64", ""), EnginePlatform{OS: "linux", Architecture: "amd64"}, false},
		{"invalid engine", image("linux", "amd64", ""), EnginePlatform{OS: "linux", Architecture: ""}, false},
	} {
		if got := PlatformMatches(test.image, test.engine); got != test.want {
			t.Errorf("%s: PlatformMatches(%+v, %+v) = %v, want %v", test.name, test.image, test.engine, got, test.want)
		}
	}
}

func TestImageRepositoryAndTagParsing(t *testing.T) {
	for _, test := range []struct {
		reference  string
		repository string
		tag        string
	}{
		{"nginx:1.25.3", "nginx", "1.25.3"},
		{"nginx", "nginx", "latest"},
		{"ghcr.io/team/app:2.0", "ghcr.io/team/app", "2.0"},
		{"localhost:5000/app:1.0", "localhost:5000/app", "1.0"},
		{"localhost:5000/app", "localhost:5000/app", "latest"},
		{"nginx:1.2@sha256:abc", "nginx", "1.2"},
		{"app@sha256:abc", "app", "latest"},
	} {
		if got := ImageRepository(test.reference); got != test.repository {
			t.Errorf("ImageRepository(%q) = %q, want %q", test.reference, got, test.repository)
		}
		if got := ImageTag(test.reference); got != test.tag {
			t.Errorf("ImageTag(%q) = %q, want %q", test.reference, got, test.tag)
		}
	}
}

func TestImageVersionParsingAndComparison(t *testing.T) {
	parse := func(tag string) ([4]int, bool) { return ParseImageVersion(tag) }
	for _, test := range []struct {
		tag  string
		want [4]int
		ok   bool
	}{
		{"1.2.3", [4]int{1, 2, 3, 0}, true},
		{"v1.2.3-alpine", [4]int{1, 2, 3, 0}, true},
		{"V5.8.9", [4]int{5, 8, 9, 0}, true},
		{"1.25", [4]int{1, 25, 0, 0}, true},
		{"2024.01.02.1", [4]int{2024, 1, 2, 1}, true},
		{"latest", [4]int{}, false},
		{"alpine", [4]int{}, false},
		{"1..2", [4]int{}, false},
		{"1.", [4]int{}, false},
		{"", [4]int{}, false},
	} {
		got, ok := parse(test.tag)
		if got != test.want || ok != test.ok {
			t.Errorf("ParseImageVersion(%q) = %v, %v; want %v, %v", test.tag, got, ok, test.want, test.ok)
		}
	}
	older, _ := parse("1.26-alpine")
	newer, _ := parse("v1.27.0")
	if CompareImageVersions(older, newer) != -1 {
		t.Error("1.26 must be older than 1.27")
	}
	if CompareImageVersions(newer, older) != 1 {
		t.Error("1.27 must be newer than 1.26")
	}
	equal, _ := parse("1.27")
	if CompareImageVersions(equal, newer) != 0 {
		t.Error("1.27 and 1.27.0 are the same version")
	}
}

func TestReadRepositoryTagsFiltersTheSameRepository(t *testing.T) {
	runner := &scriptedRunner{results: []scriptedResult{{
		output: strings.Join([]string{
			"nginx:latest",
			"nginx:1.26-alpine",
			"nginx:1.27",
			"nginx:1.27",
			"ghcr.io/team/app:1.0",
			"localhost:5000/app:1.0",
			"<none>:<none>",
			"",
		}, "\n"),
	}}}
	tags, err := ReadRepositoryTags(context.Background(), runner, RuntimeDocker, "docker.io/library/nginx:1.27")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"latest", "1.26-alpine", "1.27"}
	if len(tags) != len(want) {
		t.Fatalf("tags = %v, want %v", tags, want)
	}
	for i := range want {
		if tags[i] != want[i] {
			t.Fatalf("tags = %v, want %v", tags, want)
		}
	}
	if len(runner.commands) != 1 || runner.commands[0] != "docker images --format '{{.Repository}}:{{.Tag}}' 2>&1" {
		t.Fatalf("commands = %q", runner.commands)
	}

	appRunner := &scriptedRunner{results: []scriptedResult{{output: "localhost:5000/app:1.0\nother:2.0\n"}}}
	appTags, err := ReadRepositoryTags(context.Background(), appRunner, RuntimePodman, "localhost:5000/app:1.0")
	if err != nil || len(appTags) != 1 || appTags[0] != "1.0" {
		t.Fatalf("app tags = %v, %v", appTags, err)
	}
	bad := &scriptedRunner{}
	if _, err := ReadRepositoryTags(context.Background(), bad, RuntimeDocker, "nginx; reboot"); err == nil || len(bad.commands) != 0 {
		t.Fatalf("invalid reference = %v, commands %q", err, bad.commands)
	}
	for _, runtime := range []Runtime{RuntimeCRIO, RuntimeContainerdCRI} {
		if _, err := ReadRepositoryTags(context.Background(), &scriptedRunner{}, runtime, "nginx:1"); !errors.Is(err, ErrEngineUnsupported) {
			t.Fatalf("%v = %v, want ErrEngineUnsupported", runtime, err)
		}
	}
}

func TestVerifyLoadedImageChecksIdentityAndPlatform(t *testing.T) {
	expected := ImageInfo{ID: testImageID, OS: "linux", Architecture: "amd64", Size: 10}
	runner := &scriptedRunner{results: []scriptedResult{{
		output: testImageID + "|linux|amd64||10\n",
	}}}
	loaded, err := VerifyLoadedImage(context.Background(), runner, RuntimeDocker, "nginx:1", expected)
	if err != nil || loaded.ID != testImageID {
		t.Fatalf("VerifyLoadedImage = %+v, %v", loaded, err)
	}

	bareHex := strings.TrimPrefix(testImageID, "sha256:")
	runner = &scriptedRunner{results: []scriptedResult{{output: bareHex + "|linux|amd64||10\n"}}}
	if _, err := VerifyLoadedImage(context.Background(), runner, RuntimeDocker, "nginx:1", expected); err != nil {
		t.Fatalf("VerifyLoadedImage with a bare ID = %v, want the sha256 prefix normalized", err)
	}

	runner = &scriptedRunner{results: []scriptedResult{{output: testOtherImageID + "|linux|amd64||10\n"}}}
	loaded, err = VerifyLoadedImage(context.Background(), runner, RuntimeDocker, "nginx:1", expected)
	if !errors.Is(err, ErrImageMismatch) || loaded.ID != testOtherImageID {
		t.Fatalf("different ID = %+v, %v; want ErrImageMismatch with the loaded info", loaded, err)
	}

	runner = &scriptedRunner{results: []scriptedResult{{output: testImageID + "|linux|arm|v6|10\n"}}}
	if _, err := VerifyLoadedImage(context.Background(), runner, RuntimeDocker, "nginx:1", expected); !errors.Is(err, ErrImageMismatch) {
		t.Fatalf("different platform = %v, want ErrImageMismatch", err)
	}

	runner = &scriptedRunner{results: []scriptedResult{{output: "Error: No such image: nginx:1\n", err: errors.New("exit status 1")}}}
	if _, err := VerifyLoadedImage(context.Background(), runner, RuntimeDocker, "nginx:1", expected); err == nil || errors.Is(err, ErrImageMismatch) {
		t.Fatalf("missing image = %v, want the inspect failure", err)
	}
}
