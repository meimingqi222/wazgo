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
                return $exit_code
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
    return $exit_code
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
    exec {fd}< <(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell zsh 2>/dev/null)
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

# --- Persistent zero-fork complete-server (1ms hot path) ---
# Set WAZGO_ZSH_SERVER=0 before loading to disable the persistent server and
# fall back to short-lived `wazgo` invocations.
typeset -g _WAZGO_SRV_IN=""
typeset -g _WAZGO_SRV_OUT=""
typeset -g _WAZGO_SRV_READY=""
typeset -g _WAZGO_US=$'\x1f'
typeset -g _WAZGO_RS=$'\x1e'

_wazgo_server_stop() {
    if [[ -n "$_WAZGO_SRV_OUT" ]]; then
        exec {_WAZGO_SRV_OUT}>&- 2>/dev/null
        _WAZGO_SRV_OUT=""
    fi
    if [[ -n "$_WAZGO_SRV_IN" ]]; then
        exec {_WAZGO_SRV_IN}<&- 2>/dev/null
        _WAZGO_SRV_IN=""
    fi
    _WAZGO_SRV_READY=""
}

_wazgo_disown_pid() {
    local pid="$1" job
    zmodload -i zsh/parameter 2>/dev/null || return 1
    for job in ${(k)jobstates}; do
        if [[ "${jobstates[$job]}" == *":$pid="* ]]; then
            disown "%$job" 2>/dev/null
            return 0
        fi
    done
    return 1
}

_wazgo_server_start() {
    [[ "${WAZGO_ZSH_SERVER:-1}" == "0" ]] && return 1
    [[ -n "$_WAZGO_SRV_IN" && -n "$_WAZGO_SRV_OUT" ]] && return 0
    _wazgo_server_stop
    setopt local_options no_monitor no_notify
    local dir
    dir=$(command mktemp -d "${TMPDIR:-/tmp}/wazgo-server.XXXXXX" 2>/dev/null) || return 1
    command mkfifo "$dir/in" "$dir/out" 2>/dev/null || { command rm -rf "$dir" 2>/dev/null; return 1; }
    # FIFOs give the server a private bidirectional channel without occupying
    # zsh's single coproc slot, which remains available for user commands.
    command wazgo complete-server --shell zsh <"$dir/in" >"$dir/out" 2>/dev/null &
    local server_pid=$!
    _wazgo_disown_pid "$server_pid"
    local in_fd out_fd
    if ! exec {out_fd}>"$dir/in" {in_fd}<"$dir/out" 2>/dev/null; then
        kill "$server_pid" 2>/dev/null
        command rm -rf "$dir" 2>/dev/null
        return 1
    fi
    # The open descriptors keep both FIFOs alive after their directory entries
    # are removed, so no other process can attach to the private channel.
    command rm -rf "$dir" 2>/dev/null
    _WAZGO_SRV_OUT="$out_fd"
    _WAZGO_SRV_IN="$in_fd"
    _WAZGO_SRV_READY=""
    return 0
}

_wazgo_server_query() {
    local frame="$1"
    local timeout="${2:-0.15}"
    # The first query pays the server's one-time process startup. Keep that
    # timeout generous; later warm queries keep the original short deadline.
    if [[ -z "$_WAZGO_SRV_READY" ]]; then
        timeout=1.0
    fi
    _WAZGO_SRV_REPLY=""
    [[ "${WAZGO_ZSH_SERVER:-1}" == "0" ]] && return 1
    _wazgo_server_start || return 1
    if ! print -r -u "$_WAZGO_SRV_OUT" -- "$frame" 2>/dev/null; then
        _wazgo_server_stop
        _wazgo_server_start || return 1
        print -r -u "$_WAZGO_SRV_OUT" -- "$frame" 2>/dev/null || { _wazgo_server_stop; return 1; }
    fi
    if ! IFS= read -r -t "$timeout" -u "$_WAZGO_SRV_IN" _WAZGO_SRV_REPLY 2>/dev/null; then
        _wazgo_server_stop
        return 1
    fi
    _WAZGO_SRV_READY=1
    return 0
}

add-zsh-hook zshexit _wazgo_server_stop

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
    local prediction=""

    if [[ -z "${buf// /}" ]]; then
        # Empty buffer: instant local-tier prediction synchronously; the LLM
        # tier never blocks here because the async prefetch started in precmd
        # repaints the ghost text via zle -F when it lands.
        prediction="$_WAZGO_ASYNC_PREDICTION"
        if [[ -z "$prediction" ]]; then
            if _wazgo_server_query "predict-plain${_WAZGO_US}${PWD}${_WAZGO_US}${WAZGO_SESSION_ID}${_WAZGO_US}" 0.12; then
                prediction="${_WAZGO_SRV_REPLY%%${_WAZGO_US}*}"
            else
                prediction=$(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell zsh --fast 2>/dev/null)
            fi
        fi
    elif (( ${#buf} >= _WAZGO_MIN_CHARS )); then
        # Fast local prediction only — zero-fork persistent server when enabled.
        local clean_buf="${buf//$'\n'/ }"
        if _wazgo_server_query "predict-plain${_WAZGO_US}${PWD}${_WAZGO_US}${WAZGO_SESSION_ID}${_WAZGO_US}${clean_buf}" 0.12; then
            prediction="${_WAZGO_SRV_REPLY%%${_WAZGO_US}*}"
        else
            prediction=$(command wazgo predict --cwd "$PWD" --session "$WAZGO_SESSION_ID" --shell zsh --prefix "$buf" --fast 2>/dev/null)
        fi
    else
        return
    fi

    if [[ -n "$prediction" && "$prediction" != "$buf" ]]; then
        _WAZGO_SUGGESTION="$prediction"
        if [[ -z "${buf// /}" ]]; then
            POSTDISPLAY="$prediction"
        elif [[ "$prediction" == "$buf"* ]]; then
            POSTDISPLAY="${prediction#"$buf"}"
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

_wazgo_line_init() {
    _wazgo_register_pred_fd
    if [[ -n "$_WAZGO_SHOW_PROACTIVE" ]]; then
        _WAZGO_SHOW_PROACTIVE=""
        _wazgo_suggest
    fi
}

if (( ${+widgets[self-insert]} )) && [[ "${widgets[self-insert]}" != "user:_wazgo_self_insert" && "${widgets[self-insert]}" != "builtin" ]]; then
    zle -A self-insert _wazgo_orig_self_insert
    _wazgo_self_insert() {
        zle _wazgo_orig_self_insert "$@"
        _wazgo_suggest
    }
else
    _wazgo_self_insert() {
        zle .self-insert "$@"
        _wazgo_suggest
    }
fi

if (( ${+widgets[backward-delete-char]} )) && [[ "${widgets[backward-delete-char]}" != "user:_wazgo_backward_delete" && "${widgets[backward-delete-char]}" != "builtin" ]]; then
    zle -A backward-delete-char _wazgo_orig_backward_delete
    _wazgo_backward_delete() {
        zle _wazgo_orig_backward_delete "$@"
        _wazgo_suggest
    }
else
    _wazgo_backward_delete() {
        zle .backward-delete-char "$@"
        _wazgo_suggest
    }
fi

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

# Accept full suggestion when cursor is at end of line, otherwise jump to end of line (Ctrl+E / End)
_wazgo_accept_or_eol() {
    if [[ -n "$_WAZGO_SUGGESTION" && "$CURSOR" -eq "${#BUFFER}" ]]; then
        BUFFER="$_WAZGO_SUGGESTION"
        CURSOR=${#BUFFER}
        _wazgo_clear
    else
        zle .end-of-line
    fi
}

# Accept one word (alt+f)
_wazgo_accept_word() {
    # Quoted so glob characters typed in BUFFER (*, [, ?) match literally.
    if [[ "$_WAZGO_SUGGESTION" == "$BUFFER"?* ]]; then
        local remaining="${_WAZGO_SUGGESTION#"$BUFFER"}"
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
zle -N _wazgo_accept_or_eol
zle -N _wazgo_accept_word
zle -N accept-line _wazgo_accept_line
zle -N send-break _wazgo_send_break
# add-zle-hook-widget chains with other plugins (zsh-syntax-highlighting
# registers zle-line-pre-redraw the same way) and keeps a pre-existing
# zle-line-init widget; `zle -N zle-line-...` would replace them.
autoload -Uz add-zle-hook-widget
add-zle-hook-widget zle-line-init _wazgo_line_init
add-zle-hook-widget zle-line-pre-redraw _wazgo_pre_redraw

bindkey '^[[C' _wazgo_accept
bindkey '^[OC' _wazgo_accept
bindkey '^E'   _wazgo_accept_or_eol
bindkey '^[[F' _wazgo_accept_or_eol
bindkey '^[OF' _wazgo_accept_or_eol
bindkey '^[[4~' _wazgo_accept_or_eol
bindkey '^[f'  _wazgo_accept_word

# --- Spec-driven completion via compsys ---
# wazgo owns completion for commands it has specs for, so Tab gets the same
# candidates/descriptions across shells instead of depending on whether the
# user has a native zsh completion installed. Set WAZGO_ZSH_COMPDEF=0 before
# loading this file to keep existing compdefs and use only Ctrl-X Ctrl-W.
typeset -a _WAZGO_SPEC_COMMANDS
_WAZGO_SPEC_COMMANDS=(
__WAZGO_SPEC_COMMANDS__
)

if (( ! ${+functions[compdef]} )); then
    autoload -Uz compinit
    compinit -i
fi

# Enable zsh's selectable menu and Warp-inspired neutral styling when the user
# has not already configured them.
# Set WAZGO_ZSH_MENU=0 or WAZGO_ZSH_THEME=0 before loading to keep defaults.
if [[ "${WAZGO_ZSH_MENU:-1}" != "0" ]]; then
    zmodload -i zsh/complist 2>/dev/null
    # In menu-select mode Ctrl+C otherwise only dismisses the menu on some
    # zsh versions, leaving the highlighted candidate inserted. Make it abort
    # the completion and restore the original buffer, consistent with Ctrl+G.
    bindkey -M menuselect '^C' send-break 2>/dev/null
    typeset -a _wazgo_existing_menu
    zstyle -g _wazgo_existing_menu ':completion:*' menu 2>/dev/null
    # fzf-tab replaces the menu and asks for `menu no`; don't override it.
    if (( ${#_wazgo_existing_menu[@]} == 0 && ! ${+functions[fzf-tab-complete]} )); then
        zstyle ':completion:*' menu yes select=2
    fi
fi

if [[ "${WAZGO_ZSH_THEME:-1}" != "0" ]]; then
    zmodload -i zsh/complist 2>/dev/null
    # Keep wazgo's visual styling scoped to wazgo completion tags so user
    # LS_COLORS / custom zstyles for other completers remain untouched.
    zstyle ':completion:*:wazgo-*' list-separator '  '
    zstyle ':completion:*:wazgo-subcommands' list-colors 'ma=48;5;237;38;5;255;1' '=(#b)(*)  (*)=0=38;5;253=38;5;244' '=*=38;5;253'
    zstyle ':completion:*:wazgo-options' list-colors 'ma=48;5;237;38;5;255;1' '=(#b)(*)  (*)=0=38;5;114=38;5;244' '=*=38;5;114'
    zstyle ':completion:*:wazgo-directories' list-colors 'ma=48;5;237;38;5;255;1' '=(#b)(*)  (*)=0=38;5;110=38;5;244' '=*=38;5;110'
    zstyle ':completion:*:wazgo-files' list-colors 'ma=48;5;237;38;5;255;1' '=(#b)(*)  (*)=0=38;5;180=38;5;244' '=*=38;5;180'
    zstyle ':completion:*:wazgo-values' list-colors 'ma=48;5;237;38;5;255;1' '=(#b)(*)  (*)=0=38;5;252=38;5;244' '=*=38;5;252'
    zstyle ':completion:*:descriptions' format '%F{244}%d%f'
fi

_wazgo_complete() {
    local line="$LBUFFER"
    local -a subcmds opts dirs files vals
    local v t d label escaped entry

    local clean_line="${line//$'\n'/ }"
    if _wazgo_server_query "complete-plain${_WAZGO_US}${PWD}${_WAZGO_US}${clean_line}" 0.35; then
        [[ -z "$_WAZGO_SRV_REPLY" ]] && return 1
        local -a recs
        # The p flag is required: without it zsh treats $_WAZGO_RS literally
        # instead of expanding it as the record separator.
        recs=("${(@ps:$_WAZGO_RS:)_WAZGO_SRV_REPLY}")
        local rec
        for rec in "${recs[@]}"; do
            [[ -z "$rec" ]] && continue
            IFS="$_WAZGO_US" read -r v t d <<< "$rec"
            [[ -z "$v" ]] && continue
            label="$d"
            if [[ -z "$label" && -n "$t" && "$t" != "argument" ]]; then
                label="$t"
            fi
            escaped="${v//:/\\:}"
            if [[ -n "$label" ]]; then
                entry="$escaped:$label"
            else
                entry="$escaped"
            fi
            case "$t" in
                subcommand|command) subcmds+=("$entry") ;;
                option)             opts+=("$entry") ;;
                directory)          dirs+=("$entry") ;;
                file)               files+=("$entry") ;;
                *)                  vals+=("$entry") ;;
            esac
        done
    else
        local raw
        raw=$(command wazgo complete --cwd "$PWD" --shell zsh -- "$line" 2>/dev/null)
        [[ -z "$raw" ]] && return 1
        while IFS=$'\t' read -r v t d; do
            [[ -z "$v" ]] && continue
            label="$d"
            if [[ -z "$label" && -n "$t" && "$t" != "argument" ]]; then
                label="$t"
            fi
            # _describe separates candidate from description at the first unescaped colon.
            escaped="${v//:/\\:}"
            if [[ -n "$label" ]]; then
                entry="$escaped:$label"
            else
                entry="$escaped"
            fi
            case "$t" in
                subcommand|command) subcmds+=("$entry") ;;
                option)             opts+=("$entry") ;;
                directory)          dirs+=("$entry") ;;
                file)               files+=("$entry") ;;
                *)                  vals+=("$entry") ;;
            esac
        done <<< "$raw"
    fi

    local ret=1
    (( ${#subcmds[@]} )) && _describe -t wazgo-subcommands -V 'commands' subcmds && ret=0
    (( ${#opts[@]} ))    && _describe -t wazgo-options -V 'options' opts && ret=0
    (( ${#dirs[@]} ))    && _describe -t wazgo-directories -V 'directories' dirs && ret=0
    (( ${#files[@]} ))   && _describe -t wazgo-files -V 'files' files && ret=0
    (( ${#vals[@]} ))    && _describe -t wazgo-values -V 'arguments' vals && ret=0
    return $ret
}

if [[ "${WAZGO_ZSH_COMPDEF:-1}" != "0" ]]; then
    compdef _wazgo_complete "${_WAZGO_SPEC_COMMANDS[@]}" 2>/dev/null
    if [[ -n "${WAZGO_ALIASES:-}" && "${WAZGO_ALIASES}" != \{* ]]; then
        typeset _wazgo_pair _wazgo_alias_name
        for _wazgo_pair in ${(s:;:)WAZGO_ALIASES}; do
            _wazgo_alias_name="${${_wazgo_pair%%=*}// /}"
            [[ -n "$_wazgo_alias_name" ]] && compdef _wazgo_complete "$_wazgo_alias_name" 2>/dev/null
        done
        unset _wazgo_pair _wazgo_alias_name
    fi
fi

# Ctrl-X Ctrl-W forces wazgo completion even when compdef registration is disabled.
zle -C wazgo-complete complete-word _wazgo_complete
bindkey '^X^W' wazgo-complete
