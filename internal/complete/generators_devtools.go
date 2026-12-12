package complete

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

func init() {
	registerRequestGenerator(variablesForRequest, "variables")
}

func init() {
	registerGenerator(makeTargets, "list_targets")
	registerGenerator(justRecipes, "recipes")
	registerGenerator(esbuildLoaders, "loader")
	registerGenerator(batWhenValues, "unknow_dev_null_possible", "unknow_dev_null_possible_bat", "unknow_dev_null_possible_color", "unknow_dev_null_possible_italic")
	registerGenerator(batWrapValues, "unknow_dev_null_possible_wrap")
	registerGenerator(trivySeverities, "severity_remaining")
	registerGenerator(trivyScanners, "scanners_remaining")
	registerGenerator(manSections, "sections_remaining")
	registerGenerator(ffmpegDevices, "completions_devices")
	registerGenerator(batLanguages, "completions_bat")
}

func makeTargets(cwd string) []Suggestion {
	var data []byte
	for _, name := range []string{"GNUmakefile", "makefile", "Makefile"} {
		if b, err := readFileLimit(filepath.Join(cwd, name), maxCompletionFileSize); err == nil {
			data = b
			break
		}
	}
	if len(data) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var res []Suggestion
	for _, line := range strings.Split(string(data), "\n") {
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, "\t") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, ".") {
			continue
		}
		colon := strings.IndexByte(line, ':')
		equals := strings.IndexByte(line, '=')
		if colon <= 0 || (equals >= 0 && equals < colon) {
			continue
		}
		for _, target := range strings.Fields(line[:colon]) {
			if target == "" || strings.ContainsAny(target, "%$") || seen[target] {
				continue
			}
			seen[target] = true
			res = append(res, Suggestion{Value: target, Display: target, Description: "make target", Type: TypeArgument})
		}
	}
	return res
}

func esbuildLoaders(cwd string) []Suggestion {
	var out []Suggestion
	for _, l := range []string{"js", "ts", "jsx", "tsx", "css", "json", "text", "base64", "dataurl", "file", "binary", "copy", "empty"} {
		out = append(out, Suggestion{Value: l, Display: l, Description: "loader", Type: TypeArgument})
	}
	return out
}

func ansiblePlugins(cwd string) []Suggestion {
	out := cachedGlobalCommand(time.Hour, cwd, "ansible-doc", "-l")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 {
			res = append(res, Suggestion{Value: fields[0], Display: line, Description: "Ansible plugin", Type: TypeArgument})
		}
	}
	return res
}

func batThemes(cwd string) []Suggestion {
	return linesToSuggestions(cachedGlobalCommand(time.Hour, cwd, "bat", "--list-themes"), "bat theme")
}

func batLanguages(cwd string) []Suggestion {
	out := cachedGlobalCommand(time.Hour, cwd, "bat", "--list-languages")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, _, _ := strings.Cut(strings.TrimSpace(line), ":")
		if name != "" {
			res = append(res, Suggestion{Value: name, Display: strings.TrimSpace(line), Description: "language", Type: TypeArgument})
		}
	}
	return res
}

var ffmpegCodecFlagsRE = regexp.MustCompile(`^[.A-Z]{6,7}$`)

func ffmpegCodecs(cwd string) []Suggestion {
	out := cachedGlobalCommand(time.Hour, cwd, "ffmpeg", "-hide_banner", "-codecs")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] != "=" && ffmpegCodecFlagsRE.MatchString(fields[0]) {
			res = append(res, Suggestion{Value: fields[1], Display: line, Description: "codec", Type: TypeArgument})
		}
	}
	return res
}

func ffmpegDevices(cwd string) []Suggestion {
	out := cachedGlobalCommand(time.Hour, cwd, "ffmpeg", "-hide_banner", "-devices")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && fields[1] != "=" && len(fields[0]) <= 2 && strings.Trim(fields[0], "DE.") == "" && strings.ContainsAny(fields[0], "DE") {
			res = append(res, Suggestion{Value: fields[1], Display: line, Description: "device", Type: TypeArgument})
		}
	}
	return res
}

func gpgAlgorithms(req Request) []Suggestion {
	out := cachedGlobalCommand(time.Hour, req.Cwd, "gpg", "--version")
	section := "Hash"
	if strings.Contains(req.Line, "--cipher-algo") {
		section = "Cipher"
	} else if strings.Contains(req.Line, "--compress-algo") || strings.Contains(req.Line, "--compression-algo") {
		section = "Compression"
	} else if strings.Contains(req.Line, "--digest-algo") || strings.Contains(req.Line, "--cert-digest-algo") || strings.Contains(req.Line, "--s2k-digest-algo") {
		section = "Hash"
	}
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		name, values, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok || !strings.EqualFold(strings.TrimSpace(name), section) {
			continue
		}
		for _, value := range strings.Split(values, ",") {
			value = strings.TrimSpace(value)
			if value != "" {
				res = append(res, Suggestion{Value: value, Display: value, Description: strings.ToLower(section) + " algorithm", Type: TypeArgument})
			}
		}
	}
	return res
}

func pandocFormats(cwd string, input bool) []Suggestion {
	flag := "--list-output-formats"
	desc := "output format"
	if input {
		flag = "--list-input-formats"
		desc = "input format"
	}
	out := cachedGlobalCommand(time.Hour, cwd, "pandoc", flag)
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		for _, value := range strings.FieldsFunc(line, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
			if value != "" {
				res = append(res, Suggestion{Value: value, Display: value, Description: desc, Type: TypeArgument})
			}
		}
	}
	return res
}

func softwareUpdateLabels(cwd string) []Suggestion {
	out := runCommand(cwd, "softwareupdate", "--list")
	var res []Suggestion
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if label, ok := strings.CutPrefix(line, "* Label:"); ok {
			label = strings.TrimSpace(label)
			res = append(res, Suggestion{Value: label, Display: label, Description: "software update", Type: TypeArgument})
		}
	}
	return res
}

var justVariableRE = regexp.MustCompile(`^([A-Za-z_][A-Za-z0-9_-]*)\s*(?::=|=)`)

func justRecipes(cwd string) []Suggestion {
	out := runCommand(cwd, "just", "--summary")
	if out != "" {
		var res []Suggestion
		for _, name := range strings.Fields(out) {
			res = append(res, Suggestion{Value: name, Display: name, Description: "just recipe", Type: TypeArgument})
		}
		return res
	}
	// Fallback for the common layout when just is not installed in PATH.
	for _, name := range []string{"justfile", "Justfile"} {
		data, err := readFileLimit(filepath.Join(cwd, name), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var res []Suggestion
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(line, "#") || strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
				continue
			}
			if recipe, _, ok := strings.Cut(line, ":"); ok && recipe != "" && !strings.ContainsAny(recipe, " =") {
				res = append(res, Suggestion{Value: recipe, Display: recipe, Description: "just recipe", Type: TypeArgument})
			}
		}
		return dedupeSuggestions(res)
	}
	return nil
}

func batWhenValues(cwd string) []Suggestion { return staticValues("when", "auto", "never", "always") }

func batWrapValues(cwd string) []Suggestion {
	return staticValues("wrap mode", "auto", "never", "character")
}

func trivySeverities(cwd string) []Suggestion {
	return staticValues("severity", "UNKNOWN", "LOW", "MEDIUM", "HIGH", "CRITICAL")
}

func trivyScanners(cwd string) []Suggestion {
	return staticValues("scanner", "vuln", "secret", "misconfig", "license")
}

func manSections(cwd string) []Suggestion {
	return staticValues("manual section", "1", "2", "3", "4", "5", "6", "7", "8", "9")
}

func variablesForRequest(req Request, query string) []Suggestion {
	if requestCommandName(req) != "just" {
		return nil
	}
	for _, name := range []string{"justfile", "Justfile"} {
		data, err := readFileLimit(filepath.Join(req.Cwd, name), maxCompletionFileSize)
		if err != nil {
			continue
		}
		var res []Suggestion
		for _, line := range strings.Split(string(data), "\n") {
			if m := justVariableRE.FindStringSubmatch(strings.TrimSpace(line)); len(m) == 2 {
				res = append(res, Suggestion{Value: m[1], Display: m[1], Description: "just variable", Type: TypeArgument})
			}
		}
		return dedupeSuggestions(res)
	}
	return nil
}
