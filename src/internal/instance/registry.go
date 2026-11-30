package instance

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/kipinasoftware/isolagent/internal/config"
	"github.com/kipinasoftware/isolagent/internal/vmdir"
)

// Info is instance.json: what ps shows about a running instance.
type Info struct {
	Name    string    `json:"name"`
	Flavor  string    `json:"flavor"`
	Workdir string    `json:"workdir"`
	PID     int       `json:"pid"`
	Started time.Time `json:"started"`
	// GuestWorkdir is where Workdir is mounted in the guest: /work, or the
	// same path as on the host. StateDir is the flavor's state folder on the
	// host. Empty for an instance started by an isolagent from before these.
	GuestWorkdir string      `json:"guest_workdir,omitempty"`
	StateDir     string      `json:"state_dir,omitempty"`
	Shares       []ShareInfo `json:"shares,omitempty"`
	// The VM's size. Zero for an instance started by an isolagent from before these.
	CPUs      uint   `json:"cpus,omitempty"`
	MemoryMiB uint64 `json:"memory_mib,omitempty"`
}

// ShareInfo is one shared folder as ps reports it.
type ShareInfo struct {
	Host     string `json:"host"`
	Guest    string `json:"guest"`
	ReadOnly bool   `json:"read_only"`
}

// Lock is an instance's lock, held by its supervisor for as long as it runs.
// The OS releases it when the process ends, even on kill -9, so a free lock
// always means the instance isn't running, whatever files it left behind.
type Lock struct{ f *os.File }

// TryLock takes the lock of the instance in dir. ok is false when another
// process holds it: the instance is running.
func TryLock(dir string) (l *Lock, ok bool, err error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, false, err
	}
	f, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, false, err
	}
	if err := unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, unix.EWOULDBLOCK) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return &Lock{f}, true, nil
}

// Release gives the lock up.
func (l *Lock) Release() {
	unix.Flock(int(l.f.Fd()), unix.LOCK_UN)
	l.f.Close()
}

// Running reports whether the instance in dir is running.
func Running(dir string) bool {
	l, ok, err := TryLock(dir)
	if err != nil {
		return false
	}
	if ok {
		l.Release()
		return false
	}
	return true
}

// WriteInfo writes instance.json, replacing it in one step.
func WriteInfo(dir string, i Info) error {
	b, err := json.MarshalIndent(i, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, "instance.json.tmp")
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "instance.json"))
}

// ReadInfo reads instance.json.
func ReadInfo(dir string) (Info, error) {
	var i Info
	b, err := os.ReadFile(filepath.Join(dir, "instance.json"))
	if err != nil {
		return i, err
	}
	return i, json.Unmarshal(b, &i)
}

// SocketPath is where an instance's supervisor listens for later commands.
// Unix socket paths are limited to 104 bytes on macOS (108 on Linux), which an instance dir under
// ~/Library/Application Support can exceed, so sockets live in a short
// private dir, named by a hash of the instance name.
func SocketPath(name string) (string, error) {
	return socketPathIn(fmt.Sprintf("/tmp/isolagent-%d", os.Getuid()), name)
}

func socketPathIn(dir, name string) (string, error) {
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	// /tmp is shared: the dir must really be ours and closed to others, not a planted symlink.
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t) // os.FileInfo carries the standard library's type, not x/sys's
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() || fi.Mode().Perm() != 0o700 {
		return "", fmt.Errorf("%s isn't a private directory of yours (want mode 0700, owned by you, not a symlink)", dir)
	}
	// A config of its own ($ISOLAGENT_CONFIG) has its own sockets: two configs
	// can each run a sandbox of the same name. Your own config's are as before.
	if ns := config.Namespace(); ns != "" {
		name = ns + "/" + name
	}
	sum := sha256.Sum256([]byte(name))
	return filepath.Join(dir, hex.EncodeToString(sum[:8])+".sock"), nil
}

// Entry is one instance known to the registry.
type Entry struct {
	Name    string
	Dir     string
	Running bool
	Info    Info // read only for running instances
}

// List returns every instance that has a dir, running or not, by name.
func List(configDir string) ([]Entry, error) {
	root := filepath.Join(configDir, "isolagent", "instances")
	des, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Entry
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		e := Entry{Name: de.Name(), Dir: filepath.Join(root, de.Name())}
		if e.Running = Running(e.Dir); e.Running {
			e.Info, _ = ReadInfo(e.Dir) // a supervisor that just started may not have written it yet
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// PruneStale removes what stopped instances left behind (their info file
// and socket) and returns their names. Egress logs stay.
func PruneStale(configDir string) ([]string, error) {
	entries, err := List(configDir)
	if err != nil {
		return nil, err
	}
	var pruned []string
	for _, e := range entries {
		if e.Running {
			continue
		}
		removed := false
		if err := os.Remove(filepath.Join(e.Dir, "instance.json")); err == nil {
			removed = true
		}
		if sock, err := SocketPath(e.Name); err == nil && os.Remove(sock) == nil {
			removed = true
		}
		if removed {
			pruned = append(pruned, e.Name)
		}
	}
	return pruned, nil
}

var cloneName = regexp.MustCompile(`^\..+\.ext4\.run-(\d+)$`)

// OrphanClones lists the per-run image clones in imagesDir whose isolagent
// process is gone, e.g. after kill -9.
func OrphanClones(imagesDir string) ([]string, error) {
	des, err := os.ReadDir(imagesDir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, de := range des {
		m := cloneName.FindStringSubmatch(de.Name())
		if m == nil {
			continue
		}
		pid, _ := strconv.Atoi(m[1])
		if !alive(pid) {
			out = append(out, filepath.Join(imagesDir, de.Name()))
		}
	}
	return out, nil
}

// OrphanVMDirs lists the VM socket directories in tmpDir whose supervisor
// process is gone, e.g. after kill -9 (see vmdir.Prefix). Only real
// directories of the current user count: /tmp is shared, so a symlink or
// someone else's directory with a matching name is left alone.
func OrphanVMDirs(tmpDir string) ([]string, error) {
	des, err := os.ReadDir(tmpDir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, de := range des {
		pid, ok := vmdir.PID(de.Name())
		if !ok || alive(pid) {
			continue
		}
		path := filepath.Join(tmpDir, de.Name())
		fi, err := os.Lstat(path)
		if err != nil || !fi.IsDir() {
			continue
		}
		if st, ok := fi.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
			continue
		}
		out = append(out, path)
	}
	return out, nil
}

// alive reports whether a process exists (EPERM: it does, it's just not ours).
func alive(pid int) bool {
	err := unix.Kill(pid, 0)
	return err == nil || errors.Is(err, unix.EPERM)
}
