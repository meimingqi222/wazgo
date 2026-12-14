# wazgo

Warp-style command prediction and spec-driven completion in Go — a single self-contained binary with sub-millisecond warm latency, offline spec completions, multi-tier local prediction, and optional LLM fallback for **zsh, bash, fish, PowerShell (`pwsh` / Windows PowerShell 5.1), and Nushell**.

## Install

No Go toolchain is required once a release binary is published; the installers automatically download the matching prebuilt binary (Windows / macOS / Linux on `amd64` / `arm64`) and only fall back to `go install` if no matching asset is available.

**Windows PowerShell 5.1 (`powershell.exe`) or PowerShell 7+ (`pwsh`)**:

```powershell
irm https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.ps1 | iex
```

**macOS / Linux (zsh, bash, fish)**:

```bash
curl -fsSL https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.sh | bash
```

**Nushell** (after installing the `wazgo` binary):

```nu
wazgo init nushell | save -f ($nu.default-config-dir | path join "wazgo.nu")
# then add `source ($nu.default-config-dir | path join "wazgo.nu")` to config.nu
```

Installer options:
- Set `WAZGO_VERSION=v0.1.0` to pin a specific release tag, or `WAZGO_REF` to change the fallback source ref.
- Use `-NoProfile` / `-NoPath` (Windows) or `--no-profile` / `--no-path` (macOS/Linux) to skip profile or `PATH` edits.
- Use `-Local` / `-SourceDir <dir>` on Windows to build and install directly from a local checkout (automatically stops running `wazgo` background servers before replacing `wazgo.exe`).
- Release assets are built automatically by `.github/workflows/release.yml` on `v*` tags.

## Highlights

- **Multi-tier local prediction (offline-first)**: `sequence` → `workflow` → `retry` (after non-zero exit) → `cwd_history` → `global_history` → `completer` fallback → optional LLM tier, configured with `wazgo llm set` or environment variables (`WAZGO_LLM_*`, then `OPENAI_API_KEY`, `DEEPSEEK_API_KEY`, `ANTHROPIC_API_KEY`, `GEMINI_API_KEY`, `WAZGO_OLLAMA=1`).
- **Stale suggestion filtering & privacy**: validates file/directory arguments locally before suggesting old commands, filters sensitive commands and redacts secret environment values during variable completion, and supports persistent ignore rules via `wazgo ignore`.
- **Rich completion engine**:
  - **1,909 embedded specs** packed in compressed `specs.zip` with lazy loading (including modern CLIs such as `devin`, `agy`, `claude`, `codex`, `gemini`, `ollama`, `aider`, `cursor`, `windsurf`, `opencode`, `jj`, `k9s`, `lazygit`, `zellij`, `podman`, `tofu`, `nix`, `supabase`, `biome`, `vitest`, `zig`, `zed`, `starship`, `atuin`, `delta`, `hyperfine`, `kind`, `argocd`, `redis-cli`, `duckdb`, `k6`, `sops`, `wazgo`, plus PowerShell cmdlets and Windows CLIs).
  - Compound command parsing (`|`, `&&`, `||`, `;`, leading `KEY=VAL ` env assignments), recursive alias expansion (up to 5 levels, cycle-safe, auto-registered for Tab), short-flag cluster completion (`rm -r` → `-rf`), environment variable completion (`$VAR` / `${VAR}` / `$env:VAR`), symlink-aware path completion, and Fig spec `priority` / `exclusiveOn` / `isRepeatable` / `isPersistent` semantics.
  - Persistent zero-fork `complete-server` (used by PowerShell and zsh) with tiered LRU+TTL generator caching, in-flight request coalescing, and short-TTL directory caching (~0.05–0.3ms warm round trips, ~22 MB RSS).
  - Automatic Cobra `__complete` delegation fallback for supported Go CLIs (`kubectl`, `helm`, `gh`, `argocd`, `kind`, `podman`, `ollama`, etc.) when static specs and built-in Go generators yield no argument values (`WAZGO_COBRA_COMPLETE=0` to disable).

## Shell UX & Controls

Restart your shell (or source your profile) after installation.

| Shell | UX | Controls |
|---|---|---|
| **PowerShell / `pwsh`** | PowerShell 7.2+ registers an `ICommandPredictor` backed by a persistent `complete-server` for real-time suggestions combining local history prediction and spec completion. `Tab` opens a Warp-style bordered charcoal popup with type badges, prefix & fuzzy subsequence bold highlighting, 24-bit gradient description fade, and live keyboard filtering; inside it `Up`/`Down`/`Shift+Tab` move, `Tab` takes the selection and continues with the next argument (like zsh: `claude` → `mcp` → `add`), and `Enter` inserts and closes. Space remains ordinary input; on PowerShell 7.2+, set WAZGO_MENU_AUTO=1 or WAZGO_PREDICTOR_VIEW=ListView for PSReadLine's native automatic suggestion list. Precompiled DLL + deferred hook keeps `wazgo-init.ps1` startup around ~30–60ms. | `WAZGO_FANCY_MENU=0` or `WAZGO_MENU_STYLE=native`, `WAZGO_TRUECOLOR=0`, `WAZGO_MENU_COMPLETE=0`, `WAZGO_MENU_AUTO=1`, `WAZGO_PREDICTOR=0`, `WAZGO_PREDICTOR_VIEW`, `WAZGO_DEFER_INIT=0` |
| **zsh** | Real-time inline ghost text (`→` / `Ctrl+E` / `End` to accept, `Alt+f` to accept word, proactive zero-state suggestions) and a Warp-style `Tab` popup card (type badges, bold prefix/fuzzy matches, grey descriptions, live filtering; `Up`/`Down` move, `Tab` takes the selection and continues with the next argument (`claude` → `mcp` → `add`), `Enter` inserts and closes, `Ctrl+F` opens the same list in fzf with preview and multi-select, `Esc` closes), backed by a persistent zero-fork `complete-server` over private FDs. | `WAZGO_ZSH_POPUP=0` (plain zsh/fzf-tab menu on `Tab`), `WAZGO_ZSH_SERVER=0`, `WAZGO_ZSH_THEME=0`, `WAZGO_ZSH_MENU=0`, `WAZGO_ZSH_COMPDEF=0` (leaves wazgo on `Ctrl+X Ctrl+W`) |
| **fish** | Native fish pager with aligned descriptions, session-scoped Warp charcoal colors, and `Ctrl+Space` history prediction. | `WAZGO_FISH_THEME=0` |
| **bash** | Registers spec completions ahead of command-specific hooks with default fallback (`complete -D`) and `Ctrl+Space` prediction. | `WAZGO_BASH_READLINE=0`, `WAZGO_BASH_COMPLETIONS=0` |
| **Nushell** | Native `external_completer` closure feeding `wazgo complete` values and descriptions directly into Nushell's completion menu. | `wazgo init nushell` |

In the PowerShell popup, `Up`/`Down`/`Tab` navigate, `Enter` inserts and closes, printable keys filter live, `Backspace` edits the filter, and `Esc`/`Ctrl+C` dismisses. In zsh menu selection, `Ctrl+C`/`Ctrl+G` aborts and restores the pre-completion buffer.

## CLI Utilities

```bash
wazgo doctor                           # inspect binary, DB, specs, aliases, LLM, and shell hooks
wazgo describe -- "git rebase -i"      # explain the command, subcommand, option, or arg under cursor
wazgo specs validate [file-or-dir]     # validate custom JSON specs in ~/.config/wazgo/specs/
wazgo specs list                       # list all 1,909+ available command specs
wazgo aliases list                     # show active aliases (aliases.json + WAZGO_ALIASES)
wazgo aliases sync [--shell pwsh|zsh|bash|fish]  # import shell aliases into aliases.json
wazgo ignore "<command>"               # hide a command from future autosuggestions
wazgo ignore --list | --remove "<cmd>" # manage ignored suggestions
wazgo import --shell <shell>           # import existing shell history
wazgo stats                            # show history count, spec count, and LLM status
wazgo llm set deepseek [--model M]     # pick an LLM provider; prompts for the key (hidden) and saves it to ~/.config/wazgo/llm.json (mode 600)
wazgo llm show | test | off            # show the active provider (key masked), send one real request, or turn the LLM tier off
```

LLM precedence: `wazgo llm off` → `WAZGO_LLM_BASE_URL`/`WAZGO_LLM_*` → `llm.json` → vendor keys. Providers: `openai`, `deepseek`, `anthropic`, `gemini`, `ollama`, and `openai-compatible` (needs `--base-url` and `--model`). Without a key in `llm.json`, the preset's vendor variable (e.g. `DEEPSEEK_API_KEY`) is used.

Custom specs can be placed as `*.json` files in `~/.config/wazgo/specs/` (`%APPDATA%\wazgo\specs\` on Windows, or override via `WAZGO_SPECS_DIR`) to add new commands or override built-ins without rebuilding.

## Architecture & Spec Provenance

Dynamic generators are written in Go (`internal/complete/generators_*.go`) rather than embedding a JavaScript runtime, keeping the binary small (~14 MB), fast to start, and dependency-free. Generators cover git refs, Docker/Podman objects, kubectl/Helm resources, package managers, Terraform/Tofu workspaces, Node/Turbo/Make/Cargo/Go targets, WSL distros, tmux sessions, Claude/Codex MCP servers, and more, complemented by bounded Cobra `__complete` delegation and in-memory LRU+TTL caching (plus optional disk cache under the OS cache dir, configurable via `WAZGO_CACHE_DIR` and `WAZGO_COMPLETION_CACHE=0`).

Upstream provenance and license attribution are in `internal/complete/specs/UPSTREAM.txt`, `internal/complete/specs/LICENSE-warp-command-signatures`, and `internal/complete/specs/LICENSE-carapace-bin`. Commands that only [carapace-bin](https://github.com/carapace-sh/carapace-bin) covered are imported with `cd internal/complete && go run importcarapace.go && go generate .` (requires `carapace` on `PATH`; existing specs are never overwritten).
