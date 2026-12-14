# Run against a fresh wazgo.exe with Windows PowerShell 5.1:
# powershell.exe -NoProfile -NonInteractive -File shell/wazgo-fallback.test.ps1 -WazgoExe <absolute-path>
param([Parameter(Mandatory=$true)][string]$WazgoExe)
$ErrorActionPreference = 'Stop'
$utf8 = [System.Text.UTF8Encoding]::new($false)
$exe = Get-Item -LiteralPath $WazgoExe -ErrorAction Stop
if ($exe.Name -ne 'wazgo.exe') {
    throw 'Use a binary named wazgo.exe'
}
$env:PATH = $exe.DirectoryName + ';' + $env:PATH
$env:WAZGO_PREDICTOR = '0'
$env:WAZGO_DEFER_INIT = '0'
$env:WAZGO_MENU_COMPLETE = '0'
[Console]::OutputEncoding = $utf8
$init = (& $exe.FullName init powershell | Out-String)
if ($LASTEXITCODE -ne 0 -or -not $init) {
    throw 'Could not generate the PowerShell init script'
}
. ([scriptblock]::Create($init))
if ((Get-Command wazgo -CommandType Application)[0].Source -ne $exe.FullName) {
    throw 'The shell is not using the supplied wazgo.exe'
}

function Get-WazgoCompletion($line) {
    $tokens = $null
    $errors = $null
    $tree = [System.Management.Automation.Language.Parser]::ParseInput($line, [ref]$tokens, [ref]$errors)
    if ($errors) { throw "Invalid test command: $line" }
    $node = $tree.Find({ param($n) $n -is [System.Management.Automation.Language.CommandAst] }, $true)
    if (-not $node) { throw "CommandAst not found: $line" }
    & $script:wazgoCompleter '' $node $line.Length | ForEach-Object CompletionText
}

$suffix = [char]0x6D4B
$tmp = Join-Path ([IO.Path]::GetTempPath()) ('wazgo-fallback-' + [guid]::NewGuid() + '-' + $suffix)
$presetPath = Join-Path $tmp 'CMakePresets.json'
$devBuild = 'dev-build-' + $suffix
$null = New-Item -Path $tmp -ItemType Directory
Push-Location -LiteralPath $tmp
try {
    [IO.File]::WriteAllText($presetPath, '{"configurePresets":[{"name":"dev-config"}],"buildPresets":[{"name":"' + $devBuild + '"}]}', $utf8)
    $doubleQuoted = '& "C:\Program Files\CMake\bin\cmake.exe" --build --preset '
    $build = @(Get-WazgoCompletion $doubleQuoted)
    if ($build.Count -ne 1 -or $build[0] -cne $devBuild) {
        throw "Expected exact UTF-8 build preset, got: $build"
    }
    $configure = @(Get-WazgoCompletion "& 'C:\Program Files\CMake\bin\cmake.exe' --preset ")
    if ($configure.Count -ne 1 -or $configure[0] -cne 'dev-config') {
        throw "Expected exact configure preset, got: $configure"
    }
    $invalid = @(Get-WazgoCompletion '& "C:\Program Files\CMake\bin\cmake.exe" --build=. --preset ')
    if ($invalid.Count -ne 0) {
        throw "Expected no rows for invalid build preset, got: $invalid"
    }
    if (Test-Path -LiteralPath 'C:\Program Files\CMake\bin\cmake.exe' -PathType Leaf) {
        $tabResults = (TabExpansion2 -inputScript $doubleQuoted -cursorColumn $doubleQuoted.Length).CompletionMatches
        if (@($tabResults.CompletionText) -cnotcontains $devBuild) {
            throw ('Registered Tab completion did not yield the new preset; got: ' + ($tabResults.CompletionText -join ', '))
        }
        Write-Output 'PASS: registered Tab completion for the full CMake path'
    } else {
        Write-Output 'SKIP: registered Tab smoke test requires CMake at its standard Windows path'
    }
    Write-Output ('PASS: PowerShell ' + $PSVersionTable.PSVersion + ' fallback preserves quotes, UTF-8 and trailing space; empty results emit no rows.')
} finally {
    Pop-Location
    if (Test-Path -LiteralPath $presetPath) { Remove-Item -LiteralPath $presetPath }
    Remove-Item -LiteralPath $tmp
}

