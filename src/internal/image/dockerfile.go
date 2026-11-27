// Package image builds the agent's disk image from a Dockerfile, without Docker.
package image

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// Instruction is one Dockerfile instruction. Words are kept raw, with quotes
// and $variables untouched: their values are only known during the build, so
// the builder expands them then (see Expand).
type Instruction struct {
	Line int    // line the instruction starts on, for error messages
	Cmd  string // upper-case name: FROM, RUN, ENV, ARG, USER, WORKDIR, COPY, ENTRYPOINT, CMD
	// Args depends on Cmd:
	//   FROM, USER, WORKDIR: one word
	//   RUN: the whole command text, for /bin/sh -c (never expanded by us; the shell does it)
	//   ENV: "KEY=value" words; ARG: one "NAME=default" or "NAME" word
	//   COPY: source and destination
	//   ENTRYPOINT, CMD: the decoded JSON list (never expanded)
	Args  []string
	Chown string // COPY --chown value, raw
	Chmod string // COPY --chmod value, raw
}

// Docker treats a backslash followed only by spaces or tabs as a line continuation.
var continuation = regexp.MustCompile(`\\[ \t]*$`)

// Parser directives (# escape=, # syntax=, # check=) change how the whole file
// is read; ignoring one would silently misparse, so they're rejected. A
// directive can only start the file: Docker stops looking after line 1, and
// we reject on line 1, so later ones are plain comments either way.
var directive = regexp.MustCompile(`(?i)^#\s*(escape|syntax|check)\s*=`)

// Parse reads a Dockerfile, accepting only the subset our flavor Dockerfiles
// use. Anything else is an error naming the line, so an unsupported feature
// can never be silently misbuilt.
func Parse(r io.Reader) ([]Instruction, error) {
	return parse(r, false)
}

// ParseFragment reads a kit's Dockerfile: the same subset without FROM,
// ENTRYPOINT and CMD, since a kit adds to a flavor's image. It may be empty.
func ParseFragment(r io.Reader) ([]Instruction, error) {
	return parse(r, true)
}

func parse(r io.Reader, fragment bool) ([]Instruction, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)

	var out []Instruction
	var text strings.Builder // the logical line being assembled
	start, n := 0, 0
	for sc.Scan() {
		n++
		line := sc.Text()
		trimmed := strings.TrimSpace(line)
		if n == 1 && directive.MatchString(trimmed) {
			return nil, fmt.Errorf("line %d: parser directives are not supported: %s", n, trimmed)
		}
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue // also inside a continuation, as Docker does
		}
		if text.Len() == 0 {
			start = n
		}
		if loc := continuation.FindStringIndex(line); loc != nil {
			text.WriteString(line[:loc[0]])
			continue
		}
		text.WriteString(line)
		in, err := parseInstruction(start, text.String())
		if err != nil {
			return nil, err
		}
		switch first := len(out) == 0; {
		case fragment && (in.Cmd == "FROM" || in.Cmd == "ENTRYPOINT" || in.Cmd == "CMD"):
			return nil, fmt.Errorf("line %d: a kit can't use %s: the flavor's Dockerfile decides it", start, in.Cmd)
		case fragment:
		case first && in.Cmd != "FROM":
			return nil, fmt.Errorf("line %d: the first instruction must be FROM", start)
		case !first && in.Cmd == "FROM":
			return nil, fmt.Errorf("line %d: only one FROM is supported (no multi-stage builds)", start)
		}
		out = append(out, in)
		text.Reset()
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if text.Len() > 0 {
		return nil, fmt.Errorf("line %d: file ends inside a line continuation", start)
	}
	if len(out) == 0 && !fragment {
		return nil, fmt.Errorf("no FROM instruction")
	}
	return out, nil
}

func parseInstruction(line int, text string) (Instruction, error) {
	errorf := func(format string, a ...any) (Instruction, error) {
		return Instruction{}, fmt.Errorf("line %d: "+format, append([]any{line}, a...)...)
	}
	name, rest := strings.TrimSpace(text), ""
	if i := strings.IndexAny(name, " \t"); i >= 0 {
		name, rest = name[:i], strings.TrimSpace(name[i+1:])
	}
	in := Instruction{Line: line, Cmd: strings.ToUpper(name)}

	switch in.Cmd {
	case "RUN":
		if strings.HasPrefix(rest, "[") || strings.HasPrefix(rest, "--") {
			return errorf("RUN supports only the plain shell form, without flags")
		}
		if rest == "" {
			return errorf("RUN needs a command")
		}
		in.Args = []string{rest}
		return in, nil
	case "ENTRYPOINT", "CMD":
		if err := json.Unmarshal([]byte(rest), &in.Args); err != nil {
			return errorf("%s supports only the JSON list form, like [\"zsh\"]", in.Cmd)
		}
		return in, nil
	}

	words, err := splitWords(rest)
	if err != nil {
		return errorf("%v", err)
	}
	switch in.Cmd {
	case "FROM", "USER", "WORKDIR":
		if len(words) != 1 || strings.HasPrefix(words[0], "--") {
			return errorf("%s takes exactly one word, without flags", in.Cmd)
		}
	case "ARG":
		if len(words) != 1 || strings.HasPrefix(words[0], "=") {
			return errorf("ARG takes one NAME or NAME=default")
		}
	case "ENV":
		if len(words) == 0 {
			return errorf("ENV needs KEY=value")
		}
		for _, w := range words {
			if k, _, ok := strings.Cut(w, "="); !ok || k == "" {
				return errorf("ENV supports only the KEY=value form, got %q", w)
			}
		}
	case "COPY":
		for len(words) > 0 && strings.HasPrefix(words[0], "--") {
			flag, value, _ := strings.Cut(words[0], "=")
			switch flag {
			case "--chown":
				in.Chown = value
			case "--chmod":
				in.Chmod = value
			default:
				return errorf("COPY supports only --chown and --chmod, got %s", flag)
			}
			words = words[1:]
		}
		if len(words) != 2 || strings.HasPrefix(words[0], "[") {
			return errorf("COPY supports exactly one source and one destination")
		}
	default:
		return errorf("unsupported instruction %s", in.Cmd)
	}
	in.Args = words
	return in, nil
}

// splitWords splits s on whitespace outside quotes. Quotes and backslashes
// stay in the words; Expand removes them later.
func splitWords(s string) ([]string, error) {
	var words []string
	var cur strings.Builder
	var quote rune // 0, '"' or '\''
	escaped, inWord := false, false
	for _, c := range s {
		switch {
		case escaped:
			escaped = false
		case c == '\\' && quote != '\'':
			escaped = true
		case quote != 0:
			if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == ' ' || c == '\t':
			if inWord {
				words = append(words, cur.String())
				cur.Reset()
				inWord = false
			}
			continue
		}
		cur.WriteRune(c)
		inWord = true
	}
	if quote != 0 {
		return nil, fmt.Errorf("unterminated %c quote", quote)
	}
	if inWord {
		words = append(words, cur.String())
	}
	return words, nil
}

// Expand resolves a raw word the way Docker does for ENV, ARG, USER, WORKDIR,
// COPY and FROM: $NAME and ${NAME} take their value from vars (unset means
// empty), "..." removes the quotes and still expands, '...' is taken
// literally, and a backslash escapes the next character. Modifiers like
// ${NAME:-default} are rejected, since our Dockerfiles don't use them.
func Expand(word string, vars map[string]string) (string, error) {
	var out strings.Builder
	var quote byte // 0, '"' or '\''
	for i := 0; i < len(word); i++ {
		c := word[i]
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			} else {
				out.WriteByte(c)
			}
		case c == '\\':
			if i+1 == len(word) {
				out.WriteByte(c)
				break
			}
			next := word[i+1]
			// Inside "...", a backslash only escapes $, " and \, as in sh.
			if quote == '"' && next != '$' && next != '"' && next != '\\' {
				out.WriteByte(c)
				break
			}
			out.WriteByte(next)
			i++
		case c == '"':
			if quote == 0 {
				quote = '"'
			} else {
				quote = 0
			}
		case c == '\'' && quote == 0:
			quote = '\''
		case c == '$':
			name, n, err := varName(word[i+1:])
			if err != nil {
				return "", err
			}
			if n == 0 {
				out.WriteByte(c) // a lone $ is literal
				break
			}
			out.WriteString(vars[name])
			i += n
		default:
			out.WriteByte(c)
		}
	}
	if quote != 0 {
		return "", fmt.Errorf("unterminated %c quote in %s", quote, word)
	}
	return out.String(), nil
}

// varName reads the variable name after a $: NAME or {NAME}. n is how many
// bytes of s it used; 0 means s doesn't start a variable.
func varName(s string) (name string, n int, err error) {
	if strings.HasPrefix(s, "{") {
		end := strings.IndexByte(s, '}')
		if end < 0 {
			return "", 0, fmt.Errorf("unterminated ${ in $%s", s)
		}
		name = s[1:end]
		if !validName(name) {
			return "", 0, fmt.Errorf("unsupported variable ${%s}: only plain ${NAME} is supported", name)
		}
		return name, end + 1, nil
	}
	for n < len(s) && (s[n] == '_' || isLetter(s[n]) || (n > 0 && isDigit(s[n]))) {
		n++
	}
	return s[:n], n, nil
}

func validName(s string) bool {
	for i := range len(s) {
		if !(s[i] == '_' || isLetter(s[i]) || (i > 0 && isDigit(s[i]))) {
			return false
		}
	}
	return s != ""
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }
