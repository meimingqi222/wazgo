# wazgo — command prediction + completion for bash
# Usage: eval "$(wazgo init bash)"

export WAZGO_SESSION_ID="${WAZGO_SESSION_ID:-$(command wazgo session-id)}"

# --- Record commands via PROMPT_COMMAND ---
_wazgo_last_cmd=""
_wazgo_record() {
    local exit_code=$?
    local cmd
    cmd=$(HISTTIMEFORMAT= history 1 | sed 's/^ *[0-9]* *//')
    if [[ -n "${cmd// /}" && "$cmd" != "$_wazgo_last_cmd" && "$cmd" != wazgo* ]]; then
        # Subshell-wrapped so the job never appears in bash's job table:
        # otherwise every prompt prints a noisy "[1]+ Done ..." notification.
        (command wazgo record --cwd "$PWD" --session "$WAZGO_SESSION_ID" --exit-code "$exit_code" -- "$cmd" &>/dev/null &)
        _wazgo_last_cmd="$cmd"
    fi
    return "$exit_code"
}
if declare -p PROMPT_COMMAND 2>/dev/null | grep -q 'declare -a'; then
    PROMPT_COMMAND=(_wazgo_record "${PROMPT_COMMAND[@]}")
else
    PROMPT_COMMAND="_wazgo_record${PROMPT_COMMAND:+;$PROMPT_COMMAND}"
fi
shopt -s histappend

# --- Ctrl-Space: fill prediction into the readline buffer ---
_wazgo_fill_prediction() {
    local prediction
    if [[ -z "${READLINE_LINE// /}" ]]; then
        prediction=$(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell bash 2>/dev/null)
    else
        prediction=$(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell bash --prefix "$READLINE_LINE" --fast 2>/dev/null)
    fi
    if [[ -n "$prediction" && "$prediction" != "$READLINE_LINE" ]]; then
        READLINE_LINE="$prediction"
        READLINE_POINT=${#READLINE_LINE}
    fi
}
bind -x '"\C-@": _wazgo_fill_prediction' 2>/dev/null || bind -x '"\C-x\C-p": _wazgo_fill_prediction'
bind -x '"\C-x\C-p": _wazgo_fill_prediction'

# --- Spec-driven completion ---
# Bash/Readline cannot render per-candidate descriptions separately from the
# inserted text. These settings are the closest native UX: show ambiguous
# candidates immediately and mark/color file types in the list. Set
# WAZGO_BASH_READLINE=0 before loading this file to leave Readline settings unchanged.
if [[ "${WAZGO_BASH_READLINE:-1}" != "0" ]]; then
    bind 'set show-all-if-ambiguous on' 2>/dev/null
    bind 'set visible-stats on' 2>/dev/null
    bind 'set mark-directories on' 2>/dev/null
    bind 'set mark-symlinked-directories on' 2>/dev/null
    bind 'set colored-stats on' 2>/dev/null
fi

# wazgo owns completion for commands it has specs for, so bash-completion or
# other command-specific hooks do not silently shadow its candidates. Set
# WAZGO_BASH_COMPLETIONS=0 before loading this file to keep existing command
# completions and use wazgo only as the default fallback.
typeset -a _WAZGO_SPEC_COMMANDS
_WAZGO_SPEC_COMMANDS=(
__WAZGO_SPEC_COMMANDS__
)

_wazgo_complete_handler() {
    local line="${COMP_LINE:0:COMP_POINT}"
    local -a results
    mapfile -t results < <(command wazgo complete --cwd "$PWD" --format simple --shell bash -- "$line" 2>/dev/null)
    local cur="${COMP_WORDS[COMP_CWORD]}"
    if [[ "$cur" == -*=* ]]; then
        # `=` is in the default COMP_WORDBREAKS, but users can remove it and
        # quotes/escaping also change which fragment readline replaces.  wazgo
        # returns only the value in bash mode; restore the option prefix when
        # Bash will replace the entire `--option=value` word.
        local prefix="${cur%%=*}="
        local i
        for i in "${!results[@]}"; do
            [[ "${results[i]}" == "$prefix"* ]] || results[i]="$prefix${results[i]}"
        done
    fi
    COMPREPLY=("${results[@]}")
}
if [[ "${WAZGO_BASH_COMPLETIONS:-1}" != "0" ]]; then
    complete -o nospace -o filenames -F _wazgo_complete_handler "${_WAZGO_SPEC_COMMANDS[@]}" 2>/dev/null
fi
complete -o nospace -o filenames -D -F _wazgo_complete_handler 2>/dev/null
