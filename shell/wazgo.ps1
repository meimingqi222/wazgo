# wazgo — command prediction + completion for PowerShell
# Usage: Invoke-Expression (& wazgo init powershell | Out-String)

if (-not $env:WAZGO_SESSION_ID) {
    $env:WAZGO_SESSION_ID = (& wazgo session-id)
}

# --- Record commands ---
# PowerShell has no preexec/precmd hook, but prompt is invoked after every
# command. Record synchronously there: wazgo's local write is only a few
# milliseconds, and deferring it races with the next prompt's prediction.
$global:_wazgoLastId = 0
$global:_wazgoLastError = if ($global:Error.Count -gt 0) { $global:Error[0] } else { $null }
$global:_wazgoHook = {
    $commandSucceeded = $?
    $hadNativeExitCode = Test-Path variable:global:LASTEXITCODE
    $nativeExitCode = $global:LASTEXITCODE
    $latestError = if ($global:Error.Count -gt 0) { $global:Error[0] } else { $null }
    $hasNewErrorRecord = $null -ne $latestError -and -not [object]::ReferenceEquals($latestError, $global:_wazgoLastError)
    $isReadLineArtifact = $hasNewErrorRecord -and
        $latestError.ScriptStackTrace -like 'at PSConsoleHostReadLine*' -and
        $latestError.InvocationInfo.Line -match 'PSConsoleReadLine.*ReadLine'
    $hasNewPowerShellError = $hasNewErrorRecord -and -not $isReadLineArtifact
    $isNativeError = $hasNewPowerShellError -and
        ($latestError.FullyQualifiedErrorId -like 'NativeCommandError*' -or
         $latestError.FullyQualifiedErrorId -eq 'ProgramExitedWithNonZeroCode')
    $last = Get-History -Count 1
    if ($last -and $last.Id -ne $global:_wazgoLastId) {
        $global:_wazgoLastId = $last.Id
        $cmd = $last.CommandLine
        $isInitCommand = $cmd -match '^\s*(Invoke-Expression|iex)\s*\(\s*&?\s*wazgo\s+init\s+(powershell|pwsh|ps1)\b'
        if ($cmd -and $cmd -notmatch '^\s*&?\s*wazgo(\s|$)' -and -not $isInitCommand) {
            $exitCode = 0
            if (-not $commandSucceeded) {
                if ($hasNewPowerShellError -and -not $isNativeError) {
                    $exitCode = 1
                } elseif ($nativeExitCode -is [int] -and $nativeExitCode -ne 0) {
                    $exitCode = $nativeExitCode
                } else {
                    $exitCode = 1
                }
            }
            try {
                # Windows PowerShell 5.1 defaults native pipes to ASCII; use
                # UTF-8 locally so non-ASCII command text survives intact.
                $OutputEncoding = New-Object System.Text.UTF8Encoding -ArgumentList $false
                $cmd | & wazgo record --cwd (Get-Location).Path --session $env:WAZGO_SESSION_ID --exit-code $exitCode 2>$null | Out-Null
            } catch {
                # Never let prediction/history infrastructure break the user's prompt.
            } finally {
                # Invoking wazgo is itself a native command; do not let it
                # overwrite the exit state of the command the user just ran.
                if ($hadNativeExitCode) {
                    $global:LASTEXITCODE = $nativeExitCode
                } else {
                    Remove-Variable -Name LASTEXITCODE -Scope Global -Force -ErrorAction SilentlyContinue
                }
            }
        }
    }
    $global:_wazgoLastError = $latestError
}

if (-not $global:_wazgoOriginalPrompt) {
    $global:_wazgoOriginalPrompt = $function:prompt
}
function global:prompt {
    & $global:_wazgoHook
    if ($global:_wazgoOriginalPrompt) {
        & $global:_wazgoOriginalPrompt
    } else {
        "PS $($executionContext.SessionState.Path.CurrentLocation)$('>' * ($nestedPromptLevel + 1)) "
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
    param($wordToComplete, $commandAst, $cursorPosition)
    $line = $commandAst.Extent.Text
    $relativeCursor = $cursorPosition - $commandAst.Extent.StartOffset
    if ($relativeCursor -lt 0) {
        $relativeCursor = 0
    }
    if ($relativeCursor -lt $line.Length) {
        $line = $line.Substring(0, $relativeCursor)
    } elseif ($relativeCursor -gt $line.Length) {
        # CommandAst excludes trailing whitespace, but that whitespace is the
        # signal that completion should start a new argument rather than
        # re-complete the previous token.
        $line = $line.PadRight($relativeCursor)
    }
    $cwd = (Get-Location).Path
    $rows = & wazgo complete --cwd $cwd --shell powershell -- "$line" 2>$null
    foreach ($row in $rows) {
        $parts = $row -split "`t", 3
        if ($parts[0]) {
            $desc = if ($parts.Count -ge 3) { $parts[2] } else { $parts[0] }
            if ([string]::IsNullOrWhiteSpace($desc)) {
                $desc = $parts[0]
            }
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
