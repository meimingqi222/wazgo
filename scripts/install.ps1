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

    # Generate the shell integration once at install time. Dot-sourcing this
    # file avoids launching the 40+ MB wazgo executable merely to print a
    # static init script every time PowerShell starts.
    $initScript = Join-Path $InstallDir 'wazgo-init.ps1'
    $initOutput = (& $exe init powershell --extract-dir $InstallDir | Out-String)
    if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($initOutput)) {
        throw "installed binary failed to generate PowerShell integration: $exe"
    }
    [System.IO.File]::WriteAllText($initScript, $initOutput, (New-Object System.Text.UTF8Encoding -ArgumentList $false))

    # Compile the PowerShell 7 predictor once during installation when possible.
    # Otherwise the first interactive pwsh shell pays the C# compiler cost and
    # the startup optimization looks ineffective exactly when users first test it.
    if ($PSVersionTable.PSVersion -ge [version]'7.2') {
        try {
            $predictorSourcePath = Join-Path $InstallDir 'wazgo-predictor.cs'
            if (Test-Path -LiteralPath $predictorSourcePath -PathType Leaf) {
                $predictorSourceBytes = [System.IO.File]::ReadAllBytes($predictorSourcePath)
                $sha256 = [System.Security.Cryptography.SHA256]::Create()
                $predictorHash = ([System.BitConverter]::ToString(
                    $sha256.ComputeHash($predictorSourceBytes))).Replace('-', '').Substring(0, 16)
                $sha256.Dispose()
                $cacheRoot = $env:LOCALAPPDATA
                if ([string]::IsNullOrWhiteSpace($cacheRoot)) {
                    $cacheRoot = [System.IO.Path]::GetTempPath()
                }
                $predictorCacheDir = Join-Path $cacheRoot 'wazgo\predictor'
                $predictorDll = Join-Path $predictorCacheDir "wazgo-predictor-$predictorHash.dll"
                if (-not (Test-Path -LiteralPath $predictorDll -PathType Leaf)) {
                    New-Item -ItemType Directory -Force -Path $predictorCacheDir | Out-Null
                    $temporaryDll = Join-Path $predictorCacheDir (
                        "wazgo-predictor-$predictorHash-$([Guid]::NewGuid().ToString('N')).dll")
                    $predictorRefs = @(
                        'System.Management.Automation',
                        'System.Collections',
                        'System.Console',
                        'System.Diagnostics.Process',
                        'System.Threading',
                        'System.Threading.Thread',
                        'System.ComponentModel.Primitives'
                    )
                    $predictorSource = [System.Text.Encoding]::UTF8.GetString($predictorSourceBytes)
                    Add-Type -TypeDefinition $predictorSource -ReferencedAssemblies $predictorRefs `
                        -OutputAssembly $temporaryDll -ErrorAction Stop
                    Move-Item -LiteralPath $temporaryDll -Destination $predictorDll -ErrorAction Stop
                }
            }
        } catch {
            # Shell startup retains its own compile-and-cache fallback.
        }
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

    $updatedProfiles = @()
    if (-not $NoProfile) {
        function Add-WazgoProfileBlock {
            param([string]$ProfilePath)
            if ([string]::IsNullOrWhiteSpace($ProfilePath)) {
                return $false
            }
            $profileDir = Split-Path -Parent $ProfilePath
            New-Item -ItemType Directory -Force -Path $profileDir | Out-Null
            $existing = ''
            if (Test-Path $ProfilePath) {
                $existing = Get-Content -LiteralPath $ProfilePath -Raw -ErrorAction SilentlyContinue
            }

            $escapedInitScript = $initScript.Replace("'", "''")
            $blockLines = @(
                '# >>> wazgo >>>',
                ('$wazgoInitScript = ' + "'" + $escapedInitScript + "'"),
                'if (Test-Path -LiteralPath $wazgoInitScript -PathType Leaf) {',
                '    . $wazgoInitScript',
                '} elseif (Get-Command wazgo -ErrorAction SilentlyContinue) {',
                '    Invoke-Expression (& wazgo init powershell | Out-String)',
                '}',
                '# <<< wazgo <<<'
            )
            $block = ($blockLines -join "`n")

            if ($existing -and $existing -like '*# >>> wazgo >>>*') {
                $backup = "$ProfilePath.bak-wazgo-$(Get-Date -Format yyyyMMddHHmmss)"
                Copy-Item -LiteralPath $ProfilePath -Destination $backup
                # Regex replacement treats $ sequences specially; doubling them
                # preserves the literal PowerShell variables in the profile.
                $replacement = $block.Replace('$', '$$')
                $updated = [regex]::Replace(
                    $existing,
                    '(?s)# >>> wazgo >>>.*?# <<< wazgo <<<',
                    $replacement)
                [System.IO.File]::WriteAllText($ProfilePath, $updated, (New-Object System.Text.UTF8Encoding -ArgumentList $false))
                return $true
            }

            if ((Test-Path $ProfilePath) -and $existing) {
                $backup = "$ProfilePath.bak-wazgo-$(Get-Date -Format yyyyMMddHHmmss)"
                Copy-Item -LiteralPath $ProfilePath -Destination $backup
            }
            Add-Content -LiteralPath $ProfilePath -Value ("`n" + $block + "`n") -Encoding UTF8
            return $true
        }

        $profilePaths = @()
        if ($PROFILE) {
            $profilePaths += $PROFILE
        }
        $documents = [Environment]::GetFolderPath('MyDocuments')
        if ($documents) {
            foreach ($candidate in @(
                (Join-Path $documents 'WindowsPowerShell\Microsoft.PowerShell_profile.ps1'),
                (Join-Path $documents 'PowerShell\Microsoft.PowerShell_profile.ps1')
            )) {
                if ($profilePaths -notcontains $candidate) {
                    $profilePaths += $candidate
                }
            }
        }
        foreach ($profilePath in $profilePaths) {
            if (Add-WazgoProfileBlock -ProfilePath $profilePath) {
                $updatedProfiles += $profilePath
            }
        }
    }

    Write-Host "Installed wazgo to $exe"
    if ($updatedProfiles.Count -gt 0) {
        Write-Host 'PowerShell integration added to:'
        foreach ($profilePath in $updatedProfiles) {
            Write-Host "  $profilePath"
        }
        Write-Host 'Restart powershell/pwsh, or reload the corresponding $PROFILE.'
    } elseif (-not $NoProfile) {
        Write-Host 'PowerShell integration was already present.'
    } else {
        Write-Host 'Add this to your PowerShell profile: Invoke-Expression (& wazgo init powershell | Out-String)'
    }
} finally {
    Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
}
