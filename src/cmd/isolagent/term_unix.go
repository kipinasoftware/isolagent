//go:build unix

package main

import (
	"io"
	"os"
	"os/signal"
	"syscall"

	"golang.org/x/term"
)

// enableVT: a Unix terminal interprets escape sequences already.
func enableVT() {}

// openTerminal puts the terminal on in into raw mode for an interactive
// session, and returns what to read the user's input from and how to put
// the terminal back.
func openTerminal(in, _ *os.File) (input io.Reader, restore func(), err error) {
	fd := int(in.Fd())
	old, err := term.MakeRaw(fd)
	if err != nil {
		return nil, nil, err
	}
	return in, func() { _ = term.Restore(fd, old) }, nil
}

// watchResize tells, on changed, that the terminal's window was resized
// (SIGWINCH), until stop. A resize while one is still unread is dropped:
// the reader takes the size then.
func watchResize(*os.File) (changed <-chan struct{}, stop func()) {
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGWINCH)
	c := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-sigs:
				select {
				case c <- struct{}{}:
				default:
				}
			case <-done:
				return
			}
		}
	}()
	return c, func() { signal.Stop(sigs); close(done) }
}
