# wazgo — command prediction + completion for PowerShell
# Usage: Invoke-Expression (& wazgo init powershell | Out-String)

if (-not $env:WAZGO_SESSION_ID) {
    $env:WAZGO_SESSION_ID = (& wazgo session-id)
}

# --- Record commands ---
$global:_wazgoLastId = 0
$global:_wazgoHook = {
    $last = Get-History -Count 1
    if ($last -and $last.Id -ne $global:_wazgoLastId) {
        $global:_wazgoLastId = $last.Id
        $cmd = $last.CommandLine
        if ($cmd -and -not $cmd.StartsWith('wazgo')) {
            Start-Job -ScriptBlock {
                param($c, $d, $s)
                & wazgo record --cwd $d --session $s --exit-code 0 -- $c | Out-Null
            } -ArgumentList $cmd, (Get-Location).Path, $env:WAZGO_SESSION_ID | Out-Null
        }
    }
}

# --- Prediction on Ctrl+Space via PSReadLine ---
Set-PSReadLineKeyHandler -Key Ctrl+Spacebar -ScriptBlock {
    $line = $null
    $cursor = $null
    [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
    $cwd = (Get-Location).Path
    if ([string]::IsNullOrWhiteSpace($line)) {
        $prediction = (& wazgo predict --cwd $cwd --session $env:WAZGO_SESSION_ID 2>$null)
    } else {
        $prediction = (& wazgo predict --cwd $cwd --session $env:WAZGO_SESSION_ID --prefix $line --fast 2>$null)
    }
    if ($prediction -and $prediction -ne $line) {
        [Microsoft.PowerShell.PSConsoleReadLine]::RevertLine()
        [Microsoft.PowerShell.PSConsoleReadLine]::Insert(($prediction -join ''))
    }
}

# --- Spec-driven completion ---
$script:wazgoCompleter = {
    param($commandName, $parameterName, $wordToComplete, $commandAst, $fakeBoundParameters)
    $line = $commandAst.ToString()
    $cwd = (Get-Location).Path
    $rows = & wazgo complete --cwd $cwd -- "$line" 2>$null
    foreach ($row in $rows) {
        $parts = $row -split "`t", 3
        if ($parts[0]) {
            $desc = if ($parts.Count -ge 3) { $parts[2] } else { $parts[0] }
            [System.Management.Automation.CompletionResult]::new(
                $parts[0], $parts[0], 'ParameterValue', $desc)
        }
    }
}

# Register for common commands
$wazgoCommands = 'git','cargo','npm','npx','yarn','pnpm','bun','docker','docker-compose','kubectl','helm','go','gh','ssh','curl','make','cmake','python','pip','node','deno','terraform','aws','gcloud','az','tar','jq','vim','nvim','code','dotnet','winget'
foreach ($c in $wazgoCommands) {
    Register-ArgumentCompleter -Native -CommandName $c -ScriptBlock $script:wazgoCompleter
}
