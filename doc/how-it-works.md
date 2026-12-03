# How it works and the security model

## How it works

```
 Host (isolagent supervisor, one per sandbox)                microVM (Linux, no NIC)
 ───────────────────────────────────────────                 ──────────────────────────────────────
 terminal  ◀── sessions (vsock 1026, framed pty) ──────────▶ agentd (PID 1) ─▶ the agent / zsh as the image user
 egress gate ◀─ "proxy" (vsock 1027) ◀──────────────────────  127.0.0.1:3128  ◀─ HTTP(S)_PROXY
 credential endpoint ◀─ "creds" (vsock 1027) ◀──────────────  127.0.0.1:8181  ◀─ GCE metadata / AWS creds
 Host localhost:<port> ◀─ "tunnel <port>" (vsock 1027) ◀────  127.0.0.1:<port> (configured ports only)
 127.0.0.1:<host> ── "<guest port>" (vsock 1028) ──────────▶ 127.0.0.1:<guest>  (published ports)
 control (vsock 1025, JSON lines): exec, tunnels, clock, docker
 virtio-fs: project → /work, agent state, a worktree's main .git
```

- **Boot.** Each start makes an instant copy-on-write clone (APFS on macOS; a reflink, or else a sparse copy, on Linux) of the flavor's ext4 image and boots it with
  the Kata Containers kernel and `init=/sbin/agentd`. The clone is deleted on exit, so the system is
  fresh every time; only `/work` and the agent state persist.
- **agentd** is a small Go program that runs as PID 1. It mounts the basics and brings up loopback.
  It runs sessions with a pty as the image's user (never root by accident), reaps orphans, opens
  the forwarders above, keeps the clock in step with the host (the VM pauses while the host sleeps),
  and starts rootless Docker.
- **The supervisor** is the first `isolagent run` for a project. It owns the VM, the egress gate
  and a control socket; later `run`/`exec`/`down`/`allow`/`ports` for the same project talk to it.
- **Image builds** boot a builder VM (Alpine initrd, with network only at build time: through NAT
  on macOS, through a proxy over vsock on Linux). It pulls the base image with go-containerregistry,
  merges the layers on the host, and runs each Dockerfile step in a chroot. The result is an ext4 disk with the image's `USER`, `ENV`,
  `WORKDIR`, `ENTRYPOINT` and `CMD` saved in `/etc/isolagent/image.json`.

## Security model

| Boundary | How |
|---|---|
| Agent ↔ host | A separate kernel in a hardware-virtualized VM. The host shares only the project folder, the flavor's agent state folder, (for git worktrees) the main repository's `.git`, and the folders you list in `read_only`, which the agent can't write. A few host files are copied in, owned by root and read-only for the agent (`CLAUDE.md`, settings, `.p10k.zsh`). |
| Network | No network card at runtime. Programs reach the internet only through the egress gate on the host: domain rules, HTTPS (`CONNECT`) only to port 443, plain HTTP only to port 80, no IP addresses. Every decision is logged with the rule that made it. |
| Host ports | The guest reaches only the host ports listed in `tunnel_ports`. Published ports listen on the host's `127.0.0.1` only. |
| Credentials | `GH_TOKEN`, `LINEAR_API_KEY`, `CURSOR_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, a Bedrock API key and the `[inject]` variables never enter the VM: the guest gets random placeholders per start. The gate decrypts only those credential hosts (for Bedrock, the region's two Bedrock hosts), with a per-install CA that is **name-constrained** to them, and swaps the real token in. All other HTTPS stays end to end. Cloud credentials (Vertex, AWS) are served on demand from the host, behind a required header. |
| Root | The agent runs as a non-root user with no `sudo`, so it can't change the managed policy in `/etc/claude-code` or the trust store. Sessions are accepted only from the host's vsock address, so a guest process can't open a root session. Docker inside is rootless: root in a container is not root in the VM. |
| Project files the agent can edit | `.isolagent.toml` is read once at start on the host, and used only after you approve that exact content. A flavor it names in the project is approved with it, and used from a copy on the host, so edits from inside change nothing until you approve them. A start is refused when `config.toml`, the sandbox's flavor from `flavors_dir` or its `kits/` is inside a folder the sandbox can write ([why](configuration.md#a-config-of-its-own-isolagent_config)). |

What it doesn't protect against: anything the agent may legitimately do with the project folder and
the allowed domains (it can push to allowed GitHub repos with your token, for example). Choose your
allowlist and the repository's branch protection with that in mind.

**On Linux** the same boundaries hold, with different parts under them:

- The VM runs on KVM under Cloud Hypervisor, as your user, with no network card (not even for
  image builds, which use a proxy instead; see [Flavors and images](flavors.md#flavors-and-images)).
  Cloud Hypervisor puts its own seccomp filters on its worker threads. It isn't otherwise jailed:
  no chroot or jailer, so a bug in it would run with your user's rights.
- The shared folders are served by `virtiofsd`, the host process that handles the guest's file
  requests. Each share has its own `virtiofsd`, run unprivileged with `--sandbox=namespace`: its
  own user, mount, pid and network namespaces with the shared folder as its root, under a seccomp
  filter, with a single uid mapped. A bug in it reaches the shared folder and nothing else of
  yours, and files the guest creates belong to your user. (On the Mac the equivalent file server
  is part of Apple's sandboxed VM process.)
