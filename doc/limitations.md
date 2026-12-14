# Limitations and known gaps

- **macOS on Apple Silicon, and Linux on x86_64**, which includes [WSL2](getting-started.md#windows-wsl2) on
  Windows 11. Intel Macs from source only (no release), checked once on an Intel MacBook
  Pro: the image build and `run` with shares and egress rules. No arm64 Linux, and no native Windows backend.
- **Checked end to end on** a Mac (Apple Silicon), Arch Linux (btrfs, KVM), Ubuntu 24.04 and
  Fedora 44 (both in a VM with nested KVM; Fedora with SELinux enforcing and nothing changed for
  it): the image build of the example flavor, `run` with the shared folders,
  the egress rules, `exec`, `ps`, `down` and `prune`, and Claude Code's login and use as an agent.
  On Fedora, published ports (`run -p`) were checked too. Ubuntu and Fedora haven't been tried on
  hardware.
- **Project flavors** ([A flavor in the project](flavors.md#a-flavor-in-the-project)): the build runs with
  `isolagent build`'s defaults: 4 CPUs, 4 GiB of memory and an 8 GiB disk.
- **Differences on Linux:**
  - Image builds reach the network only through the proxy, so only proxy-aware tools work during
    `RUN` (see [Flavors and images](flavors.md#flavors-and-images)).
  - Linear and Anthropic keys come from environment variables only.
  - Cloud Hypervisor isn't jailed beyond its own seccomp filters (see the security model).
  - `virtiofsd` needs unprivileged user namespaces. Where they're restricted (Ubuntu 24.04 and
    later) it fails to start; the error carries its message and a hint, and
    [Ubuntu and AppArmor](getting-started.md#ubuntu-and-apparmor) has the fix.
  - If `virtiofsd` dies while a sandbox runs, the share starts returning I/O errors. isolagent
    prints a line naming the share and how `virtiofsd` ended, but doesn't restart it: stop the
    sandbox and start it again.
  - `vmbench` and `make bench` are macOS only.
- Verified end to end on macOS on 2026-10-12, not yet on Linux: Claude Code and opencode on
  Vertex AI, AWS role assumption by alias and id, the Linear MCP server with the injected key (from
  opencode), and tunnels to listeners on the host's localhost (an SSM port forward is one such listener; isolagent doesn't
  see the difference).
- Bedrock, verified on macOS on 2026-10-13 and 2026-10-14: Claude Code in API-key mode (the key
  injected on the host, a placeholder in the VM, no traffic to Anthropic), and role mode with the
  `[aws]` read-only role for both agents (Claude Code on an Anthropic inference profile, opencode on
  `us.openai.gpt-6.1-sol`, since opencode's provider takes any Converse model). Note that Anthropic
  models need the account's AWS Marketplace agreement, created on first use by an identity that may
  `aws-marketplace:Subscribe`, e.g. one message in the console playground as an admin; until then the
  role's calls fail with "Model access is denied".
- Decrypted credential connections speak HTTP/1.1 only, and a token rotated during a run is picked
  up at the next start.
- No container resource limits, and pulled container images are re-pulled after each restart.
- `--same-path` is a flag only; there's no `config.toml` key for it yet.
- A project flavor's image is named after the project's path, so each worktree of a repository
  builds its own, even from the same flavor content.
- `isolagent down` returns once the supervisor has the request, not when the VM is gone. An `up`
  for the same name right after it waits for the old one to finish.
- Image assets are pinned by version but not yet by checksum.
- Editors over SSH isolate only tool execution, not the editor's model traffic: see
  [Editors over SSH](ports-and-editors.md#editors-over-ssh-cursor-vs-code-copilot).
