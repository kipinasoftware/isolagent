# isolagent FAQ

Common questions about using isolagent. The [README](README.md) and the [docs](doc/) are the reference; this is the
"why does it do that" companion.

## Basics

**What is isolagent, in one sentence?**
It runs a coding agent (Claude Code, opencode or the Cursor CLI, now Grok Build) in its own Linux microVM on your Mac or Linux
machine, with no network card, so the only way out is an egress gate on the host that allows listed
domains and logs everything, while your credentials stay on the host.

**Why a microVM and not a container?**
A container shares the host's kernel, so one kernel bug is enough to escape it, and giving the agent
Docker inside a container usually means a privileged mode or the host's Docker socket. A microVM has
its own kernel and no network card, so the agent can have rootless Docker and still reach nothing
but the egress gate.

**How is it different from Docker Sandboxes (sbx)?**
Both run the agent in a microVM with its own kernel, block network traffic that no rule allows,
log what was allowed and denied, and inject API keys from a proxy on the host so they never enter
the VM. The differences, per Docker's documentation as of November 2026:

- **Root.** sbx runs the agent as a non-root user with sudo inside the VM. In isolagent the agent
  has no sudo, so it can't change the trust store or the managed settings baked into the image.
- **Lifetime.** An sbx sandbox persists until `sbx rm`, with its installed packages and Docker
  images. An isolagent sandbox boots a fresh copy of the image every start; only the project and
  the agent state persist.
- **Images.** sbx customizes sandboxes with kits, published as container images built with
  `docker buildx`. isolagent builds a plain Dockerfile in its own builder VM, without Docker.
- **Cloud credentials.** sbx injects a Google API key for Vertex AI hosts, and supports AWS only
  as a place to read secrets from on the host. isolagent serves your gcloud login to Vertex
  through an emulated metadata server, and AWS role credentials, including Bedrock, through
  `credential_process`.
- **Account and licence.** sbx needs a Docker sign-in and is proprietary (free to use, with paid
  organization-wide policy management). isolagent needs no account and is Apache 2.0.
- **Coverage.** sbx supports more agents (Codex, Copilot and others) and runs on Windows 11 and
  Ubuntu 24.04+. isolagent supports Claude Code, opencode, the Cursor CLI (Grok Build) and the Antigravity CLI (`agy`), on Macs (Apple
  Silicon; Intel built from source) and x86_64 Linux with KVM (tested on Arch, Ubuntu and Fedora), including WSL2 on Windows.

Sources: docs.docker.com/ai/sandboxes (security, architecture, credentials, customize, install).

**Which agents are supported?**
Claude Code, opencode, the Cursor CLI (`cursor-agent`) and Google's Antigravity CLI (`agy`), chosen by
the flavor name's prefix (`claude-…`, `opencode-…`, `cursor-…`, `agy-…`). The Antigravity desktop app is not supported. Each flavor is your own Dockerfile. The Cursor IDE, VS Code
and Copilot are not separate flavors: they Remote-SSH into `cursor-sandbox`. The terminal, file
edits and tool commands run in the VM; model requests go from the editor on the host straight to
its vendor (see [Editors over SSH](doc/ports-and-editors.md#editors-over-ssh-cursor-vs-code-copilot)). Copilot running tools in the sandbox is not yet
checked end to end. To gate the Cursor IDE's model traffic too, the `cursor-desktop` example runs the
whole IDE in the VM and shows it over VNC ([The Cursor IDE in the sandbox](doc/ports-and-editors.md#the-cursor-ide-in-the-sandbox)).

## Setup

**What do I have to create by hand?**
Almost nothing: `isolagent init` writes `~/.config/isolagent/config.toml` with every key present
and commented out except `flavors_dir`, and copies the example flavors (Claude Code, opencode, the Cursor CLI, now Grok Build, and the Antigravity CLI)
into the flavors directory; `isolagent init --project` writes a commented `.isolagent.toml`. You
then uncomment what you use, extend the Dockerfiles, and keep your usual host logins (`gh auth
login`, `gcloud auth application-default login`, `aws sso login`). Everything else, assets,
binaries, images, state, logs, the CA, is created by isolagent.

**Which settings go where? I keep mixing up the files.**
Three files, three questions. `config.toml`: who am I and what is this machine (accounts, model
access, paths, VM size, host ports). The flavor's `isolagent.toml`: what does this image need
(egress rules, extra ports, setup commands). The project's `.isolagent.toml`: what does this one
repository add. [Configuration](doc/configuration.md) lists every key.

**Can I keep a second, separate setup, for a tool or a team?**
Yes: `ISOLAGENT_CONFIG=<path to a config.toml>` runs isolagent with that config instead of yours.
Relative paths in it are taken from its folder, and its images, agent logins, sandboxes and
approvals are its own, so `ps`, `exec` and `down` see only its sandboxes. Keep it and its
`flavors_dir` outside the folders you run sandboxes on (see "Why does isolagent refuse to start
when my config is in the project?").

**Do I need Docker installed?**
No. Image builds run in isolagent's own builder VM, image pulls use a Go registry library, and
nothing else needs Docker.

**When do I need to rebuild an image?**
`isolagent build <flavor>` after any change to the flavor's Dockerfile, and after upgrading
isolagent, because its guest init (agentd) lives inside every image. Allow-list edits need
nothing: they're live-reloaded.

**Where are the images and how big are they?**
`<data>/images/<flavor>.ext4`, 8 GB nominal but sparse, so only what's written takes space. Each start
boots an APFS or reflink clone next to them, deleted on exit. `isolagent prune` removes clones a
crashed supervisor left behind.

**My flavors use Debian. Why does the build mention Alpine?**
The Alpine initrd is only the builder's workbench: a 13 MB root filesystem with `mkfs.ext4` and
GNU tar that formats the disk, unpacks your Debian base image and runs each `RUN` in a chroot.
Your sandboxes boot the Debian disk directly; Alpine never ends up in them.

**Does the Debian image from Docker Hub contain a kernel?**
No, container images never do. isolagent brings its own guest kernel (from Kata Containers) and
boots your image with `init=/sbin/agentd`; Debian's systemd isn't used.

**How do I add a tool to a flavor?**
A pinned `RUN` in the Dockerfile (a release download or an apt repository) into a root-owned path,
the hosts the tool talks to in the flavor's `allow`, and `isolagent build`. If the tool can change
things outside the sandbox (a cloud CLI, Terraform), consider denying its dangerous subcommands in
the agent's managed settings. [Writing a flavor](doc/flavors.md#writing-a-flavor) has the image contract.

## Credentials

**How do environment variables get from my machine into the VM?**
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
are fixed in `internal/creds/creds.go`. [Credentials](doc/credentials.md) has the `secret-tool store`
commands.

**Can the secrets come from 1Password, Vault or another manager instead?**
Yes: `[secrets]` in `config.toml` names the command that prints each one (`op read …`,
`vault kv get …`), or a 1Password `op://` ref. It runs on the host at every start, wins over the
env var and the keychain, and the value is injected like any other. If it fails, the sandbox starts
without that secret, with a note, and doesn't fall back to a keychain copy. [Secret managers](doc/credentials.md#secret-managers)
has the details.

**And on a Linux machine without a keyring?**
Use the environment variables. A missing `secret-tool`, a locked keyring or a missing item is not an
error: isolagent notes where it looked and starts without that key.

**Is the Linear key masked the same way as the GitHub token?**
Yes. Both are placeholders in the VM, swapped by the gate only for their hosts, under a CA
name-constrained to those domains. This covers Linear's MCP server too.

**And the Cursor API key?**
A placeholder too, injected only on `api2.cursor.sh`, where the Cursor CLI trades it for a session
token. That session token is real and stays in the VM (and in the state folder), as it would after
`cursor-agent login`, so the key's protection ends at the exchange. Without a key,
`cursor-agent login` works and is kept per flavor.

**Can the Cursor CLI use Vertex or Bedrock?**
No. Its models always go through Cursor's backend, so `[vertex]` and `[bedrock]` don't apply, and
its prompts and file context go to Cursor.

**Can the Antigravity CLI (agy) use Vertex, or a Gemini API key on the host?**
With `[vertex]`, `agy-…` flavors get `AGY_ADC_AUTH=true` and your project as
`GOOGLE_CLOUD_QUOTA_PROJECT`, so agy uses Application Default Credentials, served by the same
host-side metadata emulation as Claude Code's. A Gemini API key
can't stay on the host: the Gemini API takes it in an `x-goog-api-key` header or a `key=` query,
and the gate swaps placeholders only in `Authorization`. `[bedrock]` doesn't apply.

**What about AWS?**
AWS can't be masked: SigV4 signs each request with the secret inside the client. isolagent bounds
the exposure instead: the role you configure (ideally read-only) is assumed per account on the
host on demand and served as one-hour keys through `credential_process`, never written to disk,
with the host's real error passed through when a login has expired.

**What is `credential_process`?**
A standard AWS config option: instead of keys, a profile names a command that prints credential
JSON on demand. isolagent's command is a ten-line shell script around `curl` that asks the host
through the VM's credential endpoint. It exists as a script so the host's error reason survives.

**How does Vertex work without a credentials file?**
The guest sees a GCE metadata server at `127.0.0.1:8181` through `GCE_METADATA_HOST`. Google's
client libraries take it for the real one and fetch access tokens minted on the host with gcloud.
The refresh token never leaves the host. Tokens are renewed in the background every 30 minutes
because gcloud can take 10 seconds or more while the libraries wait 3 seconds.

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
matches <host>` names the domain to add. If nothing is denied, the agent is probably busy: opencode's
first snapshot of a very large `/work`, for example, can take over a minute.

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
seconds on some machines, mostly gcloud's own startup), opencode installing its plugin dependencies
from npm on every start because the disk is fresh, and p10k fetching gitstatusd. VM boot itself is
about a second.

**How do I reach a database or another service running on my host?**
List its port in `tunnel_ports` in `config.toml` (default 55432, 63799, 44443, 8080), or in a
flavor's or project's `isolagent.toml`. Inside, it's reachable as `proxy:<port>` or
`localhost:<port>`. Only listed ports are reachable. This works the same for anything listening on
the host's localhost, such as a local database or a port forward to a remote one. A port with
nothing listening shows as `ERROR TUNNEL` in the egress log.

**How do I see a dev server running in the sandbox?**
`isolagent run -p 3000` or `isolagent ports -p 3000` later; it listens on the host's
`127.0.0.1` only.

**What is rootless Docker and why does it matter?**
The Docker daemon running as the agent user in a user namespace. Root inside a container is the
agent user outside, so a hostile container can only do what the agent could. No `--memory` or
`--cpus` limits (no systemd cgroups), and pulled images vanish at restart.

**How do I check which provider opencode is using?**
The TUI footer shows `provider/model`; `/models` lists the enabled providers; from a shell
`opencode debug config` prints the resolved configuration. From the host, `isolagent egress-log`
shows which endpoints it reaches.

**Where is the agent's login kept?**
In `<data>/state/<flavor>/` (on macOS `~/Library/Application Support/isolagent/`), shared into
every sandbox of that flavor. `/login` once per flavor. `isolagent clean --flavor <name>` deletes it with the image.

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

**Why does isolagent refuse to start when my config is in the project?**
Because the sandbox can write its project, and every `--share` and `--git-dir`. With
`config.toml` there, the agent could add a `[secrets]` command, which isolagent runs on your
machine at the next start. With its flavor there, it could widen its own `allow` list, which is
re-read on every request. So a start is refused when the config, the sandbox's flavor from
`flavors_dir` or its `kits/` is inside a folder the sandbox can write, symlinks followed. Move it
out. To keep a flavor in the repository you work on, make it the project's own flavor
(`flavor = "…"` in `.isolagent.toml`): that is used from an approved copy.

**Any caveat I should remember?**
With the project mounted live, the agent can edit files the host runs implicitly: git hooks under
`.git/hooks`, `Makefile`, `package.json` scripts, CI config. `git diff` doesn't show hooks. This
applies to any live-mounted sandbox, isolagent and sbx alike.

## Platforms

**Does it run on Linux? On Fedora?**
Linux x86_64 with KVM is supported through Cloud Hypervisor and `virtiofsd`, tested on Arch,
Ubuntu 24.04 and Fedora 44. On Fedora, `virtiofsd` is packaged, user namespaces are on and SELinux
(enforcing) got in the way of nothing; Cloud Hypervisor comes as a static binary from GitHub, as
on Ubuntu (see the [requirements](doc/getting-started.md#1-check-the-requirements)). Images must be rebuilt on the Linux host, since
they're x86_64 there.

**Can it run Xcode or build iOS apps?**
No; the sandbox is Linux. Swift on Linux works for packages without Apple frameworks. Edit inside,
build on the Mac.

**Will it run inside a VM or on an Intel Mac?**
On an Intel Mac, yes, built from source (`make all`): there's no Intel release or Homebrew cask.
The guest is x86_64 there, booted from Kata's compressed kernel (Virtualization.framework's x86
boot loader won't take the ELF one), and images are `linux/amd64`, as on Linux. Checked on
2026-12-11 on an Intel MacBook Pro: building the Claude Code flavor and `run` with the project
shared and the egress rules. On Linux VMs, only with nested virtualization enabled.

## Development

**How do I run the tests?**
`make test` runs every package on the host without a VM; `make test-guest` runs agentd's
Linux-only tests inside a real VM. Credential tests use fake runners and never touch a keychain.

**What do I rebuild after changing the source?**
`make isolagent` after changes to the CLI or `internal/` (except `proto/`). `make all` plus
`isolagent build` after changes to `guest/agentd/` or `internal/proto/`, because agentd lives
inside every image. `make assets` only when the pinned kernel or Alpine versions change.

**How do I script something inside a sandbox?**
`isolagent exec --no-tty -- <cmd>` runs a command on your stdin and stdout and returns its exit
code, and `isolagent up` starts a sandbox without a terminal. [Headless use](doc/headless.md) has the
details.
