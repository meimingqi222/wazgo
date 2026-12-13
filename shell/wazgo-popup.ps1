# --- Warp-style completion popup ---
# PSReadLine's native completion menu cannot color or structure individual
# candidates. When fancy mode is enabled (the default), Tab runs a small modal
# completion loop owned by wazgo: it queries the registered completers through
# CompleteInput, renders a bordered ANSI popup below the input, and consumes
# navigation/editing keys until a candidate is accepted or the popup is closed.
# This is still an in-terminal inline popup, not a terminal-owned floating
# overlay like Warp's UI.
$script:wazgoCharWidth = {
    param($ch)
    $code = [int][char]$ch
    if (($code -ge 0x1100 -and $code -le 0x115f) -or
            ($code -ge 0x2e80 -and $code -le 0xa4cf) -or
            ($code -ge 0xac00 -and $code -le 0xd7a3) -or
            ($code -ge 0xf900 -and $code -le 0xfaff) -or
            ($code -ge 0xfe30 -and $code -le 0xfe6f) -or
            ($code -ge 0xff00 -and $code -le 0xff60) -or
            ($code -ge 0xffe0 -and $code -le 0xffe6)) {
        return 2
    }
    return 1
}

$script:wazgoDisplayWidth = {
    param($text)
    if ($null -eq $text) {
        return 0
    }
    $width = 0
    foreach ($ch in ([string]$text).ToCharArray()) {
        $width += & $script:wazgoCharWidth $ch
    }
    return $width
}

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

    $textWidth = & $script:wazgoDisplayWidth $text
    if ($textWidth -le $width) {
        return $text + (' ' * ($width - $textWidth))
    }
    if ($width -eq 1) {
        return [string][char]0x2026
    }

    $builder = [System.Text.StringBuilder]::new()
    $usedWidth = 0
    foreach ($ch in $text.ToCharArray()) {
        $charWidth = & $script:wazgoCharWidth $ch
        if ($usedWidth + $charWidth -gt ($width - 1)) {
            break
        }
        [void]$builder.Append($ch)
        $usedWidth += $charWidth
    }
    return $builder.ToString() + [char]0x2026 + (' ' * ($width - $usedWidth - 1))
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
    $maxPopupWidth = [Math]::Min(88, $consoleWidth - 2)
    if ($maxPopupWidth -lt 34 -or $candidates.Count -eq 0) {
        return 0
    }

    $esc = [char]27
    $reset = "$esc[0m"
    $borderColor = "$esc[38;5;240m"
    $rowBackground = "$esc[48;5;235m"
    $candidateColor = "$esc[38;5;252m"
    $descriptionColor = "$esc[38;5;245m"
    $directoryColor = "$esc[38;5;81m"
    $fileColor = "$esc[38;5;180m"
    $optionColor = "$esc[38;5;114m"
    $commandColor = "$esc[38;5;110m"
    $selectedStyle = "$esc[48;5;238m$esc[97m"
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

    $items = @()
    $maxNameWidth = 0
    $maxDescriptionWidth = 0
    for ($i = $start; $i -le $end; $i++) {
        $candidate = $candidates[$i]
        $name = ([string]$candidate.ListItemText).Replace("`r", ' ').Replace("`n", ' ')
        $description = ([string]$candidate.ToolTip).Replace("`r", ' ').Replace("`n", ' ')
        if ($description -eq $name -or $description -eq [string]$candidate.CompletionText) {
            $description = ''
        }
        if ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderContainer) {
            # PowerShell's filesystem tooltip is only the absolute path, which
            # duplicates the candidate visually and makes the menu uselessly wide.
            $description = 'directory'
        } elseif ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderItem) {
            $description = 'file'
        }

        $nameWidth = & $script:wazgoDisplayWidth $name
        $descriptionWidth = & $script:wazgoDisplayWidth $description
        if ($nameWidth -gt $maxNameWidth) {
            $maxNameWidth = $nameWidth
        }
        if ($descriptionWidth -gt $maxDescriptionWidth) {
            $maxDescriptionWidth = $descriptionWidth
        }
        $items += [pscustomobject]@{
            Candidate = $candidate
            Name = $name
            Description = $description
        }
    }

    $nameWidth = [Math]::Min(28, [Math]::Max(4, $maxNameWidth))
    $descriptionWidth = [Math]::Min(52, $maxDescriptionWidth)
    if ($maxDescriptionWidth -eq 0) {
        $descriptionWidth = 0
    }
    $contentWidth = $nameWidth + 3
    if ($descriptionWidth -gt 0) {
        $contentWidth = $nameWidth + $descriptionWidth + 4
    }

    $availableContentWidth = $maxPopupWidth - 2
    if ($contentWidth -gt $availableContentWidth) {
        $excess = $contentWidth - $availableContentWidth
        if ($descriptionWidth -gt 10) {
            $cut = [Math]::Min($excess, $descriptionWidth - 10)
            $descriptionWidth -= $cut
            $excess -= $cut
        }
        if ($excess -gt 0) {
            $nameWidth = [Math]::Max(8, $nameWidth - $excess)
        }
        $contentWidth = $nameWidth + 3
        if ($descriptionWidth -gt 0) {
            $contentWidth = $nameWidth + $descriptionWidth + 4
        }
    }
    $popupWidth = [Math]::Min($maxPopupWidth, $contentWidth + 2)

    $rows = @()
    $rows += $boxTopLeft + (([string]$boxHorizontal) * ($popupWidth - 2)) + $boxTopRight

    for ($itemIndex = 0; $itemIndex -lt $items.Count; $itemIndex++) {
        $i = $start + $itemIndex
        $item = $items[$itemIndex]
        $candidate = $item.Candidate
        $name = & $script:wazgoPadOrTrim $item.Name $nameWidth
        $description = ''
        if ($descriptionWidth -gt 0) {
            $description = & $script:wazgoPadOrTrim $item.Description $descriptionWidth
        }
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

        $plainContent = ' ' + $icon + ' ' + $name
        if ($descriptionWidth -gt 0) {
            $plainContent += ' ' + $description
        }
        if ($i -eq $selected) {
            $rows += $borderColor + $boxVertical + $reset + $selectedStyle + $plainContent + $reset + $borderColor + $boxVertical + $reset
        } else {
            $row = $borderColor + $boxVertical + $reset + $rowBackground + ' ' + $iconColor + $icon +
                $rowBackground + ' ' + $candidateColor + $name + $rowBackground
            if ($descriptionWidth -gt 0) {
                $row += ' ' + $descriptionColor + $description + $rowBackground
            }
            $rows += $row + $reset + $borderColor + $boxVertical + $reset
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
    # Erase PSReadLine's automatic prediction rows below the input before
    # drawing. The compact popup would otherwise leave the right edge of an
    # existing ListView visible beside it. This does not scroll the terminal.
    & $script:wazgoWritePopupText ([string]$esc + '[0J')
    & $script:wazgoWritePopupText ("`r`n" + ($rows -join "`r`n"))
    # Writing below the visible bottom scrolls the terminal. In that case the
    # input line itself moved up, so restore the scroll-adjusted position rather
    # than the stale original coordinate; otherwise each repaint starts lower
    # and leaves the hollow duplicate boxes seen near the bottom of the screen.
    $logicalBottom = $top + $rows.Count
    $scrolledRows = [Math]::Max(0, $logicalBottom - [Console]::CursorTop)
    [Console]::SetCursorPosition($left, [Math]::Max(0, $top - $scrolledRows))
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
    $logicalBottom = $top + $lineCount
    $scrolledRows = [Math]::Max(0, $logicalBottom - [Console]::CursorTop)
    [Console]::SetCursorPosition($left, [Math]::Max(0, $top - $scrolledRows))
}

$script:wazgoGetCompletionState = {
    $line = $null
    $cursor = $null
    [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
    $completion = [System.Management.Automation.CommandCompletion]::CompleteInput($line, $cursor, $null)
    $candidates = @()
    if ($completion -and $completion.CompletionMatches) {
        # CompleteInput aggregates PowerShell's filesystem completion, wazgo,
        # and any user/module completers. Those sources often return the same
        # path with different CompletionText quoting or prefixes; dedupe by the
        # visible ListItemText so the popup never appears to select two rows.
        $uniqueCandidates = [System.Collections.ArrayList]::new()
        $seenCandidates = @{}
        foreach ($candidate in @($completion.CompletionMatches)) {
            $key = [string]$candidate.ListItemText
            if ([string]::IsNullOrWhiteSpace($key)) {
                $key = [string]$candidate.CompletionText
            }
            $key = $key.Trim().TrimEnd('\', '/').ToLowerInvariant()
            if ([string]::IsNullOrWhiteSpace($key)) {
                continue
            }
            if ($seenCandidates.ContainsKey($key)) {
                $existingIndex = $seenCandidates[$key]
                $existing = $uniqueCandidates[$existingIndex]
                $existingToolTip = [string]$existing.ToolTip
                $newToolTip = [string]$candidate.ToolTip
                $existingIsPlainPath = $existingToolTip -match '^([A-Za-z]:[\\/]|\\\\|\.?[\\/]|~[\\/])'
                $newIsUsefulDescription = -not [string]::IsNullOrWhiteSpace($newToolTip) -and
                    $newToolTip -ne [string]$candidate.ListItemText -and
                    $newToolTip -notmatch '^([A-Za-z]:[\\/]|\\\\|\.?[\\/]|~[\\/])'
                if ($existingIsPlainPath -and $newIsUsefulDescription) {
                    $uniqueCandidates[$existingIndex] = $candidate
                }
                continue
            }
            $seenCandidates[$key] = $uniqueCandidates.Count
            [void]$uniqueCandidates.Add($candidate)
        }
        $candidates = @($uniqueCandidates)
    }
    return @{
        Line = $line
        Cursor = $cursor
        Completion = $completion
        Candidates = $candidates
    }
}

$script:wazgoInvokeCompletionPopup = {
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
                $completionText = $candidate.CompletionText
                if ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderContainer) {
                    # Native directory completion omits the trailing separator.
                    # Add it inside any closing quote so completion immediately
                    # continues into the directory instead of re-completing the
                    # directory itself forever (especially empty directories).
                    $separator = [string][System.IO.Path]::DirectorySeparatorChar
                    if ($completionText.Length -gt 1 -and
                            ($completionText.EndsWith("'") -or $completionText.EndsWith('"'))) {
                        $quote = $completionText.Substring($completionText.Length - 1)
                        $inside = $completionText.Substring(0, $completionText.Length - 1)
                        if (-not ($inside.EndsWith('/') -or $inside.EndsWith('\'))) {
                            $inside += $separator
                        }
                        $completionText = $inside + $quote
                    } elseif (-not ($completionText.EndsWith('/') -or $completionText.EndsWith('\'))) {
                        $completionText += $separator
                    }
                }
                [Microsoft.PowerShell.PSConsoleReadLine]::Replace(
                    $state.Completion.ReplacementIndex,
                    $state.Completion.ReplacementLength,
                    $completionText)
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
                if ($state.Cursor -gt 0) {
                    # Use buffer replacement rather than editing functions:
                    # Insert/BackwardDeleteChar go through PSReadLine's key
                    # pipeline and redraw automatic predictions on top of this popup.
                    [Microsoft.PowerShell.PSConsoleReadLine]::Replace($state.Cursor - 1, 1, '')
                }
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
                [Microsoft.PowerShell.PSConsoleReadLine]::Replace($state.Cursor, 0, [string]$key.KeyChar)
                $state = & $script:wazgoGetCompletionState
                $selected = 0
                $popupLines = 0
                if ($state.Candidates.Count -eq 0) {
                    $done = $true
                }
            }
        }
}
