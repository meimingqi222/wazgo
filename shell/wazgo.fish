# wazgo — command prediction + completion for fish
# Usage: wazgo init fish | source

if not set -q WAZGO_SESSION_ID; or test -z "$WAZGO_SESSION_ID"
    set -gx WAZGO_SESSION_ID (command wazgo session-id)
end

# --- Record commands ---
function _wazgo_postexec --on-event fish_postexec
    # Capture first: every fish statement (including set) overwrites $status.
    set -l exit_code $status
    set -l cmd $argv[1]
    if string match -q 'wazgo*' -- $cmd
        return
    end
    command wazgo record --cwd "$PWD" --session "$WAZGO_SESSION_ID" --exit-code "$exit_code" -- "$cmd" &>/dev/null &
    disown 2>/dev/null
end

# --- Ctrl-Space: fill prediction ---
function _wazgo_fill_prediction
    set -l buf (commandline)
    set -l prediction
    if test -z (string trim -- "$buf" | string collect)
        set prediction (command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell fish 2>/dev/null)
    else
        set prediction (command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell fish --prefix "$buf" --fast 2>/dev/null)
    end
    if test -n "$prediction"; and test "$prediction" != "$buf"
        commandline --replace "$prediction"
    end
end
bind ctrl-space _wazgo_fill_prediction 2>/dev/null
bind \cx\cp _wazgo_fill_prediction

# --- Spec-driven completion ---
function _wazgo_complete
    set -l line (commandline --cut-at-cursor)
    command wazgo complete --cwd "$PWD" --shell fish -- "$line" 2>/dev/null | while read -l row
        set -l parts (string split \t -- $row)
        set -l desc ''
        if test (count $parts) -ge 3
            set desc "$parts[3]"
        end
        if test -z "$desc"; and test (count $parts) -ge 2; and test "$parts[2]" != argument
            set desc "$parts[2]"
        end
        if test -n "$parts[1]"; and test -n "$desc"
            echo "$parts[1]"\t"$desc"
        else if test -n "$parts[1]"
            echo "$parts[1]"
        end
    end
end

# --- Warp-inspired pager & autosuggestion theme (session-local) ---
# Set WAZGO_FISH_THEME=0 before loading this file to preserve your existing theme.
if test "$WAZGO_FISH_THEME" != "0"
    set -g fish_pager_color_prefix f8f8fc --bold
    set -g fish_pager_color_completion c4c8d0
    set -g fish_pager_color_description 848892
    set -g fish_pager_color_selected_background --background=323238
    set -g fish_pager_color_selected_prefix ffffff --bold
    set -g fish_pager_color_selected_completion e8ebf2
    set -g fish_pager_color_selected_description a6aab3
    set -g fish_pager_color_progress 9ca0a8 --background=26262a
    set -g fish_color_autosuggestion 70747c
end

# Fish ships extensive native completions for some commands. Fish may merge or
# prefer those where they exist; wazgo supplies consistent spec completions for
# commands without native coverage and file candidates itself (hence -f).
# Set WAZGO_FISH_COMPLETIONS=0 before loading this file to keep existing fish
# completions untouched.
if test "$WAZGO_FISH_COMPLETIONS" != "0"
    for spec in __WAZGO_SPEC_COMMANDS__
        complete -c $spec -f -a '(_wazgo_complete)' 2>/dev/null
    end
    if set -q WAZGO_ALIASES; and not string match -q '{*' -- (string trim -- "$WAZGO_ALIASES")
        for pair in (string split ';' -- "$WAZGO_ALIASES")
            set -l key (string trim -- (string split -m 1 '=' -- "$pair")[1])
            if test -n "$key"
                complete -c $key -f -a '(_wazgo_complete)' 2>/dev/null
            end
        end
    end
end
