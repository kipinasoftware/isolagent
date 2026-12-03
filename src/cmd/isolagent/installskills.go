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
)

func installSkills(args []string) int {
	flags := flag.NewFlagSet("install-skills", flag.ExitOnError)
	setUsage(flags)
	var names []string
	flags.Func("skill", "copy the named `skill` instead of the two host skills (repeatable)", func(name string) error {
		names = append(names, name)
		return nil
	})
	list := flags.Bool("list", false, "list bundled skills")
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
	if *list {
		for _, name := range available {
			fmt.Println(name)
		}
		return 0
	}
	if len(names) == 0 {
		names = []string{"isolagent-run", "isolagent-configure"}
	}
	for _, name := range names {
		if !slices.Contains(available, name) {
			log.Printf("unknown bundled skill %q; run isolagent install-skills --list", name)
			return 2
		}
	}

	root, err := os.OpenRoot(".")
	if err != nil {
		return report(0, err)
	}
	defer root.Close()
	var destinations []*os.Root
	for _, target := range []string{".agents/skills", ".claude/skills"} {
		if err := root.MkdirAll(target, 0o755); err != nil {
			return report(0, err)
		}
		dest, err := root.OpenRoot(target)
		if err != nil {
			return report(0, err)
		}
		defer dest.Close()
		destinations = append(destinations, dest)
	}
	for _, dest := range destinations {
		for _, name := range names {
			path := filepath.Join(dest.Name(), name)
			wrote, err := copySkill(os.DirFS(filepath.Join(source, name)), dest, name)
			if err != nil {
				return report(0, fmt.Errorf("copy %s: %w", path, err))
			}
			status := "wrote"
			if !wrote {
				status = "exists, left alone:"
			}
			fmt.Println(status, path)
		}
	}
	return 0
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
