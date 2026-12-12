#!/usr/bin/env bash
# wazgo one-command installer for macOS (also supports Linux).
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

case "$(uname -s)" in
    Darwin) os=darwin ;;
    Linux) os=linux ;;
    *) echo "unsupported OS: $(uname -s)" >&2; exit 1 ;;
esac

case "$(uname -m)" in
    x86_64|amd64) arch=amd64 ;;
    arm64|aarch64) arch=arm64 ;;
    *) echo "unsupported architecture: $(uname -m)" >&2; exit 1 ;;
esac

asset="wazgo_${os}_${arch}.tar.gz"
if [ "$VERSION" = latest ]; then
    url="https://github.com/meimingqi222/wazgo/releases/latest/download/$asset"
else
    url="https://github.com/meimingqi222/wazgo/releases/download/$VERSION/$asset"
fi

mkdir -p "$INSTALL_DIR"
tmp="$(mktemp -d)"
trap 'rm -rf "$tmp"' EXIT
bin="$INSTALL_DIR/wazgo"

installed=0
archive="$tmp/$asset"
echo "Downloading $url"
if curl -fsSL "$url" -o "$archive" 2>/dev/null && tar -xzf "$archive" -C "$tmp" 2>/dev/null && [ -f "$tmp/wazgo" ]; then
    install -m 0755 "$tmp/wazgo" "$bin"
    installed=1
fi

if [ "$installed" -eq 0 ]; then
    if ! command -v go >/dev/null 2>&1; then
        echo "release asset is unavailable and Go is not installed; install Go or publish a release first" >&2
        exit 1
    fi
    echo "Release asset unavailable; building with go install github.com/meimingqi222/wazgo@$REF"
    go install "github.com/meimingqi222/wazgo@$REF"
    gopath="$(go env GOPATH)"
    if [ ! -f "$gopath/bin/wazgo" ]; then
        echo "go install did not produce $gopath/bin/wazgo" >&2
        exit 1
    fi
    install -m 0755 "$gopath/bin/wazgo" "$bin"
fi

"$bin" session-id >/dev/null

if [ -z "$SHELL_NAME" ]; then
    SHELL_NAME="$(basename "${SHELL:-zsh}")"
fi

profile_updated=0
profile=""
if [ "$NO_PROFILE" -eq 0 ]; then
    case "$SHELL_NAME" in
        zsh)
            profile="$HOME/.zshrc"
            init_line='eval "$(wazgo init zsh)"'
            path_line="export PATH=\"$INSTALL_DIR:\$PATH\""
            ;;
        bash)
            if [ "$os" = darwin ]; then
                profile="$HOME/.bash_profile"
            else
                profile="$HOME/.bashrc"
            fi
            init_line='eval "$(wazgo init bash)"'
            path_line="export PATH=\"$INSTALL_DIR:\$PATH\""
            ;;
        fish)
            profile="$HOME/.config/fish/config.fish"
            init_line='wazgo init fish | source'
            path_line="fish_add_path \"$INSTALL_DIR\""
            ;;
        *)
            echo "unsupported login shell '$SHELL_NAME'; add wazgo init manually" >&2
            ;;
    esac
fi

if [ -n "$profile" ]; then
    mkdir -p "$(dirname "$profile")"
    touch "$profile"
    if ! grep -q '# >>> wazgo >>>' "$profile" 2>/dev/null; then
        if [ -s "$profile" ]; then
            cp "$profile" "$profile.bak-wazgo-$(date +%Y%m%d%H%M%S)"
        fi
        {
            printf '\n# >>> wazgo >>>\n'
            if [ "$NO_PATH" -eq 0 ]; then
                printf '%s\n' "$path_line"
            fi
            if [ "$SHELL_NAME" = fish ]; then
                printf 'if type -q wazgo\n'
                printf '    %s\n' "$init_line"
                printf 'end\n'
            else
                printf 'if command -v wazgo >/dev/null 2>&1; then\n'
                printf '    %s\n' "$init_line"
                printf 'fi\n'
            fi
            printf '# <<< wazgo <<<\n'
        } >> "$profile"
        profile_updated=1
    fi
fi

echo "Installed wazgo to $bin"
if [ "$profile_updated" -eq 1 ]; then
    echo "Shell integration added to $profile"
    echo "Restart your shell, or run: source $profile"
elif [ "$NO_PROFILE" -eq 0 ] && [ -n "$profile" ]; then
    echo "Shell integration was already present."
else
    echo 'Add wazgo init to your shell configuration manually.'
fi
