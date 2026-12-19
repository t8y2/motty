#!/usr/bin/env bash
# Go adds -lobjc once per package containing Objective-C. Keep its first
# occurrence and pass the compiler command and all other arguments through.
set -eu
args=()
seen_objc=0
for arg in "$@"; do
	if [[ $arg == -lobjc ]]; then
		if (( seen_objc )); then
			continue
		fi
		seen_objc=1
	fi
	args+=("$arg")
done
exec "${args[@]}"
