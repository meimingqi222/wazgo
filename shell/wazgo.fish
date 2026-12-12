# wazgo — command prediction + completion for fish
# Usage: wazgo init fish | source

set -gx WAZGO_SESSION_ID (command wazgo session-id)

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
        set prediction (command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" 2>/dev/null)
    else
        set prediction (command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --prefix "$buf" --fast 2>/dev/null)
    end
    if test -n "$prediction"; and test "$prediction" != "$buf"
        commandline --replace "$prediction"
    end
end
bind ctrl-space _wazgo_fill_prediction 2>/dev/null
bind \cx\cp _wazgo_fill_prediction

# --- Spec-driven completion ---
# Fish dynamically evaluates completion candidates for any command via a
# fallback completion.
function _wazgo_complete
    set -l line (commandline --current-buffer)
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

complete -c wazgo-fallback -f 2>/dev/null
# Fish ships extensive native completions for some commands. Fish may merge or
# prefer those where they exist; wazgo supplies consistent spec completions for
# commands without native coverage and file candidates itself (hence -f).
for spec in __WAZGO_SPEC_COMMANDS__
    complete -c $spec -f -a '(_wazgo_complete)' 2>/dev/null
end
