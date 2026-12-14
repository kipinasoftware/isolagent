# Configuration

## Configuration: which file holds what

isolagent reads three files. Each answers a different question, and no key appears in more than
one of them. In every file an unknown key is an error, so a typo can't be silently ignored.

| File | Question it answers | Scope | Read |
|---|---|---|---|
| `~/.config/isolagent/config.toml` | *Who am I and what is this machine?* Your accounts and model access, paths on this host, VM size, the host ports a sandbox may reach. | Every sandbox on this host | At start |
| `<flavor>/isolagent.toml` | *What does this image need to work?* Its egress rules, extra host ports, setup commands. Travels with the Dockerfile. | Every sandbox of that flavor, on any host | At start; `allow` re-read on change |
| `<project>/.isolagent.toml` | *What does this repository need on top?* The same keys as the flavor file, added for one project. | That project's sandbox | At start, after you approve it |

Rule of thumb: credentials, accounts and anything about your Mac go in `config.toml`; anything
that follows from what the Dockerfile installs goes in the flavor's `isolagent.toml`; anything
only one repository needs goes in its `.isolagent.toml`. A colleague who copies your flavors writes
their own `config.toml` and changes nothing in the flavors.

### `config.toml`: every key

**Top level**

| Key | Default | Meaning |
|---|---|---|
| `flavors_dir` | required | Directory holding the flavor directories |
| `host_claude_dir` | `~/.claude` | Where `CLAUDE.md`, `settings.json` and `settings.local.json` are mirrored from |
| `p10k_file` | `~/.p10k.zsh` | Prompt theme mirrored into the agent's home |
| `cpus` | `4` | vCPUs per VM (at most 64). A flavor can set its own |
| `memory_mib` | `4096` | Memory per VM (at least 512). A flavor can set its own |
| `tunnel_ports` | `[55432, 63799, 44443, 8080]` | Host localhost ports reachable inside as `proxy:<port>`; not 3128, 3129 or 8181, which isolagent uses |
| `model_access` | the provider configured, else `subscription` | How sandboxes reach their model by default: `subscription` (the agent's own login), `bedrock` or `vertex`. Required when both `[bedrock]` and `[vertex]` are set. A flavor or project can pick another ([Per-project model access](models.md#per-project-model-access)) |

**`[vertex]`**: Claude Code and opencode on Vertex AI, for the sandboxes whose model access is `vertex`.

| Key | Default | Meaning |
|---|---|---|
| `project_id` | required | GCP project with the Claude models |
| `region` | `global` | Vertex location |

**`[aws]`**: temporary role credentials per account ([Credentials](credentials.md#credentials)).

| Key | Meaning |
|---|---|
| `profile` | Host profile used to run `assume-role`, typically an SSO profile |
| `region` | Region set in the sandbox |
| `role_name` | The role assumed, the same name in every account |
| `accounts` | Required. `"id:alias"` or `"id"`; the first is the sandbox's `default` profile |

**`[bedrock]`**: Claude on Amazon Bedrock ([Amazon Bedrock](models.md#amazon-bedrock)), for the sandboxes whose model access is `bedrock`.

| Key | Meaning |
|---|---|
| `region` | Required; must look like an AWS region, since it becomes part of host names |
| `account` | An `[aws]` account id or alias for role mode. Omit for API-key mode (`$AWS_BEARER_TOKEN_BEDROCK`, else the keychain item `bedrock-api-key`) |
| `models.start` | What the agent starts on: a slot (`opus`, `sonnet`, `haiku`) or a model id. Unset: Claude Code's default |
| `models.opus`, `models.sonnet`, `models.haiku` | The inference profile id behind each slot; `haiku` is also opencode's small model |
| `models.opencode` | opencode's main model when it differs from `start`; a slot or an id |

**`[secrets]`**: where a host secret comes from instead of its env var or keychain item ([Secret managers](credentials.md#secret-managers)). One key per secret: `GH_TOKEN`, `LINEAR_API_KEY`, `CURSOR_API_KEY`, `CLAUDE_CODE_OAUTH_TOKEN`, `ANTHROPIC_API_KEY`, `AWS_BEARER_TOKEN_BEDROCK`, or an `[inject]` name. <!-- gitleaks:allow (secret names, not values) -->

| Value | Meaning |
|---|---|
| `{ command = ["prog", "arg", …] }` | Run on the host, without a shell; its output is the value |
| `{ ref = "op://vault/item/field" }` | 1Password: the same as `command = ["op", "read", "<ref>"]` |

**`[inject]`**: more credentials the gate adds on the way out, one key per env var, for a tool in the image with its own API (an agent plugin, an MCP server, an internal model proxy). The sandbox gets a placeholder in that variable; a request to one of the hosts that carries it in `Authorization` gets the real value. Read from the env var, else the keychain item named after it in lower case with dashes (`MY_API_KEY`: `my-api-key`; Linux: Secret Service), else `[secrets]`. The hosts still need an `allow` rule in the flavor.

| Value | Meaning |
|---|---|
| `{ hosts = ["api.example.com", ".example.net"] }` | Exact names or `.domain` with subdomains: the hosts the token belongs to, and the only ones it's injected for |

### `isolagent.toml` and `.isolagent.toml`: every key

| Key | Meaning |
|---|---|
| `allow` | Egress rules: `"host"` exact, `".domain"` with subdomains, `"!host"` deny. In the flavor file this is the policy, re-read on every request; a missing file or key means nothing is reachable. In the project file, added for that project |
| `tunnel_ports` | Host ports added to the config's list |
| `setup` | Shell commands run as the image user in `/work` before the agent, in order; a flavor's run before a project's |
| `read_only` | Mac folders shared read-only, at the same path inside: absolute, `~/…`, or relative to the project |
| `flavor` | Project file only: the project's own flavor, a folder in the project ([A flavor in the project](flavors.md#a-flavor-in-the-project)) |
| `model_access` | `subscription`, `bedrock` or `vertex`, one configured in `config.toml` ([Per-project model access](models.md#per-project-model-access)) |
| `cpus`, `memory_mib` | Flavor file only, one of your flavors: the size of its VMs, in place of the config's. `--cpus` and `--mem` win over both, with the same limits. In a project's file, or its own flavor's, they stop the start: the agent can write those files |
| `open_urls` | Flavor file only, one of your flavors: hosts (`"host"` or `".domain"`) whose `https` links a program in the sandbox may open in your browser ([Links](ports-and-editors.md#links-opening-them-in-the-hosts-browser)). Without it nothing opens. In a project's file, or its own flavor's, it stops the start |
| `kits` | Flavor file only, one of your flavors: kits from `kits/` next to it, built into its image in order ([Kits](flavors.md#kits)) |
| `env` | Kit file only: `NAME=value` pairs the agent's sessions get ([Kits](flavors.md#kits)) |
| `[bedrock.models]` | With Bedrock, the models (`start`, `opus`, `sonnet`, `haiku`, `opencode`), each set one over `config.toml`'s; the project's over the flavor's. Region and key can't be set here ([Per-project model access](models.md#per-project-model-access)) |

Details and the approval rule: [Settings](#settings-a-flavors-isolagenttoml-a-projects-isolagenttoml).

### Fixed in code, not configurable

The keychain item names (`linear-api-key`, `cursor-api-key`, `claude-code-oauth-token`, `anthropic-api-key`, `bedrock-api-key`, and an `[inject]` variable's in lower case with dashes),
the secrets `[secrets]` can name, the 30-second limit for a `[secrets]` command,
the hosts the built-in credentials are injected into (`.github.com`, `mcp.linear.app`, `api.linear.app`,
`api2.cursor.sh`, `api.anthropic.com`, the two Bedrock hosts of the region; `[inject]` adds your own), the proxy and credential ports (3128, 3129, 8181), instance names
(unless `--name` gives one), and the paths under `~/Library/Application Support/isolagent`.

### `config.toml` example

```toml
flavors_dir     = "~/isolagent-flavors"                   # one directory per flavor (see Flavors and images)
host_claude_dir = "~/.claude"                             # CLAUDE.md + settings mirrored into the sandbox
p10k_file       = "~/.p10k.zsh"
cpus            = 4
memory_mib      = 4096
tunnel_ports    = [55432, 63799, 44443, 8080]             # host ports the sandbox may reach

[vertex]                    # Claude Code / opencode on Vertex AI; omit to use the agent's own login
project_id = "my-project"
region     = "global"

[bedrock]                   # Claude Code / opencode on Amazon Bedrock (see Amazon Bedrock); not with [vertex]
region  = "eu-north-1"      # required
# account = "prod"          # role credentials from [aws] instead of an API key

[bedrock.models]            # optional: the Bedrock ids behind Claude Code's three slots, and where to start
start  = "opus"
opus   = "eu.anthropic.claude-opus-5-5"
# sonnet, haiku = …; opencode = … for opencode on another model

[aws]                       # temporary credentials per account, assumed on the host
profile   = "default"       # the host profile used to assume the role (e.g. an SSO profile)
region    = "us-east-1"
role_name = "sandbox-readonly-role"
accounts  = ["111111111111:prod", "222222222222"]   # "id:alias" or "id"; the first is the default
```

## Settings: a flavor's `isolagent.toml`, a project's `.isolagent.toml`

The same keys at two levels, in a visible file for the flavor (it's the one you edit) and a
dotfile for the project (like other per-repository tool settings):

```toml
allow        = ["example.com", ".npmjs.org", "!gist.github.com"]   # egress rules
tunnel_ports = [5432]                                              # host ports the sandbox may reach, on top of the config's
setup        = ["npm ci", "make deps"]                             # run in /work as the agent user before the agent starts
read_only    = ["../shared-config", "~/git/data-repo"]             # Mac folders the agent can read but not change
```

**`<flavor>/isolagent.toml`** is the flavor's configuration: what every sandbox of that flavor
gets. Its `allow` list is the egress policy, re-read on every request, so an edit applies with no
restart. A flavor without the file, or without `allow`, can reach nothing. Its `tunnel_ports` and
`setup` apply to every project started with the flavor.

**`<project>/.isolagent.toml`** adds to that project's sandbox, on top of the flavor's: more egress
rules, more host ports, its own setup commands (run after the flavor's).

- Read **once, on the Mac, at start**. Edits from inside the sandbox have no effect while it runs.
- **You approve it before it's used.** The agent can edit this file, and a cloned repository can
  bring one. When the file is new or has changed since your last approval, `run` shows it and asks
  `Use it? [y/N]`. Your approval is stored as a hash outside the VM's reach. A no starts the sandbox
  without it. `up` never asks: see [Headless use](headless.md#headless-use-driving-isolagent-from-a-program)
  for `isolagent approve`.
- Setup commands run in order; the first failure is reported and the agent still starts.

**`read_only`** gives the agent context from outside its project: a related project, a data
repository, shared configuration. Each folder appears at **the same path** inside as on the Mac,
so paths in configs and docs still work, and reads see your local, uncommitted edits as you make
them. Writes fail with "Read-only file system"; the Mac side refuses them too.

- A path is absolute, `~/…`, or relative to the project (`../data`).
- The agent is told: the shared paths are in `$ISOLAGENT_READ_ONLY` (colon-separated), and the
  example claude and opencode entrypoints list them in a "Read-only folders" section at the end of
  `CLAUDE.md` / `AGENTS.md`, rewritten at every start. A flavor of your own needs the same lines in
  its entrypoint, and an image built before this needs a rebuild.
- Skipped with a note at start: a folder that doesn't exist on this Mac (a colleague's checkout
  you don't have), `/` or your whole home, one that overlaps another share, or one that would cover
  the image's system folders (`/usr`, `/etc`, …).
- Everything in the folder is readable by the agent, and from there could leave through any
  allowed host. Don't list folders holding keys or tokens, like `~/.ssh` or `~/.aws`.

## Files on the host

`<data>` below is `~/Library/Application Support/isolagent/` on macOS, or
`$XDG_DATA_HOME/isolagent/` when that is set, and `$XDG_CONFIG_HOME/isolagent/` (by default
`~/.config/isolagent/`) on Linux. `config.toml` is read from `$XDG_CONFIG_HOME/isolagent/` (by
default `~/.config/isolagent/`) on both, so on Linux it sits in `<data>`.

| Path | What |
|---|---|
| `~/.config/isolagent/config.toml` | Configuration (another one with [`ISOLAGENT_CONFIG`](#a-config-of-its-own-isolagent_config)) |
| `<data>/state/<flavor>/` | Agent state shared into sandboxes (login, sessions, history) |
| `<data>/state/<flavor>/instances/<name>/opencode.db` | opencode flavors: each sandbox's own database (sessions, and logins made with `/connect`). SQLite can't be written by two VMs at once, so it isn't shared; a first start copies the flavor's older `opencode.db`, if there is one |
| `<data>/state/<flavor>/plugins/<name>/` | opencode flavors, with the example's entrypoint: a plugin checkout (`package.json` at its root) that opencode loads from there, its npm dependencies installed on first use. For a private plugin the image build can't fetch; `git pull` updates it, no rebuild. The agent user can write here, like the rest of its state |
| `<data>/instances/<name>/` | Per sandbox: `egress.log`, `instance.json` and the lock while running, `project-approved`, `flavor/` (the approved copy of a project flavor), and for debugging a crash: `supervisor.log` (every isolagent process on it: sessions starting and ending, control requests, signals, the VM's state, the Mac sleeping, the guest not answering, errors, Go panic traces) and `console.log` (the guest's serial console: agentd's sessions and clock resets, kernel messages such as OOM kills). Both are timestamped in UTC so they line up. Each start keeps the previous run's two as `*.prev.log` |
| `<data>/approved/<hash>` | Approvals made with `isolagent approve`: one file per approved content, named by its hash |
| `<data>/ca/` | The credential CA (`ca-key.pem` is 0600) |
| `/tmp/isolagent-<uid>/` | Control sockets of running sandboxes (short paths: macOS limits socket paths to 104 bytes) |
| `<data>/images/<flavor>-<hash>.ext4`, `.flavor` | A project flavor's image, and the digest of the flavor content it was built from |
| `<data>/images/<flavor>.ext4` | Built images; each start boots a clone next to it, removed on exit (APFS clone on macOS; a reflink on btrfs or xfs, else a sparse copy, on Linux) |
| `$TMPDIR/isolagent-<pid>.log` | `isolagent shell`'s guest console log, kept only when something failed |
| `$TMPDIR/isolagent-vm-<pid>-*/` | Linux only: a running VM's vsock and `virtiofsd` sockets, removed when it stops (a supervisor killed with SIGKILL leaves one behind; `isolagent prune` removes it once that process is gone) |

Instance names are `<flavor>-<project folder name>`, e.g. `claude-sandbox-my-project`, or what
`--name` gave.

### A config of its own: `ISOLAGENT_CONFIG`

`ISOLAGENT_CONFIG=<path to a config.toml>` runs isolagent with that config instead of yours, for
a setup kept apart from it: a program driving isolagent headless, a team's flavors kept in a
repository, a throwaway config for trying things.

```sh
export ISOLAGENT_CONFIG=~/git/my-tool/isolagent/config.toml
isolagent init          # writes that file, and the example flavors into flavors/ next to it
isolagent build "$(dirname "$ISOLAGENT_CONFIG")/flavors/claude-sandbox"
isolagent up            # ps, exec, down: only this config's sandboxes
```

- **Relative paths in that file are taken from its folder,** so a config in a repository can say
  `flavors_dir = "flavors"` and work in every checkout. Your own config still takes only absolute
  and `~/` paths.
- **Everything else is its own too:** images, agent state and logins, sandboxes, approvals and the
  credential CA live in `<data>/configs/<hash of the config's path>/isolagent/`, and its sandboxes'
  control sockets apart from yours. Two configs with a `claude-sandbox` never share an image or a
  login, and `ps`, `exec` and `down` see only the config's own sandboxes. The flip side: a config
  has its own agent login, and approves projects on its own.
- The same file named two ways (a relative path, a symlink) is two configs: name it the same way
  every time, best with an absolute path.
- **Keep the config and its `flavors_dir` outside the folders you run sandboxes on.** A sandbox
  can write its project and every `--share` and `--git-dir`. In a config there, the agent could
  add a `[secrets]` command, which isolagent runs on this machine at the next start; in a flavor
  there, it could widen its own `allow` list, which is re-read on every request. So a start is
  refused when the config, the sandbox's flavor folder or its `kits/` is inside a folder the
  sandbox can write, symlinks followed. To keep a flavor in the repository you work on, make it
  the project's [own flavor](flavors.md#a-flavor-in-the-project): that is used from an approved copy.
