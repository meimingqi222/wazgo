# --- Warp-style completion popup ---
# PSReadLine's native completion menu cannot color or structure individual
# candidates. When fancy mode is enabled (the default), Tab runs a small modal
# completion loop owned by wazgo: it queries the registered completers through
# CompleteInput, renders a bordered Warp-styled ANSI card below the active
# token, and consumes navigation/editing keys until accepted or dismissed.
# Up/Down and Shift+Tab move, Enter inserts the selection and closes, and
# plain Tab inserts it and continues with the next argument (like zsh/Warp:
# claude -> mcp -> add), staying open while the next argument has candidates.
# Note: non-ASCII glyphs are constructed via [char]0x.... so the script stays
# pure ASCII even when evaluated on legacy code pages before switching to UTF-8.

$script:wazgoDisplayWidth = {
    param([string]$text)
    if ([string]::IsNullOrEmpty($text)) {
        return 0
    }
    $width = 0
    for ($idx = 0; $idx -lt $text.Length; $idx++) {
        $code = [int]$text[$idx]
        if ($code -ge 0x1100 -and (
                $code -le 0x115f -or
                ($code -ge 0x2e80 -and $code -le 0xa4cf) -or
                ($code -ge 0xac00 -and $code -le 0xd7a3) -or
                ($code -ge 0xf900 -and $code -le 0xfaff) -or
                ($code -ge 0xfe30 -and $code -le 0xfe6f) -or
                ($code -ge 0xff00 -and $code -le 0xff60) -or
                ($code -ge 0xffe0 -and $code -le 0xffe6))) {
            $width += 2
        } else {
            $width += 1
        }
    }
    return $width
}

$script:wazgoFitColumns = {
    param([string]$text, [int]$maxCols)
    if ($maxCols -le 0 -or [string]::IsNullOrEmpty($text)) {
        return @{ Text = ''; UsedWidth = 0; Truncated = (-not [string]::IsNullOrEmpty($text)) }
    }
    $builder = [System.Text.StringBuilder]::new($text.Length)
    $used = 0
    $truncated = $false
    for ($idx = 0; $idx -lt $text.Length; $idx++) {
        $ch = $text[$idx]
        $code = [int]$ch
        $cw = 1
        if ($code -ge 0x1100 -and (
                $code -le 0x115f -or
                ($code -ge 0x2e80 -and $code -le 0xa4cf) -or
                ($code -ge 0xac00 -and $code -le 0xd7a3) -or
                ($code -ge 0xf900 -and $code -le 0xfaff) -or
                ($code -ge 0xfe30 -and $code -le 0xfe6f) -or
                ($code -ge 0xff00 -and $code -le 0xff60) -or
                ($code -ge 0xffe0 -and $code -le 0xffe6))) {
            $cw = 2
        }
        if ($used + $cw -gt $maxCols) {
            $truncated = $true
            break
        }
        [void]$builder.Append($ch)
        $used += $cw
    }
    return @{ Text = $builder.ToString(); UsedWidth = $used; Truncated = $truncated }
}

$script:wazgoFormatCandidateName = {
    param(
        [string]$name,
        [int]$colWidth,
        [string]$typedPrefix,
        [string]$rowBg,
        [string]$matchStyle,
        [string]$restStyle
    )
    $fit = & $script:wazgoFitColumns $name $colWidth
    $visible = $fit.Text
    $used = $fit.UsedWidth
    if ($fit.Truncated -and $colWidth -ge 2) {
        $fitShort = & $script:wazgoFitColumns $name ($colWidth - 1)
        $visible = $fitShort.Text + [char]0x2026
        $used = $fitShort.UsedWidth + 1
    }
    $pad = if ($used -lt $colWidth) { ' ' * ($colWidth - $used) } else { '' }

    if (-not [string]::IsNullOrEmpty($typedPrefix)) {
        if ($visible.Length -ge $typedPrefix.Length -and
                $visible.StartsWith($typedPrefix, [System.StringComparison]::OrdinalIgnoreCase)) {
            $matched = $visible.Substring(0, $typedPrefix.Length)
            $rest = $visible.Substring($typedPrefix.Length)
            return $rowBg + $matchStyle + $matched + $rowBg + $restStyle + $rest + $pad
        }
        # Fuzzy subsequence highlighting (case-insensitive) with run coalescing.
        $qLower = $typedPrefix.ToLowerInvariant()
        $vLower = $visible.ToLowerInvariant()
        $qi = 0
        $qLen = $qLower.Length
        $vLen = $vLower.Length
        $flags = [bool[]]::new($vLen)
        for ($vi = 0; $vi -lt $vLen -and $qi -lt $qLen; $vi++) {
            if ($vLower[$vi] -eq $qLower[$qi]) {
                $flags[$vi] = $true
                $qi++
            }
        }
        if ($qi -eq $qLen) {
            $sb = [System.Text.StringBuilder]::new($vLen + 32)
            $inMatch = $false
            for ($vi = 0; $vi -lt $vLen; $vi++) {
                if ($flags[$vi] -ne $inMatch) {
                    $inMatch = $flags[$vi]
                    if ($inMatch) {
                        [void]$sb.Append($rowBg).Append($matchStyle)
                    } else {
                        [void]$sb.Append($rowBg).Append($restStyle)
                    }
                } elseif ($vi -eq 0) {
                    [void]$sb.Append($rowBg).Append($restStyle)
                }
                [void]$sb.Append($visible[$vi])
            }
            if ($inMatch) {
                [void]$sb.Append($rowBg).Append($restStyle)
            }
            [void]$sb.Append($pad)
            return $sb.ToString()
        }
    }
    return $rowBg + $restStyle + $visible + $pad
}

$script:wazgoFormatDescription = {
    param(
        [string]$desc,
        [int]$colWidth,
        [bool]$useTrueColor,
        [bool]$isSelected,
        [string]$rowBg,
        [string]$descColor
    )
    if ($colWidth -le 0) {
        return ''
    }
    if ([string]::IsNullOrEmpty($desc)) {
        return $rowBg + (' ' * $colWidth)
    }

    $fit = & $script:wazgoFitColumns $desc $colWidth
    if (-not $fit.Truncated) {
        $pad = if ($fit.UsedWidth -lt $colWidth) { ' ' * ($colWidth - $fit.UsedWidth) } else { '' }
        return $rowBg + $descColor + $fit.Text + $pad
    }

    if (-not $useTrueColor -or $colWidth -lt 6) {
        $fitShort = & $script:wazgoFitColumns $desc ($colWidth - 1)
        $pad = if (($fitShort.UsedWidth + 1) -lt $colWidth) { ' ' * ($colWidth - $fitShort.UsedWidth - 1) } else { '' }
        return $rowBg + $descColor + $fitShort.Text + [char]0x2026 + $pad
    }

    # Warp-style smooth fade-out across the trailing characters into the row background.
    $visible = $fit.Text
    $fadeCount = [Math]::Min(5, [Math]::Max(1, $visible.Length - 1))
    $solidLen = $visible.Length - $fadeCount
    $solidPart = if ($solidLen -gt 0) { $visible.Substring(0, $solidLen) } else { '' }
    $fadePart = $visible.Substring($solidLen)

    $esc = [char]27
    if ($isSelected) {
        $sr = 166; $sg = 170; $sb = 179
        $er = 54;  $eg = 54;  $eb = 58
    } else {
        $sr = 132; $sg = 136; $sb = 146
        $er = 36;  $eg = 36;  $eb = 40
    }

    $sbOut = [System.Text.StringBuilder]::new($visible.Length + 96)
    [void]$sbOut.Append($rowBg)
    if ($solidPart.Length -gt 0) {
        [void]$sbOut.Append($descColor)
        [void]$sbOut.Append($solidPart)
    }
    for ($fi = 0; $fi -lt $fadePart.Length; $fi++) {
        $t = ($fi + 1.0) / ($fadePart.Length + 0.6)
        $r = [int][Math]::Round($sr + ($er - $sr) * $t)
        $g = [int][Math]::Round($sg + ($eg - $sg) * $t)
        $b = [int][Math]::Round($sb + ($eb - $sb) * $t)
        [void]$sbOut.Append("$esc[38;2;$r;$g;${b}m")
        [void]$sbOut.Append($fadePart[$fi])
    }
    if ($fit.UsedWidth -lt $colWidth) {
        [void]$sbOut.Append((' ' * ($colWidth - $fit.UsedWidth)))
    }
    return $sbOut.ToString()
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
    param($candidates, $selected, $typedLength, $typedWord)
    $consoleWidth = [Console]::WindowWidth
    $maxPopupWidth = [Math]::Min(78, $consoleWidth - 2)
    if ($maxPopupWidth -lt 32 -or $candidates.Count -eq 0) {
        return 0
    }

    $esc = [char]27
    $reset = "$esc[0m"
    $useTrueColor = $env:WAZGO_TRUECOLOR -ne '0'

    if ($useTrueColor) {
        $borderColor = "$esc[38;2;72;72;78m"
        $scrollThumbColor = "$esc[38;2;130;134;144m"
        $rowBg = "$esc[48;2;34;34;38m"
        $selectedBg = "$esc[48;2;52;52;58m"
        $badgeBg = "$esc[48;2;54;54;60m"
        $badgeSelectedBg = "$esc[48;2;68;68;76m"
        $matchStyle = "$esc[1m$esc[38;2;248;248;252m"
        $matchSelectedStyle = "$esc[1m$esc[38;2;255;255;255m"
        $nameStyle = "$esc[22m$esc[38;2;196;200;208m"
        $nameSelectedStyle = "$esc[22m$esc[38;2;232;235;242m"
        $descColor = "$esc[22m$esc[38;2;132;136;146m"
        $descSelectedColor = "$esc[22m$esc[38;2;166;170;179m"
        $commandBadgeFg = "$esc[38;2;186;190;198m"
        $optionBadgeFg = "$esc[38;2;152;195;121m"
        $directoryBadgeFg = "$esc[38;2;125;196;228m"
        $fileBadgeFg = "$esc[38;2;215;186;125m"
    } else {
        $borderColor = "$esc[38;5;240m"
        $scrollThumbColor = "$esc[38;5;248m"
        $rowBg = "$esc[48;5;235m"
        $selectedBg = "$esc[48;5;238m"
        $badgeBg = "$esc[48;5;237m"
        $badgeSelectedBg = "$esc[48;5;240m"
        $matchStyle = "$esc[1m$esc[97m"
        $matchSelectedStyle = "$esc[1m$esc[97m"
        $nameStyle = "$esc[22m$esc[38;5;250m"
        $nameSelectedStyle = "$esc[22m$esc[38;5;254m"
        $descColor = "$esc[22m$esc[38;5;244m"
        $descSelectedColor = "$esc[22m$esc[38;5;249m"
        $commandBadgeFg = "$esc[38;5;250m"
        $optionBadgeFg = "$esc[38;5;114m"
        $directoryBadgeFg = "$esc[38;5;81m"
        $fileBadgeFg = "$esc[38;5;180m"
    }

    $boxTopLeft = [char]0x256d
    $boxTopRight = [char]0x256e
    $boxBottomLeft = [char]0x2570
    $boxBottomRight = [char]0x256f
    $boxVertical = [char]0x2502
    $boxVerticalHeavy = [char]0x2503
    $boxHorizontal = [char]0x2500
    $middleDot = [char]0x00b7

    $typedPrefix = ''
    if (-not [string]::IsNullOrEmpty($typedWord)) {
        $typedPrefix = $typedWord.TrimStart("'", '"')
    }

    $maxRows = 8
    if ($selected -lt 0) {
        $selected = 0
    }
    $start = 0
    if ($selected -ge $maxRows) {
        $start = $selected - $maxRows + 1
    }
    $end = [Math]::Min($candidates.Count - 1, $start + $maxRows - 1)
    $visibleCount = $end - $start + 1

    # Compute scrollbar thumb window along the right border when scrollable.
    $hasScrollbar = $candidates.Count -gt $maxRows
    $thumbStart = -1
    $thumbEnd = -1
    if ($hasScrollbar) {
        $thumbSize = [Math]::Max(1, [int][Math]::Round(($visibleCount * $visibleCount) / [double]$candidates.Count))
        $maxTop = [Math]::Max(1, $candidates.Count - $visibleCount)
        $thumbStart = [int][Math]::Round(($start / [double]$maxTop) * ($visibleCount - $thumbSize))
        $thumbEnd = $thumbStart + $thumbSize - 1
    }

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
            $description = 'directory'
        } elseif ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderItem) {
            $description = 'file'
        }

        $nw = & $script:wazgoDisplayWidth $name
        $dw = & $script:wazgoDisplayWidth $description
        if ($nw -gt $maxNameWidth) {
            $maxNameWidth = $nw
        }
        if ($dw -gt $maxDescriptionWidth) {
            $maxDescriptionWidth = $dw
        }
        $items += [pscustomobject]@{
            Candidate = $candidate
            Name = $name
            Description = $description
        }
    }

    # Inner row layout: " " + [2-col badge] + " " + name + ("  " + desc) + " "
    $nameWidth = [Math]::Min(26, [Math]::Max(4, $maxNameWidth))
    $descriptionWidth = if ($maxDescriptionWidth -gt 0) { [Math]::Min(40, $maxDescriptionWidth) } else { 0 }
    $fixedCols = 5 # leading space + 2-col badge + space + trailing space
    $descGap = if ($descriptionWidth -gt 0) { 2 } else { 0 }
    $contentWidth = $fixedCols + $nameWidth + $descGap + $descriptionWidth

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
        $contentWidth = $fixedCols + $nameWidth + $descGap + $descriptionWidth
    }
    $popupWidth = [Math]::Min($maxPopupWidth, $contentWidth + 2)
    $innerWidth = $popupWidth - 2
    $horizontalBar = ([string]$boxHorizontal) * $innerWidth

    $rows = [System.Collections.Generic.List[string]]::new($visibleCount + 2)
    $rows.Add($borderColor + $boxTopLeft + $horizontalBar + $boxTopRight + $reset)

    for ($itemIndex = 0; $itemIndex -lt $items.Count; $itemIndex++) {
        $i = $start + $itemIndex
        $item = $items[$itemIndex]
        $candidate = $item.Candidate
        $isSelected = ($i -eq $selected)

        $badge = '<>'
        $badgeFg = $commandBadgeFg
        if ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderContainer) {
            $badge = '[]'
            $badgeFg = $directoryBadgeFg
        } elseif ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderItem) {
            $badge = ([string]$middleDot) + ([string]$middleDot)
            $badgeFg = $fileBadgeFg
        } elseif ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ParameterName) {
            $badge = '--'
            $badgeFg = $optionBadgeFg
        }

        $bg = if ($isSelected) { $selectedBg } else { $rowBg }
        $bBg = if ($isSelected) { $badgeSelectedBg } else { $badgeBg }
        $mStyle = if ($isSelected) { $matchSelectedStyle } else { $matchStyle }
        $nStyle = if ($isSelected) { $nameSelectedStyle } else { $nameStyle }
        $dColor = if ($isSelected) { $descSelectedColor } else { $descColor }

        $formattedName = & $script:wazgoFormatCandidateName $item.Name $nameWidth $typedPrefix $bg $mStyle $nStyle
        $formattedDesc = ''
        if ($descriptionWidth -gt 0) {
            $formattedDesc = $bg + '  ' + (& $script:wazgoFormatDescription $item.Description $descriptionWidth $useTrueColor $isSelected $bg $dColor)
        }

        $rightBorder = if ($hasScrollbar -and $itemIndex -ge $thumbStart -and $itemIndex -le $thumbEnd) {
            $scrollThumbColor + $boxVerticalHeavy
        } else {
            $borderColor + $boxVertical
        }

        $row = $borderColor + $boxVertical +
            $bg + ' ' +
            $bBg + $badgeFg + $badge +
            $bg + ' ' +
            $formattedName +
            $formattedDesc +
            $bg + ' ' +
            $reset + $rightBorder + $reset
        $rows.Add($row)
    }

    $rows.Add($borderColor + $boxBottomLeft + $horizontalBar + $boxBottomRight + $reset)

    $cursorLeft = [Console]::CursorLeft
    if ($typedLength -gt 0) {
        $tokenStart = [Math]::Max(0, $cursorLeft - $typedLength)
    } else {
        $tokenStart = $cursorLeft
    }
    # Shift slightly left so the candidate text column aligns right under the typed token,
    # matching Warp's visual alignment where the badge sits just to the left of the word.
    $alignedStart = [Math]::Max(0, $tokenStart - 5)
    $maxIndent = [Math]::Max(0, $consoleWidth - 2 - $popupWidth)
    $indent = [Math]::Min($alignedStart, $maxIndent)
    if ($indent -gt 0) {
        $indentText = ' ' * $indent
        for ($i = 0; $i -lt $rows.Count; $i++) {
            $rows[$i] = $indentText + $rows[$i]
        }
    }

    $left = [Console]::CursorLeft
    $top = [Console]::CursorTop
    # Erase PSReadLine's automatic prediction rows below the input before
    # drawing so no ListView tail leaks out beside the compact card.
    & $script:wazgoWritePopupText ([string]$esc + '[0J')
    & $script:wazgoWritePopupText ("`r`n" + ($rows -join "`r`n"))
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
    $esc = [char]27
    & $script:wazgoWritePopupText ("$esc[s`r`n$esc[0J$esc[u")
}

$script:wazgoGetCompletionState = {
    $line = $null
    $cursor = $null
    [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
    # Windows PowerShell 5.1's CompleteInput throws "Sequence contains no
    # elements" when nothing precedes the cursor (empty line / Tab at
    # column 0); PowerShell 7 returns an empty result instead. Skip the
    # call in that case and treat any other failure as no candidates,
    # rather than surfacing PSReadLine's key-handler error.
    $completion = $null
    if (-not [string]::IsNullOrEmpty($line) -and $cursor -gt 0) {
        try {
            $completion = [System.Management.Automation.CommandCompletion]::CompleteInput($line, $cursor, $null)
        } catch {
            $completion = $null
        }
    }
    $candidates = @()
    if ($completion -and $completion.CompletionMatches) {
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
    if ($cursor -ne $line.Length -or $line.IndexOf("`n") -ge 0 -or [Console]::WindowWidth -lt 40) {
        [Microsoft.PowerShell.PSConsoleReadLine]::MenuComplete()
        return
    }

    $state = & $script:wazgoGetCompletionState
    if ($state.Candidates.Count -eq 0) {
        return
    }

    $extractTypedWord = {
        param($st)
        if ($st.Completion.ReplacementLength -gt 0 -and
                $st.Completion.ReplacementIndex + $st.Completion.ReplacementLength -le $st.Line.Length) {
            return $st.Line.Substring($st.Completion.ReplacementIndex, $st.Completion.ReplacementLength)
        }
        return ''
    }

    $selected = 0
    $typedWord = & $extractTypedWord $state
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
        $typedWord = & $extractTypedWord $state
        $popupLines = & $script:wazgoRenderCompletionPopup $state.Candidates $selected $state.Completion.ReplacementLength $typedWord
        if ($popupLines -eq 0) {
            [Microsoft.PowerShell.PSConsoleReadLine]::MenuComplete()
            return
        }
        $key = [Console]::ReadKey($true)

        if ($key.Key -eq [System.ConsoleKey]::Escape -or
                ($key.Key -eq [System.ConsoleKey]::C -and ($key.Modifiers -band [System.ConsoleModifiers]::Control))) {
            & $script:wazgoClearCompletionPopup $popupLines
            $done = $true
        } elseif ($key.Key -eq [System.ConsoleKey]::UpArrow -or
                ($key.Key -eq [System.ConsoleKey]::Tab -and ($key.Modifiers -band [System.ConsoleModifiers]::Shift))) {
            $selected--
            if ($selected -lt 0) {
                $selected = $state.Candidates.Count - 1
            }
        } elseif ($key.Key -eq [System.ConsoleKey]::DownArrow) {
            $selected++
            if ($selected -ge $state.Candidates.Count) {
                $selected = 0
            }
        } elseif ($key.Key -eq [System.ConsoleKey]::PageUp) {
            $selected = [Math]::Max(0, $selected - 8)
        } elseif ($key.Key -eq [System.ConsoleKey]::PageDown) {
            $selected = [Math]::Min($state.Candidates.Count - 1, $selected + 8)
        } elseif ($key.Key -eq [System.ConsoleKey]::Enter -or $key.Key -eq [System.ConsoleKey]::Tab) {
            # Enter inserts the selection and closes. Plain Tab (like zsh/Warp)
            # inserts it, appends a space, and keeps the popup open on the
            # next argument's candidates when there are any. Shift+Tab is
            # handled above as move-up, so it never reaches this branch.
            $advanceToNext = $key.Key -eq [System.ConsoleKey]::Tab
            $candidate = $state.Candidates[$selected]
            & $script:wazgoClearCompletionPopup $popupLines
            $completionText = $candidate.CompletionText
            if ($candidate.ResultType -eq [System.Management.Automation.CompletionResultType]::ProviderContainer) {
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
            if ($advanceToNext -and
                    $candidate.ResultType -ne [System.Management.Automation.CompletionResultType]::ProviderContainer -and
                    $completionText.Length -gt 0 -and
                    -not $completionText.EndsWith('=') -and
                    -not $completionText.EndsWith('/') -and
                    -not $completionText.EndsWith('\')) {
                # A directory keeps the cursor attached (its separator was
                # appended above), and a trailing '=' keeps it attached to
                # the option value, matching zsh's _wazgo_menu_insert.
                $completionText += ' '
            }
            [Microsoft.PowerShell.PSConsoleReadLine]::Replace(
                $state.Completion.ReplacementIndex,
                $state.Completion.ReplacementLength,
                $completionText)
            if ($advanceToNext) {
                $state = & $script:wazgoGetCompletionState
                $selected = 0
                $popupLines = 0
                if ($state.Candidates.Count -eq 0) {
                    $done = $true
                }
            } else {
                $done = $true
            }
        } elseif (-not ($key.Modifiers -band [System.ConsoleModifiers]::Alt) -and
                $key.Key -in @([ConsoleKey]::LeftArrow, [ConsoleKey]::RightArrow,
                    [ConsoleKey]::Home, [ConsoleKey]::End, [ConsoleKey]::Delete)) {
            # Leave the explicit completion menu and apply ordinary editing
            # to the PSReadLine buffer rather than swallowing these keys.
            & $script:wazgoClearCompletionPopup $popupLines
            $control = $key.Modifiers -band [System.ConsoleModifiers]::Control
            switch ($key.Key) {
                LeftArrow {
                    if ($key.Modifiers -band [System.ConsoleModifiers]::Shift) {
                        if ($control) { [Microsoft.PowerShell.PSConsoleReadLine]::SelectBackwardWord() }
                        else { [Microsoft.PowerShell.PSConsoleReadLine]::SelectBackwardChar() }
                    } elseif ($control) { [Microsoft.PowerShell.PSConsoleReadLine]::BackwardWord() }
                    else { [Microsoft.PowerShell.PSConsoleReadLine]::BackwardChar() }
                }
                RightArrow {
                    if ($key.Modifiers -band [System.ConsoleModifiers]::Shift) {
                        if ($control) { [Microsoft.PowerShell.PSConsoleReadLine]::SelectForwardWord() }
                        else { [Microsoft.PowerShell.PSConsoleReadLine]::SelectForwardChar() }
                    } elseif ($control) { [Microsoft.PowerShell.PSConsoleReadLine]::ForwardWord() }
                    else { [Microsoft.PowerShell.PSConsoleReadLine]::ForwardChar() }
                }
                Home { [Microsoft.PowerShell.PSConsoleReadLine]::BeginningOfLine() }
                End { [Microsoft.PowerShell.PSConsoleReadLine]::EndOfLine() }
                Delete { [Microsoft.PowerShell.PSConsoleReadLine]::DeleteChar() }
            }
            $done = $true
        } elseif ($key.Key -eq [System.ConsoleKey]::Backspace) {
            & $script:wazgoClearCompletionPopup $popupLines
            if ($state.Cursor -gt 0) {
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
