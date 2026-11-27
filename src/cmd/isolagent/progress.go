package main

import (
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

// progress tells the user what a start is doing while they wait: one line
// on stderr with a spinner, the current step and the seconds so far, redrawn
// in place. Anything else written to stderr meanwhile (log lines, a setup
// command's output) goes through Write, which clears the line first and
// redraws it after, so messages stay readable. Off when stderr isn't a
// terminal: then Write passes through and nothing else is printed.
type progress struct {
	out   io.Writer
	tty   bool
	lines bool   // without a tty: print each step as a line of its own (isolagent up)
	what  string // what's starting, e.g. the instance name
	start time.Time

	mu    sync.Mutex
	step  string
	shown bool // the spinner line is on screen
	stop  chan struct{}
	done  sync.WaitGroup
}

var spinnerFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

const clearLine = "\r\033[2K"

// startProgress begins the spinner for what on out; tty says whether out is
// a terminal. Finish must be called before the terminal is used otherwise.
func startProgress(out io.Writer, tty bool, what string) *progress {
	p := &progress{out: out, tty: tty, what: what, start: time.Now(), stop: make(chan struct{})}
	if !tty {
		return p
	}
	p.done.Add(1)
	go func() {
		defer p.done.Done()
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for i := 0; ; i++ {
			select {
			case <-p.stop:
				return
			case <-t.C:
				p.mu.Lock()
				p.draw(spinnerFrames[i%len(spinnerFrames)])
				p.mu.Unlock()
			}
		}
	}()
	return p
}

// Step names what's happening now.
func (p *progress) Step(msg string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.step = msg
	if p.tty {
		p.draw(spinnerFrames[0])
	} else if p.lines {
		fmt.Fprintf(p.out, "%s: %s\n", p.what, msg)
	}
}

// draw puts the spinner line on screen. The caller holds mu.
func (p *progress) draw(frame string) {
	if p.step == "" {
		return
	}
	fmt.Fprintf(p.out, "%s%s %s: %s (%ds)", clearLine, frame, p.what, p.step, int(time.Since(p.start).Seconds()))
	p.shown = true
}

// clear takes the spinner line off screen. The caller holds mu.
func (p *progress) clear() {
	if p.shown {
		io.WriteString(p.out, clearLine)
		p.shown = false
	}
}

// Write writes b to stderr around the spinner line, which it clears first and
// redraws after. Partial lines (no trailing newline) are completed, so the
// redraw doesn't land on them.
func (p *progress) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.tty {
		return p.out.Write(b)
	}
	p.clear()
	n, err := p.out.Write(b)
	if n > 0 && b[n-1] != '\n' {
		io.WriteString(p.out, "\n")
	}
	p.draw(spinnerFrames[0])
	return n, err
}

// Finish stops the spinner and leaves a one-line summary, e.g. "ready in 23s",
// or nothing when msg is empty.
func (p *progress) Finish(msg string) {
	if p.tty {
		close(p.stop)
		p.done.Wait()
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.step = ""
	if !p.tty {
		return
	}
	p.clear()
	if msg != "" {
		fmt.Fprintf(p.out, "%s: %s in %s\n", p.what, msg, time.Since(p.start).Round(time.Second))
	}
}

// stepf is Step with formatting.
func (p *progress) stepf(format string, a ...any) { p.Step(fmt.Sprintf(format, a...)) }

// shortCmd is a setup command cut to fit the spinner line.
func shortCmd(c string) string {
	c = strings.Join(strings.Fields(c), " ")
	if len(c) > 40 {
		return c[:37] + "..."
	}
	return c
}
