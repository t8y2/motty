package workbench

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vivaui/viva/components"
	"motty/internal/i18n"
	"motty/internal/remotetools"
	"motty/internal/sshconn"
	"motty/internal/systemid"
	"motty/internal/vault"
)

func TestImageTransferTargetEligibility(t *testing.T) {
	state := &State{
		messages: i18n.For(i18n.English),
		imageTransfer: &imageTransferState{
			images: []*imageTransferSource{{
				key: "nginx:1.27", infoReady: true,
				info: remotetools.ImageInfo{ID: "sha256:aaa", OS: "linux", Architecture: "amd64", Size: 100},
			}},
			targets: []*imageTransferTarget{
				{status: imageTransferTargetReady, platform: remotetools.EnginePlatform{OS: "linux", Architecture: "amd64"}},
				{status: imageTransferTargetReady, platform: remotetools.EnginePlatform{OS: "linux", Architecture: "arm64"}},
				{status: imageTransferTargetProbing, platform: remotetools.EnginePlatform{OS: "linux", Architecture: "amd64"}},
			},
		},
	}
	it := state.imageTransfer
	if !state.imageTransferTargetEligible(it.targets[0]) {
		t.Fatal("matching ready target must be eligible")
	}
	if state.imageTransferTargetEligible(it.targets[1]) {
		t.Fatal("architecture mismatch must be rejected")
	}
	if state.imageTransferTargetEligible(it.targets[2]) {
		t.Fatal("a target that is still probing must not be eligible")
	}
	it.images[0].infoReady = false
	if state.imageTransferTargetEligible(it.targets[0]) {
		t.Fatal("nothing is eligible before the source image is inspected")
	}
}

func TestImageTransferAcceptsLinuxDistributions(t *testing.T) {
	for _, system := range []systemid.System{systemid.Linux, systemid.Ubuntu, systemid.Debian, systemid.CentOS, systemid.Fedora, systemid.Alpine} {
		if !imageTransferSourceSystemSupported(system) {
			t.Errorf("system %v must be supported as a Linux host", system)
		}
	}
	for _, system := range []systemid.System{systemid.Windows, systemid.Darwin, systemid.FreeBSD, systemid.Unknown} {
		if imageTransferSourceSystemSupported(system) {
			t.Errorf("system %v must not be treated as Linux", system)
		}
	}
}

func TestImageTransferRuntimeSupport(t *testing.T) {
	for _, runtime := range []remotetools.Runtime{
		remotetools.RuntimeDocker, remotetools.RuntimePodman,
		remotetools.RuntimeContainerd, remotetools.RuntimeContainerdK8s,
	} {
		if !imageTransferRuntimeSupported(runtime) {
			t.Fatalf("runtime %v must be supported", runtime)
		}
	}
	for _, runtime := range []remotetools.Runtime{remotetools.RuntimeCRIO, remotetools.RuntimeContainerdCRI} {
		if imageTransferRuntimeSupported(runtime) {
			t.Fatalf("CRI runtime %v must be refused", runtime)
		}
	}
}

func TestImageTransferErrorText(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	cases := map[error]string{
		errImageTransferMismatch:       state.messages.Tools.RemoteImageTransferMismatch,
		errImageTransferStalled:        state.messages.Tools.RemoteImageTransferStalled,
		errImageTransferInteractive:    state.messages.Tools.RemoteImageTransferInteractive,
		errImageTransferRuntime:        state.messages.Tools.RemoteImageTransferNeedDocker,
		errImageTransferChanged:        state.messages.Tools.RemoteImageTransferChanged,
		errImageTransferReplaceNeeded:  state.messages.Tools.RemoteImageTransferReplacementUnconfirmed,
		errImageTransferReplaceChanged: state.messages.Tools.RemoteImageTransferReplacementChanged,
	}
	for err, want := range cases {
		if got := state.imageTransferErrorText(err); got != want {
			t.Errorf("%v: got %q, want %q", err, got, want)
		}
	}
	if got := state.imageTransferErrorText(&imageTransferSideError{side: "target", stderr: "no space left on device"}); got != "Target failed: no space left on device" {
		t.Errorf("target side error = %q", got)
	}
	if got := state.imageTransferErrorText(errors.New("x")); got == "" {
		t.Error("unknown error needs a message")
	}
}

func TestImageTransferSameID(t *testing.T) {
	if !imageTransferSameID("sha256:ABC", "abc") {
		t.Fatal("ids should compare case-insensitively without the sha256 prefix")
	}
	if imageTransferSameID("sha256:abc", "sha256:abd") {
		t.Fatal("different ids must not match")
	}
	if imageTransferSameID("", "") || imageTransferSameID("sha256:", "") || imageTransferSameID("", "sha256:abc") {
		t.Fatal("empty image IDs must never match")
	}
}

func TestImageTransferTargetSearch(t *testing.T) {
	it := &imageTransferState{targets: []*imageTransferTarget{
		{host: Host{Label: "Prod DB", Address: "10.0.0.1", Group: "production"}},
		{host: Host{Label: "Test Box", Address: "192.168.1.5", Group: "测试"}},
	}}
	cases := []struct {
		query string
		want  []int
	}{
		{"", []int{0, 1}},
		{"prod", []int{0}},
		{"10.0.0", []int{0}},
		{"192.168", []int{1}},
		{"测试", []int{1}},
		{"missing", nil},
	}
	for _, test := range cases {
		got := imageTransferTargetIndexes(it, test.query)
		if len(got) != len(test.want) {
			t.Errorf("query %q = %v, want %v", test.query, got, test.want)
			continue
		}
		for i := range got {
			if got[i] != test.want[i] {
				t.Errorf("query %q = %v, want %v", test.query, got, test.want)
				break
			}
		}
	}
}

func TestImageTransferTargetImageChecks(t *testing.T) {
	const sourceID = "sha256:aaa"
	state := &State{
		messages: i18n.For(i18n.English),
		pal:      &lightPalette,
		imageTransfer: &imageTransferState{
			images: []*imageTransferSource{{
				key: "nginx:1.27", infoReady: true,
				info: remotetools.ImageInfo{ID: sourceID, OS: "linux", Architecture: "amd64"},
			}},
			targets: []*imageTransferTarget{{status: imageTransferTargetReady, platform: remotetools.EnginePlatform{OS: "linux", Architecture: "amd64"}}},
		},
	}
	m := state.messages.Tools
	target := state.imageTransfer.targets[0]
	checks := state.imageTransferTargetImageChecks(target)
	if len(checks) != 1 || !checks[0].compatible || checks[0].present || checks[0].replace ||
		checks[0].note != fmt.Sprintf(m.RemoteImageTransferTargetImageNewFmt, "nginx:1.27") {
		t.Fatalf("new image check = %+v", checks)
	}
	target.existing = map[string]remotetools.ImageInfo{"nginx:1.27": {ID: sourceID}}
	checks = state.imageTransferTargetImageChecks(target)
	if len(checks) != 1 || !checks[0].present || checks[0].replace ||
		checks[0].note != fmt.Sprintf(m.RemoteImageTransferTargetImagePresentFmt, "nginx:1.27") {
		t.Fatalf("same ID check = %+v", checks)
	}
	target.existing = map[string]remotetools.ImageInfo{"nginx:1.27": {ID: "sha256:bbb"}}
	checks = state.imageTransferTargetImageChecks(target)
	if len(checks) != 1 || checks[0].present || !checks[0].replace || checks[0].existingID != "sha256:bbb" || checks[0].confirmed ||
		checks[0].note != fmt.Sprintf(m.RemoteImageTransferTargetImageReplaceFmt, "nginx:1.27") {
		t.Fatalf("different ID check = %+v", checks)
	}
	target.existing = nil
	target.repoTag, target.repoID = map[string]string{"nginx:1.27": "1.26-alpine"}, map[string]string{"nginx:1.27": "sha256:ccc"}
	wantLower := "nginx:1.27 · " + fmt.Sprintf(m.RemoteImageTransferVersionLowerFmt, "1.26-alpine", "1.27")
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 1 || checks[0].note != wantLower {
		t.Fatalf("older target check = %+v, want %q", checks, wantLower)
	}
	target.repoTag, target.repoID = map[string]string{"nginx:1.27": "1.28"}, map[string]string{"nginx:1.27": "sha256:ddd"}
	wantHigher := "nginx:1.27 · " + fmt.Sprintf(m.RemoteImageTransferVersionHigherFmt, "1.28", "1.27")
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 1 || checks[0].note != wantHigher {
		t.Fatalf("newer target check = %+v, want %q", checks, wantHigher)
	}
	target.repoTag, target.repoID = map[string]string{"nginx:1.27": "v1.27.0"}, map[string]string{"nginx:1.27": "sha256:bbb"}
	wantSameNumber := "nginx:1.27 · " + fmt.Sprintf(m.RemoteImageTransferVersionSameNumberFmt, "v1.27.0", "1.27")
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 1 || checks[0].note != wantSameNumber {
		t.Fatalf("same number different ID check = %+v, want %q", checks, wantSameNumber)
	}
	target.repoTag, target.repoID = map[string]string{"nginx:1.27": "v1.27.0"}, map[string]string{"nginx:1.27": sourceID}
	wantSameIDTag := "nginx:1.27 · " + fmt.Sprintf(m.RemoteImageTransferVersionSameIDTagFmt, "v1.27.0", "1.27")
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 1 || checks[0].note != wantSameIDTag {
		t.Fatalf("same ID different tag check = %+v, want %q", checks, wantSameIDTag)
	}
	target.repoTag, target.repoID = map[string]string{"nginx:1.27": "v1.27.0"}, map[string]string{"nginx:1.27": ""}
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 1 ||
		checks[0].note != fmt.Sprintf(m.RemoteImageTransferTargetImageNewFmt, "nginx:1.27") {
		t.Fatalf("same number without target ID must stay a new image, got %+v", checks)
	}
	target.repoTag, target.repoID = nil, nil
	target.platform = remotetools.EnginePlatform{OS: "linux", Architecture: "arm64"}
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 1 || checks[0].compatible ||
		checks[0].note != fmt.Sprintf(m.RemoteImageTransferTargetImageIncompatibleFmt, "nginx:1.27", "linux/amd64", "linux/arm64") {
		t.Fatalf("incompatible image check = %+v", checks)
	}
}

func TestImageTransferAddHostChoicesSkipExistingTargetsAndSource(t *testing.T) {
	source := Host{ID: 1, CatalogID: "source", Protocol: protocolSSH, Address: "10.0.0.1", System: systemid.Linux}
	connected := Host{ID: 2, CatalogID: "connected", Protocol: protocolSSH, Address: "10.0.0.2", System: systemid.Linux}
	other := Host{ID: 3, CatalogID: "other", Protocol: protocolSSH, Address: "10.0.0.3", System: systemid.Ubuntu}
	windows := Host{ID: 4, CatalogID: "windows", Protocol: protocolSSH, Address: "10.0.0.4", System: systemid.Windows}
	state := &State{
		messages: i18n.For(i18n.English),
		imageTransfer: &imageTransferState{
			sourceHost: source,
			targets:    []*imageTransferTarget{{host: connected}},
		},
	}
	state.hosts = []Host{source, connected, other, windows}
	got := state.imageTransferAddHostChoices(state.imageTransfer)
	if len(got) != 1 || got[0] != "other" {
		t.Fatalf("add choices = %v, want [other]", got)
	}
}

func TestImageTransferSavedPasswordAnswersBackgroundDial(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	stored, err := vault.Open(filepath.Join(t.TempDir(), "vault.json"), &memKeys{})
	if err != nil {
		t.Fatal(err)
	}
	state.secrets.vault = stored
	host := Host{ID: 1, CatalogID: "h1", Label: "h1", Protocol: protocolSSH, Address: "10.0.0.2", User: "tester", System: systemid.Linux}
	endpoint := sshconn.Endpoint{Host: host.Address, Port: 22, User: host.User}
	name := state.hostCatalog.passwordSecret(host, endpoint, sshconn.EndpointTarget)
	if name == "" {
		t.Fatal("saved password name must resolve for a saved host")
	}
	if err := stored.Apply([]vault.Change{{Name: name, Value: "saved-secret"}}); err != nil {
		t.Fatal(err)
	}
	status := sshconn.Status{
		Phase: sshconn.PhasePasswordPrompt, Attempt: 1, Round: 1, Endpoint: endpoint,
		EndpointRole: sshconn.EndpointTarget, Questions: []sshconn.Question{{Secret: true}},
	}
	if credential, ok := state.imageTransferSavedPassword(host, status); !ok || credential.value != "saved-secret" || !credential.reusable {
		t.Fatalf("saved password = %+v, %v; want reusable saved-secret", credential, ok)
	}
	retry := status
	retry.Attempt = 2
	if credential, ok := state.imageTransferSavedPassword(host, retry); ok || credential.value != "" {
		t.Fatalf("a refused password must not be retried automatically, got %+v", credential)
	}
	multi := status
	multi.Questions = []sshconn.Question{{Text: "Password:", Secret: true}, {Text: "OTP:", Secret: true}}
	if credential, ok := state.imageTransferSavedPassword(host, multi); ok || credential.value != "" {
		t.Fatalf("multi-factor prompt must be left to the user, got %+v", credential)
	}
	// A password combined with a saved TOTP answers the prompt, but it is a
	// one-time response and must not enter the reusable credential cache.
	host.AppendTOTP = true
	fixed := time.Unix(60, 0)
	state.options.WallNow = func() time.Time { return fixed }
	totpName := state.hostCatalog.passwordTOTPSecret(host, endpoint, sshconn.EndpointTarget)
	if totpName == "" {
		t.Fatal("a host with append-TOTP must name its TOTP secret")
	}
	if err := stored.Apply([]vault.Change{{Name: totpName, Value: "otpauth://totp/Test?secret=" + testOTPSeed}}); err != nil {
		t.Fatal(err)
	}
	secret, ok := state.savedPasswordTOTP(totpName)
	if !ok {
		t.Fatal("saved TOTP secret was not found")
	}
	if credential, ok := state.imageTransferSavedPassword(host, status); !ok ||
		credential.value != "saved-secret"+secret.Code(fixed) || credential.reusable {
		t.Fatalf("password plus TOTP = %+v, %v; want one-time answer", credential, ok)
	}
}

func TestImageTransferShutdownCancelsProbesAndJobs(t *testing.T) {
	probeCtx, probeCancel := context.WithCancel(context.Background())
	jobCtx, jobCancel := context.WithCancel(context.Background())
	it := &imageTransferState{
		open: true, probeCancel: probeCancel,
		job: &imageTransferJob{cancel: jobCancel, started: time.Now()},
	}
	state := &State{imageTransfer: it}
	state.shutdownImageTransfer()
	select {
	case <-probeCtx.Done():
	default:
		t.Fatal("closing the surface must cancel target probes")
	}
	select {
	case <-jobCtx.Done():
	default:
		t.Fatal("closing the surface must cancel a running transfer")
	}
	if it.open {
		t.Fatal("the transfer dialog must close with its surface")
	}
}

func TestImageTransferPlansMultipleImagesAndTargets(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	connected := &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
	target1 := &imageTransferTarget{
		host: Host{Label: "prod"}, status: imageTransferTargetReady, conn: connected,
		platform: remotetools.EnginePlatform{OS: "linux", Architecture: "amd64"},
	}
	target2 := &imageTransferTarget{
		host: Host{Label: "test"}, status: imageTransferTargetReady, conn: connected,
		platform: remotetools.EnginePlatform{OS: "linux", Architecture: "amd64"},
	}
	armTarget := &imageTransferTarget{
		host: Host{Label: "arm"}, status: imageTransferTargetReady, conn: connected,
		platform: remotetools.EnginePlatform{OS: "linux", Architecture: "arm64"},
	}
	it := &imageTransferState{
		open: true,
		images: []*imageTransferSource{
			{key: "nginx:1.27", infoReady: true, info: remotetools.ImageInfo{ID: "a", OS: "linux", Architecture: "amd64"}},
			{key: "redis:7", infoReady: true, info: remotetools.ImageInfo{ID: "b", OS: "linux", Architecture: "amd64"}},
			{key: "arm-only:1", infoReady: true, info: remotetools.ImageInfo{ID: "c", OS: "linux", Architecture: "arm64"}},
		},
		targets: []*imageTransferTarget{target1, target2, armTarget},
		selected: map[*imageTransferTarget]bool{
			target1: true, target2: true, armTarget: true,
		},
	}
	state.imageTransfer = it
	tasks := state.imageTransferPlannedTasks(it)
	if len(tasks) != 5 {
		t.Fatalf("planned tasks = %d, want 5 (2 amd64 images x 2 amd64 targets + 1 arm64 image x 1 arm64 target)", len(tasks))
	}
	for _, task := range tasks {
		if !remotetools.PlatformMatches(task.expected, task.target.platform) {
			t.Fatalf("task %s -> %s has incompatible platform", task.imageRef, task.target.host.Label)
		}
	}
	delete(it.selected, target2)
	if got := len(state.imageTransferPlannedTasks(it)); got != 3 {
		t.Fatalf("planned tasks after unselecting one target = %d, want 3", got)
	}
}

func TestImageTransferReplacementNeedsConfirmationPerImage(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English), pal: &lightPalette}
	conn := &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
	target := &imageTransferTarget{
		host: Host{Label: "prod"}, status: imageTransferTargetReady, conn: conn,
		platform: remotetools.EnginePlatform{OS: "linux", Architecture: "amd64"},
		existing: map[string]remotetools.ImageInfo{
			"nginx:1.27": {ID: "sha256:aaa"},
			"redis:7":    {ID: "sha256:old"},
		},
	}
	it := &imageTransferState{
		open: true,
		images: []*imageTransferSource{
			{key: "nginx:1.27", infoReady: true, info: remotetools.ImageInfo{ID: "sha256:aaa", OS: "linux", Architecture: "amd64"}},
			{key: "redis:7", infoReady: true, info: remotetools.ImageInfo{ID: "sha256:new", OS: "linux", Architecture: "amd64"}},
		},
		targets:  []*imageTransferTarget{target},
		selected: map[*imageTransferTarget]bool{target: true},
	}
	state.imageTransfer = it
	checks := state.imageTransferTargetImageChecks(target)
	if len(checks) != 2 || !checks[0].present || checks[1].present || !checks[1].replace || checks[1].confirmed {
		t.Fatalf("target image checks = %+v, want present first image and unconfirmed replacement for the second", checks)
	}
	pending := state.imageTransferUnconfirmedReplacements(it)
	if len(pending) != 1 || pending[0] != "redis:7" {
		t.Fatalf("unconfirmed replacements = %v, want [redis:7]", pending)
	}
	for _, task := range state.imageTransferPlannedTasks(it) {
		if task.imageRef == "redis:7" && task.confirmedReplaceID != "" {
			t.Fatalf("unconfirmed replacement task carried %q", task.confirmedReplaceID)
		}
	}
	state.toggleImageTransferReplacement(target, it, "redis:7", "sha256:old")
	if pending := state.imageTransferUnconfirmedReplacements(it); len(pending) != 0 {
		t.Fatalf("pending after confirming = %v, want none", pending)
	}
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 2 || !checks[1].confirmed {
		t.Fatalf("checks after confirming = %+v", checks)
	}
	for _, task := range state.imageTransferPlannedTasks(it) {
		if task.imageRef == "redis:7" && task.confirmedReplaceID != "sha256:old" {
			t.Fatalf("confirmed task replacement ID = %q, want sha256:old", task.confirmedReplaceID)
		}
	}
	// A confirmation for an image the card is no longer showing is ignored.
	state.toggleImageTransferReplacement(target, it, "redis:7", "sha256:stale")
	if checks = state.imageTransferTargetImageChecks(target); len(checks) != 2 || !checks[1].confirmed {
		t.Fatalf("stale toggle changed confirmation: %+v", checks)
	}
	state.toggleImageTransferReplacement(target, it, "redis:7", "sha256:old")
	if pending := state.imageTransferUnconfirmedReplacements(it); len(pending) != 1 || pending[0] != "redis:7" {
		t.Fatalf("pending after withdrawing confirmation = %v, want [redis:7]", pending)
	}
}

type imageTransferScriptConn struct {
	*fakeConn
	pipe func(context.Context, string, io.Reader, io.Writer) (sshconn.ExecResult, error)
}

func (conn *imageTransferScriptConn) PipeCommandResult(ctx context.Context, command string, stdin io.Reader, stdout io.Writer) (sshconn.ExecResult, error) {
	return conn.pipe(ctx, command, stdin, stdout)
}

func TestImageTransferRechecksTargetIDBeforeLoading(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	for _, tc := range []struct {
		name               string
		confirmedReplaceID string
		wantLoad           bool
		want               error
		targetCheckFails   bool
	}{
		{name: "unconfirmed conflict", confirmedReplaceID: "", wantLoad: false, want: errImageTransferReplaceChanged},
		{name: "confirmation for another image", confirmedReplaceID: "sha256:dddddddddddd", wantLoad: false, want: errImageTransferReplaceChanged},
		{name: "confirmed conflict", confirmedReplaceID: "sha256:cccccccccccc", wantLoad: true},
		{name: "target check failure", confirmedReplaceID: "", wantLoad: false, want: nil, targetCheckFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const (
				sourceID = "sha256:aaaaaaaaaaaa"
				targetID = "sha256:cccccccccccc"
			)
			sourceFake := &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
			sourceFake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
				switch {
				case strings.Contains(command, "motty-container-runtime"):
					return []byte("docker\n"), nil
				case strings.Contains(command, "image inspect"):
					return []byte(sourceID + "|linux|amd64||100\n"), nil
				}
				return nil, fmt.Errorf("unexpected source command %q", command)
			}
			targetFake := &fakeConn{status: sshconn.Status{Phase: sshconn.PhaseConnected}}
			targetFake.runCommand = func(_ context.Context, command string, _ int) ([]byte, error) {
				switch {
				case strings.Contains(command, "motty-container-runtime"):
					return []byte("docker\n"), nil
				case strings.Contains(command, "image inspect"):
					if tc.targetCheckFails {
						return []byte("Error response from daemon: daemon unavailable\n"), errors.New("exit status 1")
					}
					return []byte(targetID + "|linux|amd64||100\n"), nil
				case strings.Contains(command, "docker info"):
					return []byte("linux/amd64\n"), nil
				}
				return nil, fmt.Errorf("unexpected target command %q", command)
			}
			var loads atomic.Int32
			source := &imageTransferScriptConn{fakeConn: sourceFake, pipe: func(context.Context, string, io.Reader, io.Writer) (sshconn.ExecResult, error) {
				return sshconn.ExecResult{ExitCode: 1}, errors.New("source must not stream")
			}}
			target := &imageTransferScriptConn{fakeConn: targetFake, pipe: func(context.Context, string, io.Reader, io.Writer) (sshconn.ExecResult, error) {
				loads.Add(1)
				return sshconn.ExecResult{ExitCode: 1, Stderr: []byte("load stopped\n")}, nil
			}}
			job := &imageTransferJob{stage: imageTransferStagePreparing, started: time.Now()}
			params := imageTransferJobParams{
				sourceConn: source, sourceSystem: "linux", targetConn: target,
				targetHost: Host{System: systemid.Linux}, imageRef: "nginx:1.27",
				expected:           remotetools.ImageInfo{ID: sourceID, OS: "linux", Architecture: "amd64", Size: 100},
				confirmedReplaceID: tc.confirmedReplaceID,
			}
			state.runImageTransferJob(context.Background(), job, params)
			snapshot := job.snapshot()
			if loads.Load() > 0 != tc.wantLoad {
				t.Fatalf("target load called = %v, want %v (snapshot %+v)", loads.Load() > 0, tc.wantLoad, snapshot)
			}
			if tc.want != nil && (!snapshot.failed || !errors.Is(snapshot.err, tc.want)) {
				t.Fatalf("job error = %v, want %v", snapshot.err, tc.want)
			}
			if tc.targetCheckFails && (!snapshot.failed || snapshot.err == nil || errors.Is(snapshot.err, errImageTransferReplaceChanged)) {
				t.Fatalf("inspect failure = %+v, want the target engine error", snapshot)
			}
		})
	}
}

func TestImageTransferRetryAfterChangedReplacementReprobes(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	it := &imageTransferState{open: true}
	it.batch = &imageTransferBatch{
		done: true,
		results: []imageTransferTaskResult{{
			stage: imageTransferStageFailed, failed: true, err: errImageTransferReplaceChanged,
		}},
	}
	state.imageTransfer = it
	state.retryImageTransfer()
	if it.batch != nil || it.job != nil {
		t.Fatalf("retry after a changed replacement must return to target selection, got batch %+v job %+v", it.batch, it.job)
	}
	if it.probeCtx == nil || it.probeCancel == nil || it.probeGen == 0 {
		t.Fatalf("retry after a changed replacement must start fresh probes, gen %d", it.probeGen)
	}
	it.probeCancel()
}

func TestImageTransferHistoryAppendAndClean(t *testing.T) {
	now := time.Now()
	history := make([]savedImageTransferRecord, 0, maxImageTransferHistory)
	for index := 0; index < maxImageTransferHistory+5; index++ {
		history = appendImageTransferRecord(history, savedImageTransferRecord{
			Time: now.Add(time.Duration(index) * time.Second), Image: fmt.Sprintf("img:%d", index), Status: "done",
		})
	}
	if len(history) != maxImageTransferHistory {
		t.Fatalf("history length = %d, want %d", len(history), maxImageTransferHistory)
	}
	if history[0].Image != fmt.Sprintf("img:%d", maxImageTransferHistory+4) {
		t.Fatalf("newest record = %q, want newest at front", history[0].Image)
	}
	cleaned := cleanImageTransferHistory([]savedImageTransferRecord{
		{Image: "", Status: "done"},
		{Image: "nginx:1", Status: "unknown"},
		{Image: " nginx:1 ", Status: "done", Bytes: -1, DurationMS: -1, Error: strings.Repeat("x", 600)},
		{Image: "redis:7", Status: "failed", Error: "boom"},
	})
	if len(cleaned) != 2 {
		t.Fatalf("cleaned history = %+v, want 2 valid records", cleaned)
	}
	if cleaned[0].Image != "nginx:1" || cleaned[0].Bytes != 0 || cleaned[0].DurationMS != 0 || len(cleaned[0].Error) > 512 {
		t.Fatalf("first cleaned record = %+v", cleaned[0])
	}
	if cleaned[1].Image != "redis:7" || cleaned[1].Status != "failed" {
		t.Fatalf("second cleaned record = %+v", cleaned[1])
	}
	if stage := imageTransferRecordStage("present"); stage != imageTransferStagePresent {
		t.Fatalf("record stage = %v, want present", stage)
	}
}

func TestImageTransferHistorySurvivesRestart(t *testing.T) {
	options := freshOptions(t)
	first := newTestState(t, options)
	at := time.Now().Truncate(time.Second)
	first.imageTransferHistory = appendImageTransferRecord(nil, savedImageTransferRecord{
		Time: at, Source: "source", Target: "prod", Image: "nginx:1.27", Status: "done", Bytes: 1024, DurationMS: 2500,
	})
	if !first.saveResult() {
		t.Fatal("saving the history failed")
	}
	second := newTestState(t, options)
	if len(second.imageTransferHistory) != 1 {
		t.Fatalf("restored history = %+v, want one record", second.imageTransferHistory)
	}
	record := second.imageTransferHistory[0]
	if record.Image != "nginx:1.27" || record.Target != "prod" || record.Source != "source" ||
		record.Status != "done" || record.Bytes != 1024 || record.DurationMS != 2500 || !record.Time.Equal(at) {
		t.Fatalf("restored record = %+v", record)
	}
}

func TestImageTransferBatchCancelMarksRemainingTasks(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	target := &imageTransferTarget{host: Host{Label: "prod"}, status: imageTransferTargetReady}
	tasks := []imageTransferTask{
		{imageRef: "nginx:1", target: target},
		{imageRef: "redis:7", target: target},
	}
	batch := &imageTransferBatch{tasks: tasks, current: 0, canceled: true}
	it := &imageTransferState{open: true, batch: batch, job: &imageTransferJob{}}
	state.imageTransfer = it
	job := it.job
	job.mu.Lock()
	job.stage, job.canceled, job.finished, job.elapsed = imageTransferStageCanceled, true, true, time.Second
	job.mu.Unlock()
	state.completeImageTransferTask(it, batch, job)
	if !batch.done || len(batch.results) != len(tasks) {
		t.Fatalf("canceled batch done=%v results=%d, want done with all tasks accounted", batch.done, len(batch.results))
	}
	if batch.results[0].stage != imageTransferStageCanceled || batch.results[1].stage != imageTransferStageCanceled {
		t.Fatalf("results = %+v, want both canceled", batch.results)
	}
	if len(state.imageTransferHistory) != 1 || state.imageTransferHistory[0].Status != "canceled" {
		t.Fatalf("history = %+v, want only the started task recorded as canceled", state.imageTransferHistory)
	}
}

func TestImageTransferActionImagesStayRowScoped(t *testing.T) {
	state, _ := openGroupToolsTab(t, remoteImages)
	view := &state.remote
	if len(view.resources) != 2 {
		t.Fatalf("image resources = %+v", view.resources)
	}
	state.remote.selected = view.resources[0].Key
	state.remote.checkedKeys = map[string]bool{
		view.resources[0].Key: true,
		view.resources[1].Key: true,
	}
	if got := state.imageTransferActionImages(true); len(got) != 2 {
		t.Fatalf("footer action images = %+v, want both checked images", got)
	}
	if got := state.imageTransferActionImages(false); len(got) != 1 || got[0].Key != view.resources[0].Key {
		t.Fatalf("row action images = %+v, want only the selected row", got)
	}
	hasTransfer := func(actions [10]components.ButtonAction, count int) bool {
		for index := 1; index < count; index++ {
			if actions[index].ID == hitRemoteImageTransfer {
				return true
			}
		}
		return false
	}
	actions, count := state.remoteToolActions()
	if !hasTransfer(actions, count) {
		t.Fatalf("batch footer actions = %+v, want the transfer action", actions[:count])
	}
	rowActions, rowCount := state.remoteRowToolActions()
	if !hasTransfer(rowActions, rowCount) {
		t.Fatalf("row actions = %+v, want the transfer action", rowActions[:rowCount])
	}
}

func TestImageTransferLabelsFollowHostPrivacy(t *testing.T) {
	state := &State{messages: i18n.For(i18n.English)}
	host := Host{Label: "prod-alpha", Address: "10.0.0.9"}
	state.hostPrivacy = hostPrivacyState{enabled: true, maskName: true}
	if got := state.imageTransferHostTitle(host); got != state.messages.Tools.HostPrivacyHiddenHost {
		t.Fatalf("hidden target title = %q", got)
	}
	if got := state.imageTransferMaskedHostText("prod-alpha"); got != hostsPanelHiddenValue {
		t.Fatalf("masked history target = %q", got)
	}
	state.hostPrivacy = hostPrivacyState{enabled: true, maskAddress: true}
	if got := state.imageTransferHostTitle(Host{Address: "10.0.0.9"}); got != hostsPanelHiddenValue {
		t.Fatalf("hidden target address = %q", got)
	}
	if got := state.imageTransferHostTitle(host); got != "prod-alpha" {
		t.Fatalf("visible target label = %q", got)
	}
	if got := state.imageTransferProgressTarget(imageTransferProgress{target: "prod-alpha", targetHost: host}); got != "prod-alpha" {
		t.Fatalf("progress target with visible label = %q", got)
	}
	if got := state.imageTransferProgressTarget(imageTransferProgress{target: "10.0.0.9"}); got != hostsPanelHiddenValue {
		t.Fatalf("progress target address = %q", got)
	}
	state.hostPrivacy.enabled = false
	if got := state.imageTransferMaskedHostText("prod-alpha"); got != "prod-alpha" {
		t.Fatalf("visible history target = %q", got)
	}
	owner := &State{messages: state.messages}
	owner.hostPrivacy = hostPrivacyState{enabled: true, maskName: true}
	detached := &State{messages: owner.messages, remoteWindow: &remoteToolsWindow{owner: owner}}
	if got := detached.imageTransferHostTitle(host); got != owner.messages.Tools.HostPrivacyHiddenHost {
		t.Fatalf("detached hidden target title = %q", got)
	}
	if got := detached.imageTransferMaskedHostText("prod-alpha"); got != hostsPanelHiddenValue {
		t.Fatalf("detached masked history target = %q", got)
	}
	owner.hostPrivacy = hostPrivacyState{enabled: true, maskAddress: true}
	if got := detached.imageTransferHostTitle(Host{Address: "10.0.0.9"}); got != hostsPanelHiddenValue {
		t.Fatalf("detached hidden target address = %q", got)
	}
}

func TestImageTransferUsesOwnerForDetachedWindow(t *testing.T) {
	owner := &State{}
	window := &remoteToolsWindow{owner: owner}
	ui := &State{remoteWindow: window}
	if got := imageTransferWorkbench(ui); got != owner {
		t.Fatal("a detached tools window must read hosts and options from its owner")
	}
	if got := imageTransferWorkbench(owner); got != owner {
		t.Fatal("the main tools surface reads its own workbench")
	}
}
