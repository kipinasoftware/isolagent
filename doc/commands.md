# Commands

All commands that take `[dir|name]` act on the sandbox for the current directory by default. You
can also give a project directory or an instance name from `isolagent ps`. `--flavor` narrows a
lookup to one flavor; without it, every flavor in `flavors_dir` is searched.

| Command | What it does |
|---|---|
| `isolagent init [--flavors-dir dir]` | Write `config.toml` with every key commented, and the example flavors. `--project [dir]` writes a project's `.isolagent.toml`. Never overwrites. |
| `isolagent install-skills [options]` | Install all bundled skills in the current project. A terminal prompts for `.agents/skills/` and `.claude/skills/`, with both selected. Selecting both copies skills into `.agents/skills/` and adds relative links in `.claude/skills/`. Selecting one copies skills there. Use `--yes` to skip the prompt, `--list` to see the bundled skills, or `--skill` to install a named skill. Existing entries are left alone. |
| `isolagent run [flags] [dir]` | Start the flavor's agent in a sandbox for `dir` (default: here). If one is already running for `dir`, join it instead. |
| `isolagent up [flags] [dir]` | Start the same sandbox without a terminal or a first session, and return once sessions can be opened. It runs until `down`. Never asks ([Headless use](headless.md#headless-use-driving-isolagent-from-a-program)). |
| `isolagent exec [dir\|name] [-- cmd [args...]]` | A second terminal in a running sandbox: zsh, or `cmd`. With `--no-tty`, `cmd` runs on the caller's stdin, stdout and stderr, and its exit code is `exec`'s. `--name n` picks the sandbox, `--cwd path` and `--env K=V` set where and with what it runs. |
| `isolagent ps [--json]` | List running sandboxes: name, project, supervisor PID, uptime. `--json` adds the flavor, the shares, the published ports and the number of open sessions. |
| `isolagent top [--flavor name] [--interval d]` | Live view of running sandboxes: guest CPU (with a short history), memory, root disk, and egress requests allowed/denied since `top` started. A sandbox with a request just denied turns red. `↑`/`↓` select a sandbox; `e` shows its destinations (with why each was denied, including from before `top` started), `p` its processes by CPU (`s` sorts by memory); `q` quits. Piped, it prints one table. |
| `isolagent flavors [--json] [dir]` | List the flavors in `flavors_dir`, and the project's own: agent, whether the image is built or stale, model access. |
| `isolagent approve [--hash sha256] [dir]` | Approve a project's `.isolagent.toml` (and its flavor) by content hash, without a prompt. With no `--hash`: show what there is to approve, and its hash. |
| `isolagent down [dir\|name]` | Stop a sandbox. |
| `isolagent allow [dir\|name] <host>` | Let one running sandbox reach `host` (or `.domain`) until it stops, without touching the shared rules. |
| `isolagent allow --save [dir\|name] [<host>]` | Write the hosts allowed in a running sandbox into its project's `.isolagent.toml`, so the next start has them (after you approve the change). |
| `isolagent ports [dir\|name] [-p host:guest]... [--rm port]...` | Publish sandbox ports on the host's `127.0.0.1`, or stop publishing them (`--rm`); with neither, list them. Both take a range, `41000-41009`. |
| `isolagent logs [--console] [--prev] [-f] [dir\|name]` | Print a sandbox's supervisor log (sessions, errors, crash traces) or, with `--console`, its guest console (OOM kills, kernel panics). `--prev` is the run before the last start. |
| `isolagent egress-log [--summary] [dir\|name]` | Follow a sandbox's egress log, or summarize it by destination and verdict. |
| `isolagent build <flavor>` | Build a flavor's Dockerfile into `<data>/images/<flavor>.ext4`, without Docker. `<flavor>` is a flavor's name, found in `flavors_dir` like `--flavor` elsewhere, or its directory (a directory of that name in the current folder wins); the directory's name must be a valid flavor name. `build --project [dir]` builds the project's [own flavor](flavors.md#a-flavor-in-the-project) from its approved content, without asking; `--name` for a sandbox started with one, whose approval counts. |
| `isolagent shell [--image file [dir]]` | An interactive shell in a throwaway VM: the bare builder initrd, or an image with `dir` as `/work`. |
| `isolagent prune` | Remove what crashed supervisors left behind (stale instance files, sockets, image clones, and on Linux VM socket directories). |
| `isolagent clean [-y] [--flavor name]` | Delete a flavor's image and agent state, including the agent login (default flavor claude-sandbox; asks first). In a project with [its own flavor](flavors.md#a-flavor-in-the-project) and no `--flavor`: that project's image only, since its agent state is shared. Lists only what exists. |
| `isolagent --version` | The release it was built from (`git describe`: `v1.3.0`, or `v1.3.0-2-g0620447` after the tag; `-dirty` with uncommitted changes). Built with plain `go build`: `devel` and the commit. |

**`run` flags** (`up` takes the same ones, except `-c`, `-s` and `--shell`)

| Flag | Meaning |
|---|---|
| `--flavor name` | Which flavor in `flavors_dir`. Default `claude-sandbox`; with no `--flavor`, the one flavor that is built. |
| `-c` | Continue the newest agent session. |
| `-s <id>` | Resume the agent session with this id. |
| `--shell` | Start zsh instead of the agent. |
| `-p host:guest` | Publish a guest port on the host's `127.0.0.1` (repeatable; `-p 3000` means `3000:3000`, `-p 41000-41009` ten ports). |
| `--cpus N`, `--mem MiB` | VM size. Default: the flavor's `cpus` and `memory_mib`, else the config's, else 4 vCPUs and 4096 MiB. |
| `--image file` | Boot another image than `<data>/images/<flavor>.ext4`. |
| `--name n` | The sandbox's name, instead of `<flavor>-<folder name>`: lowercase letters, digits and single dashes. Two folders with the same name need it to run at once. |
| `--same-path` | Mount the project at its host path in the sandbox instead of `/work`; sessions start there. |
| `--share dir` | Share a host folder read-write, at the same path (repeatable). A flag only: a settings file can't, since a project's is the agent's to write. |
| `--read-only dir` | Share a host folder read-only, at the same path (repeatable): what `read_only` in a settings file does. |
| `--git-dir repo/.git` | Share a repository's `.git` read-write, at the same path (repeatable), for worktrees of it in a shared folder. |

**A sandbox's name** is `<flavor>-<folder name>` unless `--name` gives one. Two folders with the
same name (`~/a/app`, `~/b/app`) would get the same sandbox, so a second start from the other
folder is refused, with the folder the running one is for; give one of them a `--name`. With
`--name`, `[dir|name]` takes that name, and a command run in the project's folder still finds its
sandbox. A `--name` already running for another folder is refused the same way.

**Shares from flags** follow the rules of `read_only`: not `/`, not your whole home, not over the
image's system folders, not overlapping another share. Unlike `read_only` in a settings file, a
flag that can't be honoured stops the start instead of being skipped. A folder inside a read-write
share at the same path is already there (with `--same-path`, the project's own `.git`), and is only
noted. They apply when a sandbox starts: a `run` that joins a running one ignores them, and says so.
