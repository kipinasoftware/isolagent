package image

import (
	"context"
	"fmt"
	"io"

	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

// Base is what a build inherits from its FROM image.
type Base struct {
	Digest     string   // the image actually pulled (sha256:...), recorded with the build
	Env        []string // "KEY=value", e.g. PATH, which ENV lines may build on
	User       string
	WorkingDir string
	Entrypoint []string
	Cmd        []string
}

// Pull downloads ref (e.g. "debian:bookworm-slim") for the guest platform (see platform.go) and
// returns its settings and its filesystem: all layers merged into one tar
// stream, newest layer first, with deleted files already removed. The caller
// closes the stream.
//
// Pulls are anonymous on purpose: no host registry credentials are read.
func Pull(ctx context.Context, ref string) (*Base, io.ReadCloser, error) {
	r, err := name.ParseReference(ref)
	if err != nil {
		return nil, nil, err
	}
	img, err := remote.Image(r, remote.WithContext(ctx), remote.WithAuth(authn.Anonymous), remote.WithPlatform(platform))
	if err != nil {
		return nil, nil, fmt.Errorf("pull %s: %w", ref, err)
	}
	cfg, err := img.ConfigFile()
	if err != nil {
		return nil, nil, fmt.Errorf("pull %s: config: %w", ref, err)
	}
	// WithPlatform only filters an index; a tag pointing at a single image skips it.
	if cfg.OS != platform.OS || cfg.Architecture != platform.Architecture {
		return nil, nil, fmt.Errorf("pull %s: image is %s/%s, need %s", ref, cfg.OS, cfg.Architecture, platform)
	}
	digest, err := img.Digest()
	if err != nil {
		return nil, nil, err
	}
	b := &Base{
		Digest:     digest.String(),
		Env:        cfg.Config.Env,
		User:       cfg.Config.User,
		WorkingDir: cfg.Config.WorkingDir,
		Entrypoint: cfg.Config.Entrypoint,
		Cmd:        cfg.Config.Cmd,
	}
	return b, mutate.Extract(img), nil
}
