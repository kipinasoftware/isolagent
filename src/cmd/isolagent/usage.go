package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"

	"golang.org/x/term"
)

// Help colors: headings bold, command and flag names cyan, the rest plain.
const (
	bold = "\033[1m"
	cyan = "\033[36m"
)

// useColor reports whether help written to w should be colored: w is a
// terminal, NO_COLOR isn't set (no-color.org) and the terminal isn't dumb.
func useColor(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(int(f.Fd())) && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb"
}

// paint wraps s in a color, or leaves it alone when color is off. Padding is
// added by the callers around the painted text, since escape codes would
// throw off %-*s.
func paint(on bool, color, s string) string {
	if !on {
		return s
	}
	return color + s + reset
}

// pad is s followed by spaces up to width, measured on the plain text.
func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-len(s)))
}

// synopses is each command's usage line. Long flags are written with two
// dashes: Go's flag package accepts one or two, and two is what people
// expect to type; single-letter flags keep one.
var synopses = map[string]string{
	"init":       "isolagent init [--flavors-dir dir] | init --project [dir]",
	"run":        "isolagent run [--flavor name] [--name n] [-c | -s id] [--shell] [-p host:guest]... [--same-path] [--share dir]... [--read-only dir]... [--git-dir dir]... [dir]",
	"up":         "isolagent up [--flavor name] [--name n] [--cpus N] [--mem MiB] [-p host:guest]... [--idle-timeout d] [--no-project-file] [--same-path] [--share dir]... [--read-only dir]... [--git-dir dir]... [--json] [dir]",
	"exec":       "isolagent exec [--flavor name] [--name n | dir|name] [--no-tty] [--cwd path] [--env K=V]... [-- cmd [args...]]",
	"ps":         "isolagent ps [--json]",
	"top":        "isolagent top [--flavor name] [--interval d]",
	"approve":    "isolagent approve [--json] [--hash sha256] [dir]",
	"flavors":    "isolagent flavors [--json] [dir]",
	"down":       "isolagent down [--flavor name] [dir|name]",
	"allow":      "isolagent allow [--flavor name] [--save] [dir|name] <host>",
	"ports":      "isolagent ports [--flavor name] [dir|name] [-p host:guest]... [--rm port]...",
	"egress-log": "isolagent egress-log [--summary] [--flavor name] [dir|name]",
	"logs":       "isolagent logs [--console] [--prev] [-f] [--flavor name] [dir|name]",
	"build":      "isolagent build [--disk GiB] [-o file] <flavor> | build --project [--name n] [dir]",
	"shell":      "isolagent shell [--image file [dir]]",
	"prune":      "isolagent prune",
	"clean":      "isolagent clean [-y] [--flavor name]",

	"install-skills": "isolagent install-skills [--list] [--yes] [--skill name]...",
}

// descriptions is one line per command, for the top-level list and the
// top of each command's own help.
var descriptions = map[string]string{
	"init":       "write config.toml and the example flavors (or a project's .isolagent.toml); never overwrites",
	"run":        "start the flavor's agent in a sandbox for dir (default: here), or join the running one",
	"up":         "start a sandbox without a terminal and return once it's ready; it runs until down. Never asks: exit 3 needs approve, 4 needs build",
	"exec":       "a second terminal (zsh, bash or sh; or cmd) in a running sandbox; with --no-tty, cmd on this process's stdin, stdout and stderr",
	"ps":         "list running sandboxes",
	"top":        "live CPU, memory, disk and egress of running sandboxes",
	"approve":    "approve a project's .isolagent.toml (and its flavor) by content hash, without a prompt; with no --hash, show it",
	"flavors":    "list the flavors, and the project's own: agent, image built or stale, model access",
	"down":       "stop a sandbox",
	"allow":      "let one running sandbox reach host (or .domain) until it stops; --save writes its allowed hosts to the project's .isolagent.toml",
	"ports":      "publish sandbox ports on the host's 127.0.0.1, or stop publishing them (--rm); with neither, list them",
	"egress-log": "follow a sandbox's egress log, or summarize it",
	"logs":       "print a sandbox's supervisor log, or its guest console log, to debug a crash",
	"build":      "build a flavor's Dockerfile into <data>/images/<flavor>.ext4, without Docker; --project: the project's own flavor",
	"shell":      "an interactive shell in a throwaway VM",
	"prune":      "remove what crashed supervisors left behind",
	"clean":      "delete a flavor's image and agent state, including the agent login; in a project with its own flavor, its image",

	"install-skills": "install bundled skills for Claude Code and other coding agents",
}

// commandGroups is how the top-level usage lists the commands.
var commandGroups = []struct {
	title string
	cmds  []string
}{
	{"Set up", []string{"init", "build", "flavors", "approve", "install-skills"}},
	{"Sandboxes", []string{"run", "up", "exec", "ps", "top", "down", "logs"}},
	{"Network", []string{"allow", "ports", "egress-log"}},
	{"Maintenance", []string{"shell", "prune", "clean"}},
}

// commandOrder is every command in commandGroups, in listing order.
var commandOrder = func() []string {
	var all []string
	for _, g := range commandGroups {
		all = append(all, g.cmds...)
	}
	return all
}()

// setUsage makes fs print its help in the form used here: the command's
// synopsis, then one line per flag, long names with two dashes.
func setUsage(fs *flag.FlagSet) {
	fs.Usage = func() {
		w := fs.Output()
		on := useColor(w)
		if s, ok := synopses[fs.Name()]; ok {
			fmt.Fprintln(w, paint(on, bold, "usage:"), s)
			if d, ok := descriptions[fs.Name()]; ok {
				fmt.Fprintf(w, "\n%s\n", d)
			}
		} else {
			fmt.Fprintln(w, "usage: isolagent", fs.Name())
		}
		printFlags(w, fs, on)
	}
}

// printFlags lists fs's flags: name, value placeholder, description, default.
func printFlags(w io.Writer, fs *flag.FlagSet, on bool) {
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
	fmt.Fprintln(w, "\n"+paint(on, bold, "flags:"))
	for _, l := range lines {
		fmt.Fprintf(w, "  %s  %s\n", paint(on, cyan, pad(l[0], width)), l[1])
	}
}

// topUsage is what isolagent prints with no command, or for help, -h, --help:
// the commands by group with a one-line description each; flags are per command.
func topUsage(w io.Writer) {
	fmt.Fprintln(w, "isolagent runs coding agents in isolated microVMs.")
	on := useColor(w)
	fmt.Fprintln(w, "\n"+paint(on, bold, "usage:"), "isolagent <command> [flags]")
	width := 0
	for _, c := range commandOrder {
		width = max(width, len(c))
	}
	for _, g := range commandGroups {
		fmt.Fprintf(w, "\n%s\n", paint(on, bold, g.title+":"))
		for _, c := range g.cmds {
			fmt.Fprintf(w, "  %s  %s\n", paint(on, cyan, pad(c, width)), descriptions[c])
		}
	}
	fmt.Fprintln(w, "\nRun 'isolagent <command> -h' for a command's usage and flags.")
	fmt.Fprintln(w, "Long flags take -- (one dash is accepted too). 'isolagent --version' prints the release.")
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
