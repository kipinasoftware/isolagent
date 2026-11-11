package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"

	"github.com/kipinasoftware/isolagent/internal/instance"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

// diag is a sandbox's supervisor log, instances/<name>/supervisor.log. Every
// isolagent process working on the instance (the supervisor, exec and joining
// runs) appends to it, so it tells what happened when a terminal can't: the
// agent's screen hides log lines, and a crash's stack trace is gone with it.
var diag = log.New(io.Discard, "", log.LstdFlags|log.Lmicroseconds|log.LUTC|log.Lmsgprefix)

// openDiag starts writing diag, everything logged, and a fatal crash's stack
// trace to dir's supervisor.log. With rotate (a new supervisor), the previous
// run's supervisor and console logs are kept as *.prev.log first.
func openDiag(dir string, rotate bool) error {
	if rotate {
		for _, n := range []string{"supervisor", "console"} {
			_ = os.Rename(filepath.Join(dir, n+".log"), filepath.Join(dir, n+".prev.log"))
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, "supervisor.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	diag.SetOutput(f)
	diag.SetPrefix(fmt.Sprintf("[%d] ", os.Getpid()))
	vm.Logf = diag.Printf
	setLogOutput(log.Writer())
	diag.Printf("%q started, build %s", os.Args, buildRev())
	return debug.SetCrashOutput(f, debug.CrashOptions{})
}

// buildRev is the git commit this binary was built from, with "+dirty" for
// uncommitted changes, so a log says which code wrote it.
func buildRev() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	rev, dirty := "unknown", ""
	for _, s := range bi.Settings {
		switch {
		case s.Key == "vcs.revision":
			rev = s.Value
		case s.Key == "vcs.modified" && s.Value == "true":
			dirty = "+dirty"
		}
	}
	return rev + dirty
}

// release is the version make stamps in with git describe: v1.3.0 at a tag,
// v1.3.0-2-g0620447-dirty after it. (The go command can't: the module is in
// src/, so it would look for src/v1.3.0 tags.) Empty for a plain go build.
var release string

// version is what --version prints: the release, else the commit.
func version() string {
	if release != "" {
		return release
	}
	return "devel (" + buildRev() + ")"
}

// tempLog is a path named name in a new private directory (0700, random
// name) in the temp dir, for a console log the VMM opens by path. A fixed
// name in a shared /tmp could be planted by another local user first.
// Remove the log with os.RemoveAll(filepath.Dir(path)).
func tempLog(name string) (string, error) {
	dir, err := os.MkdirTemp("", "isolagent-")
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// joinReport is report for a session joined through a running sandbox's
// supervisor. When the session breaks off, whether the supervisor is still
// running says which side failed.
func joinReport(dir string, code int, err error) int {
	if err != nil {
		alive := instance.Running(dir)
		diag.Printf("session broke off: %v; supervisor still running: %v", err, alive)
		if !alive {
			err = fmt.Errorf("%w: the sandbox's supervisor is gone (isolagent logs and isolagent logs --console may say why)", err)
		}
	}
	return report(code, err)
}

// setLogOutput sends log output to w, and to diag too.
func setLogOutput(w io.Writer) { log.SetOutput(io.MultiWriter(w, diagWriter{})) }

type diagWriter struct{}

func (diagWriter) Write(p []byte) (int, error) {
	diag.Print(string(p))
	return len(p), nil
}

// logs shows a sandbox's supervisor or console log, running or not:
// isolagent logs [--console] [--prev] [-f] [dir|name]
func logs(args []string) int {
	fs, env, flavorName, ok := commandEnv("logs", args)
	if !ok {
		return 1
	}
	console := fs.Bool("console", false, "the guest's serial console (kernel messages, agentd) instead of the supervisor log")
	prev := fs.Bool("prev", false, "the previous run's log, e.g. the one that crashed before a restart")
	tail := fs.Bool("f", false, "keep printing what's added, until Ctrl-C")
	_ = fs.Parse(args)
	// The egress log is in the same instance dir, and egressLogPath finds it the way the other commands do.
	egress, err := egressLogPath(fs.Args(), *flavorName, env.home, env.configDir, env.cfg)
	if err != nil {
		log.Print(err)
		return 1
	}
	name := "supervisor"
	if *console {
		name = "console"
	}
	if *prev {
		name += ".prev"
	}
	path := filepath.Join(filepath.Dir(egress), name+".log")
	f, err := os.Open(path)
	if err != nil {
		log.Printf("no log at %s (has this sandbox run since isolagent had logs?)", path)
		return 1
	}
	defer f.Close()
	if *tail {
		follow(f, os.Stdout, false, nil) // until Ctrl-C
		return 0
	}
	if _, err := io.Copy(os.Stdout, f); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}
