package main

import (
	"flag"
	"fmt"
	"io"
	"sort"
	"strings"
)

// synopses is each command's usage line. Long flags are written with two
// dashes: Go's flag package accepts one or two, and two is what people
// expect to type; single-letter flags keep one.
var synopses = map[string]string{
	"init":        "isolagent init [--flavors-dir dir] | init --project [dir]",
	"run":         "isolagent run [--flavor name] [-c | -s id] [--shell] [-p host:guest]... [dir]",
	"exec":        "isolagent exec [--flavor name] [dir|name]",
	"ps":          "isolagent ps",
	"down":        "isolagent down [--flavor name] [dir|name]",
	"allow":       "isolagent allow [--flavor name] [dir|name] <host>",
	"ports":       "isolagent ports [--flavor name] [dir|name] [-p host:guest]...",
	"egress-log":  "isolagent egress-log [--summary] [--flavor name] [dir|name]",
	"image build": "isolagent image build [--disk GiB] [-o file] <flavor-dir>",
	"shell":       "isolagent shell [--image file [dir]]",
	"prune":       "isolagent prune",
	"clean":       "isolagent clean [-y] [--flavor name]",
}

// commandOrder is how the top-level usage lists the commands.
var commandOrder = []string{"init", "run", "exec", "ps", "down", "allow", "ports", "egress-log", "image build", "shell", "prune", "clean"}

// setUsage makes fs print its help in the form used here: the command's
// synopsis, then one line per flag, long names with two dashes.
func setUsage(fs *flag.FlagSet) {
	fs.Usage = func() {
		w := fs.Output()
		if s, ok := synopses[fs.Name()]; ok {
			fmt.Fprintln(w, "usage:", s)
		} else {
			fmt.Fprintln(w, "usage: isolagent", fs.Name())
		}
		printFlags(w, fs)
	}
}

// printFlags lists fs's flags: name, value placeholder, description, default.
func printFlags(w io.Writer, fs *flag.FlagSet) {
	var lines [][2]string
	fs.VisitAll(func(f *flag.Flag) {
		name := "--" + f.Name
		if len(f.Name) == 1 {
			name = "-" + f.Name
		}
		if kind, _ := flag.UnquoteUsage(f); kind != "" {
			name += " " + kind
		}
		usage := strings.ReplaceAll(f.Usage, "`", "")
		if f.DefValue != "" && f.DefValue != "false" && f.DefValue != "0" {
			usage += fmt.Sprintf(" (default %s)", f.DefValue)
		}
		lines = append(lines, [2]string{name, usage})
	})
	if len(lines) == 0 {
		return
	}
	width := 0
	for _, l := range lines {
		width = max(width, len(l[0]))
	}
	fmt.Fprintln(w, "flags:")
	for _, l := range lines {
		fmt.Fprintf(w, "  %-*s  %s\n", width, l[0], l[1])
	}
}

// topUsage is what isolagent prints with no command, or for help, -h, --help.
func topUsage(w io.Writer) {
	fmt.Fprintln(w, "isolagent runs coding agents in isolated microVMs. Commands:")
	width := 0
	for _, c := range commandOrder {
		width = max(width, len(synopses[c]))
	}
	descriptions := map[string]string{
		"init":        "write config.toml and the example flavors (or a project's .isolagent.toml); never overwrites",
		"run":         "start the flavor's agent in a sandbox for dir (default: here), or join the running one",
		"exec":        "a second terminal (zsh) in a running sandbox",
		"ps":          "list running sandboxes",
		"down":        "stop a sandbox",
		"allow":       "let one running sandbox reach host (or .domain) until it stops",
		"ports":       "publish sandbox ports on the host's 127.0.0.1; with no -p, list them",
		"egress-log":  "follow a sandbox's egress log, or summarize it",
		"image build": "build a flavor's Dockerfile into images/<flavor>.ext4, without Docker",
		"shell":       "an interactive shell in a throwaway VM",
		"prune":       "remove what crashed supervisors left behind",
		"clean":       "delete a flavor's image and agent state, including the agent login",
	}
	for _, c := range commandOrder {
		fmt.Fprintf(w, "  %-*s  %s\n", width, synopses[c], descriptions[c])
	}
	fmt.Fprintln(w, "\n<command> -h shows the command's flags. Long flags take -- (one dash is accepted too).")
}

// sortedNames is for tests: the commands the usage knows.
func sortedNames() []string {
	names := make([]string, 0, len(synopses))
	for n := range synopses {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
