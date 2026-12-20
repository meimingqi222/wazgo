# wazgo one-command installer for Windows PowerShell / PowerShell 7+.
# Usage:
#   irm https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.ps1 | iex
# Optional local flags: -Version v0.1.0, -InstallDir <dir>, -Local, -SourceDir <dir>, -NoPath, -NoProfile

[CmdletBinding()]
param(
    [string]$InstallDir = (Join-Path $env:LOCALAPPDATA 'Programs\wazgo'),
    [string]$Version = 'latest',
    [string]$Ref = 'main',
    [switch]$Local,
    [string]$SourceDir = '',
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

function Stop-WazgoProcesses {
    param([string]$TargetExe)
    $normalizedTarget = ''
    if (-not [string]::IsNullOrWhiteSpace($TargetExe)) {
        try {
            $normalizedTarget = [System.IO.Path]::GetFullPath($TargetExe)
        } catch {
            $normalizedTarget = $TargetExe
        }
    }

    $procs = @(Get-Process -Name 'wazgo' -ErrorAction SilentlyContinue)
    if ($procs.Count -eq 0) {
        return
    }

    $toStop = @()
    foreach ($proc in $procs) {
        $procPath = $null
        try {
            $procPath = $proc.Path
        } catch {
            $procPath = $null
        }
        if ([string]::IsNullOrWhiteSpace($normalizedTarget) -or
                [string]::IsNullOrWhiteSpace($procPath) -or
                [string]::Equals([System.IO.Path]::GetFullPath($procPath), $normalizedTarget, [System.StringComparison]::OrdinalIgnoreCase)) {
            $toStop += $proc
        }
    }

    if ($toStop.Count -eq 0) {
        return
    }

    Write-Host ("Stopping {0} running wazgo background process(es)..." -f $toStop.Count)
    foreach ($proc in $toStop) {
        try {
            Stop-Process -Id $proc.Id -Force -ErrorAction SilentlyContinue
        } catch {
        }
    }
    foreach ($proc in $toStop) {
        try {
            if (-not $proc.HasExited) {
                [void]$proc.WaitForExit(3000)
            }
        } catch {
        }
    }
    Start-Sleep -Milliseconds 150
}

function Install-WazgoBinary {
    param(
        [string]$SourceExe,
        [string]$TargetExe
    )
    # Clean up any leftover .old files from earlier in-place upgrades.
    $targetDir = Split-Path -Parent $TargetExe
    Get-ChildItem -LiteralPath $targetDir -Filter 'wazgo.exe.old*' -File -ErrorAction SilentlyContinue | ForEach-Object {
        Remove-Item -LiteralPath $_.FullName -Force -ErrorAction SilentlyContinue
    }

    Stop-WazgoProcesses -TargetExe $TargetExe

    $lastError = $null
    for ($attempt = 1; $attempt -le 5; $attempt++) {
        try {
            Copy-Item -LiteralPath $SourceExe -Destination $TargetExe -Force -ErrorAction Stop
            return
        } catch {
            $lastError = $_
            Stop-WazgoProcesses -TargetExe $TargetExe
            Start-Sleep -Milliseconds (150 * $attempt)
        }
    }

    # Windows allows renaming a running executable even if another handle still
    # lingers briefly; move the old binary aside, place the new one, and try to
    # delete the old file opportunistically.
    if (Test-Path -LiteralPath $TargetExe -PathType Leaf) {
        $backupExe = "$TargetExe.old.$([Guid]::NewGuid().ToString('N').Substring(0, 8))"
        try {
            Move-Item -LiteralPath $TargetExe -Destination $backupExe -Force -ErrorAction Stop
            Copy-Item -LiteralPath $SourceExe -Destination $TargetExe -Force -ErrorAction Stop
            Remove-Item -LiteralPath $backupExe -Force -ErrorAction SilentlyContinue
            return
        } catch {
            $lastError = $_
        }
    }

    throw "failed to install $TargetExe (is another wazgo process locking the file?): $lastError"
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
    $stagedExe = Join-Path $tmp 'wazgo.exe'
    $prepared = $false

    if ($Local -or -not [string]::IsNullOrWhiteSpace($SourceDir)) {
        $repoDir = $SourceDir
        if ([string]::IsNullOrWhiteSpace($repoDir)) {
            if ($PSScriptRoot -and (Test-Path -LiteralPath (Join-Path (Split-Path -Parent $PSScriptRoot) 'go.mod') -PathType Leaf)) {
                $repoDir = Split-Path -Parent $PSScriptRoot
            } else {
                $repoDir = (Get-Location).Path
            }
        }
        $goCommand = (Get-Command go.exe, go -ErrorAction SilentlyContinue | Select-Object -First 1).Source
        if (-not $goCommand) {
            throw 'Go is required for -Local / -SourceDir installation'
        }
        Write-Host "Building wazgo from local source: $repoDir"
        Push-Location $repoDir
        try {
            & $goCommand build -trimpath -ldflags='-s -w' -o $stagedExe .
            if ($LASTEXITCODE -ne 0 -or -not (Test-Path -LiteralPath $stagedExe -PathType Leaf)) {
                throw 'local go build failed'
            }
            $prepared = $true
        } finally {
            Pop-Location
        }
    } else {
        $zip = Join-Path $tmp $asset
        try {
            Write-Host "Downloading $url"
            Invoke-WebRequest -Uri $url -OutFile $zip -UseBasicParsing
            Expand-Archive -LiteralPath $zip -DestinationPath $tmp -Force
            if (Test-Path -LiteralPath $stagedExe -PathType Leaf) {
                $prepared = $true
            }
        } catch {
            $prepared = $false
        }

        if (-not $prepared) {
            $goCommand = (Get-Command go.exe, go -ErrorAction SilentlyContinue | Select-Object -First 1).Source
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
            if (-not (Test-Path -LiteralPath $builtExe -PathType Leaf)) {
                throw "go install did not produce $builtExe"
            }
            Copy-Item -LiteralPath $builtExe -Destination $stagedExe -Force
            $prepared = $true
        }
    }

    Install-WazgoBinary -SourceExe $stagedExe -TargetExe $exe

    & $exe session-id | Out-Null
    if ($LASTEXITCODE -ne 0) {
        throw "installed binary failed to run: $exe"
    }

    # Generate the shell integration once at install time. Dot-sourcing this
    # file avoids launching the wazgo executable merely to print a static init
    # script every time PowerShell starts.
    $initScript = Join-Path $InstallDir 'wazgo-init.ps1'
    $initOutput = (& $exe init powershell --extract-dir $InstallDir | Out-String)
    if ($LASTEXITCODE -ne 0 -or [string]::IsNullOrWhiteSpace($initOutput)) {
        throw "installed binary failed to generate PowerShell integration: $exe"
    }
    # BOM ($true) so Windows PowerShell 5.1 decodes the file as UTF-8
    # instead of the legacy ANSI code page.
    [System.IO.File]::WriteAllText($initScript, $initOutput, (New-Object System.Text.UTF8Encoding -ArgumentList $true))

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
                # Prune stale predictor DLLs from older installations.
                Get-ChildItem -LiteralPath $predictorCacheDir -Filter 'wazgo-predictor-*.dll' -ErrorAction SilentlyContinue |
                    Where-Object { $_.FullName -ne $predictorDll } |
                    Remove-Item -Force -ErrorAction SilentlyContinue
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
                # Preserve legacy profiles: UTF-8 BOM, UTF-16 BOM, strict
                # BOM-less UTF-8, then fall back to the system ANSI code page.
                # Decoding ANSI bytes as UTF-8 here would silently replace
                # non-ASCII text with U+FFFD before the rewrite below.
                $profileBytes = [System.IO.File]::ReadAllBytes($ProfilePath)
                if ($profileBytes.Length -ge 3 -and
                        $profileBytes[0] -eq 0xEF -and $profileBytes[1] -eq 0xBB -and $profileBytes[2] -eq 0xBF) {
                    $existing = [System.Text.UTF8Encoding]::new($false).GetString(
                        $profileBytes, 3, $profileBytes.Length - 3)
                } elseif ($profileBytes.Length -ge 2 -and
                        $profileBytes[0] -eq 0xFF -and $profileBytes[1] -eq 0xFE) {
                    $existing = [System.Text.Encoding]::Unicode.GetString(
                        $profileBytes, 2, $profileBytes.Length - 2)
                } elseif ($profileBytes.Length -ge 2 -and
                        $profileBytes[0] -eq 0xFE -and $profileBytes[1] -eq 0xFF) {
                    $existing = [System.Text.Encoding]::BigEndianUnicode.GetString(
                        $profileBytes, 2, $profileBytes.Length - 2)
                } else {
                    try {
                        $existing = [System.Text.UTF8Encoding]::new($false, $true).GetString($profileBytes)
                    } catch {
                        $existing = [System.Text.Encoding]::Default.GetString($profileBytes)
                    }
                }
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
                [System.IO.File]::WriteAllText($ProfilePath, $updated, (New-Object System.Text.UTF8Encoding -ArgumentList $true))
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
