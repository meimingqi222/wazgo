package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"

	"github.com/meimingqi222/wazgo/internal/complete"
	"github.com/meimingqi222/wazgo/internal/history"
	"github.com/meimingqi222/wazgo/internal/llm"
)

func cmdDescribe(args []string) error {
	fs := flag.NewFlagSet("describe", flag.ContinueOnError)
	shell := fs.String("shell", "", "shell dialect")
	if err := fs.Parse(args); err != nil {
		return err
	}
	line := strings.Join(fs.Args(), " ")
	if strings.TrimSpace(line) == "" {
		return fmt.Errorf("describe requires a command line, e.g.: wazgo describe -- \"git rebase -i\"")
	}
	eng := complete.NewEngine(complete.GlobalRegistry())
	desc := eng.Describe(complete.Request{Line: line, Shell: *shell})
	if desc == nil {
		fmt.Println("No specification found for this command.")
		return nil
	}
	fmt.Printf("Command:     %s\n", desc.CommandPath)
	fmt.Printf("Token:       %s (%s)\n", desc.Token, desc.Kind)
	if desc.Usage != "" {
		fmt.Printf("Usage:       %s\n", desc.Usage)
	}
	if desc.Text != "" {
		fmt.Printf("Description: %s\n", desc.Text)
	}
	return nil
}

func cmdSpecs(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: wazgo specs <validate <file-or-dir> | list>")
	}
	switch args[0] {
	case "validate":
		target := complete.DefaultExternalSpecsDir()
		if len(args) > 1 {
			target = args[1]
		}
		results, err := complete.ValidateSpecPath(target)
		if err != nil {
			return err
		}
		if len(results) == 0 {
			fmt.Printf("No .json spec files found in %s\n", target)
			return nil
		}
		paths := make([]string, 0, len(results))
		for p := range results {
			paths = append(paths, p)
		}
		sort.Strings(paths)
		errCount, warnCount := 0, 0
		for _, p := range paths {
			issues := results[p]
			if len(issues) == 0 {
				fmt.Printf("OK    %s\n", p)
				continue
			}
			for _, iss := range issues {
				if iss.Severity == "error" {
					errCount++
				} else {
					warnCount++
				}
				fmt.Printf("      %s: %s\n", p, iss.String())
			}
		}
		fmt.Printf("\nChecked %d file(s): %d error(s), %d warning(s)\n", len(paths), errCount, warnCount)
		if errCount > 0 {
			return fmt.Errorf("spec validation failed with %d error(s)", errCount)
		}
		return nil
	case "list":
		names := complete.GlobalRegistry().SpecNames()
		fmt.Printf("%d spec(s) available:\n", len(names))
		for _, n := range names {
			fmt.Println(n)
		}
		return nil
	default:
		return fmt.Errorf("unknown specs subcommand: %s (expected validate or list)", args[0])
	}
}

func cmdAliases(args []string) error {
	if len(args) == 0 || args[0] == "list" {
		aliases := complete.LoadAllUserAliases()
		if len(aliases) == 0 {
			fmt.Printf("No user aliases configured. File path: %s\n", complete.DefaultAliasesFile())
			return nil
		}
		keys := make([]string, 0, len(aliases))
		for k := range aliases {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			fmt.Printf("%s=%s\n", k, aliases[k])
		}
		return nil
	}
	if args[0] == "sync" {
		fs := flag.NewFlagSet("aliases sync", flag.ContinueOnError)
		shell := fs.String("shell", "", "shell to import aliases from (bash|zsh|fish|pwsh)")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		added, total, filePath, err := complete.SyncShellAliases(*shell)
		if err != nil {
			return err
		}
		fmt.Printf("Synced %d new alias(es) (%d total) into %s\n", added, total, filePath)
		fmt.Println("Run `wazgo init <shell>` (or re-run install) to register newly added alias names for Tab completion.")
		return nil
	}
	return fmt.Errorf("unknown aliases subcommand: %s (expected list or sync)", args[0])
}

func cmdDoctor() error {
	fmt.Println("wazgo doctor")
	fmt.Println("============")

	// 1. Binary & platform
	exe, _ := os.Executable()
	fmt.Printf("[OK]   Binary:         %s (%s/%s)\n", exe, runtime.GOOS, runtime.GOARCH)

	// 2. History DB
	dbPath := history.DefaultPath()
	db, err := history.Open(dbPath)
	if err != nil {
		fmt.Printf("[FAIL] History DB:     %s (%v)\n", dbPath, err)
	} else {
		defer db.Close()
		var sizeKB int64
		if info, statErr := os.Stat(dbPath); statErr == nil {
			sizeKB = info.Size() / 1024
		}
		total := db.Count()
		ignored := db.ListIgnored()
		fmt.Printf("[OK]   History DB:     %s (%d KB, %d commands, %d ignored)\n",
			dbPath, sizeKB, total, len(ignored))
	}

	// 3. Built-in + External specs
	reg := complete.GlobalRegistry()
	extDir := complete.DefaultExternalSpecsDir()
	extCount := countJSONFiles(extDir)
	fmt.Printf("[OK]   Specs:          %d total (external dir: %s, %d custom files)\n",
		len(reg.SpecNames()), extDir, extCount)

	// 4. User aliases
	aliasPath := complete.DefaultAliasesFile()
	aliases := complete.LoadAllUserAliases()
	aliasStatus := "none configured"
	if len(aliases) > 0 {
		aliasStatus = fmt.Sprintf("%d active", len(aliases))
	}
	fmt.Printf("[OK]   Aliases:        %s (%s)\n", aliasPath, aliasStatus)

	// 5. LLM configuration
	if r, err := llm.Resolve(); err != nil {
		fmt.Printf("[WARN] LLM fallback:   %v\n", err)
	} else if r.Provider != nil {
		fmt.Printf("[OK]   LLM fallback:   enabled (%s, model=%s, from %s)\n", r.Name, r.Provider.Model, r.Source)
	} else if r.Disabled {
		fmt.Printf("[INFO] LLM fallback:   off (wazgo llm set <provider> to enable)\n")
	} else {
		fmt.Printf("[INFO] LLM fallback:   not configured (wazgo llm set <provider>, e.g. deepseek)\n")
	}

	// 6. Shell profile integration checks
	fmt.Println("\nShell integration checks:")
	checkProfileIntegration("zsh", "~/.zshrc")
	checkProfileIntegration("bash", "~/.bashrc")
	checkProfileIntegration("fish", "~/.config/fish/config.fish")
	checkProfileIntegration("nushell", "~/.config/nushell/config.nu")
	if runtime.GOOS == "windows" {
		if home, err := os.UserHomeDir(); err == nil {
			checkProfileFile("pwsh (PS7)", filepath.Join(home, "Documents", "PowerShell", "Microsoft.PowerShell_profile.ps1"))
			checkProfileFile("Windows PS5.1", filepath.Join(home, "Documents", "WindowsPowerShell", "Microsoft.PowerShell_profile.ps1"))
		}
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			predDir := filepath.Join(localAppData, "wazgo", "predictor")
			dlls, _ := filepath.Glob(filepath.Join(predDir, "wazgo-predictor-*.dll"))
			if len(dlls) > 0 {
				fmt.Printf("  [OK]   PowerShell Predictor DLL cache: %d file(s) in %s\n", len(dlls), predDir)
			} else {
				fmt.Printf("  [INFO] PowerShell Predictor DLL cache: not built yet (auto-builds on first pwsh start)\n")
			}
		}
	}
	return nil
}

func countJSONFiles(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, ent := range entries {
		if !ent.IsDir() && strings.HasSuffix(strings.ToLower(ent.Name()), ".json") {
			n++
		}
	}
	return n
}

func checkProfileIntegration(label, tildePath string) {
	home, err := os.UserHomeDir()
	if err != nil {
		return
	}
	full := filepath.Join(home, strings.TrimPrefix(tildePath, "~/"))
	checkProfileFile(label, full)
}

func checkProfileFile(label, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		fmt.Printf("  [--]   %-14s %s (not found)\n", label, path)
		return
	}
	if strings.Contains(string(data), "wazgo") {
		fmt.Printf("  [OK]   %-14s %s (wazgo hook detected)\n", label, path)
	} else {
		fmt.Printf("  [INFO] %-14s %s (exists, no wazgo hook)\n", label, path)
	}
}
