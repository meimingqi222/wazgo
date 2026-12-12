package complete

import "strings"

func init() {
	registerGenerator(dockerRunningContainers, "running_docker_containers")
	registerGenerator(dockerAllContainers, "docker_containers", "all_docker_containers")
	registerGenerator(dockerImages, "image_with_tags", "docker_images")
	registerGenerator(dockerComposeServices, "compose_services")
	registerGenerator(dockerSwarmNodes, "list_docker_swarm_nodes")
	registerGenerator(dockerSwarmServices, "list_docker_services")
	registerGenerator(dockerPlugins, "list_docker_plugins")
	registerGenerator(dockerContexts, "all_docker_contexts")
	registerGenerator(dockerPausedContainers, "paused_docker_containers")
	registerGenerator(dockerNetworks, "list_docker_networks")
	registerGenerator(dockerVolumes, "docker_volumes", "list_docker_volumes")
	registerGenerator(dockerSecrets, "list_docker_secrets")
	registerGenerator(dockerStacks, "list_docker_stacks")
}

func dockerRunningContainers(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "ps", "--format", "{{.Names}}")
	return linesToSuggestions(out, "running container")
}

func dockerAllContainers(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "ps", "-a", "--format", "{{.Names}}")
	return linesToSuggestions(out, "container")
}

func dockerImages(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "images", "--format", "{{.Repository}}:{{.Tag}}")
	var res []Suggestion
	for _, s := range linesToSuggestions(out, "image") {
		if !strings.HasSuffix(s.Value, ":<none>") && s.Value != "<none>:<none>" {
			res = append(res, s)
		}
	}
	return res
}

func dockerPausedContainers(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "ps", "--filter", "status=paused", "--format", "{{.Names}}")
	return linesToSuggestions(out, "paused container")
}

func dockerNetworks(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "network", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "network")
}

func dockerVolumes(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "volume", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "volume")
}

func dockerSecrets(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "secret", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "secret")
}

func dockerStacks(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "stack", "ls", "--format", "{{.Name}}")
	return linesToSuggestions(out, "stack")
}

func dockerComposeServices(cwd string) []Suggestion {
	out := runCommand(cwd, "docker", "compose", "config", "--services")
	return linesToSuggestions(out, "compose service")
}

func dockerSwarmNodes(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "node", "ls", "--format", "{{.Hostname}}"), "swarm node")
}

func dockerSwarmServices(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "service", "ls", "--format", "{{.Name}}"), "swarm service")
}

func dockerPlugins(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "plugin", "ls", "--format", "{{.Name}}"), "plugin")
}

func dockerContexts(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "docker", "context", "ls", "--format", "{{.Name}}"), "context")
}
