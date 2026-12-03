# Development

## Development

```
src/                       Go module root (github.com/kipinasoftware/isolagent)
  cmd/isolagent/           the CLI and the per-sandbox supervisor
  cmd/vmexec, vmbench, mkinitrd   debugging, benchmarks, the builder initrd
  guest/agentd/            the in-guest agent (PID 1), Linux only
  internal/proto/          host↔guest wire protocol (control JSON lines, session frames)
  internal/vm/             VM lifecycle: Virtualization.framework (macOS), Cloud Hypervisor + virtiofsd (Linux)
  internal/image/          Dockerfile parser, registry pulls, the builder
  internal/instance/       per-sandbox plan, shares, registry, setup
  internal/egress/         the egress gate: policy, live reload, log, CA and credential injection
  internal/creds/          credential sources, GCE metadata and AWS endpoints
  internal/config/, flavor/  config.toml, isolagent.toml / .isolagent.toml, flavor definitions
examples/claude-sandbox/   a minimal flavor to copy into your flavors_dir
Makefile                   assets, builds, tests (run go via `go -C src`)
vz.entitlements            the virtualization entitlement for codesign (macOS)
```

```sh
make vmexec       # bin/vmexec: boots a VM and runs one command as root (debugging, guest tests)
make test         # unit tests for every package, on macOS or Linux (no VM needed)
make test-guest   # agentd's Linux-only tests, inside a real VM via vmexec
make bench        # VM start / exec latency and memory (vmbench; macOS only)
```

Every package has unit tests. Code that needs a real VM or the vz entitlement is kept thin and
checked end to end instead.

## Performance

Measured with `make bench` on an Apple Silicon Mac (bare initrd, 2 vCPU / 512 MiB per VM):

| Scenario | Start → agent ready, p50 / p95 | exec round trip, p50 | Host memory per VM |
|---|---|---|---|
| 1 VM | 120 ms / 131 ms | 0.17 ms | 127 MiB |
| 10 VMs in parallel | 307 ms / 391 ms | 0.41 ms | 123 MiB |
| 20 VMs in parallel | 620 ms / 752 ms | 0.42 ms | 123 MiB |

A full `run` into a ready agent takes a few seconds more: cloning the image, mounting shares,
starting the gate and Docker, and the agent's own start.

Linux hasn't been measured yet: `vmbench` is built for macOS only.
