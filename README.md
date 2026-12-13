# wazgo
Warp-style command prediction and spec-driven completion in Go — ghost text predictions from history, offline spec completions, optional LLM fallback, for zsh/bash/fish/PowerShell

## Install

Windows PowerShell 5.1 (`powershell.exe`) or PowerShell 7+ (`pwsh`):

```powershell
irm https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.ps1 | iex
```

macOS (zsh/bash/fish; the script also supports Linux):

```bash
curl -fsSL https://raw.githubusercontent.com/meimingqi222/wazgo/main/scripts/install.sh | bash
```

The installer downloads the newest matching release binary, or falls back to `go install github.com/meimingqi222/wazgo@main` when no release asset exists yet and Go is installed. Set `WAZGO_VERSION` to install a specific release tag, and set `WAZGO_REF` to a branch, tag, or commit to change the fallback source. By default it also adds or upgrades a marked `wazgo` block in the shell profile and ensures the install directory is on PATH. On Windows it pre-generates `wazgo-init.ps1` plus lazy-loaded completion/predictor companion files, so a new shell dot-sources a small local script instead of launching the wazgo executable during startup. Use `-NoProfile`/`-NoPath` on Windows or `--no-profile`/`--no-path` on macOS/Linux to skip those changes.

Release assets are built by `.github/workflows/release.yml` when a `v*` tag is pushed; assets cover Windows, macOS, and Linux on amd64/arm64.

## Usage

Restart the shell after installation. Use `Tab` for spec completion and `Ctrl+Space` for whole-command prediction from history. In PowerShell 7.2+ with PSReadLine 2.2.2+, wazgo also registers an automatic predictor subsystem, so typing can show spec-driven full-command suggestions without pressing Tab. Candidate insertion never includes the description text.

| Shell | Tab completion UX | Controls |
|---|---|---|
| zsh | wazgo registers spec `compdef`s, uses `_describe` for aligned descriptions/type labels, and enables selectable completion menus when no menu style is configured | `WAZGO_ZSH_MENU=0` leaves menu configuration unchanged; `WAZGO_ZSH_COMPDEF=0` keeps existing compdefs and leaves wazgo on `Ctrl+X Ctrl+W` |
| fish | uses fish's native completion pager with candidate descriptions; fish may merge or prefer its built-in completions for commands such as `git` | no extra setting |
| bash | registers spec completions ahead of command-specific bash-completion hooks, shows ambiguous candidates on the first Tab, and marks/colors file types; GNU Readline cannot render per-candidate descriptions independently | `WAZGO_BASH_READLINE=0` leaves Readline settings unchanged; `WAZGO_BASH_COMPLETIONS=0` keeps existing command completions |
| PowerShell/pwsh | PowerShell 7.2+ can show automatic spec predictions in PSReadLine `ListView`; Tab opens wazgo's bordered ANSI completion popup with colors, icons, descriptions, selection highlight, keyboard filtering, and directory separators for easy continued completion; unsupported editing states fall back to PSReadLine `MenuComplete` | `WAZGO_FANCY_MENU=0` or `WAZGO_MENU_STYLE=native` uses the simpler native `MenuComplete`; `WAZGO_MENU_COMPLETE=0` keeps PowerShell's default inline Tab behavior; `WAZGO_PREDICTOR=0` disables automatic prediction; `WAZGO_PREDICTOR_VIEW` can set another PSReadLine prediction view |

In the PowerShell popup, `Up`/`Down`/`Tab` move selection, `Enter` inserts the candidate and closes the popup, printable keys keep filtering, `Backspace` edits the query, and `Esc`/`Ctrl+C` closes the popup. Fancy rendering is used only for the common single-line, cursor-at-end case; multi-line input, a mid-line cursor, or a very narrow console falls back to native completion. In zsh menu selection, `Ctrl+C`/`Ctrl+G` aborts the menu and restores the pre-completion text; press `Ctrl+U` afterward if you want an empty command line.

The PowerShell popup is still an inline terminal UI rather than Warp's terminal-owned floating overlay: it cannot float above unrelated screen content, and rows it uses may remain in terminal scrollback. The automatic predictor is the closest supported PowerShell approximation of Warp's auto-opening UI. It uses a small runtime-compiled `ICommandPredictor` plus one persistent `wazgo complete-server` child process per interactive pwsh session, so warm completion round trips are usually only a few milliseconds. The predictor assembly is precompiled during installation when possible and otherwise cached by source hash, and the fancy Tab popup is compiled lazily on first use; after the installer-generated profile migration, a fresh interactive pwsh integration load is typically around 100ms instead of the hundreds of milliseconds required to launch and compile through the large native binary, while re-loading it in the same session is typically in the single-digit millisecond range. PSReadLine's prediction latency budget can still cause the very first cold keystroke to be skipped, and PSReadLine may mix `[History]` entries with `[wazgo]` entries when `PredictionSource` is `HistoryAndPlugin`. Automatic wazgo predictions are prefix-filtered for readability; the manual Tab popup retains broader fuzzy matching. Windows PowerShell 5.1 cannot support predictor subsystems and therefore uses the Tab popup only.

## Completion specs

A completion spec is structured data describing a CLI's subcommands, options, positional arguments, static values, file/folder arguments, and dynamic value generators.

wazgo embeds 1,170 command signatures: the handwritten and autogenerated PowerShell specs from [warpdotdev/command-signatures](https://github.com/warpdotdev/command-signatures), plus manually written specs for `pi` and high-value Windows-native CLIs (`pwsh`, `powershell`, `wsl`, `winget`, `pipx`, `choco`, `scoop`, `nuget`, and `msbuild`). Static subcommand/option/argument completion works offline for all of them. In PowerShell, `winget` completion is delegated to Microsoft's official `winget complete` protocol when winget is installed, so package names and versions come from winget itself.

Dynamic generators are implemented in Go on a best-effort basis (currently 174 referenced generator names). Implemented generators cover common local/system state such as git refs, Docker objects, kubectl resources, package-manager inventory, ffmpeg codecs/devices, Terraform workspaces, Node/Turbo task metadata, WSL distributions, Claude/Codex MCP server names, and bounded npm registry package search. Specs referencing an unimplemented generator still provide their static completions, but not that dynamic value list.

Upstream provenance and license attribution are in `internal/complete/specs/UPSTREAM.txt` and `internal/complete/specs/LICENSE-warp-command-signatures`.

## Generator architecture

Dynamic generators are deliberately implemented in Go rather than Lua or another embedded scripting language. Warp/Fig generator logic is JavaScript/TypeScript, so Lua cannot reuse it upstream; it would still require manual ports while adding runtime, sandboxing, deployment, debugging, and startup-cost complexity. JavaScript runtimes such as goja are more compatible in theory, but the imported command signatures mostly contain generator *names*, not self-contained generator implementations, so they would still not provide full upstream behavior. Go implementations keep completion fast, type-checked, testable, and free of an additional runtime dependency.

Generator implementations are grouped by domain in `internal/complete/generators_<domain>.go`, with shared process/file parsing helpers in `generator_util.go`. Each domain file registers its own names with `registerGenerator` or `registerRequestGenerator`, so adding coverage normally means editing one domain file plus tests. `generator_registration_test.go` catches dropped/nil registrations and coverage regressions.

Simple command-output generators use the table-driven `commandOutputSpec` adapter instead of handwritten boilerplate. Slow or stable inventory/network results are cached on disk with short TTLs because each completion is a new process; cache files live under the OS user cache directory (`WAZGO_CACHE_DIR` overrides the root, and `WAZGO_COMPLETION_CACHE=0` disables caching). Live state such as git refs, Docker containers, kubectl resources, and tmux sessions is intentionally not cached.
