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

# --- Warp-style completion popup ---
# PSReadLine's native completion menu cannot color or structure individual
# candidates. When fancy mode is enabled (the default), Tab runs a small modal
# completion loop owned by wazgo: it queries the registered completers through
# CompleteInput, renders a bordered ANSI popup below the input, and consumes
# navigation/editing keys until a candidate is accepted or the popup is closed.
# This is still an in-terminal inline popup, not a terminal-owned floating
# overlay like Warp's UI.
$script:wazgoPadOrTrim = {
    param($text, $width)
    if ($null -eq $text) {
        $text = ''
    }
    $text = [string]$text
    $text = $text.Replace("`r", ' ').Replace("`n", ' ')
    if ($width -le 0) {
        return ''
    }
    if ($text.Length -gt $width) {
        if ($width -eq 1) {
            return $text.Substring(0, 1)
        }
        return $text.Substring(0, $width - 1) + [char]0x2026
    }
    return $text.PadRight($width)
}

$script:wazgoWritePopupText = {
    param($text)
    # Native init output is often decoded as cp437 before Invoke-Expression,
    # so the popup avoids non-ASCII source literals and temporarily uses UTF-8
    # only for its own writes instead of changing the user's console globally.
    $previousEncoding = [Console]::OutputEncoding
    try {
        [Console]::OutputEncoding = [System.Text.UTF8Encoding]::new($false)
        [Console]::Write($text)
    } finally {
        [Console]::OutputEncoding = $previousEncoding
    }
}

$script:wazgoRenderCompletionPopup = {
    param($candidates, $selected, $typedLength)
    $consoleWidth = [Console]::WindowWidth
    $popupWidth = [Math]::Min(100, $consoleWidth - 2)
    if ($popupWidth -lt 42 -or $candidates.Count -eq 0) {
        return 0
    }

    $esc = [char]27
    $reset = "$esc[0m"
    $borderColor = "$esc[38;5;240m"
    $candidateColor = "$esc[97m"
    $descriptionColor = "$esc[38;5;245m"
    $directoryColor = "$esc[38;5;81m"
    $fileColor = "$esc[38;5;180m"
    $optionColor = "$esc[38;5;114m"
    $commandColor = "$esc[38;5;110m"
    $selectedStyle = "$esc[48;5;24m$esc[97m"
    $boxTopLeft = [char]0x256d
    $boxTopRight = [char]0x256e
    $boxBottomLeft = [char]0x2570
    $boxBottomRight = [char]0x256f
    $boxVertical = [char]0x2502
    $boxHorizontal = [char]0x2500
    $middleDot = [char]0x00b7
    $blackSquare = [char]0x25aa
    $singleArrow = [char]0x203a

    $maxRows = 8
    if ($selected -lt 0) {
        $selected = 0
    }
    $start = 0
    if ($selected -ge $maxRows) {
        $start = $selected - $maxRows + 1
    }
    $end = [Math]::Min($candidates.Count - 1, $start + $maxRows - 1)

    $maxName = 0
    for ($i = $start; $i -le $end; $i++) {
        $nameLength = ([string]$candidates[$i].ListItemText).Length
        if ($nameLength -gt $maxName) {
            $maxName = $nameLength
        }
    }
    $contentWidth = $popupWidth - 2
    $nameWidth = [Math]::Min(30, [Math]::Max(12, $maxName + 2))
    $descriptionWidth = $contentWidth - $nameWidth - 4
    if ($descriptionWidth -lt 10) {
        $nameWidth = [Math]::Max(8, $contentWidth - 14)
        $descriptionWidth = $contentWidth - $nameWidth - 4
    }

    $rows = @()
    $rows += $boxTopLeft + (([string]$boxHorizontal) * ($popupWidth - 2)) + $boxTopRight

    for ($i = $start; $i -le $end; $i++) {
        $candidate = $candidates[$i]
        $name = & $script:wazgoPadOrTrim $candidate.ListItemText $nameWidth
        $description = [string]$candidate.ToolTip
        if ($description -eq [string]$candidate.ListItemText) {
            $description = ''
        }
        $description = & $script:wazgoPadOrTrim $description $descriptionWidth
        $icon = $singleArrow
        $iconColor = $commandColor
        if ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderContainer) {
            $icon = $blackSquare
            $iconColor = $directoryColor
        } elseif ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderItem) {
            $icon = $middleDot
            $iconColor = $fileColor
        } elseif ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ParameterName) {
            $icon = '-'
            $iconColor = $optionColor
        }

        if ($i -eq $selected) {
            $plainContent = ' ' + $icon + ' ' + $name + ' ' + $description
            $rows += $borderColor + $boxVertical + $reset + $selectedStyle + $plainContent + $reset + $borderColor + $boxVertical + $reset
        } else {
            $rows += $borderColor + $boxVertical + $reset + ' ' + $iconColor + $icon + $reset + ' ' +
                $candidateColor + $name + $reset + ' ' + $descriptionColor + $description + $reset +
                $borderColor + $boxVertical + $reset
        }
    }

    $rows += $boxBottomLeft + (([string]$boxHorizontal) * ($popupWidth - 2)) + $boxBottomRight

    $cursorLeft = [Console]::CursorLeft
    if ($typedLength -gt 0) {
        $tokenStart = [Math]::Max(0, $cursorLeft - $typedLength)
    } else {
        $tokenStart = $cursorLeft
    }
    $maxIndent = [Math]::Max(0, $consoleWidth - 2 - $popupWidth)
    $indent = [Math]::Min($tokenStart, $maxIndent)
    if ($indent -gt 0) {
        $indentText = ' ' * $indent
        for ($i = 0; $i -lt $rows.Count; $i++) {
            $rows[$i] = $indentText + $rows[$i]
        }
    }

    $left = [Console]::CursorLeft
    $top = [Console]::CursorTop
    & $script:wazgoWritePopupText ("`r`n" + ($rows -join "`r`n"))
    [Console]::SetCursorPosition($left, $top)
    return $rows.Count
}

$script:wazgoClearCompletionPopup = {
    param($lineCount)
    if ($lineCount -le 0) {
        return
    }
    $popupWidth = [Console]::WindowWidth - 2
    if ($popupWidth -lt 1) {
        return
    }
    $blank = ' ' * $popupWidth
    $lines = @()
    for ($i = 0; $i -lt $lineCount; $i++) {
        $lines += $blank
    }
    $left = [Console]::CursorLeft
    $top = [Console]::CursorTop
    & $script:wazgoWritePopupText ("`r`n" + ($lines -join "`r`n"))
    [Console]::SetCursorPosition($left, $top)
}

$script:wazgoGetCompletionState = {
    $line = $null
    $cursor = $null
    [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
    $completion = [System.Management.Automation.CommandCompletion]::CompleteInput($line, $cursor, $null)
    $candidates = @()
    if ($completion -and $completion.CompletionMatches) {
        $candidates = @($completion.CompletionMatches)
    }
    return @{
        Line = $line
        Cursor = $cursor
        Completion = $completion
        Candidates = $candidates
    }
}

$script:wazgoUseFancyMenu = (
    $env:WAZGO_MENU_COMPLETE -ne '0' -and
    $env:WAZGO_FANCY_MENU -ne '0' -and
    $env:WAZGO_MENU_STYLE -ne 'native'
)

if ($script:wazgoUseFancyMenu) {
    Set-PSReadLineKeyHandler -Key Tab -ScriptBlock {
        $line = $null
        $cursor = $null
        [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
        # Direct console output is only safe for the common single-line,
        # cursor-at-end case. Use PSReadLine's native menu otherwise.
        if ($cursor -ne $line.Length -or $line.IndexOf("`n") -ge 0 -or [Console]::WindowWidth -lt 44) {
            [Microsoft.PowerShell.PSConsoleReadLine]::MenuComplete()
            return
        }

        $state = & $script:wazgoGetCompletionState
        if ($state.Candidates.Count -eq 0) {
            return
        }

        $selected = 0
        $typedWord = ''
        if ($state.Completion.ReplacementLength -gt 0 -and
                $state.Completion.ReplacementIndex + $state.Completion.ReplacementLength -le $state.Line.Length) {
            $typedWord = $state.Line.Substring($state.Completion.ReplacementIndex, $state.Completion.ReplacementLength)
        }
        for ($i = 0; $i -lt $state.Candidates.Count; $i++) {
            if ($state.Candidates[$i].ListItemText -ieq $typedWord -or
                    $state.Candidates[$i].CompletionText -ieq $typedWord) {
                $selected = $i
                break
            }
        }

        $popupLines = 0
        $done = $false
        while (-not $done) {
            $popupLines = & $script:wazgoRenderCompletionPopup $state.Candidates $selected $state.Completion.ReplacementLength
            if ($popupLines -eq 0) {
                [Microsoft.PowerShell.PSConsoleReadLine]::MenuComplete()
                return
            }
            $key = [Console]::ReadKey($true)

            if ($key.Key -eq [System.ConsoleKey]::Escape -or
                    ($key.Key -eq [System.ConsoleKey]::C -and ($key.Modifiers -band [System.ConsoleModifiers]::Control))) {
                & $script:wazgoClearCompletionPopup $popupLines
                $done = $true
            } elseif ($key.Key -eq [System.ConsoleKey]::UpArrow) {
                $selected--
                if ($selected -lt 0) {
                    $selected = $state.Candidates.Count - 1
                }
            } elseif ($key.Key -eq [System.ConsoleKey]::DownArrow -or $key.Key -eq [System.ConsoleKey]::Tab) {
                if ($key.Key -eq [System.ConsoleKey]::Tab -and ($key.Modifiers -band [System.ConsoleModifiers]::Shift)) {
                    $selected--
                    if ($selected -lt 0) {
                        $selected = $state.Candidates.Count - 1
                    }
                } else {
                    $selected++
                    if ($selected -ge $state.Candidates.Count) {
                        $selected = 0
                    }
                }
            } elseif ($key.Key -eq [System.ConsoleKey]::PageUp) {
                $selected = [Math]::Max(0, $selected - 8)
            } elseif ($key.Key -eq [System.ConsoleKey]::PageDown) {
                $selected = [Math]::Min($state.Candidates.Count - 1, $selected + 8)
            } elseif ($key.Key -eq [System.ConsoleKey]::Enter) {
                $candidate = $state.Candidates[$selected]
                & $script:wazgoClearCompletionPopup $popupLines
                [Microsoft.PowerShell.PSConsoleReadLine]::Replace(
                    $state.Completion.ReplacementIndex,
                    $state.Completion.ReplacementLength,
                    $candidate.CompletionText)
                # Accepting a directory should immediately offer its children,
                # matching the drill-down behavior users expect from file paths.
                if ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderContainer) {
                    $state = & $script:wazgoGetCompletionState
                    if ($state.Candidates.Count -gt 0) {
                        $selected = 0
                        $popupLines = 0
                        continue
                    }
                }
                $done = $true
            } elseif ($key.Key -eq [System.ConsoleKey]::Backspace) {
                & $script:wazgoClearCompletionPopup $popupLines
                [Microsoft.PowerShell.PSConsoleReadLine]::BackwardDeleteChar()
                $state = & $script:wazgoGetCompletionState
                $selected = 0
                $popupLines = 0
                if ($state.Candidates.Count -eq 0) {
                    $done = $true
                }
            } elseif ($key.KeyChar -and
                    -not ($key.Modifiers -band [System.ConsoleModifiers]::Control) -and
                    -not ($key.Modifiers -band [System.ConsoleModifiers]::Alt)) {
                & $script:wazgoClearCompletionPopup $popupLines
                [Microsoft.PowerShell.PSConsoleReadLine]::Insert([string]$key.KeyChar)
                $state = & $script:wazgoGetCompletionState
                $selected = 0
                $popupLines = 0
                if ($state.Candidates.Count -eq 0) {
                    $done = $true
                }
            }
        }
    }
} elseif ($env:WAZGO_MENU_COMPLETE -ne '0') {
    # Native fallback: less attractive, but entirely owned by PSReadLine.
    Set-PSReadLineKeyHandler -Key Tab -Function MenuComplete
}

# --- Spec-driven completion ---
$script:wazgoQuoteCompletionText = {
    param($value, $wordToComplete)
    $startsSingleQuoted = $wordToComplete.StartsWith("'")
    $startsDoubleQuoted = $wordToComplete.StartsWith('"')
    $specialChars = [char[]]@(' ', "`t", "`r", "`n", "'", '"', '`', '$', '&', '(', ')', '{', '}', ';', ',', '|', '<', '>')
    $needsQuote = $value.IndexOfAny($specialChars) -ge 0 -or
        $value.StartsWith('#') -or $value.StartsWith('@')
    if (($startsSingleQuoted -or $startsDoubleQuoted -or $needsQuote) -and
            ($value.StartsWith('~/') -or $value.StartsWith('~\'))) {
        # `~` does not expand inside quotes, so quoted completions need the
        # concrete home path instead.
        $value = (Join-Path $HOME $value.Substring(2))
    }
    if ($startsSingleQuoted -or (-not $startsDoubleQuoted -and $needsQuote)) {
        return "'" + $value.Replace("'", "''") + "'"
    }
    if ($startsDoubleQuoted) {
        $escaped = $value.Replace('`', '``').Replace('"', '`"').Replace('$', '`$')
        return '"' + $escaped + '"'
    }
    return $value
}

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
    $commandElement = $commandAst.CommandElements[0]
    $commandName = if ($null -ne $commandElement.Value) { $commandElement.Value } else { $commandElement.Extent.Text }
    if ($commandName -match '^(winget|winget\.exe)$' -and (Get-Command winget -ErrorAction SilentlyContinue)) {
        # winget ships its own context-sensitive completion protocol, including
        # dynamic package names and versions. Prefer it over static specs.
        [Console]::InputEncoding = [Console]::OutputEncoding = $OutputEncoding = [System.Text.Utf8Encoding]::new()
        $wingetWord = $wordToComplete.Replace('"', '""')
        $wingetLine = $commandAst.ToString().Replace('"', '""')
        winget complete --word="$wingetWord" --commandline "$wingetLine" --position $cursorPosition 2>$null | ForEach-Object {
            [System.Management.Automation.CompletionResult]::new($_, $_, 'ParameterValue', $_)
        }
        return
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
            $type = if ($parts.Count -ge 2) { $parts[1] } else { 'argument' }
            $annotation = ''
            if ($desc -and $desc -ne $parts[0]) {
                $annotation = $desc
            } elseif ($type -and $type -ne 'argument') {
                $annotation = $type
            }
            $listItem = $parts[0]
            if (-not $script:wazgoUseFancyMenu -and $annotation) {
                # PSReadLine's native menu does not render CompletionResult.ToolTip,
                # so put a bounded form of the description in ListItemText. The
                # fancy popup renders ToolTip separately instead.
                if ($annotation.Length -gt 88) {
                    $annotation = $annotation.Substring(0, 85) + '...'
                }
                $listItem = $parts[0] + '  ' + $annotation
            }
            $resultType = 'ParameterValue'
            if ($type -eq 'directory') {
                $resultType = 'ProviderContainer'
            } elseif ($type -eq 'file') {
                $resultType = 'ProviderItem'
            } elseif ($type -eq 'option') {
                $resultType = 'ParameterName'
            }
            $completionText = & $script:wazgoQuoteCompletionText $parts[0] $wordToComplete
            [System.Management.Automation.CompletionResult]::new(
                $completionText, $listItem, $resultType, $desc)
        }
    }
}

# Register every command covered by wazgo's embedded specs.
$wazgoCommands = @(__WAZGO_SPEC_COMMANDS__)
Register-ArgumentCompleter -Native -CommandName $wazgoCommands -ScriptBlock $script:wazgoCompleter

# --- Automatic prediction subsystem (PowerShell 7.2+ only) ---
# The ANSI popup above is a richer Tab-driven UI. This subsystem is the closest
# supported approximation of Warp's automatic popup: PSReadLine polls it while
# typing and renders full-line suggestions in ListView. Windows PowerShell 5.1
# does not expose predictor subsystems, so it keeps the Tab popup only.
if ($env:WAZGO_PREDICTOR -ne '0' -and $PSVersionTable.PSVersion -ge [version]'7.2') {
    try {
        $psReadLineModule = Get-Module PSReadLine
        if (-not $psReadLineModule) {
            Import-Module PSReadLine -ErrorAction Stop
            $psReadLineModule = Get-Module PSReadLine
        }
        $psReadLineVersion = $psReadLineModule.Version
        if ($psReadLineVersion -and $psReadLineVersion -ge [version]'2.2.2') {
            $predictorTypeName = 'Wazgo.PowerShell.WazgoPredictor'
            $predictorType = $predictorTypeName -as [type]
            if (-not $predictorType) {
                $predictorSourceBytes = [System.Convert]::FromBase64String('__WAZGO_PREDICTOR_CS_B64__')
                $predictorSource = [System.Text.Encoding]::UTF8.GetString($predictorSourceBytes)
                $predictorRefs = @(
                    'System.Management.Automation',
                    'System.Collections',
                    'System.Console',
                    'System.Diagnostics.Process',
                    'System.Threading',
                    'System.Threading.Thread',
                    'System.ComponentModel.Primitives'
                )

                # Runtime compilation takes hundreds of milliseconds, so cache a
                # source-hash-keyed DLL per user. Concurrent shells use unique
                # temporary names and whichever process moves its DLL first wins.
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

                try {
                    if (-not (Test-Path -LiteralPath $predictorDll -PathType Leaf)) {
                        New-Item -ItemType Directory -Force -Path $predictorCacheDir | Out-Null
                        $temporaryDll = Join-Path $predictorCacheDir (
                            "wazgo-predictor-$predictorHash-$([Guid]::NewGuid().ToString('N')).dll")
                        try {
                            Add-Type -TypeDefinition $predictorSource -ReferencedAssemblies $predictorRefs `
                                -OutputAssembly $temporaryDll -ErrorAction Stop
                            if (Test-Path -LiteralPath $temporaryDll -PathType Leaf) {
                                try {
                                    Move-Item -LiteralPath $temporaryDll -Destination $predictorDll -ErrorAction Stop
                                } catch {
                                    if (-not (Test-Path -LiteralPath $predictorDll -PathType Leaf)) {
                                        throw
                                    }
                                }
                                if (Test-Path -LiteralPath $temporaryDll -PathType Leaf) {
                                    Remove-Item -LiteralPath $temporaryDll -Force -ErrorAction SilentlyContinue
                                }
                            }
                        } finally {
                            if ($temporaryDll -and (Test-Path -LiteralPath $temporaryDll -PathType Leaf)) {
                                Remove-Item -LiteralPath $temporaryDll -Force -ErrorAction SilentlyContinue
                            }
                        }
                    }
                    Add-Type -Path $predictorDll -ErrorAction Stop
                } catch {
                    Remove-Item -LiteralPath $predictorDll -Force -ErrorAction SilentlyContinue
                    Add-Type -TypeDefinition $predictorSource -ReferencedAssemblies $predictorRefs -ErrorAction Stop
                }
                $predictorType = $predictorTypeName -as [type]
            }

            if ($predictorType) {
                $predictorId = [Guid]'5d1ed3f5-9ef3-47f1-930e-63a62efb596c'
                try {
                    [System.Management.Automation.Subsystem.SubsystemManager]::UnregisterSubsystem(
                        [System.Management.Automation.Subsystem.SubsystemKind]::CommandPredictor,
                        $predictorId)
                } catch {
                    # Already absent; registration is process-local.
                }
                $script:wazgoCommandPredictor = $predictorType::new()
                [System.Management.Automation.Subsystem.SubsystemManager]::RegisterSubsystem(
                    [System.Management.Automation.Subsystem.SubsystemKind]::CommandPredictor,
                    $script:wazgoCommandPredictor)

                $readLineOptions = Get-PSReadLineOption
                if ($readLineOptions.PredictionSource -eq 'History') {
                    Set-PSReadLineOption -PredictionSource HistoryAndPlugin -ErrorAction Stop
                } elseif ($readLineOptions.PredictionSource -notmatch 'Plugin') {
                    Set-PSReadLineOption -PredictionSource Plugin -ErrorAction Stop
                }
                $predictionView = $env:WAZGO_PREDICTOR_VIEW
                if ([string]::IsNullOrWhiteSpace($predictionView)) {
                    $predictionView = 'ListView'
                }
                Set-PSReadLineOption -PredictionViewStyle $predictionView -ErrorAction Stop

                $colors = @{}
                if (-not $readLineOptions.ListPredictionColor) {
                    $colors['ListPredictionColor'] = "$([char]27)[38;5;245m"
                }
                if (-not $readLineOptions.ListPredictionSelectedColor) {
                    $colors['ListPredictionSelectedColor'] = "$([char]27)[48;5;24m$([char]27)[97m"
                }
                if (-not $readLineOptions.ListPredictionTooltipColor) {
                    $colors['ListPredictionTooltipColor'] = "$([char]27)[38;5;245m"
                }
                if ($colors.Count -gt 0) {
                    Set-PSReadLineOption -Colors $colors
                }
            }
        }
    } catch {
        # Prediction is an enhancement, never a shell startup blocker. It can
        # legitimately fail in redirected consoles or older PowerShell builds.
    }
}
