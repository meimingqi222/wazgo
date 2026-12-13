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
	registerCommandGenerator([]string{"podman"}, podmanRunningContainers, "podman_running_containers")
	registerCommandGenerator([]string{"podman"}, podmanAllContainers, "podman_containers")
	registerCommandGenerator([]string{"podman"}, podmanImages, "podman_images")
}

var dockerRunningContainers = commandOutputGenerator(commandOutputSpec{
	description: "running container",
	command:     "docker",
	args:        []string{"ps", "--format", "{{.Names}}"},
})

var dockerAllContainers = commandOutputGenerator(commandOutputSpec{
	description: "container",
	command:     "docker",
	args:        []string{"ps", "-a", "--format", "{{.Names}}"},
})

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

var podmanRunningContainers = commandOutputGenerator(commandOutputSpec{
	description: "running container",
	command:     "podman",
	args:        []string{"ps", "--format", "{{.Names}}"},
})

var podmanAllContainers = commandOutputGenerator(commandOutputSpec{
	description: "container",
	command:     "podman",
	args:        []string{"ps", "-a", "--format", "{{.Names}}"},
})

func podmanImages(cwd string) []Suggestion {
	out := runCommand(cwd, "podman", "images", "--format", "{{.Repository}}:{{.Tag}}")
	var res []Suggestion
	for _, s := range linesToSuggestions(out, "image") {
		if !strings.HasSuffix(s.Value, ":<none>") && s.Value != "<none>:<none>" {
			res = append(res, s)
		}
	}
	return res
}

var dockerPausedContainers = commandOutputGenerator(commandOutputSpec{
	description: "paused container",
	command:     "docker",
	args:        []string{"ps", "--filter", "status=paused", "--format", "{{.Names}}"},
})

var dockerNetworks = commandOutputGenerator(commandOutputSpec{
	description: "network",
	command:     "docker",
	args:        []string{"network", "ls", "--format", "{{.Name}}"},
})

var dockerVolumes = commandOutputGenerator(commandOutputSpec{
	description: "volume",
	command:     "docker",
	args:        []string{"volume", "ls", "--format", "{{.Name}}"},
})

var dockerSecrets = commandOutputGenerator(commandOutputSpec{
	description: "secret",
	command:     "docker",
	args:        []string{"secret", "ls", "--format", "{{.Name}}"},
})

var dockerStacks = commandOutputGenerator(commandOutputSpec{
	description: "stack",
	command:     "docker",
	args:        []string{"stack", "ls", "--format", "{{.Name}}"},
})

var dockerComposeServices = commandOutputGenerator(commandOutputSpec{
	description: "compose service",
	command:     "docker",
	args:        []string{"compose", "config", "--services"},
})

var dockerSwarmNodes = commandOutputGenerator(commandOutputSpec{
	description: "swarm node",
	command:     "docker",
	args:        []string{"node", "ls", "--format", "{{.Hostname}}"},
})

var dockerSwarmServices = commandOutputGenerator(commandOutputSpec{
	description: "swarm service",
	command:     "docker",
	args:        []string{"service", "ls", "--format", "{{.Name}}"},
})

var dockerPlugins = commandOutputGenerator(commandOutputSpec{
	description: "plugin",
	command:     "docker",
	args:        []string{"plugin", "ls", "--format", "{{.Name}}"},
})

var dockerContexts = commandOutputGenerator(commandOutputSpec{
	description: "context",
	command:     "docker",
	args:        []string{"context", "ls", "--format", "{{.Name}}"},
})
