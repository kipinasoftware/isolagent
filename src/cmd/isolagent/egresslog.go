package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/term"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/egress"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// egressLog shows a sandbox's egress log:
// isolagent egress-log [-summary] [-flavor name] [project-dir]
func egressLog(args []string) int {
	fs := flag.NewFlagSet("egress-log", flag.ExitOnError)
	setUsage(fs)
	summary := fs.Bool("summary", false, "print requests grouped by destination and verdict, then exit")
	flavorName := fs.String("flavor", "", "the sandbox's flavor (default: any)")
	_ = fs.Parse(args)
	home, err1 := os.UserHomeDir()
	configDir, err2 := dataRoot()
	if err1 != nil || err2 != nil {
		log.Print("can't find the home or config dir")
		return 1
	}
	cfg, err := config.Load(config.Path(home), home)
	if err != nil {
		log.Print(err)
		return 1
	}
	path, err := egressLogPath(fs.Args(), *flavorName, home, configDir, cfg)
	if err != nil {
		log.Print(err)
		return 1
	}
	f, err := os.Open(path)
	if err != nil {
		log.Printf("no egress log yet at %s (has this sandbox run?)", path)
		return 1
	}
	defer f.Close()
	if *summary {
		if err := summarize(f, os.Stdout); err != nil {
			log.Print(err)
			return 1
		}
		return 0
	}
	follow(f, os.Stdout, term.IsTerminal(int(os.Stdout.Fd())), nil) // until Ctrl-C
	return 0
}

// egressLogPath finds the log of the sandbox for a project dir (default: the
// current one), named the way shell names it.
func egressLogPath(args []string, flavorName, home, configDir string, cfg *config.Config) (string, error) {
	if len(args) > 1 {
		return "", fmt.Errorf("one project directory at most")
	}
	flavors, err := flavorsFor(flavorName, args, home, cfg)
	if err != nil {
		return "", err
	}
	dir := "."
	if len(args) == 1 {
		dir = args[0]
		// A plain word that isn't a directory is an instance name; names
		// never contain a path separator.
		if fi, err := os.Stat(dir); !strings.ContainsAny(dir, `/`+string(filepath.Separator)) && (err != nil || !fi.IsDir()) {
			return instance.EgressLog(configDir, dir), nil
		}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	// One candidate per flavor: the one whose log exists, the newest if both do.
	var best string
	var bestTime time.Time
	for _, f := range flavors {
		p := instance.EgressLog(configDir, instance.Name(f, instance.Workdir(dir, home)))
		if fi, err := os.Stat(p); err == nil && (best == "" || fi.ModTime().After(bestTime)) {
			best, bestTime = p, fi.ModTime()
		}
	}
	if best == "" { // none yet: name the first flavor's, for the error message
		best = instance.EgressLog(configDir, instance.Name(flavors[0], instance.Workdir(dir, home)))
	}
	return best, nil
}

const (
	red    = "\033[31m"
	green  = "\033[32m"
	yellow = "\033[33m"
	reset  = "\033[0m"
)

// colorize colors a log line by its verdict: allowed green, denied red,
// allowed-but-failed yellow.
func colorize(line string) string {
	e, err := egress.ParseEntry(line)
	if err != nil {
		return line
	}
	switch e.Verdict {
	case "ALLOW":
		return green + line + reset
	case "DENY":
		return red + line + reset
	case "ERROR":
		return yellow + line + reset
	}
	return line
}

// follow prints the log, then keeps printing lines as they're added, until
// stop is closed (nil: forever).
func follow(r io.Reader, w io.Writer, color bool, stop <-chan struct{}) {
	br := bufio.NewReader(r)
	var partial string
	for {
		line, err := br.ReadString('\n')
		partial += line
		if err == nil {
			// visible: a log from before field escaping may hold guest control bytes.
			out := visible(strings.TrimSuffix(partial, "\n"))
			if color {
				out = colorize(out)
			}
			fmt.Fprintln(w, out)
			partial = ""
			continue
		}
		// At the end for now: wait for the sandbox to write more.
		select {
		case <-stop:
			return
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// summarize groups requests by destination, verdict and rule or reason, most
// frequent first, like sbx's policy log.
func summarize(r io.Reader, w io.Writer) error {
	type key struct{ verdict, dest, why string }
	type row struct {
		key
		count int
		last  time.Time
	}
	rows := map[key]*row{}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		e, err := egress.ParseEntry(sc.Text())
		if err != nil {
			continue // a line being written right now, or not ours
		}
		why := e.Rule
		if e.Verdict != "ALLOW" {
			why = e.Reason
		}
		k := key{e.Verdict, e.Dest, why}
		if rows[k] == nil {
			rows[k] = &row{key: k}
		}
		rows[k].count++
		if e.Time.After(rows[k].last) {
			rows[k].last = e.Time
		}
	}
	if err := sc.Err(); err != nil {
		return err
	}
	list := make([]*row, 0, len(rows))
	for _, r := range rows {
		list = append(list, r)
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count != list[j].count {
			return list[i].count > list[j].count
		}
		return list[i].dest < list[j].dest
	})
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "COUNT\tVERDICT\tDESTINATION\tRULE / REASON\tLAST")
	for _, r := range list {
		// ParseEntry unquotes the reason, which can carry the guest's host: make it visible again.
		fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\n", r.count, visible(r.verdict), visible(r.dest), visible(r.why), r.last.Local().Format("2006-01-02 15:04:05"))
	}
	return tw.Flush()
}
