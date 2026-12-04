# Installing Phlox-GW

Phlox-GW is distributed as a self-contained executable. It does not require Go, Node.js,
or a configuration file at runtime.

## Supported Installation Targets

| Operating system | Architecture | Release asset |
| --- | --- | --- |
| macOS | Apple silicon (ARM64) | `phlox-gw-darwin-arm64` |
| Linux | x86-64 | `phlox-gw-linux-amd64` |
| Linux | ARM64 | `phlox-gw-linux-arm64` |
| Windows | x86-64 | `phlox-gw-windows-amd64.exe` |
| Windows | ARM64 | `phlox-gw-windows-arm64.exe` |

The shell installer, `install.sh`, supports macOS, Linux, and Windows Subsystem for Linux
(WSL). The PowerShell installer, `install.ps1`, supports native Windows on x86-64 and
ARM64, with Windows PowerShell 5.1 or PowerShell 7. Intel Macs are not supported
because Phlox-GW does not currently publish a macOS AMD64 binary.

Each release from v0.3.0 is also published as a Linux container image for x86-64 and
ARM64, with a Helm chart for Kubernetes. See
[Running Phlox-GW In Containers](CONTAINERS.md).

## Recommended Installation

### macOS, Linux, and WSL

Install the latest stable release into `$HOME/.local/bin`:

```bash
curl --proto '=https' --tlsv1.2 -fsSL \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh |
  sh
```

The installer:

1. Detects the operating system and architecture.
2. Downloads the matching raw binary and `checksums.txt` from the latest stable GitHub
   Release.
3. Verifies the binary's SHA-256 checksum.
4. Installs it atomically as `$HOME/.local/bin/phlox-gw`.
5. Runs only `phlox-gw --version` to verify the installed executable.

It does not use `sudo`, modify `PATH`, create Phlox-GW application data, or start the
gateway. If `$HOME/.local/bin` is not already in `PATH`, the installer prints the exact
installed path and leaves shell configuration unchanged.

### Native Windows

Install the latest stable release from PowerShell:

```powershell
irm https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.ps1 | iex
```

The installer:

1. Detects the computer's CPU architecture, including on Windows ARM64 where Windows
   PowerShell itself runs emulated.
2. Downloads the matching raw binary and `checksums.txt` from the latest stable GitHub
   Release.
3. Verifies the binary's SHA-256 checksum, requiring exactly one matching entry.
4. Runs the downloaded binary's `--version` check before anything is replaced.
5. Installs it as `%LocalAppData%\Programs\Phlox-GW\phlox-gw.exe`.
6. Adds that directory to your user `PATH`. Open a new terminal to use `phlox-gw`.

It needs no administrator rights, installs no Windows service, creates no Phlox-GW
application data, and does not start the gateway. A failed download or check never
replaces a working copy.

`irm ... | iex` reads the script into memory and runs it, so the PowerShell execution
policy, which governs script files, does not apply.

| | Installs to | `PATH` |
| --- | --- | --- |
| macOS, Linux, WSL | `$HOME/.local/bin/phlox-gw` | Left alone. The installer says what to add if the directory is not on it. |
| Windows | `%LocalAppData%\Programs\Phlox-GW\phlox-gw.exe` | Added to your user `PATH`. Open a new terminal to use it. |

## Inspect the Installer Before Running

Piping a script directly to a shell is convenient, but some users and organizations
require review before execution. Download and inspect the same installer first:

```bash
curl --proto '=https' --tlsv1.2 -fsSLo install-phlox-gw.sh \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh

less install-phlox-gw.sh
sh install-phlox-gw.sh
```

On Windows, download the script to a file, read it, and run the saved copy:

```powershell
Invoke-WebRequest -UseBasicParsing https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.ps1 -OutFile install-phlox-gw.ps1
Get-Content install-phlox-gw.ps1
powershell -ExecutionPolicy Bypass -File .\install-phlox-gw.ps1
```

## Installation Options

### macOS, Linux, and WSL

Install a specific release:

```bash
curl --proto '=https' --tlsv1.2 -fsSL \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh |
  PHLOX_GW_VERSION=v0.3.0 sh
```

Choose another user-writable directory:

```bash
curl --proto '=https' --tlsv1.2 -fsSL \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh |
  PHLOX_GW_INSTALL_DIR="$HOME/bin" sh
```

The equivalent command-line options are useful with a downloaded installer:

```bash
sh install-phlox-gw.sh --version v0.3.0 --install-dir "$HOME/bin"
```

For a system-wide installation, inspect the script before deliberately granting elevated
permissions:

```bash
curl --proto '=https' --tlsv1.2 -fsSLo install-phlox-gw.sh \
  https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.sh

less install-phlox-gw.sh
sudo sh install-phlox-gw.sh --install-dir /usr/local/bin
```

Never pipe the network response directly into `sudo sh`.

### Native Windows

Settings can be given as environment variables, which is what the piped form uses, or as
parameters when the script is run from a file or a script block:

| Environment variable | Parameter | Purpose |
| --- | --- | --- |
| `PHLOX_GW_VERSION` | `-Version` | A release tag such as `v0.3.0`. Defaults to the latest stable release. |
| `PHLOX_GW_INSTALL_DIR` | `-InstallDir` | An absolute installation directory. Defaults to `%LocalAppData%\Programs\Phlox-GW`. |
| `PHLOX_GW_NO_PATH_UPDATE` | `-NoPathUpdate` | Leave the user `PATH` alone. |
| `PHLOX_GW_ARCH` | `-Architecture` | `amd64` or `arm64`, if detecting the CPU fails. |
| `PHLOX_GW_REPOSITORY` | `-Repository` | `owner/repository`, to install from a fork's releases. |

Install a specific release:

```powershell
$env:PHLOX_GW_VERSION = 'v0.3.0'; irm https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.ps1 | iex
```

Pass parameters without saving the script:

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/robert-mcdermott/phlox-gw/main/install.ps1))) -Version v0.3.0 -InstallDir "$HOME\bin" -NoPathUpdate
```

Administrator privileges are not required for a directory owned by the current user. If
organizational policy requires a system-wide directory, open an elevated PowerShell
session deliberately, pass that directory as `-InstallDir`, and add it to the machine
`PATH` yourself: the installer only ever changes the user `PATH`.

## First Run

Without configuration, Phlox-GW uses SQLite, listens on `127.0.0.1:8080`, and stores its
database in the current working directory. Use a dedicated directory for a local
evaluation:

### macOS, Linux, and WSL

```bash
mkdir -p "$HOME/.local/share/phlox-gw"
cd "$HOME/.local/share/phlox-gw"
phlox-gw
```

### Native Windows

The following example keeps application data separate from the installed executable. Run
it in a terminal opened after the installer finished, so `phlox-gw` is on `PATH`:

```powershell
$DataDir = Join-Path $env:LOCALAPPDATA "Phlox-GW"
New-Item -ItemType Directory -Force -Path $DataDir | Out-Null
Set-Location $DataDir

phlox-gw
```

Open `http://127.0.0.1:8080` after the gateway starts.

The first start prints a one-time administrator password. Before shared or production
use, configure a persistent `PHLOX_GW_DATA_DIR` and a stable high-entropy
`PHLOX_GW_SESSION_SECRET`; see the [production run instructions](../README.md#production-oriented-run).

## Manual Downloads

Direct binary links remain available in the [README](../README.md#manual-downloads) and on
the [GitHub Releases page](https://github.com/robert-mcdermott/phlox-gw/releases). Manual
installation is appropriate when organizational policy prohibits running remote
installer scripts.

Release binaries are not code-signed for Windows or notarized for macOS. Windows
SmartScreen or macOS Gatekeeper may therefore require confirmation under your
organization's security policy. Build from source if that is not permitted in your
environment. Where a binary came from can still be checked; see
[Checksum And Provenance Scope](#checksum-and-provenance-scope).

## Checksum And Provenance Scope

Both installers verify the binary against `checksums.txt` from the same GitHub Release.
This detects corruption, incomplete downloads, and a binary that does not match the
published manifest. It does not protect against an attacker who can replace both the
release asset and its checksum or alter the installer source.

Releases after v0.3.0 also carry a build provenance attestation for every binary. It is
made by the release workflow, signed without a stored key, and held by GitHub apart from
the release's files, so replacing a release asset and its checksum does not produce a
binary that verifies. With the [GitHub CLI](https://cli.github.com/), check a downloaded
binary before running it:

```bash
gh attestation verify phlox-gw-linux-amd64 --repo robert-mcdermott/phlox-gw
```

The command succeeds only if that exact file was built by a workflow in this repository,
and it prints the source commit and workflow run. Add
`--signer-workflow robert-mcdermott/phlox-gw/.github/workflows/release.yml` to require
the release workflow specifically. The installers do not run this check, because it needs
the GitHub CLI; they verify the checksum only. v0.3.0 and earlier have no attestations.

The container image and Helm chart are signed as well; see
[Verifying The Image And Chart](CONTAINERS.md#verifying-the-image-and-chart).

## Upgrading

Running either installer again installs the latest release over the current one. Neither
stops or restarts a running gateway, and neither modifies application data.

On macOS, Linux, and WSL the executable is replaced atomically. On Windows a running
program cannot be overwritten, so the installer renames the running executable aside and
puts the new one in its place: the running gateway carries on with the old version until
you restart it, and the next install removes the leftover file.

Before an upgrade:

1. Read the target release notes.
2. Back up the SQLite or Postgres database.
3. Stop the service if Phlox-GW is service-managed.
4. Install the intended version by setting `PHLOX_GW_VERSION` for either installer.
5. Confirm the executable's `--version`, then restart the service and check `/health` and
   `/ready`.

Do not downgrade a database unless the target release explicitly documents that path.
