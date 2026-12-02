package main

import (
	"testing"
	"unicode/utf16"
)

// Console input comes as UTF-16; an emoji is a surrogate pair, which two
// reads can split. Ctrl-Z is passed on, unlike os.File's console reads.
func TestConsoleReaderDecode(t *testing.T) {
	u := utf16.Encode([]rune("aä😀\x1a"))
	var r consoleReader
	got := string(r.decode(u[:3])) // "a", "ä", the emoji's first half
	got += string(r.decode(u[3:]))
	if got != "aä😀\x1a" {
		t.Errorf("decoded %q", got)
	}
	if r.high != 0 {
		t.Errorf("left %x pending", r.high)
	}
}
