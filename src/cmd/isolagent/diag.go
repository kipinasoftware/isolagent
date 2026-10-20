package main

import (
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"runtime/debug"
)

// diag is a sandbox's supervisor log, instances/<name>/supervisor.log. Every
// isolagent process working on the instance (the supervisor, exec and joining
// runs) appends to it, so it tells what happened when a terminal can't: the
// agent's screen hides log lines, and a crash's stack trace is gone with it.
var diag = log.New(io.Discard, "", log.LstdFlags|log.Lmicroseconds)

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
	setLogOutput(log.Writer())
	return debug.SetCrashOutput(f, debug.CrashOptions{})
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
