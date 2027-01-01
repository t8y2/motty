# Releasing Motty

A release is a version tag. The commit the tag points at carries the version bump
and the release notes in `docs/releases/<version>.md`; the tag's body is those
same notes. Pushing `v<version>` starts the release: a draft is created from the
committed notes, the workflow waits for it, builds every package, signs what it
has the secrets to sign, verifies the finished matrix, and publishes it. The tag
is the approval — the notes were read in the commit, and the workflow checks the
artifacts before anything goes public.

```sh
# 1. write docs/releases/<version>.md, then bump the version files and record
#    the release date and run the preflight (clean main, tag free, last release,
#    exact-head tests):
go run ./tools/releaseprep -version 0.1.7
# 2. commit, and tag with the notes as the tag body. --cleanup=verbatim keeps
#    the "## " headings that git tag would otherwise strip as comments:
git commit -am "chore(release): 0.1.7"
git push origin main
git tag -a --cleanup=verbatim v0.1.7 -F docs/releases/0.1.7.md
git push origin refs/tags/v0.1.7
# 3. create the draft the workflow is waiting for, from the same notes:
gh release create v0.1.7 --repo t8y2/motty --draft --verify-tag \
  --title "Motty v0.1.7" --notes-file docs/releases/0.1.7.md
# 4. when the workflow is green the packages are on the mirror, the release is
#    public and the update feed names it; check it end to end:
go run ./tools/releaseverify -tag v0.1.7
```

`tools/releaseprep` refuses a dirty or non-main checkout, a tag that already
exists, a version that is not newer than the last published release, and an
exact-head `tests.yml` that is not green (`-allow-ci-pending` only skips queued or
running tests, never a failure). It writes the version bump and adds the
release's UTC preparation date to `docs/releases/dates.txt`, which the
application embeds for its changelog. It never commits, tags or creates anything.
`tools/release.sh` still refuses a tag that is not `v` plus the version in
`viva.toml`, and the *Release draft ready* job refuses a tag whose commit or body
does not carry the committed notes.

The application is built from a clean local clone with a real `.git` directory.
Go 1.26 does not automatically stamp Git metadata from the `.git` file of a
linked worktree. Before each generated executable is packaged, `tools/checkbuild`
reads its Go build information and checks the exact commit, commit time, clean
source status and target OS/architecture; for Linux and Windows it also refuses
an executable built with cgo, so a package cannot silently take the build
machine's C library. Viva packages that checked executable
through `--program`, so the Windows executable is Authenticode-signed with the
configured options before the check reads it: Viva uses a supplied program as it
is and would otherwise package it unsigned. The check also works for
cross-compiled Windows binaries.
The optional `--installer` input is an externally built installer and is not
covered by this executable check; the automated release workflow does not use it.

The Linux `.AppImage` is the same program with its menu entry, icons and MIME
package in a SquashFS image, behind the AppImage type 2 runtime. The runtime is
downloaded by `tools/release.sh` and checked against a pinned SHA-256; Viva
takes it with `--appimage-runtime` and does not bundle it.

Linux and Windows programs are built without cgo: Viva reaches those systems
through purego and their own system calls, so `viva build` pins `CGO_ENABLED=0`
for both targets. The Linux packages therefore do not link the C library of the
runner that built them (a cgo build would take that runner's glibc, and an
Ubuntu 24.04 binary refuses to start on a distribution with glibc 2.28). They
load system libraries at run time. Viva automatically selects GTK 3 for native
Wayland and XCB for X11 at startup. Both can use Vulkan or the CPU renderer.
Tarball users need GTK 3 for native Wayland, XCB for X11, and Cairo, Pango
and fontconfig for text.

To check a Linux build, run `tools/e2e/linux_backends.sh /path/to/motty`
with a private Wayland compositor, an X display and a Vulkan driver (Mesa
lavapipe works). The script checks both displays, CPU rendering and startup
with a broken Wayland connection or missing libraries. Each launch uses a
temporary home and closes after the first frame.

## Build a Debian package for Kylin and UOS

From the build workspace, use the same package for both desktops of the same
architecture. Build a local amd64 package with:

```sh
tools/release.sh --linux-deb amd64 --viva-ref <viva-commit>
```

Applications that use Viva's embedded web view can opt the package into the
Qt WebEngine fallback. Add `--qt-webengine-adapter /path/to/libviva-qtwebengine.so`
using an adapter built for the same CPU architecture and the target system's Qt
5 runtime. The script builds with `vivagtk` and the packager installs the adapter
beside the actual Motty executable. These commands produce test packages
without starting the tagged release workflow.

## What each job does

| Job | Runs on | Does |
| --- | --- | --- |
| Pin viva | Ubuntu | resolves `vivaui/viva` main to one commit |
| Release draft ready | Ubuntu | checks the tag body is the committed notes, waits for the draft release, and holds its body to those notes |
| macOS | macOS 15 (arm64) | `.dmg` and `.zip` for arm64 and amd64; signed, notarized and stapled |
| Linux | Ubuntu | `.tar.gz`, `.deb`, `.rpm` and `.AppImage` (amd64, arm64), and a `PKGBUILD` and `.SRCINFO` for each architecture; not code-signed |
| Windows | Windows Server 2022 | an NSIS installer and a portable zip for amd64 and arm64; the programs and the installers signed, then checked to carry the certificate's signature (`windows-package.yml`) |
| Checksums | Ubuntu | signs every package of the release, writes `SIGNATURES` and `SHA256SUMS`, and verifies the whole release |
| Publish | Ubuntu | copies the packages to the mirror, publishes the verified draft, then flips `latest.json` |
| Web image | Ubuntu | for `linux/amd64` and `linux/arm64`: builds the browser bundle with the pinned Viva checkout, cross-builds `motty-relay`, and pushes the image by digest to GHCR, plus Docker Hub when its secrets are set |
| Web image manifest | Ubuntu | joins the two digests into `ghcr.io/t8y2/motty:<version>` and `:latest` (and `t8y2/motty-web:<version>` and `:latest` on Docker Hub when configured) after the release is published |

The *Publish* job runs in that order on purpose: the bytes go to the mirror while
the release is still a draft, the release page goes public only once they are
confirmed there, and `latest.json` — the file an installed copy updates from —
changes last. Nothing public ever names a file the mirror does not hold, and a
release that fails at any step before the last leaves the update feed on the
previous version.

The two build jobs run at the same time and upload to the same draft. Re-running
a failed job replaces its files. The *Checksums* job is the only one that sees
the whole matrix, so it is where the packages are signed into one `SIGNATURES`
and where `SHA256SUMS` is written: a build job that signed only its own platform
would have its manifest replaced by the other job's upload. The Linux packages
are not code-signed.

## Include the Windows 7 portable ZIP

Add a Windows 7 (x64) row to the committed release notes and name the ZIP
in backticks, for example `motty-0.5.24-windows-amd64-win7.zip` for version
0.5.24. The tag and draft carry these same notes. The filename opts that
release into the Win7 build and makes the ZIP a required asset at the
Checksums gate. The Windows job builds the ZIP with the pinned XTLS Go patch
and signs its executable with the same Windows signing service.

To try the package before tagging, run **Windows package check** with
`win7` enabled. The trial stores the packages as workflow artifacts.
`tools/release.sh --platforms windows --win7 --viva-ref <commit>` is the
corresponding local packaging command.

The Win7 ZIP is for remote SSH on Windows 7 SP1 x64 with Platform Update
KB2670838. It uses manual updates from the release page. Download a newer
Win7 ZIP and replace the executable beside the existing `motty-data` folder.

## The Viva update feed

Every release publishes two update feeds during the migration:

- `https://dl.motty.page/latest.json`, the existing one read by installed
  versions, with a minisign signature per package;
- `https://dl.motty.page/viva/latest.json`, the signed Ed25519 feed
  `github.com/vivaui/viva/update` reads, with patches per asset from the recent
  releases (macOS zip, Linux tar.gz, Windows portable zip).

`tools/mirror-release.sh --copy` prepares the second one locally when
`MOTTY_VIVA_UPDATE_KEY` is set, and `--announce` publishes it. The key is the
base64 64-byte Ed25519 private key (`viva update-keygen`); its public half is
`VivaPublicKey` in
`internal/update`. The private key lives only in CI secrets and the owner's
offline copy. Without the secret only the existing feed is written, which is
what old versions read.

The Viva feed names the release's own assets and patches at
`releases/<tag>/`, so a patch URL is immutable. Patches are made from the
matching archives of recent published releases; a first release, or a failed
download, simply has none and clients download the full archive. The Windows
portable zip's `motty-data` folder is excluded from its patch, because it is
the user's data.

Both feeds are published for 12 months after the first version that reads the
Viva feed ships; then the existing one and `tools/updatesign` are retired. The
migration stages and decisions are in
`.private/decisions/0021-updates-converge-on-viva.md`.

## What the gate checks

The tag is a promise that the artifacts are right, so the *Checksums* job proves
it before *Publish* runs. `tools/release.sh --sums TAG --expect-viva SHA` stops
the release unless

- the draft holds the twenty-two standard assets and the Win7 ZIP when declared in the notes;
- `SHA256SUMS` lists every package and matches the uploaded bytes;
- `SIGNATURES` has one line per package and each signature verifies against the
  key compiled into the app, bound to that file name and version;
- the title is `Motty <tag>` and the notes name the Viva commit that was built;
- the release is still a draft (a published release is never rewritten).

`--verify TAG --expect-viva SHA` runs the same checks on a release without
signing or uploading anything, and `--check-dir DIR --version V` runs the file
checks on a build directory. Add `--win7` to check a matrix that includes the Win7 ZIP. What the gate cannot see is the app itself: tests
and, when a change touches windows, input or updates, a headless run are still
what keeps a release worth publishing.

If a job fails, the draft stays and nothing is published. Fix the cause, delete
the draft and the tag, and tag again. A missing draft is not a failure in the
build: create it from the notes and rerun the workflow. Once the *Publish* job
has published the release a fix is a new patch version, not an edit. The one step with a different
recovery is *Announce*: if the copy and the publish went through but `latest.json`
did not, the release is public on the previous feed — run *Actions → Mirror
release → Run workflow* with the tag to finish it without touching the release.

## The release notes

`docs/releases/<version>.md` is the text of the GitHub release, in the same
commit as the version bump; the annotated tag carries the same text verbatim, so
the notes are what was reviewed, and the draft release is created from the file.
The checksums job appends the `Built against vivaui/viva <sha>.` line, so the file
itself never carries that line. Write it for the people who read the update
dialog — what they can do now that they could not before — in Chinese. Use the
`## 新功能`, `## 改进` and `## 修复` headings with one short sentence per `- ` item
and no bold lead-in, followed by a `## 安装` table of platforms and packages; keep
the summary paragraph, signer and log boilerplate out (the download page and
README carry that). The notes in the update dialog are the `notes` field of
`latest.json`, copied from this body.

## The framework commit

Motty is built against the sibling Viva checkout, so a release has to name which
frame it was built on. The *Pin viva* job runs first and asks GitHub for
`vivaui/viva` main's commit; both build jobs then check out that exact commit and
pass it to `tools/release.sh --viva-ref`, and the checksums job writes a
`Built against vivaui/viva <sha>.` line into the release notes. Main's tip at the
start of the release is what gets used: a push to Viva while the release runs
cannot hand the Mac job and the Linux job different frames, and the commit stays
readable from the release afterwards.

A local run uses whatever `../viva` holds unless told otherwise, so pass the same
commit to compare with CI: `tools/release.sh --platforms linux --viva-ref <sha>`.

The macOS runner's architecture does not decide the output architecture: the
release script builds both arm64 and amd64, and Viva cross-builds the cgo/Metal
bridge for the other one. The deployment target is the `[mac] min_system` in
`viva.toml` (default 12.0), not the runner's macOS version. `viva` has a test that
builds a cgo program for the other Mac architecture and checks its Mach-O slice.

## Secrets

The platform certificates are optional: a platform without its secrets is built
unsigned and the log says so in a warning. The update signing key is not — a
release is not finalized without it. Set them in the repository's *Settings >
Secrets and variables > Actions*, or with `gh secret set NAME`.

**Update signing**

| Secret | What |
| --- | --- |
| `MOTTY_UPDATE_SIGNING_KEY` | the contents of the file `tools/updatesign generate` writes (for example `~/.motty/updater-signing.key`), a minisign private key. The matching public key is compiled into `internal/updatesign` |

Keep the private key in a password manager or on an offline medium as well as in
the secret. It is the trust root for every 0.1.2-or-later installation: if it is
lost, those installations can no longer update in place. Rotating it is a
migration — the release that carries the new public key has to be signed with the
old key — not a quiet secret replacement. The decision is
0001 (`.private/decisions/0001-updater-signing.md`, not in the repository).

**macOS**

| Secret | What |
| --- | --- |
| `APPLE_CERTIFICATE` | the *Developer ID Application* certificate **with its private key**, exported from Keychain Access as a `.p12`, then `base64 -i certificate.p12` |
| `APPLE_CERTIFICATE_PASSWORD` | the password you gave the `.p12` when exporting |
| `APPLE_ID`, `APPLE_PASSWORD`, `APPLE_TEAM_ID` | your Apple ID, an app-specific password for it (account.apple.com > Sign-In and Security) and the team ID (the `(TEAMID)` in the identity's name) |
| `APPLE_API_KEY_P8`, `APPLE_API_KEY_ID`, `APPLE_API_ISSUER` | instead of the three above: an App Store Connect API key (the contents of the `.p8`, its key ID and the issuer ID). Easier to revoke on its own |

The certificate is imported into a keychain created for the job and deleted with
it; no other keychain is touched. A certificate without notarization credentials
fails the job rather than shipping an image Gatekeeper would block.

**Windows**

| Secret | What |
| --- | --- |
| `WINDOWS_CERTIFICATE`, `WINDOWS_CERTIFICATE_PASSWORD` | a code signing certificate as a `.pfx` (`base64 -i code-signing.pfx`) and its password |
| `WINDOWS_SIGN_COMMAND` | instead: a command that signs `{file}` in place, for a key that lives in a token or a service such as Azure Trusted Signing. It runs on the Ubuntu runner, which has no `signtool`, so it must be something that runs there |

The Windows job runs on a Windows runner, so a signing service whose client only
runs on Windows can be used. TrustAsia VSign is wired in through the
`release-signing` environment (`tools/vsign/`). The workflow passes only these
settings to the Windows job, not `WINDOWS_CERTIFICATE` or `WINDOWS_SIGN_COMMAND`
(Viva refuses a certificate and a sign command together); those two remain for
a local `tools/release.sh` run.

| Setting | What |
| --- | --- |
| variable `VSIGN_SERVER` | the signing service URL (`https://vsign.trustasia.com`); leave it unset to build unsigned |
| variables `VSIGN_CERT_HASH`, `VSIGN_OPERATOR_NAME`, `VSIGN_OPERATOR_SHA1` | the SHA1 of the certificate in the order, the operator's name, and the SHA1 of the operator's own certificate (the two hashes are different values) |
| variables `VSIGN_TOOL_URL`, `VSIGN_TOOL_SHA256` | an HTTPS address that serves the vendor's `ssigncode.exe`, and its SHA256; the file is refused if the hash differs |
| secrets `VSIGN_OPERATOR_PFX_B64`, `VSIGN_OPERATOR_PWD`, `VSIGN_KEY_PIN` | the operator's `.pfx` as base64, its password, and the key PIN set in the order |

The Windows job lives in `.github/workflows/windows-package.yml`, which the release
and the manually started *Windows package check* both run. The check builds and
signs the installers and zips, verifies their signatures, keeps the packages for a
day, and publishes nothing: run it before tagging a release that touches the
Windows build or the signing.

Create the operator in the certificate order; one order can serve several
repositories, but give each its own operator so its signing log and revocation
stay separate. An operator certificate expires (a year), and the secret must be
replaced before then. With `VSIGN_SERVER` set, a missing setting stops the
build rather than shipping an unsigned package. Each signed file is checked to
be valid and to carry the order's certificate before it replaces the original.

Current certificates mostly keep the key where a file cannot reach it; check what
your certificate authority issues before buying one. Packages are timestamped by
DigiCert's server unless `WINDOWS_TIMESTAMP_URL` says otherwise.

**Viva**

Motty builds against the `main` branch of `vivaui/viva`, checked out beside it. If that
repository is private, add `REED_REPO_TOKEN`, a token that can read it. Because
`main` moves, a rebuild of an old tag can differ from the original build; tag only
when Viva's `main` is what you want to ship.

**CNB mirror**

| Secret | What |
| --- | --- |
| `CNB_TOKEN` | a CNB access token with write access to `dbxio.com/motty`, used by the code and release mirrors |

Optional: a release without it skips the CNB copy with a notice. The code mirror
and the repair workflow fail instead, because they exist only to mirror.

## Building by hand

```sh
tools/release.sh                       # everything this machine can build, in build/release-<version>
tools/release.sh --platforms linux,windows --out /tmp/out
APPLE_SIGNING_IDENTITY="Developer ID Application: Name (TEAMID)" \
APPLE_NOTARY_PROFILE=motty tools/release.sh --platforms mac
```

A by-hand run only ever leaves a draft. Sign and verify it with
`tools/release.sh --sums v<version> --expect-viva <sha>` when every platform is
uploaded, and check a release at any time — including one that shipped — with
`tools/release.sh --verify v<version> --expect-viva <sha>`.

On a Mac that is signed in to a keychain with the certificate, `APPLE_SIGNING_IDENTITY`
and a profile made once with `xcrun notarytool store-credentials motty` are enough;
no `.p12` is needed. See `viva help package` for every variable.

## The changelog page

The website's `/en/changelog` and `/zh/changelog` are built from
`docs/releases/<version>.md`: no release writes the page separately, and there
is no second copy to fall out of step. The application's Settings > Updates
page embeds the same files (`docs/releases/releases.go`) for its changelog,
along with `docs/releases/dates.txt`, which `tools/releaseprep` adds to each
release; the app formats those dates in the interface language. `website.yml`
watches `docs/releases/**`,
so the release commit itself rebuilds the page. `website/lib/releases.ts` parses the
`## 新功能`, `## 改进` and `## 修复` sections at build time and takes each
release's date from GitHub, falling back to the notes' commit date when the
build has no network.

`docs/releases/<version>.en.md` is optional. It carries the same three sections
in English and is used for the English page; without it that page shows the
Chinese notes. Write it in the release commit when the English changelog should
read as English — there is no post-release website commit either way.

The release title carries the tag as-is (`Motty v0.1.2`, not `Motty 0.1.2`), so
the version on GitHub reads the same as in the app and in the changelog.

## The Cloudflare mirror

The *Publish* job is what puts a release on the `motty` R2 bucket on Cloudflare,
in three steps: `--copy` uploads every asset while the release is still a draft
(and, when `MOTTY_VIVA_UPDATE_KEY` is set, builds the Viva delta feed locally
beside the uploads without publishing it), then the draft is published, then
`--announce` copies that feed and writes `latest.json`. Splitting it that way is
what keeps the public release page, the website's download links and the update
feed from ever pointing at a file the mirror does not hold yet, and it keeps the
feed — the one thing installed copies act on — as the last thing that changes.
`--announce` also refuses unless the copied bytes are on the mirror: the
versioned URL has to answer with the size the file has locally. R2 uploads run
in a small concurrent pool (`MIRROR_UPLOAD_CONCURRENCY`, default 6) so wrangler's
startup latency is paid in parallel.

The bucket answers on `https://dl.motty.page`; the GitHub release stays the source
of record and the copy is only a faster path to the same bytes. `.github/workflows/mirror.yml`
is the repair path, not the trigger: *Actions → Mirror release → Run workflow*
with the tag does the copy and the announce again for a release that is already
public.

`tools/mirror-release.sh TAG` does the work and can be run locally:

```sh
tools/mirror-release.sh v0.1.2                          # copy and announce (repair)
tools/mirror-release.sh v0.1.2 --copy                   # copy only, feed untouched
tools/mirror-release.sh v0.1.2 --announce               # feed only, refuses a missing copy
tools/mirror-release.sh v0.1.2 --dir build/release-0.1.2   # work on what is already there
```

Object layout:

| Key | Cache | What |
| --- | --- | --- |
| `latest.json` | five minutes | version, tag, and every file's name, size and SHA-256; the only file at the bucket root besides `robots.txt` |
| `releases/<tag>/<asset>` | a year, immutable | the exact release asset |
| `releases/latest/<stable>` | five minutes | the same bytes, version out of the name (`motty-0.1.2-darwin-arm64.dmg` → `motty-darwin-arm64.dmg`) |

Everything a release is made of lives under `releases/`; the root only carries
the feed and `robots.txt`. `releases/latest` is not a tag: it is the projection
of `latest.json`, and the uploader deletes the alias of a name the new release no
longer ships, so an old format cannot keep serving stale bytes.

The website's download page links at `/releases/latest/<stable>`, so it needs no
rebuild per version; `latest.json` is what a script should read. The page also
lists only what `latest.json` holds, so adding or dropping a package format with
a release shows up on the next site build without editing the page. The uploader
runs `sha256sum -c SHA256SUMS` first and refuses to mirror a release whose files
do not match it; `--announce` in turn refuses while any package is missing from
the bucket, so the feed cannot name bytes that were never uploaded.

The mirror steps need `CLOUDFLARE_API_TOKEN` with *Workers R2 Storage: Edit* (the
Pages token from docs/website.md covers the site only) and `CLOUDFLARE_ACCOUNT_ID`
(the same value the website workflow uses).

## The CNB mirror

`https://cnb.cool/dbxio.com/motty` is a copy of this repository for readers in
mainland China. GitHub stays the source of record; the copy only makes the code
reachable from a faster link. `.github/workflows/sync-cnb.yml` force-pushes every
branch and tag on each push to `main`, on a tag or a deleted ref, and on a
three-times-daily schedule that repairs a missed run. A branch or tag deleted on
GitHub is deleted on the mirror too.

`https://atomgit.com/t8y2/motty` is the same kind of copy of the code only,
kept by `.github/workflows/sync-atomgit.yml` on the same triggers. It needs the
`ATOMGIT_TOKEN` secret and does not carry release packages.

The CNB host also mirrors release packages: the *Copy the release to CNB* job runs
after *Publish*, and `tools/sync-cnb-release.mjs` copies the GitHub release's
metadata and every asset to CNB Releases, skipping files that are already there.
An asset is then downloadable at
`https://cnb.cool/dbxio.com/motty/-/releases/download/<tag>/<asset>`. The job also
attaches the signed Viva feed as `latest.json` and `latest.json.sig`, marks the
release as CNB's latest, and that alias is what the app's CNB update source
reads. The *Mirror release to CNB* workflow is the repair path: run it with the
tag to finish a copy that failed or to add a release that predates the mirror.
It only uploads what CNB does not already hold, and only attaches the feed when
the tag is the one the feed announces.

Both workflows need `CNB_TOKEN` as a repository secret: a CNB access token with
write access to `dbxio.com/motty`. The release job reports a missing token as a
notice and skips the copy so a release does not depend on the mirror being set
up; the repair workflow fails instead, because nothing was mirrored. `CNB_TOKEN`
is not needed by the app or the R2 mirror. Without the token the code workflow
stops with an error rather than syncing nothing. The destinations are fixed in
the workflows, and the jobs refuse to run from a fork.

## In-app updates

The app updates itself from the mirror: it reads `https://dl.motty.page/latest.json`
(GitHub's latest release is only the fallback, and carries no checksums, so it can
send the user to the page but cannot install). The release notes in the update
dialog are the `notes` field of that file, which `tools/mirror-release.sh` copies
from the GitHub release body.

The *Update source* choice on About and in the update dialog says where the
check and the download go. **Official mirror** is the path above. **CNB** reads
the same signed feed from
`https://cnb.cool/dbxio.com/motty/-/releases/latest/download/latest.json`,
verifies it with the same key, and downloads the package from the CNB copy of
that release. The signed size and SHA-256 still hold the bytes, so only the host
changes. The delta patches the feed lists are on CNB too: the release jobs fetch
them from the official mirror, check them against the feed's size and SHA-256 and
upload them beside the packages (`--feed` of `tools/sync-cnb-release.mjs`), and the
app points each patch at that copy. A patch that is missing or does not apply is
not a failed update; the full package is downloaded instead. The repair workflow
adds patches only for the tag the feed announces, because the feed lists patches
for its latest release alone. A CNB
check that cannot read the feed falls back to the official feeds, which is why
the choice cannot leave an installation unable to update.

Every package carries a minisign signature from the release key, and the feed
copies it into the `signature` field of that file. The signature's signed comment
names the version and the file, so verification holds the bytes, the version the
feed announced and the file the app resolved together; a changed feed cannot pass
an older package off as a newer one. The app verifies this before it replaces
anything and refuses a release without a signature.

What the app downloads is chosen by name, so these must stay as they are:

- the stable asset names in `update.StableNamePackage` (`motty-darwin-<arch>.zip`,
  `motty-linux-<arch>.tar.gz`, `motty_<arch>.deb`, `motty-<rpm-arch>.rpm`,
  `motty-windows-<arch>-setup.exe`, `motty-windows-<arch>.zip`) match what
  `viva package` produces, after the mirror takes the version out;
- each Linux architecture also carries `motty-<version>-linux-<arch>.PKGBUILD`
  and `.SRCINFO`, which install the released `tar.gz` under `/opt` and link it
  into `/usr/bin`, and `motty-<version>-linux-<arch>.AppImage`; they are release
  assets, not packages the app updates itself with. An AppImage reports that it
  does not update in place and points at the download page;
- `latest.json` keeps `version`, `tag` (`v` plus the version) and, per file, `name`,
  `size`, `sha256` and `signature`;
- the release carries `SIGNATURES`, one `name<TAB>base64` line per package, and
  the mirror only folds a signature in for a file it names.

The operating system check stays as a second layer: the program in the macOS zip
must be signed with the same Developer ID team as the copy it replaces, and a
Windows installer that is signed must have the same subject as a signed running
copy. An unsigned Windows installer is accepted on the strength of the update
signature alone, which is what lets Windows update without a code-signing
certificate.

Only a user-owned installation replaces its own files (an app bundle in a writable folder,
the per-user Windows installer, a self-managed portable ZIP, a Linux `install.sh` prefix). On Windows, custom
directories are recognised from the application's per-user uninstall registration
and still require the uninstaller and write access. The helper passes that exact
directory to the installer. A dpkg- or rpm-registered `/usr/bin/motty` selects the
signed DEB or RPM for the installed architecture. After checksum and
release-signature checks, Motty quits and its unprivileged helper requests
administrator authorization via `pkexec /usr/bin/motty install-deb` or
`install-rpm`. The privileged entrypoint copies the user-owned package to a
private root-owned directory and verifies the copy against the embedded release
key before invoking `dpkg --install` or `rpm --upgrade --nosignature`
(release RPMs are verified by the embedded minisign key rather than OpenPGP
signatures, while header and payload digests remain checked). The helper starts Motty
again as the original user, even after authorization is cancelled or installation
fails. Failed attempts keep the downloaded package for a checked retry. This does
not make the package managers transactional: a failure during package unpacking
or maintainer scripts may require repair with the system package manager. Missing
Polkit, unregistered system installs, Snap, Flatpak, and all-users Windows
installations use the manual update path.
An unregistered writable Windows copy with a writable `motty-data` marker selects
the signed portable ZIP. The updater extracts and checks its executable before
the helper replaces `motty.exe` and the `conpty` runtime folder; the data folder,
vault key and every other file are untouched.
Scoop's version directories remain externally managed and use `scoop update motty`.

The replacement is made by a helper that outlives the app and waits for the
desktop process to exit. On Windows, stdio MCP servers may still be using the
installed executable. The helper first renames that image into a private backup
directory on the installation's volume, then runs the installer at the original
path. Existing MCP connections continue on the retired image; later launches use
the new version. A failed installation restores the previous executable (not a
transactional rollback of every installer change). Retired images still held by
processes are left in place and cleaned on a later successful update.

On macOS the helper is a copy of the whole bundle,
not of the executable: a Developer ID signature covers the bundle's `Info.plist`,
and the executable on its own no longer verifies, so the system kills it as it
starts (exit 137, `amfid` logs `Code=-420`) and nothing is replaced. The app
watches the helper for a moment after starting it and, if it dies at once, shows
the failure instead of quitting. A development build signed with `--identifier`
alone does not bind the `Info.plist`, so it cannot show this failure.

## The package matrix

Every release carries the packages below for every platform and architecture:

| Platform | arm64 | amd64 |
| --- | --- | --- |
| macOS | `.dmg`, `.zip` | `.dmg`, `.zip` |
| Windows | `.exe` installer, portable `.zip` | `.exe` installer, portable `.zip` |
| Linux | `.deb`, `.rpm`, `.tar.gz`, `.AppImage` | `.deb`, `.rpm`, `.tar.gz`, `.AppImage` |

The macOS `.zip` holds the same signed bundle; it is what the
in-app updater downloads, so a release without it would leave macOS unable to
update in place. `viva package` notarizes the bundle and staples its ticket
before the zip is written, so the app that comes out of the zip is accepted
without asking Apple, which is what the updater's Gatekeeper check needs on a
machine that is offline or cannot reach the notarization service; the `.dmg` is
notarized and stapled separately, because the system judges the image itself
when it is opened.

The Windows `.zip` is the portable copy, made by `tools/portablezip` from the same
signed program the installer carries: `motty.exe` beside the `conpty` runtime
folder and a `motty-data` folder, which is what switches Motty to keeping its data
next to itself (`internal/datadir`). The `conpty` folder is the Windows local
terminal's ConPTY pair; the installer carries the same tree.
Self-managed copies can update in place using this signed ZIP, without overwriting
their data. Scoop-managed copies must use `scoop update motty`; read-only or otherwise
unsupported copies download the signed package in the app and show where it was
saved. An AppImage keeps the download page, because the feed carries no AppImage.

The Linux AppImages prepend the AppImage type 2 runtime to the SquashFS image.
The runtime is not built by Viva: `tools/release.sh` downloads the prebuilt ELF
for each architecture from the AppImage project's continuous release
(`AppImage/type2-runtime`) and refuses it unless its SHA-256 matches the pin at
the top of the script. Update the pin when the upstream continuous release
changes.

A signed release also carries `SIGNATURES`, the minisign signature of every
package. That is 22 release assets: the packages above, the two PKGBUILD and
.SRCINFO files for each Linux architecture, `SHA256SUMS` and `SIGNATURES`.

`tools/release.sh` refuses to upload when one of those is missing, so a run with
a broken makensis stops instead of publishing a release with a hole in it. The
installers are built on Linux; makensis on Apple Silicon crashes (NSIS issue
#1333), which is why `--platforms windows` on a Mac only warns.

## What has been checked

The macOS signing, notarization and stapling were run for real, with a Developer ID
and Apple's notary service, on a throwaway app: Gatekeeper reports *Notarized
Developer ID* for both the `.dmg` and the stapled `.app`. The Windows signing was run
for real with `osslsigncode` and a self-signed certificate, including the
installer and a DigiCert timestamp, and the signed installer installed. Not run: the
workflow itself on GitHub, the import of a `.p12` for a certificate Apple trusts,
`signtool`, and a certificate from a Windows certificate authority.

The AppImage packaging was checked on Ubuntu 22.04 x86_64: squashfs-tools'
`unsquashfs -ll -o OFFSET` and the type 2 runtime's own `--appimage-extract`
read a Motty AppImage built by `viva package --format appimage`, and a fixture
AppImage ran through the FUSE runtime with `APPIMAGE` and `APPDIR` set. Not run:
the Motty window started from an AppImage, arm64 execution and desktop
integration (appimaged/AppImageLauncher).

The update signature was checked against a real build: `tools/release.sh
--platforms linux` signed a release directory with the key, `tools/updatesign
verify` accepted every package, and a changed byte, another version and another
file name were each refused. Not run: the signing step on GitHub's runners, a
Windows installation replacing itself in place, and the update dialog against a
signed feed.
