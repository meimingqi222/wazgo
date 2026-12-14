# wazgo — command prediction + completion for PowerShell
# Usage: Invoke-Expression (& wazgo init powershell | Out-String)

if (-not $env:WAZGO_SESSION_ID) {
    # Keep the same pid-UnixSeconds shape as `wazgo session-id` without paying
    # for an extra native process in every shell startup.
    $env:WAZGO_SESSION_ID = "$PID-" + [System.DateTimeOffset]::Now.ToUnixTimeSeconds()
}

# PowerShell on Windows often starts with a legacy OEM console code page.
# That makes Unicode filenames render as '?' in the input line and also makes
# PowerShell decode wazgo's UTF-8 completion output incorrectly. UTF-8 is the
# only encoding wazgo emits, so opt the interactive console into it explicitly.
try {
    $wazgoUtf8 = [System.Text.UTF8Encoding]::new($false)
    if ([Console]::InputEncoding.CodePage -ne 65001) {
        [Console]::InputEncoding = $wazgoUtf8
    }
    if ([Console]::OutputEncoding.CodePage -ne 65001) {
        [Console]::OutputEncoding = $wazgoUtf8
    }
} catch {
    # Some non-console hosts do not allow changing console encodings.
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
    if ($global:_wazgoDeferredInit) {
        $initBlock = $global:_wazgoDeferredInit
        $global:_wazgoDeferredInit = $null
        . $initBlock
    }
    & $global:_wazgoHook
    if ($global:_wazgoOriginalPrompt) {
        & $global:_wazgoOriginalPrompt
    } else {
        "PS $($executionContext.SessionState.Path.CurrentLocation)$('>' * ($nestedPromptLevel + 1)) "
    }
}

$script:wazgoSetupReadLine = {
# --- Prediction on Ctrl+Space via PSReadLine ---
Set-PSReadLineKeyHandler -Key Ctrl+Spacebar -ScriptBlock {
    $line = $null
    $cursor = $null
    [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
    $cwd = (Get-Location).Path
    if ([string]::IsNullOrWhiteSpace($line)) {
        $prediction = (& wazgo predict --cwd $cwd --session $env:WAZGO_SESSION_ID --shell powershell 2>$null)
    } else {
        $prediction = (& wazgo predict --cwd $cwd --session $env:WAZGO_SESSION_ID --shell powershell --prefix $line --fast 2>$null)
    }
    if ($prediction -and $prediction -ne $line) {
        [Microsoft.PowerShell.PSConsoleReadLine]::RevertLine()
        [Microsoft.PowerShell.PSConsoleReadLine]::Insert(($prediction -join ''))
    }
}

# --- Warp-style completion popup ---
# PSReadLine's native completion menu cannot color or structure individual
# candidates. The full ANSI popup implementation is embedded as text and
# compiled lazily on the first Tab so normal shell startup does not pay its
# parsing cost.
$script:wazgoUseFancyMenu = (
    $env:WAZGO_MENU_COMPLETE -ne '0' -and
    $env:WAZGO_FANCY_MENU -ne '0' -and
    $env:WAZGO_MENU_STYLE -ne 'native'
)

if ($script:wazgoUseFancyMenu) {
    $script:wazgoPopupLoaded = $false
    $script:wazgoPopupLoadFailed = $false
    $script:wazgoEnsurePopupLoaded = {
        if (-not $script:wazgoPopupLoaded -and -not $script:wazgoPopupLoadFailed) {
            try {
                $popupSource = __WAZGO_POPUP_SOURCE_LOADER__
                . ([scriptblock]::Create($popupSource))
                $script:wazgoPopupLoaded = $true
            } catch {
                $script:wazgoPopupLoadFailed = $true
            }
        }
        return (-not $script:wazgoPopupLoadFailed -and $null -ne $script:wazgoInvokeCompletionPopup)
    }
    Set-PSReadLineKeyHandler -Key Tab -ScriptBlock {
        if (-not (& $script:wazgoEnsurePopupLoaded)) {
            [Microsoft.PowerShell.PSConsoleReadLine]::MenuComplete()
            return
        }
        & $script:wazgoInvokeCompletionPopup
    }

    # Keep Spacebar with PSReadLine. A modal Console.ReadKey loop opened from
    # a space handler cannot see keys PSReadLine prefetched (e.g. a pasted
    # command), and can accept a completion out of input order.
} elseif ($env:WAZGO_MENU_COMPLETE -ne '0') {
    # Native fallback: less attractive, but entirely owned by PSReadLine.
    Set-PSReadLineKeyHandler -Key Tab -Function MenuComplete
}
}

# --- Spec-driven completion ---
$script:wazgoQuoteCompletionText = {
    param($value, $wordToComplete)
    $startsSingleQuoted = $wordToComplete.StartsWith("'")
    $startsDoubleQuoted = $wordToComplete.StartsWith('"')
    if (-not $startsSingleQuoted -and -not $startsDoubleQuoted -and $value -match '^\$env:[A-Za-z0-9_]+$') {
        return $value
    }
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
    $serverRaw = $null
    if ($script:wazgoCommandPredictor) {
        try {
            $serverRaw = [Wazgo.PowerShell.WazgoPredictor]::Complete($line, $cwd, 450)
        } catch {
            $serverRaw = $null
        }
    }
    if ($null -eq $serverRaw) {
        # Windows PowerShell's legacy native argv handling strips embedded
        # quotes. Send one ASCII frame via stdin so quoted paths, trailing
        # whitespace and non-ASCII text survive even without the predictor.
        $utf8 = [System.Text.Encoding]::UTF8
        $cwd64 = [Convert]::ToBase64String($utf8.GetBytes($cwd))
        $line64 = [Convert]::ToBase64String($utf8.GetBytes($line))
        $frame = $cwd64 + [char]9 + $line64
        $OutputEncoding = [System.Text.Encoding]::ASCII
        try {
            $reply = $frame | & wazgo complete-server --shell powershell 2>$null
            if ($LASTEXITCODE -eq 0 -and $reply) {
                $serverRaw = $utf8.GetString([Convert]::FromBase64String([string]$reply))
            }
        } catch {
            return
        }
    }
    if ([string]::IsNullOrEmpty($serverRaw)) {
        return
    }
    $rows = $serverRaw -split "`r?`n"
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

# Register every command covered by wazgo's embedded specs (plus runtime WAZGO_ALIASES keys).
[string[]]$wazgoCommands = @(__WAZGO_SPEC_COMMANDS__)
if ($env:WAZGO_ALIASES) {
    $wazgoExtra = New-Object 'System.Collections.Generic.List[string]'
    $rawAliases = $env:WAZGO_ALIASES.Trim()
    if ($rawAliases.StartsWith('{')) {
        try {
            $parsed = $rawAliases | ConvertFrom-Json -ErrorAction Stop
            foreach ($prop in $parsed.PSObject.Properties) {
                if ($prop.Name) {
                    [void]$wazgoExtra.Add($prop.Name)
                }
            }
        } catch {}
    } else {
        foreach ($pair in ($rawAliases -split '[;\r\n]+')) {
            $eq = $pair.IndexOf('=')
            if ($eq -gt 0) {
                $aliasKey = $pair.Substring(0, $eq).Trim()
                if ($aliasKey) {
                    [void]$wazgoExtra.Add($aliasKey)
                }
            }
        }
    }
    if ($wazgoExtra.Count -gt 0) {
        $wazgoCommands = $wazgoCommands + $wazgoExtra.ToArray()
    }
}
Register-ArgumentCompleter -Native -CommandName $wazgoCommands -ScriptBlock $script:wazgoCompleter

# --- Automatic prediction subsystem (PowerShell 7.2+ only) ---
# The ANSI popup above is a richer Tab-driven UI. This subsystem is the closest
# supported automatic UI: PSReadLine owns input and renders full-line
# suggestions. Windows PowerShell 5.1 has no predictor, so it keeps Tab only.
$script:wazgoSetupPredictor = {
$wazgoInteractiveConsole = $false
try {
    $wazgoInteractiveConsole = -not [Console]::IsInputRedirected -and -not [Console]::IsOutputRedirected
} catch {
    $wazgoInteractiveConsole = $false
}
if ($env:WAZGO_PREDICTOR -ne '0' -and $wazgoInteractiveConsole -and $PSVersionTable.PSVersion -ge [version]'7.2') {
    try {
        # The Tab/Ctrl+Space handlers above have already loaded PSReadLine when
        # it is available. Reading the assembly version directly avoids another
        # module enumeration/import during every shell startup.
        $psReadLineVersion = $null
        try {
            $psReadLineVersion = [Microsoft.PowerShell.PSConsoleReadLine].Assembly.GetName().Version
        } catch {
            $psReadLineVersion = $null
        }
        if ($psReadLineVersion -and $psReadLineVersion -ge [version]'2.2.2') {
            $predictorTypeName = 'Wazgo.PowerShell.WazgoPredictor'
            $predictorType = $predictorTypeName -as [type]
            if (-not $predictorType) {
                # Go precomputes this hash while generating the init script.
                # Avoid creating .NET crypto objects or decoding the C# source
                # in the common case where the cached DLL already exists.
                $predictorHash = '__WAZGO_PREDICTOR_HASH__'
                $predictorSourceBytes = $null
                $predictorSource = $null
                $predictorRefs = $null
                $loadPredictorSource = {
                    if ($null -eq $script:wazgoPredictorSourceText) {
                        $script:wazgoPredictorSourceBytes = __WAZGO_PREDICTOR_BYTES_LOADER__
                        $script:wazgoPredictorSourceText = [System.Text.Encoding]::UTF8.GetString($script:wazgoPredictorSourceBytes)
                    }
                    return $script:wazgoPredictorSourceText
                }
                $cacheRoot = $env:LOCALAPPDATA
                if ([string]::IsNullOrWhiteSpace($cacheRoot)) {
                    if ($env:XDG_CACHE_HOME) {
                        $cacheRoot = $env:XDG_CACHE_HOME
                    } elseif ($IsMacOS -and $HOME) {
                        $cacheRoot = Join-Path (Join-Path $HOME 'Library') 'Caches'
                    } elseif ($HOME) {
                        $cacheRoot = Join-Path $HOME '.cache'
                    } else {
                        $cacheRoot = [System.IO.Path]::GetTempPath()
                    }
                }
                $predictorCacheDir = Join-Path (Join-Path $cacheRoot 'wazgo') 'predictor'
                $predictorDll = Join-Path $predictorCacheDir "wazgo-predictor-$predictorHash.dll"

                try {
                    if (-not (Test-Path -LiteralPath $predictorDll -PathType Leaf)) {
                        $predictorSource = & $loadPredictorSource
                        $predictorRefs = @(
                            'System.Management.Automation',
                            'System.Collections',
                            'System.Console',
                            'System.Diagnostics.Process',
                            'System.Threading',
                            'System.Threading.Thread',
                            'System.ComponentModel.Primitives'
                        )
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
                    # Assembly.LoadFrom loads the cached DLL in ~3ms vs ~110ms for Add-Type -Path.
                    $null = [System.Reflection.Assembly]::LoadFrom($predictorDll)
                } catch {
                    Remove-Item -LiteralPath $predictorDll -Force -ErrorAction SilentlyContinue
                    if (-not $predictorSource) {
                        $predictorSource = & $loadPredictorSource
                    }
                    if (-not $predictorRefs) {
                        $predictorRefs = @(
                            'System.Management.Automation',
                            'System.Collections',
                            'System.Console',
                            'System.Diagnostics.Process',
                            'System.Threading',
                            'System.Threading.Thread',
                            'System.ComponentModel.Primitives'
                        )
                    }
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
                $predictionView = $env:WAZGO_PREDICTOR_VIEW
                if ([string]::IsNullOrWhiteSpace($predictionView)) {
                    # Auto suggestions are non-modal: opt into the native list
                    # instead of intercepting spaces with the fancy popup.
                    if (-not $script:wazgoUseFancyMenu -or $env:WAZGO_MENU_AUTO -eq '1') {
                        $predictionView = 'ListView'
                    } else {
                        $predictionView = 'InlineView'
                    }
                }
                $setReadLineOptions = @{}
                if ($readLineOptions.PredictionSource -eq 'History') {
                    $setReadLineOptions['PredictionSource'] = 'HistoryAndPlugin'
                } elseif ($readLineOptions.PredictionSource -notmatch 'Plugin') {
                    $setReadLineOptions['PredictionSource'] = 'Plugin'
                }
                if ($readLineOptions.PredictionViewStyle -ne $predictionView) {
                    $setReadLineOptions['PredictionViewStyle'] = $predictionView
                }

                $colors = @{}
                $useTrueColor = $env:WAZGO_TRUECOLOR -ne '0'
                if (-not $readLineOptions.ListPredictionColor) {
                    $colors['ListPredictionColor'] = if ($useTrueColor) { "$([char]27)[38;2;156;160;168m" } else { "$([char]27)[38;5;247m" }
                }
                if (-not $readLineOptions.ListPredictionSelectedColor) {
                    $colors['ListPredictionSelectedColor'] = if ($useTrueColor) { "$([char]27)[48;2;47;47;51m$([char]27)[38;2;245;245;247m" } else { "$([char]27)[48;5;237m$([char]27)[97m" }
                }
                if (-not $readLineOptions.ListPredictionTooltipColor) {
                    $colors['ListPredictionTooltipColor'] = if ($useTrueColor) { "$([char]27)[38;2;118;122;130m" } else { "$([char]27)[38;5;243m" }
                }
                if (-not $readLineOptions.InlinePredictionColor) {
                    $colors['InlinePredictionColor'] = if ($useTrueColor) { "$([char]27)[38;2;112;116;124m" } else { "$([char]27)[38;5;242m" }
                }
                if ($colors.Count -gt 0) {
                    $setReadLineOptions['Colors'] = $colors
                }
                if ($setReadLineOptions.Count -gt 0) {
                    Set-PSReadLineOption @setReadLineOptions -ErrorAction Stop
                }
            }
        }
    } catch {
        # Prediction is an enhancement, never a shell startup blocker. It can
        # legitimately fail in redirected consoles or older PowerShell builds.
    }
}
}

$global:_wazgoDeferredInit = {
    . $script:wazgoSetupReadLine
    . $script:wazgoSetupPredictor
}
if ($env:WAZGO_DEFER_INIT -eq '0') {
    $initBlock = $global:_wazgoDeferredInit
    $global:_wazgoDeferredInit = $null
    . $initBlock
}
