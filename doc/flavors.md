# Flavors, kits and images

## Flavors and images

A flavor is a directory in `flavors_dir`. **The start of its name, before the first `-`, picks the
agent;** the rest is yours. So you can have several flavors of one agent, say one per stack:

```
~/isolagent-flavors/
  claude-sandbox/     # Claude Code (the default flavor for run and clean)
  claude-python/      # Claude Code, with Python tools in its Dockerfile
  pi-sandbox/         # Pi coding agent
  opencode-sandbox/   # opencode
  cursor-sandbox/     # the Cursor CLI (cursor-agent)
  agy-sandbox/        # the Antigravity CLI (agy)
```

| Name starts with | Agent | User | Agent state in the VM |
|---|---|---|---|
| `claude` | Claude Code (`-c` → `--continue`, `-s` → `--resume`) | `claude` | `~/.claude-data` |
| `opencode` | opencode (`-c`, `-s`) | `opencode` | `~/.local/share/opencode` |
| `cursor` | Cursor CLI, now Grok Build (`-c` → `--continue`, `-s` → `--resume`) | `cursor` | `~/.cursor` |
| `pi` | Pi coding agent (`-c` → `--continue`, `-s` → `--session`) | `pi` | `~/.pi/agent` |
| `agy` | Antigravity CLI (`-c` → `--continue`, `-s` → `--conversation`) | `agy` | `~/.gemini` |

- Names use lowercase letters, digits and single dashes. `build` rejects any other name
  before it starts.
- Everything else follows the full name: the image (`<data>/images/claude-python.ext4`), the agent state
  on the host (`state/claude-python/`), and instance names (`claude-python-my-project`). So each
  flavor has its own login (`/login` once per flavor) and session history, and
  `clean --flavor claude-python` removes only that flavor. opencode's history is one SQLite file,
  which two running VMs can't share, so there each sandbox gets its own (see
  [Files on the host](configuration.md#files-on-the-host)).
- Pick one with `--flavor`: `isolagent run --flavor claude-python`. Commands that look up a running
  sandbox (`exec`, `down`, `allow`, `ports`, `egress-log`) search every flavor in `flavors_dir`
  when `--flavor` is left out.

A flavor directory holds the `Dockerfile`, anything it `COPY`s, and its `isolagent.toml`.
The builder supports this Dockerfile subset:

- `FROM`, `RUN`, `COPY` (with `--chown`/`--chmod`), `ENV`, `ARG`, `USER`, `WORKDIR`, `ENTRYPOINT`, `CMD`;
- variable expansion as Docker does it.

Unsupported instructions are rejected before any VM boots. Images are built for the host CPU: `linux/arm64` on Apple Silicon, `linux/amd64` on Intel Macs and Linux.
`build` needs network access from the builder VM, which runtime sandboxes never get. On the
Mac that is NAT. On Linux there is no network card (that would need root): `RUN` steps reach the
network through an HTTP proxy over vsock, with `HTTP_PROXY`/`HTTPS_PROXY` set, so only
proxy-aware tools (apt, apk, curl, pip, npm, git over HTTPS, ...) get out; raw TCP, SSH and DNS
lookups don't. The proxy dials from the host, so it refuses the host's own loopback and link-local
addresses (local services, a cloud host's metadata endpoint), which NAT doesn't give a Mac build
either.

### A flavor in the project

A project can carry its own flavor, so a fresh clone has the whole sandbox setup, versioned with
the code. Put a normal flavor folder in the repository and name it in `.isolagent.toml`:

```
my-project/
  .isolagent.toml            # flavor = ".isolagent/claude-dev"
  .isolagent/claude-dev/     # Dockerfile, entrypoint.sh, isolagent.toml, as in flavors_dir
```

- **`isolagent run`** in the project uses it instead of `claude-sandbox`. `--flavor` or `--image`
  still picks one of yours.
- **The folder's name picks the agent**, as in `flavors_dir` (`claude-…`, `opencode-…`, `cursor-…`, `agy-…`, `pi-…`).
- **Approved with the project file.** The first approval lists the flavor's files; review them,
  since the Dockerfile decides what's installed and its `isolagent.toml` what the sandbox reaches.
  Any change to a file in the folder asks again, showing a diff against what you last approved
  (as does a change to `.isolagent.toml`). Symlinks in the folder are refused.
- **Used from a copy.** At start, the folder is copied to the sandbox's instance folder on the
  host, and the build, the settings and the egress gate use that copy. The agent can edit the
  folder in `/work`, but that only shows up as a change at the next start, for you to approve.
- **Built when needed.** With no image yet, or a flavor changed since its image was built, `run`
  asks to build it (a few minutes, the same build as `isolagent build`). Declining a rebuild starts
  with the earlier image. The image is `<data>/images/<flavor>-<hash of the project path>.ext4`, so two
  projects can both have a `claude-dev`.
- **One login.** A project flavor uses the agent state (login, sessions) of `<agent>-sandbox`, e.g.
  `claude-sandbox`'s, so you log in once, not per project.

### Writing a flavor

What isolagent expects from a flavor's image; [Getting started](getting-started.md#getting-started) has the steps.

**What the image must provide.** isolagent relies on these; anything else is up to you.

| | `claude…` flavors | `opencode…` flavors | `cursor…` flavors | `agy…` flavors | `pi…` flavors |
|---|---|---|---|---|---|
| `USER` (non-root, no `sudo`) | `claude`, home `/home/claude` | `opencode`, home `/home/opencode` | `cursor`, home `/home/cursor` | `agy`, home `/home/agy` | `pi`, home `/home/pi` |
| Agent on `PATH` | `claude` | `opencode` | `cursor-agent` | `agy` | `pi` |
| Agent state kept in (shared from the host) | `/home/claude/.claude-data`, e.g. `ENV CLAUDE_CONFIG_DIR=/home/claude/.claude-data` | `/home/opencode/.local/share/opencode`; isolagent sets `OPENCODE_DB` to a per-sandbox file under it, so don't override it | `/home/cursor/.cursor`. The login goes to `~/.config/cursor/auth.json`, so link that to a subfolder of the state dir which the entrypoint creates (the example's `~/.cursor/config`): the CLI `chmod`s the folder, and the share's root refuses that | `/home/agy/.gemini`: login, `antigravity-cli/settings.json`, conversations, MCP config | `/home/pi/.pi/agent` |
| `zsh` installed | yes (`exec` and `--shell` run it) | yes | yes | yes | yes |

- **Any Linux base works; the examples use Debian.** The build gives the image's user your host
  uid with `usermod` and `groupmod`, and the CA for credentials is trusted with
  `update-ca-certificates`. On Alpine, install them and `zsh` yourself:
  `apk add --no-cache shadow zsh ca-certificates`.
- **`ENTRYPOINT` must end in `exec "$@"`.** `run` passes the agent command (`claude --continue`,
  …) as its arguments; `run --shell` passes nothing, so set `CMD ["zsh"]`. `exec` into a running
  sandbox skips the entrypoint.
- **Host files are dropped in, not installed.** At start isolagent copies `~/.claude/CLAUDE.md`,
  `settings.json` and `settings.local.json` to `~/.host-claude/` in the guest (opencode gets
  `CLAUDE.md` only, Cursor, agy and Pi nothing: the Cursor CLI reads a project's `AGENTS.md` and `CLAUDE.md`
  itself), and `~/.p10k.zsh` to the user's home, all root-owned and read-only. If you
  want them used, the entrypoint must copy or merge them, e.g. into the agent's state dir or an
  `AGENTS.md`.
- **Optional, rootless Docker:** install Docker CE with its rootless extras (`dockerd-rootless.sh`),
  `uidmap`, `slirp4netns`, `iproute2` and `iptables`, and give the user subordinate id ranges in
  `/etc/subuid` and `/etc/subgid`; agentd then starts a daemon as the image's user. Without it,
  nothing starts.
- **Optional, a managed policy:** files in `/etc/claude-code/` (e.g. `managed-settings.json`,
  `CLAUDE.md`) are root-owned, so the agent can't change them.

### Pi coding agent

Build `pi-sandbox` and start it with `isolagent run --flavor pi-sandbox`. Choose a provider with
`/login` and a model with `/model`. The example allows the OpenAI and Anthropic API hosts. For
another provider or a subscription login, add its API and login hosts to the flavor's `allow` list.

To use an OpenAI API key from the host, export `OPENAI_API_KEY` there and add this to the host's
`config.toml`. Pi receives a placeholder and the gate substitutes the key on requests to OpenAI.

```toml
[inject]
OPENAI_API_KEY = { hosts = ["api.openai.com"] }
```

The flavor's state directory is mounted at `~/.pi/agent` and keeps Pi's logins, settings, custom
`models.json`, skills and sessions across restarts. Pi groups sessions by working directory.
Use `--same-path` when you want `-c` to find the newest session for a particular project across
sandboxes of the same flavor. For a headless client, start the sandbox with `isolagent up` and
launch Pi with `isolagent exec --no-tty -- pi --mode rpc`.

### The Antigravity CLI (agy)

`agy-sandbox` installs Google's standalone CLI with its official installer (amd64 and arm64, glibc
or musl), so it builds on Apple Silicon (arm64) and on Intel Macs and Linux (amd64). The desktop app isn't covered.

- **State.** Everything agy keeps is under `~/.gemini`, the state folder: the login,
  `antigravity-cli/settings.json` (including trusted workspaces, so `/work` is trusted once), the
  conversations, and the MCP and hook config in `config/`. `-c` runs `agy --continue` (the newest
  conversation in `/work`), `-s <id>` runs `agy --conversation <id>` (also `-r`, `--resume`).
- **Login.** With no desktop keyring in the VM, agy keeps its login in files (its log says
  "file-based token storage because no D-Bus session bus detected"), and plugin secrets in
  `~/.config/antigravity/`, which the example links to `~/.gemini/antigravity-config` so they are
  kept too. agy prints a login link (opening it in the host's browser is refused unless the
  flavor's `open_urls` lists `accounts.google.com`): open it on the host, log in, and paste the
  code Google's page shows back into agy. There is no local callback port to publish.
- **One sandbox at a time.** agy keeps `antigravity-cli/conversation_summaries.db`, a SQLite file,
  in the state folder, and two VMs can't safely write one SQLite file. agy has no setting to move
  it, so run one `agy-…` sandbox per flavor at a time.
- **MCP servers with a token.** agy sends an MCP server's headers as written: it doesn't expand
  `${LINEAR_API_KEY}`, so the gate never sees the placeholder and Linear answers Unauthorized. The
  example's entrypoint registers Linear's server (`linear`) at each start with that start's
  placeholder, when the host has a Linear key. Do the same for your own `[inject]` tokens:
  `agy mcp add --header "Authorization: Bearer $MY_TOKEN" <name> <url>` in the entrypoint.
- **`[vertex]`** sets `AGY_ADC_AUTH=true` and `GOOGLE_CLOUD_QUOTA_PROJECT` to your project, so agy
  uses Application Default Credentials. The guest has no credentials file: the token comes from
  the host's metadata emulation (`GCE_METADATA_HOST`), like Claude Code's on Vertex, so the refresh
  token stays on the host. Google notes that with ADC, models older than Gemini 3 Flash are
  unavailable.
- **A Gemini API key** (`"modelProvider": "gemini"` in `settings.json`, `GEMINI_API_KEY`) would sit
  in the VM in plain text: the gate injects only into `Authorization`, and the Gemini API takes its
  key in `x-goog-api-key` or `key=`.
- **Egress.** The example allows `.googleapis.com`: Google doesn't document every host a personal
  login uses. With one, the models are on `aiplatform.googleapis.com` (in Google's own project) and
  telemetry on `play.googleapis.com`. That includes `storage.googleapis.com`, a way out for data;
  to narrow it, list `oauth2`, `cloudcode-pa`, `businessaicode`, `aiplatform` and `play`
  (`.googleapis.com`) instead. agy honors `HTTPS_PROXY`: a host the gate refuses shows up in agy as
  a bare `Forbidden`.
- **Updates.** `AGY_CLI_DISABLE_AUTO_UPDATE=true`: the disk is fresh every start, so rebuild the
  image to update.

### Kits

A kit is one tool plus the hosts it needs, written once and listed by any of your flavors, so Node
(or Go, terraform, …) isn't copied into every flavor's Dockerfile and allow list:

```
~/isolagent-flavors/
  kits/
    node/
      Dockerfile        # a fragment: RUN, COPY, ENV, ARG, WORKDIR, USER; no FROM, ENTRYPOINT or CMD
      isolagent.toml    # allow, tunnel_ports, setup, env
  claude-sandbox/
    isolagent.toml      # kits = ["node", "gh"]
```

```toml
# kits/node/isolagent.toml
allow        = [".npmjs.org", "nodejs.org"]
tunnel_ports = [9229]
setup        = ["node --version"]
env          = ["NODE_OPTIONS=--max-old-space-size=4096"]
```

- **Built after the flavor's Dockerfile**, in the listed order. Each kit starts as root, in the
  Dockerfile's working directory, and its `COPY` reads its own folder. Afterwards the Dockerfile's
  `USER`, `WORKDIR` and `ARG`s are back for the next kit and the finished image; a kit's `ENV`
  stays. `build` names the kit in each step (`==> Step 7/9: [node] RUN …`).
- **Its settings join the flavor's:** `allow` rules (a deny in the flavor or any kit wins),
  `tunnel_ports`, `setup` (the kits' run first, then the flavor's, then the project's), and `env`,
  which only a kit has: the agent's sessions get it, and isolagent's own env and the flavor's win
  on a clash.
- **What counts is what was built.** `build` records the kits next to the image
  (`<image>.kits.json`, plus their names and digests in `image.json`), and a sandbox gets the rules
  of those kits, not of an edit since. A changed kit, or a changed `kits` list, gives a warning at
  start to rebuild. The flavor's own `allow` stays live-reloaded; the kits' rules are fixed for the
  sandbox's life.
- **Only in your flavors.** A project's `.isolagent.toml` and a project's own flavor can't list
  kits: the agent can write those, and a project flavor's approved copy wouldn't cover the kits'
  files.
- **One VM, one user:** a kit's hosts are open to every program in the sandbox, not only its tool.
- Changing a kit means rebuilding each flavor that lists it. A kit can't be added to a running
  sandbox.

## Docker inside the sandbox

A flavor whose image includes Docker CE with the rootless extras (see [Writing a flavor](#writing-a-flavor))
gets a **rootless** daemon, started by agentd as the agent user, and sessions get `DOCKER_HOST`, so
`docker`, `docker compose`, `docker build` and testcontainers work:

- Image pulls, and network access from containers and builds, go through the same egress gate,
  so Docker Hub and whatever a build fetches (`deb.debian.org`, `dl-cdn.alpinelinux.org`, …) must be
  in the flavor's `allow` list.
- Containers get **no credentials**. Their traffic takes a second proxy port that the gate never
  decrypts, so a container reaches `github.com` with end-to-end TLS (it doesn't trust isolagent's
  CA) but without your token: a private repository can't be cloned inside a `docker build`.
- Root inside a container is not root in the VM; containers can't change what the agent can't.
- **No `--memory`/`--cpus` limits:** rootless Docker manages cgroups only through systemd, which the
  VM doesn't run. **Pulled images don't survive a restart:** the disk is fresh each time.
- The daemon's log: `/run/user/<uid>/dockerd.log` inside the sandbox.
