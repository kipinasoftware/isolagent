# isolagent FAQ

Answers to the questions that came up while taking isolagent into use. The [README](README.md) is
the reference; this is the "why does it do that" companion. Dates mark what was verified end to end.

## Basics

**What is isolagent, in one sentence?**
It runs a coding agent (Claude Code, opencode or the Cursor CLI) in its own Linux microVM on your Mac or Linux
machine, with no network card, so the only way out is an egress gate on the host that allows listed
domains and logs everything, while your credentials stay on the host.

**How is it different from the docker-agent-sandbox it replaces?**
Same design, stronger boundary and fewer moving parts: a separate kernel instead of a container,
no Docker Desktop, no squid sidecar, no Makefile per flavor. Everything the Makefiles did (Vertex
env, AWS role credentials, GitHub and Linear tokens, host file mirroring, tunnel ports) is built in,
and tokens that can be injected never enter the VM any more.

**How is it different from Docker Sandboxes (sbx)?**
Both are microVMs with a host proxy and credential injection. isolagent keeps the agent a
non-root user with rootless Docker on a disk that is fresh every start, builds images without any
Docker toolchain, has native Vertex and AWS role support, and needs no account. sbx gives the
agent sudo and a rootful Docker Engine in a VM that persists, needs a Docker sign-in, and documents
neither Vertex nor AWS credentials for the agent. Details in `docs/sbx-comparison.md` (local notes).

**Which agents are supported?**
Claude Code, opencode and the Cursor CLI (`cursor-agent`), chosen by the flavor name's prefix
(`claude-…`, `opencode-…`, `cursor-…`). Each flavor is your own Dockerfile. The Cursor IDE and VS Code work over Remote-SSH into the
`cursor-sandbox` example, but only their tool execution is sandboxed: the editor's model traffic
goes from your host straight to its vendor (see the README's "Editors over SSH").

## Setup

**What do I have to create by hand?**
Almost nothing: `isolagent init` writes `~/.config/isolagent/config.toml` with every key present
and commented out except `flavors_dir`, and copies the example flavors (Claude Code, opencode and the Cursor CLI)
into the flavors directory; `isolagent init --project` writes a commented `.isolagent.toml`. You
then uncomment what you use, extend the Dockerfiles, and keep your usual host logins (`gh auth
login`, `gcloud auth application-default login`, `aws sso login`). Everything else, assets,
binaries, images, state, logs, the CA, is created by isolagent.

**Which settings go where? I keep mixing up the files.**
Three files, three questions. `config.toml`: who am I and what is this machine (accounts, model
access, paths, VM size, host ports). The flavor's `isolagent.toml`: what does this image need
(egress rules, extra ports, setup commands). The project's `.isolagent.toml`: what does this one
repository add. The README's "Configuration: which file holds what" lists every key.

**Do I need Docker installed?**
No. Image builds run in isolagent's own builder VM, image pulls use a Go registry library, and
nothing else needs Docker. Docker Desktop can be uninstalled.

**When do I need to rebuild what?**
`make isolagent` after changes to the CLI or `internal/` (except `proto/`). `make all` plus
`isolagent build` after changes to `guest/agentd/` or `internal/proto/`, because agentd lives
inside every image. `isolagent build <flavor>` after any Dockerfile change. `make assets`
only when the pinned kernel or Alpine versions change. Allow-list edits need nothing: they're
live-reloaded.

**Where are the images and how big are they?**
`<data>/images/<flavor>.ext4`, 8 GB nominal, sparse (two images took 4.7 GB on disk). Each start
boots an APFS or reflink clone next to them, deleted on exit. `isolagent prune` removes clones a
crashed supervisor left behind.

**My flavors use Debian. Why does the build mention Alpine?**
The Alpine initrd is only the builder's workbench: a 13 MB root filesystem with `mkfs.ext4` and
GNU tar that formats the disk, unpacks your Debian base image and runs each `RUN` in a chroot.
Your sandboxes boot the Debian disk directly; Alpine never ends up in them.

**Does the Debian image from Docker Hub contain a kernel?**
No, container images never do. isolagent brings the Kata Containers kernel (`make assets`) and
boots your image with `init=/sbin/agentd`; Debian's systemd isn't used.

**How do I add a tool like OpenTofu to a flavor?**
A pinned `RUN` in the Dockerfile (GitHub release or apt repo) into a root-owned path, the tool's
registry hosts in the flavor's `allow`, deny rules for its dangerous subcommands in the policy
files if it can mutate anything, then `isolagent build`. The README's "Writing a flavor" has
the image contract.

## Credentials

**How do environment variables get from my Mac into the VM?**
Only a fixed list, read on the host at each start: git author, `GH_TOKEN`, `LINEAR_API_KEY`,
`CURSOR_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, the Bedrock key when configured, the `[inject]` variables from `config.toml`, and `TZ`. Secrets the gate can inject are
replaced by random placeholders before anything crosses to the VM. The list goes over vsock in the
session header and lands in the agent's process environment; nothing is written to a file in the
VM.

**Does isolagent read my keychain?**
Five named items: `linear-api-key`, `cursor-api-key`, `claude-code-oauth-token`, `anthropic-api-key`, and `bedrock-api-key` (only in Bedrock
API-key mode), plus one per `[inject]` variable, named after it in lower case with dashes. On macOS they come from the keychain via Apple's `security` tool; on Linux from the
Secret Service (GNOME Keyring, KWallet, KeePassXC) via `secret-tool lookup service <name>`. The
environment variable always wins; the store is consulted only when it's unset or blank. The names
are fixed in `internal/creds/creds.go`. The README's Credentials section has the `secret-tool store`
commands.

**Can the secrets come from 1Password, Vault or another manager instead?**
Yes: `[secrets]` in `config.toml` names the command that prints each one (`op read …`,
`vault kv get …`), or a 1Password `op://` ref. It runs on the host at every start, wins over the
env var and the keychain, and the value is injected like any other. If it fails, the sandbox starts
without that secret, with a note, and doesn't fall back to a keychain copy. The README's "Secret
managers" section has the details.

**And on a Linux machine without a keyring?**
Use the environment variables. A missing `secret-tool`, a locked keyring or a missing item is not an
error: isolagent notes where it looked and starts without that key.

**Is the Linear key masked the same way as the GitHub token?**
Yes. Both are placeholders in the VM, swapped by the gate only for their hosts, under a CA
name-constrained to those domains. Verified for Linear's MCP server on 2026-10-12.

**And the Cursor API key?**
A placeholder too, injected only on `api2.cursor.sh`, where the Cursor CLI trades it for a session
token. That session token is real and stays in the VM (and in the state folder), as it would after
`cursor-agent login`, so the key's protection ends at the exchange. The gate's rewrite was verified
on 2026-10-30 with a dummy key (the egress log shows `rule=credential:cursor`); a real key wasn't
available to test the full login. Without a key, `cursor-agent login` works and is kept per flavor.

**Can the Cursor CLI use Vertex or Bedrock?**
No. Its models always go through Cursor's backend, so `[vertex]` and `[bedrock]` don't apply, and
its prompts and file context go to Cursor.

**What about AWS?**
AWS can't be masked: SigV4 signs each request with the secret inside the client. isolagent bounds
the exposure instead: a read-only role per account, assumed on the host on demand, served as
one-hour keys through `credential_process`, never written to disk, with the host's real error
passed through when a login has expired. Verified across four accounts on 2026-10-12.

**What is `credential_process`?**
A standard AWS config option: instead of keys, a profile names a command that prints credential
JSON on demand. isolagent's command is a ten-line shell script around `curl` that asks the host
through the VM's credential endpoint. It exists as a script so the host's error reason survives.

**How does Vertex work without a credentials file?**
The guest sees a GCE metadata server at `127.0.0.1:8181` through `GCE_METADATA_HOST`. Google's
client libraries take it for the real one and fetch access tokens minted on the host with gcloud.
The refresh token never leaves the host. Tokens are renewed in the background every 30 minutes
because gcloud can take 10 seconds or more while the libraries wait 3 seconds. Verified for both
agents on 2026-10-12.

**Which model-access paths exist?**
Four, chosen in `config.toml`: Claude Code's own login (nothing configured), `[vertex]`,
`[bedrock]` in role mode (an `[aws]` account), `[bedrock]` in API-key mode (key injected by the
gate). `[vertex]` and `[bedrock]` can't be combined. opencode's model under Bedrock can differ
from Claude Code's via `models.opencode` in `[bedrock.models]`, since opencode runs any Bedrock model and Claude Code
only Claude.

**Bedrock says "Model access is denied … AWS Marketplace actions". The role has InvokeModel.**
An Anthropic model needs an account-wide Marketplace agreement, created on its first use by an
identity that may `aws-marketplace:Subscribe`. A read-only role can't do that. One message per
model in the Bedrock console playground as an admin fixes it for good. Bedrock's own availability
API doesn't report this reliably; the invoke does.

**Do containers inside the sandbox get credentials?**
No. Their traffic uses a second proxy port that the gate never decrypts, so they reach
`github.com` with end-to-end TLS but without your token, and they have no `~/.aws` or metadata
endpoint. A `docker build` can't clone a private repository.

## Egress

**Where do allowed domains live?**
In the flavor's `isolagent.toml` as `allow`, with `"host"` exact, `".domain"` with subdomains and
`"!host"` deny. Per project in `.isolagent.toml`. Per running sandbox with `isolagent allow <host>`.
There is no global list in `config.toml`.

**The agent doesn't respond. Is something blocked?**
`isolagent egress-log` shows every decision live; `--summary` groups them. A `DENY … no rule
matches <host>` names the domain to add. If nothing is denied, the agent is busy: opencode's first
snapshot of a very large `/work` has taken 80 seconds, and gcloud used to stall the first Vertex
call before background refresh existed.

**Everything is denied after I edited the flavor. Why?**
A broken TOML edit keeps the previous rules and logs the parse error as a `POLICY` line in the
egress log; a deleted file denies everything. Check `isolagent egress-log` for the reason. Running
sandboxes can be rescued without restart with `isolagent allow`.

**Why doesn't my `docker build` reach the Debian or Alpine mirrors?**
Because they aren't in the allow list. Add `deb.debian.org`, `security.debian.org`,
`dl-cdn.alpinelinux.org` or whatever the base image uses; container traffic follows the same
policy as the agent.

**Does the sandbox do DNS?**
No. Names are resolved on the host by the gate; the VM has no resolver and no route. Plain
HTTP goes only to port 80, HTTPS only to 443, and IP addresses are refused.

## Running

**Why does a start take 20 seconds?**
The spinner says which step. The common culprits: gcloud minting the first Vertex token (5 to 15
seconds on some Macs, mostly gcloud's own startup), opencode installing its plugin dependencies
from npm on every start because the disk is fresh, and p10k fetching gitstatusd. VM boot itself is
about a second.

**How do I reach a database behind an SSM tunnel?**
Run the port forward on the host as before. Ports in `tunnel_ports` (default 55432, 63799, 44443,
8080) are reachable inside as `proxy:<port>` or `localhost:<port>`. A tunnel that isn't up shows as
`ERROR TUNNEL` in the egress log. Verified with host listeners on 2026-10-12.

**How do I see a dev server running in the sandbox?**
`isolagent run -p 3000` or `isolagent ports -p 3000` later; it listens on the host's
`127.0.0.1` only.

**What is rootless Docker and why does it matter?**
The Docker daemon running as the agent user in a user namespace. Root inside a container is the
agent user outside, so a hostile container can only do what the agent could. No `--memory` or
`--cpus` limits (no systemd cgroups), and pulled images vanish at restart. Verified on 2026-10-13
with Postgres and `docker build`.

**How do I check which provider opencode is using?**
The TUI footer shows `provider/model`; `/models` lists the enabled providers; from a shell
`opencode debug config` prints the resolved configuration. From the host, `isolagent egress-log`
shows which endpoints it reaches.

**Where is the agent's login kept?**
In `~/Library/Application Support/isolagent/state/<flavor>/`, shared into every sandbox of that
flavor. `/login` once per flavor. `isolagent clean --flavor <name>` deletes it with the image.

**Why does opencode show "Unexpected server error", or why is its history per project?**
opencode keeps its sessions (and any login made with `/connect`) in one SQLite database, in
write-ahead-log mode. SQLite coordinates WAL writers through a shared memory map, which two VMs
writing the same file over two virtio-fs mounts don't have: with two opencode sandboxes open at
once the file went "malformed", and every message failed with that server error. So isolagent
gives each opencode sandbox its own database, `instances/<name>/opencode.db` in the flavor's state
folder, through `OPENCODE_DB`. A sandbox's first start copies the flavor's older `opencode.db`, if
there is one, so earlier sessions carry over; after that, history and `/connect` logins are per
project. Keys isolagent supplies from the host (Anthropic, Vertex, Bedrock) are unaffected.
If a database from before this change is already malformed, `sqlite3 opencode.db .recover`
rebuilds what it can into a new file; the log is `state/<flavor>/log/opencode.log`.

## Security

**What does the agent still get to do?**
Anything within the project folder and the allowed domains, including pushing to allowed GitHub
repositories with your token. Choose the allow list and branch protection with that in mind.
A flavor can narrow that with managed settings in its image (`/etc/claude-code/` for Claude Code,
the equivalent for opencode), for example denying git writes and dangerous Terraform subcommands.
The example flavors in `examples/` (and so `isolagent init`) ship none: that's yours to add.

**Can the agent change the policy?**
Managed settings and policy `.md` files baked into the image (if the flavor has them) and the
pushed host files are root-owned in a VM where the agent has no sudo. The project's `.isolagent.toml` is agent-writable, which is why it's
approval-gated by content hash stored outside the VM.

**Any caveat I should remember?**
With the project mounted live, the agent can edit files the host runs implicitly: git hooks under
`.git/hooks`, `Makefile`, `package.json` scripts, CI config. `git diff` doesn't show hooks. This
applies to any live-mounted sandbox, isolagent and sbx alike.

## Platforms

**Does it run on Linux? On Fedora?**
Linux x86_64 with KVM is supported through Cloud Hypervisor and `virtiofsd`, tested on Arch,
Ubuntu 24.04 and Fedora 44. On Fedora, `virtiofsd` is packaged, user namespaces are on and SELinux
(enforcing) got in the way of nothing; Cloud Hypervisor comes as a static binary from GitHub, as
on Ubuntu (see the requirements in the README). Images must be rebuilt on the Linux host, since
they're x86_64 there.

**Can it run Xcode or build iOS apps?**
No; the sandbox is Linux. Swift on Linux works for packages without Apple frameworks. Edit inside,
build on the Mac.

**Will it run inside a VM or on an Intel Mac?**
Not on Intel Macs: isolagent's macOS backend runs arm64 guests only (Virtualization.framework
itself would run on Intel). On Linux VMs, only with nested
virtualization enabled.

## Development

**How do I run the tests?**
`make test` runs every package on the host without a VM; `make test-guest` runs agentd's
Linux-only tests inside a real VM. Credential tests use fake runners and never touch a keychain.

**How did you verify things end to end?**
A pty driver that starts `isolagent run --shell`, types one command, `exec sh /work/<script>`, and
captures the output. Typing commands one by one through the sandbox's zsh breaks on URLs because
oh-my-zsh's `url-quote-magic` escapes `;` and `?`. Set `AWS_PAGER=""` in such scripts or the AWS CLI
opens a pager on the pty.
