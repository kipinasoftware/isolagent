package image

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
)

// testRegistry starts an in-memory registry and returns its host:port.
// go-containerregistry talks plain HTTP to 127.0.0.1, so no TLS is needed.
func testRegistry(t *testing.T) string {
	t.Helper()
	s := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(s.Close)
	return strings.TrimPrefix(s.URL, "http://")
}

// entry is one file in a test layer. A name ending in / is a directory.
type entry struct {
	name, body, link string
	mode             int64
	uid, gid         int
}

// layer builds an uncompressed tar layer from entries.
func layer(t *testing.T, entries ...entry) v1.Layer {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		h := &tar.Header{Name: e.name, Mode: e.mode, Uid: e.uid, Gid: e.gid, Size: int64(len(e.body)), Typeflag: tar.TypeReg}
		switch {
		case strings.HasSuffix(e.name, "/"):
			h.Typeflag, h.Size = tar.TypeDir, 0
		case e.link != "":
			h.Typeflag, h.Linkname, h.Size = tar.TypeSymlink, e.link, 0
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(e.body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return static.NewLayer(buf.Bytes(), types.DockerLayer)
}

// testImage builds an image for arch with the given settings and layers (oldest first).
func testImage(t *testing.T, arch string, cfg v1.Config, layers ...v1.Layer) v1.Image {
	t.Helper()
	img, err := mutate.AppendLayers(empty.Image, layers...)
	if err != nil {
		t.Fatal(err)
	}
	cf, err := img.ConfigFile()
	if err != nil {
		t.Fatal(err)
	}
	cf = cf.DeepCopy()
	cf.OS, cf.Architecture, cf.Config = "linux", arch, cfg
	img, err = mutate.ConfigFile(img, cf)
	if err != nil {
		t.Fatal(err)
	}
	return img
}

// pushIndex pushes an index holding one image per platform, the way Docker
// Hub serves debian:bookworm-slim.
func pushIndex(t *testing.T, ref string, imgs map[string]v1.Image) {
	t.Helper()
	var adds []mutate.IndexAddendum
	for arch, img := range imgs {
		adds = append(adds, mutate.IndexAddendum{Add: img, Descriptor: v1.Descriptor{Platform: &v1.Platform{OS: "linux", Architecture: arch}}})
	}
	idx := mutate.AppendManifests(empty.Index, adds...)
	r, err := name.ParseReference(ref)
	if err != nil {
		t.Fatal(err)
	}
	if err := remote.WriteIndex(r, idx); err != nil {
		t.Fatal(err)
	}
}

func pull(t *testing.T, ref string) (*Base, []byte) {
	t.Helper()
	b, rc, err := Pull(context.Background(), ref)
	if err != nil {
		t.Fatal(err)
	}
	defer rc.Close()
	data, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	return b, data
}

// setPlatform pins the pull platform, so the tests don't depend on the OS they run on.
func setPlatform(t *testing.T, arch string) {
	t.Helper()
	old := platform
	platform = v1.Platform{OS: "linux", Architecture: arch}
	t.Cleanup(func() { platform = old })
}

func TestGuestPlatform(t *testing.T) {
	tests := []struct {
		goos         string
		appleSilicon bool
		arch         string
	}{
		{"darwin", true, "arm64"},  // Apple Silicon, also when isolagent runs under Rosetta
		{"darwin", false, "amd64"}, // Intel Mac
		{"linux", false, "amd64"},
		{"linux", true, "amd64"}, // never arm64 on Linux: its backend is x86_64 only
	}
	for _, tt := range tests {
		t.Run(fmt.Sprintf("%s/appleSilicon=%v", tt.goos, tt.appleSilicon), func(t *testing.T) {
			got := guestPlatform(tt.goos, tt.appleSilicon)
			if got.OS != "linux" || got.Architecture != tt.arch {
				t.Errorf("guestPlatform(%q, %v) = %s, want linux/%s", tt.goos, tt.appleSilicon, got, tt.arch)
			}
		})
	}
}

func TestPullPicksArm64(t *testing.T) {
	setPlatform(t, "arm64")
	host := testRegistry(t)
	arm := testImage(t, "arm64", v1.Config{
		Env:        []string{"PATH=/usr/local/bin:/usr/bin:/bin", "WHICH=arm64"},
		User:       "nobody",
		WorkingDir: "/srv",
		Entrypoint: []string{"/entry"},
		Cmd:        []string{"bash"},
	}, layer(t, entry{name: "arch", body: "arm64"}))
	amd := testImage(t, "amd64", v1.Config{Env: []string{"WHICH=amd64"}}, layer(t, entry{name: "arch", body: "amd64"}))
	pushIndex(t, host+"/debian:slim", map[string]v1.Image{"amd64": amd, "arm64": arm})

	b, _ := pull(t, host+"/debian:slim")

	want, _ := arm.Digest()
	if b.Digest != want.String() {
		t.Errorf("digest %s, want the arm64 image's %s", b.Digest, want)
	}
	if !slices.Equal(b.Env, []string{"PATH=/usr/local/bin:/usr/bin:/bin", "WHICH=arm64"}) {
		t.Errorf("env = %q", b.Env)
	}
	if b.User != "nobody" || b.WorkingDir != "/srv" || !slices.Equal(b.Entrypoint, []string{"/entry"}) || !slices.Equal(b.Cmd, []string{"bash"}) {
		t.Errorf("settings = %+v", b)
	}
}

func TestPullRejects(t *testing.T) {
	setPlatform(t, "arm64")
	host := testRegistry(t)

	amdOnly := testImage(t, "amd64", v1.Config{}, layer(t, entry{name: "f"}))
	pushIndex(t, host+"/no-arm:1", map[string]v1.Image{"amd64": amdOnly})

	// A tag pointing straight at a single amd64 image, with no index around it.
	single := testImage(t, "amd64", v1.Config{}, layer(t, entry{name: "f"}))
	r, _ := name.ParseReference(host + "/single:1")
	if err := remote.Write(r, single); err != nil {
		t.Fatal(err)
	}

	tests := []struct{ name, ref, want string }{
		{"index without arm64", host + "/no-arm:1", "no child with platform"},
		{"single amd64 image", host + "/single:1", "image is linux/amd64, need linux/arm64"},
		{"unknown repository", host + "/nothing:1", "pull"},
		{"bad reference", "Not A Valid Ref", "could not parse reference"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, rc, err := Pull(context.Background(), tt.ref)
			if rc != nil {
				rc.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("got error %v, want one containing %q", err, tt.want)
			}
		})
	}
}

// readTar indexes a tar stream by entry name, failing on duplicates.
func readTar(t *testing.T, data []byte) (map[string]*tar.Header, map[string]string) {
	t.Helper()
	headers, bodies := map[string]*tar.Header{}, map[string]string{}
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return headers, bodies
		}
		if err != nil {
			t.Fatal(err)
		}
		if _, dup := headers[h.Name]; dup {
			t.Errorf("%s appears twice in the merged tar", h.Name)
		}
		body, _ := io.ReadAll(tr)
		headers[h.Name], bodies[h.Name] = h, string(body)
	}
}

func TestPullMergesLayers(t *testing.T) {
	setPlatform(t, "arm64")
	host := testRegistry(t)
	oldest := layer(t,
		entry{name: "etc/", mode: 0o755},
		entry{name: "etc/conf", body: "v1"},
		entry{name: "etc/gone", body: "deleted later"},
		entry{name: "opt/", mode: 0o755},
		entry{name: "opt/old", body: "hidden by an opaque dir later"},
		entry{name: "home/u/", mode: 0o750, uid: 1000, gid: 1000},
		entry{name: "home/u/.zshrc", body: "rc", mode: 0o600, uid: 1000, gid: 1000},
		entry{name: "bin/sh", link: "busybox"},
		entry{name: "usr/bin/escape", link: "../../../etc/passwd"}, // leaves the image
		entry{name: "abs", link: "/etc/conf"},
	)
	newest := layer(t,
		entry{name: "etc/conf", body: "v2"},
		entry{name: "etc/.wh.gone"},
		entry{name: "opt/.wh..wh..opq"},
		entry{name: "opt/new", body: "n"},
	)
	img := testImage(t, "arm64", v1.Config{}, oldest, newest)
	pushIndex(t, host+"/layers:1", map[string]v1.Image{"arm64": img})

	_, data := pull(t, host+"/layers:1")
	headers, bodies := readTar(t, data)

	for name := range headers {
		if strings.Contains(name, ".wh.") {
			t.Errorf("whiteout marker %s leaked into the merged tar", name)
		}
	}
	checks := []struct {
		name    string
		present bool
		body    string
	}{
		{"etc/conf", true, "v2"}, // newer layer wins
		{"etc/gone", false, ""},  // deleted by a whiteout
		{"opt/old", false, ""},   // hidden by the opaque dir
		{"opt/new", true, "n"},   // added in the opaque dir's own layer
		{"usr/bin/escape", false, ""},
	}
	for _, c := range checks {
		_, ok := headers[c.name]
		if ok != c.present || bodies[c.name] != c.body {
			t.Errorf("%s: present %v body %q, want present %v body %q", c.name, ok, bodies[c.name], c.present, c.body)
		}
	}

	if h := headers["home/u/.zshrc"]; h == nil || h.Mode != 0o600 || h.Uid != 1000 || h.Gid != 1000 {
		t.Errorf("home/u/.zshrc lost its owner or mode: %+v", h)
	}
	if h := headers["home/u"]; h == nil || h.Typeflag != tar.TypeDir || h.Mode != 0o750 || h.Uid != 1000 {
		t.Errorf("home/u lost its owner or mode: %+v", h)
	}
	if h := headers["bin/sh"]; h == nil || h.Typeflag != tar.TypeSymlink || h.Linkname != "busybox" {
		t.Errorf("bin/sh symlink = %+v", h)
	}
	if h := headers["abs"]; h == nil || h.Linkname != "/etc/conf" {
		t.Errorf("absolute symlink abs = %+v, want it kept", h)
	}
}

// TestPullLive pulls the real base image from Docker Hub. It needs the
// network, so it only runs when asked: ISOLAGENT_LIVE=1 go test -run Live ./internal/image/
func TestPullLive(t *testing.T) {
	if os.Getenv("ISOLAGENT_LIVE") == "" {
		t.Skip("set ISOLAGENT_LIVE=1 to pull debian:bookworm-slim from Docker Hub")
	}
	start := time.Now()
	b, data := pull(t, "debian:bookworm-slim")
	headers, bodies := readTar(t, data)
	t.Logf("pulled %s in %v: %d entries, %d MiB uncompressed", b.Digest, time.Since(start).Round(time.Millisecond), len(headers), len(data)>>20)
	t.Logf("env %q, cmd %q", b.Env, b.Cmd)

	if !slices.ContainsFunc(b.Env, func(e string) bool { return strings.HasPrefix(e, "PATH=") }) {
		t.Errorf("no PATH in env %q", b.Env)
	}
	if !strings.HasPrefix(bodies["etc/debian_version"], "12.") {
		t.Errorf("etc/debian_version = %q, want bookworm (12.x)", bodies["etc/debian_version"])
	}
	// The dynamic loader's name tells the architecture apart.
	if _, ok := headers["usr/lib/ld-linux-aarch64.so.1"]; !ok {
		t.Error("no usr/lib/ld-linux-aarch64.so.1: not an arm64 filesystem")
	}
}
