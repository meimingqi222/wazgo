package complete

func init() {
	registerGenerator(tmuxSessions, "session_names", "target_session")
	registerGenerator(tmuxClients, "target_client")
	registerGenerator(tmuxWindows, "window_name")
	registerGenerator(tmuxPanes, "src_pane", "target_pane")
	registerGenerator(tmuxBuffers, "buffer_name")
	registerCommandGenerator([]string{"zellij"}, zellijSessions, "zellij_sessions")
}

func tmuxSessions(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-sessions", "-F", "#{session_name}"), "session")
}

func tmuxClients(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-clients", "-F", "#{client_name}"), "client")
}

func tmuxWindows(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-windows", "-a", "-F", "#{window_name}"), "window")
}

func tmuxPanes(cwd string) []Suggestion {
	out := runCommand(cwd, "tmux", "list-panes", "-a", "-F", "#{session_name}:#{window_index}.#{pane_index}")
	return linesToSuggestions(out, "pane")
}

func tmuxTargets(cwd string) []Suggestion {
	return append(tmuxSessions(cwd), tmuxWindows(cwd)...)
}

func tmuxBuffers(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "tmux", "list-buffers", "-F", "#{buffer_name}"), "buffer")
}

func zellijSessions(cwd string) []Suggestion {
	return linesToSuggestions(runCommand(cwd, "zellij", "list-sessions", "--short", "--no-formatting"), "session")
}
