#!/usr/bin/env bash
# wazgo one-command installer for macOS, Linux, and Windows Git Bash/MSYS2.
# Usage:
#   curl -fsSL https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.sh | bash
# Optional local flags: --version v0.1.0 --install-dir <dir> --shell zsh|bash|fish --no-profile --no-path

set -euo pipefail

VERSION="${WAZGO_VERSION:-latest}"
REF="${WAZGO_REF:-main}"
INSTALL_DIR="${WAZGO_INSTALL_DIR:-$HOME/.local/bin}"
SHELL_NAME=""
NO_PROFILE=0
NO_PATH=0

while [ "$#" -gt 0 ]; do
    case "$1" in
        --version)
            VERSION="${2:?--version requires a value}"
            shift 2
            ;;
        --ref)
            REF="${2:?--ref requires a value}"
            shift 2
            ;;
        --install-dir)
            INSTALL_DIR="${2:?--install-dir requires a value}"
            shift 2
            ;;
        --shell)
            SHELL_NAME="${2:?--shell requires a value}"
            shift 2
            ;;
        --no-profile)
            NO_PROFILE=1
            shift
            ;;
        --no-path)
            NO_PATH=1
            shift
            ;;
        -h|--help)
            cat <<'EOF'
Usage: install.sh [--version vX.Y.Z] [--ref REF] [--install-dir DIR] [--shell zsh|bash|fish] [--no-profile] [--no-path]
EOF
            exit 0
            ;;
        *)
            echo "unknown argument: $1" >&2
            exit 2
            ;;
    esac
done

bin_name="wazgo"
ext="tar.gz"
case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    MINGW*|MSYS*|CYGWIN*)
        os=windows
        bin_name="wazgo.exe"
        ext="zip"
        ;;
    *) echo "unsupported OS: $(uname -s)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

asset="wazgo_${os}_${arch}.${ext}"
if [ "$VERSION" = latest ]; then
    url="https://github.com/meimingqi222/wazgo/releases/latest/download/$asset"
else
    url="https://github.com/meimingqi222/wazgo/releases/download/$VERSION/$asset"
fi

mkdir -p "$INSTALL_DIR"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
bin="$INSTALL_DIR/$bin_name"

install_binary() {
    local src="$1"
    local dst="$2"
    if [ "$os" = windows ] && [ -f "$dst" ]; then
        if command -v taskkill.exe >/dev/null 2>&1; then
            taskkill.exe //F //IM wazgo.exe >/dev/null 2>&1 || true
        fi
        if ! install -m 0755 "$src" "$dst" 2>/dev/null; then
            local backup="${dst}.old.$$"
            mv -f "$dst" "$backup" 2>/dev/null || true
            install -m 0755 "$src" "$dst"
            rm -f "$backup" 2>/dev/null || true
        fi
        return
    fi
    install -m 0755 "$src" "$dst"
}

installed=0
archive="$tmp/$asset"
echo "Downloading $url"
if curl -fsSL "$url" -o "$archive" 2>/dev/null; then
    if [ "$ext" = zip ]; then
        if command -v unzip >/dev/null 2>&1; then
            unzip -q -o "$archive" -d "$tmp" 2>/dev/null || true
        elif command -v powershell.exe >/dev/null 2>&1; then
            powershell.exe -NoProfile -Command "Expand-Archive -LiteralPath '$(cygpath -w "$archive")' -DestinationPath '$(cygpath -w "$tmp")' -Force" 2>/dev/null || true
        fi
    else
        tar -xzf "$archive" -C "$tmp" 2>/dev/null || true
    fi
    if [ -f "$tmp/$bin_name" ]; then
        install_binary "$tmp/$bin_name" "$bin"
        installed=1
    fi
fi

if [ "$installed" -eq 0 ]; then
    if ! command -v go >/dev/null 2>&1; then
        echo "release asset is unavailable and Go is not installed; install Go or publish a release first" >&2
        exit 1
    fi
    echo "Release asset unavailable; building with go install github.com/meimingqi222/wazgo@$REF"
    go install "github.com/meimingqi222/wazgo@$REF"
    gopath="$(go env GOPATH)"
    if [ ! -f "$gopath/bin/$bin_name" ]; then
        echo "go install did not produce $gopath/bin/$bin_name" >&2
        exit 1
    fi
    install_binary "$gopath/bin/$bin_name" "$bin"
fi

"$bin" session-id >/dev/null

if [ -z "$SHELL_NAME" ]; then
    SHELL_NAME="$(basename "${SHELL:-zsh}")"
    SHELL_NAME="${SHELL_NAME%.exe}"
fi

profile_updated=0
profile=""
init_file=""
if [ "$NO_PROFILE" -eq 0 ]; then
    case "$SHELL_NAME" in
        zsh)
            profile="$HOME/.zshrc"
            init_file="$INSTALL_DIR/wazgo-init.zsh"
            init_fallback='eval "$(wazgo init zsh)"'
            path_line="export PATH=\"$INSTALL_DIR:\$PATH\""
            ;;
        bash)
            if [ "$os" = darwin ] || [ "$os" = windows ]; then
                profile="$HOME/.bashrc"
                if [ "$os" = darwin ]; then
                    profile="$HOME/.bash_profile"
                fi
            else
                profile="$HOME/.bashrc"
            fi
            init_file="$INSTALL_DIR/wazgo-init.bash"
            init_fallback='eval "$(wazgo init bash)"'
            path_line="export PATH=\"$INSTALL_DIR:\$PATH\""
            ;;
        fish)
            profile="$HOME/.config/fish/config.fish"
            init_file="$INSTALL_DIR/wazgo-init.fish"
            init_fallback='wazgo init fish | source'
            path_line="fish_add_path \"$INSTALL_DIR\""
            ;;
        *)
            echo "unsupported login shell '$SHELL_NAME'; add wazgo init manually" >&2
            ;;
    esac
fi

if [ -n "$init_file" ]; then
    "$bin" init "$SHELL_NAME" > "$init_file"
fi

if [ -n "$profile" ]; then
    mkdir -p "$(dirname "$profile")"
    touch "$profile"
    block_file="$tmp/profile-block"
    {
        printf '# >>> wazgo >>>\n'
        if [ "$NO_PATH" -eq 0 ]; then
            printf '%s\n' "$path_line"
        fi
        if [ "$SHELL_NAME" = fish ]; then
            printf 'if test -f "%s"\n' "$init_file"
            printf '    source "%s"\n' "$init_file"
            printf 'else if type -q wazgo\n'
            printf '    %s\n' "$init_fallback"
            printf 'end\n'
        else
            printf 'if [ -f "%s" ]; then\n' "$init_file"
            printf '    source "%s"\n' "$init_file"
            printf 'elif command -v wazgo >/dev/null 2>&1; then\n'
            printf '    %s\n' "$init_fallback"
            printf 'fi\n'
        fi
        printf '# <<< wazgo <<<\n'
    } > "$block_file"

    if grep -q '# >>> wazgo >>>' "$profile" 2>/dev/null && grep -q '# <<< wazgo <<<' "$profile" 2>/dev/null; then
        cp "$profile" "$profile.bak-wazgo-$(date +%Y%m%d%H%M%S)"
        awk -v bf="$block_file" '
            /# >>> wazgo >>>/ {
                while ((getline line < bf) > 0) print line
                close(bf)
                skip = 1
                next
            }
            /# <<< wazgo <<</ { skip = 0; next }
            !skip { print }
        ' "$profile" > "$tmp/profile.new"
        mv "$tmp/profile.new" "$profile"
        profile_updated=1
    elif grep -q '# >>> wazgo >>>' "$profile" 2>/dev/null; then
        # Opening marker without its closing marker: the old block boundary
        # is unknown, so replacing in place could delete user content after
        # it. Leave the profile untouched and let the user fix the marker.
        echo "wazgo: $profile has '# >>> wazgo >>>' without a closing marker; leaving it unchanged" >&2
    else
        if [ -s "$profile" ]; then
            cp "$profile" "$profile.bak-wazgo-$(date +%Y%m%d%H%M%S)"
        fi
        printf '\n' >> "$profile"
        cat "$block_file" >> "$profile"
        profile_updated=1
    fi
fi

echo "Installed wazgo to $bin"
if [ "$profile_updated" -eq 1 ]; then
    echo "Shell integration added/updated in $profile"
    echo "Restart your shell, or run: source $profile"
else
    echo 'Add wazgo init to your shell configuration manually.'
fi
