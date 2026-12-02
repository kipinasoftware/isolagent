//go:build !windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/kipinasoftware/isolagent/internal/proto"
)

// withImageConfig points agentd at an image.json holding body, for one test.
// An empty body means no image.json at all.
func withImageConfig(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "image.json")
	if body != "" {
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := imageConfigPath
	imageConfigPath = path
	t.Cleanup(func() { imageConfigPath = old })
}

const claudeImage = `{"env":["PATH=/home/claude/.local/bin:/usr/bin:/bin","LANG=C.UTF-8"],"user":"claude","workdir":"/work",
"entrypoint":["/usr/local/bin/entrypoint.sh"],"cmd":["zsh"]}`

func TestImageDefaults(t *testing.T) {
	withImageConfig(t, claudeImage)
	tests := []struct {
		name string
		in   proto.SessionHeader
		want proto.SessionHeader
	}{
		{"everything from the image, like docker run", proto.SessionHeader{},
			proto.SessionHeader{User: "claude", Cwd: "/work", Env: []string{"PATH=/home/claude/.local/bin:/usr/bin:/bin", "LANG=C.UTF-8"},
				Argv: []string{"/usr/local/bin/entrypoint.sh", "zsh"}}},
		{"a tty session also gets TERM", proto.SessionHeader{TTY: true},
			proto.SessionHeader{TTY: true, User: "claude", Cwd: "/work", Env: []string{"PATH=/home/claude/.local/bin:/usr/bin:/bin", "LANG=C.UTF-8", "TERM=xterm-256color"},
				Argv: []string{"/usr/local/bin/entrypoint.sh", "zsh"}}},
		{"the host's choices win", proto.SessionHeader{User: "root", Cwd: "/tmp", Env: []string{"A=1"}, Argv: []string{"id"}},
			proto.SessionHeader{User: "root", Cwd: "/tmp", Env: []string{"A=1"}, Argv: []string{"id"}}},
		{"Cmd replaces CMD and keeps ENTRYPOINT, like docker run image cmd", proto.SessionHeader{Cmd: []string{"claude", "--continue"}},
			proto.SessionHeader{User: "claude", Cwd: "/work", Env: []string{"PATH=/home/claude/.local/bin:/usr/bin:/bin", "LANG=C.UTF-8"},
				Cmd: []string{"claude", "--continue"}, Argv: []string{"/usr/local/bin/entrypoint.sh", "claude", "--continue"}}},
		{"chroot sessions are left alone", proto.SessionHeader{Root: "/target", Argv: []string{"true"}},
			proto.SessionHeader{Root: "/target", Argv: []string{"true"}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := imageDefaults(tt.in)
			if err != nil {
				t.Fatal(err)
			}
			g, _ := json.Marshal(got)
			w, _ := json.Marshal(tt.want)
			if string(g) != string(w) {
				t.Errorf("\n got  %s\n want %s", g, w)
			}
		})
	}
}

func TestImageDefaultsWithoutImage(t *testing.T) {
	withImageConfig(t, "") // the builder's initramfs: no image.json
	in := proto.SessionHeader{Argv: []string{"tar", "-x"}}
	if got, err := imageDefaults(in); err != nil || got.User != "" || !slices.Equal(got.Argv, in.Argv) || got.Env != nil {
		t.Errorf("got %+v, %v; want the header unchanged", got, err)
	}
}

// A session with no argv and no user runs the image's ENTRYPOINT + CMD with
// its env and working dir. (User stays empty here: switching users needs root.)
func TestSessionRunsImageDefaults(t *testing.T) {
	dir := t.TempDir()
	withImageConfig(t, `{"env":["PATH=/usr/bin:/bin","GREETING=from-image"],"workdir":"`+dir+`",
"entrypoint":["/bin/sh","-c"],"cmd":["echo $GREETING in $(pwd)"]}`)
	h, _ := json.Marshal(proto.SessionHeader{})
	s := startRaw(t, proto.FrameOpen, h)
	code, msg := s.waitExit()
	real, _ := filepath.EvalSymlinks(dir) // macOS temp dirs live behind a symlink
	if code != 0 || !strings.Contains(s.out.String(), "from-image in "+real) {
		t.Errorf("exit (%d, %q) output %q", code, msg, s.out.String())
	}
}

func TestSessionBrokenImageConfig(t *testing.T) {
	withImageConfig(t, "{not json")
	h, _ := json.Marshal(proto.SessionHeader{Argv: []string{"true"}})
	s := startRaw(t, proto.FrameOpen, h)
	if code, msg := s.waitExit(); code != -1 || !strings.Contains(msg, "image.json") {
		t.Errorf("exit (%d, %q), want -1 naming image.json", code, msg)
	}
}

func TestSessionExtraEnv(t *testing.T) {
	withImageConfig(t, `{"env":["PATH=/usr/bin:/bin","FOO=from-image"],"entrypoint":["/bin/sh","-c"],"cmd":["echo $HTTP_PROXY $FOO $PATH"]}`)
	tests := []struct {
		name string
		h    proto.SessionHeader
		want string
	}{
		{"added to the image's env", proto.SessionHeader{Cwd: "/", ExtraEnv: []string{"HTTP_PROXY=http://127.0.0.1:3128"}},
			"http://127.0.0.1:3128 from-image /usr/bin:/bin"},
		{"replaces a key the image has", proto.SessionHeader{Cwd: "/", ExtraEnv: []string{"FOO=extra"}},
			"extra /usr/bin:/bin"},
		{"also on top of an explicit env", proto.SessionHeader{Cwd: "/", Env: []string{"PATH=/bin", "FOO=a"}, ExtraEnv: []string{"FOO=b", "HTTP_PROXY=p"}},
			"p b /bin"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, _ := json.Marshal(tt.h)
			s := startRaw(t, proto.FrameOpen, h)
			code, msg := s.waitExit()
			if code != 0 || strings.TrimSpace(s.out.String()) != tt.want {
				t.Errorf("exit (%d, %q) output %q, want %q", code, msg, strings.TrimSpace(s.out.String()), tt.want)
			}
		})
	}
}
