package main

import (
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"

	"golang.org/x/term"
)

func installSkills(args []string) int {
	flags := flag.NewFlagSet("install-skills", flag.ExitOnError)
	setUsage(flags)
	var names []string
	flags.Func("skill", "install only the named `skill` (repeatable)", func(name string) error {
		names = append(names, name)
		return nil
	})
	list := flags.Bool("list", false, "list bundled skills")
	yes := flags.Bool("yes", false, "install in both directories without prompting")
	_ = flags.Parse(args)
	if flags.NArg() != 0 {
		flags.Usage()
		return 2
	}

	source := filepath.Join(repoRoot(), "skills")
	entries, err := os.ReadDir(source)
	if err != nil {
		return report(0, fmt.Errorf("find bundled skills: %w", err))
	}
	var available []string
	for _, entry := range entries {
		if info, err := os.Stat(filepath.Join(source, entry.Name(), "SKILL.md")); err == nil && info.Mode().IsRegular() {
			available = append(available, entry.Name())
		}
	}
	if len(available) == 0 {
		return report(0, fmt.Errorf("no bundled skills found in %s", source))
	}
	if *list {
		for _, name := range available {
			fmt.Println(name)
		}
		return 0
	}
	if len(names) == 0 {
		names = available
	}
	for _, name := range names {
		if !slices.Contains(available, name) {
			log.Printf("unknown bundled skill %q; run isolagent install-skills --list", name)
			return 2
		}
	}

	targets := []skillTarget{
		{label: "Claude Code", dir: ".claude/skills", selected: true},
		{label: "Shared project skills", dir: ".agents/skills", selected: true},
	}
	if !*yes && term.IsTerminal(int(os.Stdin.Fd())) && term.IsTerminal(int(os.Stdout.Fd())) && os.Getenv("TERM") != "dumb" {
		if err := selectSkillTargets(targets); err != nil {
			return report(0, err)
		}
	}
	if !targets[0].selected && !targets[1].selected {
		fmt.Println("No skills installed.")
		return 0
	}
	root, err := os.OpenRoot(".")
	if err != nil {
		return report(0, err)
	}
	defer root.Close()
	destinations := make([]*os.Root, len(targets))
	for i, target := range targets {
		if !target.selected {
			continue
		}
		if err := root.MkdirAll(target.dir, 0o755); err != nil {
			return report(0, err)
		}
		dest, err := root.OpenRoot(target.dir)
		if err != nil {
			return report(0, err)
		}
		defer dest.Close()
		destinations[i] = dest
	}

	claude, shared := destinations[0], destinations[1]
	var sharedFromClaude string
	if claude != nil && shared != nil {
		// A relative symlink is resolved from the directory that holds it.
		claudeDir, err := filepath.EvalSymlinks(claude.Name())
		if err != nil {
			return report(0, err)
		}
		sharedFromClaude, err = filepath.Rel(claudeDir, shared.Name())
		if err != nil {
			return report(0, err)
		}
	}

	for _, dest := range []*os.Root{shared, claude} {
		if dest == nil {
			continue
		}
		for _, name := range names {
			path := filepath.Join(dest.Name(), name)
			if dest == claude && sharedFromClaude != "" {
				info, err := root.Stat(filepath.Join(shared.Name(), name, "SKILL.md"))
				if err == nil && info.Mode().IsRegular() {
					target := filepath.Join(sharedFromClaude, name)
					wrote, err := linkSkill(dest, name, target)
					if err != nil {
						return report(0, fmt.Errorf("link %s: %w", path, err))
					}
					if wrote {
						path += " -> " + target
					}
					printInstalled(wrote, "linked", path)
					continue
				}
			}
			wrote, err := copySkill(os.DirFS(filepath.Join(source, name)), dest, name)
			if err != nil {
				return report(0, fmt.Errorf("copy %s: %w", path, err))
			}
			printInstalled(wrote, "wrote", path)
		}
	}
	return 0
}

func printInstalled(wrote bool, verb, path string) {
	if !wrote {
		verb = "exists, left alone:"
	}
	fmt.Println(verb, path)
}

// linkSkill points dest/name at target with a relative symlink and keeps any existing entry.
func linkSkill(dest *os.Root, name, target string) (bool, error) {
	if err := dest.Symlink(target, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

type skillTarget struct {
	label    string
	dir      string
	selected bool
}

// selectSkillTargets displays the two project directories and updates the selection in place.
func selectSkillTargets(targets []skillTarget) error {
	in := int(os.Stdin.Fd())
	state, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	defer term.Restore(in, state)

	active := 0
	draw := func() {
		for i, target := range targets {
			cursor, mark := ' ', ' '
			if i == active {
				cursor = '>'
			}
			if target.selected {
				mark = 'x'
			}
			fmt.Printf("%c [%c] %s (%s)\r\n", cursor, mark, target.label, target.dir)
		}
	}
	fmt.Print("Install skills for\r\n↑/↓ move · Space toggle · Enter install · Esc cancel\r\n")
	draw()
	bindings := map[byte]string{' ': "toggle", '\r': "install", '\n': "install", 3: "cancel", 0x1b: "cancel"}
	var input [64]byte
	for {
		n, err := os.Stdin.Read(input[:])
		if err != nil {
			return err
		}
		for _, key := range parseTerminalKeys(string(input[:n]), bindings) {
			switch key {
			case "up":
				active = (active + len(targets) - 1) % len(targets)
			case "down":
				active = (active + 1) % len(targets)
			case "toggle":
				targets[active].selected = !targets[active].selected
			case "install":
				return nil
			case "cancel":
				for i := range targets {
					targets[i].selected = false
				}
				return nil
			}
			fmt.Printf("\x1b[%dA\x1b[J", len(targets))
			draw()
		}
	}
}

// copySkill publishes a complete skill directory at once and keeps existing copies.
func copySkill(source fs.FS, dest *os.Root, name string) (bool, error) {
	if _, err := dest.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	staging := ".isolagent-" + rand.Text()
	if err := dest.Mkdir(staging, 0o755); err != nil {
		return false, err
	}
	defer dest.RemoveAll(staging)
	if err := fs.WalkDir(source, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		out := filepath.Join(staging, path)
		if entry.IsDir() {
			return dest.MkdirAll(out, 0o755)
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		data, err := fs.ReadFile(source, path)
		if err != nil {
			return err
		}
		return dest.WriteFile(out, data, info.Mode().Perm())
	}); err != nil {
		return false, err
	}
	if err := dest.Rename(staging, name); err != nil {
		if _, existsErr := dest.Lstat(name); existsErr == nil {
			return false, nil
		}
		return false, err
	}
	return true, nil
}
