# Run in an isolated shell:
# pwsh -NoProfile -NonInteractive -File shell/wazgo-powershell.test.ps1
$ErrorActionPreference = 'Stop'
$sourcePath = Join-Path $PSScriptRoot 'wazgo.ps1'
$encoding = [System.Text.Encoding]::UTF8
$init = [IO.File]::ReadAllText($sourcePath, $encoding).Replace('__WAZGO_SPEC_COMMANDS__', "'git'")

# Record registrations rather than installing hooks in a real PSReadLine session.
function Set-PSReadLineKeyHandler {
    param([string]$Key, [scriptblock]$ScriptBlock, [string]$Function)
    $script:bindings[$Key] = @{ ScriptBlock = $ScriptBlock; Function = $Function }
}

function Register-ArgumentCompleter {
    param([switch]$Native, [string[]]$CommandName, [scriptblock]$ScriptBlock)
}

function Invoke-WazgoBindingTest {
    param($Auto, $Fancy, $Complete, $ExpectedTab, [string]$Label)
    $env:WAZGO_MENU_AUTO = $Auto
    $env:WAZGO_FANCY_MENU = $Fancy
    $env:WAZGO_MENU_COMPLETE = $Complete
    $env:WAZGO_MENU_STYLE = 'fancy'
    $env:WAZGO_PREDICTOR = '0'
    $env:WAZGO_DEFER_INIT = '0'
    $script:bindings = @{}
    . ([scriptblock]::Create($init))

    if ($script:bindings.ContainsKey('Spacebar') -or $script:bindings.ContainsKey('Space')) {
        throw "FAIL: $Label installs a handler on ordinary Space"
    }
    $tab = $script:bindings['Tab']
    if (($ExpectedTab -eq 'fancy' -and (-not $tab -or -not $tab.ScriptBlock)) -or
            ($ExpectedTab -eq 'native' -and (-not $tab -or $tab.Function -ne 'MenuComplete')) -or
            ($ExpectedTab -eq 'disabled' -and $tab)) {
        throw "FAIL: $Label does not preserve the expected $ExpectedTab Tab binding"
    }
    if (-not $script:bindings['Ctrl+Spacebar'].ScriptBlock) {
        throw "FAIL: $Label loses explicit Ctrl+Space prediction"
    }
    Write-Output "PASS: $Label"
}

Invoke-WazgoBindingTest $null '1' '1' 'fancy' 'default Fancy mode'
Invoke-WazgoBindingTest '1' '1' '1' 'fancy' 'automatic suggestions explicitly enabled'
Invoke-WazgoBindingTest '0' '1' '1' 'fancy' 'automatic suggestions explicitly disabled'
Invoke-WazgoBindingTest '1' '0' '1' 'native' 'native Tab fallback'
Invoke-WazgoBindingTest '1' '1' '0' 'disabled' 'menu completion disabled'

