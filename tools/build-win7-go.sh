#!/usr/bin/env bash
# Build the host Go toolchain used to cross-compile the Windows 7 portable ZIP.
# Only the Win7 release build calls this. Stdout is the toolchain's go path.
set -euo pipefail

go_version=1.26.12
patch_ref=29851253ae4d399e627e8dbf25db392b3c2706af
sdk=$1
module=$2

required=$(awk '/^go / {print $2; exit}' "$module")
if [ "$required" != "$go_version" ]; then
	echo "Win7 SDK: Go $required needs a matching XTLS patch and source checksum (currently $go_version)" >&2
	exit 1
fi

export GOTOOLCHAIN=local
export GOROOT_BOOTSTRAP="$(go env GOROOT)"
unset GOROOT GOOS GOARCH GOAMD64
mkdir -p "$sdk"
cd "$sdk"

curl --fail --silent --show-error --location --retry 3 \
	"https://go.dev/dl/go$go_version.src.tar.gz" -o go.tar.gz
curl --fail --silent --show-error --location --retry 3 \
	"https://raw.githubusercontent.com/XTLS/go-win7/$patch_ref/go-1-26.diff" -o win7.diff
sha256sum -c >&2 <<'SHA256'
7ba849c2d7d0c485c79be44670a3693106e6c16adb373d8d50f92f5bd1003c01  go.tar.gz
006ac13e78c90de189da26edecb088d1a4a6a94f55f39a601ce796328bc29e9c  win7.diff
SHA256
tar -xzf go.tar.gz
git -C go apply --check "$PWD/win7.diff"
git -C go apply "$PWD/win7.diff"

case "$(uname -s)" in
	MINGW*|MSYS*)
		(cd go/src && MSYS2_ARG_CONV_EXCL='*' cmd.exe /d /c make.bat) >&2
		cygpath -am "$PWD/go/bin/go.exe"
		;;
	*)
		(cd go/src && ./make.bash) >&2
		printf '%s\n' "$PWD/go/bin/go"
		;;
esac
