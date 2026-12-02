package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/flavor"
	"github.com/kipinasoftware/isolagent/internal/image"
	"github.com/kipinasoftware/isolagent/internal/instance"
)

// imageBuild builds a flavor directory's Dockerfile into an ext4 image:
// isolagent build [flags] <flavor>   (a name in flavors_dir, or a directory)
func imageBuild(args []string) int {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	setUsage(fs)
	root := repoRoot()
	out := fs.String("o", "", "output image (default <data>/images/<flavor>"+diskExt+")")
	kernel := fs.String("kernel", filepath.Join(root, kernelAsset), "uncompressed kernel image (arm64 on macOS, x86_64 on Linux and Windows)")
	initrd := fs.String("initrd", filepath.Join(root, ".out/initrd.cpio"), "builder initramfs (needs e2fsprogs and GNU tar)")
	agentd := fs.String("agentd", filepath.Join(root, "bin/agentd"), "Linux agentd binary to install in the image")
	cpus := fs.Uint("cpus", 4, "builder vCPUs")
	memMiB := fs.Uint64("mem", 4096, "builder memory in MiB")
	diskGiB := fs.Int64("disk", 8, "image disk size in GiB (sparse)")
	project := fs.Bool("project", false, "build the own flavor of the project in the directory (default: here), from its approved content, into the image its sandbox boots")
	name := fs.String("name", "", "with --project: the sandbox's `name`, as given to --name, whose approval counts")
	_ = fs.Parse(args)
	vmCfg := image.VMConfig{CPUs: *cpus, MemoryMiB: *memMiB, DiskGiB: *diskGiB}
	if *project {
		if fs.NArg() > 1 || *out != "" {
			fmt.Fprintln(os.Stderr, "usage: isolagent build --project [--name n] [flags] [dir]")
			return 2
		}
		if *name != "" {
			if err := instance.CheckName(*name); err != nil {
				log.Print(err)
				return 2
			}
		}
		env, err := readHostEnv()
		if err == nil {
			err = buildProject(fs.Args(), *name, env, *kernel, *initrd, *agentd, vmCfg)
		}
		if err != nil {
			return reportNeeded(err, false)
		}
		return 0
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: isolagent build [flags] <flavor>   (a flavor name in flavors_dir, or its directory)")
		return 2
	}
	dir, err := flavorDir(fs.Arg(0), func() (*config.Config, error) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		return loadConfig(home)
	})
	if err != nil {
		log.Print(err)
		return 2
	}

	if err := buildFlavor(root, dir, *out, *kernel, *initrd, *agentd, vmCfg); err != nil {
		log.Print(err)
		return 1
	}
	return 0
}

// flavorDir is build's argument as a flavor directory: a directory that
// exists, as before, else a flavor name, found in flavors_dir like --flavor
// elsewhere. The config is read only for a name, so building from a
// directory needs none.
func flavorDir(arg string, cfg func() (*config.Config, error)) (string, error) {
	if fi, err := os.Stat(arg); err == nil && fi.IsDir() {
		return arg, nil
	}
	if flavor.CheckName(arg) != nil {
		return "", fmt.Errorf("%s: no such directory, and not a flavor name", arg)
	}
	c, err := cfg()
	if err != nil {
		return "", fmt.Errorf("%s isn't a directory here, so it's looked up as a flavor in flavors_dir: %w", arg, err)
	}
	f, err := flavor.Get(arg, c)
	if err != nil {
		return "", err
	}
	if _, err := os.Stat(f.Dir); err != nil {
		return "", fmt.Errorf("no flavor %s: %s doesn't exist", arg, f.Dir)
	}
	return f.Dir, nil
}

// buildFlavor builds the flavor in dir into out (default: <data>/images/<dir name> plus diskExt)
// with vm's CPUs, memory and disk size, printing the build's steps.
func buildFlavor(root, dir, out, kernel, initrd, agentd string, vm image.VMConfig) error {
	dockerfile, output, err := buildPaths(root, dir, out, kernel, initrd, agentd)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(output), 0o755); err != nil {
		return err
	}

	// shortcut: Ctrl-C leaves <output>.building behind (sparse); the next build overwrites it.
	vm.Kernel, vm.Initrd = kernel, initrd
	if vm.ConsoleLog, err = tempLog("build-console.log"); err != nil {
		return err
	}
	// The flavor's kits: kits/<name>/ next to the flavor, built from copies.
	settingsFile := filepath.Join(filepath.Dir(dockerfile), config.FlavorFile)
	settings, err := config.LoadSettings(settingsFile)
	if err != nil {
		return err
	}
	if err := checkKitKeys(settingsFile, settings, true); err != nil {
		return err
	}
	var kits []image.Kit
	var man []kitManifest
	if settings != nil && len(settings.Kits) > 0 {
		tmp, err := os.MkdirTemp("", "isolagent-kits-")
		if err != nil {
			return err
		}
		defer os.RemoveAll(tmp)
		if kits, man, err = snapshotKits(config.KitsDir(filepath.Dir(dockerfile)), settings.Kits, tmp); err != nil {
			return err
		}
	}
	uid, gid := hostIDs()
	start := time.Now()
	err = image.BuildImage(context.Background(), output, vm,
		image.Options{Dockerfile: dockerfile, Agentd: agentd, HostUID: uid, HostGID: gid, Log: os.Stdout, Kits: kits})
	if err == nil {
		err = writeKits(output, man) // only after a build that worked: a failed one keeps the old image and its record
	}
	if err != nil {
		if _, statErr := os.Stat(vm.ConsoleLog); statErr == nil {
			return fmt.Errorf("build failed: %w (builder console log: %s)", err, vm.ConsoleLog)
		}
		return fmt.Errorf("build failed: %w", err) // failed before a VM started
	}
	_ = os.RemoveAll(filepath.Dir(vm.ConsoleLog))
	fmt.Printf("==> Built %s in %v\n", output, time.Since(start).Round(time.Second))
	return nil
}

// buildPaths finds the Dockerfile in dir and decides the output image path,
// and checks the build's inputs exist, and the flavor name is valid, before
// a VM is started for it.
func buildPaths(root, dir, out string, inputs ...string) (dockerfile, output string, err error) {
	dir, err = filepath.Abs(dir)
	if err != nil {
		return "", "", err
	}
	dockerfile = filepath.Join(dir, "Dockerfile")
	if _, err := os.Stat(dockerfile); err != nil {
		return "", "", fmt.Errorf("no Dockerfile in %s", dir)
	}
	var missing []error
	for _, p := range inputs {
		if _, err := os.Stat(p); err != nil {
			missing = append(missing, fmt.Errorf("missing %s", p))
		}
	}
	if len(missing) > 0 {
		return "", "", fmt.Errorf("%w\nrun make all in %s first", errors.Join(missing...), root)
	}
	output = out
	if output == "" {
		// run finds the flavor by the image's name: check it now, not after
		// a build that couldn't be used.
		name := filepath.Base(dir)
		if err := flavor.CheckName(name); err != nil {
			return "", "", err
		}
		output = filepath.Join(imagesDir(), name+diskExt)
	}
	return dockerfile, output, nil
}

// diskExt is a built image's file name extension: .ext4, or .vhdx on
// Windows (see image.DiskExt).
const diskExt = image.DiskExt
