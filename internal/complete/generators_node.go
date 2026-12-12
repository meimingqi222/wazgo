package complete

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func init() {
	registerRequestGenerator(packageJSONContextForRequest, "until_package_json_do_cd")
	registerRequestGenerator(nodeModuleBinsForRequest, "until_node_modules_do_cd")
	registerRequestGenerator(turboTasksForRequest, "until_turbo_json_do_cd")
	registerRequestGenerator(rushProjects, "until_rush_json_do_cd")
	registerRequestGenerator(npmSearchForRequest, "npms_search", "npm_registry_search")
}

func init() {
	registerGenerator(npmScripts, "npm_scripts", "get_scripts_generator", "scripts", "vp_tasks_generator")
	registerGenerator(npmWorkspaces, "workspace_generator", "workspace_packages_generator", "workspace_names_generator", "vp_workspace_packages_generator")
	registerGenerator(npmDependencies, "dependencies_generator")
}

func npmScripts(cwd string) []Suggestion {
	data, err := readFileLimit(filepath.Join(cwd, "package.json"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	var pkg struct {
		Scripts map[string]string `json:"scripts"`
	}
	if json.Unmarshal(data, &pkg) != nil {
		return nil
	}
	var out []Suggestion
	for name, cmd := range pkg.Scripts {
		out = append(out, Suggestion{Value: name, Display: name, Description: cmd, Type: TypeArgument})
	}
	return out
}

func npmWorkspaces(cwd string) []Suggestion {
	pkg := readPackageJSON(cwd)
	if pkg == nil {
		return nil
	}
	var names []string
	switch ws := pkg["workspaces"].(type) {
	case []any:
		for _, w := range ws {
			if s, ok := w.(string); ok {
				names = append(names, s)
			}
		}
	case map[string]any:
		if arr, ok := ws["packages"].([]any); ok {
			for _, w := range arr {
				if s, ok := w.(string); ok {
					names = append(names, s)
				}
			}
		}
	}
	// Workspace globs like "packages/*" — expand one level against the filesystem.
	var out []Suggestion
	for _, pattern := range names {
		matches, _ := filepath.Glob(filepath.Join(cwd, filepath.FromSlash(pattern)))
		if len(matches) == 0 {
			out = append(out, Suggestion{Value: pattern, Display: pattern, Description: "workspace", Type: TypeArgument})
			continue
		}
		for _, m := range matches {
			if sub := readPackageJSON(m); sub != nil {
				if name, ok := sub["name"].(string); ok {
					out = append(out, Suggestion{Value: name, Display: name, Description: "workspace package", Type: TypeArgument})
					continue
				}
			}
			rel, _ := filepath.Rel(cwd, m)
			out = append(out, Suggestion{Value: rel, Display: rel, Description: "workspace", Type: TypeArgument})
		}
	}
	return out
}

func npmDependencies(cwd string) []Suggestion {
	pkg := readPackageJSON(cwd)
	if pkg == nil {
		return nil
	}
	var out []Suggestion
	for _, field := range []string{"dependencies", "devDependencies"} {
		if deps, ok := pkg[field].(map[string]any); ok {
			for name, ver := range deps {
				desc := field
				if v, ok := ver.(string); ok {
					desc = field + " " + v
				}
				out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
			}
		}
	}
	return out
}

func packageJSONContextForRequest(req Request, query string) []Suggestion {
	line := " " + strings.ToLower(req.Line) + " "
	if strings.Contains(line, " remove ") || strings.Contains(line, " uninstall ") || strings.Contains(line, " update ") || strings.Contains(line, " upgrade ") {
		return append(npmDependencies(req.Cwd), npmWorkspaces(req.Cwd)...)
	}
	return npmScripts(req.Cwd)
}

func nodeModuleBinsForRequest(req Request, query string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	for _, dir := range parentDirList(req.Cwd) {
		entries, err := os.ReadDir(filepath.Join(dir, "node_modules", ".bin"))
		if err != nil {
			continue
		}
		for _, ent := range entries {
			name := ent.Name()
			for _, suffix := range []string{".cmd", ".ps1", ".exe"} {
				name = strings.TrimSuffix(name, suffix)
			}
			if name != "" && !seen[name] {
				seen[name] = true
				out = append(out, Suggestion{Value: name, Display: name, Description: "node_modules binary", Type: TypeArgument})
			}
		}
		if len(out) > 0 {
			break
		}
	}
	return out
}

func turboTasksForRequest(req Request, query string) []Suggestion {
	seen := map[string]bool{}
	var out []Suggestion
	add := func(name, desc string) {
		if name != "" && !seen[name] {
			seen[name] = true
			out = append(out, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
		}
	}
	for _, dir := range parentDirList(req.Cwd) {
		data, err := readFileLimit(filepath.Join(dir, "turbo.json"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var turbo struct {
			Tasks    map[string]any `json:"tasks"`
			Pipeline map[string]any `json:"pipeline"`
		}
		if json.Unmarshal(data, &turbo) == nil {
			for name := range turbo.Tasks {
				add(name, "turbo task")
			}
			for name := range turbo.Pipeline {
				add(name, "turbo task")
			}
		}
		break
	}
	for _, s := range npmScripts(req.Cwd) {
		add(s.Value, "package script")
	}
	return out
}

var npmSearchClient = &http.Client{Timeout: 900 * time.Millisecond}

func npmSearchForRequest(req Request, query string) []Suggestion {
	query = strings.TrimSpace(query)
	if len(query) < 2 || strings.ContainsAny(query, " \t") {
		return nil
	}
	endpoint := "https://registry.npmjs.org/-/v1/search?size=20&text=" + url.QueryEscape(query)
	body := cacheRemember("npm-search\x00"+query, 10*time.Minute, func() string {
		resp, err := npmSearchClient.Get(endpoint)
		if err != nil {
			return ""
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return ""
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxCompletionFileSize))
		if err != nil {
			return ""
		}
		return string(data)
	})
	if body == "" {
		return nil
	}
	var result struct {
		Objects []struct {
			Package struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			} `json:"package"`
		} `json:"objects"`
	}
	if err := json.Unmarshal([]byte(body), &result); err != nil {
		return nil
	}
	var res []Suggestion
	for _, object := range result.Objects {
		pkg := object.Package
		if pkg.Name != "" {
			res = append(res, Suggestion{Value: pkg.Name, Display: pkg.Name, Description: pkg.Description, Type: TypeArgument})
		}
	}
	return res
}

var rushPackageNameRE = regexp.MustCompile(`"packageName"\s*:\s*"([^"]+)"`)

func rushProjects(req Request, query string) []Suggestion {
	for _, dir := range parentDirList(req.Cwd) {
		data, err := readFileLimit(filepath.Join(dir, "rush.json"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var res []Suggestion
		for _, m := range rushPackageNameRE.FindAllStringSubmatch(string(data), -1) {
			res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "Rush project", Type: TypeArgument})
		}
		return dedupeSuggestions(res)
	}
	return nil
}
