#!/usr/bin/env bash
# Clear the caches a development run can keep serving from, test the file
# panel, then build and launch one development copy.
#
# Usage:
#   tools/dev_check.sh                 test, then launch motty-dev once
#   tools/dev_check.sh --watch         test, then launch it in watch mode
#   tools/dev_check.sh -- -run Star    add arguments to the scoped test run
#
# The default test run covers the file panel (MOTTY_DEVCHECK_RUN overrides the
# -run pattern), not the whole workbench suite, so a launch is not held back by
# tests unrelated to the change. MOTTY_DEVCHECK_COLD=1 also clears Go's build
# cache; the default keeps it so a run stays quick. MOTTY_DEV_BIN and
# MOTTY_DEV_LOG name the artifacts removed before the build, as tools/dev.sh
# uses them.
set -u
cd "$(dirname "$0")/.."

watch=0
while [ "$#" -gt 0 ]; do
	case "$1" in
	--watch)
		watch=1
		shift
		;;
	--)
		shift
		break
		;;
	*)
		break
		;;
	esac
done

bin=${MOTTY_DEV_BIN:-/tmp/motty-dev}
launch_log=${MOTTY_DEV_LOG:-/tmp/motty-dev.log}

printf '==> clearing test results and any stale development build\n'
go clean -testcache
rm -f "$bin" "$launch_log"
if [ "${MOTTY_DEVCHECK_COLD:-0}" = 1 ]; then
	printf '==> clearing the Go build cache\n'
	go clean -cache
fi

printf '==> testing the file panel\n'
pattern=${MOTTY_DEVCHECK_RUN:-'TestSFTP|TestBookmarks|TestLocalPlaces|TestDirectory'}
if ! go test ./internal/workbench/ -count=1 -run "$pattern" "$@"; then
	printf '==> tests failed; the development build was not launched\n' >&2
	exit 1
fi

printf '==> launching motty-dev\n'
if [ "$watch" -eq 1 ]; then
	exec tools/dev.sh
fi
exec tools/dev.sh --once