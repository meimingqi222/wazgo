# wazgo — command prediction + completion for zsh
# Usage: eval "$(wazgo init zsh)"

# --- Session setup ---
export WAZGO_SESSION_ID="${WAZGO_SESSION_ID:-$(command wazgo session-id)}"

# --- Record commands after execution ---
typeset -g _WAZGO_LAST_CMD=""

# Ctrl+C is delivered as SIGINT, so no widget gets a chance to erase
# POSTDISPLAY. Once zsh has moved to the fresh line, precmd can still remove
# the ghost cells from the interrupted line before drawing the next prompt.
_wazgo_clear_interrupted_ghost() {
    [[ -n "$_WAZGO_SUGGESTION" ]] || return 0
    if (( _WAZGO_LAST_CURSOR == ${#_WAZGO_LAST_BUFFER} )) && [[ -w /dev/tty ]]; then
        local cols=${COLUMNS:-80} pw=0 col tail
        if (( ${+functions[_wazgo_menu_prompt_width]} )); then
            _wazgo_menu_prompt_width
            pw=$REPLY
        fi
        if [[ "$_WAZGO_LAST_BUFFER" == *$'\n'* ]]; then
            tail="${_WAZGO_LAST_BUFFER##*$'\n'}"
            col=${(m)#tail}
        else
            col=$(( pw + ${(m)#_WAZGO_LAST_BUFFER} ))
        fi
        col=$(( col % cols ))
        print -n -- $'\e7\e[A\e['$(( col + 1 ))$'G\e[J\e8' > /dev/tty 2>/dev/null
    fi
    _WAZGO_SUGGESTION=""
    _WAZGO_GHOST_HL=""
    POSTDISPLAY=""
    region_highlight=("${(@)region_highlight:#*memo=wazgo-ghost*}")
}

_wazgo_preexec() {
    _WAZGO_LAST_CMD="$1"
    _wazgo_close_pred_fd
}

_wazgo_precmd() {
    local exit_code=$?
    _wazgo_wrap_syntax_highlight
    (( exit_code == 130 )) && _wazgo_clear_interrupted_ghost
    # Ctrl+C reaches zsh as SIGINT, not as a key, and aborts the line without
    # running a widget, so an open popup stays drawn. zsh then starts the new
    # prompt right below the card: move up over it and clear before drawing.
    if [[ -n "$_WAZGO_MENU_ACTIVE" ]] && (( _WAZGO_MENU_LINES > 0 )); then
        print -n -- $'\e['"${_WAZGO_MENU_LINES}A"$'\r\e[J' > /dev/tty
    fi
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
        _WAZGO_GHOST_HL="0 ${#pred} fg=$_WAZGO_GHOST_FG memo=wazgo-ghost"
        region_highlight=("${(@)region_highlight:#*memo=wazgo-ghost*}" "$_WAZGO_GHOST_HL")
        zle -R 2>/dev/null
    fi
}

# --- Persistent zero-fork complete-server (1ms hot path) ---
# Set WAZGO_ZSH_SERVER=0 before loading to disable the persistent server and
# fall back to short-lived `wazgo` invocations.
typeset -g _WAZGO_SRV_IN=""
typeset -g _WAZGO_SRV_OUT=""
typeset -g _WAZGO_SRV_READY=""
typeset -g _WAZGO_SRV_PID=""

typeset -g _WAZGO_SRV_GRACE_USED=""
typeset -g _WAZGO_SRV_GRACE_BLOCKED=""
typeset -gi _WAZGO_SRV_FAILURES=0
typeset -gi _WAZGO_SRV_RETRY_AFTER=0
typeset -g _WAZGO_US=$'\x1f'
typeset -g _WAZGO_RS=$'\x1e'

_wazgo_server_alive() {
    [[ -n "$_WAZGO_SRV_PID" ]] && kill -0 "$_WAZGO_SRV_PID" 2>/dev/null
}

_wazgo_close_fds() {
    local fd
    for fd in "$@"; do
        [[ -n "$fd" ]] && exec {fd}>&- 2>/dev/null
    done
}

_wazgo_server_stop() {
    setopt local_options no_monitor no_notify
    local pid="$_WAZGO_SRV_PID"
    _wazgo_close_fds "$_WAZGO_SRV_OUT" "$_WAZGO_SRV_IN"
    _WAZGO_SRV_OUT=""
    _WAZGO_SRV_IN=""
    _WAZGO_SRV_PID=""
    if [[ -n "$pid" ]]; then
        # complete-server moves itself into its own process group so generator
        # subprocesses (for example docker) are covered by the same signal.
        # Fake/older servers may not have a group; fall back to the plain PID.
        if kill -0 -- "-$pid" 2>/dev/null; then
            kill -TERM -- "-$pid" 2>/dev/null
        elif kill -0 "$pid" 2>/dev/null; then
            kill -TERM "$pid" 2>/dev/null
        fi
        # Give a healthy server a few milliseconds to notice EOF/TERM, then
        # kill generator-hung processes so they cannot accumulate.
        zmodload -i zsh/zselect 2>/dev/null && zselect -t 2 2>/dev/null
        if kill -0 -- "-$pid" 2>/dev/null; then
            kill -KILL -- "-$pid" 2>/dev/null
        elif kill -0 "$pid" 2>/dev/null; then
            kill -KILL "$pid" 2>/dev/null
        fi
    fi
    _WAZGO_SRV_READY=""
    _WAZGO_SRV_GRACE_USED=""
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
    zmodload -i zsh/datetime 2>/dev/null
    if (( _WAZGO_SRV_RETRY_AFTER > EPOCHSECONDS )); then
        return 1
    fi
    if (( _WAZGO_SRV_RETRY_AFTER )); then
        _WAZGO_SRV_RETRY_AFTER=0
        _WAZGO_SRV_FAILURES=0
    fi
    _wazgo_server_stop
    setopt local_options no_monitor no_notify
    local dir
    dir=$(command mktemp -d "${TMPDIR:-/tmp}/wazgo-server.XXXXXX" 2>/dev/null) || return 1
    command mkfifo "$dir/in" "$dir/out" 2>/dev/null || { command rm -rf "$dir" 2>/dev/null; return 1; }
    # Bootstrap both FIFOs read-write, then open the exact one-way ends the
    # shell and server will use. The RDWR bootstrap opens never block; once
    # they exist, the one-way opens cannot block either. sysopen marks every
    # descriptor close-on-exec, so replacing this shell cannot strand them.
    zmodload -i zsh/system 2>/dev/null || { command rm -rf "$dir" 2>/dev/null; return 1; }
    local boot_in="" boot_out="" srv_rd="" srv_wr="" in_fd="" out_fd="" open_ok=0
    {
        sysopen -rw -o cloexec,nonblock -u boot_in "$dir/in" &&
        sysopen -w -o cloexec -u out_fd "$dir/in" &&
        sysopen -r -o cloexec -u srv_rd "$dir/in" &&
        sysopen -rw -o cloexec,nonblock -u boot_out "$dir/out" &&
        sysopen -r -o cloexec -u in_fd "$dir/out" &&
        sysopen -w -o cloexec -u srv_wr "$dir/out"
    } 2>/dev/null && open_ok=1
    if (( ! open_ok )); then
        _wazgo_close_fds "$boot_in" "$boot_out" "$srv_rd" "$srv_wr" "$out_fd" "$in_fd"
        command rm -rf "$dir" 2>/dev/null
        return 1
    fi
    _wazgo_close_fds "$boot_in" "$boot_out"
    # FIFOs give the server a private bidirectional channel without occupying
    # zsh's single coproc slot. Its stdin/stdout are duplicated from one-way
    # descriptors, and the shell's own descriptors are explicitly closed in
    # the child, so shell exit/exec still gives the server EOF.
    command env WAZGO_SERVER_PROCESS_GROUP=1 wazgo complete-server --shell zsh <&$srv_rd >&$srv_wr {out_fd}>&- {in_fd}<&- 2>/dev/null &
    local server_pid=$!
    _wazgo_disown_pid "$server_pid"
    _wazgo_close_fds "$srv_rd" "$srv_wr"
    # Every needed descriptor is already open in both parent and child, so the
    # path names can disappear immediately without racing server startup.
    command rm -rf "$dir" 2>/dev/null
    _WAZGO_SRV_OUT="$out_fd"
    _WAZGO_SRV_IN="$in_fd"
    _WAZGO_SRV_PID="$server_pid"
    _WAZGO_SRV_READY=""
    _WAZGO_SRV_GRACE_USED=""
    return 0
}

_wazgo_server_note_failure() {
    _wazgo_server_stop
    (( ++_WAZGO_SRV_FAILURES ))
    # A timed-out or crashed server must not make every keystroke pay the
    # cold-start penalty again. After repeated failure, back off briefly and
    # let callers use their short-lived fallback command instead.
    _WAZGO_SRV_GRACE_BLOCKED=1
    if (( _WAZGO_SRV_FAILURES >= 2 )); then
        zmodload -i zsh/datetime 2>/dev/null
        _WAZGO_SRV_RETRY_AFTER=$(( EPOCHSECONDS + 5 ))
    fi
}

_wazgo_server_read_reply() {
    local timeout="$1"
    zmodload -i zsh/datetime zsh/system 2>/dev/null || {
        IFS= read -r -t "$timeout" -u "$_WAZGO_SRV_IN" _WAZGO_SRV_REPLY 2>/dev/null
        return
    }
    local -F deadline=$(( EPOCHREALTIME + timeout ))
    local -F remaining slice
    local data="" chunk=""
    local -i count=0 sysread_status=0
    while (( EPOCHREALTIME < deadline )); do
        remaining=$(( deadline - EPOCHREALTIME ))
        (( remaining <= 0 )) && break
        slice=$remaining
        (( slice > 0.02 )) && slice=0.02
        chunk=""
        sysread -i "$_WAZGO_SRV_IN" -s 8192 -t "$slice" -c count chunk 2>/dev/null
        sysread_status=$?
        if (( sysread_status == 0 )); then
            data+="$chunk"
            if [[ "$data" == *$'\n'* ]]; then
                _WAZGO_SRV_REPLY="${data%%$'\n'*}"
                return 0
            fi
        elif (( sysread_status != 4 )); then
            return 1
        fi
        # Because the shell holds the FIFOs read-write, server death does not
        # necessarily create EOF. Poll the tracked PID in short slices so a
        # crashed server fails fast even after writing only a partial line.
        _wazgo_server_alive || return 1
    done
    return 1
}

_wazgo_server_query() {
    local frame="$1"
    local timeout="${2:-0.15}"
    _WAZGO_SRV_REPLY=""
    [[ "${WAZGO_ZSH_SERVER:-1}" == "0" ]] && return 1
    _wazgo_server_start || return 1
    # Give each server process one cold-start grace query, and consume that
    # grace before waiting. Once a query fails, no further 1s wait is allowed
    # until a server has answered successfully again.
    if [[ -z "$_WAZGO_SRV_READY" && -z "$_WAZGO_SRV_GRACE_USED" && -z "$_WAZGO_SRV_GRACE_BLOCKED" ]]; then
        timeout=1.0
        _WAZGO_SRV_GRACE_USED=1
    fi
    if ! _wazgo_server_alive; then
        _wazgo_server_note_failure
        return 1
    fi
    if ! print -r -u "$_WAZGO_SRV_OUT" -- "$frame" 2>/dev/null; then
        _wazgo_server_note_failure
        return 1
    fi
    if ! _wazgo_server_read_reply "$timeout"; then
        _wazgo_server_note_failure
        return 1
    fi
    _WAZGO_SRV_READY=1
    _WAZGO_SRV_FAILURES=0
    _WAZGO_SRV_RETRY_AFTER=0
    _WAZGO_SRV_GRACE_BLOCKED=""
    return 0
}

add-zsh-hook zshexit _wazgo_server_stop

# --- Ghost text prediction via ZLE ---
typeset -g _WAZGO_SUGGESTION=""
typeset -g _WAZGO_GHOST_HL=""
typeset -g _WAZGO_GHOST_FG="244"
typeset -g _WAZGO_SHOW_PROACTIVE=""
typeset -g _WAZGO_MIN_CHARS=2
typeset -g _WAZGO_LAST_BUFFER=""
typeset -gi _WAZGO_LAST_CURSOR=0
typeset -ga _WAZGO_MENU_HL

_wazgo_apply_highlights() {
    if [[ -n "$_WAZGO_MENU_ACTIVE" ]]; then
        region_highlight=("${(@)region_highlight:#*memo=wazgo-*}" "${_WAZGO_MENU_HL[@]}")
    elif [[ -n "$_WAZGO_GHOST_HL" && -n "$POSTDISPLAY" ]]; then
        region_highlight=("${(@)region_highlight:#*memo=wazgo-*}" "$_WAZGO_GHOST_HL")
    fi
}

# zsh-syntax-highlighting (<=0.7.x resets region_highlight=() unconditionally)
# and fast-syntax-highlighting may be loaded before or after wazgo, including
# deferred in precmd. Wrapping _zsh_highlight ensures POSTDISPLAY styling
# (Tab popup card and inline ghost text) survives buffer highlighting.
_wazgo_wrap_syntax_highlight() {
    if (( ${+functions[_zsh_highlight]} )) && [[ "${functions[_zsh_highlight]}" != *"_wazgo_apply_highlights"* ]]; then
        functions[_wazgo_orig_zsh_highlight]="${functions[_zsh_highlight]}"
        _zsh_highlight() {
            _wazgo_orig_zsh_highlight "$@"
            local ret=$?
            _wazgo_apply_highlights
            return $ret
        }
    fi
}

_wazgo_suggest() {
    _WAZGO_SUGGESTION=""
    _WAZGO_GHOST_HL=""
    POSTDISPLAY=""
    region_highlight=("${(@)region_highlight:#*memo=wazgo-ghost*}")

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
        _WAZGO_GHOST_HL="$start $end fg=$_WAZGO_GHOST_FG memo=wazgo-ghost"
        region_highlight=("${(@)region_highlight:#*memo=wazgo-ghost*}" "$_WAZGO_GHOST_HL")
    fi
    _WAZGO_LAST_BUFFER="$BUFFER"
    _WAZGO_LAST_CURSOR=$CURSOR
}

_wazgo_clear() {
    _WAZGO_SUGGESTION=""
    _WAZGO_GHOST_HL=""
    POSTDISPLAY=""
    region_highlight=("${(@)region_highlight:#*memo=wazgo-ghost*}")
}

_wazgo_pre_redraw() {
    _wazgo_wrap_syntax_highlight
    # The Tab popup owns POSTDISPLAY while open.
    if [[ -n "$_WAZGO_MENU_ACTIVE" ]]; then
        _wazgo_apply_highlights
        return
    fi
    if [[ -n "$POSTDISPLAY" && "$BUFFER" != "$_WAZGO_LAST_BUFFER" ]]; then
        _wazgo_clear
    elif [[ -n "$_WAZGO_GHOST_HL" && -n "$POSTDISPLAY" ]]; then
        _wazgo_apply_highlights
    fi
    _WAZGO_LAST_BUFFER="$BUFFER"
    _WAZGO_LAST_CURSOR=$CURSOR
}

_wazgo_line_init() {
    _wazgo_wrap_syntax_highlight
    # A popup left open by Ctrl+C (SIGINT aborts the line without a widget).
    _wazgo_menu_close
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
    _wazgo_menu_close
    _wazgo_clear
    zle .accept-line
}

_wazgo_send_break() {
    _wazgo_menu_close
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

# Fills _WAZGO_CV/_WAZGO_CT/_WAZGO_CD (value, type, description) for the
# command line in $1; fails when there are no candidates.
typeset -ga _WAZGO_CV _WAZGO_CT _WAZGO_CD
_wazgo_fetch_candidates() {
    _WAZGO_CV=() _WAZGO_CT=() _WAZGO_CD=()
    local v t d rec
    if _wazgo_server_query "complete-plain${_WAZGO_US}${PWD}${_WAZGO_US}${1//$'\n'/ }" 0.35; then
        # (p) makes s: expand $_WAZGO_RS; without it zsh splits on the literal
        # text "$_WAZGO_RS" and only the first candidate survives.
        for rec in "${(@ps:$_WAZGO_RS:)_WAZGO_SRV_REPLY}"; do
            [[ -z "$rec" ]] && continue
            IFS="$_WAZGO_US" read -r v t d <<< "$rec"
            [[ -z "$v" ]] && continue
            _WAZGO_CV+=("$v") _WAZGO_CT+=("$t") _WAZGO_CD+=("$d")
        done
    else
        local raw
        raw=$(command wazgo complete --cwd "$PWD" --shell zsh -- "$1" 2>/dev/null)
        while IFS=$'\t' read -r v t d; do
            [[ -z "$v" ]] && continue
            _WAZGO_CV+=("$v") _WAZGO_CT+=("$t") _WAZGO_CD+=("$d")
        done <<< "$raw"
    fi
    (( ${#_WAZGO_CV} ))
}

_wazgo_complete() {
    local -a subcmds opts dirs files vals
    local i t label entry
    _wazgo_fetch_candidates "$LBUFFER" || return 1
    for (( i = 1; i <= ${#_WAZGO_CV}; i++ )); do
        t="${_WAZGO_CT[i]}" label="${_WAZGO_CD[i]}"
        [[ -z "$label" && -n "$t" && "$t" != "argument" ]] && label="$t"
        # _describe separates candidate from description at the first unescaped colon.
        entry="${_WAZGO_CV[i]//:/\\:}"
        [[ -n "$label" ]] && entry+=":$label"
        case "$t" in
            subcommand|command) subcmds+=("$entry") ;;
            option)             opts+=("$entry") ;;
            directory)          dirs+=("$entry") ;;
            file)               files+=("$entry") ;;
            *)                  vals+=("$entry") ;;
        esac
    done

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

# --- Warp-style Tab popup ---
# Tab opens a bordered card under the word being completed, drawn through
# POSTDISPLAY + region_highlight, so it needs no terminal queries and survives
# redraws. While open, the wazgo-menu keymap routes keys: Up/Down/Shift+Tab
# move, Tab takes the selection and continues with the next argument, Enter
# inserts and closes, typing and Backspace refilter, Ctrl+F switches to fzf
# (preview + multi-select), Esc/Ctrl+G close, and any
# other key closes the popup and then runs normally. Set WAZGO_ZSH_POPUP=0
# before loading to keep plain zsh/fzf-tab completion on Tab.
typeset -g _WAZGO_MENU_ACTIVE="" _WAZGO_MENU_KEYMAP="" _WAZGO_MENU_PW=0
typeset -gi _WAZGO_MENU_SEL=1 _WAZGO_MENU_TOP=1 _WAZGO_MENU_ROWS=8 _WAZGO_MENU_LINES=0

# REPLY = $1 cut to display width $2, ending in … when cut.
_wazgo_menu_fit() {
    local s="$1"
    local -i w=$2
    if (( ${(m)#s} <= w )); then REPLY="$s"; return; fi
    (( w <= 0 )) && { REPLY=""; return; }
    s="${s[1,w]}"
    while (( ${(m)#s} > w - 1 )); do s="${s[1,-2]}"; done
    REPLY="$s…"
}

# REPLY = display width of the prompt's last line.
_wazgo_menu_prompt_width() {
    setopt local_options extended_glob
    local p="$PS1"
    [[ -o prompt_subst ]] && p="${(e)p}"
    p="${(%)p}"
    p="${p//$'\e'\[[0-9;:?]#[@-~]/}"
    p="${p//$'\e'\][^$'\a']#$'\a'/}"
    p="${p##*$'\n'}"
    REPLY=${(m)#p}
}

# Appends $1 to the popup text, highlighted with $2.
# Note: zsh region_highlight expects `memo=...` as a space-separated 4th field.
_wazgo_menu_put() {
    local -i s=${#out}
    out+="$1"
    [[ -n "$2" ]] && hl+=("$(( base + s )) $(( base + ${#out} )) $2 memo=wazgo-menu")
}

# Popup colours follow the terminal theme: each open asks the terminal for its
# background (OSC 11, as vim and fzf do) and uses tuned palettes for both
# 24-bit truecolor and 256-color terminals (such as macOS Terminal.app).
# WAZGO_ZSH_POPUP_THEME=light|dark skips auto-detection.
typeset -gA _WAZGO_MP
typeset -g _WAZGO_MENU_BG="" _WAZGO_MENU_LIGHT=""
typeset -gi _WAZGO_MENU_OSC=1

# REPLY = background colour as rrggbb, from the terminal.
_wazgo_menu_query_bg() {
    setopt local_options extended_glob
    # Apple Terminal does not answer OSC 11; skip to avoid waiting for timeout.
    [[ "$TERM_PROGRAM" == "Apple_Terminal" ]] && { _WAZGO_MENU_OSC=0; return 1; }
    (( _WAZGO_MENU_OSC )) && [[ -t 1 && -w /dev/tty ]] || return 1
    local reply="" c x
    local -a rgb
    print -n $'\e]11;?\a' > /dev/tty
    while read -rs -k 1 -t 0.06 c < /dev/tty; do
        reply+="$c"
        [[ "$c" == $'\a' || "$reply" == *$'\e\\' ]] && break
    done
    if [[ "$reply" == *rgb:(#b)([[:xdigit:]]##)/([[:xdigit:]]##)/([[:xdigit:]]##)* ]]; then
        for x in "${match[@]}"; do
            (( ${#x} == 1 )) && x="$x$x"
            rgb+=("${x[1,2]}")
        done
        REPLY="${(j::)rgb}"
        return 0
    fi
    # Terminal does not answer; don't risk a late reply landing in the buffer.
    _WAZGO_MENU_OSC=0
    return 1
}

# REPLY = #rrggbb that is $3 percent of the way from colour $1 to colour $2.
_wazgo_mix() {
    local -i i x y
    local out="#"
    for i in 1 3 5; do
        x=$(( 16#${1[i,i+1]} )) y=$(( 16#${2[i,i+1]} ))
        out+="${(l:2::0:)$(( [##16] x + (y - x) * $3 / 100 ))}"
    done
    REPLY="${out:l}"
}

_wazgo_menu_palette() {
    local bg=""
    local -i tc=0
    [[ "$COLORTERM" == (truecolor|24bit) ]] && tc=1

    case "${WAZGO_ZSH_POPUP_THEME:-auto}" in
        dark)  bg=1e1e1e ;;
        light) bg=ffffff ;;
        *)     _wazgo_menu_query_bg && _WAZGO_MENU_BG="$REPLY"; bg="$_WAZGO_MENU_BG" ;;
    esac
    if [[ -z "$bg" ]]; then
        # COLORFGBG is "fg;bg" with ANSI indices; 7 and 15 are light backgrounds.
        case "${COLORFGBG##*;}" in
            7|15) bg=ffffff ;;
            0|8)  bg=1e1e1e ;;
        esac
    fi
    if [[ -z "$bg" && "$TERM_PROGRAM" == "Apple_Terminal" ]]; then
        # Apple Terminal omits COLORFGBG and ignores OSC 11; inspect its profile once.
        local prof=""
        prof=$(command defaults read com.apple.Terminal "Default Window Settings" 2>/dev/null)
        case "$prof" in
            Basic|Novel|"Man Page"|"Silver Aerogel"|*Light*|*White*) bg=ffffff ;;
            Pro|Homebrew|Ocean|Grass|"Red Sands"|*Dark*|*Night*|*Black*) bg=1e1e1e ;;
            *)
                if [[ "$(command defaults read -g AppleInterfaceStyle 2>/dev/null)" == "Dark" ]]; then
                    bg=1e1e1e
                else
                    bg=ffffff
                fi
                ;;
        esac
        _WAZGO_MENU_BG="$bg"
    fi
    [[ -z "$bg" ]] && bg=1e1e1e

    local -i r=$(( 16#${bg[1,2]} )) g=$(( 16#${bg[3,4]} )) b=$(( 16#${bg[5,6]} ))
    if (( (299 * r + 587 * g + 114 * b) / 1000 > 140 )); then
        _WAZGO_MENU_LIGHT=1
        if (( tc )); then
            _WAZGO_MP=(
                accent '#2563eb'
                name '#334155' namesel '#0f172a'
                match '#0f172a' matchsel '#1d4ed8'
                desc '#64748b' descsel '#334155' ghost '#94a3b8'
                opt '#15803d' dir '#1d4ed8' file '#a16207' arg '#7e22ce' cmd '#475569'
            )
            _wazgo_mix "$bg" 000000 5;  _WAZGO_MP[card]="$REPLY"
            _wazgo_mix "$bg" 000000 20; _WAZGO_MP[border]="$REPLY"
            _wazgo_mix "$bg" 000000 45; _WAZGO_MP[thumb]="$REPLY"
            _wazgo_mix "$bg" 2563eb 18; _WAZGO_MP[sel]="$REPLY"
            _wazgo_mix "$bg" 16a34a 15; _WAZGO_MP[marked]="$REPLY"
        else
            # Hand-tuned xterm-256 light palette so card/selection contrast stays crisp.
            _WAZGO_MP=(
                card 255 border 250 thumb 244 sel 153 marked 151 accent 26
                name 238 namesel 232 match 232 matchsel 25
                desc 244 descsel 236 ghost 245
                opt 28 dir 25 file 130 arg 91 cmd 242
            )
        fi
    else
        _WAZGO_MENU_LIGHT=""
        if (( tc )); then
            _WAZGO_MP=(
                accent '#60a5fa'
                name '#d4d8df' namesel '#ffffff'
                match '#ffffff' matchsel '#93c5fd'
                desc '#7d8590' descsel '#cbd5e1' ghost '#7d8590'
                opt '#86efac' dir '#7dd3fc' file '#fcd34d' arg '#d8b4fe' cmd '#9ca3af'
            )
            _wazgo_mix "$bg" ffffff 7;  _WAZGO_MP[card]="$REPLY"
            _wazgo_mix "$bg" ffffff 24; _WAZGO_MP[border]="$REPLY"
            _wazgo_mix "$bg" ffffff 52; _WAZGO_MP[thumb]="$REPLY"
            _wazgo_mix "$bg" 3b82f6 28; _WAZGO_MP[sel]="$REPLY"
            _wazgo_mix "$bg" 22c55e 22; _WAZGO_MP[marked]="$REPLY"
        else
            # Hand-tuned xterm-256 dark palette so nearcolor doesn't flatten sel into card.
            _WAZGO_MP=(
                card 235 border 240 thumb 246 sel 24 marked 22 accent 75
                name 252 namesel 231 match 231 matchsel 153
                desc 244 descsel 253 ghost 243
                opt 114 dir 75 file 180 arg 176 cmd 246
            )
        fi
    fi
}

_wazgo_menu_render() {
    local -i n=${#_WAZGO_CV} rows=$_WAZGO_MENU_ROWS cols=${COLUMNS:-80} i j
    (( rows > n )) && rows=n
    (( _WAZGO_MENU_SEL < _WAZGO_MENU_TOP )) && _WAZGO_MENU_TOP=_WAZGO_MENU_SEL
    (( _WAZGO_MENU_SEL >= _WAZGO_MENU_TOP + rows )) && _WAZGO_MENU_TOP=$(( _WAZGO_MENU_SEL - rows + 1 ))

    # Column widths come from top candidates so scrolling doesn't resize the card.
    local -i namew=4 descw=0 w max_namew=28
    for (( i = 1; i <= n && i <= 40; i++ )); do
        w=${(m)#_WAZGO_CV[i]}; (( w > namew )) && namew=w
        w=${(m)#_WAZGO_CD[i]}; (( w > descw )) && descw=w
    done
    # Give paths/filenames plenty of room when there are no descriptions.
    (( descw == 0 )) && max_namew=48
    (( namew > max_namew )) && namew=max_namew
    (( descw > 46 )) && descw=46
    # Row: │ + bar + space + icon + space + name [+ 2 + desc] + space + │
    local -i box=$(( 7 + namew + (descw ? 2 + descw : 0) ))
    if (( box > cols - 1 )); then
        (( descw -= box - (cols - 1) ))
        if (( descw < 8 )); then
            descw=0
            namew=$(( cols - 8 )); (( namew < 4 )) && namew=4
        fi
        box=$(( 7 + namew + (descw ? 2 + descw : 0) ))
    fi

    # Align candidate names directly under the word being completed, like Warp.
    local token="${LBUFFER##*[[:space:]]}"
    local before="${LBUFFER%"$token"}"
    local -i col cursor_col
    if [[ "$before" == *$'\n'* ]]; then
        before="${before##*$'\n'}"; col=${(m)#before}
    else
        col=$(( _WAZGO_MENU_PW + ${(m)#before} ))
    fi
    if [[ "$LBUFFER" == *$'\n'* ]]; then
        local tail="${LBUFFER##*$'\n'}"
        cursor_col=${(m)#tail}
    else
        cursor_col=$(( _WAZGO_MENU_PW + ${(m)#LBUFFER} ))
    fi
    local -i left=$(( col % cols - 5 ))
    (( left > cols - 1 - box )) && left=$(( cols - 1 - box ))
    (( left < 0 )) && left=0
    local pad="${(l:left:: :)}"

    local tok="${token#[\'\"]}"
    local q="${tok:l}"
    local out="" REPLY name desc icon bfg ch bg nfg mfg dfg
    local -a hl
    local -i base=${#BUFFER} qi thumb0=0 thumb1=-1 sel
    if (( n > rows )); then
        thumb0=$(( (_WAZGO_MENU_TOP - 1) * rows / n ))
        thumb1=$(( thumb0 + (rows * rows + n - 1) / n - 1 ))
    fi

    # Inline ghost preview of the selected candidate on the prompt line (Warp-style).
    if [[ -z "$RBUFFER" ]]; then
        local cur="${_WAZGO_CV[_WAZGO_MENU_SEL]}"
        if [[ "${cur:l}" == "$q"* ]] && (( ${#cur} > ${#tok} )); then
            local inline="${cur[${#tok}+1,-1]}"
            local -i avail=$(( cols - (cursor_col % cols) - 1 ))
            if (( avail > 0 )); then
                _wazgo_menu_fit "$inline" avail
                [[ -n "$REPLY" ]] && _wazgo_menu_put "$REPLY" "fg=${_WAZGO_MP[ghost]}"
            fi
        fi
    fi

    _wazgo_menu_put $'\n'"$pad"
    _wazgo_menu_put "╭${(l:box-2::─:)}╮" "fg=${_WAZGO_MP[border]}"
    for (( i = _WAZGO_MENU_TOP; i < _WAZGO_MENU_TOP + rows; i++ )); do
        sel=$(( i == _WAZGO_MENU_SEL ))
        if (( sel )); then
            bg=${_WAZGO_MP[sel]} nfg="${_WAZGO_MP[namesel]},bold" mfg=${_WAZGO_MP[matchsel]} dfg=${_WAZGO_MP[descsel]}
        else
            bg=${_WAZGO_MP[card]} nfg=${_WAZGO_MP[name]} mfg=${_WAZGO_MP[match]} dfg=${_WAZGO_MP[desc]}
        fi
        case "${_WAZGO_CT[i]}" in
            option)                 bfg=${_WAZGO_MP[opt]}  icon="-" ;;
            directory)              bfg=${_WAZGO_MP[dir]}  icon="/" ;;
            file)                   bfg=${_WAZGO_MP[file]} icon="·" ;;
            subcommand|command|'')  bfg=${_WAZGO_MP[cmd]}  icon="›" ;;
            *)                      bfg=${_WAZGO_MP[arg]}  icon="◇" ;;
        esac
        _wazgo_menu_put $'\n'"$pad"
        _wazgo_menu_put "│" "fg=${_WAZGO_MP[border]}"
        if (( sel )); then
            _wazgo_menu_put "▌" "fg=${_WAZGO_MP[accent]},bg=$bg"
        else
            _wazgo_menu_put " " "bg=$bg"
        fi
        _wazgo_menu_put " " "bg=$bg"
        _wazgo_menu_put "$icon" "fg=$bfg,bg=$bg"
        _wazgo_menu_put " " "bg=$bg"
        # Candidate name: coalesce matched/unmatched spans for crisp, fast rendering.
        _wazgo_menu_fit "${_WAZGO_CV[i]}" namew; name="$REPLY"
        if [[ -n "$q" && "${name:l}" == "$q"* ]]; then
            local -i qlen=${#q}
            (( qlen > ${#name} )) && qlen=${#name}
            _wazgo_menu_put "${name[1,qlen]}" "fg=$mfg,bg=$bg,bold"
            (( ${#name} > qlen )) && _wazgo_menu_put "${name[qlen+1,-1]}" "fg=$nfg,bg=$bg"
        elif [[ -n "$q" ]]; then
            local run=""
            local -i run_m=-1 is_m
            qi=1
            for (( j = 1; j <= ${#name}; j++ )); do
                ch="${name[j]}"
                if (( qi <= ${#q} )) && [[ "${ch:l}" == "${q[qi]}" ]]; then
                    is_m=1; (( qi++ ))
                else
                    is_m=0
                fi
                if (( is_m != run_m )); then
                    if [[ -n "$run" ]]; then
                        if (( run_m )); then
                            _wazgo_menu_put "$run" "fg=$mfg,bg=$bg,bold"
                        else
                            _wazgo_menu_put "$run" "fg=$nfg,bg=$bg"
                        fi
                    fi
                    run="$ch" run_m=$is_m
                else
                    run+="$ch"
                fi
            done
            if [[ -n "$run" ]]; then
                if (( run_m )); then
                    _wazgo_menu_put "$run" "fg=$mfg,bg=$bg,bold"
                else
                    _wazgo_menu_put "$run" "fg=$nfg,bg=$bg"
                fi
            fi
        else
            _wazgo_menu_put "$name" "fg=$nfg,bg=$bg"
        fi
        _wazgo_menu_put "${(l:namew-${(m)#name}:: :)}" "bg=$bg"
        if (( descw )); then
            _wazgo_menu_fit "${_WAZGO_CD[i]//[[:cntrl:]]/ }" descw; desc="$REPLY"
            _wazgo_menu_put "  $desc${(l:descw-${(m)#desc}:: :)}" "fg=$dfg,bg=$bg"
        fi
        _wazgo_menu_put " " "bg=$bg"
        if (( i - _WAZGO_MENU_TOP >= thumb0 && i - _WAZGO_MENU_TOP <= thumb1 )); then
            _wazgo_menu_put "┃" "fg=${_WAZGO_MP[thumb]}"
        else
            _wazgo_menu_put "│" "fg=${_WAZGO_MP[border]}"
        fi
    done
    _wazgo_menu_put $'\n'"$pad"
    # Bottom border carries the position and fzf hint when they fit.
    local hint=""
    (( n > rows )) && hint=" $_WAZGO_MENU_SEL/$n "
    if (( ${+commands[fzf]} )); then
        hint="${hint:+${hint% } · }^F fzf "
        [[ "$hint" != " "* ]] && hint=" $hint"
    fi
    if [[ -n "$hint" ]] && (( ${(m)#hint} + 4 <= box - 2 )); then
        _wazgo_menu_put "╰${(l:box-3-${(m)#hint}::─:)}" "fg=${_WAZGO_MP[border]}"
        _wazgo_menu_put "$hint" "fg=${_WAZGO_MP[desc]}"
        _wazgo_menu_put "─╯" "fg=${_WAZGO_MP[border]}"
    else
        _wazgo_menu_put "╰${(l:box-2::─:)}╯" "fg=${_WAZGO_MP[border]}"
    fi

    POSTDISPLAY="$out"
    _WAZGO_MENU_LINES=$(( rows + 2 ))
    _WAZGO_MENU_HL=("${hl[@]}")
    region_highlight=("${(@)region_highlight:#*memo=wazgo-*}" "${_WAZGO_MENU_HL[@]}")
    zle -R
}

_wazgo_menu_close() {
    [[ -n "$_WAZGO_MENU_ACTIVE" ]] || return 0
    _WAZGO_MENU_ACTIVE=""
    _WAZGO_MENU_HL=()
    POSTDISPLAY=""
    region_highlight=("${(@)region_highlight:#*memo=wazgo-*}")
    [[ "$KEYMAP" == wazgo-menu ]] && zle -K "${_WAZGO_MENU_KEYMAP:-main}"
    _WAZGO_LAST_BUFFER="$BUFFER"
}

# Replaces the word before the cursor with the given values, space-separated.
_wazgo_menu_insert() {
    setopt local_options extended_glob
    local token="${LBUFFER##*[[:space:]]}" v out=""
    for v in "$@"; do
        # Escape shell metacharacters but preserve leading $VAR and ~/ expansion.
        out+="${out:+ }${v//(#m)[[:space:]\'\"\\\(\)\&\;\|\<\>\*\?\!\[\]\{\}\`\#\=\^\%]/\\$MATCH}"
    done
    # A lone directory or --opt= keeps the cursor attached to continue typing.
    [[ $# -eq 1 && ( "$out" == */ || "$out" == *= ) ]] || out+=" "
    LBUFFER="${LBUFFER%"$token"}$out"
}

# Preview for the fzf view (run by fzf's shell): directory listing, file
# head, git log for a ref, otherwise the candidate's description.
typeset -g _WAZGO_FZF_PREVIEW='v={1}; case "$v" in "~/"*) v="$HOME/${v#??}";; --*=*) v="${v#*=}";; esac
if [ -d "$v" ]; then ls -la "$v"
elif [ -f "$v" ]; then bat --color=always --style=numbers --line-range=:300 "$v" 2>/dev/null || head -300 "$v"
elif git rev-parse --verify --quiet "$v" >/dev/null 2>&1; then git log --oneline --decorate --color=always -30 "$v"
else printf "%s\n" {3} | sed "s/\x1b\[[0-9;]*m//g"; fi'

# REPLY = foreground ANSI escape for palette colour $1 (#rrggbb or 256-color index).
_wazgo_ansi_fg() {
    local c="${_WAZGO_MP[$1]}"
    if [[ "$c" == \#* ]]; then
        c="${c#\#}"
        REPLY=$'\e[38;2;'"$(( 16#${c[1,2]} ));$(( 16#${c[3,4]} ));$(( 16#${c[5,6]} ))m"
    else
        REPLY=$'\e[38;5;'"${c}m"
    fi
}

# Ctrl+F in the popup: hand the same candidates to fzf for preview and
# multi-select (Tab toggles), then insert every pick.
_wazgo_menu_fzf() {
    if (( ! ${+commands[fzf]} )); then
        zle -M "wazgo: fzf not found"
        return
    fi
    local token="${LBUFFER##*[[:space:]]}" b icon
    local -i i w=4
    for (( i = 1; i <= ${#_WAZGO_CV}; i++ )); do
        (( ${(m)#_WAZGO_CV[i]} > w )) && w=${(m)#_WAZGO_CV[i]}
    done
    (( w > 24 )) && w=24
    local -a lines picked
    for (( i = 1; i <= ${#_WAZGO_CV}; i++ )); do
        case "${_WAZGO_CT[i]}" in
            option)                _wazgo_ansi_fg opt;  icon="-" ;;
            directory)             _wazgo_ansi_fg dir;  icon="/" ;;
            file)                  _wazgo_ansi_fg file; icon="·" ;;
            subcommand|command|'') _wazgo_ansi_fg cmd;  icon="›" ;;
            *)                     _wazgo_ansi_fg arg;  icon="◇" ;;
        esac
        b="$REPLY$icon"$'\e[0m'
        # value (hidden, returned) <TAB> type icon + padded value <TAB> description
        lines+=("${_WAZGO_CV[i]}"$'\t'"$b ${(r:w:: :)_WAZGO_CV[i]}"$'\t'$'\e[2m'"${_WAZGO_CD[i]//$'\t'/ }"$'\e[0m')
    done
    _wazgo_menu_close
    zle -I
    picked=("${(@f)$(print -rl -- "${lines[@]}" | fzf --ansi --multi --delimiter=$'\t' --with-nth=2,3 --nth=1 --tabstop=2 \
        --color="${${_WAZGO_MENU_LIGHT:+light}:-dark}" \
        --color="bg:-1,bg+:${_WAZGO_MP[sel]},fg:${_WAZGO_MP[name]},fg+:${_WAZGO_MP[namesel]}:bold,selected-bg:${_WAZGO_MP[marked]}" \
        --color="hl:${_WAZGO_MP[match]}:bold,hl+:${_WAZGO_MP[match]}:bold,gutter:-1,query:${_WAZGO_MP[namesel]}:regular" \
        --color="pointer:${_WAZGO_MP[dir]},marker:${_WAZGO_MP[opt]},border:${_WAZGO_MP[border]},separator:${_WAZGO_MP[border]}" \
        --color="scrollbar:${_WAZGO_MP[thumb]},preview-border:${_WAZGO_MP[border]},header:${_WAZGO_MP[desc]},info:${_WAZGO_MP[desc]},prompt:${_WAZGO_MP[desc]}" \
        --pointer='▌' --marker='✓' --gutter=' ' --info=inline-right --no-separator \
        --no-sort \
        --query="${token#[\'\"]}" --height=60% --layout=reverse --border=rounded \
        --prompt='❯ ' --header='Tab select · Enter insert · Esc cancel' \
        --preview="$_WAZGO_FZF_PREVIEW" --preview-window=right,45%,border-left \
        | cut -f1)}")
    picked=("${(@)picked:#}")
    (( ${#picked} )) && _wazgo_menu_insert "${picked[@]}"
    zle reset-prompt
}

_wazgo_menu_open() {
    _wazgo_wrap_syntax_highlight
    if [[ -z "${LBUFFER//[[:space:]]/}" ]] || ! _wazgo_fetch_candidates "$LBUFFER"; then
        zle "${_WAZGO_TAB_FALLBACK:-expand-or-complete}"
        return
    fi
    _wazgo_clear
    _WAZGO_MENU_ACTIVE=1 _WAZGO_MENU_SEL=1 _WAZGO_MENU_TOP=1
    _WAZGO_MENU_KEYMAP="$KEYMAP"
    _wazgo_menu_palette
    _wazgo_menu_prompt_width; _WAZGO_MENU_PW=$REPLY
    zle -K wazgo-menu
    if (( ${#_WAZGO_CV} == 1 )); then
        # A lone match is taken right away, then the popup shows what follows.
        _wazgo_menu_next
        return
    fi
    _wazgo_menu_render
}

_wazgo_menu_down() { _WAZGO_MENU_SEL=$(( _WAZGO_MENU_SEL % ${#_WAZGO_CV} + 1 )); _wazgo_menu_render }
_wazgo_menu_up()   { _WAZGO_MENU_SEL=$(( (_WAZGO_MENU_SEL + ${#_WAZGO_CV} - 2) % ${#_WAZGO_CV} + 1 )); _wazgo_menu_render }

_wazgo_menu_accept() {
    local -i i=$_WAZGO_MENU_SEL
    _wazgo_menu_close
    _wazgo_menu_insert "${_WAZGO_CV[i]}"
    _wazgo_suggest
}

# Tab in the popup: take the selection and move on to the next argument, like
# Warp. The popup stays open while what follows has candidates (claude → mcp →
# add, or a directory's contents) and closes when nothing does.
_wazgo_menu_next() {
    _wazgo_menu_insert "${_WAZGO_CV[_WAZGO_MENU_SEL]}"
    _wazgo_menu_refresh
    [[ -n "$_WAZGO_MENU_ACTIVE" ]] || _wazgo_suggest
}

_wazgo_menu_cancel() { _wazgo_menu_close; zle -R }

# Close, then replay the key through the normal keymap.
_wazgo_menu_other() { _wazgo_menu_close; zle -U "$KEYS" }

_wazgo_menu_refresh() {
    if [[ -n "${LBUFFER//[[:space:]]/}" ]] && _wazgo_fetch_candidates "$LBUFFER"; then
        _WAZGO_MENU_SEL=1 _WAZGO_MENU_TOP=1
        _wazgo_menu_render
    else
        _wazgo_menu_cancel
    fi
}

_wazgo_menu_type() {
    zle .self-insert
    if [[ "$KEYS" == " " ]]; then
        _wazgo_menu_close
        _wazgo_suggest
        return
    fi
    _wazgo_menu_refresh
}

_wazgo_menu_backspace() { zle .backward-delete-char; _wazgo_menu_refresh }

if [[ "${WAZGO_ZSH_POPUP:-1}" != "0" ]]; then
    [[ "$COLORTERM" == (truecolor|24bit) ]] || zmodload zsh/nearcolor 2>/dev/null
    () {
        local w k
        for w in open next down up accept cancel other type backspace fzf; do
            zle -N _wazgo_menu_$w
        done
        bindkey -N wazgo-menu
        bindkey -M wazgo-menu -R '^@'-'^_' _wazgo_menu_other
        bindkey -M wazgo-menu -R ' '-'~' _wazgo_menu_type
        # \M-^@ through \M-^? are bytes 0x80-0xFF: the lead/continuation
        # bytes of UTF-8 text. They must self-insert, not replay as keys.
        bindkey -M wazgo-menu -R '\M-^@'-'\M-^?' _wazgo_menu_type
        bindkey -M wazgo-menu '^I' _wazgo_menu_next
        for k in '^N' '^[[B' '^[OB'; do bindkey -M wazgo-menu "$k" _wazgo_menu_down; done
        for k in '^[[Z' '^P' '^[[A' '^[OA'; do bindkey -M wazgo-menu "$k" _wazgo_menu_up; done
        for k in '^M' '^J'; do bindkey -M wazgo-menu "$k" _wazgo_menu_accept; done
        for k in '^?' '^H'; do bindkey -M wazgo-menu "$k" _wazgo_menu_backspace; done
        for k in '^[' '^G' '^C'; do bindkey -M wazgo-menu "$k" _wazgo_menu_cancel; done
        bindkey -M wazgo-menu '^F' _wazgo_menu_fzf
        for k in '^[[C' '^[[D' '^[OC' '^[OD' '^[[H' '^[[F' '^[OH' '^[OF' '^[[1~' '^[[4~' \
                 '^[[3~' '^[[1;5C' '^[[1;5D' '^[[1;3C' '^[[1;3D' '^[f' '^[b' '^[[200~'; do
            bindkey -M wazgo-menu "$k" _wazgo_menu_other
        done
        # Fall back to whatever Tab did before (fzf-tab, expand-or-complete)
        # when wazgo has no candidates, e.g. for commands without a spec.
        typeset -g _WAZGO_TAB_FALLBACK="${$(bindkey '^I')##* }"
        [[ "$_WAZGO_TAB_FALLBACK" == (_wazgo_menu_open|undefined-key|) ]] && _WAZGO_TAB_FALLBACK=expand-or-complete
        bindkey '^I' _wazgo_menu_open
    }
fi

# Ctrl-X Ctrl-W forces wazgo completion even when compdef registration is disabled.
zle -C wazgo-complete complete-word _wazgo_complete
bindkey '^X^W' wazgo-complete

_wazgo_wrap_syntax_highlight
