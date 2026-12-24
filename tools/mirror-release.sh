#!/bin/bash
# Copies a GitHub release to the motty Cloudflare R2 bucket, which is served from
# https://dl.motty.page. GitHub Releases stays the source of record; this copy
# exists so a download does not have to cross a slow link.
#
#   releases/<tag>/<asset>    the exact release bytes, cached for a year
#   releases/latest/<stable>  the same bytes under a version-less name, five minute cache
#   latest.json               version, tag, and every file's size, digest and signature
#
# releases/latest is not a tag: it is the projection of latest.json, so a format
# a new release drops loses its alias here instead of serving old bytes forever.
#
# The work is two steps, so a release can copy its bytes before it is public and
# announce them after. --copy uploads the assets, builds the Viva update feed
# locally beside them (making no public feed change), and confirms the assets
# are on the mirror; --announce copies that feed, writes latest.json, the file an
# installed copy updates from, and refuses unless those bytes are already there.
# Running neither flag does both, which is the manual re-mirror path for a
# release that is already public.
#
# Usage: tools/mirror-release.sh TAG [--dir DIR] [--copy | --announce]
#   TAG        release tag, v0.1.2
#   --dir DIR  work on what DIR already holds instead of downloading TAG
#   --copy     copy the assets to the bucket, leaving latest.json alone
#   --announce write latest.json, after checking the copy is complete
#
# Needs CLOUDFLARE_API_TOKEN (Workers R2 Storage: Edit) and CLOUDFLARE_ACCOUNT_ID
# in CI, or a local `wrangler login`. WRANGLER overrides the wrangler command.
set -eu

bucket=motty
mirror=https://dl.motty.page

tag=${1:-}
[ -n "$tag" ] || { echo "usage: tools/mirror-release.sh TAG [--dir DIR] [--copy | --announce]" >&2; exit 2; }
case $tag in v*) ;; *) echo "tag must look like v0.1.2, not $tag" >&2; exit 2 ;; esac
version=${tag#v}
version_re=$(printf '%s' "$version" | sed 's/\./\\./g')

# The first Windows updater that can install a delta. Earlier releases start
# the helper with DETACHED_PROCESS, which makes Windows PowerShell exit before
# it runs; a delta from one of them quits the application without installing
# anything. Those versions take the full package instead, and Windows patches
# resume as soon as the previous release is this one or newer.
first_windows_delta_version=0.4.13

# version_lt reports whether dotted version a is older than b.
version_lt() {
	awk -v a="$1" -v b="$2" 'BEGIN {
		na = split(a, x, "."); nb = split(b, y, ".")
		n = na > nb ? na : nb
		for (i = 1; i <= n; i++) {
			if (x[i] + 0 < y[i] + 0) exit 0
			if (x[i] + 0 > y[i] + 0) exit 1
		}
		exit 1
	}'
}
shift

dir=
mode=all
while [ $# -gt 0 ]; do
	case $1 in
	--dir | -d)
		shift
		dir=${1:-}
		[ -n "$dir" ] || { echo "--dir needs a directory" >&2; exit 2; }
		[ -d "$dir" ] || { echo "no such directory: $dir" >&2; exit 2; }
		;;
	--copy)
		[ "$mode" = all ] || { echo "--copy and --announce are separate steps" >&2; exit 2; }
		mode=copy
		;;
	--announce)
		[ "$mode" = all ] || { echo "--copy and --announce are separate steps" >&2; exit 2; }
		mode=announce
		;;
	*) echo "unknown argument: $1" >&2; exit 2 ;;
	esac
	shift
done

scratch=
scratch_list=
upload_jobs=
previous_raw=
previous_names=
feed_prep_pid=
cleanup() {
	if [ -n "${feed_prep_pid:-}" ]; then
		kill "$feed_prep_pid" 2>/dev/null || true
		feed_prep_pid=
	fi
	[ -z "$scratch_list" ] || rm -f "$scratch_list"
	[ -z "$upload_jobs" ] || rm -f "$upload_jobs"
	[ -z "$previous_raw" ] || rm -f "$previous_raw"
	[ -z "$previous_names" ] || rm -f "$previous_names"
	[ -z "$scratch" ] || rm -rf "$scratch"
}
trap cleanup EXIT INT TERM

if [ -z "$dir" ]; then
	scratch=$(mktemp -d)
	dir=$scratch
	echo "Downloading $tag"
	gh release download "$tag" --dir "$dir"
fi

wrangler() { ${WRANGLER:-npx --yes wrangler@4.152.0} "$@"; }

sha256_of() {
	if command -v sha256sum >/dev/null 2>&1; then
		sha256sum "$1" | cut -d' ' -f1
	else
		shasum -a 256 "$1" | cut -d' ' -f1
	fi
}

size_of() { wc -c <"$1" | tr -d ' '; }

verify_checksums() {
	if command -v sha256sum >/dev/null 2>&1; then
		(cd "$1" && sha256sum --check --quiet SHA256SUMS)
	else
		(cd "$1" && shasum -a 256 --check --quiet SHA256SUMS)
	fi
}

content_type() {
	case $1 in
	*.dmg) echo application/x-apple-diskimage ;;
	*.zip) echo application/zip ;;
	*.tar.gz) echo application/gzip ;;
	*.deb) echo application/vnd.debian.binary-package ;;
	*.rpm) echo application/x-rpm ;;
	*.AppImage) echo application/x-executable ;;
	*.exe) echo application/vnd.microsoft.portable-executable ;;
	*.json) echo application/json ;;
	*) echo 'text/plain; charset=utf-8' ;;
	esac
}

# motty-0.1.2-darwin-arm64.dmg -> motty-darwin-arm64.dmg
# motty_0.1.2_amd64.deb        -> motty_amd64.deb
# motty-0.1.2-1.x86_64.rpm     -> motty-x86_64.rpm
# motty-0.1.2-linux-amd64.AppImage -> motty-linux-amd64.AppImage
stable_name() {
	printf '%s' "$1" | sed -E \
		"s/^motty-${version_re}-[^.]+\\.([^.]+)\\.rpm$/motty-\\1.rpm/; s/-${version_re}-/-/; s/_${version_re}_/_/"
}

# Uploads over a long haul fail and recover on their own; three attempts with a
# growing pause is what a home connection and a CI runner both need. Each
# invocation gets its own log so jobs can run side by side.
upload_one() { # key, file, content type, cache control
	local key=$1 file=$2 type=$3 cache=$4
	local log attempt=1
	log=$(mktemp)
	while [ "$attempt" -le 3 ]; do
		if wrangler r2 object put "$bucket/$key" --file "$file" --content-type "$type" --cache-control "$cache" --remote \
			>/dev/null 2>"$log"; then
			echo "  $key"
			rm -f "$log"
			return 0
		fi
		echo "  $key: attempt $attempt failed, retrying" >&2
		if [ "$attempt" -lt 3 ]; then sleep $((attempt * 3)); fi
		attempt=$((attempt + 1))
	done
	echo "failed to upload $key" >&2
	tail -5 "$log" >&2
	rm -f "$log"
	return 1
}

upload() { upload_one "$@"; }

queue_upload() { # key, file, content type, cache control
	printf '%s\t%s\t%s\t%s\n' "$1" "$2" "$3" "$4" >>"$upload_jobs"
}

# The R2 uploads are independent HTTP requests; wrangler spends most of each
# call starting Node and waiting for the response. Run a bounded pool of them
# instead of paying that latency once per object.
run_queued_uploads() {
	[ -s "$upload_jobs" ] || return 0
	local concurrency failed pids key file type cache pid
	concurrency=${MIRROR_UPLOAD_CONCURRENCY:-6}
	case $concurrency in '' | *[!0-9]* | 0) concurrency=6 ;; esac
	# Warm npx once so parallel workers do not race to populate its cache.
	if [ -z "${WRANGLER:-}" ] && [ "${wrangler_warm:-}" != 1 ]; then
		wrangler_warm=1
		npx --yes wrangler@4.152.0 --version >/dev/null 2>&1 || true
	fi
	failed=0
	pids=()
	while IFS="$(printf '\t')" read -r key file type cache; do
		[ -n "$key" ] || continue
		if [ "${#pids[@]}" -ge "$concurrency" ]; then
			if ! wait "${pids[0]}"; then failed=1; fi
			if [ "${#pids[@]}" -gt 1 ]; then pids=("${pids[@]:1}"); else pids=(); fi
		fi
		upload_one "$key" "$file" "$type" "$cache" &
		pids+=("$!")
	done <"$upload_jobs"
	: >"$upload_jobs"
	for pid in "${pids[@]+"${pids[@]}"}"; do
		if ! wait "$pid"; then failed=1; fi
	done
	[ "$failed" -eq 0 ]
}

# Removes a version-less key this release no longer ships. A failure is reported
# but does not stop the mirror: the release is already published, and a stale
# alias is less harmful than latest.json pointing at nothing.
remove_alias() { # stable name
	local log attempt=1
	log=$(mktemp)
	while [ "$attempt" -le 3 ]; do
		if wrangler r2 object delete "$bucket/releases/latest/$1" --remote -y \
			>/dev/null 2>"$log"; then
			echo "  releases/latest/$1 (removed)"
			rm -f "$log"
			return 0
		fi
		if [ "$attempt" -lt 3 ]; then sleep $((attempt * 3)); fi
		attempt=$((attempt + 1))
	done
	echo "warning: could not remove releases/latest/$1" >&2
	tail -5 "$log" >&2
	rm -f "$log"
	return 0
}

if [ -f "$dir/SHA256SUMS" ]; then
	echo "Verifying SHA256SUMS"
	verify_checksums "$dir" || { echo "checksum mismatch: refusing to mirror" >&2; exit 1; }
else
	echo "warning: no SHA256SUMS in $dir" >&2
fi

# SIGNATURES is the release's per-package minisign signatures, one
# "name<TAB>base64" line each. The feed carries the signature of every package so
# the app can check it before installing.
signatures=$dir/SIGNATURES
[ -f "$signatures" ] || signatures=
signature_of() {
	[ -n "$signatures" ] || return 0
	awk -F"$(printf '\t')" -v name="$1" '$1 == name { print $2; exit }' "$signatures"
}

# Every asset this release ships, as "<stable name><TAB><asset name>". SIGNATURES
# stays with the release rather than under a stable name: latest.json carries the
# signatures per file.
scratch_list=$(mktemp)
upload_jobs=$(mktemp)
for file in "$dir"/*; do
	[ -f "$file" ] || continue
	name=$(basename "$file")
	case $name in
	latest.json | SIGNATURES | *.patch) continue ;;
	esac
	printf '%s\t%s\n' "$(stable_name "$name")" "$name" >>"$scratch_list"
done

# The mirror holds a package only when the versioned URL answers with the size
# the file has here. The feed must never name bytes that were not uploaded, so
# --announce refuses instead of writing a latest.json the update would fail on.
# The CDN answers the occasional 502 under load, which is not a missing file:
# a size is confirmed by one of four tries before the run gives up on it.
size_on_mirror() { # key
	curl -fsSI "$mirror/$1" 2>/dev/null | tr -d '\r' \
		| awk 'tolower($1) == "content-length:" { print $2 }' | tail -1
}

verify_uploaded_one() { # name
	local name=$1 want got attempt
	want=$(size_of "$dir/$name")
	got=
	attempt=1
	while [ "$attempt" -le 4 ]; do
		got=$(size_on_mirror "releases/$tag/$name")
		[ "$got" = "$want" ] && return 0
		if [ "$attempt" -lt 4 ]; then sleep $((attempt * 2)); fi
		attempt=$((attempt + 1))
	done
	echo "mirror does not hold releases/$tag/$name at $want bytes (got ${got:-nothing})" >&2
	return 1
}

verify_uploaded() {
	local concurrency failed pids stable name pid
	concurrency=${MIRROR_VERIFY_CONCURRENCY:-6}
	case $concurrency in '' | *[!0-9]* | 0) concurrency=6 ;; esac
	failed=0
	pids=()
	while IFS="$(printf '\t')" read -r stable name; do
		[ -n "$name" ] || continue
		if [ "${#pids[@]}" -ge "$concurrency" ]; then
			if ! wait "${pids[0]}"; then failed=1; fi
			if [ "${#pids[@]}" -gt 1 ]; then pids=("${pids[@]:1}"); else pids=(); fi
		fi
		verify_uploaded_one "$name" &
		pids+=("$!")
	done <"$scratch_list"
	for pid in "${pids[@]+"${pids[@]}"}"; do
		if ! wait "$pid"; then failed=1; fi
	done
	[ "$failed" -eq 0 ] || { echo "the copy is incomplete; run --copy before --announce" >&2; return 1; }
}

# prepare_viva_feed builds the signed Ed25519 feed the Viva update package reads,
# plus its delta patches beside the archives. It only reads local files and
# writes local files, so --copy runs it beside the R2 uploads while the release
# is still a draft; --announce copies the result to the mirror. The work is
# CPU-bound in viva feed, which is why starting it before the copy finishes
# keeps the two latencies from adding up.
prepare_viva_feed() { # cache directory
	local cache=$1
	[ -n "${MOTTY_VIVA_UPDATE_KEY:-}" ] || {
		echo "Viva update feed: MOTTY_VIVA_UPDATE_KEY is not set; only the existing feed is published" >&2
		return 0
	}
	command -v go >/dev/null 2>&1 || { echo "Viva update feed: go is not installed" >&2; return 1; }
	local viva_ref=${VIVA_REF:-}
	local repo=${GITHUB_REPOSITORY:-}
	if [ -z "$viva_ref" ]; then
		[ -n "$repo" ] || repo=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
		viva_ref=$(gh release view "$tag" --repo "$repo" --json body --jq .body 2>/dev/null \
			| sed -n 's/.*Built against vivaui\/viva `\([0-9a-f]\{7,40\}\)`.*/\1/p' | head -1)
	fi
	[ -n "$viva_ref" ] || { echo "Viva update feed: the release does not name the Viva commit (set VIVA_REF)" >&2; return 1; }
	work=$(mktemp -d)
	go_pid=
	stop_prepare() {
		[ -z "${go_pid:-}" ] || kill "$go_pid" 2>/dev/null || true
		rm -rf "$work"
	}
	trap stop_prepare EXIT
	trap 'stop_prepare; exit 1' INT TERM
	local viva_key=$work/update.key
	(umask 077 && printf '%s\n' "$MOTTY_VIVA_UPDATE_KEY" >"$viva_key")

	# The most recent published releases are each the base of a patch, so a
	# client a few versions behind still updates by delta; releases come out
	# several times a day and one base would strand most of them on the full
	# package. A first release, or a failed download, leaves the feed with full
	# archives only. viva feed drops any patch too large to be worth downloading.
	local patch_bases=3
	local previous_tags
	previous_tags=$(gh release list --exclude-drafts --limit 10 --json tagName --jq '.[].tagName' 2>/dev/null \
		| grep -vx "$tag" | head -n "$patch_bases")
	local patch_args=()
	# Only the six archives a patch is cut from are needed, not the installers or
	# packages; the bases download side by side, since each is a separate request.
	for previous_tag in $previous_tags; do
		prev_version=${previous_tag#v}
		version_lt "$prev_version" "$version" || continue
		mkdir -p "$work/previous/$prev_version"
		(
			gh release download "$previous_tag" --dir "$work/previous/$prev_version" \
				--pattern 'motty-*-darwin-*.zip' --pattern 'motty-*-linux-*.tar.gz' \
				--pattern 'motty-*-windows-*.zip' 2>/dev/null ||
				touch "$work/previous/$prev_version.failed"
		) &
	done
	wait
	for previous_tag in $previous_tags; do
		prev_version=${previous_tag#v}
		# Only an older release can be the base; a re-announced old tag sees newer ones in the list.
		version_lt "$prev_version" "$version" || continue
		basedir=$work/previous/$prev_version
		if [ -e "$basedir.failed" ]; then
			echo "Viva update feed: could not download $previous_tag; its patches are skipped" >&2
			continue
		fi
		for file in "$dir"/motty-*; do
			[ -f "$file" ] || continue
			name=$(basename "$file")
			case $name in
			motty-"$version"-darwin-arm64.zip | motty-"$version"-darwin-amd64.zip | \
				motty-"$version"-linux-arm64.tar.gz | motty-"$version"-linux-amd64.tar.gz | \
				motty-"$version"-windows-arm64.zip | motty-"$version"-windows-amd64.zip) ;;
			*) continue ;;
			esac
			target=$(printf '%s' "$name" | sed -E "s/^motty-${version_re}-//")
			old=$basedir/motty-$prev_version-$target
			[ -f "$old" ] || continue
			case $name in
			*-darwin-*) os=darwin ;;
			*-linux-*) os=linux ;;
			*-windows-*) os=windows ;;
			*) continue ;;
			esac
			if [ "$os" = windows ] && version_lt "$prev_version" "$first_windows_delta_version"; then
				continue
			fi
			arch=$(printf '%s' "$name" | sed -E "s/^motty-${version_re}-(darwin|linux|windows)-//; s/\.(zip|tar\.gz)$//")
			patch_args+=(--patch-from "$os/$arch=$prev_version=$old")
		done
	done

	mkdir -p "$cache"
	rm -f "$cache/latest.json" "$cache/latest.json.sig" "$cache/tag"
	rm -f "$dir"/motty-*.patch
	local module_dir
	module_dir=$(cd "$(dirname "$0")/.." && pwd)
	echo "Viva update feed: $tag ($viva_ref), bases ready after ${SECONDS}s"
	(cd "$work" && exec go run "github.com/vivaui/viva/cmd/viva@$viva_ref" feed \
		-C "$module_dir" -dir "$dir" -base-url "$mirror/releases/$tag" -version "$version" -app "dev.motty.app" \
		-channel stable -key "$viva_key" -out "$cache/latest.json" \
		--patch-exclude motty-data --patch-max-ratio 0.6 ${patch_args[@]+"${patch_args[@]}"}) &
	go_pid=$!
	if ! wait "$go_pid"; then
		go_pid=
		echo "Viva update feed: viva feed failed" >&2
		return 1
	fi
	go_pid=
	printf '%s\n' "$tag" >"$cache/tag"
	echo "Viva update feed: feed built after ${SECONDS}s"
}

# publish_viva_feed copies the prepared feed and its patches to the mirror. It
# runs only when MOTTY_VIVA_UPDATE_KEY is set; without a key the release keeps
# the old feed only, which is what old app versions read.
publish_viva_feed() {
	[ -n "${MOTTY_VIVA_UPDATE_KEY:-}" ] || {
		echo "Viva update feed: MOTTY_VIVA_UPDATE_KEY is not set; only the existing feed is published" >&2
		return 0
	}
	local cache=$dir/.viva-feed
	local cached_tag=
	[ ! -f "$cache/tag" ] || cached_tag=$(cat "$cache/tag" 2>/dev/null || true)
	if [ "$cached_tag" = "$tag" ] && [ -f "$cache/latest.json" ] && [ -f "$cache/latest.json.sig" ]; then
		echo "Viva update feed: using the feed prepared during the copy"
	else
		( prepare_viva_feed "$cache" ) || return 1
	fi
	[ -f "$cache/latest.json" ] && [ -f "$cache/latest.json.sig" ] || {
		echo "Viva update feed: the prepared feed is missing" >&2
		return 1
	}
	local patch name
	for patch in "$dir"/motty-*.patch; do
		[ -f "$patch" ] || continue
		name=$(basename "$patch")
		queue_upload "releases/$tag/$name" "$patch" 'application/octet-stream' 'public, max-age=31536000, immutable'
	done
	queue_upload viva/latest.json "$cache/latest.json" application/json 'public, max-age=300'
	queue_upload viva/latest.json.sig "$cache/latest.json.sig" 'text/plain; charset=utf-8' 'public, max-age=300'
	run_queued_uploads || return 1
}

if [ "$mode" != announce ]; then
	# What the feed listed before this run: after the uploads, every name in here
	# that this release does not ship loses its alias. The cache-buster matters,
	# because a five-minute CDN copy could otherwise hide the last release's list.
	previous_raw=$(mktemp)
	previous_names=$(mktemp)
	if curl -fsS "$mirror/latest.json?ts=$(date +%s)" -o "$previous_raw" 2>/dev/null; then
		grep -o '"name": *"[^"]*"' "$previous_raw" \
			| sed 's/.*"name": *"//; s/"$//' | sort -u >"$previous_names" || true
	else
		echo "warning: could not read the previous feed; stale aliases are left in place" >&2
	fi

	# The feed is built in the background while the packages upload; --announce
	# reuses it. Nothing from it reaches the mirror until the release is public.
	if [ -n "${MOTTY_VIVA_UPDATE_KEY:-}" ]; then
		echo "Viva update feed: preparing while the packages copy"
		( prepare_viva_feed "$dir/.viva-feed" ) &
		feed_prep_pid=$!
	fi

	echo "Uploading $tag to $mirror"
	for file in "$dir"/*; do
		[ -f "$file" ] || continue
		name=$(basename "$file")
		case $name in
		latest.json | *.patch) continue ;;
		SIGNATURES)
			# The signatures themselves stay with the release, not in the alias
			# directory: latest.json carries them per file.
			queue_upload "releases/$tag/$name" "$file" "$(content_type "$name")" 'public, max-age=31536000, immutable'
			continue
			;;
		esac
		stable=$(stable_name "$name")
		queue_upload "releases/$tag/$name" "$file" "$(content_type "$name")" 'public, max-age=31536000, immutable'
		queue_upload "releases/latest/$stable" "$file" "$(content_type "$stable")" 'public, max-age=300'
	done

	# The bucket is a download host, not a site: keep its files out of search results.
	robots_txt=$(mktemp)
	printf 'User-agent: *\nDisallow: /\n' >"$robots_txt"
	queue_upload robots.txt "$robots_txt" 'text/plain; charset=utf-8' 'public, max-age=86400'
	if ! run_queued_uploads; then
		rm -f "$robots_txt"
		exit 1
	fi
	rm -f "$robots_txt"

	if [ -s "$previous_names" ]; then
		new_names=$(mktemp)
		cut -f1 "$scratch_list" | sort -u >"$new_names"
		while IFS= read -r name; do
			[ -n "$name" ] || continue
			if ! grep -qxF "$name" "$new_names"; then
				remove_alias "$name"
			fi
		done <"$previous_names"
		rm -f "$new_names"
	fi

	verify_uploaded

	if [ -n "$feed_prep_pid" ]; then
		if ! wait "$feed_prep_pid"; then
			echo "Viva update feed: preparation failed" >&2
			exit 1
		fi
		feed_prep_pid=
	fi
fi

if [ "$mode" != copy ]; then
	# A copy and an announce in one run already confirmed the bytes above; a lone
	# announce has to confirm them itself before it can point the feed at them.
	if [ "$mode" = announce ]; then
		verify_uploaded
	fi

	repo=${GITHUB_REPOSITORY:-}
	[ -n "$repo" ] || repo=$(gh repo view --json nameWithOwner --jq .nameWithOwner)
	# The release notes, as one JSON string, for the update dialog. A release without
	# them, or a failed lookup, gives an empty string: the dialog says so.
	notes_json=$(gh release view "$tag" --repo "$repo" --json body --jq '.body | tojson' 2>/dev/null) || notes_json=
	[ -n "$notes_json" ] || notes_json='""'

	{
		printf '{\n'
		printf '  "version": "%s",\n' "$version"
		printf '  "tag": "%s",\n' "$tag"
		printf '  "publishedAt": "%s",\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		printf '  "source": "https://github.com/%s/releases/tag/%s",\n' "$repo" "$tag"
		printf '  "mirror": "%s",\n' "$mirror"
		printf '  "notes": %s,\n' "$notes_json"
		printf '  "files": [\n'
		first=1
		while IFS="$(printf '\t')" read -r stable name; do
			[ -n "$name" ] || continue
			if [ "$first" -eq 1 ]; then first=0; else printf ',\n'; fi
			signature=$(signature_of "$name")
			if [ -n "$signature" ]; then
				printf '    {"name": "%s", "size": %s, "sha256": "%s", "signature": "%s", "url": "%s/releases/latest/%s"}' \
					"$stable" "$(size_of "$dir/$name")" "$(sha256_of "$dir/$name")" "$signature" "$mirror" "$stable"
			else
				printf '    {"name": "%s", "size": %s, "sha256": "%s", "url": "%s/releases/latest/%s"}' \
					"$stable" "$(size_of "$dir/$name")" "$(sha256_of "$dir/$name")" "$mirror" "$stable"
			fi
		done <"$scratch_list"
		printf '\n  ]\n}\n'
	} >"$dir/latest.json"

	publish_viva_feed || exit 1

	upload latest.json "$dir/latest.json" "application/json" 'public, max-age=300'

	echo "Done: $mirror/latest.json"
fi

if [ "$mode" = copy ]; then
	echo "Copied $tag; latest.json is left for --announce"
fi
