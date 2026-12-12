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
    command wazgo complete --cwd "$PWD" -- "$line" 2>/dev/null | while read -l row
        set -l parts (string split \t -- $row)
        if test (count $parts) -ge 3 -a -n "$parts[3]"
            echo "$parts[1]"\t"$parts[3]"
        else if test -n "$parts[1]"
            echo "$parts[1]"
        end
    end
end

complete -c wazgo-fallback -f 2>/dev/null
# Fallback for unknown commands is limited in fish; spec'd commands get rich completions.
for spec in git cargo npm npx yarn pnpm bun docker docker-compose kubectl helm go gh brew ssh curl make cmake python python3 pip pip3 node deno terraform aws gcloud az tar jq tmux rg fd bat eza ffmpeg gpg openssl pass ln cp mv mkdir rm cat grep find sed awk chmod chown kill ls cd vim nvim code htop wget xargs
    complete -c $spec -f -a '(_wazgo_complete)' 2>/dev/null
end
