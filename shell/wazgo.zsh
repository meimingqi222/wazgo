# wazgo — command prediction + completion for zsh
# Usage: eval "$(wazgo init zsh)"

# --- Session setup ---
export WAZGO_SESSION_ID="${WAZGO_SESSION_ID:-$(command wazgo session-id)}"

# --- Record commands after execution ---
typeset -g _WAZGO_LAST_CMD=""

_wazgo_preexec() {
    _WAZGO_LAST_CMD="$1"
    _wazgo_close_pred_fd
}

_wazgo_precmd() {
    local exit_code=$?
    if [[ -n "$_WAZGO_LAST_CMD" ]]; then
        case "$_WAZGO_LAST_CMD" in
            wazgo|wazgo\ *)
                _WAZGO_LAST_CMD=""
                return
                ;;
        esac
        # Synchronous on purpose: the proactive empty-prompt prediction runs
        # immediately after precmd, and backgrounding the record races with it.
        # wazgo record costs ~10ms, imperceptible at prompt time.
        command wazgo record --cwd "$PWD" --session "$WAZGO_SESSION_ID" --exit-code "$exit_code" -- "$_WAZGO_LAST_CMD" &>/dev/null
        _WAZGO_LAST_CMD=""
    fi
    _wazgo_start_async_predict
    _WAZGO_SHOW_PROACTIVE=1
}

autoload -Uz add-zsh-hook
add-zsh-hook preexec _wazgo_preexec
add-zsh-hook precmd _wazgo_precmd

# --- Async prediction prefetch ---
# precmd launches `wazgo predict` in the background with stdout on an fd
# registered with zle -F. While the user reads the fresh empty prompt the
# local tiers answer in ~10ms and even an LLM round-trip (~500ms) usually
# finishes before the first keystroke. The handler fires mid-editing and
# paints the ghost text live, so prediction latency never blocks the prompt.
typeset -g _WAZGO_PRED_FD=""
typeset -g _WAZGO_PRED_REGISTERED=""
typeset -g _WAZGO_ASYNC_PREDICTION=""

# zle -F only works inside a zle widget; calling it from precmd/preexec
# outright crashes zsh. So the fd lifecycle is split: precmd opens the
# process-substitution fd (plain shell, safe), and zle-line-init — always a
# widget — registers the handler.
_wazgo_close_pred_fd() {
    if [[ -n "$_WAZGO_PRED_FD" ]]; then
        # Native zsh close: eval "exec N<&-" inside a zle widget kills the shell.
        exec {_WAZGO_PRED_FD}<&- 2>/dev/null
        _WAZGO_PRED_FD=""
        _WAZGO_PRED_REGISTERED=""
    fi
}

_wazgo_start_async_predict() {
    _wazgo_close_pred_fd
    _WAZGO_ASYNC_PREDICTION=""
    local fd
    exec {fd}< <(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" 2>/dev/null)
    _WAZGO_PRED_FD=$fd
    _WAZGO_PRED_REGISTERED=""
}

_wazgo_register_pred_fd() {
    if [[ -n "$_WAZGO_PRED_FD" && -z "$_WAZGO_PRED_REGISTERED" ]]; then
        zle -F "$_WAZGO_PRED_FD" _wazgo_prediction_ready 2>/dev/null && _WAZGO_PRED_REGISTERED=1
    fi
}

_wazgo_prediction_ready() {
    local fd=$1
    zle -F "$fd" 2>/dev/null
    local pred=""
    IFS= read -r pred <&$fd 2>/dev/null
    exec {fd}<&- 2>/dev/null
    [[ "$fd" == "$_WAZGO_PRED_FD" ]] && _WAZGO_PRED_FD=""
    [[ -z "$pred" ]] && return
    _WAZGO_ASYNC_PREDICTION="$pred"
    # Paint only if the user is still sitting at an empty buffer.
    if [[ -z "${BUFFER// /}" && -z "$POSTDISPLAY" ]]; then
        _WAZGO_SUGGESTION="$pred"
        POSTDISPLAY="$pred"
        region_highlight+=("0 ${#pred} fg=#6c6c6c")
        zle -R 2>/dev/null
    fi
}

# --- Ghost text prediction via ZLE ---
typeset -g _WAZGO_SUGGESTION=""
typeset -g _WAZGO_SHOW_PROACTIVE=""
typeset -g _WAZGO_MIN_CHARS=2
typeset -g _WAZGO_LAST_BUFFER=""

_wazgo_suggest() {
    _WAZGO_SUGGESTION=""
    POSTDISPLAY=""
    region_highlight=("${(@)region_highlight:#*fg=#6c6c6c*}")

    local buf="$BUFFER"
    local prediction

    if [[ -z "${buf// /}" ]]; then
        # Empty buffer: instant local-tier prediction synchronously; the LLM
        # tier never blocks here because the async prefetch started in precmd
        # repaints the ghost text via zle -F when it lands.
        prediction="$_WAZGO_ASYNC_PREDICTION"
        if [[ -z "$prediction" ]]; then
            prediction=$(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --fast 2>/dev/null)
        fi
    elif (( ${#buf} >= _WAZGO_MIN_CHARS )); then
        # Fast local prediction only — no network calls while typing
        prediction=$(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --prefix "$buf" --fast 2>/dev/null)
    else
        return
    fi

    if [[ -n "$prediction" && "$prediction" != "$buf" ]]; then
        _WAZGO_SUGGESTION="$prediction"
        if [[ -z "${buf// /}" ]]; then
            POSTDISPLAY="$prediction"
        elif [[ "$prediction" == "$buf"* ]]; then
            POSTDISPLAY="${prediction#$buf}"
        else
            POSTDISPLAY="  ← $prediction"
        fi
        local start=${#BUFFER}
        local end=$((start + ${#POSTDISPLAY}))
        region_highlight+=("$start $end fg=#6c6c6c")
    fi
    _WAZGO_LAST_BUFFER="$BUFFER"
}

_wazgo_clear() {
    _WAZGO_SUGGESTION=""
    POSTDISPLAY=""
    region_highlight=("${(@)region_highlight:#*fg=#6c6c6c*}")
}

_wazgo_pre_redraw() {
    if [[ -n "$POSTDISPLAY" && "$BUFFER" != "$_WAZGO_LAST_BUFFER" ]]; then
        _wazgo_clear
    fi
    _WAZGO_LAST_BUFFER="$BUFFER"
}

if (( ${+functions[zle-line-init]} )); then
    functions[_wazgo_original_line_init]=$functions[zle-line-init]
    _wazgo_line_init() {
        _wazgo_original_line_init "$@"
        _wazgo_register_pred_fd
        if [[ -n "$_WAZGO_SHOW_PROACTIVE" ]]; then
            _WAZGO_SHOW_PROACTIVE=""
            _wazgo_suggest
        fi
    }
else
    _wazgo_line_init() {
        _wazgo_register_pred_fd
        if [[ -n "$_WAZGO_SHOW_PROACTIVE" ]]; then
            _WAZGO_SHOW_PROACTIVE=""
            _wazgo_suggest
        fi
    }
fi

_wazgo_self_insert() {
    zle .self-insert
    _wazgo_suggest
}

_wazgo_backward_delete() {
    zle .backward-delete-char
    _wazgo_suggest
}

# Accept full suggestion (right arrow)
_wazgo_accept() {
    if [[ -n "$_WAZGO_SUGGESTION" ]]; then
        BUFFER="$_WAZGO_SUGGESTION"
        CURSOR=${#BUFFER}
        _wazgo_clear
    else
        zle .forward-char
    fi
}

# Accept one word (alt+f)
_wazgo_accept_word() {
    if [[ -n "$_WAZGO_SUGGESTION" && "$_WAZGO_SUGGESTION" != "$BUFFER" ]]; then
        local remaining="${_WAZGO_SUGGESTION#$BUFFER}"
        local next_word="${remaining%% *}"
        if [[ "$remaining" == "$next_word" ]]; then
            BUFFER="$_WAZGO_SUGGESTION"
        else
            BUFFER="${BUFFER}${next_word} "
        fi
        CURSOR=${#BUFFER}
        _wazgo_suggest
    else
        zle .forward-word
    fi
}

_wazgo_accept_line() {
    _wazgo_clear
    zle .accept-line
}

_wazgo_send_break() {
    _wazgo_clear
    zle .send_break 2>/dev/null || zle .send-break
}

zle -N self-insert _wazgo_self_insert
zle -N backward-delete-char _wazgo_backward_delete
zle -N _wazgo_accept
zle -N _wazgo_accept_word
zle -N accept-line _wazgo_accept_line
zle -N send-break _wazgo_send_break
zle -N zle-line-init _wazgo_line_init
zle -N zle-line-pre-redraw _wazgo_pre_redraw

bindkey '^[[C' _wazgo_accept
bindkey '^[f'  _wazgo_accept_word

# --- Spec-driven completion via compsys ---
# Pressing Tab on any command falls through to wazgo's completion engine when
# the shell's own completer has nothing better, or use Ctrl-X Ctrl-W to force it.

_wazgo_complete() {
    local -a items
    local line="$BUFFER"
    local raw
    raw=$(command wazgo complete --cwd "$PWD" -- "$line" 2>/dev/null)
    [[ -z "$raw" ]] && return 1

    local -a values descriptions
    local v t d
    while IFS=$'\t' read -r v t d; do
        [[ -z "$v" ]] && continue
        values+=("$v")
        if [[ -n "$d" ]]; then
            items+=("$v:$d")
        else
            items+=("$v")
        fi
    done <<< "$raw"

    (( ${#items[@]} )) || return 1
    # Replace only the current word.
    local prefix="${LBUFFER##* }"
    if [[ "$LBUFFER" == *[[:space:]] || -z "$LBUFFER" ]]; then
        prefix=""
    fi
    compadd -Q -d descriptions -- "${items[@]}" 2>/dev/null && return 0
    compadd -Q -- "${values[@]}"
}

# Bind Ctrl-X Ctrl-W to force wazgo completion.
_wazgo_complete_widget() {
    local -a completions
    zle .expand-or-complete 2>/dev/null
}
zle -C wazgo-complete complete-word _wazgo_complete
bindkey '^X^W' wazgo-complete
