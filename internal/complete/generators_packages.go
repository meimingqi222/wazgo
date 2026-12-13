package complete

import (
	"strings"
	"time"
)

func init() {
	registerRequestGenerator(aptAvailablePackagesForRequest, "list_prefix")
}

func init() {
	registerGenerator(brewFormulae, "formulae_generator")
	registerGenerator(brewOutdatedFormulae, "outdated_formula_generator")
	registerGenerator(brewServices, "services")
	registerGenerator(dpkgPackages, "list_prefix")
	registerGenerator(pipPackages, "list_packages", "pip_installed_packages")
	registerGenerator(brewCasks, "uninstall_cask")
	registerGenerator(installedPackages, "list_installed_packages", "list_all_packages")
	registerGenerator(aptAvailablePackages, "list_available_packages")
	registerGenerator(aptUpgradablePackages, "list_upgradable")
	registerGenerator(debFilesInCwd, "list_all_deb_files_in_cwd")
	registerGenerator(pkgTarFilesInCwd, "list_all_pkg_tar_files_in_cwd")
}

var brewFormulae = commandOutputGenerator(commandOutputSpec{
	description: "installed formula",
	command:     "brew",
	args:        []string{"list", "-1"},
	cacheTTL:    5 * time.Minute,
	globalCache: true,
})

var brewOutdatedFormulae = commandOutputGenerator(commandOutputSpec{
	description: "outdated formula",
	command:     "brew",
	args:        []string{"outdated", "--quiet"},
	cacheTTL:    2 * time.Minute,
	globalCache: true,
})

func brewServices(cwd string) []Suggestion {
	out := cachedGlobalCommand(30*time.Second, cwd, "brew", "services", "list")
	var res []Suggestion
	for i, line := range strings.Split(out, "\n") {
		if i == 0 || strings.TrimSpace(line) == "" {
			continue // header row: Name Status User File
		}
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: fields[0], Description: "brew service", Type: TypeArgument})
		}
	}
	return res
}

var brewCasks = commandOutputGenerator(commandOutputSpec{
	description: "installed cask",
	command:     "brew",
	args:        []string{"list", "--cask", "-1"},
	cacheTTL:    5 * time.Minute,
	globalCache: true,
})

var dpkgPackages = commandOutputGenerator(commandOutputSpec{
	description: "installed package",
	command:     "dpkg-query",
	args:        []string{"-W", "-f=${Package}\n"},
	cacheTTL:    5 * time.Minute,
	globalCache: true,
})

func pipPackages(cwd string) []Suggestion {
	out := cachedGlobalCommand(5*time.Minute, cwd, "pip", "list", "--format=freeze")
	if out == "" {
		out = cachedGlobalCommand(5*time.Minute, cwd, "pip3", "list", "--format=freeze")
	}
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(line, "==")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: "installed package", Type: TypeArgument})
		}
	}
	return res
}

func installedPackages(cwd string) []Suggestion {
	if out := cachedGlobalCommand(5*time.Minute, cwd, "pacman", "-Qq"); out != "" {
		return linesToSuggestions(out, "installed package")
	}
	if out := cachedGlobalCommand(5*time.Minute, cwd, "rpm", "-qa", "--qf", "%{NAME}\n"); out != "" {
		return linesToSuggestions(out, "installed package")
	}
	return dpkgPackages(cwd)
}

func aptAvailablePackagesForRequest(req Request, query string) []Suggestion {
	switch requestCommandName(req) {
	case "apt", "apt-get", "aptitude":
		return aptAvailablePackages(req.Cwd)
	}
	return nil
}

var aptAvailablePackages = commandOutputGenerator(commandOutputSpec{
	description: "available package",
	command:     "apt-cache",
	args:        []string{"pkgnames"},
	cacheTTL:    30 * time.Minute,
	globalCache: true,
})

func aptUpgradablePackages(cwd string) []Suggestion {
	out := cachedGlobalCommand(5*time.Minute, cwd, "apt", "list", "--upgradable")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "Listing...") {
			continue
		}
		name, _, _ := strings.Cut(line, "/")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: line, Description: "upgradable package", Type: TypeArgument})
		}
	}
	return res
}

func debFilesInCwd(cwd string) []Suggestion {
	return filesWithSuffix(cwd, "Debian package", ".deb")
}

func pkgTarFilesInCwd(cwd string) []Suggestion {
	return filesWithSuffix(cwd, "package archive", ".pkg.tar", ".pkg.tar.zst", ".pkg.tar.xz", ".pkg.tar.gz")
}
