package complete

import "strings"

func init() {
	registerRequestGenerator(kubectlNamespacesForRequest, "namespace")
	registerRequestGenerator(kubectlRunningPodsForRequest, "running_pods")
	registerRequestGenerator(kubectlTypeOrNameForRequest, "type_or_type_slash_name")
	registerRequestGenerator(kubectlRolesForRequest, "role")
	registerRequestGenerator(kubectlClusterRolesForRequest, "cluster_role")
}

func init() {
	registerGenerator(kubectlContexts, "context")
	registerGenerator(kubectlDeployments, "deployments")
	registerGenerator(kubectlResources, "resource_type", "resource", "type_or_type_slash_name")
	registerGenerator(kubectlNodes, "node")
	registerGenerator(kubectlNamespaces, "namespace")
	registerGenerator(kubectlRunningPods, "running_pods")
	registerGenerator(kubectlClusters, "cluster")
}

func kubectlContexts(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "kubectl", "config", "get-contexts", "-o", "name"), "context")
}

func kubectlDeployments(cwd string) []Suggestion {
	out := runCommand(cwd, "kubectl", "get", "deployments", "-o", "name")
	var res []Suggestion
	for _, s := range linesToSuggestions(out, "deployment") {
		s.Value = strings.TrimPrefix(s.Value, "deployment.apps/")
		s.Display = s.Value
		res = append(res, s)
	}
	return res
}

func kubectlResources(cwd string) []Suggestion {
	out := runCommand(cwd, "kubectl", "api-resources", "--no-headers", "--cached=true")
	var res []Suggestion
	seen := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || seen[fields[0]] {
			continue
		}
		seen[fields[0]] = true
		res = append(res, Suggestion{Value: fields[0], Display: fields[0], Description: "resource type", Type: TypeArgument})
	}
	if len(res) == 0 {
		// Fallback static list when the cluster is unreachable.
		for _, r := range []string{"pods", "services", "deployments", "nodes", "namespaces", "configmaps", "secrets", "ingress", "jobs", "cronjobs", "statefulsets", "daemonsets", "persistentvolumeclaims"} {
			res = append(res, Suggestion{Value: r, Display: r, Description: "resource type", Type: TypeArgument})
		}
	}
	return res
}

func kubectlNames(cwd, resource string, args ...string) []Suggestion {
	return kubeNames(cwd, "kubectl", resource, args...)
}

func kubeNames(cwd, binary, resource string, args ...string) []Suggestion {
	argv := []string{"get", resource, "--no-headers", "-o", "custom-columns=NAME:.metadata.name"}
	argv = append(argv, args...)
	return linesToSuggestions(runCommand(cwd, binary, argv...), "resource")
}

func kubectlNodes(cwd string) []Suggestion {
	return kubectlNames(cwd, "nodes")
}

func kubectlNamespaces(cwd string) []Suggestion {
	return kubectlNames(cwd, "namespaces")
}

func kubectlNamespacesForRequest(req Request, query string) []Suggestion {
	return kubectlNames(req.Cwd, "namespaces", kubectlConnectionArgs(req)...)
}

func kubectlRunningPods(cwd string) []Suggestion {
	return kubectlNames(cwd, "pods", "--field-selector=status.phase=Running")
}

func kubectlFlagValues(req Request, longName, shortName string) map[string]string {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	values := map[string]string{}
	for i, token := range tokens {
		if token == longName || (shortName != "" && token == shortName) {
			if i+1 < len(tokens) {
				values[strings.TrimLeft(longName, "-")] = tokens[i+1]
			}
			continue
		}
		if value, ok := strings.CutPrefix(token, longName+"="); ok {
			values[strings.TrimLeft(longName, "-")] = value
			continue
		}
		if shortName != "" && strings.HasPrefix(token, shortName) && !strings.HasPrefix(token, "--") && len(token) > len(shortName) {
			value := strings.TrimPrefix(token[len(shortName):], "=")
			values[strings.TrimLeft(longName, "-")] = value
		}
	}
	return values
}

func kubectlNamespace(req Request) string {
	return kubectlFlagValues(req, "--namespace", "-n")["namespace"]
}

func kubectlContext(req Request) string {
	return kubectlFlagValues(req, "--context", "")["context"]
}

func kubectlKubeconfig(req Request) string {
	tokens, _ := tokenizeForCompletion(req.Line, req.Shell)
	value := ""
	attached := false
	for i, token := range tokens {
		if token == "--kubeconfig" && i+1 < len(tokens) {
			value = tokens[i+1]
			attached = false
			continue
		}
		if v, ok := strings.CutPrefix(token, "--kubeconfig="); ok {
			value = v
			attached = true
		}
	}
	// Shells expand a tilde when it starts a separate word, but not when it
	// follows `=` inside `--kubeconfig=~/path`.
	if attached {
		return value
	}
	return expandTildePath(value)
}

func kubectlConnectionArgs(req Request) []string {
	var args []string
	if kubeconfig := kubectlKubeconfig(req); kubeconfig != "" {
		args = append(args, "--kubeconfig", kubeconfig)
	}
	if context := kubectlContext(req); context != "" {
		args = append(args, "--context", context)
	}
	if namespace := kubectlNamespace(req); namespace != "" {
		args = append(args, "--namespace", namespace)
	}
	return args
}

func kubectlRunningPodsForRequest(req Request, query string) []Suggestion {
	args := []string{"--field-selector=status.phase=Running"}
	args = append(args, kubectlConnectionArgs(req)...)
	return kubectlNames(req.Cwd, "pods", args...)
}

func kubectlTypeOrNameForRequest(req Request, query string) []Suggestion {
	slash := strings.IndexByte(query, '/')
	if slash <= 0 {
		return kubectlResources(req.Cwd)
	}
	resourceType := query[:slash]
	values := kubectlNames(req.Cwd, resourceType, kubectlConnectionArgs(req)...)
	for i := range values {
		values[i].Value = resourceType + "/" + values[i].Value
	}
	return values
}

func kubectlClusters(cwd string) []Suggestion {
	out := runCommand(cwd, "kubectl", "config", "get-clusters")
	var res []Suggestion
	for i, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || (i == 0 && line == "NAME") {
			continue
		}
		res = append(res, Suggestion{Value: line, Display: line, Description: "cluster", Type: TypeArgument})
	}
	return res
}

func kubectlBinaryForRequest(req Request) string {
	if requestCommandName(req) == "oc" {
		return "oc"
	}
	return "kubectl"
}

func kubectlRolesForRequest(req Request, query string) []Suggestion {
	return kubeNames(req.Cwd, kubectlBinaryForRequest(req), "roles", kubectlConnectionArgs(req)...)
}

func kubectlClusterRolesForRequest(req Request, query string) []Suggestion {
	return kubeNames(req.Cwd, kubectlBinaryForRequest(req), "clusterroles", kubectlConnectionArgs(req)...)
}
