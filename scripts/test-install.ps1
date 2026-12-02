# Runs install.ps1 for real on a CI runner, as a user would, against the published
# releases: piped into Invoke-Expression, onto the user PATH, and upgrading under a
# running gateway. Not for your own machine: it changes the user PATH.
$ErrorActionPreference = 'Stop'
$ProgressPreference = 'SilentlyContinue'

if ($env:CI -ne 'true') {
    throw "This changes the user PATH, and is meant for CI's throwaway runners"
}

$script = Join-Path (Split-Path $PSScriptRoot -Parent) 'install.ps1'
$work = Join-Path ([IO.Path]::GetTempPath()) ('phlox-gw-install-check-' + [guid]::NewGuid())
New-Item -ItemType Directory -Path $work | Out-Null
$port = 18096
$oldRelease = 'v0.1.0'
$script:failures = 0
$server = $null

function Check([string]$What, [bool]$Passed) {
    if ($Passed) {
        Write-Host "ok    $What"
    } else {
        Write-Host "FAIL  $What"
        $script:failures++
    }
}

function Clear-Settings {
    foreach ($name in 'PHLOX_GW_VERSION', 'PHLOX_GW_INSTALL_DIR', 'PHLOX_GW_NO_PATH_UPDATE', 'PHLOX_GW_ARCH', 'PHLOX_GW_REPOSITORY') {
        Remove-Item "env:$name" -ErrorAction SilentlyContinue
    }
}

# As `irm ... | iex` does: the script's text, read into memory, never a script file.
function Install-PhloxGw {
    Get-Content -Raw -LiteralPath $script | Invoke-Expression
}

function Test-InstallFails {
    try {
        Install-PhloxGw
        return $false
    } catch {
        Write-Host "      (it said: $($_.Exception.Message))"
        return $true
    }
}

function Get-Health {
    (Invoke-WebRequest -UseBasicParsing "http://127.0.0.1:$port/health").Content
}

function Wait-Server {
    foreach ($i in 1..150) {
        try { Get-Health | Out-Null; return } catch { Start-Sleep -Milliseconds 200 }
    }
    throw 'The gateway did not start'
}

function Start-Server([string]$Executable) {
    $env:PHLOX_GW_ADDR = "127.0.0.1:$port"
    $env:PHLOX_GW_DATA_DIR = Join-Path $work 'data'
    try {
        Start-Process -FilePath $Executable -PassThru -NoNewWindow `
            -RedirectStandardOutput (Join-Path $work ('server.' + [guid]::NewGuid() + '.out')) `
            -RedirectStandardError (Join-Path $work ('server.' + [guid]::NewGuid() + '.err'))
    } finally {
        Remove-Item env:PHLOX_GW_ADDR, env:PHLOX_GW_DATA_DIR -ErrorAction SilentlyContinue
    }
}

# The CPU a Windows executable was built for, from its PE header:
# 0x8664 is x86-64 and 0xAA64 is ARM64.
function Get-PeMachine([string]$Path) {
    $bytes = [IO.File]::ReadAllBytes($Path)
    $header = [BitConverter]::ToInt32($bytes, 0x3C)
    return [int][BitConverter]::ToUInt16($bytes, $header + 4)
}

function Get-UserPath {
    $key = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
    try {
        return [string]$key.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
    } finally {
        $key.Close()
    }
}

$latestResponse = (Invoke-WebRequest -UseBasicParsing 'https://github.com/robert-mcdermott/phlox-gw/releases/latest').BaseResponse
$latestUrl = if ($latestResponse.PSObject.Properties['ResponseUri']) { $latestResponse.ResponseUri.AbsoluteUri } else { $latestResponse.RequestMessage.RequestUri.AbsoluteUri }
$latest = ($latestUrl -split '/')[-1]
Write-Host "PowerShell $($PSVersionTable.PSVersion) on $([Environment]::OSVersion.VersionString)"
Write-Host "the latest release is $latest"
if ($latest -notmatch '^v[0-9]+\.[0-9]+\.[0-9]+') {
    throw "Could not work out the latest release from $latestUrl"
}
$expectedArch = 'amd64'
$expectedMachine = 0x8664
if ([Environment]::GetEnvironmentVariable('PROCESSOR_ARCHITECTURE', 'Machine') -eq 'ARM64') {
    $expectedArch = 'arm64'
    $expectedMachine = 0xAA64
}

try {
    Write-Host '--- the parts that need no download'
    . $script
    Check 'a bare version number gets its v' ((Resolve-PhloxGwVersion '0.2.0') -eq 'v0.2.0')
    Check 'a tag is kept as it is' ((Resolve-PhloxGwVersion 'v0.3.0-rc.1') -eq 'v0.3.0-rc.1')
    Check 'latest is kept as it is' ((Resolve-PhloxGwVersion 'latest') -eq 'latest')
    $rejected = $false
    try { Resolve-PhloxGwVersion 'v1.2' | Out-Null } catch { $rejected = $true }
    Check 'a malformed version is rejected' $rejected
    $rejected = $false
    try { Resolve-PhloxGwVersion 'v1.2.3/../../x' | Out-Null } catch { $rejected = $true }
    Check 'a version with path characters is rejected' $rejected
    Check 'amd64 picks the x86-64 file' ((Get-PhloxGwAsset -Architecture 'AMD64') -eq 'phlox-gw-windows-amd64.exe')
    Check 'x64 picks the x86-64 file' ((Get-PhloxGwAsset -Architecture 'x64') -eq 'phlox-gw-windows-amd64.exe')
    Check 'arm64 picks the ARM64 file' ((Get-PhloxGwAsset -Architecture 'ARM64') -eq 'phlox-gw-windows-arm64.exe')
    $rejected = $false
    try { Get-PhloxGwAsset -Architecture 'x86' | Out-Null } catch { $rejected = $true }
    Check 'a 32-bit architecture is rejected' $rejected
    Check "this computer is detected as $expectedArch" ((Get-PhloxGwArchitecture) -eq $expectedArch)

    $manifest = Join-Path $work 'checksums.txt'
    $hashA = 'a' * 64
    $hashB = 'B' * 64
    Set-Content -LiteralPath $manifest -Value @(
        "$hashA  phlox-gw-windows-amd64.exe",
        "$hashB *phlox-gw-windows-arm64.exe",
        "$hashA  phlox-gw-linux-amd64"
    )
    Check 'a checksum is read from the manifest' ((Get-PhloxGwExpectedChecksum -ManifestPath $manifest -Asset 'phlox-gw-windows-amd64.exe') -eq $hashA)
    Check 'a binary-mode entry is read, in lower case' ((Get-PhloxGwExpectedChecksum -ManifestPath $manifest -Asset 'phlox-gw-windows-arm64.exe') -eq $hashB.ToLowerInvariant())
    $rejected = $false
    try { Get-PhloxGwExpectedChecksum -ManifestPath $manifest -Asset 'phlox-gw-darwin-arm64' | Out-Null } catch { $rejected = $true }
    Check 'a missing entry is rejected' $rejected
    Add-Content -LiteralPath $manifest -Value "$hashB  phlox-gw-windows-amd64.exe"
    $rejected = $false
    try { Get-PhloxGwExpectedChecksum -ManifestPath $manifest -Asset 'phlox-gw-windows-amd64.exe' | Out-Null } catch { $rejected = $true }
    Check 'a duplicated entry is rejected' $rejected
    $sample = Join-Path $work 'sample.txt'
    [IO.File]::WriteAllText($sample, 'abc')
    Check 'a file hash is SHA-256 in lower case' ((Get-PhloxGwFileHash -Path $sample) -eq 'ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad')

    Write-Host '--- piped into Invoke-Expression, with nothing set'
    Clear-Settings
    Install-PhloxGw
    $installDir = Join-Path $env:LOCALAPPDATA 'Programs\Phlox-GW'
    $installed = Join-Path $installDir 'phlox-gw.exe'
    Check 'it is in Programs\Phlox-GW' (Test-Path -LiteralPath $installed)
    $version = (& $installed --version) -join ' '
    Check 'it is the latest release' ($version -like "phlox-gw $latest *")
    Check "it is the file for this CPU ($expectedArch)" ((Get-PeMachine $installed) -eq $expectedMachine)
    Check 'no staged or previous copy is left behind' (@(Get-ChildItem $installDir | Where-Object { $_.Name -match '^phlox-gw\.(staged|previous)\.' }).Count -eq 0)

    $userPath = Get-UserPath
    Check 'it is on the user PATH' ($userPath -like '*Programs\Phlox-GW*')
    Check 'this session can find it' ($null -ne (Get-Command phlox-gw -ErrorAction SilentlyContinue))
    $inNew = (& cmd /c "set `"PATH=$userPath;$env:SystemRoot\System32`" && phlox-gw --version") -join ' '
    Check 'a new terminal can find it' ($inNew -like "phlox-gw $latest *")
    $pathKey = [Microsoft.Win32.Registry]::CurrentUser.OpenSubKey('Environment')
    $kind = $pathKey.GetValueKind('Path')
    $pathKey.Close()
    Check 'the PATH keeps its kind' ($kind -eq [Microsoft.Win32.RegistryValueKind]::ExpandString -or $kind -eq [Microsoft.Win32.RegistryValueKind]::String)

    $before = $userPath
    Install-PhloxGw
    Check 'a second install adds nothing to the PATH' ($before -eq (Get-UserPath))

    Write-Host '--- a given release, then the latest, under a running gateway'
    $pinned = Join-Path $work 'pinned'
    $env:PHLOX_GW_INSTALL_DIR = $pinned
    $env:PHLOX_GW_NO_PATH_UPDATE = '1'
    $env:PHLOX_GW_VERSION = $oldRelease
    $before = Get-UserPath
    Install-PhloxGw
    $pinnedExe = Join-Path $pinned 'phlox-gw.exe'
    Check 'it installs the release it is asked for' (((& $pinnedExe --version) -join ' ') -like "phlox-gw $oldRelease *")
    Check 'it leaves the PATH alone when asked to' ($before -eq (Get-UserPath))

    $server = Start-Server $pinnedExe
    Wait-Server
    Check 'a gateway runs from it' ((Get-Health) -match ('"version":\s*"' + [regex]::Escape($oldRelease) + '"'))

    Remove-Item env:PHLOX_GW_VERSION
    Install-PhloxGw
    Check 'it replaces the running file' (((& $pinnedExe --version) -join ' ') -like "phlox-gw $latest *")
    Check 'the gateway goes on, with the old version' ((Get-Health) -match ('"version":\s*"' + [regex]::Escape($oldRelease) + '"'))
    Check 'the old file waits aside' (@(Get-ChildItem $pinned -Filter 'phlox-gw.previous.*.exe').Count -eq 1)
    Stop-Process -Id $server.Id -Force
    $server.WaitForExit()
    $server = $null
    Install-PhloxGw
    Check 'the next install clears it away' (@(Get-ChildItem $pinned -Filter 'phlox-gw.previous.*.exe').Count -eq 0)

    Write-Host '--- nothing replaces it, if what it is asked for is wrong'
    $env:PHLOX_GW_VERSION = 'v0.0.1'
    Check 'a release that does not exist fails' (Test-InstallFails)
    Check 'and what was there stays' (((& $pinnedExe --version) -join ' ') -like "phlox-gw $latest *")
    Check 'and no staged copy is left behind' (@(Get-ChildItem $pinned -Filter 'phlox-gw.staged.*.exe').Count -eq 0)
    $env:PHLOX_GW_VERSION = 'not-a-version'
    Check 'a malformed version fails' (Test-InstallFails)
    Remove-Item env:PHLOX_GW_VERSION
    $env:PHLOX_GW_ARCH = 'x86'
    Check 'an unsupported architecture fails' (Test-InstallFails)
    Remove-Item env:PHLOX_GW_ARCH
    $env:PHLOX_GW_INSTALL_DIR = 'relative\directory'
    Check 'a relative installation directory fails' (Test-InstallFails)
    Clear-Settings
} finally {
    if ($server) {
        Stop-Process -Id $server.Id -Force -ErrorAction SilentlyContinue
    }
    Clear-Settings
}

if ($script:failures -ne 0) {
    throw "$($script:failures) checks failed"
}
Write-Host "install.ps1 works, in PowerShell $($PSVersionTable.PSVersion)"
