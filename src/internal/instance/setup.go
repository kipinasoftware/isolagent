package instance

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/kipinasoftware/isolagent/internal/proto"
	"github.com/kipinasoftware/isolagent/internal/vm"
)

// Guest runs one non-interactive session in the sandbox VM. *vm.Machine satisfies it.
type Guest interface {
	Run(h proto.SessionHeader, stdin io.Reader, out io.Writer) (int, error)
}

// plan9Shares says how shares are mounted: virtio-fs with mountScript (macOS,
// Linux) or Plan 9 with agentd's mount9p op (Windows). A var for the tests.
var plan9Shares = vm.Plan9Shares

// controller is a Guest whose agentd also takes control requests, as
// *vm.Machine does: Plan 9 shares need one, since mount(8) can't mount them.
type controller interface {
	Hello() proto.Hello
	Call(op string, argv ...string) (proto.Response, error)
}

// mount mounts the share tag at guest, mode rw or ro, as root.
func mount(g Guest, log io.Writer, tag, guest, mode string) error {
	if !plan9Shares {
		return asRoot(g, log, mountScript, nil, tag, guest, mode)
	}
	c, ok := g.(controller)
	if !ok {
		return fmt.Errorf("this guest can't mount Plan 9 shares")
	}
	if !slices.Contains(c.Hello().Features, proto.FeaturePlan9) {
		return fmt.Errorf("the image's agentd can't mount Plan 9 shares: rebuild it with this isolagent")
	}
	_, err := c.Call("mount9p", tag, guest, mode)
	return err
}

const (
	helperPath = "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	// Apple's virtio-fs shows every shared file as root's, but any guest user
	// can write: the Mac side does every write as the Mac user. $3 is rw or
	// ro; a read-only share is refused on the host too.
	mountScript = `mkdir -p "$2" && mount -t virtiofs -o "$3" "$1" "$2"`
	// Images from Docker have no /etc/hosts (Docker adds one at runtime), so
	// one is written with localhost and the guest's hostname. "proxy" is the
	// guest's name for the host side (proxy:5432 for a tunnel): agentd's
	// listeners on loopback.
	hostsScript = `[ -f /etc/hosts ] || printf '127.0.0.1 localhost sandbox\n::1 localhost ip6-localhost ip6-loopback\n' > /etc/hosts
grep -qw proxy /etc/hosts || echo '127.0.0.1 proxy' >> /etc/hosts`
	// An overlay's content (stdin) goes in a root-owned, read-only file of its
	// own ( numbers them), bind-mounted over the share's file 	// A git setting for every user of the guest, if it has git.
	gitConfigScript = `command -v git >/dev/null || exit 0; git config --system "$1" "$2"`
	// Pushed files are root's.
	overlayScript = `mkdir -p /run/isolagent && f=/run/isolagent/overlay$2 && cat > "$f" && chmod 444 "$f" && mount -o bind "$f" "$1"`
	// Pushed files are root's, so the agent can't change them. Mode 0644,
	// not 0444: the entrypoint copies them into the state dir, and copies of
	// a 0444 file are read-only too, so it couldn't append the sandbox policy
	// to CLAUDE.md.
	pushScript = `mkdir -p "$(dirname "$1")" && cat > "$1" && chown 0:0 "$1" && chmod 644 "$1"`
	// Like pushScript, for a program: root's and executable, so the agent can't change it.
	pushExecScript = `mkdir -p "$(dirname "$1")" && cat > "$1" && chown 0:0 "$1" && chmod 755 "$1"`
)

// VMShares turns the plan's shares into the VM's.
func (p *Plan) VMShares() []vm.Share {
	var out []vm.Share
	for _, sh := range p.Shares {
		out = append(out, vm.Share{Tag: sh.Tag, Path: sh.Host, ReadOnly: sh.ReadOnly})
	}
	return out
}

// Setup mounts the plan's shares and overlays, sets its git config and pushes its files into the running guest,
// as root, before the agent starts.
func Setup(g Guest, p *Plan, log io.Writer) error {
	if err := asRoot(g, log, hostsScript, nil); err != nil {
		return fmt.Errorf("/etc/hosts: %w", err)
	}
	for _, sh := range p.Shares {
		mode := "rw"
		if sh.ReadOnly {
			mode = "ro"
		}
		if err := mount(g, log, sh.Tag, sh.Guest, mode); err != nil {
			return fmt.Errorf("mount %s at %s: %w", sh.Tag, sh.Guest, err)
		}
	}
	for i, o := range p.Overlays {
		if err := asRoot(g, log, overlayScript, strings.NewReader(o.Content), o.Guest, strconv.Itoa(i)); err != nil {
			return fmt.Errorf("overlay %s: %w", o.Guest, err)
		}
	}
	for _, s := range p.GitConfig {
		if err := asRoot(g, log, gitConfigScript, nil, s.Key, s.Value); err != nil {
			return fmt.Errorf("git config %s: %w", s.Key, err)
		}
	}
	for _, f := range p.Files {
		if err := push(g, log, f); err != nil {
			return fmt.Errorf("push %s: %w", f.Host, err)
		}
	}
	return nil
}

func push(g Guest, log io.Writer, f File) error {
	r, err := os.Open(f.Host)
	if err != nil {
		return err
	}
	defer r.Close()
	return asRoot(g, log, pushScript, r, f.Guest)
}

// PushContent writes content to a guest file the same way host files are
// pushed: root's, mode 0644. For files isolagent generates, like ~/.aws/config.
func PushContent(g Guest, guest string, content io.Reader, log io.Writer) error {
	if err := asRoot(g, log, pushScript, content, guest); err != nil {
		return fmt.Errorf("push %s: %w", guest, err)
	}
	return nil
}

// PushExecutable writes content to a guest path as a root-owned program, mode
// 0755. For helpers isolagent generates, like the AWS credential_process.
func PushExecutable(g Guest, guest string, content io.Reader, log io.Writer) error {
	if err := asRoot(g, log, pushExecScript, content, guest); err != nil {
		return fmt.Errorf("push %s: %w", guest, err)
	}
	return nil
}

// asRoot runs a helper script as root, with args as $1, $2, ... The user is
// explicit: a built image's default user is its own (claude), not root.
func asRoot(g Guest, log io.Writer, script string, stdin io.Reader, args ...string) error {
	argv := append([]string{"/bin/sh", "-c", script, "isolagent"}, args...)
	code, err := g.Run(proto.SessionHeader{Argv: argv, User: "root", Cwd: "/", Env: []string{helperPath}}, stdin, log)
	if err != nil {
		return err
	}
	if code != 0 {
		return fmt.Errorf("exited with %d", code)
	}
	return nil
}

// CAPath is where TrustCA puts isolagent's CA in the guest.
const CAPath = "/usr/local/share/ca-certificates/isolagent.crt"

// trustScript adds the CA from stdin to Debian's system trust store, which
// git, curl, gh and Python's ssl use.
// Its output is dropped: Debian prints a harmless rehash warning every time;
// a real failure still shows in its exit status.
const trustScript = `mkdir -p "$(dirname "$1")" && cat > "$1" && chmod 644 "$1" && update-ca-certificates >/dev/null 2>&1`

// TrustCA makes the guest trust isolagent's CA (see egress.CA).
func TrustCA(g Guest, pemData []byte, log io.Writer) error {
	if err := asRoot(g, log, trustScript, bytes.NewReader(append(pemData, '\n')), CAPath); err != nil {
		return fmt.Errorf("trust the isolagent CA: %w", err)
	}
	return nil
}
