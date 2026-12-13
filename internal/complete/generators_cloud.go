package complete

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

func init() {
	registerRequestGenerator(terraformWorkspacesForRequest, "workspace_list", "terraform_workspace_list")
	registerCommandGenerator([]string{"tofu"}, tofuWorkspaces, "list_workspaces")
}

func init() {
	registerGenerator(ghPrs, "list_pr")
	registerGenerator(terraformAddresses, "address_list")
	registerGenerator(azResourceGroups, "resource_groups")
	registerGenerator(terraformOutputs, "output_list")
	registerGenerator(terraformStates, "state_list")
	registerGenerator(nxProjects, "workspace_targets")
	registerGenerator(uvProjectDependencies, "project_dependencies")
	registerGenerator(firebaseProjectAliases, "project_aliases")
	registerGenerator(vagrantMachines, "vagrant_machines")
	registerGenerator(vagrantBoxes, "vagrant_boxes")
	registerGenerator(awsProfiles, "profiles")
	registerGenerator(awsS3Buckets, "s3_buckets")
	registerGenerator(ghCurrentRepo, "api_graphql_string_viewer")
	registerGenerator(ghRepos, "repo_list_owner")
	registerGenerator(goTools, "tool_generator")
	registerGenerator(azSubscriptions, "subscriptions")
	registerGenerator(azWebApps, "webapps")
	registerGenerator(azVMs, "vms")
	registerGenerator(azStorageAccounts, "storage_accounts")
	registerGenerator(gcloudProjects, "gcloud_projects")
}

func ghPrs(cwd string) []Suggestion {
	out := cachedCommand(15*time.Second, cwd, "gh", "pr", "list", "--limit", "30", "--json", "number,title,headRefName")
	var prs []struct {
		Number int    `json:"number"`
		Title  string `json:"title"`
		Branch string `json:"headRefName"`
	}
	if json.Unmarshal([]byte(out), &prs) != nil {
		return nil
	}
	var res []Suggestion
	for _, pr := range prs {
		num := strconv.Itoa(pr.Number)
		res = append(res, Suggestion{Value: num, Display: num + " " + pr.Title, Description: pr.Branch, Type: TypeArgument})
	}
	return res
}

var azResourceGroups = commandOutputGenerator(commandOutputSpec{
	description: "resource group",
	command:     "az",
	args:        []string{"group", "list", "--query", "[].name", "-o", "tsv"},
	cacheTTL:    time.Minute,
})

var terraformAddresses = commandOutputGenerator(commandOutputSpec{
	description: "resource address",
	command:     "terraform",
	args:        []string{"state", "list"},
	cacheTTL:    10 * time.Second,
})

func tofuWorkspaces(cwd string) []Suggestion {
	out := cachedCommand(10*time.Second, cwd, "tofu", "workspace", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: "workspace", Type: TypeArgument})
		}
	}
	return res
}

func terraformOutputs(cwd string) []Suggestion {
	out := cachedCommand(10*time.Second, cwd, "terraform", "output", "-json")
	var values map[string]any
	if json.Unmarshal([]byte(out), &values) != nil {
		return nil
	}
	var res []Suggestion
	for name := range values {
		res = append(res, Suggestion{Value: name, Display: name, Description: "output", Type: TypeArgument})
	}
	return res
}

func terraformStates(cwd string) []Suggestion {
	return terraformAddresses(cwd)
}

func terraformWorkspacesForRequest(req Request, query string) []Suggestion {
	binary := "terraform"
	if requestCommandName(req) == "terragrunt" {
		binary = "terragrunt"
	}
	out := cachedCommand(10*time.Second, req.Cwd, binary, "workspace", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "*"))
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: "workspace", Type: TypeArgument})
		}
	}
	return res
}

var nxProjects = commandOutputGenerator(commandOutputSpec{
	description: "workspace project",
	command:     "nx",
	args:        []string{"show", "projects"},
	cacheTTL:    10 * time.Second,
})

func goTools(cwd string) []Suggestion {
	out := cachedCommand(time.Hour, cwd, "go", "tool")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			name := filepath.Base(fields[0])
			res = append(res, Suggestion{Value: name, Display: name, Description: "go tool", Type: TypeArgument})
		}
	}
	return res
}

var azSubscriptions = commandOutputGenerator(commandOutputSpec{
	description: "subscription",
	command:     "az",
	args:        []string{"account", "list", "--query", "[].name", "-o", "tsv"},
	cacheTTL:    time.Minute,
})

var azWebApps = commandOutputGenerator(commandOutputSpec{
	description: "web app",
	command:     "az",
	args:        []string{"webapp", "list", "--query", "[].name", "-o", "tsv"},
	cacheTTL:    time.Minute,
})

var azVMs = commandOutputGenerator(commandOutputSpec{
	description: "virtual machine",
	command:     "az",
	args:        []string{"vm", "list", "--query", "[].name", "-o", "tsv"},
	cacheTTL:    time.Minute,
})

var azStorageAccounts = commandOutputGenerator(commandOutputSpec{
	description: "storage account",
	command:     "az",
	args:        []string{"storage", "account", "list", "--query", "[].name", "-o", "tsv"},
	cacheTTL:    time.Minute,
})

var gcloudProjects = commandOutputGenerator(commandOutputSpec{
	description: "project",
	command:     "gcloud",
	args:        []string{"projects", "list", "--format=value(projectId)"},
	cacheTTL:    time.Minute,
})

func uvProjectDependencies(cwd string) []Suggestion {
	data, err := readFileLimit(filepath.Join(cwd, "pyproject.toml"), maxCompletionFileSize)
	if err != nil {
		return nil
	}
	quotedRE := regexp.MustCompile(`^[\s,]*["']([A-Za-z0-9_.-]+)`) // package name at the start of a dependency string
	var res []Suggestion
	inDeps := false
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "dependencies") && strings.Contains(trimmed, "[") {
			inDeps = true
			continue
		}
		if inDeps && strings.HasPrefix(trimmed, "]") {
			inDeps = false
			continue
		}
		if !inDeps {
			continue
		}
		if m := quotedRE.FindStringSubmatch(line); len(m) == 2 {
			res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "project dependency", Type: TypeArgument})
		}
	}
	return dedupeSuggestions(res)
}

func firebaseProjectAliases(cwd string) []Suggestion {
	for _, dir := range parentDirList(cwd) {
		data, err := readFileLimit(filepath.Join(dir, ".firebaserc"), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var cfg struct {
			Projects map[string]string `json:"projects"`
		}
		if json.Unmarshal(data, &cfg) != nil {
			return nil
		}
		var res []Suggestion
		for alias, project := range cfg.Projects {
			res = append(res, Suggestion{Value: alias, Display: alias, Description: project, Type: TypeArgument})
		}
		return res
	}
	return nil
}

func vagrantMachines(cwd string) []Suggestion {
	out := runCommand(cwd, "vagrant", "status", "--machine-readable")
	seen := map[string]bool{}
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Split(line, ",")
		if len(fields) >= 4 && fields[2] == "state" && !seen[fields[1]] {
			seen[fields[1]] = true
			res = append(res, Suggestion{Value: fields[1], Display: fields[1], Description: "vagrant machine", Type: TypeArgument})
		}
	}
	return res
}

func vagrantBoxes(cwd string) []Suggestion {
	out := cachedCommand(5*time.Minute, cwd, "vagrant", "box", "list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "vagrant box", Type: TypeArgument})
		}
	}
	return res
}

func awsProfiles(cwd string) []Suggestion {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	var res []Suggestion
	add := func(name string) {
		if name != "" && !seen[name] {
			seen[name] = true
			res = append(res, Suggestion{Value: name, Display: name, Description: "AWS profile", Type: TypeArgument})
		}
	}
	for _, file := range []string{"config", "credentials"} {
		data, err := readFileLimit(filepath.Join(home, ".aws", file), maxCompletionFileSize)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
				name := strings.TrimSuffix(strings.TrimPrefix(line, "["), "]")
				name = strings.TrimPrefix(name, "profile ")
				add(name)
			}
		}
	}
	return res
}

func awsS3Buckets(cwd string) []Suggestion {
	out := cachedCommand(30*time.Second, cwd, "aws", "s3", "ls")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 3 {
			res = append(res, Suggestion{Value: fields[len(fields)-1], Display: line, Description: "S3 bucket", Type: TypeArgument})
		}
	}
	return res
}

var ghCurrentRepo = commandOutputGenerator(commandOutputSpec{
	description: "current repository",
	command:     "gh",
	args:        []string{"repo", "view", "--json", "nameWithOwner", "--jq", ".nameWithOwner"},
	cacheTTL:    30 * time.Second,
})

func ghRepos(cwd string) []Suggestion {
	out := cachedCommand(30*time.Second, cwd, "gh", "repo", "list", "--limit", "100", "--json", "nameWithOwner,description", "--jq", ".[] | .nameWithOwner + \"\t\" + (.description // \"\")")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, desc, _ := strings.Cut(line, "\t")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: name, Description: desc, Type: TypeArgument})
		}
	}
	return res
}
