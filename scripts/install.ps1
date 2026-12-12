# wazgo one-command installer for Windows PowerShell / PowerShell 7+.
# Usage:
#   irm https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.ps1 | iex
# Optional local flags: -Version v0.1.0, -InstallDir <dir>, -NoPath, -NoProfile

[CmdletBinding()]
param(
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\wazgo'),
    [string]$Version = 'latest',
    [string]$Ref = 'main',
    [switch]$NoPath,
    [switch]$NoProfile
)

$ErrorActionPreference = 'Stop'
if (-not $PSBoundParameters.ContainsKey('Version') -and $env:WAZGO_VERSION) {
    $Version = $env:WAZGO_VERSION
}
if (-not $PSBoundParameters.ContainsKey('Ref') -and $env:WAZGO_REF) {
    $Ref = $env:WAZGO_REF
}

$arch = $null
$processorArchitecture = $env:PROCESSOR_ARCHITECTURE
if ($env:PROCESSOR_ARCHITEW6432) {
    $processorArchitecture = $env:PROCESSOR_ARCHITEW6432
}
switch ($processorArchitecture.ToUpperInvariant()) {
    'AMD64' { $arch = 'amd64' }
    'ARM64' { $arch = 'arm64' }
    default { throw "unsupported Windows architecture: $processorArchitecture" }
}

$asset = "wazgo_windows_$arch.zip"
if ($Version -eq 'latest') {
    $url = "https://github.com/meimingqi222/wazgo/releases/latest/download/$asset"
} else {
    $url = "https://github.com/meimingqi222/wazgo/releases/download/$Version/$asset"
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$exe = Join-Path $InstallDir 'wazgo.exe'
$tmp = Join-Path ([System.IO.Path]::GetTempPath()) ("wazgo-install-" + [System.Guid]::NewGuid().ToString('n'))
New-Item -ItemType Directory -Force -Path $tmp | Out-Null

try {
    $downloaded = $false
    $zip = Join-Path $tmp $asset
    try {
        Write-Host "Downloading $url"
        Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
        Expand-Archive -LiteralPath $zip -DestinationPath $tmp -Force
        $releaseExe = Join-Path $tmp 'wazgo.exe'
        if (Test-Path $releaseExe) {
            Copy-Item -LiteralPath $releaseExe -Destination $exe -Force
            $downloaded = $true
        }
    } catch {
        $downloaded = $false
    }

    if (-not $downloaded) {
        $goCommand = $null
        if (Get-Command go.exe -ErrorAction SilentlyContinue) {
            $goCommand = (Get-Command go.exe).Source
        } elseif (Get-Command go -ErrorAction SilentlyContinue) {
            $goCommand = (Get-Command go).Source
        }
        if (-not $goCommand) {
            throw "release asset is unavailable and Go is not installed; install Go or publish a release first"
        }
        Write-Host "Release asset unavailable; building with go install github.com/meimingqi222/wazgo@$Ref"
        & $goCommand install "github.com/meimingqi222/wazgo@$Ref"
        if ($LASTEXITCODE -ne 0) {
            throw 'go install failed'
        }
        $goPath = (& $goCommand env GOPATH | Select-Object -First 1)
        $builtExe = Join-Path $goPath 'bin\wazgo.exe'
        if (-not (Test-Path $builtExe)) {
            throw "go install did not produce $builtExe"
        }
        Copy-Item -LiteralPath $builtExe -Destination $exe -Force
    }

    & $exe session-id | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "installed binary failed to run: $exe"
    }

    if (-not $NoPath) {
        $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
        $parts = @()
        if ($userPath) {
            $parts = @($userPath -split ';' | Where-Object { $_ })
        }
        if ($parts -notcontains $InstallDir) {
            $newPath = (@($parts) + $InstallDir) -join ';'
            [Environment]::SetEnvironmentVariable('Path', $newPath, 'User')
        }
        if (($env:Path -split ';') -notcontains $InstallDir) {
            $env:Path = "$InstallDir;$env:Path"
        }
    }

    $profileUpdated = $false
    if (-not $NoProfile) {
        $profilePath = $PROFILE
        $profileDir = Split-Path -Parent $profilePath
        New-Item -ItemType Directory -Force -Path $profileDir | Out-Null
        $existing = ''
        if (Test-Path $profilePath) {
            $existing = Get-Content -LiteralPath $profilePath -Raw -ErrorAction SilentlyContinue
        }
        if (-not $existing -or $existing -notlike '*# >>> wazgo >>>*') {
            if ((Test-Path $profilePath) -and $existing) {
                $backup = "$profilePath.bak-wazgo-$(Get-Date -Format yyyyMMddHHmmss)"
                Copy-Item -LiteralPath $profilePath -Destination $backup
            }
            $block = @'

# >>> wazgo >>>
if (Get-Command wazgo -ErrorAction SilentlyContinue) {
    Invoke-Expression (& wazgo init powershell | Out-String)
}
# <<< wazgo <<<
'@
            Add-Content -LiteralPath $profilePath -Value $block -Encoding UTF8
            $profileUpdated = $true
        }
    }

    Write-Host "Installed wazgo to $exe"
    if ($profileUpdated) {
        Write-Host "PowerShell integration added to $PROFILE"
        Write-Host 'Restart pwsh, or run: . $PROFILE'
    } elseif (-not $NoProfile) {
        Write-Host 'PowerShell integration was already present.'
    } else {
        Write-Host 'Add this to your PowerShell profile: Invoke-Expression (& wazgo init powershell | Out-String)'
    }
} finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
