# Phlox-GW Release Guide

This guide defines how Phlox-GW versions, binaries, tags, and GitHub Releases are
produced. It covers the manual process available today and the recommended tag-triggered
GitHub Actions process for future releases.

GitHub Releases are based on Git tags. Each Phlox-GW release publishes five compiled
binaries plus a SHA-256 checksum manifest. GitHub also generates source ZIP and tar
archives automatically; those source archives are not substitutes for the platform
binaries. The release workflow also publishes a container image and the Helm chart to the
GitHub Container Registry, signs both, and records build provenance for the image and the
binaries.

Authoritative GitHub references:

- [About GitHub Releases](https://docs.github.com/en/repositories/releasing-projects-on-github/about-releases)
- [Creating and managing releases](https://docs.github.com/en/repositories/releasing-projects-on-github/managing-releases-in-a-repository)
- [`gh release create`](https://cli.github.com/manual/gh_release_create)

## Release Contents

The repository-root `VERSION` file is the product-version source of truth. A release tag
must match it exactly, including the leading `v`, for example `v0.1.0`.

Each release contains:

| Asset | Platform |
| --- | --- |
| `phlox-gw-darwin-arm64` | macOS on Apple silicon |
| `phlox-gw-linux-amd64` | Linux x86-64 |
| `phlox-gw-linux-arm64` | Linux ARM64 |
| `phlox-gw-windows-amd64.exe` | Windows x86-64 |
| `phlox-gw-windows-arm64.exe` | Windows ARM64 |
| `checksums.txt` | SHA-256 hashes for all five binaries |

The asset names are a public compatibility contract for `install.sh`, `install.ps1`, the
README, and the product website. Update and test all of these consumers before changing a
filename.

The repository-root `install.sh` and `install.ps1` are the stable bootstrap installers for
macOS/Linux and Windows. They are not release assets: each selects one of the raw binaries
above, verifies it against the release checksum manifest, and installs it under the
canonical name `phlox-gw` or `phlox-gw.exe`. Because users run them from `main`, a change
to either installer takes effect as soon as it merges, for every published release.

The binaries are not code-signed for Windows or notarized for macOS. Users downloading
raw macOS or Linux binaries may need to make them executable with `chmod +x`.

### Signatures And Provenance

The release workflow produces evidence of where each artifact came from. None of it uses
a stored signing key, so there is no key to create, protect, or rotate: the job obtains a
short-lived certificate that names this repository's release workflow and the release
tag, and each signature is recorded in a public transparency log.

| Artifact | Evidence | Verified with |
| --- | --- | --- |
| Container image | Signature and build provenance attestation | `cosign verify`, `gh attestation verify` |
| Helm chart | Signature | `cosign verify` |
| Five binaries | Build provenance attestation | `gh attestation verify` |

Everything is bound to an artifact's digest, so it stays valid when the `latest` image tag
is later pointed at the same image. The commands users run are in
[Verifying The Image And Chart](CONTAINERS.md#verifying-the-image-and-chart) and
[Checksum And Provenance Scope](INSTALLING.md#checksum-and-provenance-scope). Only the
release workflow can produce this evidence; artifacts built by hand through Path A have
none.

## Common Preconditions

Complete these steps regardless of which publishing path is used:

1. Merge the intended release changes into `main`.
2. Confirm all required GitHub Actions jobs pass on the exact release commit.
3. Update `VERSION` in a reviewed commit if the release version is changing. In
   `deploy/helm/phlox-gw/Chart.yaml`, set `appVersion` to the same value and `version` to
   that value without the leading `v`: for `v0.4.0`, `appVersion: "v0.4.0"` and
   `version: 0.4.0`. CI and the release workflow fail if either differs.
4. Confirm the Go toolchain matches the exact version declared by `go.mod`.
5. Complete the release-candidate checklist in `docs/RELEASE_PREFLIGHT.md`.
6. Run `sh -n install.sh`, `bash -n scripts/test-install.sh`, and
   `scripts/test-install.sh`. The Windows installer is exercised by the
   `Installer (windows-*)` CI jobs, which install from the published releases.
7. Prepare release notes using the checklist below.

Do not release from a worktree with tracked or untracked changes. The release build script
marks tracked changes as `-dirty`, but a separate status check is still required to catch
untracked files:

```bash
git status --porcelain
```

The command must print nothing.

## Path A: Manual Build And Publication

Use this process as a documented emergency fallback when the tag-triggered release
workflow is unavailable. Because that workflow is installed, pushing the
tag creates the draft release automatically; do not also create a manual release for that
tag. A manual release has no container image, published chart, signatures, or provenance
attestations, because only the workflow can produce them. Say so in its release notes.

### 1. Prepare A Clean Release Checkout

```bash
git switch main
git pull --ff-only
git status --porcelain

VERSION="$(tr -d '[:space:]' < VERSION)"
echo "$VERSION"
```

Confirm the status output is empty and the version is the intended semantic version.

### 2. Run Final Quality Checks

```bash
go version
go test ./...
go test -race ./...
go vet ./...
go run golang.org/x/vuln/cmd/govulncheck@v1.6.0 ./...

npm run build --prefix frontend
git diff --exit-code -- frontend/dist
```

The vulnerability scan must report zero vulnerabilities affecting called code. The
frontend build must leave the checked-in `frontend/dist` assets unchanged.

### 3. Create The Local Release Tag

Use a signed tag when signing is configured:

```bash
git tag -s "$VERSION" -m "Phlox-GW $VERSION"
```

Otherwise, create an annotated tag:

```bash
git tag -a "$VERSION" -m "Phlox-GW $VERSION"
```

Do not push the tag until the build and local verification succeed. If a problem is found
before the tag is pushed, correct the release commit and recreate the local tag at the new
commit.

### 4. Build And Verify The Assets

```bash
scripts/build-release.sh --clean
```

On Windows PowerShell, use:

```powershell
scripts\build-release.ps1 -Clean
```

On macOS, verify all generated checksums:

```bash
cd dist
shasum -a 256 -c checksums.txt
cd ..
```

On Linux:

```bash
cd dist
sha256sum --check checksums.txt
cd ..
```

Run the native artifact and inspect the embedded identity:

```bash
./dist/phlox-gw-darwin-arm64 --version
```

The output must contain the intended version and release commit, and must not contain a
`-dirty` suffix. Smoke-test other artifacts on their target operating systems when those
systems are available.

### 5. Push The Tag

```bash
git push origin "$VERSION"
```

Confirm the pushed tag resolves to the same commit that produced the assets.

### 6. Create A Draft GitHub Release

Through the GitHub web interface:

1. Open the repository's **Releases** page and select **Draft a new release**.
2. Choose the existing tag matching `VERSION`.
3. Set the title to `Phlox-GW <version>`.
4. Generate or enter release notes, then add the required operational details below.
5. Upload all five binaries and `checksums.txt`.
6. Save the release as a draft. Do not publish it yet.

Alternatively, authenticate GitHub CLI and create the draft from the repository root:

```bash
gh auth status

gh release create "$VERSION" \
  dist/phlox-gw-darwin-arm64 \
  dist/phlox-gw-linux-amd64 \
  dist/phlox-gw-linux-arm64 \
  dist/phlox-gw-windows-amd64.exe \
  dist/phlox-gw-windows-arm64.exe \
  dist/checksums.txt \
  --verify-tag \
  --draft \
  --title "Phlox-GW $VERSION" \
  --generate-notes
```

If `gh auth status` reports an expired or missing credential, run `gh auth login` before
continuing. `--verify-tag` ensures the CLI refuses to create the release unless the tag is
already present on GitHub.

### 7. Verify The Draft Assets

Download the draft assets to a new directory and verify them rather than relying only on
the original local files:

```bash
CHECK_DIR="$(mktemp -d)"
gh release download "$VERSION" --dir "$CHECK_DIR"

cd "$CHECK_DIR"
shasum -a 256 -c checksums.txt
cd -
```

On Linux use `sha256sum --check checksums.txt`. Confirm all six expected assets are
present, run the downloaded native binary with `--version`, and review the rendered
release notes and download links.

### 8. Publish

Publish from the GitHub web interface after review, or use:

```bash
gh release edit "$VERSION" --draft=false --latest
```

After publication, repeat the download and checksum verification against the public
release. Then update the product website to link to:

```text
https://github.com/robert-mcdermott/phlox-gw/releases/latest
```

Version-specific assets use this URL form:

```text
https://github.com/robert-mcdermott/phlox-gw/releases/download/v0.1.0/phlox-gw-darwin-arm64
```

## Path B: Tag-Triggered GitHub Actions Draft

This is the recommended steady-state process. A maintainer pushes an approved version tag;
GitHub Actions validates the tagged source, builds and verifies all assets, and creates a
**draft** GitHub Release. A human release manager still reviews and publishes the draft.

The workflow deliberately does not publish automatically. This preserves a review point
for release notes, platform smoke-test results, checksums, known limitations, and download
links.

### Operator Process

1. Merge the release commit to `main` and wait for all required CI checks to pass.
2. Confirm `VERSION`, `go.mod`, and the release notes are correct.
3. Create a signed or annotated tag whose name exactly matches `VERSION`.
4. Push only that tag.
5. Watch the **Release** workflow and investigate any failed validation.
6. Open the draft release created by the workflow.
7. Complete the release notes and target-platform smoke tests.
8. Download and verify the draft assets.
9. Publish the draft explicitly.
10. Verify the public downloads and update the product website.

The operator commands are:

```bash
git switch main
git pull --ff-only
test -z "$(git status --porcelain)"

VERSION="$(tr -d '[:space:]' < VERSION)"
git tag -s "$VERSION" -m "Phlox-GW $VERSION"  # use -a if signing is unavailable
git push origin "$VERSION"
```

### The Release Workflow

The workflow is installed at
[`.github/workflows/release.yml`](../.github/workflows/release.yml). It runs only when a
tag matching `v*` is pushed, and it performs these steps in order:

1. Confirms the tag name equals `VERSION` and the resolved Go toolchain equals `go.mod`.
2. Repeats every CI quality gate against the tagged source: formatting, frontend
   source/dist parity, `go vet`, the test suite, the race detector, and the pinned
   `govulncheck` scan.
3. Builds all release targets with `scripts/build-release.sh --skip-frontend --clean`.
4. Verifies `checksums.txt` and confirms the native binary reports the tag and is not
   marked `-dirty`.
5. Builds the container image for `linux/amd64` and `linux/arm64`, pushes it to
   `ghcr.io/robert-mcdermott/phlox-gw:<tag>`, and runs `scripts/test-container.sh` against
   the pushed image, pulled by digest.
6. Packages the Helm chart, pushes it to
   `oci://ghcr.io/robert-mcdermott/charts/phlox-gw` under the version without the leading
   `v`, and reads it back from the registry.
7. Signs the image and the chart by digest with Cosign.
8. Records build provenance attestations for the image and for the five binaries listed
   in `checksums.txt`.
9. Verifies the signatures and attestations with the commands the documentation gives
   users. If any of them fails, no draft is created.
10. Creates a **draft** GitHub Release with the five binaries, `checksums.txt`, and
    generated notes.

The versioned image tag and the chart version are public as soon as the tag is pushed,
before the draft is reviewed. The `latest` image tag is different:
`.github/workflows/image-latest.yml` moves it only when the release is published, and
never for a prerelease. If a draft is abandoned, delete its versioned image and its chart
version from the packages' pages on GitHub.

The chart is a separate package from the image, named `charts/phlox-gw`. The first release
that publishes it creates that package, and GitHub may create it as private. After that
release's workflow finishes, open the package's settings, confirm its visibility is
public, and confirm it is linked to this repository. Until it is public,
`helm install oci://...` fails for everyone but the owner. This is needed once.

Signing changes what a rerun does. Rerunning the workflow for the same tag builds the
image again, which gives it a new digest, and signs that one. The earlier image keeps its
signature but no tag points at it, so nothing more needs doing.

Steps 6 onward cannot be tested without pushing a tag. Before the first stable release
that includes a change to those steps, release a prerelease such as `v0.4.0-rc.1`, with
`VERSION` and the chart set to it, and confirm the workflow completes; see the end of
this guide for prerelease handling.

Only the release job holds `contents: write`, `packages: write`, `id-token: write`, and
`attestations: write`. Keep the pinned `govulncheck` version in the release workflow and
in `ci.yml` identical; Dependabot proposes GitHub Actions and Go module updates weekly
through `.github/dependabot.yml`.

If the final release-creation command partially succeeds, inspect the existing draft and
upload any missing assets or delete the incomplete draft before rerunning. Do not delete,
move, or recreate a tag after a release has been published.

## Release Notes Checklist

Before tagging, move the entries under `Unreleased` in [`CHANGELOG.md`](../CHANGELOG.md)
into a section for the new version with its release date, and update the comparison links
at the bottom of the file. The changelog's upgrade notes are the source for the release
notes.

Generated release notes are only a starting point. Every public Phlox-GW release should
also state:

- Release highlights and important fixes.
- Supported operating systems and architectures.
- Installation and `--version` examples.
- The recommended macOS/Linux installer command and a link to manual downloads.
- The first-run random administrator password and mandatory rotation behavior.
- Upgrade steps and the instruction to back up SQLite or Postgres first.
- Whether database schema changes are backward compatible.
- TLS termination expectations.
- How the provider credential encryption key is created, and that it must be backed up
  separately from the database.
- Whether macOS and Windows binaries are code-signed or notarized.
- How to verify the image and chart signatures and the binaries' provenance attestations,
  with the version filled into the commands.
- Known limitations and deferred release blockers.
- How to verify the downloaded binaries with `checksums.txt`.
- Links to the operator, provider, API-usage, and security documentation.

## Post-Release Verification

After publication:

1. Confirm the release is marked **Latest** unless it is intentionally a prerelease.
2. Confirm the tag resolves to the approved release commit.
3. Download every public asset and verify `checksums.txt`.
4. Smoke-test the native artifacts available to the release team.
5. Confirm the release page and product website links work without authentication.
6. Confirm the website does not link to a nonexistent platform or filename.
7. Use `install.sh --version <tag>` with a temporary installation directory on available
   macOS and Linux runners, then confirm the installed binary's `--version` output.
8. From a machine that is not signed in to the registry, run the `cosign verify` commands
   for the image and the chart and `gh attestation verify` for one downloaded binary, as
   written in the user documentation. Then confirm
   `helm show chart oci://ghcr.io/robert-mcdermott/charts/phlox-gw --version <version>`
   works without credentials.
9. Record the release URL and final validation evidence in
   `docs/RELEASE_PREFLIGHT.md`.
10. Announce the release only after these checks pass.

For a prerelease such as `v0.2.0-rc.1`, mark the GitHub Release as a prerelease and do not
make it the latest stable release.
