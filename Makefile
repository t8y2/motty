.PHONY: dev run head gtk check test test-dev race race-workbench race-heavy race-rest e2e-pane audit

RACE_PACKAGES = \
	./cmd/motty \
	./internal/ai/agent \
	./internal/ai/cli \
	./internal/ai/gate \
	./internal/ai/llm \
	./internal/ai/mcp \
	./internal/ai/store \
	./internal/backup \
	./internal/cmdhistory \
	./internal/configstore \
	./internal/desktop \
	./internal/desktop/rdp \
	./internal/desktop/vnc \
	./internal/diag \
	./internal/gist \
	./internal/knownhosts \
	./internal/localshell \
	./internal/portforward \
	./internal/rdpcore \
	./internal/remotestats \
	./internal/monitoring \
	./internal/rfb \
	./internal/s3 \
	./internal/scpclient \
	./internal/selfupdate \
	./internal/serial \
	./internal/sessionlog \
	./internal/sftpclient \
	./internal/sshconn \
	./internal/telnet \
	./internal/term \
	./internal/vault \
	./internal/webdav \
	./internal/workbench \
	./internal/x11fwd

# How to spread `make race` over parallel local sessions when full race evidence
# is needed: the workbench package is sliced by test name, and the heaviest
# remaining packages get a group of their own. CI no longer runs the race jobs.
RACE_WORKBENCH = ./internal/workbench
RACE_HEAVY = \
	./internal/ai/agent \
	./internal/ai/cli \
	./internal/ai/gate \
	./internal/ai/llm \
	./internal/ai/mcp \
	./internal/ai/store \
	./internal/cmdhistory \
	./internal/configstore \
	./internal/rdpcore \
	./internal/sshconn \
	./internal/term
RACE_REST = $(filter-out $(RACE_WORKBENCH) $(RACE_HEAVY),$(RACE_PACKAGES))

# The tests only the dev build defines. Running the whole package again under
# -tags dev to reach them repeated about 3200 release tests for 37 dev ones, so
# the names are read from the files the tag compiles: a dev test added there
# joins the run without a list to maintain.
DEV_TEST_FILES = $(shell grep -rlE '^//go:build.*[[:space:]]dev([[:space:]]|$$)' --include='*_test.go' cmd/motty internal/workbench)
DEV_TEST_NAMES = $(shell grep -h '^func Test' $(DEV_TEST_FILES) | sed -E 's/^func (Test[A-Za-z0-9_]+).*/\1/')
DEV_TEST_PATTERN = ^($(shell echo '$(DEV_TEST_NAMES)' | tr ' ' '|'))$$

dev:
	tools/dev.sh

run:
	tools/dev.sh --once

# The headless build used to iterate the interface includes the dev-tagged
# component gallery; the release build does not.
head:
	go build -tags vivahead,dev -o /tmp/motty-head ./cmd/motty

# Viva's only GTK shell is GTK 3, selected by the upstream tag vivagtk; there
# is no GTK 1 or 2 backend and the tag carries no version suffix. That shell is
# what gives Linux the GtkIMContext path, so GTK immodules such as fcitx 4 can
# compose; the default build stays on XCB + Vulkan. GTK 3 must be installed at
# run time.
gtk:
	@test "$$(go env GOOS)" = linux || { echo "make gtk: the GTK shell is Linux only"; exit 2; }
	go build -tags vivagtk -o /tmp/motty-gtk ./cmd/motty

# The plain build is the one that ships; the dev build adds the component gallery
# (see internal/workbench/debug.go), so both are vetted. The race detector and
# the dev-tagged tests stay separate (`make race`, `make test-dev`): repeating
# the whole suite under them took most of `make check` for little extra signal.
check:
	test -z "$$(gofmt -l .)"
	go vet ./...
	$(MAKE) audit
	go vet -tags dev ./internal/workbench
	$(MAKE) test
	cd third_party/golang.org/x/crypto && go test ./ssh -count=1
	bash -n tools/dev.sh tools/dev_launch.sh tools/macos_dev_signing.sh \
		tools/macos_dev_signing_integration_test.sh
	bash tools/dev_launch_test.sh
	bash tools/macos_dev_signing_test.sh
	bash tools/dev_script_test.sh

test:
	go test ./... -count=1 -timeout 15m

# The dev build's own tests, without repeating the release suite: everything
# else in these packages already ran above, and a second pass under -tags dev
# buys nothing but build-tag compilation that vet has done.
test-dev:
	@test -n '$(DEV_TEST_NAMES)' || { echo "test-dev: no //go:build dev test files found"; exit 2; }
	go test -tags dev -count=1 -run '$(DEV_TEST_PATTERN)' ./cmd/motty ./internal/workbench

# The detector is slow and multiplies the memory the tests hold, so one package
# runs at a time (-p 1). A package added to RACE_PACKAGES joins the "rest" group
# by itself; only a package that becomes slow enough to need a group of its own
# is listed above. `make race` runs everything, for whoever needs race evidence.
race:
	go test -race -p 1 $(RACE_PACKAGES) -count=1

# One shard of the workbench suite (SHARD of SHARDS, picked by test-name hash):
# the package is about half of the whole race run and its tests cannot overlap
# each other, so it gets the parallel jobs. The list is read into a variable
# before the loop: in a pipeline the status is the loop's, so a package that
# does not build ran no test and passed.
race-workbench:
	@test -n "$(SHARD)" -a -n "$(SHARDS)" || { echo "usage: make race-workbench SHARD=<i> SHARDS=<n>"; exit 2; }
	@patterns=$$(go run ./tools/testslice -race -n $(SHARDS) -i $(SHARD) -max-pattern 120000 $(RACE_WORKBENCH)) || exit $$?; \
	[ -n "$$patterns" ] || exit 0; \
	printf '%s\n' "$$patterns" | while IFS= read -r pattern; do \
		go test -race -p 1 -count=1 -timeout 20m $(RACE_WORKBENCH) -run "$$pattern" || exit 1; \
	done

race-heavy:
	go test -race -p 1 -count=1 -timeout 20m $(RACE_HEAVY)

race-rest:
	go test -race -p 1 -count=1 -timeout 20m $(RACE_REST)

# The pane tests that need real SSH: two loopback e2esshd servers, then the
# server-to-server transfer and link-drop cases.
e2e-pane:
	go -C tools/e2esshd build -o /tmp/motty-e2esshd .
	@/tmp/motty-e2esshd 2232 > /tmp/motty-e2esshd-2232.log 2>&1 & first=$$!; \
	/tmp/motty-e2esshd 2233 > /tmp/motty-e2esshd-2233.log 2>&1 & second=$$!; \
	trap 'kill $$first $$second 2>/dev/null || true' EXIT; \
	for port in 2232 2233; do \
		for attempt in $$(seq 1 100); do \
			grep -q "^listening on 127.0.0.1:$$port$$" /tmp/motty-e2esshd-$$port.log && break; \
			sleep 0.1; \
		done; \
	done; \
	MOTTY_TEST_SFTP_PANE_SSH_PORTS=2232,2233 go test ./internal/workbench -count=1 -timeout 10m -v \
		-run '^TestSFTPRemotePane(DragOver|LinkDropKeepsFolderOver)LoopbackSSH$$'

# Points at what keeps the app busy when idle or stalls its window thread (see
# ../viva/tools/appaudit); a line that needs one says why with //appaudit:allow.
audit:
	go run github.com/vivaui/viva/tools/appaudit ./cmd/... ./internal/...
