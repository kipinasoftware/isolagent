package image

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// Guest runs one build step in the builder VM as a session without a
// terminal (see vm.RunSession). *vm.Machine satisfies it.
type Guest interface {
	Run(h proto.SessionHeader, stdin io.Reader, out io.Writer) (int, error)
}

// target is where the image's filesystem is mounted in the builder VM.
const target = "/target"

// helperPath is the PATH for the builder's own helper commands run inside the
// image (mkdir, chown, ...), which don't use the image's ENV.
const helperPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"

// Options configure a build.
type Options struct {
	Dockerfile string    // its directory is the build directory COPY reads from
	Agentd     string    // the Linux agentd binary, installed as /sbin/agentd
	HostUID    int       // the image's final USER is renumbered to these, so files
	HostGID    int       // shared from the Mac are writable inside (uid alignment)
	Log        io.Writer // build output
	// ProxyEnv is set when the builder VM has no network card: RUN steps get
	// these variables (unless the Dockerfile sets them), and reach the network
	// only through the proxy. They are not saved in the image.
	ProxyEnv []string

	// Kits run after the Dockerfile, in order, each as root with COPY reading
	// its own folder; the Dockerfile's user, workdir and ARGs come back after
	// each, its ENV stays.
	Kits []Kit

	pull func(ctx context.Context, ref string) (*Base, io.ReadCloser, error) // tests replace Pull
}

// Kit is a kit to build in: Dir holds its Dockerfile fragment (optional),
// the files its COPY reads, and an optional start.sh; SHA256 is recorded in
// image.json. State is its state folder in the user's home, created as the
// user so the folder it's mounted on at start belongs to them.
type Kit struct {
	Name, Dir, SHA256, State string
}

// KitsStartDir holds the kits' start.sh scripts in the image, one folder per
// kit, and KitsStart runs them in the kits' order before the image's
// entrypoint.
const (
	KitsStartDir = "/etc/isolagent/kits"
	KitsStart    = "/usr/local/lib/isolagent/kits-start"
)

// The builder VM's own steps, before and after the Dockerfile. The network
// card starts down, and busybox's DHCP client loops forever on a down card,
// hence the link-up and the timeout.
const (
	setupScript = `mkfs.ext4 -q -F /dev/vda && mkdir -p /target && mount /dev/vda /target &&
ip link set eth0 up && timeout 30 udhcpc -i eth0 -n -q`
	// The same without the network card, for a builder that reaches the network
	// through the proxy. DHCP is what makes /etc/resolv.conf, which mountScript
	// bind-mounts, so here it's an empty file: programs get names resolved by
	// the proxy, not by DNS.
	setupScriptNoNIC = `mkfs.ext4 -q -F /dev/vda && mkdir -p /target && mount /dev/vda /target && touch /etc/resolv.conf`
	// resolv.conf is bind-mounted, as Docker does, so the builder's DNS server isn't left in the image.
	mountScript = `for d in proc sys dev etc; do mkdir -p /target/$d; done &&
mount -t proc proc /target/proc && mount -t sysfs sys /target/sys &&
mount -t devtmpfs dev /target/dev && mkdir -p /target/dev/pts && mount -t devpts devpts /target/dev/pts &&
touch /target/etc/resolv.conf && mount --bind /etc/resolv.conf /target/etc/resolv.conf`
	// A RUN may leave background processes behind; they would keep the disk busy.
	cleanupScript = `for p in /proc/[0-9]*; do [ "$(readlink $p/root)" = /target ] && kill -9 "${p#/proc/}"; done
sleep 0.2
umount /target/etc/resolv.conf /target/dev/pts /target/dev /target/sys /target/proc && umount /target`
	// Renumber the user and their group, then fix files still owned by the old
	// ids. find's -user and -group, not -uid and -gid: BusyBox's find (Alpine)
	// has only those, and both finds take a number there.
	alignScript = `user=$1 uid=$2 gid=$3
command -v usermod >/dev/null && command -v groupmod >/dev/null ||
  { echo "the image needs usermod and groupmod to give $user the host's uid: install them (shadow on Alpine)" >&2; exit 1; }
old_uid=$(id -u "$user") && old_gid=$(id -g "$user") && group=$(id -gn "$user") &&
usermod -o -u "$uid" "$user" && groupmod -o -g "$gid" "$group" &&
find / -xdev -user "$old_uid" -exec chown -h "$uid" {} + &&
find / -xdev -group "$old_gid" -exec chgrp -h "$gid" {} +`
	agentdScript = `cat > /sbin/agentd && chmod 755 /sbin/agentd`
	configScript = `mkdir -p "$(dirname "$1")" && cat > "$1" && chmod 644 "$1"`
	execScript   = `mkdir -p "$(dirname "$1")" && cat > "$1" && chmod 755 "$1"`
)

// Build runs a Dockerfile in the builder VM behind guest, which has an empty
// disk as /dev/vda and a network (a NAT card, or the proxy of opts.ProxyEnv). The finished filesystem is left on
// that disk; the caller shuts the VM down.
func Build(ctx context.Context, guest Guest, opts Options) error {
	data, ins, err := readDockerfile(opts.Dockerfile)
	if err != nil {
		return err
	}
	buildDir, err := os.OpenRoot(filepath.Dir(opts.Dockerfile))
	if err != nil {
		return err
	}
	defer buildDir.Close()
	pull := opts.pull
	if pull == nil {
		pull = Pull
	}
	// Kits are parsed before the VM does anything, so a bad one fails fast.
	kitIns := make([][]Instruction, len(opts.Kits))
	total := len(ins)
	for i, k := range opts.Kits {
		if kitIns[i], err = readFragment(filepath.Join(k.Dir, "Dockerfile")); err != nil {
			return fmt.Errorf("kit %s: %w", k.Name, err)
		}
		total += len(kitIns[i])
	}
	b := &builder{guest: guest, log: opts.Log, context: buildDir, proxyEnv: opts.ProxyEnv}
	step := func(n int, what string) { fmt.Fprintf(b.log, "==> Step %d/%d: %s\n", n, total, what) }

	fmt.Fprintln(b.log, "==> Preparing the disk and network")
	setup := setupScript
	if len(opts.ProxyEnv) > 0 {
		setup = setupScriptNoNIC
	}
	if err := b.inVM(setup, nil); err != nil {
		return fmt.Errorf("prepare: %w", err)
	}

	ref, err := Expand(ins[0].Args[0], nil)
	if err != nil {
		return fmt.Errorf("line %d: FROM: %w", ins[0].Line, err)
	}
	step(1, "FROM "+ref)
	base, rootfs, err := pull(ctx, ref)
	if err != nil {
		return fmt.Errorf("line %d: FROM: %w", ins[0].Line, err)
	}
	// --numeric-owner: owner names in the archive must not be mapped through the builder VM's own /etc/passwd.
	tar := proto.SessionHeader{Argv: []string{"tar", "-x", "--numeric-owner", "-p", "--xattrs", "--xattrs-include=*", "-f", "-", "-C", target}}
	code, err := guest.Run(tar, rootfs, b.log)
	rootfs.Close()
	if err == nil && code != 0 {
		err = fmt.Errorf("tar exited with %d", code)
	}
	if err != nil {
		return fmt.Errorf("line %d: FROM: extract: %w", ins[0].Line, err)
	}
	if err := b.inVM(mountScript, nil); err != nil {
		return fmt.Errorf("prepare the image for RUN: %w", err)
	}
	b.fromBase(base)

	for i, in := range ins[1:] {
		step(i+2, summary(in))
		if err := b.apply(in); err != nil {
			return err
		}
	}
	n := len(ins)
	var kits []proto.KitRef
	var started []string // kits with a start.sh
	for i, k := range opts.Kits {
		err := b.applyKit(k.Dir, kitIns[i], func(in Instruction) { n++; step(n, "["+k.Name+"] "+summary(in)) })
		if err == nil && k.State != "" {
			err = b.run(Instruction{Cmd: "RUN", Args: []string{"mkdir -p " + shellQuote(path.Join(homeOf(b.user), k.State))}})
		}
		if err == nil {
			started, err = b.installStart(k, started)
		}
		if err != nil {
			return fmt.Errorf("kit %s: %w", k.Name, err)
		}
		kits = append(kits, proto.KitRef{Name: k.Name, SHA256: k.SHA256})
	}
	if len(started) > 0 {
		if err := b.inImage(execScript, strings.NewReader(kitsStartScript(started)), KitsStart); err != nil {
			return fmt.Errorf("install the kits' start runner: %w", err)
		}
		// The runner goes in front, so the flavor's own entrypoint is unchanged.
		b.entrypoint = append([]string{KitsStart}, b.entrypoint...)
	}
	if len(b.entrypoint) == 0 && len(b.cmd) == 0 {
		b.cmd = []string{"zsh"} // what run --shell starts; an agent-neutral base may set neither
	}

	fmt.Fprintln(b.log, "==> Finishing the image")
	if u, _, _ := strings.Cut(b.user, ":"); u != "" && u != "root" && u != "0" && opts.HostUID != 0 {
		if err := b.inImage(alignScript, nil, u, fmt.Sprint(opts.HostUID), fmt.Sprint(opts.HostGID)); err != nil {
			return fmt.Errorf("align %s to uid %d: %w", u, opts.HostUID, err)
		}
	}
	cfg, err := json.MarshalIndent(proto.ImageConfig{
		Env: b.env, User: b.user, WorkingDir: b.workdir, Entrypoint: b.entrypoint, Cmd: b.cmd,
		Base:             ref + "@" + base.Digest,
		DockerfileSHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		Built:            time.Now().UTC().Format(time.RFC3339),
		Kits:             kits,
	}, "", "  ")
	if err != nil {
		return err
	}
	if err := b.inImage(configScript, bytes.NewReader(append(cfg, '\n')), proto.ImageConfigPath); err != nil {
		return fmt.Errorf("write image.json: %w", err)
	}
	agentd, err := os.Open(opts.Agentd)
	if err != nil {
		return err
	}
	defer agentd.Close()
	if err := b.inImage(agentdScript, agentd); err != nil {
		return fmt.Errorf("install agentd: %w", err)
	}
	if err := b.inVM(cleanupScript, nil); err != nil {
		return fmt.Errorf("unmount: %w", err)
	}
	return nil
}

// readDockerfile reads and parses a Dockerfile, returning its bytes too (for
// the hash in image.json).
func readDockerfile(path string) ([]byte, []Instruction, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, err
	}
	ins, err := Parse(bytes.NewReader(data))
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	return data, ins, nil
}

// readFragment parses a kit's Dockerfile; a kit without one has no steps.
func readFragment(path string) ([]Instruction, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	ins, err := ParseFragment(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return ins, nil
}

// applyKit runs a kit's instructions as root, with COPY reading dir. The
// user, workdir, build directory and ARGs are put back afterwards, so the
// next kit and the finished image see the Dockerfile's; ENV is kept.
// KIT_USER and KIT_HOME are the Dockerfile's user and their home, for a kit
// that installs as them (USER ${KIT_USER}).
func (b *builder) applyKit(dir string, ins []Instruction, step func(Instruction)) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	user, workdir, buildDir, args := b.user, b.workdir, b.context, b.args
	defer func() { b.user, b.workdir, b.context, b.args = user, workdir, buildDir, args }()
	kitUser, _, _ := strings.Cut(user, ":")
	b.user, b.context = "root", root
	b.args = map[string]string{"KIT_USER": cmp.Or(kitUser, "root"), "KIT_HOME": homeOf(user)}
	for _, in := range ins {
		step(in)
		if err := b.apply(in); err != nil {
			return err
		}
	}
	return nil
}

// homeOf is user's home: /home/<user>, as in every flavor, or /root.
func homeOf(user string) string {
	u, _, _ := strings.Cut(user, ":")
	if u == "" || u == "root" || u == "0" {
		return "/root"
	}
	return "/home/" + u
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// installStart copies k's start.sh, if it has one, into the image and adds
// k to started.
func (b *builder) installStart(k Kit, started []string) ([]string, error) {
	f, err := os.Open(filepath.Join(k.Dir, "start.sh"))
	if errors.Is(err, fs.ErrNotExist) {
		return started, nil
	}
	if err != nil {
		return started, err
	}
	defer f.Close()
	if err := b.inImage(execScript, f, path.Join(KitsStartDir, k.Name, "start.sh")); err != nil {
		return started, fmt.Errorf("install start.sh: %w", err)
	}
	return append(started, k.Name), nil
}

// kitsStartScript runs the named kits' start.sh in order, then the image's
// entrypoint (its arguments). A failing start.sh is reported, not fatal: the
// agent should still start.
func kitsStartScript(kits []string) string {
	return `#!/bin/sh
# isolagent: the kits' start.sh, in the order the flavor lists them, then the image's entrypoint.
for k in ` + strings.Join(kits, " ") + `; do
    sh "` + KitsStartDir + `/$k/start.sh" || echo "isolagent: kit $k: start.sh exited with $?" >&2
done
exec "$@"
`
}

// summary is one line describing an instruction for the build log.
func summary(in Instruction) string {
	s := in.Cmd + " " + strings.Join(in.Args, " ")
	if in.Cmd == "COPY" && (in.Chown != "" || in.Chmod != "") {
		s = fmt.Sprintf("COPY [chown %q chmod %q] %s", in.Chown, in.Chmod, strings.Join(in.Args, " "))
	}
	if len(s) > 100 {
		s = s[:97] + "..."
	}
	return s
}

// builder holds what an image accumulates while its Dockerfile runs.
type builder struct {
	guest   Guest
	log     io.Writer
	context *os.Root // the build directory; COPY sources can't escape it

	env         []string          // "KEY=value" in order; saved in the image
	args        map[string]string // ARG values: visible to RUN, not saved
	user        string
	workdir     string
	entrypoint  []string
	cmd         []string
	cmdFromBase bool     // a CMD inherited from the base image is cleared by ENTRYPOINT
	proxyEnv    []string // added to RUN's env, not saved (Options.ProxyEnv)
}

// fromBase starts the image's state from the FROM image's settings.
func (b *builder) fromBase(base *Base) {
	b.env = append([]string(nil), base.Env...)
	b.args = map[string]string{}
	b.user = base.User
	b.workdir = base.WorkingDir
	if b.workdir == "" {
		b.workdir = "/"
	}
	b.entrypoint, b.cmd = base.Entrypoint, base.Cmd
	b.cmdFromBase = len(base.Cmd) > 0
}

// apply runs one instruction after FROM.
func (b *builder) apply(in Instruction) error {
	var err error
	switch in.Cmd {
	case "ARG":
		err = b.arg(in)
	case "ENV":
		err = b.setEnv(in)
	case "USER":
		b.user, err = Expand(in.Args[0], b.vars())
	case "WORKDIR":
		err = b.setWorkdir(in)
	case "RUN":
		err = b.run(in)
	case "COPY":
		err = b.copy(in)
	case "ENTRYPOINT":
		b.entrypoint = in.Args
		if b.cmdFromBase {
			b.cmd = nil
		}
	case "CMD":
		b.cmd, b.cmdFromBase = in.Args, false
	default:
		err = fmt.Errorf("unexpected %s", in.Cmd) // Parse only lets FROM through, and Build handles it
	}
	if err != nil {
		return fmt.Errorf("line %d: %s: %w", in.Line, in.Cmd, err)
	}
	return nil
}

// vars is what $NAME refers to while expanding: ARG values, with ENV winning.
func (b *builder) vars() map[string]string {
	v := make(map[string]string, len(b.args)+len(b.env))
	for k, val := range b.args {
		v[k] = val
	}
	for _, e := range b.env {
		k, val, _ := strings.Cut(e, "=")
		v[k] = val
	}
	return v
}

func (b *builder) arg(in Instruction) error {
	name, def, hasDefault := strings.Cut(in.Args[0], "=")
	if !hasDefault {
		return nil // declared without a value; --build-arg isn't supported, so it stays unset
	}
	val, err := Expand(def, b.vars())
	if err != nil {
		return err
	}
	b.args[name] = val
	return nil
}

// setEnv expands every word with the values from before this line, then
// applies them: in ENV A=1 B=$A, B gets the old A, as in Docker.
func (b *builder) setEnv(in Instruction) error {
	vars := b.vars()
	var pairs [][2]string
	for _, w := range in.Args {
		k, raw, _ := strings.Cut(w, "=")
		val, err := Expand(raw, vars)
		if err != nil {
			return err
		}
		pairs = append(pairs, [2]string{k, val})
	}
	for _, p := range pairs {
		b.env = setKey(b.env, p[0], p[1])
	}
	return nil
}

// setKey sets KEY=value in env, replacing an existing entry in place.
func setKey(env []string, key, value string) []string {
	for i, e := range env {
		if strings.HasPrefix(e, key+"=") {
			env[i] = key + "=" + value
			return env
		}
	}
	return append(env, key+"="+value)
}

// setWorkdir changes the working directory, creating it if needed. Like
// BuildKit, a new directory belongs to the current USER.
func (b *builder) setWorkdir(in Instruction) error {
	dir, err := Expand(in.Args[0], b.vars())
	if err != nil {
		return err
	}
	if !path.IsAbs(dir) {
		dir = path.Join(b.workdir, dir)
	}
	b.workdir = path.Clean(dir)
	owner := ""
	if b.user != "" && b.user != "root" && b.user != "0" {
		owner = b.user
		if !strings.Contains(owner, ":") {
			owner += ":" // chown user: also sets the user's login group
		}
	}
	return b.inImage(`[ -d "$1" ] || { mkdir -p "$1" && { [ -z "$2" ] || chown "$2" "$1"; }; }`, nil, b.workdir, owner)
}

// run runs a RUN line with /bin/sh -c, as the current user, in the current
// working directory, with ENV plus the ARG values ENV doesn't override.
func (b *builder) run(in Instruction) error {
	env := append([]string(nil), b.env...)
	for k, v := range b.args {
		if !hasKey(env, k) {
			env = append(env, k+"="+v)
		}
	}
	for _, e := range b.proxyEnv {
		if k, _, _ := strings.Cut(e, "="); !hasKey(env, k) {
			env = append(env, e)
		}
	}
	h := proto.SessionHeader{Argv: []string{"/bin/sh", "-c", in.Args[0]}, Env: env, Root: target, User: b.user, Cwd: b.workdir}
	code, err := b.guest.Run(h, nil, b.log)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("exited with %d", code)
	}
	return nil
}

func hasKey(env []string, key string) bool {
	for _, e := range env {
		if strings.HasPrefix(e, key+"=") {
			return true
		}
	}
	return false
}

// copy writes one file from the build directory into the image. The owner
// defaults to root and the mode to the source file's, as in Docker.
func (b *builder) copy(in Instruction) error {
	vars := b.vars()
	var words [4]string // src, dest, chown, chmod
	for i, raw := range []string{in.Args[0], in.Args[1], in.Chown, in.Chmod} {
		w, err := Expand(raw, vars)
		if err != nil {
			return err
		}
		words[i] = w
	}
	src, dest, owner, mode := words[0], words[1], words[2], words[3]

	// Docker reads an absolute source path relative to the build directory too,
	// and refuses one that climbs out of it. os.Root also refuses symlinks that lead out.
	rel := strings.TrimPrefix(path.Clean(src), "/")
	if rel == ".." || strings.HasPrefix(rel, "../") {
		return fmt.Errorf("%s is outside the build directory", src)
	}
	f, err := b.context.Open(rel)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("%s: only single files can be copied", src)
	}

	if strings.HasSuffix(dest, "/") {
		dest = path.Join(dest, path.Base(src))
	}
	if !path.IsAbs(dest) {
		dest = path.Join(b.workdir, dest)
	}
	if owner == "" {
		owner = "0:0"
	} else if !strings.Contains(owner, ":") {
		return fmt.Errorf("--chown=%s: give both user and group, like user:group", owner)
	}
	if mode == "" {
		mode = fmt.Sprintf("%o", fi.Mode().Perm())
	}
	// The paths go to the script as arguments, never pasted into it, so odd file names can't break it.
	return b.inImage(`mkdir -p "$(dirname "$1")" && cat > "$1" && chown "$2" "$1" && chmod "$3" "$1"`, f, path.Clean(dest), owner, mode)
}

// inImage runs one of the builder's own shell scripts inside the image as
// root, with args as $1, $2, ... and stdin as its input.
func (b *builder) inImage(script string, stdin io.Reader, args ...string) error {
	return b.script(target, script, stdin, args...)
}

// inVM runs one of the builder's own shell scripts in the builder VM itself
// (the Alpine initramfs, not the image), as root.
func (b *builder) inVM(script string, stdin io.Reader, args ...string) error {
	return b.script("", script, stdin, args...)
}

func (b *builder) script(root, script string, stdin io.Reader, args ...string) error {
	argv := append([]string{"/bin/sh", "-c", script, "isolagent"}, args...)
	code, err := b.guest.Run(proto.SessionHeader{Argv: argv, Env: []string{helperPath}, Root: root}, stdin, b.log)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("exited with %d", code)
	}
	return nil
}
